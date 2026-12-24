package graphqlconnect_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestHTTPMethodNotAllowed(t *testing.T) {
	h := buildHandler(t, &testService{}, nil, nil)
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		resp := doRequest(t, h, method, "application/json", []byte(`{"query":"{ ping }"}`), nil)
		if resp.Status != http.StatusMethodNotAllowed {
			t.Fatalf("%s status = %d, want 405", method, resp.Status)
		}
		if resp.Header.Get("Allow") != "POST" {
			t.Fatalf("%s Allow = %q, want POST", method, resp.Header.Get("Allow"))
		}
		if resp.Header.Get("Content-Type") != "application/json" {
			t.Fatalf("%s Content-Type = %q", method, resp.Header.Get("Content-Type"))
		}
		if len(resp.Errors) != 1 || resp.HasData {
			t.Fatalf("%s body = %s, want single error without data", method, resp.Body)
		}
	}
}

func TestHTTPUnsupportedMediaType(t *testing.T) {
	h := buildHandler(t, &testService{}, nil, nil)
	body := []byte(`{"query":"{ ping }"}`)
	for _, ct := range []string{"", "text/plain", "application/graphql", "application/jsonx"} {
		resp := doRequest(t, h, http.MethodPost, ct, body, nil)
		if resp.Status != http.StatusUnsupportedMediaType {
			t.Fatalf("Content-Type %q status = %d, want 415; body=%s", ct, resp.Status, resp.Body)
		}
		if resp.Header.Get("Content-Type") != "application/json" {
			t.Fatalf("Content-Type %q response header = %q", ct, resp.Header.Get("Content-Type"))
		}
		if len(resp.Errors) != 1 || resp.HasData {
			t.Fatalf("body = %s", resp.Body)
		}
	}
	resp := doRequest(t, h, http.MethodPost, "application/json; charset=utf-8", body, nil)
	if resp.Status != http.StatusOK {
		t.Fatalf("application/json with parameter status = %d, body=%s", resp.Status, resp.Body)
	}
}

func TestHTTPBadRequest(t *testing.T) {
	h := buildHandler(t, &testService{}, nil, nil)
	cases := []struct {
		name string
		body string
	}{
		{name: "empty", body: ``},
		{name: "invalid json", body: `{"query":`},
		{name: "array body", body: `[{"query":"{ ping }"}]`},
		{name: "scalar body", body: `"query"`},
		{name: "missing query", body: `{}`},
		{name: "query not string", body: `{"query": 1}`},
		{name: "query null", body: `{"query": null}`},
		{name: "variables array", body: `{"query":"{ ping }","variables":[]}`},
		{name: "variables string", body: `{"query":"{ ping }","variables":"x"}`},
		{name: "operationName number", body: `{"query":"{ ping }","operationName":1}`},
		{name: "trailing data", body: `{"query":"{ ping }"} {}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := doRequest(t, h, http.MethodPost, "application/json", []byte(tc.body), nil)
			if resp.Status != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", resp.Status, resp.Body)
			}
			if resp.Header.Get("Content-Type") != "application/json" {
				t.Fatalf("Content-Type = %q", resp.Header.Get("Content-Type"))
			}
			if len(resp.Errors) != 1 || resp.Errors[0].Message == "" || resp.HasData {
				t.Fatalf("body = %s, want one error without data", resp.Body)
			}
			var raw map[string]any
			if err := json.Unmarshal(resp.Body, &raw); err != nil {
				t.Fatalf("body is not JSON: %v", err)
			}
			if _, ok := raw["data"]; ok {
				t.Fatalf("error response must not include data: %s", resp.Body)
			}
		})
	}

	// null variables and operationName are allowed; extensions are ignored.
	resp := doRequest(t, h, http.MethodPost, "application/json",
		[]byte(`{"query":"{ ping }","variables":null,"operationName":null,"extensions":{"x":1}}`), nil)
	if resp.Status != http.StatusOK || len(resp.Errors) != 0 {
		t.Fatalf("null optional fields status=%d errors=%+v body=%s", resp.Status, resp.Errors, resp.Body)
	}
}

func TestGraphQLSyntaxAndValidationErrors(t *testing.T) {
	h := buildHandler(t, &testService{}, nil, nil)
	cases := []struct {
		name  string
		query string
		vars  map[string]any
	}{
		{name: "syntax", query: `{ item(`},
		{name: "unknown field", query: `{ missing }`},
		{name: "undefined variable", query: `query($id: ID!) { item(id: $id) { id } }`},
		{name: "wrong variable type", query: `query($id: ID!) { item(id: $id) { id } }`, vars: map[string]any{"id": map[string]any{"a": 1}}},
		{name: "wrong argument type", query: `{ item(id: { a: 1 }) { id } }`},
		{name: "subscription not in schema", query: `subscription { ping }`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := doGraphQL(t, h, tc.query, tc.vars, nil)
			if resp.Status != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.Status)
			}
			if resp.HasData {
				t.Fatalf("response unexpectedly has data: %s", resp.Body)
			}
			if len(resp.Errors) == 0 {
				t.Fatalf("expected errors; body=%s", resp.Body)
			}
			if strings.Contains(string(resp.Body), `"data"`) {
				t.Fatalf("error response must omit data: %s", resp.Body)
			}
		})
	}
}

func TestIntrospectionError(t *testing.T) {
	h := buildHandler(t, &testService{}, nil, nil)
	for _, query := range []string{
		`{ __schema { types { name } } }`,
		`{ __type(name: "Item") { name } }`,
	} {
		resp := doGraphQL(t, h, query, nil, nil)
		if resp.Status != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.Status)
		}
		if len(resp.Errors) != 1 {
			t.Fatalf("query %s errors = %+v, want 1", query, resp.Errors)
		}
		if !strings.Contains(strings.ToLower(resp.Errors[0].Message), "introspection") {
			t.Fatalf("message = %q, want introspection mention", resp.Errors[0].Message)
		}
		if resp.Errors[0].Extensions != nil {
			t.Fatalf("extensions = %v, want nil", resp.Errors[0].Extensions)
		}
		if len(resp.Errors[0].Path) != 1 {
			t.Fatalf("path = %v", resp.Errors[0].Path)
		}
	}
}

func TestHTTPResponseContentType(t *testing.T) {
	h := buildHandler(t, &testService{}, nil, nil)
	resp := doGraphQL(t, h, `{ ping }`, nil, nil)
	assertNoErrors(t, resp)
	if resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("Content-Type = %q", resp.Header.Get("Content-Type"))
	}
	if resp.HasData == false {
		t.Fatalf("missing data key: %s", resp.Body)
	}
}
