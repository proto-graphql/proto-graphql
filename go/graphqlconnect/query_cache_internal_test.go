package graphqlconnect

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	federationv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1/federationv1connect"
	itemsv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1/itemsv1connect"
)

type queryCacheTestService struct {
	itemsv1connect.UnimplementedItemServiceHandler
}

func (queryCacheTestService) GetItem(_ context.Context, req *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
	return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: req.GetId(), S: "s-" + req.GetId()}}, nil
}

func (queryCacheTestService) PreviewItem(_ context.Context, req *itemsv1.CreateItemRequest) (*itemsv1.CreateItemResponse, error) {
	notes := make([]string, 0, len(req.GetDetailList()))
	for _, detail := range req.GetDetailList() {
		notes = append(notes, detail.GetNote())
	}
	return &itemsv1.CreateItemResponse{Item: &itemsv1.Item{
		Id: req.GetId(),
		S:  strings.Join(req.GetTags(), ",") + "|" + strings.Join(notes, ","),
	}}, nil
}

type queryCacheTestFederationService struct {
	federationv1connect.UnimplementedFederationServiceHandler
}

func (queryCacheTestFederationService) GetReview(_ context.Context, req *federationv1.GetReviewRequest) (*federationv1.GetReviewResponse, error) {
	return &federationv1.GetReviewResponse{Review: &federationv1.Review{Id: req.GetId(), Body: "b-" + req.GetId()}}, nil
}

func queryCacheTestSubgraph(t testing.TB) *Subgraph {
	return queryCacheGeneratedSubgraph(t, "../internal/testproto/gen/items/v1/itemsv1graphqlconnect/items.graphqlconnect.go")
}

func queryCacheGeneratedSubgraph(t testing.TB, path string) *Subgraph {
	t.Helper()
	source, err := os.ReadFile(path)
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

func queryCacheTestOptions(opts ...Option) []Option {
	all := []Option{
		WithScalar("Int64", Int64String),
		WithScalar("Byte", ByteBase64),
		WithScalar("DateTime", DateTimeISO8601),
	}
	return append(all, opts...)
}

func newQueryCacheTestHandler(t testing.TB, opts ...Option) *handler {
	return newQueryCacheTestHandlerWithService(t, queryCacheTestService{}, opts...)
}

func newQueryCacheTestHandlerWithService(t testing.TB, svc itemsv1connect.ItemServiceHandler, opts ...Option) *handler {
	t.Helper()
	server := connect.NewServer()
	itemsv1connect.RegisterItemServiceHandler(server, svc)
	h, err := NewHandler(server, queryCacheTestSubgraph(t), queryCacheTestOptions(opts...)...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	hh, ok := h.(*handler)
	if !ok {
		t.Fatalf("NewHandler returned %T, want *handler", h)
	}
	return hh
}

func newQueryCacheTestFederationHandler(t *testing.T, opts ...Option) *handler {
	t.Helper()
	server := connect.NewServer()
	federationv1connect.RegisterFederationServiceHandler(server, queryCacheTestFederationService{})
	subgraph := queryCacheGeneratedSubgraph(t, "../internal/testproto/gen/federation/v1/federationv1graphqlconnect/federation.graphqlconnect.go")
	h, err := NewHandler(server, subgraph, queryCacheTestOptions(opts...)...)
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

func queryWeightForSchema(t testing.TB, schema *ast.Schema, query string) int {
	t.Helper()
	doc, errs := gqlparser.LoadQuery(schema, query)
	if len(errs) > 0 {
		t.Fatalf("LoadQuery(%q): %v", query, errs)
	}
	return queryDocumentWeight(query, doc)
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
	queryWeight := queryWeightForSchema(t, h.c.schema, query)
	entries, hits, size := queryCacheStats(h.c.queryCache)
	if entries != 1 || hits != 1 || size != queryWeight {
		t.Fatalf("cache entries=%d hits=%d size=%d, want 1, 1, %d", entries, hits, size, queryWeight)
	}

	other := newQueryCacheTestHandler(t)
	sendQueryCacheRequest(t, other, query, nil, "", false)
	entries, hits, size = queryCacheStats(other.c.queryCache)
	if entries != 1 || hits != 0 || size != queryWeight {
		t.Fatalf("other handler cache entries=%d hits=%d size=%d, want 1, 0, %d", entries, hits, size, queryWeight)
	}

	spaced := `{  item(id: "a") { id } }`
	firstSpaced := sendQueryCacheRequest(t, h, spaced, nil, "", false)
	secondSpaced := sendQueryCacheRequest(t, h, spaced, nil, "", false)
	if !bytes.Equal(firstSpaced, secondSpaced) {
		t.Fatalf("spaced responses differ:\nfirst:  %s\nsecond: %s", firstSpaced, secondSpaced)
	}
	spacedWeight := queryWeightForSchema(t, h.c.schema, spaced)
	entries, hits, size = queryCacheStats(h.c.queryCache)
	if entries != 2 || hits != 2 || size != queryWeight+spacedWeight {
		t.Fatalf("cache entries=%d hits=%d size=%d, want 2, 2, %d", entries, hits, size, queryWeight+spacedWeight)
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
	withVarsWeight := queryWeightForSchema(t, h.c.schema, withVars)
	entries, hits, size = queryCacheStats(h.c.queryCache)
	if entries != 3 || hits != 3 || size != queryWeight+spacedWeight+withVarsWeight {
		t.Fatalf("cache entries=%d hits=%d size=%d, want 3, 3, %d", entries, hits, size, queryWeight+spacedWeight+withVarsWeight)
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
	base := newQueryCacheTestHandler(t)
	queryWeight := queryWeightForSchema(t, base.c.schema, fixedQuery(0))
	for i := 1; i < 17; i++ {
		if w := queryWeightForSchema(t, base.c.schema, fixedQuery(i)); w != queryWeight {
			t.Fatalf("query %d weight = %d, want %d", i, w, queryWeight)
		}
	}
	limit := 16 * queryWeight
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

	tooHeavy := fixedQuery(0) + strings.Repeat(" ", queryWeight)
	if w := queryWeightForSchema(t, base.c.schema, tooHeavy); w <= limit/16 {
		t.Fatalf("test query weight = %d, want > %d", w, limit/16)
	}
	for i := 0; i < 2; i++ {
		resp := sendQueryCacheRequest(t, h, tooHeavy, nil, "", false)
		if !bytes.Contains(resp, []byte(`"id":"00"`)) {
			t.Fatalf("heavy query response = %s", resp)
		}
	}
	entries, hits, size = queryCacheStats(h.c.queryCache)
	if entries != 16 || hits != 1 || size != limit {
		t.Fatalf("after heavy query cache entries=%d hits=%d size=%d, want 16, 1, %d", entries, hits, size, limit)
	}
	if queryCacheHas(h.c.queryCache, tooHeavy) {
		t.Fatal("document heavier than 1/16 of the limit was cached")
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

func shortFieldsQuery(fields int) string {
	var b strings.Builder
	b.WriteString(`{ item(id: "a") {`)
	for i := 0; i < fields; i++ {
		b.WriteString(" id")
	}
	b.WriteString(" } }")
	return b.String()
}

func listValuesQuery(elements int) string {
	var b strings.Builder
	b.WriteString(`{ previewItem(id: "a", scores: [`)
	for i := 0; i < elements; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString("1")
	}
	b.WriteString(`]) { item { id } } }`)
	return b.String()
}

func normalQuery() string {
	return `query ItemDetails(
  $id: ID! = "item-1"
  $tags: [String!] = ["alpha", "beta", "gamma"]
  $details: [DetailInput!] = [{note: "first-note"}, {note: "second-note"}]
  $includeTags: Boolean! = true
  $skipScores: Boolean! = false
) {
  item(id: $id) {
    ...ItemFields
    detailList {
      ... on Detail { note }
    }
  }
  previewItem(
    id: $id
    tags: $tags
    detailList: $details
    scores: [1, 2, 3, 4, 5]
  ) {
    item {
      numericId
      requiredStatus
    }
  }
  directItem(id: $id) {
    ...ItemFields
  }
  featuredItem {
    numericId
    requiredDetails { note }
    detailList { note }
  }
  items(limit: 10, tags: $tags, status: OPEN) {
    ...ItemFields
  }
}
fragment ItemFields on Item {
  numericId
  requiredStatus
  requiredDetails { note }
  detailList { note }
  primaryId: numericId
  secondaryStatus: requiredStatus
  extraDetails: requiredDetails { note }
  overflow
  nanValue
  scores @skip(if: $skipScores)
  results: detailList @include(if: $includeTags) { note }
  statuses
  details { note }
  content { ... on Money { currency units nanos } }
  contents { ... on Detail { note } }
}
`
}

func commentHeavyQuery() string {
	return `{ item(id: "a") {` + strings.Repeat("\n#", 1000) + "\n id } }"
}

func typenameFieldsQuery() string {
	return `{ item(id: "a") { ` + strings.Repeat("__typename ", 120) + `} }`
}

func blockStringValueQuery() string {
	return `{ previewItem(id: "a", opt: """` + strings.Repeat(" ", 2000) + `x""") { item { id } } }`
}

func blockStringTrimmedQuery(spaces int) string {
	return `{ previewItem(id: "a", opt: """` + strings.Repeat(" ", spaces) + "\n" + `x""") { item { id } } }`
}

func operationDescriptionBlockStringQuery(spaces int) string {
	return `"""` + strings.Repeat(" ", spaces) + "\n" + `x""" query OperationDescription { item(id: "a") { id } }`
}

func fragmentDescriptionBlockStringQuery(spaces int) string {
	return `query FragDesc { item(id: "a") { ...F } } """` + strings.Repeat(" ", spaces) + "\n" + `x""" fragment F on Item { id }`
}

func variableDescriptionBlockStringQuery(spaces int) string {
	return `query VarDesc("""` + strings.Repeat(" ", spaces) + "\n" + `x""" $id: ID! = "a") { item(id: $id) { id } }`
}

func operationDescriptionStringQuery() string {
	return `"operation description" query OperationDescriptionString { item(id: "a") { id } }`
}

func fragmentDescriptionStringQuery() string {
	return `query FragDescString { item(id: "a") { ...F } } "fragment description" fragment F on Item { id }`
}

func variableDescriptionStringQuery() string {
	return `query VarDescString("variable description" $id: ID! = "a") { item(id: $id) { id } }`
}

func noDescriptionQuery() string {
	return `query OperationDescription { item(id: "a") { id } }`
}

func weightShapeSchema(t *testing.T) *ast.Schema {
	t.Helper()
	schema, err := gqlparser.LoadSchema(&ast.Source{Name: "weight-shapes.graphql", Input: `
type Query {
  item(id: String!, opt: String): Item
  previewItem(id: String, tags: [String!], scores: [Int64!], detailList: [DetailInput!], opt: String): CreateItemResponse
  matrix(values: [[String!]!]!): Item
  node: Node
}
type Item {
  id: ID!
  s: String
  i32: Int
}
type CreateItemResponse {
  item: Item
}
type Node {
  id: ID!
  child: Node
}
input DetailInput {
  note: String!
}
scalar Int64
`})
	if err != nil {
		t.Fatalf("LoadSchema: %v", err)
	}
	return schema
}

func commentsEverywhereQuery() string {
	return `# operation comment
query Commented(
  # variable definition comment
  $id: String! = "item-1"
  # boolean variable comment
  $show: Boolean! = true
) {
  # root field comment
  item(
    # argument comment
    id: $id
  ) {
    # field comment
    ...ItemFields
    # directive comment
    @include(if: $show)
    # inline fragment comment
    ... on Item @skip(if: $show) { id }
  }
  # preview field comment
  previewItem(
    # argument comment
    id: $id
    # list value comment
    tags: [ # list element comment
      "alpha"
      # list element comment
      "beta"
    ]
    # object list value comment
    detailList: [ # object element comment
      { # object field comment
        note: # scalar value comment
        "note"
      }
    ]
  ) {
    # selection comment
    item {
      # nested field comment
      id
    }
  }
}
# fragment definition comment
fragment ItemFields on Item {
  # field comment
  id
  # field comment
  s
  # directive comment
  @include(if: true)
}
`
}

func longStringValueQuery() string {
	return `{ item(id: "a", opt: "` + strings.Repeat("a", 2000) + `") { id } }`
}

func directiveHeavyQuery() string {
	var b strings.Builder
	b.WriteString(`{ item(id: "a") {`)
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&b, " f%d: s @include(if: %t) @skip(if: %t)", i, i%2 == 0, i%3 == 0)
	}
	b.WriteString(" } }")
	return b.String()
}

func manyVariablesQuery() string {
	const count = 30
	var b strings.Builder
	b.WriteString("query ManyVars(\n")
	for i := 0; i < count; i++ {
		fmt.Fprintf(&b, "  $v%d: [[String!]!]! = [[\"a%d\"], [\"b%d\", \"c%d\"]]\n", i, i, i, i)
	}
	b.WriteString("  $details: [DetailInput!]! = [{note: \"default-note\"}]\n")
	b.WriteString(") {\n")
	for i := 0; i < count; i++ {
		fmt.Fprintf(&b, "  m%d: matrix(values: $v%d) { id }\n", i, i)
	}
	b.WriteString("  p: previewItem(id: \"a\", detailList: $details) { item { id } }\n")
	b.WriteString("}\n")
	return b.String()
}

func manyFragmentsQuery() string {
	const count = 40
	var b strings.Builder
	b.WriteString("query Frags { item(id: \"a\") { ...F39 } }\n")
	for i := 0; i < count; i++ {
		fmt.Fprintf(&b, "fragment F%d on Item { id", i)
		if i > 0 {
			fmt.Fprintf(&b, " ...F%d", i-1)
		}
		b.WriteString(" }\n")
	}
	return b.String()
}

func manyAliasesQuery() string {
	var b strings.Builder
	b.WriteString(`{ item(id: "a") {`)
	for i := 0; i < 120; i++ {
		fmt.Fprintf(&b, " a%d: id", i)
	}
	b.WriteString(" } }")
	return b.String()
}

func deepNestingQuery() string {
	const depth = 40
	var b strings.Builder
	b.WriteString(`{ node { id`)
	for i := 0; i < depth; i++ {
		b.WriteString(" child { id")
	}
	b.WriteString(strings.Repeat(" }", depth))
	b.WriteString(" } }")
	return b.String()
}

func measureHeldDocumentsHeap(t *testing.T, schema *ast.Schema, query string, count int) (uint64, int) {
	t.Helper()
	doc, errs := gqlparser.LoadQuery(schema, query)
	if len(errs) > 0 {
		t.Fatalf("LoadQuery warmup: %v", errs)
	}
	runtime.KeepAlive(doc)

	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)

	docs := make([]*ast.QueryDocument, 0, count)
	totalWeight := 0
	for i := 0; i < count; i++ {
		q := strings.Clone(query)
		d, errs := gqlparser.LoadQuery(schema, q)
		if len(errs) > 0 {
			t.Fatalf("LoadQuery: %v", errs)
		}
		totalWeight += queryDocumentWeight(q, d)
		docs = append(docs, d)
	}

	runtime.GC()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(docs)

	if after.HeapAlloc <= before.HeapAlloc {
		t.Fatalf("heap did not grow: before=%d after=%d", before.HeapAlloc, after.HeapAlloc)
	}
	return after.HeapAlloc - before.HeapAlloc, totalWeight
}

func TestQueryDocumentWeightMatchesHeap(t *testing.T) {
	h := newQueryCacheTestHandler(t)
	itemSchema := h.c.schema
	shapeSchema := weightShapeSchema(t)
	const docs = 300
	normal := normalQuery()
	if len(normal) < 1024 || len(normal) > 2048 {
		t.Fatalf("normal query length = %d, want 1024..2048", len(normal))
	}
	cases := []struct {
		name   string
		query  string
		schema *ast.Schema
	}{
		{name: "short fields", query: shortFieldsQuery(120), schema: itemSchema},
		{name: "list values", query: listValuesQuery(120), schema: itemSchema},
		{name: "normal query", query: normal, schema: itemSchema},
		{name: "comment heavy", query: commentHeavyQuery(), schema: itemSchema},
		{name: "typename sequence", query: typenameFieldsQuery(), schema: itemSchema},
		{name: "block string", query: blockStringValueQuery(), schema: itemSchema},
		{name: "block string trimmed lines", query: blockStringTrimmedQuery(2000), schema: itemSchema},
		{name: "block string trimmed long", query: blockStringTrimmedQuery(65000), schema: itemSchema},
		{name: "operation description block string", query: operationDescriptionBlockStringQuery(2000), schema: itemSchema},
		{name: "fragment description block string", query: fragmentDescriptionBlockStringQuery(2000), schema: itemSchema},
		{name: "variable description block string", query: variableDescriptionBlockStringQuery(2000), schema: itemSchema},
		{name: "operation description string", query: operationDescriptionStringQuery(), schema: itemSchema},
		{name: "fragment description string", query: fragmentDescriptionStringQuery(), schema: itemSchema},
		{name: "variable description string", query: variableDescriptionStringQuery(), schema: itemSchema},
		{name: "no description", query: noDescriptionQuery(), schema: itemSchema},
		{name: "comments everywhere", query: commentsEverywhereQuery(), schema: shapeSchema},
		{name: "long string value", query: longStringValueQuery(), schema: shapeSchema},
		{name: "directive heavy", query: directiveHeavyQuery(), schema: shapeSchema},
		{name: "many variables", query: manyVariablesQuery(), schema: shapeSchema},
		{name: "many fragments", query: manyFragmentsQuery(), schema: shapeSchema},
		{name: "many aliases", query: manyAliasesQuery(), schema: shapeSchema},
		{name: "deep nesting", query: deepNestingQuery(), schema: shapeSchema},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			heapBytes, estimate := measureHeldDocumentsHeap(t, tc.schema, tc.query, docs)
			ratio := float64(estimate) / float64(heapBytes)
			t.Logf("%s: query=%dB docs=%d estimate=%d heap=%d ratio=%.2f", tc.name, len(tc.query), docs, estimate, heapBytes, ratio)
			if ratio < 0.8 || ratio > 3.0 {
				t.Fatalf("%s: estimate/heap ratio = %.2f, want 0.8..3.0 (estimate=%d heap=%d)", tc.name, ratio, estimate, heapBytes)
			}
		})
	}
}

func TestQueryCacheVariableErrorsHitCache(t *testing.T) {
	query := `query($id: ID!, $show: Boolean!) { item(id: $id) { id s @include(if: $show) } }`
	cases := []struct {
		name string
		vars map[string]any
	}{
		{name: "wrong type", vars: map[string]any{"id": map[string]any{"nested": true}, "show": true}},
		{name: "missing required variable", vars: map[string]any{"show": true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newQueryCacheTestHandler(t)
			first := sendQueryCacheRequest(t, h, query, tc.vars, "", false)
			second := sendQueryCacheRequest(t, h, query, tc.vars, "", false)
			if !bytes.Equal(first, second) {
				t.Fatalf("responses differ:\nfirst:  %s\nsecond: %s", first, second)
			}
			if !bytes.Contains(first, []byte(`"errors"`)) || bytes.Contains(first, []byte(`"data"`)) {
				t.Fatalf("response = %s", first)
			}
			entries, hits, size := queryCacheStats(h.c.queryCache)
			if entries != 1 || hits != 1 || size <= 0 {
				t.Fatalf("cache entries=%d hits=%d size=%d, want entries=1 hits=1 size>0", entries, hits, size)
			}
		})
	}
}

func sendQueryCacheRequestRaw(h http.Handler, query string, vars map[string]any) ([]byte, error) {
	payload := map[string]any{"query": query}
	if vars != nil {
		payload["variables"] = vars
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		return nil, fmt.Errorf("status = %d; body=%s", rec.Code, rec.Body)
	}
	return rec.Body.Bytes(), nil
}

func TestQueryCacheConcurrentHits(t *testing.T) {
	h := newQueryCacheTestHandler(t)
	mergeQuery := `query Merged($id: ID!, $show: Boolean!) {
		item(id: $id) { id s @include(if: $show) i32 }
		item(id: $id) { __typename }
	}`
	fragmentQuery := `query Fragments($id: ID!, $includeFragment: Boolean!, $skipInline: Boolean!) {
		item(id: $id) {
			...ItemCore @include(if: $includeFragment)
			... on Item @skip(if: $skipInline) { i32 __typename }
		}
	}
	fragment ItemCore on Item { id s }`
	previewQuery := `query Preview($id: ID! = "default-id", $tags: [String!] = ["a", "b"], $details: [DetailInput!] = [{note: "default-note"}]) {
		one: item(id: $id) { id s }
		two: previewItem(id: $id, tags: $tags, detailList: $details, scores: [1, 2, 3]) { item { id s } }
	}`
	const goroutines = 12
	const iterations = 30
	var wg sync.WaitGroup
	errs := make(chan string, goroutines*iterations)
	for g := 0; g < goroutines; g++ {
		g := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := 0; it < iterations; it++ {
				var query string
				var vars map[string]any
				id := fmt.Sprintf("c%d-%d", g, it)
				switch (g + it) % 3 {
				case 0:
					query = mergeQuery
					vars = map[string]any{"id": id, "show": (g+it)%2 == 0}
				case 1:
					query = fragmentQuery
					vars = map[string]any{
						"id":              id,
						"includeFragment": (g+it)%2 == 0,
						"skipInline":      (g+it)%3 == 0,
					}
				default:
					query = previewQuery
					if (g+it)%2 == 0 {
						vars = map[string]any{
							"id":      id,
							"tags":    []any{fmt.Sprintf("t%d", g), fmt.Sprintf("t%d", it)},
							"details": []any{map[string]any{"note": fmt.Sprintf("n%d-%d", g, it)}},
						}
					}
				}
				body, err := sendQueryCacheRequestRaw(h, query, vars)
				if err != nil {
					errs <- err.Error()
					continue
				}
				if !bytes.Contains(body, []byte(`"data"`)) || bytes.Contains(body, []byte(`"errors"`)) {
					errs <- fmt.Sprintf("unexpected response: %s", body)
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Error(msg)
	}
	entries, hits, size := queryCacheStats(h.c.queryCache)
	if entries == 0 || hits == 0 || size <= 0 {
		t.Fatalf("cache entries=%d hits=%d size=%d, want all > 0", entries, hits, size)
	}

	fh := newQueryCacheTestFederationHandler(t)
	entitiesQuery := `query Entities($reps: [_Any!]!) {
		_entities(representations: $reps) {
			... on Review { id body }
		}
	}`
	var fwg sync.WaitGroup
	ferrs := make(chan string, goroutines*iterations)
	for g := 0; g < goroutines; g++ {
		g := g
		fwg.Add(1)
		go func() {
			defer fwg.Done()
			for it := 0; it < iterations; it++ {
				id := fmt.Sprintf("r%d", (g+it)%3+1)
				reps := []any{map[string]any{"__typename": "Review", "id": id}}
				body, err := sendQueryCacheRequestRaw(fh, entitiesQuery, map[string]any{"reps": reps})
				if err != nil {
					ferrs <- err.Error()
					continue
				}
				if !bytes.Contains(body, []byte(`"data"`)) || bytes.Contains(body, []byte(`"errors"`)) {
					ferrs <- fmt.Sprintf("unexpected response: %s", body)
				}
			}
		}()
	}
	fwg.Wait()
	close(ferrs)
	for msg := range ferrs {
		t.Error(msg)
	}
	fentries, fhits, fsize := queryCacheStats(fh.c.queryCache)
	if fentries == 0 || fhits == 0 || fsize <= 0 {
		t.Fatalf("federation cache entries=%d hits=%d size=%d, want all > 0", fentries, fhits, fsize)
	}
}

func TestQueryCacheConcurrentEviction(t *testing.T) {
	sharedQuery, variants, limit := concurrentEvictionQueries(t)
	variantCount := len(variants)
	queryTypes := 1 + variantCount
	h := newQueryCacheTestHandler(t, WithQueryCacheSize(limit))

	const goroutines = 16
	const iterations = 40
	var wg sync.WaitGroup
	errs := make(chan string, goroutines*iterations)
	for g := 0; g < goroutines; g++ {
		g := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := 0; it < iterations; it++ {
				var query string
				var vars map[string]any
				var want any
				if g%2 == 0 {
					id := fmt.Sprintf("g%d-%d", g, it)
					show := (g+it)%2 == 0
					query = sharedQuery
					vars = map[string]any{"id": id, "show": show}
					item := map[string]any{"id": id}
					if show {
						item["s"] = "s-" + id
					}
					want = map[string]any{"data": map[string]any{"item": item}}
				} else {
					v := (g*7 + it) % variantCount
					query = variants[v]
					id := fmt.Sprintf("v%02d", v)
					show := (g+it)%2 == 0
					vars = map[string]any{"id": id, "show": show}
					item := map[string]any{"id": id}
					if show {
						item["s"] = "s-" + id
					}
					want = map[string]any{"data": map[string]any{"item": item}}
				}
				body, err := sendQueryCacheRequestRaw(h, query, vars)
				if err != nil {
					errs <- err.Error()
					continue
				}
				var got any
				dec := json.NewDecoder(bytes.NewReader(body))
				dec.UseNumber()
				if err := dec.Decode(&got); err != nil {
					errs <- fmt.Sprintf("decode response %s: %v", body, err)
					continue
				}
				if !reflect.DeepEqual(got, want) {
					errs <- fmt.Sprintf("response mismatch\ngot:  %s\nwant: %v", body, want)
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Error(msg)
	}
	entries, hits, size := queryCacheStats(h.c.queryCache)
	t.Logf("cache entries=%d hits=%d size=%d limit=%d queryTypes=%d", entries, hits, size, limit, queryTypes)
	if hits == 0 {
		t.Fatal("cache was never hit during concurrent execution")
	}
	if entries == 0 || entries >= queryTypes {
		t.Fatalf("cache entries=%d, want 0 < entries < %d so eviction happened", entries, queryTypes)
	}
	if size > limit {
		t.Fatalf("cache size=%d, want <= %d", size, limit)
	}
}

type blockingQueryCacheTestService struct {
	itemsv1connect.UnimplementedItemServiceHandler
	entered chan string
	release <-chan struct{}
}

func (s *blockingQueryCacheTestService) GetItem(_ context.Context, req *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
	if req.GetId() == "hold" {
		s.entered <- req.GetId()
		<-s.release
	}
	return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: req.GetId(), S: "s-" + req.GetId()}}, nil
}

func concurrentEvictionQueries(t testing.TB) (string, []string, int) {
	const variantCount = 24
	sharedQuery := `query Concurrent($id: ID!, $show: Boolean!) {
		item(id: $id) { id s @include(if: $show) }
	}`
	variants := make([]string, variantCount)
	for i := range variants {
		variants[i] = fmt.Sprintf(`query Variant%02d($id: ID!, $show: Boolean!) {
			item(id: $id) { id s @include(if: $show) }
		}`, i)
	}
	maxLen := len(sharedQuery)
	for _, q := range variants {
		if len(q) > maxLen {
			maxLen = len(q)
		}
	}
	pad := func(q string) string {
		return q + strings.Repeat(" ", maxLen-len(q))
	}
	sharedQuery = pad(sharedQuery)
	for i := range variants {
		variants[i] = pad(variants[i])
	}
	base := newQueryCacheTestHandler(t)
	maxWeight := 0
	totalWeight := 0
	for _, q := range append([]string{sharedQuery}, variants...) {
		w := queryWeightForSchema(t, base.c.schema, q)
		totalWeight += w
		if w > maxWeight {
			maxWeight = w
		}
	}
	limit := 16 * maxWeight
	if totalWeight <= limit {
		t.Fatalf("test queries weigh %d, need more than limit %d to force eviction", totalWeight, limit)
	}
	return sharedQuery, variants, limit
}

func TestQueryCacheEvictionDuringExecution(t *testing.T) {
	sharedQuery, variants, limit := concurrentEvictionQueries(t)
	entered := make(chan string, 1)
	release := make(chan struct{})
	svc := &blockingQueryCacheTestService{entered: entered, release: release}
	h := newQueryCacheTestHandlerWithService(t, svc, WithQueryCacheSize(limit))

	seedBody, err := sendQueryCacheRequestRaw(h, sharedQuery, map[string]any{"id": "seed", "show": false})
	if err != nil {
		t.Fatalf("seed request: %v", err)
	}
	if !bytes.Contains(seedBody, []byte(`"id":"seed"`)) {
		t.Fatalf("seed response = %s", seedBody)
	}

	var wg sync.WaitGroup
	var holdBody []byte
	var holdErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		holdBody, holdErr = sendQueryCacheRequestRaw(h, sharedQuery, map[string]any{"id": "hold", "show": true})
	}()
	<-entered

	for i := 0; i < 16; i++ {
		id := fmt.Sprintf("v%02d", i)
		body, err := sendQueryCacheRequestRaw(h, variants[i], map[string]any{"id": id, "show": false})
		if err != nil {
			t.Fatalf("variant %d request: %v", i, err)
		}
		if !bytes.Contains(body, []byte(`"id":"`+id+`"`)) {
			t.Fatalf("variant %d response = %s", i, body)
		}
	}
	sharedCached := queryCacheHas(h.c.queryCache, sharedQuery)
	entries, hits, size := queryCacheStats(h.c.queryCache)
	t.Logf("while request runs: entries=%d hits=%d size=%d sharedCached=%v", entries, hits, size, sharedCached)

	close(release)
	wg.Wait()
	if holdErr != nil {
		t.Fatalf("held request: %v", holdErr)
	}
	if !bytes.Contains(holdBody, []byte(`"id":"hold"`)) || !bytes.Contains(holdBody, []byte(`"s":"s-hold"`)) {
		t.Fatalf("held response = %s", holdBody)
	}
	if sharedCached {
		t.Fatal("shared query was not evicted while the held request was executing")
	}
	if hits == 0 {
		t.Fatalf("cache hits=%d, want > 0 from the held request", hits)
	}
	if entries == 0 || entries >= 25 {
		t.Fatalf("cache entries=%d, want 0 < entries < 25", entries)
	}
}

func costTestSchema(t testing.TB) *ast.Schema {
	t.Helper()
	schema, err := gqlparser.LoadSchema(&ast.Source{Name: "cost.graphql", Input: `type Query { field(v: Int): Int }`})
	if err != nil {
		t.Fatalf("LoadSchema: %v", err)
	}
	return schema
}

func manyDescriptionsQuery(variables int) string {
	var b strings.Builder
	b.WriteString("query Cost(\n")
	for i := 0; i < variables; i++ {
		fmt.Fprintf(&b, "\"d\" $v%d: Int = 0\n", i)
	}
	b.WriteString(") {\n")
	for i := 0; i < variables; i++ {
		fmt.Fprintf(&b, "f%d: field(v: $v%d)\n", i, i)
	}
	b.WriteString("}\n")
	return b.String()
}

func TestQueryDocumentWeightManyDescriptions(t *testing.T) {
	const variables = 20000
	query := manyDescriptionsQuery(variables)
	doc, errs := gqlparser.LoadQuery(costTestSchema(t), query)
	if len(errs) > 0 {
		t.Fatalf("LoadQuery: %v", errs)
	}
	start := time.Now()
	weight := queryDocumentWeight(query, doc)
	elapsed := time.Since(start)
	t.Logf("query=%dB variables=%d weight=%d elapsed=%s", len(query), variables, weight, elapsed)
	if elapsed > 2*time.Second {
		t.Fatalf("queryDocumentWeight took %s for %d variables, want <= 2s", elapsed, variables)
	}
	if weight <= len(query) {
		t.Fatalf("weight=%d, want > len(query)=%d", weight, len(query))
	}
}

func TestQueryDocumentWeightDescriptionFlagNarrow(t *testing.T) {
	h := newQueryCacheTestHandler(t)
	schema := h.c.schema

	noDesc := noDescriptionQuery()
	noDescDoc, errs := gqlparser.LoadQuery(schema, noDesc)
	if len(errs) > 0 {
		t.Fatalf("LoadQuery no-description: %v", errs)
	}
	noDescBase := queryDocumentWeight(noDesc, noDescDoc)
	const extra = 100
	noDescLonger := noDesc + strings.Repeat(" ", extra)
	noDescGot := queryDocumentWeight(noDescLonger, noDescDoc)
	if diff := noDescGot - noDescBase; diff != extra {
		t.Fatalf("no-description weight change = %d for %d extra query bytes, want %d (description flag must stay off)", diff, extra, extra)
	}

	withDesc := `"operation description" query ManyDescriptions("variable description" $id: ID! = "a") {
		item(id: $id) { ...F }
	}
	"fragment description" fragment F on Item { id }`
	withDescDoc, errs := gqlparser.LoadQuery(schema, withDesc)
	if len(errs) > 0 {
		t.Fatalf("LoadQuery with descriptions: %v", errs)
	}
	withDescBase := queryDocumentWeight(withDesc, withDescDoc)
	withDescLonger := withDesc + strings.Repeat(" ", extra)
	withDescGot := queryDocumentWeight(withDescLonger, withDescDoc)
	if diff := withDescGot - withDescBase; diff != 2*extra {
		t.Fatalf("description weight change = %d for %d extra query bytes, want %d (one extra query-length copy per document)", diff, extra, 2*extra)
	}
}
