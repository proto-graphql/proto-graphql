// Package benchmarks compares graphqlconnect with gqlgen on the same reviews
// subgraph.
package benchmarks

import (
	"context"
	"fmt"

	reviewsv1 "github.com/proto-graphql/proto-graphql/go/examples/reviews/gen/reviews/v1"

	benchv1 "github.com/proto-graphql/proto-graphql/go/benchmarks/gen/bench/v1"
)

const (
	maxListSize   = 1000
	maxEntitySize = 100
)

// reviewService is a no-op reviews.v1.ReviewService implementation. Every RPC
// returns a message prepared at construction time; it does no I/O and no work
// besides selecting the prepared response.
type reviewService struct {
	getResponses   map[string]*reviewsv1.GetReviewResponse
	listResponses  map[int32]*reviewsv1.ListReviewsByUserResponse
	createResponse *reviewsv1.CreateReviewResponse
	fallbackGet    *reviewsv1.GetReviewResponse
}

func newReviewService() *reviewService {
	s := &reviewService{
		getResponses:  make(map[string]*reviewsv1.GetReviewResponse, maxListSize),
		listResponses: make(map[int32]*reviewsv1.ListReviewsByUserResponse, 4),
	}
	reviews := make([]*reviewsv1.Review, maxListSize)
	for i := range reviews {
		reviews[i] = &reviewsv1.Review{
			Id:       fmt.Sprintf("r%d", i),
			Body:     fmt.Sprintf("Review body %d", i),
			AuthorId: "u1",
		}
		s.getResponses[reviews[i].Id] = &reviewsv1.GetReviewResponse{Review: reviews[i]}
	}
	for _, n := range []int{10, 100, 1000} {
		s.listResponses[int32(n)] = &reviewsv1.ListReviewsByUserResponse{Reviews: reviews[:n]}
	}
	s.listResponses[0] = &reviewsv1.ListReviewsByUserResponse{Reviews: reviews[:2]}
	s.createResponse = &reviewsv1.CreateReviewResponse{Review: &reviewsv1.Review{
		Id:       "r-created",
		Body:     "Created review",
		AuthorId: "u1",
	}}
	s.fallbackGet = &reviewsv1.GetReviewResponse{Review: &reviewsv1.Review{
		Id:       "r-missing",
		Body:     "Missing review",
		AuthorId: "u1",
	}}
	return s
}

func (s *reviewService) GetReview(_ context.Context, req *reviewsv1.GetReviewRequest) (*reviewsv1.GetReviewResponse, error) {
	if resp := s.getResponses[req.GetId()]; resp != nil {
		return resp, nil
	}
	return s.fallbackGet, nil
}

func (s *reviewService) ListReviewsByUser(_ context.Context, req *reviewsv1.ListReviewsByUserRequest) (*reviewsv1.ListReviewsByUserResponse, error) {
	if resp := s.listResponses[req.GetPageSize()]; resp != nil {
		return resp, nil
	}
	return s.listResponses[0], nil
}

func (s *reviewService) CreateReview(_ context.Context, _ *reviewsv1.CreateReviewRequest) (*reviewsv1.CreateReviewResponse, error) {
	return s.createResponse, nil
}

// batchReviewService is a no-op bench.v1.ReviewService implementation.
type batchReviewService struct {
	responses map[int]*benchv1.BatchGetReviewsResponse
}

func newBatchReviewService() *batchReviewService {
	s := &batchReviewService{responses: make(map[int]*benchv1.BatchGetReviewsResponse, 3)}
	for _, n := range []int{1, 10, 100} {
		reviews := make([]*benchv1.Review, n)
		for i := range reviews {
			reviews[i] = &benchv1.Review{
				Id:   fmt.Sprintf("r%d", i),
				Body: fmt.Sprintf("Review body %d", i),
			}
		}
		s.responses[n] = &benchv1.BatchGetReviewsResponse{Reviews: reviews}
	}
	return s
}

func (s *batchReviewService) BatchGetReviews(_ context.Context, req *benchv1.BatchGetReviewsRequest) (*benchv1.BatchGetReviewsResponse, error) {
	if resp := s.responses[len(req.GetIds())]; resp != nil {
		return resp, nil
	}
	return s.responses[1], nil
}
