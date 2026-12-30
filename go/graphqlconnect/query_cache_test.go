package graphqlconnect_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	itemsv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1"
	itemsv1graphqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1/itemsv1graphqlconnect"
)

func TestQueryCacheBehavior(t *testing.T) {
	t.Run("same query returns same response", func(t *testing.T) {
		h := buildHandler(t, &testService{}, nil, nil)
		query := `{ item(id: "a") { id } }`
		first := doGraphQL(t, h, query, nil, nil)
		second := doGraphQL(t, h, query, nil, nil)
		assertJSONData(t, first, `{"item": {"id": "a"}}`)
		assertJSONData(t, second, `{"item": {"id": "a"}}`)
		if string(first.Body) != string(second.Body) {
			t.Fatalf("responses differ:\nfirst:  %s\nsecond: %s", first.Body, second.Body)
		}
	})

	t.Run("operationName selects from cached document and errors match", func(t *testing.T) {
		h := buildHandler(t, &testService{}, nil, nil)
		doc := `query A { ping } query B { featuredItem { id } }`

		respA := doGraphQLNamed(t, h, doc, "A", nil)
		assertJSONData(t, respA, `{"ping": true}`)
		respB := doGraphQLNamed(t, h, doc, "B", nil)
		assertJSONData(t, respB, `{"featuredItem": {"id": "featured"}}`)
		respA2 := doGraphQLNamed(t, h, doc, "A", nil)
		if string(respA.Body) != string(respA2.Body) {
			t.Fatalf("A responses differ:\nfirst:  %s\nsecond: %s", respA.Body, respA2.Body)
		}

		missing := doGraphQLNamed(t, h, doc, "Missing", nil)
		if missing.Status != http.StatusOK || missing.HasData || len(missing.Errors) != 1 {
			t.Fatalf("missing operationName: status=%d data=%v errors=%+v", missing.Status, missing.HasData, missing.Errors)
		}
		missingAgain := doGraphQLNamed(t, h, doc, "Missing", nil)
		if string(missing.Body) != string(missingAgain.Body) {
			t.Fatalf("missing operationName responses differ:\nfirst:  %s\nsecond: %s", missing.Body, missingAgain.Body)
		}
		noName := doGraphQL(t, h, doc, nil, nil)
		if noName.Status != http.StatusOK || noName.HasData || len(noName.Errors) != 1 {
			t.Fatalf("without operationName: status=%d data=%v errors=%+v", noName.Status, noName.HasData, noName.Errors)
		}
	})

	t.Run("directive variables differ", func(t *testing.T) {
		svc := &testService{
			getItem: func(_ context.Context, req *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: req.GetId(), S: "s-" + req.GetId()}}, nil
			},
		}
		h := buildHandler(t, svc, nil, nil)
		query := `query($skip: Boolean!, $inc: Boolean!) {
			item(id: "a") {
				id
				s @skip(if: $skip)
				i32 @include(if: $inc)
			}
		}`
		first := doGraphQL(t, h, query, map[string]any{"skip": true, "inc": true}, nil)
		assertJSONData(t, first, `{"item": {"id": "a", "i32": 0}}`)
		second := doGraphQL(t, h, query, map[string]any{"skip": false, "inc": false}, nil)
		assertJSONData(t, second, `{"item": {"id": "a", "s": "s-a"}}`)
		third := doGraphQL(t, h, query, map[string]any{"skip": false, "inc": true}, nil)
		assertJSONData(t, third, `{"item": {"id": "a", "s": "s-a", "i32": 0}}`)
		fourth := doGraphQL(t, h, query, map[string]any{"skip": true, "inc": false}, nil)
		assertJSONData(t, fourth, `{"item": {"id": "a"}}`)
	})

	t.Run("argument variables differ", func(t *testing.T) {
		h := buildHandler(t, &testService{}, nil, nil)
		query := `query($id: ID!) { item(id: $id) { id } }`
		for _, id := range []string{"a", "b", "a", "c"} {
			resp := doGraphQL(t, h, query, map[string]any{"id": id}, nil)
			assertJSONData(t, resp, fmt.Sprintf(`{"item": {"id": %q}}`, id))
		}
	})

	t.Run("entities representations differ", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		query := `query($reps: [_Any!]!) {
			_entities(representations: $reps) {
				__typename
				... on Review { id body }
			}
		}`
		first := doGraphQL(t, h, query, map[string]any{"reps": []any{
			map[string]any{"__typename": "Review", "id": "r1"},
			map[string]any{"__typename": "Review", "id": "r2"},
		}}, nil)
		assertJSONData(t, first, `{"_entities": [
			{"__typename": "Review", "id": "r1", "body": "b1"},
			{"__typename": "Review", "id": "r2", "body": "b2"}
		]}`)
		second := doGraphQL(t, h, query, map[string]any{"reps": []any{
			map[string]any{"__typename": "Review", "id": "r3"},
		}}, nil)
		assertJSONData(t, second, `{"_entities": [
			{"__typename": "Review", "id": "r3", "body": "b3"}
		]}`)
		third := doGraphQL(t, h, query, map[string]any{"reps": []any{
			map[string]any{"__typename": "Review", "id": "missing"},
			map[string]any{"__typename": "Review", "id": "r1"},
		}}, nil)
		assertJSONData(t, third, `{"_entities": [
			null,
			{"__typename": "Review", "id": "r1", "body": "b1"}
		]}`)
	})
}

func TestQueryCacheInvalidQueriesReturnSameErrors(t *testing.T) {
	h := buildHandler(t, &testService{}, nil, nil)
	for _, query := range []string{`{ item(`, `{ missing }`} {
		first := doGraphQL(t, h, query, nil, nil)
		second := doGraphQL(t, h, query, nil, nil)
		if first.Status != http.StatusOK || first.HasData || len(first.Errors) == 0 {
			t.Fatalf("query %q first response: status=%d data=%v errors=%+v", query, first.Status, first.HasData, first.Errors)
		}
		if string(first.Body) != string(second.Body) {
			t.Fatalf("query %q responses differ:\nfirst:  %s\nsecond: %s", query, first.Body, second.Body)
		}
	}
}

func TestQueryCacheSizeOptionErrors(t *testing.T) {
	server := validItemsServer(t)
	negative := append(defaultOptions(), graphqlconnect.WithQueryCacheSize(-1))
	_, err := graphqlconnect.NewHandler(server, itemsv1graphqlconnect.ItemServiceSubgraph, negative...)
	if err == nil || !strings.Contains(err.Error(), "WithQueryCacheSize") || !strings.Contains(err.Error(), "negative") {
		t.Fatalf("NewHandler negative size error = %v", err)
	}
	mux := http.NewServeMux()
	err = graphqlconnect.Mount(mux, "/graphql", server, itemsv1graphqlconnect.ItemServiceSubgraph, negative...)
	if err == nil || !strings.Contains(err.Error(), "WithQueryCacheSize") || !strings.Contains(err.Error(), "negative") {
		t.Fatalf("Mount negative size error = %v", err)
	}

	duplicate := append(defaultOptions(),
		graphqlconnect.WithQueryCacheSize(1024),
		graphqlconnect.WithQueryCacheSize(2048),
	)
	_, err = graphqlconnect.NewHandler(server, itemsv1graphqlconnect.ItemServiceSubgraph, duplicate...)
	if err == nil || !strings.Contains(err.Error(), "WithQueryCacheSize") || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("NewHandler duplicate option error = %v", err)
	}
	mux = http.NewServeMux()
	err = graphqlconnect.Mount(mux, "/graphql", server, itemsv1graphqlconnect.ItemServiceSubgraph, duplicate...)
	if err == nil || !strings.Contains(err.Error(), "WithQueryCacheSize") || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("Mount duplicate option error = %v", err)
	}
}

func TestQueryCacheConcurrentRequests(t *testing.T) {
	svc := &testService{
		getItem: func(_ context.Context, req *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
			return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: req.GetId(), S: "s-" + req.GetId()}}, nil
		},
	}

	const variantCount = 24
	sharedQuery := `query Concurrent($id: ID!, $show: Boolean!) {
		item(id: $id) { id s @include(if: $show) }
	}`
	variants := make([]string, variantCount)
	for i := range variants {
		variants[i] = fmt.Sprintf(`{ item(id: "v%02d") { id } }`, i)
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
	opts := append(defaultOptions(), graphqlconnect.WithQueryCacheSize(16*maxLen))
	h := buildHandler(t, svc, nil, opts)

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
					want = map[string]any{"data": map[string]any{"item": map[string]any{"id": id}}}
				}
				payload := map[string]any{"query": query}
				if vars != nil {
					payload["variables"] = vars
				}
				body, err := json.Marshal(payload)
				if err != nil {
					errs <- fmt.Sprintf("marshal request: %v", err)
					continue
				}
				req := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					errs <- fmt.Sprintf("status = %d; body=%s", rec.Code, rec.Body)
					continue
				}
				var got any
				dec := json.NewDecoder(bytes.NewReader(rec.Body.Bytes()))
				dec.UseNumber()
				if err := dec.Decode(&got); err != nil {
					errs <- fmt.Sprintf("decode response %s: %v", rec.Body, err)
					continue
				}
				if !reflect.DeepEqual(got, want) {
					errs <- fmt.Sprintf("response mismatch\ngot:  %s\nwant: %v", rec.Body, want)
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Error(msg)
	}

	t.Run("merged fields", func(t *testing.T) {
		svc := &testService{
			getItem: func(_ context.Context, req *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: req.GetId(), S: "s-" + req.GetId(), I32: 7}}, nil
			},
		}
		h := buildHandler(t, svc, nil, nil)
		query := `query Merged($id: ID!, $show: Boolean!) {
			item(id: $id) { id s @include(if: $show) i32 }
			item(id: $id) { __typename }
		}`
		runConcurrentQueryRequests(t, h, 16, 30, func(g, it int) (string, map[string]any, any) {
			id := fmt.Sprintf("m%d-%d", g, it)
			show := (g+it)%2 == 0
			item := map[string]any{"id": id, "i32": json.Number("7"), "__typename": "Item"}
			if show {
				item["s"] = "s-" + id
			}
			return query, map[string]any{"id": id, "show": show}, map[string]any{"data": map[string]any{"item": item}}
		})
	})

	t.Run("named and inline fragments with directives", func(t *testing.T) {
		svc := &testService{
			getItem: func(_ context.Context, req *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: req.GetId(), S: "s-" + req.GetId(), I32: 7}}, nil
			},
		}
		h := buildHandler(t, svc, nil, nil)
		query := `query Fragments($id: ID!, $includeFragment: Boolean!, $skipInline: Boolean!) {
			item(id: $id) {
				...ItemCore @include(if: $includeFragment)
				... on Item @skip(if: $skipInline) { i32 __typename }
			}
		}
		fragment ItemCore on Item { id s }`
		states := []struct {
			includeFragment bool
			skipInline      bool
		}{
			{includeFragment: true, skipInline: false},
			{includeFragment: true, skipInline: true},
			{includeFragment: false, skipInline: false},
		}
		runConcurrentQueryRequests(t, h, 16, 30, func(g, it int) (string, map[string]any, any) {
			id := fmt.Sprintf("f%d-%d", g, it)
			state := states[(g+it)%len(states)]
			item := map[string]any{}
			if state.includeFragment {
				item["id"] = id
				item["s"] = "s-" + id
			}
			if !state.skipInline {
				item["i32"] = json.Number("7")
				item["__typename"] = "Item"
			}
			return query, map[string]any{"id": id, "includeFragment": state.includeFragment, "skipInline": state.skipInline},
				map[string]any{"data": map[string]any{"item": item}}
		})
	})

	t.Run("variable defaults, list and object arguments, multiple roots", func(t *testing.T) {
		svc := &testService{
			getItem: func(_ context.Context, req *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: req.GetId(), S: "s-" + req.GetId()}}, nil
			},
			previewItem: func(_ context.Context, req *itemsv1.CreateItemRequest) (*itemsv1.CreateItemResponse, error) {
				notes := make([]string, 0, len(req.GetDetailList()))
				for _, detail := range req.GetDetailList() {
					notes = append(notes, detail.GetNote())
				}
				return &itemsv1.CreateItemResponse{Item: &itemsv1.Item{
					Id: req.GetId(),
					S:  strings.Join(req.GetTags(), ",") + "|" + strings.Join(notes, ","),
				}}, nil
			},
		}
		h := buildHandler(t, svc, nil, nil)
		query := `query Preview(
			$id: ID! = "default-id"
			$tags: [String!] = ["a", "b"]
			$details: [DetailInput!] = [{note: "default-note"}]
		) {
			one: item(id: $id) { id s }
			two: previewItem(id: $id, tags: $tags, detailList: $details, scores: [1, 2, 3]) {
				item { id s }
			}
		}`
		runConcurrentQueryRequests(t, h, 16, 30, func(g, it int) (string, map[string]any, any) {
			id := "default-id"
			tags := "a,b"
			note := "default-note"
			var vars map[string]any
			if (g+it)%3 != 0 {
				id = fmt.Sprintf("p%d-%d", g, it)
				tag1 := fmt.Sprintf("t%d", g)
				tag2 := fmt.Sprintf("t%d", it)
				note = fmt.Sprintf("n%d-%d", g, it)
				tags = tag1 + "," + tag2
				vars = map[string]any{
					"id":      id,
					"tags":    []any{tag1, tag2},
					"details": []any{map[string]any{"note": note}},
				}
			}
			want := map[string]any{"data": map[string]any{
				"one": map[string]any{"id": id, "s": "s-" + id},
				"two": map[string]any{"item": map[string]any{"id": id, "s": tags + "|" + note}},
			}}
			return query, vars, want
		})
	})

	t.Run("entities representations variable", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		query := `query Entities($reps: [_Any!]!) {
			_entities(representations: $reps) {
				... on Review { id body }
			}
		}`
		runConcurrentQueryRequests(t, h, 12, 30, func(g, it int) (string, map[string]any, any) {
			id := fmt.Sprintf("r%d", (g+it)%3+1)
			body := fmt.Sprintf("b%d", (g+it)%3+1)
			reps := []any{map[string]any{"__typename": "Review", "id": id}}
			return query, map[string]any{"reps": reps},
				map[string]any{"data": map[string]any{"_entities": []any{map[string]any{"id": id, "body": body}}}}
		})
	})
}

func runConcurrentQueryRequests(t *testing.T, h http.Handler, goroutines, iterations int, build func(g, it int) (string, map[string]any, any)) {
	t.Helper()
	var wg sync.WaitGroup
	errs := make(chan string, goroutines*iterations)
	for g := 0; g < goroutines; g++ {
		g := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := 0; it < iterations; it++ {
				query, vars, want := build(g, it)
				payload := map[string]any{"query": query}
				if vars != nil {
					payload["variables"] = vars
				}
				body, err := json.Marshal(payload)
				if err != nil {
					errs <- fmt.Sprintf("marshal request: %v", err)
					continue
				}
				req := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					errs <- fmt.Sprintf("status = %d; body=%s", rec.Code, rec.Body)
					continue
				}
				var got any
				dec := json.NewDecoder(bytes.NewReader(rec.Body.Bytes()))
				dec.UseNumber()
				if err := dec.Decode(&got); err != nil {
					errs <- fmt.Sprintf("decode response %s: %v", rec.Body, err)
					continue
				}
				if !reflect.DeepEqual(got, want) {
					errs <- fmt.Sprintf("response mismatch\ngot:  %s\nwant: %v", rec.Body, want)
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Error(msg)
	}
}
