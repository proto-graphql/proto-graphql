package benchmarks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func serveJSON(t *testing.T, h http.Handler, body []byte) (int, any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var out any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v\n%s", err, rec.Body.String())
	}
	return rec.Code, out
}

func assertSameJSON(t *testing.T, name string, want, got any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		wantJSON, _ := json.MarshalIndent(want, "", "  ")
		gotJSON, _ := json.MarshalIndent(got, "", "  ")
		t.Fatalf("%s JSON mismatch\nwant: %s\ngot:  %s", name, wantJSON, gotJSON)
	}
}

func TestHandlersReturnSameJSON(t *testing.T) {
	reviews := newReviewsFixture()
	batch := newBatchFixture()
	reviewsHandlers := map[string]http.Handler{
		"graphqlconnect":  reviews.graphqlconnect,
		"gqlgen-cached":   reviews.gqlgenCached,
		"gqlgen-uncached": reviews.gqlgenUncached,
		"gqlgen-connect":  reviews.gqlgenConnect,
	}
	batchHandlers := map[string]http.Handler{
		"graphqlconnect":  batch.graphqlconnect,
		"gqlgen-cached":   batch.gqlgenCached,
		"gqlgen-uncached": batch.gqlgenUncached,
		"gqlgen-connect":  batch.gqlgenConnect,
	}

	cases := []struct {
		name     string
		handlers map[string]http.Handler
		body     []byte
	}{
		{"single object", reviewsHandlers, singleObjectBody()},
		{"mutation", reviewsHandlers, mutationBody()},
		{"variables", reviewsHandlers, variablesBody()},
		{"service sdl", reviewsHandlers, serviceSDLBody()},
	}
	for _, n := range []int{10, 100, 1000} {
		cases = append(cases, struct {
			name     string
			handlers map[string]http.Handler
			body     []byte
		}{fmt.Sprintf("list N=%d", n), reviewsHandlers, listBody(n)})
	}
	for _, n := range []int{1, 10, 100} {
		cases = append(cases,
			struct {
				name     string
				handlers map[string]http.Handler
				body     []byte
			}{fmt.Sprintf("entities get N=%d", n), reviewsHandlers, entitiesReviewBody(n)},
			struct {
				name     string
				handlers map[string]http.Handler
				body     []byte
			}{fmt.Sprintf("entities batch N=%d", n), batchHandlers, entitiesReviewBody(n)},
			struct {
				name     string
				handlers map[string]http.Handler
				body     []byte
			}{fmt.Sprintf("user reviews N=%d", n), reviewsHandlers, entitiesUserBody(n)},
		)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, want := serveJSON(t, tc.handlers["graphqlconnect"], tc.body)
			obj, ok := want.(map[string]any)
			if !ok {
				t.Fatalf("response is %T, want object", want)
			}
			if errs, ok := obj["errors"]; ok && errs != nil && !reflect.DeepEqual(errs, []any{}) {
				t.Fatalf("graphqlconnect returned errors: %v", errs)
			}
			if _, ok := obj["data"]; !ok {
				t.Fatalf("graphqlconnect response has no data: %v", obj)
			}
			for name, h := range tc.handlers {
				if name == "graphqlconnect" {
					continue
				}
				_, got := serveJSON(t, h, tc.body)
				assertSameJSON(t, name, want, got)
			}
		})
	}
}
