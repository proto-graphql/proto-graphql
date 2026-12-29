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
// The subgraph follows the federation dialect selected in the embedded
// definition. With the apollo2 dialect it follows the Apollo Federation 2
// subgraph protocol: it adds the runtime `_service` field and, when the service
// has entities, `_entities`; exposes declared lookup fields on Query as
// ordinary fields; and resolves reference fields through the entity's resolver
// or as key-only values for types from other subgraphs. With the experimental
// graphql dialect it follows the draft GraphQL Federation specification: it
// exposes no `_service` or `_entities` fields, marks lookup fields with
// `@lookup` (and `@internal` for internal lookups) on Query, and resolves
// reference fields through the target entity's lookup field or as key-only
// values. In both dialects it executes fields added to types from other
// subgraphs.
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
