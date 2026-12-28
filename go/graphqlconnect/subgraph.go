// Package graphqlconnect runs GraphQL subgraphs backed by Connect services.
//
// protoc-gen-graphqlconnect generates a Subgraph definition for a service.
// Mount the handler on an HTTP mux together with the Connect server so GraphQL
// requests execute the server's RPCs, interceptors, and implementations:
//
//	server := connect.NewServer()
//	reviewsv1connect.RegisterReviewServiceHandler(server, impl)
//	mux := http.NewServeMux()
//	connecthttp.Mount(mux, server)
//	err := graphqlconnect.Mount(mux, "/graphql/reviews", server,
//		reviewsv1graphqlconnect.ReviewServiceSubgraph,
//		graphqlconnect.WithScalar("DateTime", graphqlconnect.DateTimeISO8601),
//	)
//
// The subgraph supports Apollo Federation. It serves _entities for entities
// with an entity resolver RPC and for types owned by other subgraphs, resolves
// reference fields and batch RPC fields by key, and executes fields added to
// types from other subgraphs. The _service field returns the printed subgraph
// SDL without the federation runtime definitions.
package graphqlconnect

// Subgraph is the translated definition of one GraphQL subgraph, as embedded
// in generated code by protoc-gen-graphqlconnect.
type Subgraph struct {
	definition string
}

// NewSubgraph wraps the definition embedded by protoc-gen-graphqlconnect.
//
// It only stores the string: it does not decode or validate the definition and
// never panics. Generated code calls NewSubgraph while initializing package
// variables, so a malformed definition must not panic during initialization.
func NewSubgraph(definition string) *Subgraph {
	return &Subgraph{definition: definition}
}
