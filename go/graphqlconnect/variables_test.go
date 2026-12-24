package graphqlconnect_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"

	itemsv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1"
)

func TestStrictVariableValidation(t *testing.T) {
	invalidCases := []struct {
		name  string
		query string
		vars  map[string]any
	}{
		{name: "int string", query: `query($v: Int) { previewItem(id: "x", i32: $v) { item { id } } }`, vars: map[string]any{"v": "5"}},
		{name: "int fraction", query: `query($v: Int) { previewItem(id: "x", i32: $v) { item { id } } }`, vars: map[string]any{"v": json.Number("1.5")}},
		{name: "int exponent fraction", query: `query($v: Int) { previewItem(id: "x", i32: $v) { item { id } } }`, vars: map[string]any{"v": json.Number("1e-1")}},
		{name: "int high", query: `query($v: Int) { previewItem(id: "x", i32: $v) { item { id } } }`, vars: map[string]any{"v": json.Number("2147483648")}},
		{name: "int low", query: `query($v: Int) { previewItem(id: "x", i32: $v) { item { id } } }`, vars: map[string]any{"v": json.Number("-2147483649")}},
		{name: "int bool", query: `query($v: Int) { previewItem(id: "x", i32: $v) { item { id } } }`, vars: map[string]any{"v": true}},
		{name: "float string", query: `query($v: Float) { previewItem(id: "x", f: $v) { item { id } } }`, vars: map[string]any{"v": "1.5"}},
		{name: "float bool", query: `query($v: Float) { previewItem(id: "x", f: $v) { item { id } } }`, vars: map[string]any{"v": true}},
		{name: "string number", query: `query($v: String) { previewItem(id: "x", s: $v) { item { id } } }`, vars: map[string]any{"v": json.Number("123")}},
		{name: "string bool", query: `query($v: String) { previewItem(id: "x", s: $v) { item { id } } }`, vars: map[string]any{"v": true}},
		{name: "boolean string", query: `query($v: Boolean) { previewItem(id: "x", b: $v) { item { id } } }`, vars: map[string]any{"v": "true"}},
		{name: "boolean number", query: `query($v: Boolean) { previewItem(id: "x", b: $v) { item { id } } }`, vars: map[string]any{"v": json.Number("1")}},
		{name: "id bool", query: `query($v: ID = "d") { previewItem(id: $v) { item { id } } }`, vars: map[string]any{"v": true}},
		{name: "id object", query: `query($v: ID = "d") { previewItem(id: $v) { item { id } } }`, vars: map[string]any{"v": map[string]any{"a": 1}}},
		{name: "id fraction", query: `query($v: ID = "d") { previewItem(id: $v) { item { id } } }`, vars: map[string]any{"v": json.Number("1.5")}},
		{name: "enum invalid", query: `query($v: Status) { previewItem(id: "x", status: $v) { item { id } } }`, vars: map[string]any{"v": "NOPE"}},
		{name: "enum number", query: `query($v: Status) { previewItem(id: "x", status: $v) { item { id } } }`, vars: map[string]any{"v": json.Number("1")}},
		{name: "input not object", query: `mutation M($input: CreateItemRequestInput!) { createItem(input: $input) { item { id } } }`, vars: map[string]any{"input": "x"}},
		{name: "input unknown field", query: `mutation M($input: CreateItemRequestInput!) { createItem(input: $input) { item { id } } }`, vars: map[string]any{"input": map[string]any{"id": "x", "nope": 1}}},
		{name: "input missing required", query: `mutation M($input: CreateItemRequestInput!) { createItem(input: $input) { item { id } } }`, vars: map[string]any{"input": map[string]any{"s": "x"}}},
		{name: "input nested wrong type", query: `mutation M($input: CreateItemRequestInput!) { createItem(input: $input) { item { id } } }`, vars: map[string]any{"input": map[string]any{"id": "x", "details": map[string]any{"note": json.Number("1")}}}},
		{name: "input field wrong type", query: `mutation M($input: CreateItemRequestInput!) { createItem(input: $input) { item { id } } }`, vars: map[string]any{"input": map[string]any{"id": "x", "i32": "5"}}},
		{name: "list wrong element", query: `query($tags: [String!]) { previewItem(id: "x", tags: $tags) { item { id } } }`, vars: map[string]any{"tags": []any{json.Number("1")}}},
		{name: "list null element", query: `query($tags: [String!]) { previewItem(id: "x", tags: $tags) { item { id } } }`, vars: map[string]any{"tags": []any{nil}}},
		{name: "non-null variable null", query: `query($id: ID!) { item(id: $id) { id } }`, vars: map[string]any{"id": nil}},
		{name: "non-null variable missing", query: `query($id: ID!) { item(id: $id) { id } }`, vars: map[string]any{}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &testService{}
			h := buildHandler(t, svc, nil, nil)
			resp := doGraphQL(t, h, tc.query, tc.vars, nil)
			if resp.Status != http.StatusOK {
				t.Fatalf("status = %d", resp.Status)
			}
			if resp.HasData || strings.Contains(string(resp.Body), `"data"`) {
				t.Fatalf("invalid variable response must omit data: %s", resp.Body)
			}
			if len(resp.Errors) == 0 {
				t.Fatalf("expected errors; body=%s", resp.Body)
			}
			if len(svc.previewRequests) != 0 || len(svc.createRequests) != 0 || svc.getItemCallCount != 0 {
				t.Fatalf("RPC was called despite invalid variable")
			}
		})
	}

	t.Run("valid values and coercion", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `query($i: Int, $f: Float, $s: String, $b: Boolean, $id: ID = "d", $e: Status, $tags: [String!]) {
			previewItem(id: $id, i32: $i, f: $f, s: $s, b: $b, status: $e, tags: $tags) { item { id } }
		}`, map[string]any{
			"i":    json.Number("5"),
			"f":    json.Number("1.5"),
			"s":    "hi",
			"b":    true,
			"id":   json.Number("42"),
			"e":    "OPEN",
			"tags": "one",
		}, nil)
		assertNoErrors(t, resp)
		req := svc.previewRequests[0]
		if req.GetI32() != 5 || req.GetF() != 1.5 || req.GetS() != "hi" || !req.GetB() ||
			req.GetId() != "42" || req.GetStatus() != itemsv1.Status_STATUS_OPEN ||
			len(req.GetTags()) != 1 || req.GetTags()[0] != "one" {
			t.Fatalf("converted request = %+v", req)
		}
	})

	t.Run("valid input object", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `mutation M($input: CreateItemRequestInput!) {
			createItem(input: $input) { item { id } }
		}`, map[string]any{
			"input": map[string]any{"id": "x", "details": map[string]any{"note": "n"}, "tags": []any{"a", "b"}},
		}, nil)
		assertNoErrors(t, resp)
		req := svc.createRequests[0]
		if req.GetId() != "x" || req.GetDetails().GetNote() != "n" || len(req.GetTags()) != 2 {
			t.Fatalf("converted input = %+v", req)
		}
	})

	t.Run("nullable variable null is accepted", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `query($v: Int) { previewItem(id: "x", i32: $v) { item { id } } }`, map[string]any{"v": nil}, nil)
		assertNoErrors(t, resp)
	})

	t.Run("mutation does not run earlier fields on invalid variable", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `mutation M($s: String) {
			a: createItem(input: { id: "a" }) { item { id } }
			b: createItem(input: { id: "b", s: $s }) { item { id } }
		}`, map[string]any{"s": json.Number("123")}, nil)
		if resp.HasData || len(resp.Errors) == 0 {
			t.Fatalf("response = %s", resp.Body)
		}
		if len(svc.createRequests) != 0 {
			t.Fatalf("mutation RPCs ran despite invalid variable")
		}
	})

	t.Run("custom scalar accepts any value", func(t *testing.T) {
		var seen any
		codec := funcCodec{
			encode: func(protoreflect.FieldDescriptor, protoreflect.Value) (any, error) { return "0", nil },
			decode: func(_ protoreflect.FieldDescriptor, v any) (protoreflect.Value, error) {
				seen = v
				return protoreflect.ValueOfInt64(7), nil
			},
		}
		svc := &testService{}
		h := buildHandler(t, svc, nil, optionsWithInt64(codec))
		resp := doGraphQL(t, h, `query($v: Int64) { previewItem(id: "x", i64: $v) { item { id } } }`, map[string]any{"v": map[string]any{"a": 1}}, nil)
		assertNoErrors(t, resp)
		seenMap, ok := seen.(map[string]any)
		if !ok || fmt.Sprint(seenMap["a"]) != "1" {
			t.Fatalf("codec saw %#v", seen)
		}
		if svc.previewRequests[0].GetI64() != 7 {
			t.Fatalf("i64 = %d", svc.previewRequests[0].GetI64())
		}
	})

	t.Run("variable default preserves raw custom scalar literal", func(t *testing.T) {
		var seen []string
		codec := funcCodec{
			encode: func(protoreflect.FieldDescriptor, protoreflect.Value) (any, error) { return "0", nil },
			decode: func(_ protoreflect.FieldDescriptor, v any) (protoreflect.Value, error) {
				seen = append(seen, fmt.Sprint(v))
				return protoreflect.ValueOfInt64(0), nil
			},
		}
		h := buildHandler(t, &testService{}, nil, optionsWithInt64(codec))
		resp := doGraphQL(t, h, `query($v: Int64 = 1.10) { previewItem(id: "x", i64: $v) { item { id } } }`, nil, nil)
		assertNoErrors(t, resp)
		resp = doGraphQL(t, h, `{ previewItem(id: "x", i64: 1.10) { item { id } } }`, nil, nil)
		assertNoErrors(t, resp)
		if len(seen) != 2 || seen[0] != "1.10" || seen[1] != "1.10" {
			t.Fatalf("codec saw %v, want 1.10 for default and literal", seen)
		}
	})

	t.Run("literal int string is rejected", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `{ previewItem(id: "x", i32: "5") { item { id } } }`, nil, nil)
		if resp.HasData || len(resp.Errors) == 0 || len(svc.previewRequests) != 0 {
			t.Fatalf("response=%s requests=%d", resp.Body, len(svc.previewRequests))
		}
	})
}
