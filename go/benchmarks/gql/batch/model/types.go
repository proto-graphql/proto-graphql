package model

import benchv1 "github.com/proto-graphql/proto-graphql/go/benchmarks/gen/bench/v1"

// Review wraps the proto message so the federation plugin can use the generated
// Go type as an entity without copying its fields.
type Review struct {
	*benchv1.Review
}

func (Review) IsEntity() {}
