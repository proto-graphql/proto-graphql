package batchgraph

import (
	"context"

	benchv1 "github.com/proto-graphql/proto-graphql/go/benchmarks/gen/bench/v1"
)

// RPC is the batch reviews RPC surface the resolvers call.
type RPC interface {
	BatchGetReviews(context.Context, *benchv1.BatchGetReviewsRequest) (*benchv1.BatchGetReviewsResponse, error)
}

// Resolver calls RPC directly or through connect.Server.Call.
type Resolver struct {
	rpc RPC
}

func NewResolver(rpc RPC) *Resolver {
	return &Resolver{rpc: rpc}
}
