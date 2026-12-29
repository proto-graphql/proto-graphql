package graphqlconnect_test

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	"github.com/proto-graphql/proto-graphql/go/internal/sdl"
	itemsv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1/itemsv1connect"
	"github.com/proto-graphql/proto-graphql/go/internal/translate"
)

func TestBuiltinScalarMappingsWorkInBothDialects(t *testing.T) {
	svcDesc := itemsv1.File_items_v1_items_proto.Services().ByName("ItemService")
	if svcDesc == nil {
		t.Fatal("ItemService descriptor not found")
	}
	scalars := map[string]string{
		"int64":                       "ID",
		"string":                      "ID",
		"int32":                       "Int",
		"google.protobuf.StringValue": "ID",
	}
	for _, dialect := range []string{ir.FederationGraphQL, ir.FederationApollo2} {
		t.Run(dialect, func(t *testing.T) {
			doc, err := translate.Service(svcDesc, translate.Options{Federation: dialect, Scalars: scalars})
			if err != nil {
				t.Fatalf("translate.Service() error = %v", err)
			}
			printed := sdl.Print(doc)
			for _, want := range []string{"i64: ID!", "s: ID!", "i32: Int!", "wS: ID"} {
				if !strings.Contains(printed, want) {
					t.Fatalf("SDL missing %q:\n%s", want, printed)
				}
			}
			encoded, err := ir.Encode(doc)
			if err != nil {
				t.Fatalf("ir.Encode() error = %v", err)
			}
			svc := &testService{
				getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
					return &itemsv1.GetItemResponse{Item: &itemsv1.Item{
						Id:  "x",
						I64: 42,
						S:   "abc",
						I32: 7,
						WS:  wrapperspb.String("wrap"),
					}}, nil
				},
			}
			server := connect.NewServer()
			itemsv1connect.RegisterItemServiceHandler(server, svc)
			h, err := graphqlconnect.NewHandler(server, graphqlconnect.NewSubgraph(encoded), defaultOptions()...)
			if err != nil {
				t.Fatalf("NewHandler() error = %v", err)
			}
			resp := doGraphQL(t, h, `{ item(id: "x") { i64 s i32 wS } }`, nil, nil)
			assertJSONData(t, resp, `{"item": {"i64": "42", "s": "abc", "i32": 7, "wS": "wrap"}}`)
		})
	}
}
