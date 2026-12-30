package graphqlconnect

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	itemsv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1/itemsv1connect"
)

type queryCacheTestService struct {
	itemsv1connect.UnimplementedItemServiceHandler
}

func (queryCacheTestService) GetItem(_ context.Context, req *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
	return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: req.GetId(), S: "s-" + req.GetId()}}, nil
}

func queryCacheTestSubgraph(t *testing.T) *Subgraph {
	t.Helper()
	source, err := os.ReadFile("../internal/testproto/gen/items/v1/itemsv1graphqlconnect/items.graphqlconnect.go")
	if err != nil {
		t.Fatalf("read generated subgraph: %v", err)
	}
	m := regexp.MustCompile("(?s)`(\\{.*\\})`").FindSubmatch(source)
	if m == nil {
		t.Fatal("definition not found in generated subgraph")
	}
	doc, err := ir.Decode(string(m[1]))
	if err != nil {
		t.Fatalf("decode generated IR: %v", err)
	}
	encoded, err := ir.Encode(doc)
	if err != nil {
		t.Fatalf("encode IR: %v", err)
	}
	return NewSubgraph(encoded)
}

func newQueryCacheTestHandler(t *testing.T, opts ...Option) *handler {
	t.Helper()
	server := connect.NewServer()
	itemsv1connect.RegisterItemServiceHandler(server, queryCacheTestService{})
	all := []Option{
		WithScalar("Int64", Int64String),
		WithScalar("Byte", ByteBase64),
		WithScalar("DateTime", DateTimeISO8601),
	}
	all = append(all, opts...)
	h, err := NewHandler(server, queryCacheTestSubgraph(t), all...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	hh, ok := h.(*handler)
	if !ok {
		t.Fatalf("NewHandler returned %T, want *handler", h)
	}
	return hh
}

func sendQueryCacheRequest(t *testing.T, h http.Handler, query string, vars map[string]any, operationName string, hasOperationName bool) []byte {
	t.Helper()
	payload := map[string]any{"query": query}
	if vars != nil {
		payload["variables"] = vars
	}
	if hasOperationName {
		payload["operationName"] = operationName
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body)
	}
	return rec.Body.Bytes()
}

func queryCacheStats(c *queryCache) (entries, hits, size int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries), c.hits, c.size
}

func queryCacheHas(c *queryCache, query string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.entries[query]
	return ok
}

func TestQueryCacheStoresDocuments(t *testing.T) {
	h := newQueryCacheTestHandler(t)
	query := `{ item(id: "a") { id } }`
	first := sendQueryCacheRequest(t, h, query, nil, "", false)
	second := sendQueryCacheRequest(t, h, query, nil, "", false)
	if !bytes.Equal(first, second) {
		t.Fatalf("responses differ:\nfirst:  %s\nsecond: %s", first, second)
	}
	if !bytes.Contains(first, []byte(`"id":"a"`)) {
		t.Fatalf("response = %s", first)
	}
	entries, hits, size := queryCacheStats(h.c.queryCache)
	if entries != 1 || hits != 1 || size != len(query) {
		t.Fatalf("cache entries=%d hits=%d size=%d, want 1, 1, %d", entries, hits, size, len(query))
	}

	other := newQueryCacheTestHandler(t)
	sendQueryCacheRequest(t, other, query, nil, "", false)
	entries, hits, size = queryCacheStats(other.c.queryCache)
	if entries != 1 || hits != 0 || size != len(query) {
		t.Fatalf("other handler cache entries=%d hits=%d size=%d, want 1, 0, %d", entries, hits, size, len(query))
	}

	spaced := `{  item(id: "a") { id } }`
	firstSpaced := sendQueryCacheRequest(t, h, spaced, nil, "", false)
	secondSpaced := sendQueryCacheRequest(t, h, spaced, nil, "", false)
	if !bytes.Equal(firstSpaced, secondSpaced) {
		t.Fatalf("spaced responses differ:\nfirst:  %s\nsecond: %s", firstSpaced, secondSpaced)
	}
	entries, hits, size = queryCacheStats(h.c.queryCache)
	if entries != 2 || hits != 2 || size != len(query)+len(spaced) {
		t.Fatalf("cache entries=%d hits=%d size=%d, want 2, 2, %d", entries, hits, size, len(query)+len(spaced))
	}

	withVars := `query($id: ID!, $show: Boolean!) { item(id: $id) { id s @include(if: $show) } }`
	shown := sendQueryCacheRequest(t, h, withVars, map[string]any{"id": "x", "show": true}, "", false)
	hidden := sendQueryCacheRequest(t, h, withVars, map[string]any{"id": "y", "show": false}, "", false)
	if !bytes.Contains(shown, []byte(`"s":"s-x"`)) || !bytes.Contains(shown, []byte(`"id":"x"`)) {
		t.Fatalf("shown response = %s", shown)
	}
	if bytes.Contains(hidden, []byte(`"s"`)) || !bytes.Contains(hidden, []byte(`"id":"y"`)) {
		t.Fatalf("hidden response = %s", hidden)
	}
	entries, hits, size = queryCacheStats(h.c.queryCache)
	if entries != 3 || hits != 3 || size != len(query)+len(spaced)+len(withVars) {
		t.Fatalf("cache entries=%d hits=%d size=%d, want 3, 3, %d", entries, hits, size, len(query)+len(spaced)+len(withVars))
	}

	multiOp := `query A { item(id: "a") { id } } query B { item(id: "b") { id } }`
	respA := sendQueryCacheRequest(t, h, multiOp, nil, "A", true)
	respB := sendQueryCacheRequest(t, h, multiOp, nil, "B", true)
	respA2 := sendQueryCacheRequest(t, h, multiOp, nil, "A", true)
	if !bytes.Contains(respA, []byte(`"id":"a"`)) || !bytes.Contains(respB, []byte(`"id":"b"`)) || !bytes.Equal(respA, respA2) {
		t.Fatalf("operation responses: A=%s B=%s A2=%s", respA, respB, respA2)
	}
	missing := sendQueryCacheRequest(t, h, multiOp, nil, "Missing", true)
	missing2 := sendQueryCacheRequest(t, h, multiOp, nil, "Missing", true)
	if !bytes.Equal(missing, missing2) || !bytes.Contains(missing, []byte(`"errors"`)) {
		t.Fatalf("missing operation responses: first=%s second=%s", missing, missing2)
	}
	entries, hits, _ = queryCacheStats(h.c.queryCache)
	if entries != 4 || hits != 7 {
		t.Fatalf("cache entries=%d hits=%d, want 4, 7", entries, hits)
	}
}

func TestQueryCacheSkipsInvalidQueries(t *testing.T) {
	h := newQueryCacheTestHandler(t)
	for _, query := range []string{`{ item(`, `{ missing }`} {
		first := sendQueryCacheRequest(t, h, query, nil, "", false)
		second := sendQueryCacheRequest(t, h, query, nil, "", false)
		if !bytes.Equal(first, second) {
			t.Fatalf("query %q responses differ:\nfirst:  %s\nsecond: %s", query, first, second)
		}
		if !bytes.Contains(first, []byte(`"errors"`)) || bytes.Contains(first, []byte(`"data"`)) {
			t.Fatalf("query %q response = %s", query, first)
		}
	}
	entries, hits, size := queryCacheStats(h.c.queryCache)
	if entries != 0 || hits != 0 || size != 0 {
		t.Fatalf("cache entries=%d hits=%d size=%d, want 0, 0, 0", entries, hits, size)
	}
}

func TestQueryCacheEvictionAndSizeLimit(t *testing.T) {
	fixedQuery := func(i int) string {
		return fmt.Sprintf(`{ item(id: "%02d") { id } }`, i)
	}
	queryLen := len(fixedQuery(0))
	for i := 1; i < 17; i++ {
		if len(fixedQuery(i)) != queryLen {
			t.Fatalf("query %d length = %d, want %d", i, len(fixedQuery(i)), queryLen)
		}
	}
	limit := 16 * queryLen
	h := newQueryCacheTestHandler(t, WithQueryCacheSize(limit))

	for i := 0; i < 16; i++ {
		resp := sendQueryCacheRequest(t, h, fixedQuery(i), nil, "", false)
		if !bytes.Contains(resp, []byte(fmt.Sprintf(`"id":"%02d"`, i))) {
			t.Fatalf("query %d response = %s", i, resp)
		}
	}
	entries, hits, size := queryCacheStats(h.c.queryCache)
	if entries != 16 || hits != 0 || size != limit {
		t.Fatalf("cache entries=%d hits=%d size=%d, want 16, 0, %d", entries, hits, size, limit)
	}

	sendQueryCacheRequest(t, h, fixedQuery(0), nil, "", false)
	entries, hits, size = queryCacheStats(h.c.queryCache)
	if entries != 16 || hits != 1 || size != limit {
		t.Fatalf("after touch cache entries=%d hits=%d size=%d, want 16, 1, %d", entries, hits, size, limit)
	}

	sendQueryCacheRequest(t, h, fixedQuery(16), nil, "", false)
	entries, hits, size = queryCacheStats(h.c.queryCache)
	if entries != 16 || hits != 1 || size != limit {
		t.Fatalf("after insert cache entries=%d hits=%d size=%d, want 16, 1, %d", entries, hits, size, limit)
	}
	if !queryCacheHas(h.c.queryCache, fixedQuery(0)) || !queryCacheHas(h.c.queryCache, fixedQuery(16)) {
		t.Fatal("recently used or newly inserted query was evicted")
	}
	if queryCacheHas(h.c.queryCache, fixedQuery(1)) {
		t.Fatal("least recently used query was not evicted")
	}

	tooLong := `{ item(id: "99") { id } }` + strings.Repeat(" ", queryLen)
	if len(tooLong) <= limit/16 {
		t.Fatalf("test query length = %d, want > %d", len(tooLong), limit/16)
	}
	for i := 0; i < 2; i++ {
		resp := sendQueryCacheRequest(t, h, tooLong, nil, "", false)
		if !bytes.Contains(resp, []byte(`"id":"99"`)) {
			t.Fatalf("long query response = %s", resp)
		}
	}
	entries, hits, size = queryCacheStats(h.c.queryCache)
	if entries != 16 || hits != 1 || size != limit {
		t.Fatalf("after long query cache entries=%d hits=%d size=%d, want 16, 1, %d", entries, hits, size, limit)
	}
	if queryCacheHas(h.c.queryCache, tooLong) {
		t.Fatal("query longer than 1/16 of the limit was cached")
	}

	disabled := newQueryCacheTestHandler(t, WithQueryCacheSize(0))
	if disabled.c.queryCache != nil {
		t.Fatal("WithQueryCacheSize(0) created a query cache")
	}
	first := sendQueryCacheRequest(t, disabled, fixedQuery(0), nil, "", false)
	second := sendQueryCacheRequest(t, disabled, fixedQuery(0), nil, "", false)
	if !bytes.Equal(first, second) || !bytes.Contains(first, []byte(`"id":"00"`)) {
		t.Fatalf("disabled cache responses: first=%s second=%s", first, second)
	}

	tiny := newQueryCacheTestHandler(t, WithQueryCacheSize(8))
	first = sendQueryCacheRequest(t, tiny, fixedQuery(0), nil, "", false)
	second = sendQueryCacheRequest(t, tiny, fixedQuery(0), nil, "", false)
	if !bytes.Equal(first, second) {
		t.Fatalf("tiny cache responses differ: first=%s second=%s", first, second)
	}
	entries, hits, size = queryCacheStats(tiny.c.queryCache)
	if entries != 0 || hits != 0 || size != 0 {
		t.Fatalf("tiny cache entries=%d hits=%d size=%d, want 0, 0, 0", entries, hits, size)
	}
}
