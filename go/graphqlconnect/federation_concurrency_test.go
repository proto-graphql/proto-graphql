package graphqlconnect_test

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	federationv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1"
)

type twoWayBarrier struct {
	once    sync.Once
	started chan struct{}
	release chan struct{}
}

func newTwoWayBarrier() *twoWayBarrier {
	return &twoWayBarrier{
		started: make(chan struct{}, 2),
		release: make(chan struct{}),
	}
}

const barrierTimeout = 3 * time.Second

func (b *twoWayBarrier) wait() error {
	startTimer := time.NewTimer(barrierTimeout)
	defer startTimer.Stop()
	select {
	case b.started <- struct{}{}:
	case <-startTimer.C:
		return errors.New("concurrent call did not start before deadline")
	}
	b.once.Do(func() {
		go func() {
			<-b.started
			<-b.started
			close(b.release)
		}()
	})
	timer := time.NewTimer(barrierTimeout)
	defer timer.Stop()
	select {
	case <-b.release:
		return nil
	case <-timer.C:
		return errors.New("concurrent calls did not meet before deadline")
	}
}

func TestSiblingRPCFieldsRunConcurrently(t *testing.T) {
	svc := newTestFederationService()
	barrier := newTwoWayBarrier()
	svc.relatedReviewsFunc = func(_ context.Context, req *federationv1.RelatedReviewsRequest) (*federationv1.RelatedReviewsResponse, error) {
		if err := barrier.wait(); err != nil {
			return nil, connect.NewError(connect.CodeUnavailable, err.Error())
		}
		return &federationv1.RelatedReviewsResponse{Reviews: []*federationv1.Review{svc.reviews[req.GetReviewId()]}}, nil
	}
	svc.inRegionFunc = func(_ context.Context, req *federationv1.ReviewsInRegionRequest) (*federationv1.ReviewsInRegionResponse, error) {
		if err := barrier.wait(); err != nil {
			return nil, connect.NewError(connect.CodeUnavailable, err.Error())
		}
		return &federationv1.ReviewsInRegionResponse{Reviews: []*federationv1.Review{svc.reviews[req.GetReviewId()]}}, nil
	}
	h := buildFederationHandler(t, svc, nil)
	resp := doGraphQL(t, h, `{
		review(id: "r1") {
			relatedReviews { id }
			inRegion { id }
		}
	}`, nil, nil)
	assertJSONData(t, resp, `{"review": {
		"relatedReviews": [{"id": "r1"}],
		"inRegion": [{"id": "r1"}]
	}}`)
}

func TestEntityTypeAndChunkRunsConcurrently(t *testing.T) {
	t.Run("entity types", func(t *testing.T) {
		svc := newTestFederationService()
		barrier := newTwoWayBarrier()
		svc.batchReviewsFunc = func([]string) ([]*federationv1.Review, error) {
			if err := barrier.wait(); err != nil {
				return nil, err
			}
			return []*federationv1.Review{svc.reviews["r1"]}, nil
		}
		svc.batchProductsFunc = func([]int32) ([]*federationv1.Product, error) {
			if err := barrier.wait(); err != nil {
				return nil, err
			}
			return []*federationv1.Product{svc.products[1]}, nil
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "Product", id: 1},
				{__typename: "Review", id: "r1"}
			]) {
				__typename
				... on Product { productId: id name }
				... on Review { reviewId: id body }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [
			{"__typename": "Product", "productId": 1, "name": "p-one"},
			{"__typename": "Review", "reviewId": "r1", "body": "b1"}
		]}`)
	})

	t.Run("entity chunks", func(t *testing.T) {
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
		h := buildFederationHandler(t, svc, nil)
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
}

func TestConcurrentErrorAndPanicOrder(t *testing.T) {
	t.Run("errors follow field order", func(t *testing.T) {
		svc := newTestFederationService()
		barrier := newTwoWayBarrier()
		svc.relatedReviewsFunc = func(context.Context, *federationv1.RelatedReviewsRequest) (*federationv1.RelatedReviewsResponse, error) {
			if err := barrier.wait(); err != nil {
				return nil, err
			}
			return nil, connect.NewError(connect.CodeInvalidArgument, "related failed")
		}
		svc.inRegionFunc = func(context.Context, *federationv1.ReviewsInRegionRequest) (*federationv1.ReviewsInRegionResponse, error) {
			if err := barrier.wait(); err != nil {
				return nil, err
			}
			return nil, connect.NewError(connect.CodeInvalidArgument, "region failed")
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			review(id: "r1") {
				relatedReviews { id }
				inRegion { id }
			}
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"review": {"relatedReviews": null, "inRegion": null}}`)
		if len(resp.Errors) != 2 {
			t.Fatalf("errors = %+v, want 2", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "review.relatedReviews" {
			t.Fatalf("first error path = %s", got)
		}
		if resp.Errors[0].Message != "related failed" {
			t.Fatalf("first error = %+v", resp.Errors[0])
		}
		if got := strings.Join(pathStrings(resp.Errors[1].Path), "."); got != "review.inRegion" {
			t.Fatalf("second error path = %s", got)
		}
		if resp.Errors[1].Message != "region failed" {
			t.Fatalf("second error = %+v", resp.Errors[1])
		}
	})

	t.Run("errors follow response order", func(t *testing.T) {
		svc := newTestFederationService()
		svc.relatedReviewsFunc = func(_ context.Context, req *federationv1.RelatedReviewsRequest) (*federationv1.RelatedReviewsResponse, error) {
			return nil, connect.NewError(connect.CodeInvalidArgument, "related "+req.GetReviewId())
		}
		svc.inRegionFunc = func(_ context.Context, req *federationv1.ReviewsInRegionRequest) (*federationv1.ReviewsInRegionResponse, error) {
			return nil, connect.NewError(connect.CodeInvalidArgument, "region "+req.GetReviewId())
		}
		h := buildFederationHandler(t, svc, nil)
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

	t.Run("panics follow field order", func(t *testing.T) {
		svc := newTestFederationService()
		svc.relatedReviewsFunc = func(context.Context, *federationv1.RelatedReviewsRequest) (*federationv1.RelatedReviewsResponse, error) {
			panic("first boom")
		}
		svc.inRegionFunc = func(context.Context, *federationv1.ReviewsInRegionRequest) (*federationv1.ReviewsInRegionResponse, error) {
			panic("second boom")
		}
		h := buildFederationHandler(t, svc, nil)
		recovered := callHandlerRecover(t, h, `{
			review(id: "r1") {
				relatedReviews { id }
				inRegion { id }
			}
		}`)
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "first boom") || strings.Contains(err.Error(), "second boom") {
			t.Fatalf("recovered = %v, want first boom", recovered)
		}
	})
}

func TestMaxBatchSizePartialFailures(t *testing.T) {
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
		h := buildFederationHandler(t, svc, nil)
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
		h := buildFederationHandler(t, svc, nil)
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
		h := buildFederationHandler(t, svc, nil)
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

func TestNonBatchRPCFieldPartialParentError(t *testing.T) {
	svc := newTestFederationService()
	svc.recentReviewsFunc = func(_ context.Context, req *federationv1.RecentReviewsByUserRequest) (*federationv1.RecentReviewsByUserResponse, error) {
		if req.GetUserId() == 42 {
			return nil, connect.NewError(connect.CodeInvalidArgument, "bad user 42")
		}
		return &federationv1.RecentReviewsByUserResponse{Reviews: []*federationv1.Review{{
			Id: fmt.Sprintf("recent-%d", req.GetUserId()),
		}}}, nil
	}
	h := buildFederationHandler(t, svc, nil)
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

func TestConcurrentPanicOrder(t *testing.T) {
	t.Run("entity type groups", func(t *testing.T) {
		svc := newTestFederationService()
		svc.batchReviewsFunc = func([]string) ([]*federationv1.Review, error) {
			panic("review boom")
		}
		svc.batchProductsFunc = func([]int32) ([]*federationv1.Product, error) {
			panic("product boom")
		}
		h := buildFederationHandler(t, svc, nil)
		recovered := callHandlerRecover(t, h, `{
			_entities(representations: [
				{__typename: "Review", id: "r1"},
				{__typename: "Product", id: 1}
			]) { __typename }
		}`)
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "review boom") || strings.Contains(err.Error(), "product boom") || !strings.Contains(err.Error(), "goroutine") {
			t.Fatalf("recovered = %v, want first representation panic with stack", recovered)
		}
	})

	t.Run("entity chunks", func(t *testing.T) {
		svc := newTestFederationService()
		svc.batchProductsFunc = func(ids []int32) ([]*federationv1.Product, error) {
			panic("chunk-" + strconv.Itoa(int(ids[0])))
		}
		h := buildFederationHandler(t, svc, nil)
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
		h := buildFederationHandler(t, svc, nil)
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

func TestEntitiesMixedErrorOrder(t *testing.T) {
	svc := newTestFederationService()
	svc.relatedReviewsFunc = func(context.Context, *federationv1.RelatedReviewsRequest) (*federationv1.RelatedReviewsResponse, error) {
		return nil, connect.NewError(connect.CodeInvalidArgument, "related failed")
	}
	h := buildFederationHandler(t, svc, nil)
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
