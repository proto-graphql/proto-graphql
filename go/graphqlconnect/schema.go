package graphqlconnect

import (
	"fmt"

	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	"github.com/proto-graphql/proto-graphql/go/internal/sdl"
)

const federationSchemaDefinitions = `
directive @link(url: String!, as: String, for: link__Purpose, import: [link__Import]) repeatable on SCHEMA
directive @key(fields: FieldSet!, resolvable: Boolean = true) repeatable on OBJECT | INTERFACE
directive @shareable repeatable on OBJECT | FIELD_DEFINITION
scalar FieldSet
scalar link__Import
enum link__Purpose { SECURITY EXECUTION }
`

func buildSchema(irDoc *ir.Subgraph) (*ast.Schema, string, error) {
	printed := sdl.Print(irDoc)
	var queryExt string
	if len(irDoc.Query) == 0 {
		queryExt = "type Query {\n  _service: _Service!\n}"
	} else {
		queryExt = "extend type Query {\n  _service: _Service!\n}"
	}
	source := federationSchemaDefinitions + "\n" + printed + "\n" +
		queryExt + "\n" +
		"type _Service {\n  sdl: String!\n}\n"
	schema, err := gqlparser.LoadSchema(&ast.Source{Name: "subgraph.graphql", Input: source})
	if err != nil {
		return nil, "", fmt.Errorf("build GraphQL schema: %w", err)
	}
	return schema, printed, nil
}
