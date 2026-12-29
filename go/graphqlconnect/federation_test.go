package graphqlconnect_test

import (
	"context"
	"fmt"
	"net/http"
	"sort"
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
	userID string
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

	getReviewCalls      []string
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
	accountLabelCalls   []int64
	ownerLabelCalls     []int64
	groupLabelCalls     []string
	shelfLabelCalls     []int32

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
		LeadReviewId:       "r1",
		ReviewIds:          []string{"r1", "r1", "r3"},
	}
}

func (s *testFederationService) GetReview(ctx context.Context, req *federationv1.GetReviewRequest) (*federationv1.GetReviewResponse, error) {
	s.mu.Lock()
	s.getReviewCalls = append(s.getReviewCalls, req.GetId())
	hook := s.getReviewFunc
	s.mu.Unlock()
	if hook != nil {
		return hook(ctx, req)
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

func (s *testFederationService) GetNumericRecord(_ context.Context, req *federationv1.GetNumericRecordRequest) (*federationv1.NumericRecord, error) {
	return &federationv1.NumericRecord{Id: req.GetId(), Label: fmt.Sprintf("record-%d", req.GetId())}, nil
}

func (s *testFederationService) BatchGetNumericRecords(_ context.Context, req *federationv1.BatchGetNumericRecordsRequest) (*federationv1.BatchGetNumericRecordsResponse, error) {
	var out []*federationv1.NumericBatchRecord
	for _, id := range req.GetIds() {
		out = append(out, &federationv1.NumericBatchRecord{Id: id, Label: fmt.Sprintf("record-%d", id)})
	}
	return &federationv1.BatchGetNumericRecordsResponse{Records: out}, nil
}

func (s *testFederationService) GetNumericRefs(_ context.Context, _ *federationv1.GetNumericRefsRequest) (*federationv1.NumericRefs, error) {
	return &federationv1.NumericRefs{Id: "refs", SingleRecordId: 1, RecordIds: []int64{1, 2, 1}}, nil
}

func (s *testFederationService) ListAccountLabel(_ context.Context, req *federationv1.AccountLabelRequest) (*federationv1.LabelResponse, error) {
	s.mu.Lock()
	s.accountLabelCalls = append(s.accountLabelCalls, req.GetAccountId())
	s.mu.Unlock()
	return &federationv1.LabelResponse{Label: fmt.Sprintf("account-%d", req.GetAccountId())}, nil
}

func (s *testFederationService) ListOwnerLabel(_ context.Context, req *federationv1.ListOwnerLabelRequest) (*federationv1.LabelResponse, error) {
	s.mu.Lock()
	s.ownerLabelCalls = append(s.ownerLabelCalls, req.GetOwnerId())
	s.mu.Unlock()
	return &federationv1.LabelResponse{Label: fmt.Sprintf("owner-%d", req.GetOwnerId())}, nil
}

func (s *testFederationService) ListGroupLabel(_ context.Context, req *federationv1.ListGroupLabelRequest) (*federationv1.LabelResponse, error) {
	s.mu.Lock()
	s.groupLabelCalls = append(s.groupLabelCalls, req.GetGroupName())
	s.mu.Unlock()
	return &federationv1.LabelResponse{Label: "group-" + req.GetGroupName()}, nil
}

func (s *testFederationService) ListShelfLabel(_ context.Context, req *federationv1.ListShelfLabelRequest) (*federationv1.LabelResponse, error) {
	s.mu.Lock()
	s.shelfLabelCalls = append(s.shelfLabelCalls, req.GetShelfNo())
	s.mu.Unlock()
	return &federationv1.LabelResponse{Label: fmt.Sprintf("shelf-%d", req.GetShelfNo())}, nil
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
		Id:       "recent-" + req.GetUserId(),
		Body:     "recent",
		AuthorId: req.GetUserId(),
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

func TestLookupFieldResolution(t *testing.T) {
	t.Run("Get lookup calls RPC once per field and missing returns null", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `query($id: ID!) {
			a: review(id: "r1") { id body }
			b: review(id: "missing") { id body }
			c: review(id: $id) { id body }
		}`, map[string]any{"id": "r3"}, nil)
		assertJSONData(t, resp, `{
			"a": {"id": "r1", "body": "b1"},
			"b": null,
			"c": {"id": "r3", "body": "b3"}
		}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %+v, want none", resp.Errors)
		}
		svc.mu.Lock()
		calls := append([]string(nil), svc.getReviewCalls...)
		svc.mu.Unlock()
		sort.Strings(calls)
		if fmt.Sprint(calls) != "[missing r1 r3]" {
			t.Fatalf("GetReview calls = %v, want [missing r1 r3]", calls)
		}
	})

	t.Run("Get lookup NOT_FOUND returns null without errors", func(t *testing.T) {
		svc := newTestFederationService()
		svc.getReviewFunc = func(context.Context, *federationv1.GetReviewRequest) (*federationv1.GetReviewResponse, error) {
			return nil, connect.NewError(connect.CodeNotFound, "review not found")
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			a: review(id: "r1") { id }
			b: review(id: "r2") { id }
		}`, nil, nil)
		assertJSONData(t, resp, `{"a": null, "b": null}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %+v, want none", resp.Errors)
		}
	})

	t.Run("Get lookup other RPC error propagates", func(t *testing.T) {
		svc := newTestFederationService()
		svc.getReviewFunc = func(context.Context, *federationv1.GetReviewRequest) (*federationv1.GetReviewResponse, error) {
			return nil, connect.NewError(connect.CodeUnavailable, "review down")
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{ review(id: "r1") { id } }`, nil, nil)
		assertJSONDataOnly(t, resp, `{"review": null}`)
		if len(resp.Errors) != 1 || resp.Errors[0].Message != "review down" || resp.Errors[0].Extensions["code"] != "UNAVAILABLE" {
			t.Fatalf("errors = %+v", resp.Errors)
		}
	})

	t.Run("BatchGet lookup batches sibling aliases and fragments", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `query($skip: Boolean!) {
			a: product(id: 1) { id name }
			b: product(id: 2) { id name }
			c: product(id: 1) { id name }
			skipped: product(id: 3) @skip(if: $skip) { id name }
			...F
		}
		fragment F on Query {
			d: product(id: 2) { id name }
		}`, map[string]any{"skip": true}, nil)
		assertJSONData(t, resp, `{
			"a": {"id": 1, "name": "p-one"},
			"b": {"id": 2, "name": "p-two"},
			"c": {"id": 1, "name": "p-one"},
			"d": {"id": 2, "name": "p-two"}
		}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %+v, want none", resp.Errors)
		}
		svc.mu.Lock()
		calls := append([][]int32(nil), svc.batchProductsCalls...)
		svc.mu.Unlock()
		if len(calls) != 1 || fmt.Sprint(calls[0]) != "[1 2]" {
			t.Fatalf("BatchGetProducts calls = %v, want one call with [1 2]", calls)
		}
	})

	t.Run("BatchGet lookup splits by max batch size and missing key is null", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			p1: product(id: 1) { id name }
			p2: product(id: 2) { id name }
			p3: product(id: 3) { id name }
			p4: product(id: 4) { id name }
			p5: product(id: 5) { id name }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"p1": {"id": 1, "name": "p-one"},
			"p2": {"id": 2, "name": "p-two"},
			"p3": {"id": 3, "name": "p-three"},
			"p4": {"id": 4, "name": "p-four"},
			"p5": null
		}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %+v, want none", resp.Errors)
		}
		svc.mu.Lock()
		calls := append([][]int32(nil), svc.batchProductsCalls...)
		svc.mu.Unlock()
		if len(calls) != 3 {
			t.Fatalf("BatchGetProducts calls = %v, want 3", calls)
		}
		var got []string
		for _, call := range calls {
			got = append(got, fmt.Sprint(call))
		}
		sort.Strings(got)
		want := []string{"[1 2]", "[3 4]", "[5]"}
		sort.Strings(want)
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("BatchGetProducts calls = %v, want chunks %v", got, want)
		}
	})

	t.Run("BatchGet lookup duplicate result errors per field", func(t *testing.T) {
		svc := newTestFederationService()
		svc.batchProductsFunc = func([]int32) ([]*federationv1.Product, error) {
			return []*federationv1.Product{
				{Id: 1, Name: "first"},
				{Id: 1, Name: "second"},
				{Id: 3, Name: "p-three"},
			}, nil
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			dup: product(id: 1) { id name }
			ok: product(id: 3) { id name }
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{
			"dup": null,
			"ok": {"id": 3, "name": "p-three"}
		}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "dup" {
			t.Fatalf("path = %s, want dup", got)
		}
		if !strings.Contains(resp.Errors[0].Message, "multiple") {
			t.Fatalf("message = %q", resp.Errors[0].Message)
		}
	})

	t.Run("BatchGet lookup RPC error marks all lookups in the call", func(t *testing.T) {
		svc := newTestFederationService()
		svc.batchProductsFunc = func([]int32) ([]*federationv1.Product, error) {
			return nil, connect.NewError(connect.CodeUnavailable, "products down")
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			a: product(id: 1) { id }
			b: product(id: 2) { id }
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"a": null, "b": null}`)
		if len(resp.Errors) != 2 {
			t.Fatalf("errors = %+v, want 2", resp.Errors)
		}
		for i, wantPath := range [][]string{{"a"}, {"b"}} {
			if got := strings.Join(pathStrings(resp.Errors[i].Path), "."); got != strings.Join(wantPath, ".") {
				t.Fatalf("error[%d] path = %s, want %v", i, got, wantPath)
			}
			if resp.Errors[i].Message != "products down" || resp.Errors[i].Extensions["code"] != "UNAVAILABLE" {
				t.Fatalf("error[%d] = %+v", i, resp.Errors[i])
			}
		}
		svc.mu.Lock()
		calls := append([][]int32(nil), svc.batchProductsCalls...)
		svc.mu.Unlock()
		if len(calls) != 1 || fmt.Sprint(calls[0]) != "[1 2]" {
			t.Fatalf("BatchGetProducts calls = %v, want one call with [1 2]", calls)
		}
	})

	t.Run("BatchGet lookup NOT_FOUND is an RPC error", func(t *testing.T) {
		svc := newTestFederationService()
		svc.batchProductsFunc = func([]int32) ([]*federationv1.Product, error) {
			return nil, connect.NewError(connect.CodeNotFound, "products not found")
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			a: product(id: 1) { id }
			b: product(id: 2) { id }
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"a": null, "b": null}`)
		if len(resp.Errors) != 2 {
			t.Fatalf("errors = %+v, want 2", resp.Errors)
		}
		for i, wantPath := range [][]string{{"a"}, {"b"}} {
			if got := strings.Join(pathStrings(resp.Errors[i].Path), "."); got != strings.Join(wantPath, ".") {
				t.Fatalf("error[%d] path = %s, want %v", i, got, wantPath)
			}
			if resp.Errors[i].Message != "products not found" || resp.Errors[i].Extensions["code"] != "NOT_FOUND" {
				t.Fatalf("error[%d] = %+v", i, resp.Errors[i])
			}
		}
	})

	t.Run("automatic lookup resolves fields on type from another subgraph", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			userById(id: "u1") {
				__typename
				id
				reviews { id body }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"userById": {
				"__typename": "User",
				"id": "u1",
				"reviews": [{"id": "r2", "body": "b2"}, {"id": "r1", "body": "b1"}]
			}
		}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %+v, want none", resp.Errors)
		}
		svc.mu.Lock()
		userCalls := append([][]string(nil), svc.userReviewsCalls...)
		svc.mu.Unlock()
		if len(userCalls) != 1 || fmt.Sprint(userCalls[0]) != "[u1]" {
			t.Fatalf("BatchGetUserReviews calls = %v, want one call with [u1]", userCalls)
		}
	})
}

func TestAutomaticLookupKeyCodec(t *testing.T) {
	t.Run("Int64 key rejects invalid value", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{ ownerById(id: "abc") { id } }`, nil, nil)
		assertJSONDataOnly(t, resp, `{"ownerById": null}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "ownerById" {
			t.Fatalf("path = %s, want ownerById", got)
		}
		if resp.Errors[0].Extensions != nil {
			t.Fatalf("extensions = %v, want none", resp.Errors[0].Extensions)
		}
		if !strings.Contains(resp.Errors[0].Message, "64-bit signed integer") {
			t.Fatalf("message = %q, want Int64 decode error", resp.Errors[0].Message)
		}
	})

	t.Run("Int64 key normalizes number and string", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			a: ownerById(id: 7) { id label }
			b: ownerById(id: "7") { id label }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"a": {"id": "7", "label": "owner-7"},
			"b": {"id": "7", "label": "owner-7"}
		}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %+v, want none", resp.Errors)
		}
	})

	t.Run("ID key coerces integer to string", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			a: userById(id: 43) { id }
			b: userById(id: "43") { id }
		}`, nil, nil)
		assertJSONData(t, resp, `{"a": {"id": "43"}, "b": {"id": "43"}}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %+v, want none", resp.Errors)
		}
	})

	t.Run("automatic lookup reaches fields carried by multiple bindings", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			userById(id: "u1") {
				id
				reviews { id }
				featuredReview { id }
				recentReviews { id }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"userById": {
				"id": "u1",
				"reviews": [{"id": "r2"}, {"id": "r1"}],
				"featuredReview": {"id": "r2"},
				"recentReviews": [{"id": "recent-u1"}]
			}
		}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %+v, want none", resp.Errors)
		}
	})

	t.Run("String and Int keys preserve values", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			groupById(id: "g1") { id label }
			shelfById(id: 3) { id label }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"groupById": {"id": "g1", "label": "group-g1"},
			"shelfById": {"id": 3, "label": "shelf-3"}
		}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %+v, want none", resp.Errors)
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
			userById(id: "nouser") { id reviews { id } }
		}`, nil, nil)
		assertJSONData(t, resp, `{"userById": {"id": "nouser", "reviews": []}}`)
	})

	t.Run("single batch field missing is null and duplicate errors", func(t *testing.T) {
		svc := newTestFederationService()
		svc.featuredReviewFunc = func(ids []string) ([]*federationv1.Review, error) {
			var out []*federationv1.Review
			for _, id := range ids {
				switch id {
				case "u1":
					out = append(out,
						&federationv1.Review{Id: "a1", AuthorId: "u1"},
						&federationv1.Review{Id: "a2", AuthorId: "u1"},
					)
				case "u3":
					out = append(out, &federationv1.Review{Id: "r5", AuthorId: "u3", Body: "b5"})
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
				{"user": {"id": "u1", "featuredReview": null}},
				{"user": {"id": "u2", "featuredReview": null}}
			]},
			{"members": [
				{"user": {"id": "u1", "featuredReview": null}},
				{"user": {"id": "u3", "featuredReview": {"id": "r5"}}}
			]}
		]}`)
		if len(resp.Errors) != 2 {
			t.Fatalf("errors = %+v, want 2", resp.Errors)
		}
		var gotPaths []string
		for _, e := range resp.Errors {
			gotPaths = append(gotPaths, strings.Join(pathStrings(e.Path), "."))
			if !strings.Contains(e.Message, "multiple") {
				t.Fatalf("message = %q", e.Message)
			}
		}
		sort.Strings(gotPaths)
		wantPaths := []string{
			"teams.0.members.0.user.featuredReview",
			"teams.1.members.0.user.featuredReview",
		}
		if fmt.Sprint(gotPaths) != fmt.Sprint(wantPaths) {
			t.Fatalf("error paths = %v, want %v", gotPaths, wantPaths)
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
		if fmt.Sprint(gotCalls) != fmt.Sprint([]string{"u1,u2", "u3"}) {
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
	t.Run("other subgraph parent calls per parent with ID key", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			a: userById(id: "42") { recentReviews(limit: 2) { id } }
			b: userById(id: 43) { recentReviews(limit: 2) { id } }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"a": {"recentReviews": [{"id": "recent-42"}]},
			"b": {"recentReviews": [{"id": "recent-43"}]}
		}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.recentReviewsCalls) != 2 {
			t.Fatalf("RecentReviewsByUser calls = %+v, want 2", svc.recentReviewsCalls)
		}
		ids := []string{svc.recentReviewsCalls[0].userID, svc.recentReviewsCalls[1].userID}
		sort.Strings(ids)
		if fmt.Sprint(ids) != "[42 43]" {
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
			a: review(id: "r1") { id relatedReviews(limit: 1) { id } }
			b: review(id: "r3") { id relatedReviews(limit: 1) { id } }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"a": {"id": "r1", "relatedReviews": [{"id": "r1"}]},
			"b": {"id": "r3", "relatedReviews": [{"id": "r3"}]}
		}`)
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
			a: review(id: "r1") { id inRegion { id } }
			b: review(id: "r2") { id inRegion { id } }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"a": {"id": "r1", "inRegion": [{"id": "r1"}]},
			"b": {"id": "r2", "inRegion": [{"id": "r2"}]}
		}`)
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
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			a: userById(id: "42") { recentReviews { id } }
			b: userById(id: "43") { recentReviews { id } }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"a": {"recentReviews": [{"id": "recent-42"}]},
			"b": {"recentReviews": [{"id": "recent-43"}]}
		}`)
	})

	t.Run("per-parent abort panic is not wrapped", func(t *testing.T) {
		svc := newTestFederationService()
		svc.recentReviewsFunc = func(context.Context, *federationv1.RecentReviewsByUserRequest) (*federationv1.RecentReviewsByUserResponse, error) {
			panic(http.ErrAbortHandler)
		}
		h := buildFederationHandler(t, svc, nil)
		query := `{ userById(id: "42") { recentReviews { id } } }`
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
		query := `{
			a: userById(id: "42") { recentReviews { id } }
			b: userById(id: "43") { recentReviews { id } }
		}`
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

	t.Run("Get lookup reference resolves single and list per field position", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			team(id: "t1") {
				leadReview { id body }
				reviewList { id body }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{"team": {
			"leadReview": {"id": "r1", "body": "b1"},
			"reviewList": [
				{"id": "r1", "body": "b1"},
				{"id": "r1", "body": "b1"},
				{"id": "r3", "body": "b3"}
			]
		}}`)
		svc.mu.Lock()
		calls := append([]string(nil), svc.getReviewCalls...)
		svc.mu.Unlock()
		sort.Strings(calls)
		if fmt.Sprint(calls) != "[r1 r1 r3]" {
			t.Fatalf("GetReview calls = %v, want [r1 r1 r3]", calls)
		}
	})

	t.Run("Get lookup reference NOT_FOUND is missing result", func(t *testing.T) {
		svc := newTestFederationService()
		svc.getReviewFunc = func(context.Context, *federationv1.GetReviewRequest) (*federationv1.GetReviewResponse, error) {
			return nil, connect.NewError(connect.CodeNotFound, "review not found")
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			team(id: "t1") {
				leadReview { id }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{"team": {"leadReview": null}}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %+v, want none", resp.Errors)
		}

		resp = doGraphQL(t, h, `{
			team(id: "t1") {
				reviewList { id }
			}
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"team": {"reviewList": null}}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "team.reviewList.0" {
			t.Fatalf("path = %s, want team.reviewList.0", got)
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
		review(id: "r1") {
			id
			product { name }
			author { reviews { id } }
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
