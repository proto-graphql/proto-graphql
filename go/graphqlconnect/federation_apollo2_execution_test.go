package graphqlconnect_test

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	federationv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1/federationv1connect"
)

func TestApollo2NonBatchRPCFieldErrorsFollowParentOrder(t *testing.T) {
	svc := newTestFederationService()
	svc.recentReviewsFunc = func(_ context.Context, req *federationv1.RecentReviewsByUserRequest) (*federationv1.RecentReviewsByUserResponse, error) {
		return nil, connect.NewError(connect.CodeInvalidArgument, "bad user")
	}
	h := buildApollo2FederationHandler(t, svc, nil)
	resp := doGraphQL(t, h, `{
		_entities(representations: [
			{__typename: "User", id: "42"},
			{__typename: "User", id: "43"}
		]) { ... on User { recentReviews { id } } }
	}`, nil, nil)
	assertJSONDataOnly(t, resp, `{"_entities": [
		{"recentReviews": null},
		{"recentReviews": null}
	]}`)
	if len(resp.Errors) != 2 {
		t.Fatalf("errors = %+v, want 2", resp.Errors)
	}
	for i, want := range []string{"_entities.0.recentReviews", "_entities.1.recentReviews"} {
		if got := strings.Join(pathStrings(resp.Errors[i].Path), "."); got != want {
			t.Fatalf("error[%d] path = %s, want %s", i, got, want)
		}
	}
}

func TestApollo2LocalParentBatchFieldWithArgsAndUnsetKey(t *testing.T) {
	svc := newTestFederationService()
	h := buildApollo2FederationHandler(t, svc, nil)
	resp := doGraphQL(t, h, `{
		_entities(representations: [
			{__typename: "Review", id: "r1"},
			{__typename: "Review", id: "r2"},
			{__typename: "Review", id: "r3"}
		]) {
			... on Review { id reviewsByRegion(limit: 1) { id } }
		}
	}`, nil, nil)
	assertJSONData(t, resp, `{"_entities": [
		{"id": "r1", "reviewsByRegion": {"id": "r1"}},
		{"id": "r2", "reviewsByRegion": null},
		{"id": "r3", "reviewsByRegion": {"id": "r3"}}
	]}`)
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if len(svc.regionCalls) != 1 {
		t.Fatalf("BatchGetReviewsByRegion calls = %+v, want 1", svc.regionCalls)
	}
	call := svc.regionCalls[0]
	if strings.Join(call.regions, ",") != "us,eu" {
		t.Fatalf("regions = %v, want us,eu", call.regions)
	}
	if call.limit == nil || *call.limit != 1 {
		t.Fatalf("limit = %v, want 1", call.limit)
	}
}

func TestApollo2BindingCopiesProtoValues(t *testing.T) {
	svc := newTestFederationService()
	h := buildApollo2FederationHandler(t, svc, nil)
	resp := doGraphQL(t, h, `{
		_entities(representations: [
			{__typename: "Review", id: "r1"},
			{__typename: "Review", id: "r2"},
			{__typename: "Review", id: "r3"}
		]) {
			... on Review { id byColors { id } }
		}
	}`, nil, nil)
	assertJSONData(t, resp, `{"_entities": [
		{"id": "r1", "byColors": [{"id": "r1"}]},
		{"id": "r2", "byColors": [{"id": "r2"}]},
		{"id": "r3", "byColors": [{"id": "r3"}]}
	]}`)
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if len(svc.colorCalls) != 3 {
		t.Fatalf("ListReviewsByColor calls = %+v, want 3", svc.colorCalls)
	}
	byID := map[string]colorCall{}
	for _, call := range svc.colorCalls {
		byID[call.reviewID] = call
	}
	r1, ok := byID["r1"]
	if !ok || r1.color != federationv1.Color_COLOR_UNSPECIFIED ||
		fmt.Sprint(r1.colors) != fmt.Sprint([]federationv1.Color{
			federationv1.Color_COLOR_UNSPECIFIED,
			federationv1.Color_COLOR_BLUE,
			federationv1.Color_COLOR_RED,
		}) {
		t.Fatalf("r1 color call = %+v, want unspecified, blue, red", r1)
	}
	r2, ok := byID["r2"]
	if !ok || r2.color != federationv1.Color_COLOR_BLUE || len(r2.colors) != 0 {
		t.Fatalf("r2 color call = %+v, want ignored blue", r2)
	}
	r3, ok := byID["r3"]
	if !ok || r3.color != federationv1.Color_COLOR_GREEN || len(r3.colors) != 0 {
		t.Fatalf("r3 color call = %+v, want green", r3)
	}
}

func TestApollo2CustomScalarKeys(t *testing.T) {
	t.Run("uint64 max key with named encode and reference", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandlerWithOptions(t, svc, namedKeyOptions()...)
		resp := doGraphQL(t, h, `{ review(id: "rbig") { bigItem { id label } } }`, nil, nil)
		assertJSONData(t, resp, `{"review": {"bigItem": {
			"id": "18446744073709551615",
			"label": "big-max"
		}}}`)
		resp = doGraphQL(t, h, `{
			_entities(representations: [{__typename: "BigItem", id: "18446744073709551615"}]) {
				... on BigItem { id label }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [{
			"id": "18446744073709551615",
			"label": "big-max"
		}]}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.batchBigItemsCalls) != 2 {
			t.Fatalf("BatchGetBigItems calls = %v, want 2", svc.batchBigItemsCalls)
		}
		for _, call := range svc.batchBigItemsCalls {
			if len(call) != 1 || call[0] != math.MaxUint64 {
				t.Fatalf("BatchGetBigItems call = %v, want [%d]", call, uint64(math.MaxUint64))
			}
		}
	})

	t.Run("negative integer key", func(t *testing.T) {
		svc := newTestFederationService()
		svc.getTeamFunc = func(context.Context, *federationv1.GetTeamRequest) (*federationv1.GetTeamResponse, error) {
			return &federationv1.GetTeamResponse{Team: &federationv1.Team{
				Id:      "t1",
				Members: []*federationv1.Member{{Id: "m1", ProductId: -3}},
			}}, nil
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [{__typename: "Product", id: -3}]) {
				... on Product { id name }
			}
			team(id: "t1") { members { product { id name } } }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"_entities": [{"id": -3, "name": "p-neg"}],
			"team": {"members": [{"product": {"id": -3, "name": "p-neg"}}]}
		}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.batchProductsCalls) != 2 {
			t.Fatalf("BatchGetProducts calls = %v, want 2", svc.batchProductsCalls)
		}
		for _, call := range svc.batchProductsCalls {
			if fmt.Sprint(call) != "[-3]" {
				t.Fatalf("BatchGetProducts call = %v, want [-3]", call)
			}
		}
	})
}

func TestApollo2EntitiesInlineListWithVariable(t *testing.T) {
	svc := newTestFederationService()
	h := buildApollo2FederationHandler(t, svc, nil)
	resp := doGraphQL(t, h, `query($id: ID!) {
		_entities(representations: [{__typename: "Review", id: $id}]) {
			... on Review { id body }
		}
	}`, map[string]any{"id": "r1"}, nil)
	assertJSONData(t, resp, `{"_entities": [{"id": "r1", "body": "b1"}]}`)
}

func TestApollo2BatchFieldResolution(t *testing.T) {
	t.Run("grouped batch field collects across nested lists", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			teams {
				members {
					user {
						id
						reviews { id body }
					}
				}
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{"teams": [
			{"members": [
				{"user": {"id": "u1", "reviews": [{"id": "r2", "body": "b2"}, {"id": "r1", "body": "b1"}]}},
				{"user": {"id": "u2", "reviews": [{"id": "r4", "body": "b4"}, {"id": "r3", "body": "b3"}]}}
			]},
			{"members": [
				{"user": {"id": "u1", "reviews": [{"id": "r2", "body": "b2"}, {"id": "r1", "body": "b1"}]}},
				{"user": {"id": "u3", "reviews": [{"id": "r6", "body": "b6"}, {"id": "r5", "body": "b5"}]}}
			]}
		]}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.userReviewsCalls) != 1 || strings.Join(svc.userReviewsCalls[0], ",") != "u1,u2,u3" {
			t.Fatalf("BatchGetUserReviews calls = %v, want one call with u1,u2,u3", svc.userReviewsCalls)
		}
	})

	t.Run("single batch field missing is null and duplicate errors", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "User", id: "u1"},
				{__typename: "User", id: "nouser"},
				{__typename: "User", id: "ambig"}
			]) {
				... on User { id featuredReview { id } }
			}
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"_entities": [
			{"id": "u1", "featuredReview": {"id": "r2"}},
			{"id": "nouser", "featuredReview": null},
			{"id": "ambig", "featuredReview": null}
		]}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "_entities.2.featuredReview" {
			t.Fatalf("path = %s, want _entities.2.featuredReview", got)
		}
		if !strings.Contains(resp.Errors[0].Message, "multiple") {
			t.Fatalf("message = %q", resp.Errors[0].Message)
		}
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.featuredReviewCalls) != 2 {
			t.Fatalf("BatchGetFeaturedReview calls = %v, want 2 chunks", svc.featuredReviewCalls)
		}
		var gotCalls []string
		for _, call := range svc.featuredReviewCalls {
			gotCalls = append(gotCalls, strings.Join(call, ","))
		}
		sort.Strings(gotCalls)
		if fmt.Sprint(gotCalls) != fmt.Sprint([]string{"ambig", "u1,nouser"}) {
			t.Fatalf("BatchGetFeaturedReview calls = %v", gotCalls)
		}
	})

	t.Run("batch RPC error marks every included parent", func(t *testing.T) {
		svc := newTestFederationService()
		svc.userReviewsFunc = func([]string) ([]*federationv1.Review, error) {
			return nil, connect.NewError(connect.CodeUnavailable, "user reviews down")
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			teams { members { user { id reviews { id } } } }
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"teams": [
			{"members": [{"user": null}, {"user": null}]},
			{"members": [{"user": null}, {"user": null}]}
		]}`)
		if len(resp.Errors) != 4 {
			t.Fatalf("errors = %+v, want 4", resp.Errors)
		}
		paths := map[string]bool{}
		for _, e := range resp.Errors {
			p := strings.Join(pathStrings(e.Path), ".")
			paths[p] = true
			if e.Message != "user reviews down" || e.Extensions["code"] != "UNAVAILABLE" {
				t.Fatalf("error = %+v", e)
			}
		}
		for _, want := range []string{
			"teams.0.members.0.user.reviews",
			"teams.0.members.1.user.reviews",
			"teams.1.members.0.user.reviews",
			"teams.1.members.1.user.reviews",
		} {
			if !paths[want] {
				t.Fatalf("missing error path %s in %v", want, paths)
			}
		}
	})
}

func TestApollo2NonBatchRPCFieldResolution(t *testing.T) {
	t.Run("other subgraph parent calls per parent", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "User", id: "42"},
				{__typename: "User", id: 43}
			]) {
				... on User { recentReviews(limit: 2) { id } }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [
			{"recentReviews": [{"id": "recent-42"}]},
			{"recentReviews": [{"id": "recent-43"}]}
		]}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.recentReviewsCalls) != 2 {
			t.Fatalf("RecentReviewsByUser calls = %+v, want 2", svc.recentReviewsCalls)
		}
		ids := []string{svc.recentReviewsCalls[0].userID, svc.recentReviewsCalls[1].userID}
		sort.Strings(ids)
		if ids[0] != "42" || ids[1] != "43" {
			t.Fatalf("user_id values = %v, want 42 and 43", ids)
		}
		for _, call := range svc.recentReviewsCalls {
			if call.limit == nil || *call.limit != 2 {
				t.Fatalf("limit = %v, want 2", call.limit)
			}
		}
	})

	t.Run("local parent calls per parent and fills bindings", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "Review", id: "r1"},
				{__typename: "Review", id: "r3"}
			]) {
				... on Review { id relatedReviews(limit: 1) { id } }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [
			{"id": "r1", "relatedReviews": [{"id": "r1"}]},
			{"id": "r3", "relatedReviews": [{"id": "r3"}]}
		]}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.relatedReviewsCalls) != 2 {
			t.Fatalf("ListRelatedReviews calls = %+v, want 2", svc.relatedReviewsCalls)
		}
		got := map[string]bool{}
		for _, call := range svc.relatedReviewsCalls {
			got[call.reviewID] = true
			if call.limit == nil || *call.limit != 1 {
				t.Fatalf("limit = %v, want 1", call.limit)
			}
		}
		if !got["r1"] || !got["r3"] {
			t.Fatalf("review ids = %v, want r1 and r3", got)
		}
	})

	t.Run("unset optional parent binding leaves request field unset", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "Review", id: "r1"},
				{__typename: "Review", id: "r2"}
			]) {
				... on Review { id inRegion { id } }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [
			{"id": "r1", "inRegion": [{"id": "r1"}]},
			{"id": "r2", "inRegion": [{"id": "r2"}]}
		]}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.inRegionCalls) != 2 {
			t.Fatalf("ListReviewsInRegion calls = %+v, want 2", svc.inRegionCalls)
		}
		for _, call := range svc.inRegionCalls {
			switch call.reviewID {
			case "r1":
				if call.region == nil || *call.region != "us" {
					t.Fatalf("r1 region = %v, want us", call.region)
				}
			case "r2":
				if call.region != nil {
					t.Fatalf("r2 region = %q, want unset", *call.region)
				}
			default:
				t.Fatalf("unexpected review id %q", call.reviewID)
			}
		}
	})

	t.Run("per-parent calls run concurrently", func(t *testing.T) {
		started := make(chan struct{}, 2)
		release := make(chan struct{})
		var once sync.Once
		svc := newTestFederationService()
		svc.recentReviewsFunc = func(_ context.Context, req *federationv1.RecentReviewsByUserRequest) (*federationv1.RecentReviewsByUserResponse, error) {
			started <- struct{}{}
			once.Do(func() {
				go func() {
					<-started
					<-started
					close(release)
				}()
			})
			select {
			case <-release:
			case <-time.After(2 * time.Second):
				return nil, connect.NewError(connect.CodeDeadlineExceeded, "calls did not run concurrently")
			}
			return &federationv1.RecentReviewsByUserResponse{Reviews: []*federationv1.Review{{Id: "recent-" + req.GetUserId()}}}, nil
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "User", id: "42"},
				{__typename: "User", id: "43"}
			]) { ... on User { recentReviews { id } } }
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [
			{"recentReviews": [{"id": "recent-42"}]},
			{"recentReviews": [{"id": "recent-43"}]}
		]}`)
	})

	t.Run("per-parent abort panic is not wrapped", func(t *testing.T) {
		svc := newTestFederationService()
		svc.recentReviewsFunc = func(context.Context, *federationv1.RecentReviewsByUserRequest) (*federationv1.RecentReviewsByUserResponse, error) {
			panic(http.ErrAbortHandler)
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		query := `{ _entities(representations: [{__typename: "User", id: "42"}]) { ... on User { recentReviews { id } } } }`
		if recovered := callHandlerRecover(t, h, query); recovered != http.ErrAbortHandler {
			t.Fatalf("recovered = %v, want http.ErrAbortHandler", recovered)
		}
	})

	t.Run("per-parent panic propagates with stack", func(t *testing.T) {
		svc := newTestFederationService()
		svc.recentReviewsFunc = func(context.Context, *federationv1.RecentReviewsByUserRequest) (*federationv1.RecentReviewsByUserResponse, error) {
			panic("recent boom")
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		query := `{ _entities(representations: [
			{__typename: "User", id: "42"},
			{__typename: "User", id: "43"}
		]) { ... on User { recentReviews { id } } } }`
		recovered := callHandlerRecover(t, h, query)
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "recent boom") || !strings.Contains(err.Error(), "goroutine") {
			t.Fatalf("recovered = %v, want panic with recent boom and stack", recovered)
		}
	})
}

func TestApollo2FederationInterceptors(t *testing.T) {
	var mu sync.Mutex
	var procedures []string
	ic := func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			mu.Lock()
			procedures = append(procedures, spec.Procedure)
			mu.Unlock()
			return next(ctx, spec, stream)
		}
	}
	svc := newTestFederationService()
	server := connect.NewServer(ic)
	federationv1connect.RegisterFederationServiceHandler(server, svc)
	h := buildApollo2FederationHandler(t, svc, server)

	resp := doGraphQL(t, h, `{
		_entities(representations: [{__typename: "Review", id: "r1"}]) {
			... on Review {
				id
				product { name }
				author { reviews { id } }
			}
		}
	}`, nil, nil)
	assertNoErrors(t, resp)

	mu.Lock()
	defer mu.Unlock()
	counts := map[string]int{}
	for _, p := range procedures {
		counts[p]++
	}
	for _, want := range []string{
		federationv1connect.FederationServiceGetReviewProcedure,
		federationv1connect.FederationServiceBatchGetProductsProcedure,
		federationv1connect.FederationServiceBatchGetUserReviewsProcedure,
	} {
		if counts[want] != 1 {
			t.Fatalf("interceptor saw %q %d times, want 1; all=%v", want, counts[want], procedures)
		}
	}
}

func TestApollo2EntityResolutionConcurrency(t *testing.T) {
	t.Run("get keys run concurrently", func(t *testing.T) {
		svc := newTestFederationService()
		barrier := newTwoWayBarrier()
		svc.getReviewFunc = func(_ context.Context, req *federationv1.GetReviewRequest) (*federationv1.GetReviewResponse, error) {
			if err := barrier.wait(); err != nil {
				return nil, connect.NewError(connect.CodeUnavailable, err.Error())
			}
			return &federationv1.GetReviewResponse{Review: svc.reviews[req.GetId()]}, nil
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "Review", id: "r1"},
				{__typename: "Review", id: "r2"}
			]) { ... on Review { id body } }
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [
			{"id": "r1", "body": "b1"},
			{"id": "r2", "body": "b2"}
		]}`)
	})

	t.Run("entity types run concurrently", func(t *testing.T) {
		svc := newTestFederationService()
		barrier := newTwoWayBarrier()
		svc.batchBigItemsFunc = func([]uint64) ([]*federationv1.BigItem, error) {
			if err := barrier.wait(); err != nil {
				return nil, err
			}
			return []*federationv1.BigItem{svc.bigItems[7]}, nil
		}
		svc.batchProductsFunc = func([]int32) ([]*federationv1.Product, error) {
			if err := barrier.wait(); err != nil {
				return nil, err
			}
			return []*federationv1.Product{svc.products[1]}, nil
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "Product", id: 1},
				{__typename: "BigItem", id: "7"}
			]) {
				__typename
				... on Product { productId: id name }
				... on BigItem { itemId: id label }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [
			{"__typename": "Product", "productId": 1, "name": "p-one"},
			{"__typename": "BigItem", "itemId": "7", "label": "big-seven"}
		]}`)
	})

	t.Run("entity chunks run concurrently", func(t *testing.T) {
		svc := newTestFederationService()
		barrier := newTwoWayBarrier()
		svc.batchProductsFunc = func(ids []int32) ([]*federationv1.Product, error) {
			if err := barrier.wait(); err != nil {
				return nil, err
			}
			var out []*federationv1.Product
			for _, id := range ids {
				if p := svc.products[id]; p != nil {
					out = append(out, p)
				}
			}
			return out, nil
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "Product", id: 1},
				{__typename: "Product", id: 2},
				{__typename: "Product", id: 3},
				{__typename: "Product", id: 4}
			]) { ... on Product { id name } }
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [
			{"id": 1, "name": "p-one"},
			{"id": 2, "name": "p-two"},
			{"id": 3, "name": "p-three"},
			{"id": 4, "name": "p-four"}
		]}`)
	})

	t.Run("error order inside entities follows response order", func(t *testing.T) {
		svc := newTestFederationService()
		svc.relatedReviewsFunc = func(_ context.Context, req *federationv1.RelatedReviewsRequest) (*federationv1.RelatedReviewsResponse, error) {
			return nil, connect.NewError(connect.CodeInvalidArgument, "related "+req.GetReviewId())
		}
		svc.inRegionFunc = func(_ context.Context, req *federationv1.ReviewsInRegionRequest) (*federationv1.ReviewsInRegionResponse, error) {
			return nil, connect.NewError(connect.CodeInvalidArgument, "region "+req.GetReviewId())
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "Review", id: "r1"},
				{__typename: "Review", id: "r2"}
			]) {
				... on Review {
					relatedReviews { id }
					inRegion { id }
				}
			}
		}`, nil, nil)
		if len(resp.Errors) != 4 {
			t.Fatalf("errors = %+v, want 4", resp.Errors)
		}
		wantPaths := []string{
			"_entities.0.relatedReviews",
			"_entities.0.inRegion",
			"_entities.1.relatedReviews",
			"_entities.1.inRegion",
		}
		wantMsgs := []string{"related r1", "region r1", "related r2", "region r2"}
		for i := range wantPaths {
			if got := strings.Join(pathStrings(resp.Errors[i].Path), "."); got != wantPaths[i] {
				t.Fatalf("error[%d] path = %s, want %s", i, got, wantPaths[i])
			}
			if resp.Errors[i].Message != wantMsgs[i] {
				t.Fatalf("error[%d] message = %q, want %q", i, resp.Errors[i].Message, wantMsgs[i])
			}
		}
	})
}

func TestApollo2MaxBatchSizePartialFailures(t *testing.T) {
	t.Run("entities", func(t *testing.T) {
		svc := newTestFederationService()
		svc.batchProductsFunc = func(ids []int32) ([]*federationv1.Product, error) {
			for _, id := range ids {
				if id >= 3 {
					return nil, connect.NewError(connect.CodeUnavailable, "chunk failed")
				}
			}
			var out []*federationv1.Product
			for _, id := range ids {
				if p := svc.products[id]; p != nil {
					out = append(out, p)
				}
			}
			return out, nil
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "Product", id: 1},
				{__typename: "Product", id: 2},
				{__typename: "Product", id: 3},
				{__typename: "Product", id: 4}
			]) { ... on Product { productId: id name } }
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"_entities": [
			{"productId": 1, "name": "p-one"},
			{"productId": 2, "name": "p-two"},
			null,
			null
		]}`)
		if len(resp.Errors) != 2 {
			t.Fatalf("errors = %+v, want 2", resp.Errors)
		}
		for i, want := range []string{"_entities.2", "_entities.3"} {
			if got := strings.Join(pathStrings(resp.Errors[i].Path), "."); got != want {
				t.Fatalf("error[%d] path = %s, want %s", i, got, want)
			}
			if resp.Errors[i].Message != "chunk failed" || resp.Errors[i].Extensions["code"] != "UNAVAILABLE" {
				t.Fatalf("error[%d] = %+v", i, resp.Errors[i])
			}
		}
	})

	t.Run("references", func(t *testing.T) {
		svc := newTestFederationService()
		svc.getTeamFunc = func(context.Context, *federationv1.GetTeamRequest) (*federationv1.GetTeamResponse, error) {
			return &federationv1.GetTeamResponse{Team: &federationv1.Team{
				Id: "t1",
				Members: []*federationv1.Member{
					{Id: "m1", ProductId: 1},
					{Id: "m2", ProductId: 2},
					{Id: "m3", ProductId: 3},
					{Id: "m4", ProductId: 4},
				},
			}}, nil
		}
		svc.batchProductsFunc = func(ids []int32) ([]*federationv1.Product, error) {
			for _, id := range ids {
				if id >= 3 {
					return nil, connect.NewError(connect.CodeUnavailable, "chunk failed")
				}
			}
			var out []*federationv1.Product
			for _, id := range ids {
				if p := svc.products[id]; p != nil {
					out = append(out, p)
				}
			}
			return out, nil
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{ team(id: "t1") { members { id product { name } } } }`, nil, nil)
		assertJSONDataOnly(t, resp, `{"team": {"members": [
			{"id": "m1", "product": {"name": "p-one"}},
			{"id": "m2", "product": {"name": "p-two"}},
			{"id": "m3", "product": null},
			{"id": "m4", "product": null}
		]}}`)
		if len(resp.Errors) != 2 {
			t.Fatalf("errors = %+v, want 2", resp.Errors)
		}
		paths := []string{
			strings.Join(pathStrings(resp.Errors[0].Path), "."),
			strings.Join(pathStrings(resp.Errors[1].Path), "."),
		}
		sort.Strings(paths)
		if fmt.Sprint(paths) != fmt.Sprint([]string{"team.members.2.product", "team.members.3.product"}) {
			t.Fatalf("paths = %v", paths)
		}
	})

	t.Run("type field", func(t *testing.T) {
		svc := newTestFederationService()
		svc.featuredReviewFunc = func(ids []string) ([]*federationv1.Review, error) {
			for _, id := range ids {
				if id == "u3" {
					return nil, connect.NewError(connect.CodeUnavailable, "chunk failed")
				}
			}
			var out []*federationv1.Review
			for _, id := range ids {
				if reviews := svc.reviewsForUser(id); len(reviews) > 0 {
					out = append(out, reviews[0])
				}
			}
			return out, nil
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "User", id: "u1"},
				{__typename: "User", id: "u2"},
				{__typename: "User", id: "u3"}
			]) { ... on User { id featuredReview { id } } }
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"_entities": [
			{"id": "u1", "featuredReview": {"id": "r2"}},
			{"id": "u2", "featuredReview": {"id": "r4"}},
			{"id": "u3", "featuredReview": null}
		]}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "_entities.2.featuredReview" {
			t.Fatalf("path = %s", got)
		}
		if resp.Errors[0].Message != "chunk failed" || resp.Errors[0].Extensions["code"] != "UNAVAILABLE" {
			t.Fatalf("error = %+v", resp.Errors[0])
		}
	})
}

func TestApollo2NonBatchRPCFieldPartialParentError(t *testing.T) {
	svc := newTestFederationService()
	svc.recentReviewsFunc = func(_ context.Context, req *federationv1.RecentReviewsByUserRequest) (*federationv1.RecentReviewsByUserResponse, error) {
		if req.GetUserId() == "42" {
			return nil, connect.NewError(connect.CodeInvalidArgument, "bad user 42")
		}
		return &federationv1.RecentReviewsByUserResponse{Reviews: []*federationv1.Review{{
			Id: "recent-" + req.GetUserId(),
		}}}, nil
	}
	h := buildApollo2FederationHandler(t, svc, nil)
	resp := doGraphQL(t, h, `{
		_entities(representations: [
			{__typename: "User", id: "42"},
			{__typename: "User", id: "43"}
		]) { ... on User { recentReviews { id } } }
	}`, nil, nil)
	assertJSONDataOnly(t, resp, `{"_entities": [
		{"recentReviews": null},
		{"recentReviews": [{"id": "recent-43"}]}
	]}`)
	if len(resp.Errors) != 1 {
		t.Fatalf("errors = %+v, want 1", resp.Errors)
	}
	if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "_entities.0.recentReviews" {
		t.Fatalf("path = %s", got)
	}
	if resp.Errors[0].Message != "bad user 42" || resp.Errors[0].Extensions["code"] != "INVALID_ARGUMENT" {
		t.Fatalf("error = %+v", resp.Errors[0])
	}
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if len(svc.recentReviewsCalls) != 2 {
		t.Fatalf("RecentReviewsByUser calls = %+v, want 2", svc.recentReviewsCalls)
	}
}

func TestApollo2ConcurrentPanicOrder(t *testing.T) {
	t.Run("entity type groups", func(t *testing.T) {
		svc := newTestFederationService()
		svc.getReviewFunc = func(context.Context, *federationv1.GetReviewRequest) (*federationv1.GetReviewResponse, error) {
			panic("review boom")
		}
		svc.batchBigItemsFunc = func([]uint64) ([]*federationv1.BigItem, error) {
			panic("big boom")
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		recovered := callHandlerRecover(t, h, `{
			_entities(representations: [
				{__typename: "Review", id: "r1"},
				{__typename: "BigItem", id: "7"}
			]) { __typename }
		}`)
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "review boom") || strings.Contains(err.Error(), "big boom") || !strings.Contains(err.Error(), "goroutine") {
			t.Fatalf("recovered = %v, want first representation panic with stack", recovered)
		}
	})

	t.Run("entity chunks", func(t *testing.T) {
		svc := newTestFederationService()
		svc.batchProductsFunc = func(ids []int32) ([]*federationv1.Product, error) {
			panic("chunk-" + fmt.Sprint(ids[0]))
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		recovered := callHandlerRecover(t, h, `{
			_entities(representations: [
				{__typename: "Product", id: 1},
				{__typename: "Product", id: 2},
				{__typename: "Product", id: 3},
				{__typename: "Product", id: 4}
			]) { __typename }
		}`)
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "chunk-1") || strings.Contains(err.Error(), "chunk-3") || !strings.Contains(err.Error(), "goroutine") {
			t.Fatalf("recovered = %v, want first chunk panic with stack", recovered)
		}
	})

	t.Run("batch field chunks", func(t *testing.T) {
		svc := newTestFederationService()
		svc.featuredReviewFunc = func(ids []string) ([]*federationv1.Review, error) {
			panic("featured-" + ids[0])
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		recovered := callHandlerRecover(t, h, `{
			_entities(representations: [
				{__typename: "User", id: "u1"},
				{__typename: "User", id: "u2"},
				{__typename: "User", id: "u3"}
			]) { ... on User { featuredReview { id } } }
		}`)
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "featured-u1") || strings.Contains(err.Error(), "featured-u3") || !strings.Contains(err.Error(), "goroutine") {
			t.Fatalf("recovered = %v, want first parent chunk panic with stack", recovered)
		}
	})
}

func TestApollo2EntitiesMixedErrorOrder(t *testing.T) {
	svc := newTestFederationService()
	svc.relatedReviewsFunc = func(context.Context, *federationv1.RelatedReviewsRequest) (*federationv1.RelatedReviewsResponse, error) {
		return nil, connect.NewError(connect.CodeInvalidArgument, "related failed")
	}
	h := buildApollo2FederationHandler(t, svc, nil)
	resp := doGraphQL(t, h, `{
		_entities(representations: [
			{__typename: "Review", id: "r1"},
			{__typename: "User"}
		]) {
			... on Review { id relatedReviews { id } }
		}
	}`, nil, nil)
	if len(resp.Errors) != 2 {
		t.Fatalf("errors = %+v, want 2", resp.Errors)
	}
	if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "_entities.0.relatedReviews" {
		t.Fatalf("first error path = %s", got)
	}
	if got := strings.Join(pathStrings(resp.Errors[1].Path), "."); got != "_entities.1" {
		t.Fatalf("second error path = %s", got)
	}
}
