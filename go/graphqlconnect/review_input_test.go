package graphqlconnect_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	itemsv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1/itemsv1connect"
)

type funcCodec struct {
	encode func(protoreflect.FieldDescriptor, protoreflect.Value) (any, error)
	decode func(protoreflect.FieldDescriptor, any) (protoreflect.Value, error)
}

func (c funcCodec) Encode(fd protoreflect.FieldDescriptor, v protoreflect.Value) (any, error) {
	return c.encode(fd, v)
}

func (c funcCodec) Decode(fd protoreflect.FieldDescriptor, v any) (protoreflect.Value, error) {
	return c.decode(fd, v)
}

func optionsWithInt64(codec graphqlconnect.ScalarCodec) []graphqlconnect.Option {
	return []graphqlconnect.Option{
		graphqlconnect.WithScalar("Int64", codec),
		graphqlconnect.WithScalar("Byte", graphqlconnect.ByteBase64),
		graphqlconnect.WithScalar("DateTime", graphqlconnect.DateTimeISO8601),
	}
}

func optionsWithDateTime(codec graphqlconnect.ScalarCodec) []graphqlconnect.Option {
	return []graphqlconnect.Option{
		graphqlconnect.WithScalar("Int64", graphqlconnect.Int64String),
		graphqlconnect.WithScalar("Byte", graphqlconnect.ByteBase64),
		graphqlconnect.WithScalar("DateTime", codec),
	}
}

func TestRuntimeNonNullInputErrors(t *testing.T) {
	t.Run("argument null", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `query($id: ID = "x") { item(id: $id) { id } }`, map[string]any{"id": nil}, nil)
		assertJSONDataOnly(t, resp, `{"item": null}`)
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil {
			t.Fatalf("errors = %+v", resp.Errors)
		}
		if got := pathStrings(resp.Errors[0].Path); len(got) != 1 || got[0] != "item" {
			t.Fatalf("path = %v", got)
		}
		if svc.getItemCallCount != 0 {
			t.Fatalf("RPC called despite null non-null argument")
		}
	})

	t.Run("input object field null", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `mutation M($id: ID = "x") {
			createItem(input: { id: $id }) { item { id } }
		}`, map[string]any{"id": nil}, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(svc.createRequests) != 0 {
			t.Fatalf("RPC called despite null input field")
		}
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil {
			t.Fatalf("errors = %+v", resp.Errors)
		}
	})

	t.Run("input argument null", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `mutation M($input: CreateItemRequestInput = { id: "x" }) {
			createItem(input: $input) { item { id } }
		}`, map[string]any{"input": nil}, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(svc.createRequests) != 0 {
			t.Fatalf("RPC called despite null input argument")
		}
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil {
			t.Fatalf("errors = %+v", resp.Errors)
		}
	})

	t.Run("nested input field null", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `mutation M($note: String = "x") {
			createItem(input: { id: "x", details: { note: $note } }) { item { id } }
		}`, map[string]any{"note": nil}, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(svc.createRequests) != 0 {
			t.Fatalf("RPC called despite null nested input field")
		}
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil {
			t.Fatalf("errors = %+v", resp.Errors)
		}
	})

	t.Run("nested input field in list null", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `mutation M($note: String = "x") {
			createItem(input: { id: "x", detailList: [{ note: $note }] }) { item { id } }
		}`, map[string]any{"note": nil}, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(svc.createRequests) != 0 {
			t.Fatalf("RPC called despite null nested list field")
		}
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil {
			t.Fatalf("errors = %+v", resp.Errors)
		}
	})

	t.Run("list element null", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `mutation M($tag: String = "x") {
			createItem(input: { id: "x", tags: [$tag] }) { item { id } }
		}`, map[string]any{"tag": nil}, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(svc.createRequests) != 0 {
			t.Fatalf("RPC called despite null list element")
		}
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil {
			t.Fatalf("errors = %+v", resp.Errors)
		}
	})
}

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

func TestListElementErrorPaths(t *testing.T) {
	query := `{ item(id: "c") { id contents { __typename ... on Money { currency } ... on Detail { note } } } }`

	t.Run("valid repeated squash union", func(t *testing.T) {
		svc := &testService{
			getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{
					Id: "c",
					Contents: []*itemsv1.Content{
						{Content: &itemsv1.Content_Money{Money: &itemsv1.Money{Currency: "USD"}}},
						{Content: &itemsv1.Content_Detail{Detail: &itemsv1.Detail{Note: "n"}}},
					},
				}}, nil
			},
		}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, query, nil, nil)
		assertJSONData(t, resp, `{"item": {"id": "c", "contents": [{"__typename": "Money", "currency": "USD"}, {"__typename": "Detail", "note": "n"}]}}`)
	})

	t.Run("unset element reports index path", func(t *testing.T) {
		svc := &testService{
			getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{
					Id: "c",
					Contents: []*itemsv1.Content{
						{Content: &itemsv1.Content_Detail{Detail: &itemsv1.Detail{Note: "n"}}},
						{},
						{Content: &itemsv1.Content_Money{Money: &itemsv1.Money{Currency: "USD"}}},
					},
				}}, nil
			},
		}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, query, nil, nil)
		assertJSONDataOnly(t, resp, `{"item": {"id": "c", "contents": null}}`)
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil {
			t.Fatalf("errors = %+v", resp.Errors)
		}
		if got := pathStrings(resp.Errors[0].Path); len(got) != 3 || got[0] != "item" || got[1] != "contents" || got[2] != "1" {
			t.Fatalf("path = %v, want item.contents[1]", got)
		}
	})

	t.Run("conversion error reports index path", func(t *testing.T) {
		doc := generatedItemsIR(t)
		for _, u := range doc.Unions {
			if u.Name != "Content" {
				continue
			}
			members := u.Members[:0]
			for _, m := range u.Members {
				if m.Type != "Money" {
					members = append(members, m)
				}
			}
			u.Members = members
		}
		svc := &testService{
			getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{
					Id: "c",
					Contents: []*itemsv1.Content{
						{Content: &itemsv1.Content_Detail{Detail: &itemsv1.Detail{Note: "n"}}},
						{Content: &itemsv1.Content_Money{Money: &itemsv1.Money{Currency: "USD"}}},
					},
				}}, nil
			},
		}
		server := connect.NewServer()
		itemsv1connect.RegisterItemServiceHandler(server, svc)
		h, err := graphqlconnect.NewHandler(server, subgraphFromIR(t, doc), defaultOptions()...)
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}
		resp := doGraphQL(t, h, `{ item(id: "c") { id contents { ... on Detail { note } } } }`, nil, nil)
		assertJSONDataOnly(t, resp, `{"item": {"id": "c", "contents": null}}`)
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil {
			t.Fatalf("errors = %+v", resp.Errors)
		}
		if got := pathStrings(resp.Errors[0].Path); len(got) != 3 || got[0] != "item" || got[1] != "contents" || got[2] != "1" {
			t.Fatalf("path = %v, want item.contents[1]", got)
		}
	})
}

func TestCodecReturnValidation(t *testing.T) {
	t.Run("decode wrong int width", func(t *testing.T) {
		codec := funcCodec{
			encode: func(protoreflect.FieldDescriptor, protoreflect.Value) (any, error) { return "0", nil },
			decode: func(protoreflect.FieldDescriptor, any) (protoreflect.Value, error) {
				return protoreflect.ValueOfInt32(1), nil
			},
		}
		svc := &testService{}
		h := buildHandler(t, svc, nil, optionsWithInt64(codec))
		resp := doGraphQL(t, h, `{ previewItem(id: "x", i64: "1") { item { id } } }`, nil, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(svc.previewRequests) != 0 {
			t.Fatalf("RPC called despite invalid codec value")
		}
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil || !strings.Contains(resp.Errors[0].Message, "invalid value") {
			t.Fatalf("errors = %+v", resp.Errors)
		}
	})

	t.Run("decode empty value", func(t *testing.T) {
		codec := funcCodec{
			encode: func(protoreflect.FieldDescriptor, protoreflect.Value) (any, error) { return "0", nil },
			decode: func(protoreflect.FieldDescriptor, any) (protoreflect.Value, error) {
				return protoreflect.Value{}, nil
			},
		}
		svc := &testService{}
		h := buildHandler(t, svc, nil, optionsWithInt64(codec))
		resp := doGraphQL(t, h, `{ previewItem(id: "x", i64: "1") { item { id } } }`, nil, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(svc.previewRequests) != 0 || len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil {
			t.Fatalf("requests=%d errors=%+v", len(svc.previewRequests), resp.Errors)
		}
	})

	t.Run("decode wrapper inner wrong width", func(t *testing.T) {
		codec := funcCodec{
			encode: func(protoreflect.FieldDescriptor, protoreflect.Value) (any, error) { return "0", nil },
			decode: func(protoreflect.FieldDescriptor, any) (protoreflect.Value, error) {
				return protoreflect.ValueOfInt32(1), nil
			},
		}
		svc := &testService{}
		h := buildHandler(t, svc, nil, optionsWithInt64(codec))
		resp := doGraphQL(t, h, `{ previewItem(id: "x", wI64: "1") { item { id } } }`, nil, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(svc.previewRequests) != 0 || len(resp.Errors) != 1 {
			t.Fatalf("requests=%d errors=%+v", len(svc.previewRequests), resp.Errors)
		}
	})

	t.Run("decode wrong message type", func(t *testing.T) {
		codec := funcCodec{
			encode: func(protoreflect.FieldDescriptor, protoreflect.Value) (any, error) { return "", nil },
			decode: func(protoreflect.FieldDescriptor, any) (protoreflect.Value, error) {
				return protoreflect.ValueOfMessage((&itemsv1.Item{}).ProtoReflect()), nil
			},
		}
		svc := &testService{}
		h := buildHandler(t, svc, nil, optionsWithDateTime(codec))
		resp := doGraphQL(t, h, `{ previewItem(id: "x", ts: "2023-11-14T22:13:20Z") { item { id } } }`, nil, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(svc.previewRequests) != 0 || len(resp.Errors) != 1 {
			t.Fatalf("requests=%d errors=%+v", len(svc.previewRequests), resp.Errors)
		}
	})

	t.Run("encode unencodable value is a field error in mutation", func(t *testing.T) {
		codec := funcCodec{
			encode: func(protoreflect.FieldDescriptor, protoreflect.Value) (any, error) {
				return make(chan int), nil
			},
			decode: func(fd protoreflect.FieldDescriptor, v any) (protoreflect.Value, error) {
				return graphqlconnect.Int64String.Decode(fd, v)
			},
		}
		svc := &testService{
			createItem: func(_ context.Context, req *itemsv1.CreateItemRequest) (*itemsv1.CreateItemResponse, error) {
				return &itemsv1.CreateItemResponse{Item: &itemsv1.Item{
					Id:   req.GetId(),
					WI64: wrapperspb.Int64(1),
				}}, nil
			},
		}
		server := connect.NewServer()
		itemsv1connect.RegisterItemServiceHandler(server, svc)
		h, err := graphqlconnect.NewHandler(server, itemsv1graphqlconnectItemSubgraph(), optionsWithInt64(codec)...)
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}
		resp := doGraphQL(t, h, `mutation {
			a: createItem(input: { id: "a" }) { item { id wI64 } }
			b: createItem(input: { id: "b" }) { item { id } }
		}`, nil, nil)
		if resp.Status != http.StatusOK {
			t.Fatalf("status = %d, body=%s", resp.Status, resp.Body)
		}
		assertJSONDataOnly(t, resp, `{"a": {"item": {"id": "a", "wI64": null}}, "b": {"item": {"id": "b"}}}`)
		if len(svc.createRequests) != 2 {
			t.Fatalf("create requests = %d, want 2", len(svc.createRequests))
		}
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil {
			t.Fatalf("errors = %+v", resp.Errors)
		}
		if got := pathStrings(resp.Errors[0].Path); len(got) != 3 || got[0] != "a" || got[1] != "item" || got[2] != "wI64" {
			t.Fatalf("path = %v", got)
		}
	})

	t.Run("encode panic propagates", func(t *testing.T) {
		codec := funcCodec{
			encode: func(protoreflect.FieldDescriptor, protoreflect.Value) (any, error) {
				panic("encode panic")
			},
			decode: func(protoreflect.FieldDescriptor, any) (protoreflect.Value, error) {
				return protoreflect.ValueOfInt64(0), nil
			},
		}
		svc := &testService{
			getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: "x", WI64: wrapperspb.Int64(1)}}, nil
			},
		}
		server := connect.NewServer()
		itemsv1connect.RegisterItemServiceHandler(server, svc)
		h, err := graphqlconnect.NewHandler(server, itemsv1graphqlconnectItemSubgraph(), optionsWithInt64(codec)...)
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}
		recovered := callHandlerRecover(t, h, `{ item(id: "x") { id wI64 } }`)
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "encode panic") || !strings.Contains(err.Error(), "goroutine") {
			t.Fatalf("recovered = %v, want encode panic with stack", recovered)
		}
	})

	t.Run("decode panic propagates before RPC", func(t *testing.T) {
		codec := funcCodec{
			encode: func(protoreflect.FieldDescriptor, protoreflect.Value) (any, error) { return "0", nil },
			decode: func(protoreflect.FieldDescriptor, any) (protoreflect.Value, error) {
				panic("decode panic")
			},
		}
		svc := &testService{}
		server := connect.NewServer()
		itemsv1connect.RegisterItemServiceHandler(server, svc)
		h, err := graphqlconnect.NewHandler(server, itemsv1graphqlconnectItemSubgraph(), optionsWithInt64(codec)...)
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}
		recovered := callHandlerRecover(t, h, `{ previewItem(id: "x", i64: "1") { item { id } } }`)
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "decode panic") {
			t.Fatalf("recovered = %v, want decode panic", recovered)
		}
		if len(svc.previewRequests) != 0 {
			t.Fatalf("RPC called despite decode panic")
		}
	})
}

func callHandlerRecover(t *testing.T, h http.Handler, query string) any {
	t.Helper()
	body, _ := jsonMarshal(map[string]any{"query": query})
	req := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		h.ServeHTTP(rec, req)
	}()
	return recovered
}
