package proptest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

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

func TestResponsesMatchReference(t *testing.T) {
	seen := observations{}
	rapid.Check(t, func(t *rapid.T) {
		source := rapid.Custom(drawDeclaration).Draw(t, "declaration").source()
		service, err := compile(source)
		if err != nil {
			t.Fatalf("compile the generated proto: %v\n%s", err, source)
		}
		doc, err := translate.Service(service, translate.Options{Federation: ir.FederationApollo2})
		if err != nil {
			t.Fatalf("translate a valid declaration: %v\n%s", err, source)
		}
		b := newBackend(t, service, doc)
		handler, err := mount(b, doc)
		if err != nil {
			t.Fatalf("mount a translated service: %v\n%s", err, source)
		}
		for _, q := range rapid.SliceOfN(rapid.Custom(newQueryGenerator(doc).draw), 1, 4).Draw(t, "queries") {
			executor := newReference(doc, b)
			data, nulls := executor.execute(q.root)
			rec, err := post(handler, q.text, q.variables)
			if err != nil {
				t.Fatal(err)
			}
			got, err := decodeResponse(rec.Body.Bytes())
			if err == nil {
				err = compareResponse(got, data, nulls)
			}
			if err == nil && len(b.unexpected) > 0 {
				err = fmt.Errorf("the runtime made calls that the query does not require: %v", b.unexpected)
			}
			if err != nil {
				t.Fatalf("%v\n\n%s\n%s\nvariables: %v\n\nRPC answers:\n%s\ngot:  %s\nwant: %v\nnull positions: %v",
					err, source, q.text, q.variables, b, rec.Body, data, nulls)
			}
			for procedure, n := range b.takeCalls() {
				if n < executor.batchCalls[procedure] {
					executor.seen["grouped keys"]++
				}
			}
			seen.add(executor.seen, data, nulls)
		}
	})
	seen.requireShares(t)
}

func (o observations) add(other observations, data any, nulls []nullPosition) {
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
	"enum":                          0.3,
	"unrepresentable scalar":        0.1,
	"get lookup":                    3,
	"batch lookup":                  3,
	"single field":                  20,
	"batch field":                   2,
	"batch parent without key":      0.05,
	"grouped keys":                  2,
	"duplicate entity":              0.5,
	"reference to an entity":        0.5,
	"reference to another subgraph": 0.5,
	"entity of another subgraph":    2,
	"malformed representation":      2,
	"invalid key":                   3,
}
