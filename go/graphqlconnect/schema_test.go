package graphqlconnect

import (
	"reflect"
	"sort"
	"testing"

	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	"github.com/proto-graphql/proto-graphql/go/internal/translate"
)

func TestRuntimeReservedTypeNamesMatchSchemaDefinitions(t *testing.T) {
	defs := map[string]bool{}
	collect := func(source string) {
		t.Helper()
		doc, err := parser.ParseSchema(&ast.Source{Name: "runtime.graphql", Input: source})
		if err != nil {
			t.Fatalf("ParseSchema() error = %v\n%s", err, source)
		}
		for _, def := range doc.Definitions {
			defs[def.Name] = true
		}
	}
	collect(apollo2SchemaDefinitions)
	doc := &ir.Subgraph{
		Version:    ir.Version,
		Federation: ir.FederationApollo2,
		Objects: []*ir.Object{{
			Name:       "RuntimeTestEntity",
			Key:        []string{"id"},
			Resolvable: true,
			Fields: []*ir.Field{{
				Name:   "id",
				Type:   ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
				Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}},
			}},
		}},
	}
	printed := "type RuntimeTestEntity @key(fields: \"id\") {\n  id: ID!\n}\n"
	collect(schemaSource(doc, printed))
	delete(defs, "RuntimeTestEntity")
	delete(defs, "Query")
	// FieldSelectionSet stays reserved as a federation scalar name even though
	// this schema does not declare it.
	defs["FieldSelectionSet"] = true
	got := make([]string, 0, len(defs))
	for name := range defs {
		got = append(got, name)
	}
	sort.Strings(got)
	want := translate.RuntimeReservedTypeNames()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("runtime schema type names = %v, translate reserved runtime names = %v", got, want)
	}
	mountNames := make([]string, 0, len(runtimeReservedTypeNames))
	for name := range runtimeReservedTypeNames {
		mountNames = append(mountNames, name)
	}
	sort.Strings(mountNames)
	if !reflect.DeepEqual(mountNames, got) {
		t.Fatalf("mount reserved runtime names = %v, runtime schema type names = %v", mountNames, got)
	}
}
