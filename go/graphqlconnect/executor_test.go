package graphqlconnect_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	itemsv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1/itemsv1connect"
)

type testPanicError struct {
	msg string
}

func (e *testPanicError) Error() string { return e.msg }

func TestPanicStackPropagation(t *testing.T) {
	t.Run("error panic keeps errors.Is and errors.As", func(t *testing.T) {
		sentinel := &testPanicError{msg: "sentinel error"}
		svc := &testService{
			getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				panic(fmt.Errorf("wrapped: %w", sentinel))
			},
		}
		h := buildHandler(t, svc, nil, nil)
		body, _ := jsonMarshal(map[string]any{"query": `{ item(id: "x") { id } }`})
		req := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			h.ServeHTTP(rec, req)
		}()
		err, ok := recovered.(error)
		if !ok {
			t.Fatalf("recovered = %T %v, want error", recovered, recovered)
		}
		if !errors.Is(err, sentinel) {
			t.Fatalf("errors.Is failed: %v", err)
		}
		var target *testPanicError
		if !errors.As(err, &target) || target != sentinel {
			t.Fatalf("errors.As = %v, want sentinel", target)
		}
		if !strings.Contains(err.Error(), "goroutine") {
			t.Fatalf("panic error does not contain stack: %v", err)
		}
	})

	t.Run("ErrAbortHandler is not wrapped", func(t *testing.T) {
		svc := &testService{
			getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				panic(http.ErrAbortHandler)
			},
		}
		h := buildHandler(t, svc, nil, nil)
		body, _ := jsonMarshal(map[string]any{"query": `{ item(id: "x") { id } }`})
		req := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			h.ServeHTTP(rec, req)
		}()
		if recovered != http.ErrAbortHandler {
			t.Fatalf("recovered = %v, want http.ErrAbortHandler", recovered)
		}
	})

	t.Run("multiple panics use first field in query order", func(t *testing.T) {
		svc := &testService{
			getItem: func(_ context.Context, req *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				panic("panic-" + req.GetId())
			},
		}
		h := buildHandler(t, svc, nil, nil)
		body, _ := jsonMarshal(map[string]any{"query": `{ first: item(id: "first") { id } second: item(id: "second") { id } }`})
		req := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			h.ServeHTTP(rec, req)
		}()
		err, ok := recovered.(error)
		if !ok {
			t.Fatalf("recovered = %T %v, want error", recovered, recovered)
		}
		if !strings.Contains(err.Error(), "panic-first") || strings.Contains(err.Error(), "panic-second") {
			t.Fatalf("panic = %v, want first field panic", err)
		}
	})
}

func TestMutationContinuesAfterFailures(t *testing.T) {
	t.Run("nullable field failure keeps later fields", func(t *testing.T) {
		doc := generatedItemsIR(t)
		for _, f := range doc.Mutation {
			if f.Name == "createItem" {
				f.Type.Nullable = true
			}
		}
		svc := &testService{
			createItem: func(_ context.Context, req *itemsv1.CreateItemRequest) (*itemsv1.CreateItemResponse, error) {
				if req.GetId() == "a" {
					return nil, connect.NewError(connect.CodeInvalidArgument, "bad a")
				}
				return &itemsv1.CreateItemResponse{Item: &itemsv1.Item{Id: req.GetId()}}, nil
			},
		}
		server := connect.NewServer()
		itemsv1connect.RegisterItemServiceHandler(server, svc)
		h, err := graphqlconnect.NewHandler(server, subgraphFromIR(t, doc), defaultOptions()...)
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}
		resp := doGraphQL(t, h, `mutation {
			a: createItem(input: { id: "a" }) { item { id } }
			b: createItem(input: { id: "b" }) { item { id } }
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"a": null, "b": {"item": {"id": "b"}}}`)
		if len(svc.createRequests) != 2 {
			t.Fatalf("create requests = %d, want 2", len(svc.createRequests))
		}
		if len(resp.Errors) != 1 || pathStrings(resp.Errors[0].Path)[0] != "a" {
			t.Fatalf("errors = %+v", resp.Errors)
		}
	})

	t.Run("non-null root failure nulls data but runs later fields", func(t *testing.T) {
		svc := &testService{
			createItem: func(_ context.Context, req *itemsv1.CreateItemRequest) (*itemsv1.CreateItemResponse, error) {
				if req.GetId() == "a" {
					return nil, connect.NewError(connect.CodeInvalidArgument, "bad a")
				}
				return &itemsv1.CreateItemResponse{Item: &itemsv1.Item{Id: req.GetId()}}, nil
			},
		}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `mutation {
			a: createItem(input: { id: "a" }) { item { id } }
			b: createItem(input: { id: "b" }) { item { id } }
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(svc.createRequests) != 2 || svc.createRequests[0].GetId() != "a" || svc.createRequests[1].GetId() != "b" {
			t.Fatalf("create requests = %+v, want both a and b", svc.createRequests)
		}
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions["code"] != "INVALID_ARGUMENT" {
			t.Fatalf("errors = %+v", resp.Errors)
		}
	})
}

func TestIntrospectionErrorKeepsOtherFields(t *testing.T) {
	h := buildHandler(t, &testService{}, nil, nil)
	resp := doGraphQL(t, h, `{ ping __schema { types { name } } }`, nil, nil)
	assertJSONDataOnly(t, resp, `{"ping": true, "__schema": null}`)
	if len(resp.Errors) != 1 || !strings.Contains(resp.Errors[0].Message, "introspection") {
		t.Fatalf("errors = %+v", resp.Errors)
	}
	if got := pathStrings(resp.Errors[0].Path); len(got) != 1 || got[0] != "__schema" {
		t.Fatalf("path = %v", got)
	}
}
