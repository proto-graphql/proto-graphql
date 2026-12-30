package model

import reviewsv1 "github.com/proto-graphql/proto-graphql/go/examples/reviews/gen/reviews/v1"

// Review wraps the proto message so the federation plugin can use the generated
// Go type as an entity without copying its fields.
type Review struct {
	*reviewsv1.Review
}

func (Review) IsEntity() {}

// User is the key-only User value resolved from another subgraph.
type User struct {
	ID string `json:"id"`
}

func (User) IsEntity() {}

// CreateReviewResponse is the GraphQL result of Mutation.createReview.
type CreateReviewResponse struct {
	Review *Review `json:"review"`
}
