package graphqlconnect_test

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	federationv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1/federationv1connect"
	federationgraphqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1/federationv1graphqlconnect"
)

type recentReviewCall struct {
	userID int32
	limit  *int32
}

type relatedReviewCall struct {
	reviewID string
	limit    *int32
}

type inRegionCall struct {
	reviewID string
	region   *string
}

type colorCall struct {
	reviewID string
	color    federationv1.Color
	colors   []federationv1.Color
}

type regionCall struct {
	regions []string
	limit   *int32
}

type testFederationService struct {
	mu sync.Mutex

	products map[int32]*federationv1.Product
	bigItems map[uint64]*federationv1.BigItem
	reviews  map[string]*federationv1.Review

	batchReviewsCalls   [][]string
	batchProductsCalls  [][]int32
	batchBigItemsCalls  [][]uint64
	userReviewsCalls    [][]string
	featuredReviewCalls [][]string
	recentReviewsCalls  []recentReviewCall
	relatedReviewsCalls []relatedReviewCall
	inRegionCalls       []inRegionCall
	colorCalls          []colorCall
	regionCalls         []regionCall
	pickRequests        []*federationv1.ListReviewsByPickRequest
	productReviewsCalls []int32
	checkLeadCalls      []int

	getReviewFunc       func(context.Context, *federationv1.GetReviewRequest) (*federationv1.GetReviewResponse, error)
	getTeamFunc         func(context.Context, *federationv1.GetTeamRequest) (*federationv1.GetTeamResponse, error)
	getNoteFunc         func(context.Context, *federationv1.GetNoteRequest) (*federationv1.GetNoteResponse, error)
	listTeamsFunc       func(context.Context, *federationv1.ListTeamsRequest) (*federationv1.ListTeamsResponse, error)
	batchReviewsFunc    func([]string) ([]*federationv1.Review, error)
	batchProductsFunc   func([]int32) ([]*federationv1.Product, error)
	batchBigItemsFunc   func([]uint64) ([]*federationv1.BigItem, error)
	userReviewsFunc     func([]string) ([]*federationv1.Review, error)
	featuredReviewFunc  func([]string) ([]*federationv1.Review, error)
	recentReviewsFunc   func(context.Context, *federationv1.RecentReviewsByUserRequest) (*federationv1.RecentReviewsByUserResponse, error)
	relatedReviewsFunc  func(context.Context, *federationv1.RelatedReviewsRequest) (*federationv1.RelatedReviewsResponse, error)
	inRegionFunc        func(context.Context, *federationv1.ReviewsInRegionRequest) (*federationv1.ReviewsInRegionResponse, error)
	reviewByColorFunc   func(context.Context, *federationv1.ListReviewsByColorRequest) (*federationv1.ListReviewsByColorResponse, error)
	reviewsByRegionFunc func(context.Context, *federationv1.BatchGetReviewsByRegionRequest) (*federationv1.BatchGetReviewsByRegionResponse, error)
	productReviewsFunc  func(context.Context, *federationv1.ListReviewsByProductRequest) (*federationv1.ListReviewsByProductResponse, error)
	checkLeadFunc       func(context.Context, *federationv1.CheckLeadRequest) (*federationv1.CheckLeadResponse, error)
}

func stringPtr(s string) *string { return &s }

func newTestFederationService() *testFederationService {
	return &testFederationService{
		products: map[int32]*federationv1.Product{
			1:  {Id: 1, Name: "p-one"},
			2:  {Id: 2, Name: "p-two"},
			3:  {Id: 3, Name: "p-three"},
			4:  {Id: 4, Name: "p-four"},
			-3: {Id: -3, Name: "p-neg"},
		},
		bigItems: map[uint64]*federationv1.BigItem{
			^uint64(0): {Id: ^uint64(0), Label: "big-max"},
			7:          {Id: 7, Label: "big-seven"},
		},
		reviews: map[string]*federationv1.Review{
			"r1":   {Id: "r1", Body: "b1", AuthorId: "u1", ProductId: 1, Region: stringPtr("us"), Colors: []federationv1.Color{federationv1.Color_COLOR_UNSPECIFIED, federationv1.Color_COLOR_BLUE, federationv1.Color_COLOR_RED}},
			"r2":   {Id: "r2", Body: "b2", AuthorId: "u1", ProductId: 2, Color: federationv1.Color_COLOR_BLUE},
			"r3":   {Id: "r3", Body: "b3", AuthorId: "u2", ProductId: 3, Region: stringPtr("eu"), Color: federationv1.Color_COLOR_GREEN},
			"r4":   {Id: "r4", Body: "b4", AuthorId: "u2", ProductId: 0},
			"r5":   {Id: "r5", Body: "b5", AuthorId: "u3", ProductId: 999},
			"r6":   {Id: "r6", Body: "b6", AuthorId: "u3", ProductId: 4},
			"rz":   {Id: "rz", Body: "zero", AuthorId: "", ProductId: 0},
			"rbig": {Id: "rbig", Body: "big", AuthorId: "u1", ProductId: 1, BigItemId: ^uint64(0)},
			"rnum": {Id: "rnum", Body: "num", AuthorId: "42", ProductId: 1},
		},
	}
}

func (s *testFederationService) reviewsForUser(userID string) []*federationv1.Review {
	var out []*federationv1.Review
	for _, id := range []string{"r6", "r5", "r4", "r3", "r2", "r1"} {
		r := s.reviews[id]
		if r != nil && r.GetAuthorId() == userID {
			out = append(out, r)
		}
	}
	return out
}

func defaultTeam(id string) *federationv1.Team {
	switch id {
	case "ta":
		return &federationv1.Team{
			Id: "ta",
			Members: []*federationv1.Member{
				{Id: "m1", UserId: "u1", ProductId: 1},
				{Id: "m2", UserId: "u2", ProductId: 2},
			},
		}
	case "tb":
		return &federationv1.Team{
			Id: "tb",
			Members: []*federationv1.Member{
				{Id: "m3", UserId: "u1", ProductId: 3},
				{Id: "m4", UserId: "u3", ProductId: 4},
			},
		}
	}
	return &federationv1.Team{
		Id: id,
		Members: []*federationv1.Member{
			{Id: "m1", UserId: "u1", ProductId: 1},
			{Id: "m2", UserId: "u2", ProductId: 2},
		},
		ProductIds:         []int32{1, 2, 1, 0},
		RequiredProductIds: []int32{2},
	}
}

func (s *testFederationService) GetReview(ctx context.Context, req *federationv1.GetReviewRequest) (*federationv1.GetReviewResponse, error) {
	if s.getReviewFunc != nil {
		return s.getReviewFunc(ctx, req)
	}
	return &federationv1.GetReviewResponse{Review: s.reviews[req.GetId()]}, nil
}

func (s *testFederationService) GetTeam(ctx context.Context, req *federationv1.GetTeamRequest) (*federationv1.GetTeamResponse, error) {
	if s.getTeamFunc != nil {
		return s.getTeamFunc(ctx, req)
	}
	return &federationv1.GetTeamResponse{Team: defaultTeam(req.GetId())}, nil
}

func (s *testFederationService) GetNote(ctx context.Context, req *federationv1.GetNoteRequest) (*federationv1.GetNoteResponse, error) {
	if s.getNoteFunc != nil {
		return s.getNoteFunc(ctx, req)
	}
	return &federationv1.GetNoteResponse{Note: &federationv1.Note{Id: req.GetId(), AuthorId: "u1"}}, nil
}

func (s *testFederationService) ListTeams(ctx context.Context, req *federationv1.ListTeamsRequest) (*federationv1.ListTeamsResponse, error) {
	if s.listTeamsFunc != nil {
		return s.listTeamsFunc(ctx, req)
	}
	return &federationv1.ListTeamsResponse{Teams: []*federationv1.Team{defaultTeam("ta"), defaultTeam("tb")}}, nil
}

func (s *testFederationService) BatchGetReviews(_ context.Context, req *federationv1.BatchGetReviewsRequest) (*federationv1.BatchGetReviewsResponse, error) {
	s.mu.Lock()
	s.batchReviewsCalls = append(s.batchReviewsCalls, append([]string(nil), req.GetIds()...))
	hook := s.batchReviewsFunc
	s.mu.Unlock()
	if hook != nil {
		reviews, err := hook(req.GetIds())
		if err != nil {
			return nil, err
		}
		return &federationv1.BatchGetReviewsResponse{Reviews: reviews}, nil
	}
	var out []*federationv1.Review
	for i := len(req.GetIds()) - 1; i >= 0; i-- {
		if r := s.reviews[req.GetIds()[i]]; r != nil {
			out = append(out, r)
		}
	}
	return &federationv1.BatchGetReviewsResponse{Reviews: out}, nil
}

func (s *testFederationService) BatchGetProducts(_ context.Context, req *federationv1.BatchGetProductsRequest) (*federationv1.BatchGetProductsResponse, error) {
	s.mu.Lock()
	s.batchProductsCalls = append(s.batchProductsCalls, append([]int32(nil), req.GetIds()...))
	hook := s.batchProductsFunc
	s.mu.Unlock()
	if hook != nil {
		products, err := hook(req.GetIds())
		if err != nil {
			return nil, err
		}
		return &federationv1.BatchGetProductsResponse{Products: products}, nil
	}
	var out []*federationv1.Product
	for i := len(req.GetIds()) - 1; i >= 0; i-- {
		if p := s.products[req.GetIds()[i]]; p != nil {
			out = append(out, p)
		}
	}
	return &federationv1.BatchGetProductsResponse{Products: out}, nil
}

func (s *testFederationService) BatchGetBigItems(_ context.Context, req *federationv1.BatchGetBigItemsRequest) (*federationv1.BatchGetBigItemsResponse, error) {
	s.mu.Lock()
	s.batchBigItemsCalls = append(s.batchBigItemsCalls, append([]uint64(nil), req.GetIds()...))
	hook := s.batchBigItemsFunc
	s.mu.Unlock()
	if hook != nil {
		items, err := hook(req.GetIds())
		if err != nil {
			return nil, err
		}
		return &federationv1.BatchGetBigItemsResponse{Items: items}, nil
	}
	var out []*federationv1.BigItem
	for i := len(req.GetIds()) - 1; i >= 0; i-- {
		if item := s.bigItems[req.GetIds()[i]]; item != nil {
			out = append(out, item)
		}
	}
	return &federationv1.BatchGetBigItemsResponse{Items: out}, nil
}

func (s *testFederationService) ListReviewsByProduct(ctx context.Context, req *federationv1.ListReviewsByProductRequest) (*federationv1.ListReviewsByProductResponse, error) {
	s.mu.Lock()
	s.productReviewsCalls = append(s.productReviewsCalls, req.GetProductId())
	hook := s.productReviewsFunc
	s.mu.Unlock()
	if hook != nil {
		return hook(ctx, req)
	}
	var out []*federationv1.Review
	for _, id := range []string{"r1", "r2", "r3", "r4", "r5", "r6", "rbig", "rnum"} {
		r := s.reviews[id]
		if r != nil && r.GetProductId() == req.GetProductId() {
			out = append(out, r)
		}
	}
	return &federationv1.ListReviewsByProductResponse{Reviews: out}, nil
}

func (s *testFederationService) ListReviewsByPick(_ context.Context, req *federationv1.ListReviewsByPickRequest) (*federationv1.ListReviewsByPickResponse, error) {
	s.mu.Lock()
	s.pickRequests = append(s.pickRequests, req)
	s.mu.Unlock()
	return &federationv1.ListReviewsByPickResponse{Reviews: []*federationv1.Review{s.reviews[req.GetReviewId()]}}, nil
}

func (s *testFederationService) CheckLead(ctx context.Context, req *federationv1.CheckLeadRequest) (*federationv1.CheckLeadResponse, error) {
	s.mu.Lock()
	s.checkLeadCalls = append(s.checkLeadCalls, len(s.checkLeadCalls))
	hook := s.checkLeadFunc
	s.mu.Unlock()
	if hook != nil {
		return hook(ctx, req)
	}
	return &federationv1.CheckLeadResponse{Status: federationv1.Color_COLOR_RED}, nil
}

func (s *testFederationService) ListReviewsByColor(ctx context.Context, req *federationv1.ListReviewsByColorRequest) (*federationv1.ListReviewsByColorResponse, error) {
	s.mu.Lock()
	s.colorCalls = append(s.colorCalls, colorCall{
		reviewID: req.GetReviewId(),
		color:    req.GetColor(),
		colors:   append([]federationv1.Color(nil), req.GetColors()...),
	})
	hook := s.reviewByColorFunc
	s.mu.Unlock()
	if hook != nil {
		return hook(ctx, req)
	}
	return &federationv1.ListReviewsByColorResponse{Reviews: []*federationv1.Review{s.reviews[req.GetReviewId()]}}, nil
}

func (s *testFederationService) BatchGetReviewsByRegion(ctx context.Context, req *federationv1.BatchGetReviewsByRegionRequest) (*federationv1.BatchGetReviewsByRegionResponse, error) {
	s.mu.Lock()
	var limit *int32
	if req.Limit != nil {
		v := *req.Limit
		limit = &v
	}
	s.regionCalls = append(s.regionCalls, regionCall{regions: append([]string(nil), req.GetRegions()...), limit: limit})
	hook := s.reviewsByRegionFunc
	s.mu.Unlock()
	if hook != nil {
		return hook(ctx, req)
	}
	var out []*federationv1.Review
	for i := len(req.GetRegions()) - 1; i >= 0; i-- {
		region := req.GetRegions()[i]
		for _, id := range []string{"r6", "r5", "r4", "r3", "r2", "r1"} {
			r := s.reviews[id]
			if r != nil && r.Region != nil && r.GetRegion() == region {
				out = append(out, r)
				break
			}
		}
	}
	return &federationv1.BatchGetReviewsByRegionResponse{Reviews: out}, nil
}

func (s *testFederationService) BatchGetUserReviews(_ context.Context, req *federationv1.BatchGetUserReviewsRequest) (*federationv1.BatchGetUserReviewsResponse, error) {
	s.mu.Lock()
	s.userReviewsCalls = append(s.userReviewsCalls, append([]string(nil), req.GetUserIds()...))
	hook := s.userReviewsFunc
	s.mu.Unlock()
	if hook != nil {
		reviews, err := hook(req.GetUserIds())
		if err != nil {
			return nil, err
		}
		return &federationv1.BatchGetUserReviewsResponse{Reviews: reviews}, nil
	}
	var out []*federationv1.Review
	for i := len(req.GetUserIds()) - 1; i >= 0; i-- {
		out = append(out, s.reviewsForUser(req.GetUserIds()[i])...)
	}
	return &federationv1.BatchGetUserReviewsResponse{Reviews: out}, nil
}

func (s *testFederationService) BatchGetFeaturedReview(_ context.Context, req *federationv1.BatchGetFeaturedReviewRequest) (*federationv1.BatchGetFeaturedReviewResponse, error) {
	s.mu.Lock()
	s.featuredReviewCalls = append(s.featuredReviewCalls, append([]string(nil), req.GetUserIds()...))
	hook := s.featuredReviewFunc
	s.mu.Unlock()
	if hook != nil {
		reviews, err := hook(req.GetUserIds())
		if err != nil {
			return nil, err
		}
		return &federationv1.BatchGetFeaturedReviewResponse{Reviews: reviews}, nil
	}
	var out []*federationv1.Review
	for i := len(req.GetUserIds()) - 1; i >= 0; i-- {
		id := req.GetUserIds()[i]
		if id == "ambig" {
			out = append(out,
				&federationv1.Review{Id: "a1", AuthorId: "ambig"},
				&federationv1.Review{Id: "a2", AuthorId: "ambig"},
			)
			continue
		}
		if reviews := s.reviewsForUser(id); len(reviews) > 0 {
			out = append(out, reviews[0])
		}
	}
	return &federationv1.BatchGetFeaturedReviewResponse{Reviews: out}, nil
}

func (s *testFederationService) RecentReviewsByUser(ctx context.Context, req *federationv1.RecentReviewsByUserRequest) (*federationv1.RecentReviewsByUserResponse, error) {
	s.mu.Lock()
	var limit *int32
	if req.Limit != nil {
		v := *req.Limit
		limit = &v
	}
	s.recentReviewsCalls = append(s.recentReviewsCalls, recentReviewCall{userID: req.GetUserId(), limit: limit})
	hook := s.recentReviewsFunc
	s.mu.Unlock()
	if hook != nil {
		return hook(ctx, req)
	}
	return &federationv1.RecentReviewsByUserResponse{Reviews: []*federationv1.Review{{
		Id:       fmt.Sprintf("recent-%d", req.GetUserId()),
		Body:     "recent",
		AuthorId: strconv.Itoa(int(req.GetUserId())),
	}}}, nil
}

func (s *testFederationService) ListRelatedReviews(ctx context.Context, req *federationv1.RelatedReviewsRequest) (*federationv1.RelatedReviewsResponse, error) {
	s.mu.Lock()
	var limit *int32
	if req.Limit != nil {
		v := *req.Limit
		limit = &v
	}
	s.relatedReviewsCalls = append(s.relatedReviewsCalls, relatedReviewCall{reviewID: req.GetReviewId(), limit: limit})
	hook := s.relatedReviewsFunc
	s.mu.Unlock()
	if hook != nil {
		return hook(ctx, req)
	}
	return &federationv1.RelatedReviewsResponse{Reviews: []*federationv1.Review{s.reviews[req.GetReviewId()]}}, nil
}

func (s *testFederationService) ListReviewsInRegion(ctx context.Context, req *federationv1.ReviewsInRegionRequest) (*federationv1.ReviewsInRegionResponse, error) {
	s.mu.Lock()
	var region *string
	if req.Region != nil {
		v := *req.Region
		region = &v
	}
	s.inRegionCalls = append(s.inRegionCalls, inRegionCall{reviewID: req.GetReviewId(), region: region})
	hook := s.inRegionFunc
	s.mu.Unlock()
	if hook != nil {
		return hook(ctx, req)
	}
	return &federationv1.ReviewsInRegionResponse{Reviews: []*federationv1.Review{s.reviews[req.GetReviewId()]}}, nil
}

func buildFederationHandler(t *testing.T, svc *testFederationService, server *connect.Server) http.Handler {
	t.Helper()
	if server == nil {
		server = connect.NewServer()
		federationv1connect.RegisterFederationServiceHandler(server, svc)
	}
	h, err := graphqlconnect.NewHandler(server, federationgraphqlconnect.FederationServiceSubgraph, defaultOptions()...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	return h
}

func TestEntitiesResolution(t *testing.T) {
	t.Run("same type single call with missing key", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `query($reps: [_Any!]!) {
			_entities(representations: $reps) {
				__typename
				... on Review { id body }
			}
		}`, map[string]any{"reps": []any{
			map[string]any{"__typename": "Review", "id": "r1"},
			map[string]any{"__typename": "Review", "id": "missing"},
			map[string]any{"__typename": "Review", "id": "r3"},
		}}, nil)
		assertJSONData(t, resp, `{"_entities": [
			{"__typename": "Review", "id": "r1", "body": "b1"},
			null,
			{"__typename": "Review", "id": "r3", "body": "b3"}
		]}`)
		svc.mu.Lock()
		calls := append([][]string(nil), svc.batchReviewsCalls...)
		svc.mu.Unlock()
		if len(calls) != 1 || strings.Join(calls[0], ",") != "r1,missing,r3" {
			t.Fatalf("BatchGetReviews calls = %v, want one call with r1,missing,r3", calls)
		}
	})

	t.Run("mixed types call once per type", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "Product", id: 1},
				{__typename: "Review", id: "r2"},
				{__typename: "Product", id: 2},
				{__typename: "Review", id: "r3"}
			]) {
				__typename
				... on Product { productId: id name }
				... on Review { reviewId: id body }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [
			{"__typename": "Product", "productId": 1, "name": "p-one"},
			{"__typename": "Review", "reviewId": "r2", "body": "b2"},
			{"__typename": "Product", "productId": 2, "name": "p-two"},
			{"__typename": "Review", "reviewId": "r3", "body": "b3"}
		]}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.batchProductsCalls) != 1 || len(svc.batchReviewsCalls) != 1 {
			t.Fatalf("calls: products=%v reviews=%v, want one each", svc.batchProductsCalls, svc.batchReviewsCalls)
		}
	})

	t.Run("duplicate keys are sent once", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "Review", id: "r1"},
				{__typename: "Review", id: "r1"},
				{__typename: "Product", id: 1},
				{__typename: "Product", id: 1}
			]) { __typename }
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [
			{"__typename": "Review"},
			{"__typename": "Review"},
			{"__typename": "Product"},
			{"__typename": "Product"}
		]}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.batchReviewsCalls) != 1 || strings.Join(svc.batchReviewsCalls[0], ",") != "r1" {
			t.Fatalf("BatchGetReviews calls = %v", svc.batchReviewsCalls)
		}
		if len(svc.batchProductsCalls) != 1 || len(svc.batchProductsCalls[0]) != 1 || svc.batchProductsCalls[0][0] != 1 {
			t.Fatalf("BatchGetProducts calls = %v", svc.batchProductsCalls)
		}
	})

	t.Run("max batch size splits calls", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "Product", id: 1},
				{__typename: "Product", id: 2},
				{__typename: "Product", id: 3},
				{__typename: "Product", id: 4},
				{__typename: "Product", id: 5}
			]) {
				... on Product { id name }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [
			{"id": 1, "name": "p-one"},
			{"id": 2, "name": "p-two"},
			{"id": 3, "name": "p-three"},
			{"id": 4, "name": "p-four"},
			null
		]}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.batchProductsCalls) != 3 {
			t.Fatalf("BatchGetProducts calls = %v, want 3", svc.batchProductsCalls)
		}
		var got []string
		for _, call := range svc.batchProductsCalls {
			got = append(got, fmt.Sprint(call))
		}
		sort.Strings(got)
		want := []string{"[1 2]", "[3 4]", "[5]"}
		sort.Strings(want)
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("BatchGetProducts calls = %v, want chunks %v", got, want)
		}
	})

	t.Run("duplicate entity result errors per position", func(t *testing.T) {
		svc := newTestFederationService()
		svc.batchReviewsFunc = func(ids []string) ([]*federationv1.Review, error) {
			return []*federationv1.Review{
				{Id: "r1", Body: "first"},
				{Id: "r1", Body: "second"},
				{Id: "r3", Body: "b3"},
			}, nil
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "Review", id: "r1"},
				{__typename: "Review", id: "r3"}
			]) { ... on Review { id body } }
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"_entities": [null, {"id": "r3", "body": "b3"}]}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := pathStrings(resp.Errors[0].Path); strings.Join(got, ".") != "_entities.0" {
			t.Fatalf("path = %v, want _entities.0", got)
		}
		if !strings.Contains(resp.Errors[0].Message, "multiple") {
			t.Fatalf("message = %q", resp.Errors[0].Message)
		}
	})

	t.Run("representation errors only null their position", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `query($reps: [_Any!]!) {
			_entities(representations: $reps) {
				__typename
				... on Review { id }
			}
		}`, map[string]any{"reps": []any{
			"not-an-object",
			map[string]any{"id": "r1"},
			map[string]any{"__typename": 123, "id": "r1"},
			map[string]any{"__typename": "Unknown", "id": "r1"},
			map[string]any{"__typename": "User"},
			map[string]any{"__typename": "User", "id": nil},
			map[string]any{"__typename": "Review", "id": true},
			map[string]any{"__typename": "Review", "id": "r1"},
		}}, nil)
		assertJSONDataOnly(t, resp, `{"_entities": [null, null, null, null, null, null, null, {"__typename": "Review", "id": "r1"}]}`)
		if len(resp.Errors) != 7 {
			t.Fatalf("errors = %+v, want 7", resp.Errors)
		}
		for i, e := range resp.Errors {
			want := fmt.Sprintf("_entities.%d", i)
			if got := strings.Join(pathStrings(e.Path), "."); got != want {
				t.Fatalf("error[%d] path = %s, want %s", i, got, want)
			}
		}
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.batchReviewsCalls) != 1 || strings.Join(svc.batchReviewsCalls[0], ",") != "r1" {
			t.Fatalf("BatchGetReviews calls = %v, want one call with r1", svc.batchReviewsCalls)
		}
	})
}

func TestBatchFieldResolution(t *testing.T) {
	t.Run("grouped batch field collects across nested lists", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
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

	t.Run("grouped batch field missing key gives empty list", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [{__typename: "User", id: "nouser"}]) {
				... on User { id reviews { id } }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [{"id": "nouser", "reviews": []}]}`)
	})

	t.Run("single batch field missing is null and duplicate errors", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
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
		h := buildFederationHandler(t, svc, nil)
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

func TestNonBatchRPCFieldResolution(t *testing.T) {
	t.Run("other subgraph parent calls per parent with ID to integer key", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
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
		ids := []int32{svc.recentReviewsCalls[0].userID, svc.recentReviewsCalls[1].userID}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		if ids[0] != 42 || ids[1] != 43 {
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
		h := buildFederationHandler(t, svc, nil)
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
		h := buildFederationHandler(t, svc, nil)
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
			return &federationv1.RecentReviewsByUserResponse{Reviews: []*federationv1.Review{{Id: fmt.Sprintf("recent-%d", req.GetUserId())}}}, nil
		}
		h := buildFederationHandler(t, svc, nil)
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
		h := buildFederationHandler(t, svc, nil)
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
		h := buildFederationHandler(t, svc, nil)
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

func TestFederationReferences(t *testing.T) {
	t.Run("local entity reference batches across parents", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			team(id: "t1") { members { id product { name } } }
		}`, nil, nil)
		assertJSONData(t, resp, `{"team": {"members": [
			{"id": "m1", "product": {"name": "p-one"}},
			{"id": "m2", "product": {"name": "p-two"}}
		]}}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.batchProductsCalls) != 1 || fmt.Sprint(svc.batchProductsCalls[0]) != "[1 2]" {
			t.Fatalf("BatchGetProducts calls = %v, want one call with [1 2]", svc.batchProductsCalls)
		}
	})

	t.Run("local reference batches across nested lists", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{ teams { members { id product { name } } } }`, nil, nil)
		assertJSONData(t, resp, `{"teams": [
			{"members": [
				{"id": "m1", "product": {"name": "p-one"}},
				{"id": "m2", "product": {"name": "p-two"}}
			]},
			{"members": [
				{"id": "m3", "product": {"name": "p-three"}},
				{"id": "m4", "product": {"name": "p-four"}}
			]}
		]}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.batchProductsCalls) != 2 {
			t.Fatalf("BatchGetProducts calls = %v, want 2 chunks", svc.batchProductsCalls)
		}
		var gotCalls []string
		for _, call := range svc.batchProductsCalls {
			gotCalls = append(gotCalls, fmt.Sprint(call))
		}
		sort.Strings(gotCalls)
		if fmt.Sprint(gotCalls) != fmt.Sprint([]string{"[1 2]", "[3 4]"}) {
			t.Fatalf("BatchGetProducts calls = %v, want [1 2] and [3 4]", gotCalls)
		}
	})

	t.Run("local reference zero and missing keys", func(t *testing.T) {
		svc := newTestFederationService()
		svc.getTeamFunc = func(context.Context, *federationv1.GetTeamRequest) (*federationv1.GetTeamResponse, error) {
			return &federationv1.GetTeamResponse{Team: &federationv1.Team{
				Id: "t1",
				Members: []*federationv1.Member{
					{Id: "zero", ProductId: 0},
					{Id: "missing", ProductId: 999},
					{Id: "found", ProductId: 1},
				},
			}}, nil
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{ team(id: "t1") { members { id product { name } } } }`, nil, nil)
		assertJSONData(t, resp, `{"team": {"members": [
			{"id": "zero", "product": null},
			{"id": "missing", "product": null},
			{"id": "found", "product": {"name": "p-one"}}
		]}}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.batchProductsCalls) != 1 || fmt.Sprint(svc.batchProductsCalls[0]) != "[999 1]" {
			t.Fatalf("BatchGetProducts calls = %v, want single call without zero", svc.batchProductsCalls)
		}
	})

	t.Run("local reference duplicate results error", func(t *testing.T) {
		svc := newTestFederationService()
		svc.batchProductsFunc = func([]int32) ([]*federationv1.Product, error) {
			return []*federationv1.Product{{Id: 1, Name: "a"}, {Id: 1, Name: "b"}}, nil
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{ team(id: "t1") { members { id product { name } } } }`, nil, nil)
		assertJSONDataOnly(t, resp, `{"team": {"members": [
			{"id": "m1", "product": null},
			{"id": "m2", "product": null}
		]}}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "team.members.0.product" {
			t.Fatalf("path = %s", got)
		}
		if !strings.Contains(resp.Errors[0].Message, "multiple") {
			t.Fatalf("message = %q", resp.Errors[0].Message)
		}
	})

	t.Run("local reference RPC error marks each parent", func(t *testing.T) {
		svc := newTestFederationService()
		svc.batchProductsFunc = func([]int32) ([]*federationv1.Product, error) {
			return nil, connect.NewError(connect.CodeUnavailable, "products down")
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{ team(id: "t1") { members { id product { name } } } }`, nil, nil)
		assertJSONDataOnly(t, resp, `{"team": {"members": [
			{"id": "m1", "product": null},
			{"id": "m2", "product": null}
		]}}`)
		if len(resp.Errors) != 2 {
			t.Fatalf("errors = %+v, want 2", resp.Errors)
		}
		paths := []string{
			strings.Join(pathStrings(resp.Errors[0].Path), "."),
			strings.Join(pathStrings(resp.Errors[1].Path), "."),
		}
		sort.Strings(paths)
		want := []string{"team.members.0.product", "team.members.1.product"}
		if fmt.Sprint(paths) != fmt.Sprint(want) {
			t.Fatalf("paths = %v, want %v", paths, want)
		}
		for _, e := range resp.Errors {
			if e.Message != "products down" || e.Extensions["code"] != "UNAVAILABLE" {
				t.Fatalf("error = %+v", e)
			}
		}
	})

	t.Run("other subgraph reference returns key only without RPC", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{ review(id: "r1") { id author { __typename id } } }`, nil, nil)
		assertJSONData(t, resp, `{"review": {"id": "r1", "author": {"__typename": "User", "id": "u1"}}}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.batchReviewsCalls) != 0 || len(svc.batchProductsCalls) != 0 {
			t.Fatalf("unexpected RPC calls: reviews=%v products=%v", svc.batchReviewsCalls, svc.batchProductsCalls)
		}
	})

	t.Run("zero reference keys resolve to null without RPC", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{ review(id: "rz") { id author { id } product { name } } }`, nil, nil)
		assertJSONData(t, resp, `{"review": {"id": "rz", "author": null, "product": null}}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.batchProductsCalls) != 0 {
			t.Fatalf("BatchGetProducts calls = %v, want none", svc.batchProductsCalls)
		}
	})

	t.Run("repeated reference resolves elements in parent order", func(t *testing.T) {
		svc := newTestFederationService()
		svc.getTeamFunc = func(context.Context, *federationv1.GetTeamRequest) (*federationv1.GetTeamResponse, error) {
			return &federationv1.GetTeamResponse{Team: &federationv1.Team{Id: "t1", ProductIds: []int32{1, 2, 1}}}, nil
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{ team(id: "t1") { products { id name } } }`, nil, nil)
		assertJSONData(t, resp, `{"team": {"products": [
			{"id": 1, "name": "p-one"},
			{"id": 2, "name": "p-two"},
			{"id": 1, "name": "p-one"}
		]}}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.batchProductsCalls) != 1 || fmt.Sprint(svc.batchProductsCalls[0]) != "[1 2]" {
			t.Fatalf("BatchGetProducts calls = %v, want one call with [1 2]", svc.batchProductsCalls)
		}
	})

	t.Run("repeated reference zero element errors", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{ team(id: "t1") { products { name } } }`, nil, nil)
		assertJSONDataOnly(t, resp, `{"team": {"products": null}}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "team.products.3" {
			t.Fatalf("path = %s, want team.products.3", got)
		}
	})

	t.Run("non-null reference zero value errors", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{ note(id: "n1") { id author { id } } }`, nil, nil)
		assertJSONData(t, resp, `{"note": {"id": "n1", "author": {"id": "u1"}}}`)

		svc.getNoteFunc = func(_ context.Context, req *federationv1.GetNoteRequest) (*federationv1.GetNoteResponse, error) {
			return &federationv1.GetNoteResponse{Note: &federationv1.Note{Id: req.GetId(), AuthorId: ""}}, nil
		}
		resp = doGraphQL(t, h, `{ note(id: "n2") { id author { id } } }`, nil, nil)
		assertJSONDataOnly(t, resp, `{"note": null}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "note.author" {
			t.Fatalf("path = %s, want note.author", got)
		}
	})
}

func TestFederationInterceptors(t *testing.T) {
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
	h := buildFederationHandler(t, svc, server)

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
		federationv1connect.FederationServiceBatchGetReviewsProcedure,
		federationv1connect.FederationServiceBatchGetProductsProcedure,
		federationv1connect.FederationServiceBatchGetUserReviewsProcedure,
	} {
		if counts[want] != 1 {
			t.Fatalf("interceptor saw %q %d times, want 1; all=%v", want, counts[want], procedures)
		}
	}
}
