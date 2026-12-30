package graphqlconnect_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	federationv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1"
	itemsv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1"
)

func TestIndependentRPCsRunConcurrently(t *testing.T) {
	t.Run("root fields", func(t *testing.T) {
		barrier := newTwoWayBarrier()
		svc := &testService{
			getItem: func(_ context.Context, req *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				if err := barrier.wait(); err != nil {
					return nil, connect.NewError(connect.CodeUnavailable, err.Error())
				}
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: req.GetId()}}, nil
			},
		}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `{ a: item(id: "a") { id } b: item(id: "b") { id } }`, nil, nil)
		assertJSONData(t, resp, `{"a": {"id": "a"}, "b": {"id": "b"}}`)
	})

	t.Run("entity lookup keys", func(t *testing.T) {
		barrier := newTwoWayBarrier()
		svc := newTestFederationService()
		svc.getReviewFunc = func(_ context.Context, req *federationv1.GetReviewRequest) (*federationv1.GetReviewResponse, error) {
			if err := barrier.wait(); err != nil {
				return nil, connect.NewError(connect.CodeUnavailable, err.Error())
			}
			return &federationv1.GetReviewResponse{Review: svc.reviews[req.GetId()]}, nil
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "Review", id: "r1"},
				{__typename: "Review", id: "r2"}
			]) { ... on Review { id } }
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [{"id": "r1"}, {"id": "r2"}]}`)
	})

	t.Run("per-parent RPC field", func(t *testing.T) {
		barrier := newTwoWayBarrier()
		svc := newTestFederationService()
		svc.listTeamsFunc = func(context.Context, *federationv1.ListTeamsRequest) (*federationv1.ListTeamsResponse, error) {
			return &federationv1.ListTeamsResponse{Teams: []*federationv1.Team{{
				Id:        "t1",
				ReviewIds: []string{"r1", "r2"},
			}}}, nil
		}
		svc.relatedReviewsFunc = func(_ context.Context, req *federationv1.RelatedReviewsRequest) (*federationv1.RelatedReviewsResponse, error) {
			if err := barrier.wait(); err != nil {
				return nil, connect.NewError(connect.CodeUnavailable, err.Error())
			}
			return &federationv1.RelatedReviewsResponse{Reviews: []*federationv1.Review{svc.reviews[req.GetReviewId()]}}, nil
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			teams { reviewList { id relatedReviews(limit: 1) { id } } }
		}`, nil, nil)
		assertJSONData(t, resp, `{"teams": [
			{"reviewList": [
				{"id": "r1", "relatedReviews": [{"id": "r1"}]},
				{"id": "r2", "relatedReviews": [{"id": "r2"}]}
			]}
		]}`)
	})
}

func TestRPCPanicsWithOneOrMultipleTasks(t *testing.T) {
	panicOn := func(id string, value any) *testService {
		return &testService{
			getItem: func(_ context.Context, req *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				if req.GetId() == id {
					panic(value)
				}
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: req.GetId()}}, nil
			},
		}
	}

	t.Run("single task", func(t *testing.T) {
		h := buildHandler(t, panicOn("x", "single boom"), nil, nil)
		recovered := callHandlerRecover(t, h, `{ item(id: "x") { id } }`)
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "single boom") || !strings.Contains(err.Error(), "goroutine") {
			t.Fatalf("recovered = %v, want panic with single boom and stack", recovered)
		}
	})

	t.Run("single task abort", func(t *testing.T) {
		h := buildHandler(t, panicOn("x", http.ErrAbortHandler), nil, nil)
		if recovered := callHandlerRecover(t, h, `{ item(id: "x") { id } }`); recovered != http.ErrAbortHandler {
			t.Fatalf("recovered = %v, want http.ErrAbortHandler", recovered)
		}
	})

	t.Run("last task", func(t *testing.T) {
		h := buildHandler(t, panicOn("second", "last boom"), nil, nil)
		recovered := callHandlerRecover(t, h, `{ first: item(id: "first") { id } second: item(id: "second") { id } }`)
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "last boom") || !strings.Contains(err.Error(), "goroutine") {
			t.Fatalf("recovered = %v, want panic with last boom and stack", recovered)
		}
	})

	t.Run("last task abort", func(t *testing.T) {
		h := buildHandler(t, panicOn("second", http.ErrAbortHandler), nil, nil)
		recovered := callHandlerRecover(t, h, `{ first: item(id: "first") { id } second: item(id: "second") { id } }`)
		if recovered != http.ErrAbortHandler {
			t.Fatalf("recovered = %v, want http.ErrAbortHandler", recovered)
		}
	})

	t.Run("background task", func(t *testing.T) {
		h := buildHandler(t, panicOn("first", "first boom"), nil, nil)
		recovered := callHandlerRecover(t, h, `{ first: item(id: "first") { id } second: item(id: "second") { id } }`)
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "first boom") || !strings.Contains(err.Error(), "goroutine") {
			t.Fatalf("recovered = %v, want panic with first boom and stack", recovered)
		}
	})

	t.Run("background task abort", func(t *testing.T) {
		h := buildHandler(t, panicOn("first", http.ErrAbortHandler), nil, nil)
		recovered := callHandlerRecover(t, h, `{ first: item(id: "first") { id } second: item(id: "second") { id } }`)
		if recovered != http.ErrAbortHandler {
			t.Fatalf("recovered = %v, want http.ErrAbortHandler", recovered)
		}
	})

	t.Run("single entity lookup", func(t *testing.T) {
		svc := newTestFederationService()
		svc.getReviewFunc = func(context.Context, *federationv1.GetReviewRequest) (*federationv1.GetReviewResponse, error) {
			panic("entity boom")
		}
		h := buildFederationHandler(t, svc, nil)
		recovered := callHandlerRecover(t, h, `{
			_entities(representations: [{__typename: "Review", id: "r1"}]) { ... on Review { id } }
		}`)
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "entity boom") || !strings.Contains(err.Error(), "goroutine") {
			t.Fatalf("recovered = %v, want panic with entity boom and stack", recovered)
		}
	})

	t.Run("single entity lookup abort", func(t *testing.T) {
		svc := newTestFederationService()
		svc.getReviewFunc = func(context.Context, *federationv1.GetReviewRequest) (*federationv1.GetReviewResponse, error) {
			panic(http.ErrAbortHandler)
		}
		h := buildFederationHandler(t, svc, nil)
		recovered := callHandlerRecover(t, h, `{
			_entities(representations: [{__typename: "Review", id: "r1"}]) { ... on Review { id } }
		}`)
		if recovered != http.ErrAbortHandler {
			t.Fatalf("recovered = %v, want http.ErrAbortHandler", recovered)
		}
	})
}
