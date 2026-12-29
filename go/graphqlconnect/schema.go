package graphqlconnect

import (
	"fmt"
	"strings"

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

// apollo2SchemaDefinitions declares the Apollo Federation 2 directives and the
// runtime federation types the apollo2 dialect serves.
const apollo2SchemaDefinitions = `
directive @link(url: String!, as: String, for: link__Purpose, import: [link__Import]) repeatable on SCHEMA
directive @key(fields: federation__FieldSet!, resolvable: Boolean = true) repeatable on OBJECT | INTERFACE
directive @shareable repeatable on OBJECT | FIELD_DEFINITION
scalar federation__FieldSet
scalar link__Import
enum link__Purpose { SECURITY EXECUTION }
`

// entityObjects returns the objects that are members of _Entity in the apollo2
// dialect: entities of this service and types from another subgraph that this
// service extends. Reference-only types are excluded.
func entityObjects(irDoc *ir.Subgraph) []*ir.Object {
	var out []*ir.Object
	for _, o := range irDoc.Objects {
		if o == nil || len(o.Key) == 0 {
			continue
		}
		if o.Resolvable || o.EntityResolver != nil {
			out = append(out, o)
		}
	}
	return out
}

// buildSchema builds the runtime schema and returns the printed source SDL
// exposed by `_service { sdl }` in the apollo2 dialect.
func buildSchema(irDoc *ir.Subgraph) (*ast.Schema, string, error) {
	printed := sdl.Print(irDoc)
	if irDoc.Federation != ir.FederationApollo2 {
		source := federationSchemaDefinitions + "\n" + printed
		schema, err := gqlparser.LoadSchema(&ast.Source{Name: "subgraph.graphql", Input: source})
		if err != nil {
			return nil, "", fmt.Errorf("build GraphQL schema: %w", err)
		}
		return schema, printed, nil
	}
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
	source := defs + "\n" + printed + "\n" +
		queryExt + "\n" +
		"type _Service {\n  sdl: String!\n}\n"
	schema, err := gqlparser.LoadSchema(&ast.Source{Name: "subgraph.graphql", Input: source})
	if err != nil {
		return nil, "", fmt.Errorf("build GraphQL schema: %w", err)
	}
	return schema, printed, nil
}
