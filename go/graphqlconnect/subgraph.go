// Package graphqlconnect provides the definitions for GraphQL subgraphs
// generated from Connect services by protoc-gen-graphqlconnect.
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
// variables, so a malformed definition must fail when the subgraph is mounted
// rather than during package initialization.
func NewSubgraph(definition string) *Subgraph {
	return &Subgraph{definition: definition}
}
