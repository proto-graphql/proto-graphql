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

func TestLookupTypeAndChunkRunsConcurrently(t *testing.T) {
	t.Run("lookup fields", func(t *testing.T) {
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
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			product(id: 1) { id name }
			bigItem(id: "7") { id label }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"product": {"id": 1, "name": "p-one"},
			"bigItem": {"id": "7", "label": "big-seven"}
		}`)
	})

	t.Run("lookup chunks", func(t *testing.T) {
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
			a: product(id: 1) { id name }
			b: product(id: 2) { id name }
			c: product(id: 3) { id name }
			d: product(id: 4) { id name }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"a": {"id": 1, "name": "p-one"},
			"b": {"id": 2, "name": "p-two"},
			"c": {"id": 3, "name": "p-three"},
			"d": {"id": 4, "name": "p-four"}
		}`)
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
			a: review(id: "r1") {
				relatedReviews { id }
				inRegion { id }
			}
			b: review(id: "r2") {
				relatedReviews { id }
				inRegion { id }
			}
		}`, nil, nil)
		if len(resp.Errors) != 4 {
			t.Fatalf("errors = %+v, want 4", resp.Errors)
		}
		wantPaths := []string{
			"a.relatedReviews",
			"a.inRegion",
			"b.relatedReviews",
			"b.inRegion",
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
	t.Run("lookups", func(t *testing.T) {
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
			p1: product(id: 1) { id name }
			p2: product(id: 2) { id name }
			p3: product(id: 3) { id name }
			p4: product(id: 4) { id name }
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{
			"p1": {"id": 1, "name": "p-one"},
			"p2": {"id": 2, "name": "p-two"},
			"p3": null,
			"p4": null
		}`)
		if len(resp.Errors) != 2 {
			t.Fatalf("errors = %+v, want 2", resp.Errors)
		}
		for i, want := range []string{"p3", "p4"} {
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
			teams { members { user { id featuredReview { id } } } }
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"teams": [
			{"members": [
				{"user": {"id": "u1", "featuredReview": {"id": "r2"}}},
				{"user": {"id": "u2", "featuredReview": {"id": "r4"}}}
			]},
			{"members": [
				{"user": {"id": "u1", "featuredReview": {"id": "r2"}}},
				{"user": {"id": "u3", "featuredReview": null}}
			]}
		]}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "teams.1.members.1.user.featuredReview" {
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
		a: userById(id: "42") { recentReviews { id } }
		b: userById(id: "43") { recentReviews { id } }
	}`, nil, nil)
	assertJSONDataOnly(t, resp, `{
		"a": {"recentReviews": null},
		"b": {"recentReviews": [{"id": "recent-43"}]}
	}`)
	if len(resp.Errors) != 1 {
		t.Fatalf("errors = %+v, want 1", resp.Errors)
	}
	if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "a.recentReviews" {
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
	t.Run("lookup field groups", func(t *testing.T) {
		svc := newTestFederationService()
		svc.batchProductsFunc = func([]int32) ([]*federationv1.Product, error) {
			panic("product boom")
		}
		svc.batchBigItemsFunc = func([]uint64) ([]*federationv1.BigItem, error) {
			panic("big boom")
		}
		h := buildFederationHandler(t, svc, nil)
		recovered := callHandlerRecover(t, h, `{
			a: product(id: 1) { __typename }
			b: bigItem(id: "7") { __typename }
		}`)
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "product boom") || strings.Contains(err.Error(), "big boom") || !strings.Contains(err.Error(), "goroutine") {
			t.Fatalf("recovered = %v, want first lookup panic with stack", recovered)
		}
	})

	t.Run("lookup chunks", func(t *testing.T) {
		svc := newTestFederationService()
		svc.batchProductsFunc = func(ids []int32) ([]*federationv1.Product, error) {
			panic("chunk-" + strconv.Itoa(int(ids[0])))
		}
		h := buildFederationHandler(t, svc, nil)
		recovered := callHandlerRecover(t, h, `{
			a: product(id: 1) { __typename }
			b: product(id: 2) { __typename }
			c: product(id: 3) { __typename }
			d: product(id: 4) { __typename }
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
			teams { members { user { id featuredReview { id } } } }
		}`)
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "featured-u1") || strings.Contains(err.Error(), "featured-u3") || !strings.Contains(err.Error(), "goroutine") {
			t.Fatalf("recovered = %v, want first parent chunk panic with stack", recovered)
		}
	})
}

func TestLookupMixedErrorOrder(t *testing.T) {
	svc := newTestFederationService()
	svc.getReviewFunc = func(_ context.Context, req *federationv1.GetReviewRequest) (*federationv1.GetReviewResponse, error) {
		if req.GetId() == "r1" {
			return nil, connect.NewError(connect.CodeInvalidArgument, "lookup failed")
		}
		return &federationv1.GetReviewResponse{Review: svc.reviews[req.GetId()]}, nil
	}
	svc.relatedReviewsFunc = func(context.Context, *federationv1.RelatedReviewsRequest) (*federationv1.RelatedReviewsResponse, error) {
		return nil, connect.NewError(connect.CodeInvalidArgument, "related failed")
	}
	h := buildFederationHandler(t, svc, nil)
	resp := doGraphQL(t, h, `{
		a: review(id: "r1") { id }
		b: product(id: 1) { id }
		c: review(id: "r2") { id relatedReviews { id } }
	}`, nil, nil)
	assertJSONDataOnly(t, resp, `{
		"a": null,
		"b": {"id": 1},
		"c": {"id": "r2", "relatedReviews": null}
	}`)
	if len(resp.Errors) != 2 {
		t.Fatalf("errors = %+v, want 2", resp.Errors)
	}
	if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "a" {
		t.Fatalf("first error path = %s", got)
	}
	if got := strings.Join(pathStrings(resp.Errors[1].Path), "."); got != "c.relatedReviews" {
		t.Fatalf("second error path = %s", got)
	}
}
