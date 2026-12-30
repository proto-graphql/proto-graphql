package graphqlconnect

import (
	"fmt"
	"strings"

	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	"github.com/proto-graphql/proto-graphql/go/internal/sdl"
)

// apollo2SchemaDefinitions declares the Apollo Federation 2 directives and the
// runtime federation types the runtime serves.
const apollo2SchemaDefinitions = `
directive @link(url: String!, as: String, for: link__Purpose, import: [link__Import]) repeatable on SCHEMA
directive @key(fields: federation__FieldSet!, resolvable: Boolean = true) repeatable on OBJECT | INTERFACE
directive @shareable repeatable on OBJECT | FIELD_DEFINITION
scalar federation__FieldSet
scalar link__Import
enum link__Purpose { SECURITY EXECUTION }
`

// entityObjects returns the objects that are members of _Entity: entities of
// this service and types from another subgraph that this service extends.
// Reference-only types are excluded.
func entityObjects(irDoc *ir.Subgraph) []*ir.Object {
	var out []*ir.Object
	for _, o := range irDoc.Objects {
		if o == nil || len(o.Key) == 0 {
			continue
		}
		if o.Resolvable {
			out = append(out, o)
		}
	}
	return out
}

// schemaSource returns the full schema source parsed by the runtime for irDoc.
func schemaSource(irDoc *ir.Subgraph, printed string) string {
	defs := apollo2SchemaDefinitions
	queryFields := []string{"_service: _Service!"}
	entities := entityObjects(irDoc)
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
	return defs + "\n" + printed + "\n" +
		queryExt + "\n" +
		"type _Service {\n  sdl: String!\n}\n"
}

// buildSchema builds the runtime schema and returns the printed source SDL
// exposed by `_service { sdl }`.
func buildSchema(irDoc *ir.Subgraph) (*ast.Schema, string, error) {
	printed := sdl.Print(irDoc)
	source := schemaSource(irDoc, printed)
	schema, err := gqlparser.LoadSchema(&ast.Source{Name: "subgraph.graphql", Input: source})
	if err != nil {
		return nil, "", fmt.Errorf("build GraphQL schema: %w", err)
	}
	return schema, printed, nil
}
