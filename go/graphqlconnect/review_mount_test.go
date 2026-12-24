package graphqlconnect_test

import (
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

func TestMountNullIRListElements(t *testing.T) {
	cases := []struct {
		name string
		doc  *ir.Subgraph
	}{
		{name: "query", doc: &ir.Subgraph{Version: ir.Version, Query: []*ir.Field{nil}}},
		{name: "mutation", doc: &ir.Subgraph{Version: ir.Version, Mutation: []*ir.Field{nil}}},
		{name: "objects", doc: &ir.Subgraph{Version: ir.Version, Objects: []*ir.Object{nil}}},
		{name: "object fields", doc: &ir.Subgraph{Version: ir.Version, Objects: []*ir.Object{{Name: "X", Fields: []*ir.Field{nil}}}}},
		{name: "inputs", doc: &ir.Subgraph{Version: ir.Version, Inputs: []*ir.Input{nil}}},
		{name: "input fields", doc: &ir.Subgraph{Version: ir.Version, Inputs: []*ir.Input{{Name: "X", Fields: []*ir.InputField{nil}}}}},
		{name: "enums", doc: &ir.Subgraph{Version: ir.Version, Enums: []*ir.Enum{nil}}},
		{name: "enum values", doc: &ir.Subgraph{Version: ir.Version, Enums: []*ir.Enum{{Name: "X", Values: []*ir.EnumValue{nil}}}}},
		{name: "unions", doc: &ir.Subgraph{Version: ir.Version, Unions: []*ir.Union{nil}}},
		{name: "union members", doc: &ir.Subgraph{Version: ir.Version, Unions: []*ir.Union{{Name: "X", Members: []*ir.UnionMember{nil}}}}},
		{
			name: "field args",
			doc: &ir.Subgraph{Version: ir.Version, Query: []*ir.Field{{
				Name:   "x",
				Args:   []*ir.Argument{nil},
				Source: ir.FieldSource{RPC: &ir.RPCSource{Procedure: "/x.S/M"}},
			}}},
		},
		{
			name: "rpc bindings",
			doc: &ir.Subgraph{Version: ir.Version, Query: []*ir.Field{{
				Name: "x",
				Source: ir.FieldSource{RPC: &ir.RPCSource{
					Procedure: "/x.S/M",
					Bindings:  []*ir.Binding{nil},
				}},
			}}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			encoded, err := ir.Encode(tc.doc)
			if err != nil {
				t.Fatalf("encode IR: %v", err)
			}
			if _, err := graphqlconnect.NewHandler(connect.NewServer(), graphqlconnect.NewSubgraph(encoded)); err == nil || !strings.Contains(err.Error(), "is null") {
				t.Fatalf("error = %v, want null element error", err)
			}
		})
	}
}

func TestMountAdditionalIRValidation(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*ir.Subgraph)
		want   string
	}{
		{
			name: "inputArg no args",
			mutate: func(doc *ir.Subgraph) {
				findFieldIn(doc, "mutation", "createItem").Args = nil
			},
			want: "inputArg requires exactly one argument named \"input\"",
		},
		{
			name: "inputArg extra arg",
			mutate: func(doc *ir.Subgraph) {
				f := findFieldIn(doc, "mutation", "createItem")
				f.Args = append(f.Args, &ir.Argument{Name: "extra", Type: f.Args[0].Type, RequestField: 1})
			},
			want: "inputArg requires exactly one argument named \"input\"",
		},
		{
			name: "inputArg wrong name",
			mutate: func(doc *ir.Subgraph) {
				findFieldIn(doc, "mutation", "createItem").Args[0].Name = "other"
			},
			want: "inputArg requires exactly one argument named \"input\"",
		},
		{
			name: "inputArg scalar type",
			mutate: func(doc *ir.Subgraph) {
				findFieldIn(doc, "mutation", "createItem").Args[0].Type.Kind = ir.KindScalar
			},
			want: "non-list input object type",
		},
		{
			name: "inputArg list type",
			mutate: func(doc *ir.Subgraph) {
				findFieldIn(doc, "mutation", "createItem").Args[0].Type.List = true
			},
			want: "non-list input object type",
		},
		{
			name: "inputArg unknown input",
			mutate: func(doc *ir.Subgraph) {
				findFieldIn(doc, "mutation", "createItem").Args[0].Type.Name = "MissingInput"
			},
			want: "input type \"MissingInput\" is not defined",
		},
		{
			name: "inputArg input message mismatch",
			mutate: func(doc *ir.Subgraph) {
				for _, in := range doc.Inputs {
					if in.Name == "CreateItemRequestInput" {
						in.Message = "items.v1.Other"
					}
				}
			},
			want: "maps to message",
		},
		{
			name: "inputArg request field nonzero",
			mutate: func(doc *ir.Subgraph) {
				findFieldIn(doc, "mutation", "createItem").Args[0].RequestField = 7
			},
			want: "requestField 0",
		},
		{
			name: "noop wrong type",
			mutate: func(doc *ir.Subgraph) {
				f := findField(findObject(doc, "Detail"), "note")
				f.Type = ir.TypeRef{Name: "Int", Kind: ir.KindScalar, Nullable: true}
				f.Source = ir.FieldSource{Noop: &ir.NoopSource{}}
			},
			want: "noop field must have Boolean type",
		},
		{
			name: "root bindings",
			mutate: func(doc *ir.Subgraph) {
				findFieldIn(doc, "query", "item").Source.RPC.Bindings = []*ir.Binding{{RequestField: 1, ParentField: "id"}}
			},
			want: "cannot have bindings",
		},
		{
			name: "root batch",
			mutate: func(doc *ir.Subgraph) {
				findFieldIn(doc, "query", "item").Source.RPC.Batch = &ir.Batch{KeyField: 1, EntityField: 1, EntityKey: 1}
			},
			want: "cannot have batch",
		},
		{
			name: "oneof field list",
			mutate: func(doc *ir.Subgraph) {
				findField(findObject(doc, "Item"), "choice").Type.List = true
			},
			want: "oneof source requires a non-list union type",
		},
		{
			name: "oneof field non-union",
			mutate: func(doc *ir.Subgraph) {
				f := findField(findObject(doc, "Item"), "choice")
				f.Type = ir.TypeRef{Name: "Detail", Kind: ir.KindObject, Nullable: true}
			},
			want: "oneof source requires a non-list union type",
		},
		{
			name: "union empty oneof",
			mutate: func(doc *ir.Subgraph) {
				for _, u := range doc.Unions {
					if u.Name == "Content" {
						u.Oneof = ""
					}
				}
			},
			want: "oneof name is empty",
		},
		{
			name: "unknown type kind",
			mutate: func(doc *ir.Subgraph) {
				findField(findObject(doc, "Item"), "s").Type.Kind = "bogus"
			},
			want: "unknown GraphQL type kind",
		},
		{
			name: "unknown type name",
			mutate: func(doc *ir.Subgraph) {
				findField(findObject(doc, "Item"), "s").Type = ir.TypeRef{Name: "Missing", Kind: ir.KindScalar}
			},
			want: "scalar type \"Missing\" is not declared",
		},
		{
			name: "type name kind mismatch",
			mutate: func(doc *ir.Subgraph) {
				findField(findObject(doc, "Item"), "s").Type = ir.TypeRef{Name: "Money", Kind: ir.KindEnum}
			},
			want: "enum type \"Money\" is not defined",
		},
		{
			name: "field source none",
			mutate: func(doc *ir.Subgraph) {
				findField(findObject(doc, "Item"), "s").Source = ir.FieldSource{}
			},
			want: "has no source",
		},
		{
			name: "field source multiple",
			mutate: func(doc *ir.Subgraph) {
				f := findField(findObject(doc, "Item"), "s")
				f.Source = ir.FieldSource{
					ProtoField: &ir.ProtoFieldSource{Number: 15},
					Noop:       &ir.NoopSource{},
				}
			},
			want: "has 2 sources",
		},
		{
			name: "root field source multiple",
			mutate: func(doc *ir.Subgraph) {
				findFieldIn(doc, "query", "item").Source.ProtoField = &ir.ProtoFieldSource{Number: 1}
			},
			want: "has 2 sources",
		},
		{
			name: "returnsTrue with responseField",
			mutate: func(doc *ir.Subgraph) {
				findFieldIn(doc, "query", "ping").Source.RPC.ResponseField = 1
			},
			want: "returnsTrue cannot be combined with responseField",
		},
		{
			name: "union member unknown type",
			mutate: func(doc *ir.Subgraph) {
				for _, u := range doc.Unions {
					if u.Name == "Content" && len(u.Members) > 0 {
						u.Members[0].Type = "MissingObject"
					}
				}
			},
			want: "member type \"MissingObject\" is not an object type",
		},
		{
			name: "empty procedure",
			mutate: func(doc *ir.Subgraph) {
				findFieldIn(doc, "query", "item").Source.RPC.Procedure = ""
			},
			want: "not registered",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := generatedItemsIR(t)
			tc.mutate(doc)
			_, err := graphqlconnect.NewHandler(validItemsServer(t), subgraphFromIR(t, doc), defaultOptions()...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func findFieldIn(doc *ir.Subgraph, kind, name string) *ir.Field {
	fields := doc.Query
	if kind == "mutation" {
		fields = doc.Mutation
	}
	for _, f := range fields {
		if f.Name == name {
			return f
		}
	}
	return nil
}
