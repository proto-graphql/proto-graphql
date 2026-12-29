package graphqlconnect_test

import (
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	itemsv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1/itemsv1connect"
	itemsv1graphqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1/itemsv1graphqlconnect"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/legacy/v1/legacyv1connect"
	legacyv1graphqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/legacy/v1/legacyv1graphqlconnect"
)

type dummyCodec struct{}

func (*dummyCodec) Encode(protoreflect.FieldDescriptor, protoreflect.Value) (any, error) {
	return nil, nil
}

func (*dummyCodec) Decode(protoreflect.FieldDescriptor, any) (protoreflect.Value, error) {
	return protoreflect.Value{}, nil
}

func itemsv1graphqlconnectItemSubgraph() *graphqlconnect.Subgraph {
	return itemsv1graphqlconnect.ItemServiceSubgraph
}

func itemsv1FileMethodDescriptor(t *testing.T) protoreflect.MethodDescriptor {
	t.Helper()
	svc := itemsv1.File_items_v1_items_proto.Services().ByName("ItemService")
	if svc == nil {
		t.Fatal("ItemService not found")
	}
	m := svc.Methods().ByName("GetItem")
	if m == nil {
		t.Fatal("GetItem not found")
	}
	return m
}

func validItemsServer(t *testing.T, interceptors ...connect.ServerInterceptor) *connect.Server {
	t.Helper()
	svc := &testService{}
	server := connect.NewServer(interceptors...)
	itemsv1connect.RegisterItemServiceHandler(server, svc)
	return server
}

func generatedItemsIR(t *testing.T) *ir.Subgraph {
	t.Helper()
	source, err := os.ReadFile("../internal/testproto/gen/items/v1/itemsv1graphqlconnect/items.graphqlconnect.go")
	if err != nil {
		t.Fatalf("read generated subgraph: %v", err)
	}
	m := regexp.MustCompile("(?s)`(\\{.*\\})`").FindSubmatch(source)
	if m == nil {
		t.Fatal("definition not found in generated subgraph")
	}
	doc, err := ir.Decode(string(m[1]))
	if err != nil {
		t.Fatalf("decode generated IR: %v", err)
	}
	return doc
}

func subgraphFromIR(t *testing.T, doc *ir.Subgraph) *graphqlconnect.Subgraph {
	t.Helper()
	encoded, err := ir.Encode(doc)
	if err != nil {
		t.Fatalf("encode IR: %v", err)
	}
	return graphqlconnect.NewSubgraph(encoded)
}

func findObject(doc *ir.Subgraph, name string) *ir.Object {
	for _, o := range doc.Objects {
		if o.Name == name {
			return o
		}
	}
	return nil
}

func findField(obj *ir.Object, name string) *ir.Field {
	for _, f := range obj.Fields {
		if f.Name == name {
			return f
		}
	}
	return nil
}

func TestMountNilArguments(t *testing.T) {
	server := validItemsServer(t)
	_, err := graphqlconnect.NewHandler(nil, itemsv1graphqlconnectItemSubgraph(), defaultOptions()...)
	if err == nil || !strings.Contains(err.Error(), "server is nil") {
		t.Fatalf("nil server error = %v", err)
	}
	_, err = graphqlconnect.NewHandler(server, nil, defaultOptions()...)
	if err == nil || !strings.Contains(err.Error(), "subgraph is nil") {
		t.Fatalf("nil subgraph error = %v", err)
	}
	_, err = graphqlconnect.NewHandler(nil, nil, defaultOptions()...)
	if err == nil || !strings.Contains(err.Error(), "server is nil") || !strings.Contains(err.Error(), "subgraph is nil") {
		t.Fatalf("nil args error = %v", err)
	}
}

func TestMountIRDecodeErrorAlone(t *testing.T) {
	bad := graphqlconnect.NewSubgraph(`{"version": 1}`)
	_, err := graphqlconnect.NewHandler(nil, bad, graphqlconnect.WithScalar("String", graphqlconnect.Int64String))
	if err == nil {
		t.Fatal("expected decode error")
	}
	if !strings.Contains(err.Error(), "unsupported IR version") {
		t.Fatalf("error = %v", err)
	}
	if strings.Contains(err.Error(), "WithScalar") || strings.Contains(err.Error(), "server is nil") {
		t.Fatalf("decode error should be returned alone: %v", err)
	}
	_, err = graphqlconnect.NewHandler(nil, graphqlconnect.NewSubgraph(`{"version":`))
	if err == nil || strings.Contains(err.Error(), "server is nil") {
		t.Fatalf("malformed IR error = %v", err)
	}
}

func TestMountProcedureChecks(t *testing.T) {
	t.Run("procedure missing", func(t *testing.T) {
		server := connect.NewServer()
		_, err := graphqlconnect.NewHandler(server, legacyv1graphqlconnect.ItemServiceSubgraph)
		if err == nil || !strings.Contains(err.Error(), "not registered") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("schema not method descriptor", func(t *testing.T) {
		server := connect.NewServer()
		server.Register(connect.Method{
			Spec:    connect.Spec{Procedure: legacyv1connect.ItemServiceGetItemProcedure, Schema: "not a descriptor", StreamType: connect.StreamTypeUnary},
			Handler: func(context.Context, connect.Spec, connect.ServerStream) error { return nil },
		})
		_, err := graphqlconnect.NewHandler(server, legacyv1graphqlconnect.ItemServiceSubgraph)
		if err == nil || !strings.Contains(err.Error(), "protoreflect.MethodDescriptor") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("streaming", func(t *testing.T) {
		server := connect.NewServer()
		server.Register(connect.Method{
			Spec:    connect.Spec{Procedure: legacyv1connect.ItemServiceGetItemProcedure, Schema: compileLegacyDescriptor(t), StreamType: connect.StreamTypeServer},
			Handler: func(context.Context, connect.Spec, connect.ServerStream) error { return nil },
		})
		_, err := graphqlconnect.NewHandler(server, legacyv1graphqlconnect.ItemServiceSubgraph)
		if err == nil || !strings.Contains(err.Error(), "stream type") || !strings.Contains(err.Error(), "unary") {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestMountDescriptorMismatchFromOtherProto(t *testing.T) {
	itemsMD := itemsv1FileMethodDescriptor(t)
	server := connect.NewServer()
	server.Register(connect.Method{
		Spec: connect.Spec{
			Procedure:  legacyv1connect.ItemServiceGetItemProcedure,
			Schema:     itemsMD,
			StreamType: connect.StreamTypeUnary,
		},
		Handler: func(context.Context, connect.Spec, connect.ServerStream) error { return nil },
	})
	_, err := graphqlconnect.NewHandler(server, legacyv1graphqlconnect.ItemServiceSubgraph)
	if err == nil {
		t.Fatal("expected descriptor mismatch error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "legacy.v1.Item") || !strings.Contains(msg, "not reachable") {
		t.Fatalf("error does not mention missing message: %v", err)
	}
	if !strings.Contains(msg, "maps to message") {
		t.Fatalf("error does not mention mismatched object message: %v", err)
	}
}

func TestMountDescriptorChecksOnMutatedIR(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*ir.Subgraph)
		want   string
	}{
		{
			name: "object message not reachable",
			mutate: func(doc *ir.Subgraph) {
				findObject(doc, "Item").Message = "items.v1.Unknown"
			},
			want: "not reachable",
		},
		{
			name: "object field number missing",
			mutate: func(doc *ir.Subgraph) {
				findField(findObject(doc, "Item"), "i64").Source.ProtoField.Number = 999
			},
			want: "proto field number 999 is not found",
		},
		{
			name: "kind mismatch enum vs scalar",
			mutate: func(doc *ir.Subgraph) {
				f := findField(findObject(doc, "Item"), "i64")
				f.Type = ir.TypeRef{Name: "Status", Kind: ir.KindEnum}
			},
			want: "is an enum, but proto field is int64",
		},
		{
			name: "kind mismatch scalar vs enum",
			mutate: func(doc *ir.Subgraph) {
				f := findField(findObject(doc, "Item"), "status")
				f.Type = ir.TypeRef{Name: "String", Kind: ir.KindScalar, Nullable: true}
			},
			want: "is a scalar, but proto field is an enum",
		},
		{
			name: "repeated mismatch",
			mutate: func(doc *ir.Subgraph) {
				findField(findObject(doc, "Item"), "tags").Type.List = false
			},
			want: "GraphQL type is not a list, but proto field is repeated",
		},
		{
			name: "oneof missing",
			mutate: func(doc *ir.Subgraph) {
				findField(findObject(doc, "Item"), "choice").Source.Oneof.Name = "missing_oneof"
			},
			want: "proto oneof \"missing_oneof\" is not found",
		},
		{
			name: "union member number missing",
			mutate: func(doc *ir.Subgraph) {
				doc.Unions[0].Members[0].Number = 999
			},
			want: "member field number 999 is not found",
		},
		{
			name: "enum not reachable",
			mutate: func(doc *ir.Subgraph) {
				doc.Enums[0].Enum = "items.v1.UnknownEnum"
			},
			want: "enum \"items.v1.UnknownEnum\" is not reachable",
		},
		{
			name: "input field number missing",
			mutate: func(doc *ir.Subgraph) {
				findInputField(findInput(doc, "CreateItemRequestInput"), "id").Number = 999
			},
			want: "proto field number 999 is not found",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := generatedItemsIR(t)
			tc.mutate(doc)
			server := validItemsServer(t)
			_, err := graphqlconnect.NewHandler(server, subgraphFromIR(t, doc), defaultOptions()...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestMountScalarValidation(t *testing.T) {
	server := validItemsServer(t)
	opts := []graphqlconnect.Option{
		graphqlconnect.WithScalar("Int64", graphqlconnect.Int64String),
		graphqlconnect.WithScalar("DateTime", graphqlconnect.DateTimeISO8601),
	}
	_, err := graphqlconnect.NewHandler(server, itemsv1graphqlconnectItemSubgraph(), opts...)
	if err == nil || !strings.Contains(err.Error(), "Byte") || !strings.Contains(err.Error(), "WithScalar") {
		t.Fatalf("missing custom scalar error = %v", err)
	}

	t.Run("builtin scalar bound to incompatible proto type", func(t *testing.T) {
		doc := generatedItemsIR(t)
		f := findField(findObject(doc, "Item"), "i64")
		f.Type = ir.TypeRef{Name: "String", Kind: ir.KindScalar}
		_, err := graphqlconnect.NewHandler(validItemsServer(t), subgraphFromIR(t, doc), defaultOptions()...)
		if err == nil || !strings.Contains(err.Error(), "built-in GraphQL scalar") || !strings.Contains(err.Error(), "custom scalar") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("wrapper judged by inner type", func(t *testing.T) {
		doc := generatedItemsIR(t)
		f := findField(findObject(doc, "Item"), "wI64")
		f.Type = ir.TypeRef{Name: "Int", Kind: ir.KindScalar, Nullable: true}
		_, err := graphqlconnect.NewHandler(validItemsServer(t), subgraphFromIR(t, doc), defaultOptions()...)
		if err == nil || !strings.Contains(err.Error(), "built-in GraphQL scalar") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("ID with unsupported proto type", func(t *testing.T) {
		doc := generatedItemsIR(t)
		f := findField(findObject(doc, "Item"), "f")
		f.Type = ir.TypeRef{Name: "ID", Kind: ir.KindScalar}
		_, err := graphqlconnect.NewHandler(validItemsServer(t), subgraphFromIR(t, doc), defaultOptions()...)
		if err == nil || !strings.Contains(err.Error(), "built-in GraphQL scalar") {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestMountScalarOptionErrors(t *testing.T) {
	server := validItemsServer(t)
	base := defaultOptions()

	t.Run("duplicate", func(t *testing.T) {
		opts := append(append([]graphqlconnect.Option{}, base...), graphqlconnect.WithScalar("Int64", graphqlconnect.Int64String))
		_, err := graphqlconnect.NewHandler(server, itemsv1graphqlconnectItemSubgraph(), opts...)
		if err == nil || !strings.Contains(err.Error(), "duplicate scalar registration") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("builtin name", func(t *testing.T) {
		opts := append(append([]graphqlconnect.Option{}, base...), graphqlconnect.WithScalar("String", graphqlconnect.Int64String))
		_, err := graphqlconnect.NewHandler(server, itemsv1graphqlconnectItemSubgraph(), opts...)
		if err == nil || !strings.Contains(err.Error(), "built-in scalar") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("empty name", func(t *testing.T) {
		opts := append(append([]graphqlconnect.Option{}, base...), graphqlconnect.WithScalar("", graphqlconnect.Int64String))
		_, err := graphqlconnect.NewHandler(server, itemsv1graphqlconnectItemSubgraph(), opts...)
		if err == nil || !strings.Contains(err.Error(), "empty") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("nil codec", func(t *testing.T) {
		opts := append(append([]graphqlconnect.Option{}, base...), graphqlconnect.WithScalar("Extra", nil))
		_, err := graphqlconnect.NewHandler(server, itemsv1graphqlconnectItemSubgraph(), opts...)
		if err == nil || !strings.Contains(err.Error(), "nil") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("typed nil codec", func(t *testing.T) {
		var c *dummyCodec
		opts := append(append([]graphqlconnect.Option{}, base...), graphqlconnect.WithScalar("Extra", c))
		_, err := graphqlconnect.NewHandler(server, itemsv1graphqlconnectItemSubgraph(), opts...)
		if err == nil || !strings.Contains(err.Error(), "nil") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("unused scalar allowed", func(t *testing.T) {
		opts := append(append([]graphqlconnect.Option{}, base...), graphqlconnect.WithScalar("Unused", &dummyCodec{}))
		if _, err := graphqlconnect.NewHandler(server, itemsv1graphqlconnectItemSubgraph(), opts...); err != nil {
			t.Fatalf("unused scalar registration failed: %v", err)
		}
	})
	t.Run("all option errors joined", func(t *testing.T) {
		var c *dummyCodec
		opts := append(append([]graphqlconnect.Option{}, base...),
			graphqlconnect.WithScalar("Int64", graphqlconnect.Int64String),
			graphqlconnect.WithScalar("Boolean", graphqlconnect.Int64String),
			graphqlconnect.WithScalar("", graphqlconnect.Int64String),
			graphqlconnect.WithScalar("Nil", nil),
			graphqlconnect.WithScalar("TypedNil", c),
		)
		_, err := graphqlconnect.NewHandler(server, itemsv1graphqlconnectItemSubgraph(), opts...)
		if err == nil {
			t.Fatal("expected errors")
		}
		for _, want := range []string{"duplicate", "built-in", "empty", "nil"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error %v missing %q", err, want)
			}
		}
	})
}

func TestMountSchemaBuildError(t *testing.T) {
	doc := &ir.Subgraph{
		Version:    ir.Version,
		Federation: ir.FederationGraphQL,
		Objects: []*ir.Object{
			{
				Name:    "Dup",
				Message: "items.v1.Item",
				Fields: []*ir.Field{{
					Name:   "_",
					Type:   ir.TypeRef{Name: "Boolean", Kind: ir.KindScalar, Nullable: true},
					Source: ir.FieldSource{Noop: &ir.NoopSource{}},
				}},
			},
			{
				Name:    "Dup",
				Message: "items.v1.Item",
				Fields: []*ir.Field{{
					Name:   "_",
					Type:   ir.TypeRef{Name: "Boolean", Kind: ir.KindScalar, Nullable: true},
					Source: ir.FieldSource{Noop: &ir.NoopSource{}},
				}},
			},
		},
	}
	encoded, err := ir.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	_, err = graphqlconnect.NewHandler(connect.NewServer(), graphqlconnect.NewSubgraph(encoded))
	if err == nil || !strings.Contains(err.Error(), "Dup") {
		t.Fatalf("schema build error = %v", err)
	}
}

func TestMountMultipleErrorsJoined(t *testing.T) {
	doc := generatedItemsIR(t)
	findObject(doc, "Item").Key = []string{"id"}
	findObject(doc, "Item").Lookup = "item"
	itemField := findFieldIn(doc, "query", "item")
	itemField.Lookup = true
	itemField.Source.RPC.Procedure = "/items.v1.ItemService/Missing"
	opts := []graphqlconnect.Option{
		graphqlconnect.WithScalar("Byte", graphqlconnect.ByteBase64),
		graphqlconnect.WithScalar("DateTime", graphqlconnect.DateTimeISO8601),
		graphqlconnect.WithScalar("Int64", graphqlconnect.Int64String),
		graphqlconnect.WithScalar("Int64", graphqlconnect.Int64String),
	}
	_, err := graphqlconnect.NewHandler(validItemsServer(t), subgraphFromIR(t, doc), opts...)
	if err == nil {
		t.Fatal("expected joined errors")
	}
	msg := err.Error()
	if !strings.Contains(msg, "is not registered") {
		t.Fatalf("missing procedure error: %v", err)
	}
	if !strings.Contains(msg, "duplicate scalar registration") {
		t.Fatalf("missing option error: %v", err)
	}
	var joined interface{ Unwrap() []error }
	if !errors.As(err, &joined) || len(joined.Unwrap()) < 2 {
		t.Fatalf("error is not a joined error: %T %v", err, err)
	}
}

func TestMountNullIRListElements(t *testing.T) {
	cases := []struct {
		name string
		doc  *ir.Subgraph
	}{
		{name: "query", doc: &ir.Subgraph{Version: ir.Version, Federation: ir.FederationGraphQL, Query: []*ir.Field{nil}}},
		{name: "mutation", doc: &ir.Subgraph{Version: ir.Version, Federation: ir.FederationGraphQL, Mutation: []*ir.Field{nil}}},
		{name: "objects", doc: &ir.Subgraph{Version: ir.Version, Federation: ir.FederationGraphQL, Objects: []*ir.Object{nil}}},
		{name: "object fields", doc: &ir.Subgraph{Version: ir.Version, Federation: ir.FederationGraphQL, Objects: []*ir.Object{{Name: "X", Fields: []*ir.Field{nil}}}}},
		{name: "inputs", doc: &ir.Subgraph{Version: ir.Version, Federation: ir.FederationGraphQL, Inputs: []*ir.Input{nil}}},
		{name: "input fields", doc: &ir.Subgraph{Version: ir.Version, Federation: ir.FederationGraphQL, Inputs: []*ir.Input{{Name: "X", Fields: []*ir.InputField{nil}}}}},
		{name: "enums", doc: &ir.Subgraph{Version: ir.Version, Federation: ir.FederationGraphQL, Enums: []*ir.Enum{nil}}},
		{name: "enum values", doc: &ir.Subgraph{Version: ir.Version, Federation: ir.FederationGraphQL, Enums: []*ir.Enum{{Name: "X", Values: []*ir.EnumValue{nil}}}}},
		{name: "unions", doc: &ir.Subgraph{Version: ir.Version, Federation: ir.FederationGraphQL, Unions: []*ir.Union{nil}}},
		{name: "union members", doc: &ir.Subgraph{Version: ir.Version, Federation: ir.FederationGraphQL, Unions: []*ir.Union{{Name: "X", Members: []*ir.UnionMember{nil}}}}},
		{
			name: "field args",
			doc: &ir.Subgraph{Version: ir.Version, Federation: ir.FederationGraphQL, Query: []*ir.Field{{
				Name:   "x",
				Args:   []*ir.Argument{nil},
				Source: ir.FieldSource{RPC: &ir.RPCSource{Procedure: "/x.S/M"}},
			}}},
		},
		{
			name: "rpc bindings",
			doc: &ir.Subgraph{Version: ir.Version, Federation: ir.FederationGraphQL, Query: []*ir.Field{{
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
		{
			name: "oneof input missing oneof",
			mutate: func(doc *ir.Subgraph) {
				findInput(doc, "PickItemRequestPickInput").Oneof = "missing"
			},
			want: "proto oneof \"missing\" is not found",
		},
		{
			name: "oneof input field not member",
			mutate: func(doc *ir.Subgraph) {
				findInput(doc, "CreateItemRequestContactInput").Fields[0].Number = 1
			},
			want: "is not a member of oneof",
		},
		{
			name: "oneof input field non-null",
			mutate: func(doc *ir.Subgraph) {
				findInput(doc, "PickItemRequestPickInput").Fields[0].Type.Nullable = false
			},
			want: "OneOf input field must be nullable",
		},
		{
			name: "oneof input field list",
			mutate: func(doc *ir.Subgraph) {
				findInput(doc, "PickItemRequestPickInput").Fields[0].Type.List = true
			},
			want: "OneOf input field must not be a list",
		},
		{
			name: "oneof field not oneof input",
			mutate: func(doc *ir.Subgraph) {
				f := findInputField(findInput(doc, "CreateItemRequestInput"), "contact")
				f.Type = ir.TypeRef{Name: "DetailInput", Kind: ir.KindInput, Nullable: true}
			},
			want: "requires a OneOf Input Object type",
		},
		{
			name: "oneof field oneof mismatch",
			mutate: func(doc *ir.Subgraph) {
				findInputField(findInput(doc, "CreateItemRequestInput"), "contact").Oneof = "pick"
			},
			want: "refers to oneof",
		},
		{
			name: "oneof field list",
			mutate: func(doc *ir.Subgraph) {
				findInputField(findInput(doc, "CreateItemRequestInput"), "contact").Type.List = true
			},
			want: "requires a non-list input type",
		},
		{
			name: "oneof field message mismatch",
			mutate: func(doc *ir.Subgraph) {
				f := findInputField(findInput(doc, "CreateItemRequestInput"), "contact")
				f.Type.Name = "PickItemRequestPickInput"
				f.Oneof = "pick"
			},
			want: "maps to message",
		},
		{
			name: "oneof argument request field nonzero",
			mutate: func(doc *ir.Subgraph) {
				findFieldIn(doc, "query", "pickItem").Args[0].RequestField = 1
			},
			want: "oneof argument must have request field number 0",
		},
		{
			name: "oneof argument not oneof input",
			mutate: func(doc *ir.Subgraph) {
				findFieldIn(doc, "query", "pickItem").Args[0].Type = ir.TypeRef{Name: "DetailInput", Kind: ir.KindInput, Nullable: true}
			},
			want: "requires a OneOf Input Object type",
		},
		{
			name: "oneof argument list",
			mutate: func(doc *ir.Subgraph) {
				findFieldIn(doc, "query", "pickItem").Args[0].Type.List = true
			},
			want: "requires a non-list input type",
		},
		{
			name: "oneof argument oneof mismatch",
			mutate: func(doc *ir.Subgraph) {
				findFieldIn(doc, "query", "pickItem").Args[0].Oneof = "other"
			},
			want: "refers to oneof",
		},
		{
			name: "oneof argument message mismatch",
			mutate: func(doc *ir.Subgraph) {
				arg := findFieldIn(doc, "query", "pickItem").Args[0]
				arg.Type.Name = "CreateItemRequestContactInput"
				arg.Oneof = "contact"
			},
			want: "RPC request",
		},
		{
			name: "duplicate oneof arguments",
			mutate: func(doc *ir.Subgraph) {
				f := findFieldIn(doc, "query", "pickItem")
				dup := *f.Args[0]
				dup.Name = "pick2"
				f.Args = append(f.Args, &dup)
			},
			want: "is already used by argument",
		},
		{
			name: "squash field oneof input message mismatch",
			mutate: func(doc *ir.Subgraph) {
				f := findInputField(findInput(doc, "CreateItemRequestInput"), "content")
				f.Type.Name = "PickItemRequestPickInput"
			},
			want: "maps to message",
		},
		{
			name: "input field flat oneof member",
			mutate: func(doc *ir.Subgraph) {
				in := findInput(doc, "CreateItemRequestInput")
				in.Fields = append(in.Fields, &ir.InputField{
					Name:   "email",
					Type:   ir.TypeRef{Name: "EmailInput", Kind: ir.KindInput, Nullable: true},
					Number: 33,
				})
			},
			want: "must be passed through a OneOf Input Object",
		},
		{
			name: "input duplicate oneof field",
			mutate: func(doc *ir.Subgraph) {
				in := findInput(doc, "CreateItemRequestInput")
				dup := *findInputField(in, "contact")
				dup.Name = "contact2"
				in.Fields = append(in.Fields, &dup)
			},
			want: "oneof \"contact\" is already used by field",
		},
		{
			name: "query argument flat oneof member",
			mutate: func(doc *ir.Subgraph) {
				findFieldIn(doc, "query", "pickItem").Args = []*ir.Argument{{
					Name:         "text",
					Type:         ir.TypeRef{Name: "String", Kind: ir.KindScalar, Nullable: true},
					RequestField: 1,
				}}
			},
			want: "must be passed through a OneOf Input Object",
		},
		{
			name: "mutation argument flat oneof member",
			mutate: func(doc *ir.Subgraph) {
				f := findFieldIn(doc, "mutation", "createItem")
				f.Source.RPC.InputArg = false
				f.Args = []*ir.Argument{{
					Name:         "email",
					Type:         ir.TypeRef{Name: "EmailInput", Kind: ir.KindInput, Nullable: true},
					RequestField: 33,
				}}
			},
			want: "must be passed through a OneOf Input Object",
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

func findInput(doc *ir.Subgraph, name string) *ir.Input {
	for _, in := range doc.Inputs {
		if in.Name == name {
			return in
		}
	}
	return nil
}

func findInputField(in *ir.Input, name string) *ir.InputField {
	for _, f := range in.Fields {
		if f.Name == name {
			return f
		}
	}
	return nil
}

func removeField(fields []*ir.Field, name string) []*ir.Field {
	out := fields[:0]
	for _, f := range fields {
		if f.Name != name {
			out = append(out, f)
		}
	}
	return out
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
