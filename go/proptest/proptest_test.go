package proptest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	"github.com/proto-graphql/proto-graphql/go/internal/translate"
)

var codecs = map[string]graphqlconnect.ScalarCodec{
	"Int64":    graphqlconnect.Int64String,
	"Byte":     graphqlconnect.ByteBase64,
	"DateTime": graphqlconnect.DateTimeISO8601,
}

func mount(b *backend, doc *ir.Subgraph) (http.Handler, error) {
	encoded, err := ir.Encode(doc)
	if err != nil {
		return nil, err
	}
	var opts []graphqlconnect.Option
	for _, name := range doc.Scalars {
		if codec := codecs[name]; codec != nil {
			opts = append(opts, graphqlconnect.WithScalar(name, codec))
		}
	}
	return graphqlconnect.NewHandler(b.server(), graphqlconnect.NewSubgraph(encoded), opts...)
}

func post(h http.Handler, query string, variables map[string]any) (*httptest.ResponseRecorder, error) {
	body, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return nil, err
	}
	req := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec, nil
}

// testCase is a mounted generated service with queries.
type testCase struct {
	source  string
	doc     *ir.Subgraph
	backend *backend
	handler http.Handler
	queries []*query
}

func drawCase(t *rapid.T) *testCase {
	c := &testCase{source: rapid.Custom(drawDeclaration).Draw(t, "declaration").source()}
	service, err := compile(c.source)
	if err != nil {
		t.Fatalf("compile the generated proto: %v\n%s", err, c.source)
	}
	c.doc, err = translate.Service(service, translate.Options{Federation: ir.FederationApollo2})
	if err != nil {
		t.Fatalf("translate a valid declaration: %v\n%s", err, c.source)
	}
	c.backend = newBackend(t, service, c.doc)
	c.handler, err = mount(c.backend, c.doc)
	if err != nil {
		t.Fatalf("mount a translated service: %v\n%s", err, c.source)
	}
	c.queries = rapid.SliceOfN(rapid.Custom(newQueryGenerator(c.doc).draw), 1, 4).Draw(t, "queries")
	return c
}

func (c *testCase) describe(q *query) string {
	return fmt.Sprintf("%s\n%s\nvariables: %v\n\nRPC answers:\n%s", c.source, q.text, q.variables, c.backend)
}

// result is what a query does when RPCs take the given time.
type result struct {
	body    []byte
	calls   []receivedCall
	elapsed time.Duration
}

// run executes q in a synctest bubble. Time passes there only while every
// goroutine waits, so elapsed is the time that the query spends waiting for
// RPCs. The bubble also fails when the goroutines wait for each other or outlive
// the request.
func (c *testCase) run(t *rapid.T, q *query, delay func(receivedCall) time.Duration) result {
	var out result
	c.backend.delay = delay
	rapid.SyncTest(t, func(t *rapid.T) {
		start := time.Now()
		rec, err := post(c.handler, q.text, q.variables)
		if err != nil {
			t.Fatal(err)
		}
		out.body, out.elapsed = rec.Body.Bytes(), time.Since(start)
	})
	out.calls = c.backend.takeCalls()
	return out
}

func sameDelay(receivedCall) time.Duration { return time.Second }

func TestRuntimeMatchesReference(t *testing.T) {
	seen := observations{}
	rapid.Check(t, func(t *rapid.T) {
		c := drawCase(t)
		for _, q := range c.queries {
			executor := newReference(c.doc, c.backend)
			data, nulls := executor.execute(q.root)
			want := executor.schedule()
			got := c.run(t, q, sameDelay)
			response, err := decodeResponse(got.body)
			if err == nil {
				err = compareResponse(response, data, nulls)
			}
			err = errors.Join(err, c.backend.compareCalls(got.calls, want))
			if limit := time.Duration(want.rounds) * time.Second; got.elapsed > limit {
				err = errors.Join(err, fmt.Errorf("the query took %s when every RPC takes 1s, want at most %s", got.elapsed, limit))
			}
			if err != nil {
				t.Fatalf("%v\n\n%s\ngot:  %s\nwant: %v\nnull positions: %v", err, c.describe(q), got.body, data, nulls)
			}
			seen.add(executor.seen, data, nulls, want)
		}
	})
	seen.requireShares(t)
}

// TestCompletionOrderDoesNotMatter repeats a query while its RPCs return in
// different orders.
func TestCompletionOrderDoesNotMatter(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		c := drawCase(t)
		for _, q := range c.queries {
			executor := newReference(c.doc, c.backend)
			executor.execute(q.root)
			if len(executor.schedule().requests) < 2 {
				continue
			}
			want := c.run(t, q, sameDelay)
			for range 3 {
				got := c.run(t, q, c.backend.drawDelay(t))
				if !bytes.Equal(got.body, want.body) || !reflect.DeepEqual(got.calls, want.calls) {
					t.Fatalf("the result depends on when RPCs return\n\n%s\nresponses:\n%s\n%s\ncalls:\n%v\n%v",
						c.describe(q), want.body, got.body, want.calls, got.calls)
				}
			}
		}
	})
}

func (o observations) add(other observations, data any, nulls []nullPosition, want schedule) {
	for name := range other {
		o[name]++
	}
	o["queries"]++
	if data == nil {
		o["null data"]++
	}
	if len(nulls) > 0 {
		o["errors"]++
	}
	calls := 0
	for _, n := range want.calls {
		calls += n
	}
	if calls < len(want.requests) {
		o["grouped keys"]++
	}
	if want.rounds > 1 {
		o["dependent calls"]++
	}
	if calls > want.rounds {
		o["concurrent calls"]++
	}
}

// requireShares fails when the generated queries rarely exercise a feature,
// because the comparison then says little about it. The minimums are far below
// the usual shares, so a random seed does not make the test flaky.
func (o observations) requireShares(t *testing.T) {
	t.Helper()
	t.Logf("%d queries", o["queries"])
	for _, name := range slices.Sorted(maps.Keys(minimumShares)) {
		percent := minimumShares[name]
		share := 100 * float64(o[name]) / float64(o["queries"])
		t.Logf("%5.1f%% %s", share, name)
		if o["queries"] >= 5000 && share < percent {
			t.Errorf("only %.1f%% of the queries exercise %q, want at least %.1f%%", share, name, percent)
		}
	}
}

var minimumShares = map[string]float64{
	"errors":                        10,
	"null data":                     1,
	"null list":                     1,
	"object value":                  20,
	"union value":                   5,
	"enum":                          0.5,
	"unspecified enum value":        0.1,
	"unrepresentable scalar":        0.1,
	"get lookup":                    3,
	"batch lookup":                  3,
	"single field":                  20,
	"batch field":                   2,
	"batch parent without key":      0.05,
	"grouped keys":                  0.5,
	"dependent calls":               5,
	"concurrent calls":              10,
	"skipped call":                  0.3,
	"call beside a failed branch":   1,
	"duplicate entity":              0.5,
	"reference to an entity":        0.5,
	"reference to another subgraph": 0.5,
	"entity of another subgraph":    2,
	"malformed representation":      2,
	"invalid key":                   3,
}
