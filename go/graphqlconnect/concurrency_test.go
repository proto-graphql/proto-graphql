package graphqlconnect_test

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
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

func TestConcurrentRPCsBehindNonRPCPaths(t *testing.T) {
	t.Run("sibling non-RPC fields", func(t *testing.T) {
		barrier := newTwoWayBarrier()
		svc := newTestFederationService()
		svc.listTeamsFunc = func(context.Context, *federationv1.ListTeamsRequest) (*federationv1.ListTeamsResponse, error) {
			return &federationv1.ListTeamsResponse{Teams: []*federationv1.Team{{
				Id:      "t1",
				Members: []*federationv1.Member{{Id: "m1", UserId: "u1"}},
				Lead:    &federationv1.Lead{},
			}}}, nil
		}
		svc.recentReviewsFunc = func(_ context.Context, req *federationv1.RecentReviewsByUserRequest) (*federationv1.RecentReviewsByUserResponse, error) {
			if err := barrier.wait(); err != nil {
				return nil, connect.NewError(connect.CodeUnavailable, err.Error())
			}
			return &federationv1.RecentReviewsByUserResponse{Reviews: []*federationv1.Review{{Id: "recent-" + req.GetUserId()}}}, nil
		}
		svc.checkLeadFunc = func(context.Context, *federationv1.CheckLeadRequest) (*federationv1.CheckLeadResponse, error) {
			if err := barrier.wait(); err != nil {
				return nil, connect.NewError(connect.CodeUnavailable, err.Error())
			}
			return &federationv1.CheckLeadResponse{Status: federationv1.Color_COLOR_RED}, nil
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			teams {
				members { user { recentReviews { id } } }
				lead { statusCheck }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{"teams": [{
			"members": [{"user": {"recentReviews": [{"id": "recent-u1"}]}}],
			"lead": {"statusCheck": "RED"}
		}]}`)
	})

	runEntityPair := func(t *testing.T, query string, variables any) {
		t.Helper()
		barrier := newTwoWayBarrier()
		svc := newTestFederationService()
		svc.getReviewFunc = func(_ context.Context, req *federationv1.GetReviewRequest) (*federationv1.GetReviewResponse, error) {
			if err := barrier.wait(); err != nil {
				return nil, connect.NewError(connect.CodeUnavailable, err.Error())
			}
			return &federationv1.GetReviewResponse{Review: svc.reviews[req.GetId()]}, nil
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, query, variables, nil)
		assertJSONData(t, resp, `{"x": [{"id": "r1"}], "y": [{"id": "r2"}]}`)
	}

	t.Run("_entities literal representations", func(t *testing.T) {
		runEntityPair(t, `{
			x: _entities(representations: [{__typename: "Review", id: "r1"}]) { ... on Review { id } }
			y: _entities(representations: [{__typename: "Review", id: "r2"}]) { ... on Review { id } }
		}`, nil)
	})

	t.Run("_entities variable representations", func(t *testing.T) {
		runEntityPair(t, `query($a: [_Any!]!, $b: [_Any!]!) {
			x: _entities(representations: $a) { ... on Review { id } }
			y: _entities(representations: $b) { ... on Review { id } }
		}`, map[string]any{
			"a": []any{map[string]any{"__typename": "Review", "id": "r1"}},
			"b": []any{map[string]any{"__typename": "Review", "id": "r2"}},
		})
	})

	t.Run("_entities variable list elements", func(t *testing.T) {
		runEntityPair(t, `query($a: _Any!, $b: _Any!) {
			x: _entities(representations: [$a]) { ... on Review { id } }
			y: _entities(representations: [$b]) { ... on Review { id } }
		}`, map[string]any{
			"a": map[string]any{"__typename": "Review", "id": "r1"},
			"b": map[string]any{"__typename": "Review", "id": "r2"},
		})
	})

	t.Run("_entities and root RPC", func(t *testing.T) {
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
			ents: _entities(representations: [{__typename: "Review", id: "r1"}]) { ... on Review { id } }
			rev: review(id: "r2") { id }
		}`, nil, nil)
		assertJSONData(t, resp, `{"ents": [{"id": "r1"}], "rev": {"id": "r2"}}`)
	})

	t.Run("key-only entities", func(t *testing.T) {
		barrier := newTwoWayBarrier()
		svc := newTestFederationService()
		svc.recentReviewsFunc = func(_ context.Context, req *federationv1.RecentReviewsByUserRequest) (*federationv1.RecentReviewsByUserResponse, error) {
			if err := barrier.wait(); err != nil {
				return nil, connect.NewError(connect.CodeUnavailable, err.Error())
			}
			return &federationv1.RecentReviewsByUserResponse{Reviews: []*federationv1.Review{{Id: "recent-" + req.GetUserId()}}}, nil
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			x: _entities(representations: [{__typename: "User", id: "u1"}]) { ... on User { recentReviews { id } } }
			y: _entities(representations: [{__typename: "User", id: "u2"}]) { ... on User { recentReviews { id } } }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"x": [{"recentReviews": [{"id": "recent-u1"}]}],
			"y": [{"recentReviews": [{"id": "recent-u2"}]}]
		}`)
	})

	t.Run("batch lookup root fields", func(t *testing.T) {
		barrier := newTwoWayBarrier()
		svc := newTestFederationService()
		svc.productReviewsFunc = func(context.Context, *federationv1.ListReviewsByProductRequest) (*federationv1.ListReviewsByProductResponse, error) {
			if err := barrier.wait(); err != nil {
				return nil, connect.NewError(connect.CodeUnavailable, err.Error())
			}
			return &federationv1.ListReviewsByProductResponse{}, nil
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			a: product(id: 1) { reviews { id } }
			b: product(id: 2) { reviews { id } }
		}`, nil, nil)
		assertJSONData(t, resp, `{"a": {"reviews": []}, "b": {"reviews": []}}`)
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
	twoTasks := func(panicID string, value any) (*testService, *atomic.Int32, *atomic.Int32) {
		var firstCalls, secondCalls atomic.Int32
		svc := &testService{
			getItem: func(_ context.Context, req *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				switch req.GetId() {
				case "first":
					firstCalls.Add(1)
					if panicID == "first" {
						panic(value)
					}
				case "second":
					secondCalls.Add(1)
					if panicID == "second" {
						panic(value)
					}
				}
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: req.GetId()}}, nil
			},
		}
		return svc, &firstCalls, &secondCalls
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
		svc, firstCalls, _ := twoTasks("second", "last boom")
		h := buildHandler(t, svc, nil, nil)
		recovered := callHandlerRecover(t, h, `{ first: item(id: "first") { id } second: item(id: "second") { id } }`)
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "last boom") || !strings.Contains(err.Error(), "goroutine") {
			t.Fatalf("recovered = %v, want panic with last boom and stack", recovered)
		}
		if got := firstCalls.Load(); got != 1 {
			t.Fatalf("first RPC calls = %d, want 1", got)
		}
	})

	t.Run("last task abort", func(t *testing.T) {
		svc, firstCalls, _ := twoTasks("second", http.ErrAbortHandler)
		h := buildHandler(t, svc, nil, nil)
		recovered := callHandlerRecover(t, h, `{ first: item(id: "first") { id } second: item(id: "second") { id } }`)
		if recovered != http.ErrAbortHandler {
			t.Fatalf("recovered = %v, want http.ErrAbortHandler", recovered)
		}
		if got := firstCalls.Load(); got != 1 {
			t.Fatalf("first RPC calls = %d, want 1", got)
		}
	})

	t.Run("background task", func(t *testing.T) {
		svc, _, secondCalls := twoTasks("first", "first boom")
		h := buildHandler(t, svc, nil, nil)
		recovered := callHandlerRecover(t, h, `{ first: item(id: "first") { id } second: item(id: "second") { id } }`)
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "first boom") || !strings.Contains(err.Error(), "goroutine") {
			t.Fatalf("recovered = %v, want panic with first boom and stack", recovered)
		}
		if got := secondCalls.Load(); got != 1 {
			t.Fatalf("second RPC calls = %d, want 1", got)
		}
	})

	t.Run("background task abort", func(t *testing.T) {
		svc, _, secondCalls := twoTasks("first", http.ErrAbortHandler)
		h := buildHandler(t, svc, nil, nil)
		recovered := callHandlerRecover(t, h, `{ first: item(id: "first") { id } second: item(id: "second") { id } }`)
		if recovered != http.ErrAbortHandler {
			t.Fatalf("recovered = %v, want http.ErrAbortHandler", recovered)
		}
		if got := secondCalls.Load(); got != 1 {
			t.Fatalf("second RPC calls = %d, want 1", got)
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

	t.Run("panic with non-concurrent sibling", func(t *testing.T) {
		svc := newTestFederationService()
		svc.getReviewFunc = func(context.Context, *federationv1.GetReviewRequest) (*federationv1.GetReviewResponse, error) {
			panic("review boom")
		}
		var codecCalls atomic.Int32
		codec := funcCodec{
			encode: func(fd protoreflect.FieldDescriptor, v protoreflect.Value) (any, error) {
				codecCalls.Add(1)
				return graphqlconnect.Int64String.Encode(fd, v)
			},
			decode: func(fd protoreflect.FieldDescriptor, v any) (protoreflect.Value, error) {
				codecCalls.Add(1)
				return graphqlconnect.Int64String.Decode(fd, v)
			},
		}
		h := buildFederationHandlerWithOptions(t, svc, optionsWithInt64(codec)...)
		recovered := callHandlerRecover(t, h, `{
			review(id: "r1") { id }
			key: _entities(representations: [{__typename: "Owner", id: 1}]) { ... on Owner { id } }
		}`)
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "review boom") || !strings.Contains(err.Error(), "goroutine") {
			t.Fatalf("recovered = %v, want panic with review boom and stack", recovered)
		}
		if codecCalls.Load() == 0 {
			t.Fatal("non-concurrent sibling did not run after panicking RPC")
		}
	})
}
