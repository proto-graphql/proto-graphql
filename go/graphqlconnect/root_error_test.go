package graphqlconnect_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect/v2"

	itemsv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1"
)

func TestRootNullReportsFirstNonNullFailure(t *testing.T) {
	t.Run("query reports first non-null root failure", func(t *testing.T) {
		var calls atomic.Int32
		svc := &testService{
			listItems: func(context.Context, *itemsv1.ListItemsRequest) (*itemsv1.ListItemsResponse, error) {
				calls.Add(1)
				return &itemsv1.ListItemsResponse{Items: []*itemsv1.Item{{Id: "x", RequiredStatus: itemsv1.Status_STATUS_UNSPECIFIED}}}, nil
			},
		}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `{ a: items { requiredStatus } b: items { requiredStatus } }`, nil, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "a.0.requiredStatus" {
			t.Fatalf("path = %s, want a.0.requiredStatus", got)
		}
		if calls.Load() != 2 {
			t.Fatalf("ListItems calls = %d, want 2", calls.Load())
		}
	})

	t.Run("nullable root error is suppressed when data is null", func(t *testing.T) {
		svc := &testService{
			getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: "x", RequiredStatus: itemsv1.Status_STATUS_UNSPECIFIED}}, nil
			},
			listItems: func(context.Context, *itemsv1.ListItemsRequest) (*itemsv1.ListItemsResponse, error) {
				return &itemsv1.ListItemsResponse{Items: []*itemsv1.Item{{Id: "y", RequiredStatus: itemsv1.Status_STATUS_UNSPECIFIED}}}, nil
			},
		}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `{ a: item(id: "x") { requiredStatus } b: items { requiredStatus } }`, nil, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "b.0.requiredStatus" {
			t.Fatalf("path = %s, want b.0.requiredStatus", got)
		}
	})

	t.Run("mutation runs later fields and reports first failure", func(t *testing.T) {
		svc := &testService{
			createItem: func(_ context.Context, req *itemsv1.CreateItemRequest) (*itemsv1.CreateItemResponse, error) {
				return nil, connect.NewError(connect.CodeInvalidArgument, "bad-"+req.GetId())
			},
		}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `mutation {
			a: createItem(input: {id: "a"}) { item { id } }
			b: createItem(input: {id: "b"}) { item { id } }
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "a" {
			t.Fatalf("path = %s, want a", got)
		}
		if resp.Errors[0].Message != "bad-a" {
			t.Fatalf("message = %q, want bad-a", resp.Errors[0].Message)
		}
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.createRequests) != 2 || svc.createRequests[0].GetId() != "a" || svc.createRequests[1].GetId() != "b" {
			t.Fatalf("create requests = %+v, want a then b", svc.createRequests)
		}
	})
}
