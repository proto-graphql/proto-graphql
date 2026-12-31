package reviewsgraph

import (
	"context"

	"github.com/proto-graphql/proto-graphql/go/benchmarks/gql/reviews/model"
	reviewsv1 "github.com/proto-graphql/proto-graphql/go/examples/reviews/gen/reviews/v1"
)

// RPC is the reviews RPC surface the resolvers call.
type RPC interface {
	GetReview(context.Context, *reviewsv1.GetReviewRequest) (*reviewsv1.GetReviewResponse, error)
	ListReviewsByUser(context.Context, *reviewsv1.ListReviewsByUserRequest) (*reviewsv1.ListReviewsByUserResponse, error)
	CreateReview(context.Context, *reviewsv1.CreateReviewRequest) (*reviewsv1.CreateReviewResponse, error)
}

// Resolver calls RPC directly or through connect.Server.Call.
type Resolver struct {
	rpc RPC
}

func NewResolver(rpc RPC) *Resolver {
	return &Resolver{rpc: rpc}
}

func wrapReview(review *reviewsv1.Review) *model.Review {
	if review == nil {
		return nil
	}
	return &model.Review{Review: review}
}

func wrapReviews(reviews []*reviewsv1.Review) []*model.Review {
	out := make([]*model.Review, len(reviews))
	for i, review := range reviews {
		out[i] = wrapReview(review)
	}
	return out
}
