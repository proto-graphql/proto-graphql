// Command reviews runs an example Connect service that is also a GraphQL
// Federation subgraph.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"sync"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	reviewsv1 "github.com/proto-graphql/proto-graphql/go/examples/reviews/gen/reviews/v1"
	"github.com/proto-graphql/proto-graphql/go/examples/reviews/gen/reviews/v1/reviewsv1connect"
	reviewsv1graphqlconnect "github.com/proto-graphql/proto-graphql/go/examples/reviews/gen/reviews/v1/reviewsv1graphqlconnect"
	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
)

func main() {
	addr := flag.String("addr", "localhost:8080", "address to listen on")
	flag.Parse()

	mux, err := newMux()
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("listening on http://%s", *addr)
	log.Fatal(http.ListenAndServe(*addr, mux))
}

func newMux() (*http.ServeMux, error) {
	server := connect.NewServer(logRPC)
	reviewsv1connect.RegisterReviewServiceHandler(server, newReviewService())

	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	if err := graphqlconnect.Mount(mux, "/graphql/reviews", server,
		reviewsv1graphqlconnect.ReviewServiceSubgraph,
	); err != nil {
		return nil, err
	}
	return mux, nil
}

func logRPC(next connect.ServerFunc) connect.ServerFunc {
	return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
		log.Printf("rpc %s", spec.Procedure)
		return next(ctx, spec, stream)
	}
}

type reviewService struct {
	mu      sync.Mutex
	reviews map[string]*reviewsv1.Review
	order   []string
	nextID  int
}

func newReviewService() *reviewService {
	svc := &reviewService{
		reviews: map[string]*reviewsv1.Review{},
		nextID:  4,
	}
	for _, r := range []*reviewsv1.Review{
		{Id: "r1", Body: "Great introduction", AuthorId: "u1"},
		{Id: "r2", Body: "Useful details", AuthorId: "u1"},
		{Id: "r3", Body: "Could be clearer", AuthorId: "u2"},
	} {
		svc.reviews[r.Id] = r
		svc.order = append(svc.order, r.Id)
	}
	return svc
}

func (s *reviewService) GetReview(_ context.Context, req *reviewsv1.GetReviewRequest) (*reviewsv1.GetReviewResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &reviewsv1.GetReviewResponse{Review: s.reviews[req.GetId()]}, nil
}

func (s *reviewService) BatchGetReviews(_ context.Context, req *reviewsv1.BatchGetReviewsRequest) (*reviewsv1.BatchGetReviewsResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var reviews []*reviewsv1.Review
	for _, id := range req.GetIds() {
		if r := s.reviews[id]; r != nil {
			reviews = append(reviews, r)
		}
	}
	return &reviewsv1.BatchGetReviewsResponse{Reviews: reviews}, nil
}

func (s *reviewService) CreateReview(_ context.Context, req *reviewsv1.CreateReviewRequest) (*reviewsv1.CreateReviewResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := &reviewsv1.Review{
		Id:       fmt.Sprintf("r%d", s.nextID),
		Body:     req.GetBody(),
		AuthorId: req.GetAuthorId(),
	}
	s.nextID++
	s.reviews[r.Id] = r
	s.order = append(s.order, r.Id)
	return &reviewsv1.CreateReviewResponse{Review: r}, nil
}

func (s *reviewService) ListReviewsByUser(_ context.Context, req *reviewsv1.ListReviewsByUserRequest) (*reviewsv1.ListReviewsByUserResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var reviews []*reviewsv1.Review
	for _, id := range s.order {
		r := s.reviews[id]
		if r.GetAuthorId() != req.GetUserId() {
			continue
		}
		if req.PageSize != nil && req.GetPageSize() >= 0 && int32(len(reviews)) >= req.GetPageSize() {
			break
		}
		reviews = append(reviews, r)
	}
	return &reviewsv1.ListReviewsByUserResponse{Reviews: reviews}, nil
}
