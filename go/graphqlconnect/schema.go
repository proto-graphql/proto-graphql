package graphqlconnect

import (
	"fmt"
	"strings"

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

func buildSchema(irDoc *ir.Subgraph, entities []*ir.Object) (*ast.Schema, string, error) {
	printed := sdl.Print(irDoc)
	defs := federationSchemaDefinitions
	queryFields := []string{"_service: _Service!"}
	if len(entities) > 0 {
		names := make([]string, len(entities))
		for i, o := range entities {
			names[i] = o.Name
		}
		defs += "scalar _Any\nunion _Entity = " + strings.Join(names, " | ") + "\n"
		queryFields = append(queryFields, "_entities(representations: [_Any!]!): [_Entity]!")
	}
	var queryExt string
	if len(irDoc.Query) == 0 {
		queryExt = "type Query {\n  " + strings.Join(queryFields, "\n  ") + "\n}"
	} else {
		queryExt = "extend type Query {\n  " + strings.Join(queryFields, "\n  ") + "\n}"
	}
	source := defs + "\n" + printed + "\n" +
		queryExt + "\n" +
		"type _Service {\n  sdl: String!\n}\n"
	schema, err := gqlparser.LoadSchema(&ast.Source{Name: "subgraph.graphql", Input: source})
	if err != nil {
		return nil, "", fmt.Errorf("build GraphQL schema: %w", err)
	}
	return schema, printed, nil
}
