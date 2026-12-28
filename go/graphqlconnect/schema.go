package graphqlconnect

import (
	"fmt"

	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	"github.com/proto-graphql/proto-graphql/go/internal/sdl"
)

// federationSchemaDefinitions declares the federation directives used by the
// source schema. They are prepended when the SDL is parsed so the printed SDL
// keeps the shape of a source schema without repeating these definitions.
const federationSchemaDefinitions = `
directive @key(fields: FieldSelectionSet!) repeatable on OBJECT | INTERFACE
directive @shareable repeatable on OBJECT | FIELD_DEFINITION
directive @lookup on FIELD_DEFINITION
directive @internal on OBJECT | FIELD_DEFINITION
scalar FieldSelectionSet
`

func buildSchema(irDoc *ir.Subgraph) (*ast.Schema, error) {
	printed := sdl.Print(irDoc)
	source := federationSchemaDefinitions + "\n" + printed
	schema, err := gqlparser.LoadSchema(&ast.Source{Name: "subgraph.graphql", Input: source})
	if err != nil {
		return nil, fmt.Errorf("build GraphQL schema: %w", err)
	}
	return schema, nil
}
