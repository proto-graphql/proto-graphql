package graphqlconnect_test

import (
	"context"
	"math"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	itemsv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1/itemsv1connect"
)

func fullItem() *itemsv1.Item {
	opt := ""
	return &itemsv1.Item{
		Id:              "item-1",
		I32:             -1,
		I64:             math.MinInt64,
		U32:             42,
		U64:             math.MaxUint64,
		S32:             -32,
		S64:             math.MaxInt64,
		Fx32:            7,
		Fx64:            math.MaxUint64,
		Sfx32:           -8,
		Sfx64:           -9,
		F:               1.5,
		D:               2.25,
		B:               true,
		S:               "hello",
		By:              []byte{0, 1, 2, 255},
		Ts:              &timestamppb.Timestamp{Seconds: 1700000000, Nanos: 120000000},
		WI32:            wrapperspb.Int32(-5),
		WI64:            wrapperspb.Int64(-9007199254740993),
		WU32:            wrapperspb.UInt32(42),
		WU64:            wrapperspb.UInt64(math.MaxUint64),
		WF:              wrapperspb.Float(3.5),
		WD:              wrapperspb.Double(4.5),
		WB:              wrapperspb.Bool(false),
		WS:              wrapperspb.String(""),
		WBy:             wrapperspb.Bytes([]byte{}),
		Status:          itemsv1.Status_STATUS_OPEN,
		RequiredStatus:  itemsv1.Status_STATUS_OPEN,
		Details:         &itemsv1.Detail{Note: "nested"},
		RequiredDetails: &itemsv1.Detail{Note: "required"},
		DetailList:      []*itemsv1.Detail{{Note: "a"}, {Note: "b"}},
		Tags:            []string{"x", "y"},
		Scores:          []int64{-1, 2},
		Opt:             &opt,
		Choice:          &itemsv1.Item_Money{Money: &itemsv1.Money{Currency: "USD", Units: 10, Nanos: 500}},
		Content:         &itemsv1.Content{Content: &itemsv1.Content_Detail{Detail: &itemsv1.Detail{Note: "squashed"}}},
		NumericId:       1234567890123456789,
		Ids:             []string{"a", "2"},
		Overflow:        42,
		NanValue:        1.25,
		Statuses:        []itemsv1.Status{itemsv1.Status_STATUS_OPEN, itemsv1.Status_STATUS_ARCHIVED},
	}
}

func TestOutputAllFieldKinds(t *testing.T) {
	svc := &testService{
		getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
			return &itemsv1.GetItemResponse{Item: fullItem()}, nil
		},
	}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `{
		item(id: "full") {
			id i32 i64 u32 u64 s32 s64 fx32 fx64 sfx32 sfx64 f d b s by ts
			wI32 wI64 wU32 wU64 wF wD wB wS wBy
			status requiredStatus
			details { note } requiredDetails { note } detailList { note }
			tags scores opt
			choice { __typename ... on Money { currency units nanos } ... on Detail { note } }
			content { __typename ... on Money { currency } ... on Detail { note } }
			numericId ids overflow nanValue statuses
			_ : __typename
		}
	}`, nil, nil)
	assertJSONData(t, resp, `{
		"item": {
			"id": "item-1",
			"i32": -1,
			"i64": "-9223372036854775808",
			"u32": 42,
			"u64": "18446744073709551615",
			"s32": -32,
			"s64": "9223372036854775807",
			"fx32": 7,
			"fx64": "18446744073709551615",
			"sfx32": -8,
			"sfx64": "-9",
			"f": 1.5,
			"d": 2.25,
			"b": true,
			"s": "hello",
			"by": "AAEC/w==",
			"ts": "2023-11-14T22:13:20.12Z",
			"wI32": -5,
			"wI64": "-9007199254740993",
			"wU32": 42,
			"wU64": "18446744073709551615",
			"wF": 3.5,
			"wD": 4.5,
			"wB": false,
			"wS": "",
			"wBy": "",
			"status": "OPEN",
			"requiredStatus": "OPEN",
			"details": {"note": "nested"},
			"requiredDetails": {"note": "required"},
			"detailList": [{"note": "a"}, {"note": "b"}],
			"tags": ["x", "y"],
			"scores": ["-1", "2"],
			"opt": "",
			"choice": {"__typename": "Money", "currency": "USD", "units": "10", "nanos": "500"},
			"content": {"__typename": "Detail", "note": "squashed"},
			"numericId": "1234567890123456789",
			"ids": ["a", "2"],
			"overflow": 42,
			"nanValue": 1.25,
			"statuses": ["OPEN", "ARCHIVED"],
			"_": "Item"
		}
	}`)
}

func TestOutputUnsetAndEmptyRepeated(t *testing.T) {
	svc := &testService{
		getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
			return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: "empty"}}, nil
		},
	}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `{
		item(id: "empty") {
			ts wI32 wI64 wU32 wU64 wF wD wB wS wBy status details { note } opt
			choice { __typename }
			content { __typename }
			detailList { note }
			tags scores statuses
		}
	}`, nil, nil)
	assertJSONData(t, resp, `{
		"item": {
			"ts": null,
			"wI32": null,
			"wI64": null,
			"wU32": null,
			"wU64": null,
			"wF": null,
			"wD": null,
			"wB": null,
			"wS": null,
			"wBy": null,
			"status": null,
			"details": null,
			"opt": null,
			"choice": null,
			"content": null,
			"detailList": [],
			"tags": [],
			"scores": [],
			"statuses": []
		}
	}`)
}

func TestOutputOneofAndSquashUnionMembers(t *testing.T) {
	svc := &testService{
		getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
			return &itemsv1.GetItemResponse{Item: &itemsv1.Item{
				Id:      "u",
				Choice:  &itemsv1.Item_DetailChoice{DetailChoice: &itemsv1.Detail{Note: "oneof-detail"}},
				Content: &itemsv1.Content{Content: &itemsv1.Content_Money{Money: &itemsv1.Money{Currency: "EUR"}}},
				Opt:     nil,
			}}, nil
		},
	}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `{
		item(id: "u") {
			opt
			choice { __typename ... on Money { currency } ... on Detail { note } }
			content { __typename ... on Money { currency } ... on Detail { note } }
		}
	}`, nil, nil)
	assertJSONData(t, resp, `{
		"item": {
			"opt": null,
			"choice": {"__typename": "Detail", "note": "oneof-detail"},
			"content": {"__typename": "Money", "currency": "EUR"}
		}
	}`)
}

func TestOutputEmptyListIsNotNull(t *testing.T) {
	svc := &testService{
		listItems: func(context.Context, *itemsv1.ListItemsRequest) (*itemsv1.ListItemsResponse, error) {
			return &itemsv1.ListItemsResponse{}, nil
		},
	}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `{ items { id } }`, nil, nil)
	assertJSONData(t, resp, `{"items": []}`)
}

func TestOutputEnumUnspecifiedNullable(t *testing.T) {
	svc := &testService{
		getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
			return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Status: itemsv1.Status_STATUS_UNSPECIFIED}}, nil
		},
	}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `{ item(id: "x") { status } }`, nil, nil)
	assertJSONData(t, resp, `{"item": {"status": null}}`)
}

func TestOutputEnumUnspecifiedNonNullError(t *testing.T) {
	svc := &testService{
		getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
			return &itemsv1.GetItemResponse{Item: &itemsv1.Item{RequiredStatus: itemsv1.Status_STATUS_UNSPECIFIED}}, nil
		},
	}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `{ item(id: "x") { requiredStatus } }`, nil, nil)
	assertJSONDataOnly(t, resp, `{"item": null}`)
	if len(resp.Errors) != 1 {
		t.Fatalf("errors = %+v, want 1", resp.Errors)
	}
	if got := pathStrings(resp.Errors[0].Path); len(got) != 2 || got[0] != "item" || got[1] != "requiredStatus" {
		t.Fatalf("error path = %v", got)
	}
	if resp.Errors[0].Extensions != nil {
		t.Fatalf("runtime error extensions = %v, want nil", resp.Errors[0].Extensions)
	}
}

func TestOutputEnumIgnoredAndUnknown(t *testing.T) {
	for _, tc := range []struct {
		name string
		val  itemsv1.Status
	}{
		{name: "ignored", val: itemsv1.Status_STATUS_CLOSED},
		{name: "unknown", val: itemsv1.Status(99)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &testService{
				getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
					return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Status: tc.val}}, nil
				},
			}
			h := buildHandler(t, svc, nil, nil)
			resp := doGraphQL(t, h, `{ item(id: "x") { id status } }`, nil, nil)
			assertJSONDataOnly(t, resp, `{"item": {"id": "", "status": null}}`)
			if len(resp.Errors) != 1 {
				t.Fatalf("errors = %+v, want 1", resp.Errors)
			}
			if got := pathStrings(resp.Errors[0].Path); len(got) != 2 || got[0] != "item" || got[1] != "status" {
				t.Fatalf("error path = %v", got)
			}
		})
	}
}

func TestOutputEnumUnspecifiedInListError(t *testing.T) {
	svc := &testService{
		getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
			return &itemsv1.GetItemResponse{Item: &itemsv1.Item{
				Id:       "x",
				Statuses: []itemsv1.Status{itemsv1.Status_STATUS_OPEN, itemsv1.Status_STATUS_UNSPECIFIED},
			}}, nil
		},
	}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `{ item(id: "x") { id statuses } }`, nil, nil)
	assertJSONDataOnly(t, resp, `{"item": {"id": "x", "statuses": null}}`)
	if len(resp.Errors) != 1 {
		t.Fatalf("errors = %+v, want 1", resp.Errors)
	}
	wantPath := []string{"item", "statuses", "1"}
	if got := pathStrings(resp.Errors[0].Path); len(got) != len(wantPath) || got[0] != wantPath[0] || got[1] != wantPath[1] || got[2] != wantPath[2] {
		t.Fatalf("error path = %v, want %v", got, wantPath)
	}
}

func TestOutputUint32OverflowAndNaN(t *testing.T) {
	cases := []struct {
		name  string
		item  func() *itemsv1.Item
		field string
	}{
		{
			name:  "uint32 overflow",
			item:  func() *itemsv1.Item { return &itemsv1.Item{Id: "x", Overflow: math.MaxUint32} },
			field: "overflow",
		},
		{
			name:  "float NaN",
			item:  func() *itemsv1.Item { return &itemsv1.Item{Id: "x", NanValue: float32(math.NaN())} },
			field: "nanValue",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &testService{
				getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
					return &itemsv1.GetItemResponse{Item: tc.item()}, nil
				},
			}
			h := buildHandler(t, svc, nil, nil)
			resp := doGraphQL(t, h, `{ item(id: "x") { id `+tc.field+` } }`, nil, nil)
			assertJSONDataOnly(t, resp, `{"item": {"id": "x", "`+tc.field+`": null}}`)
			if len(resp.Errors) != 1 {
				t.Fatalf("errors = %+v, want 1", resp.Errors)
			}
			if got := pathStrings(resp.Errors[0].Path); len(got) != 2 || got[1] != tc.field {
				t.Fatalf("error path = %v", got)
			}
		})
	}
}

func TestOutputNullPropagation(t *testing.T) {
	svc := &testService{
		getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
			return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: "x", Details: nil, RequiredDetails: nil}}, nil
		},
		directItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.Item, error) {
			return &itemsv1.Item{Id: "x", RequiredStatus: itemsv1.Status_STATUS_UNSPECIFIED}, nil
		},
	}
	h := buildHandler(t, svc, nil, nil)

	resp := doGraphQL(t, h, `{ item(id: "x") { id requiredDetails { note } } }`, nil, nil)
	assertJSONDataOnly(t, resp, `{"item": null}`)
	if len(resp.Errors) != 1 {
		t.Fatalf("errors = %+v, want 1", resp.Errors)
	}
	if got := pathStrings(resp.Errors[0].Path); len(got) != 2 || got[1] != "requiredDetails" {
		t.Fatalf("error path = %v", got)
	}

	resp = doGraphQL(t, h, `{ directItem(id: "x") { id requiredStatus } }`, nil, nil)
	assertJSONDataOnly(t, resp, `null`)
	if len(resp.Errors) != 1 {
		t.Fatalf("errors = %+v, want 1", resp.Errors)
	}
	if got := pathStrings(resp.Errors[0].Path); len(got) != 2 || got[0] != "directItem" || got[1] != "requiredStatus" {
		t.Fatalf("error path = %v", got)
	}
}

func TestOutputNestedNullBubblesOnlyToNullableParent(t *testing.T) {
	svc := &testService{
		getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
			return &itemsv1.GetItemResponse{Item: &itemsv1.Item{
				Id:              "x",
				RequiredDetails: &itemsv1.Detail{Note: "ok"},
				Details:         &itemsv1.Detail{Note: "ok"},
			}}, nil
		},
	}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `{ item(id: "x") { id details { note } requiredDetails { note } } }`, nil, nil)
	assertJSONData(t, resp, `{"item": {"id": "x", "details": {"note": "ok"}, "requiredDetails": {"note": "ok"}}}`)
}

func TestOutputNoopField(t *testing.T) {
	doc := generatedItemsIR(t)
	detail := findObject(doc, "Detail")
	detail.Fields = []*ir.Field{{
		Name:   "_",
		Type:   ir.TypeRef{Name: "Boolean", Kind: ir.KindScalar, Nullable: true},
		Source: ir.FieldSource{Noop: &ir.NoopSource{}},
	}}
	svc := &testService{
		getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
			return &itemsv1.GetItemResponse{Item: &itemsv1.Item{
				Id:      "noop",
				Details: &itemsv1.Detail{Note: "n"},
			}}, nil
		},
	}
	server := connect.NewServer()
	itemsv1connect.RegisterItemServiceHandler(server, svc)
	h, err := graphqlconnect.NewHandler(server, subgraphFromIR(t, doc), defaultOptions()...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	resp := doGraphQL(t, h, `{ item(id: "noop") { details { _ } } }`, nil, nil)
	assertJSONData(t, resp, `{"item": {"details": {"_": true}}}`)
}

func TestOutputFloat32ShortestRepresentation(t *testing.T) {
	svc := &testService{
		getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
			return &itemsv1.GetItemResponse{Item: &itemsv1.Item{
				Id: "f",
				F:  0.1,
				D:  0.1,
				WF: wrapperspb.Float(0.1),
			}}, nil
		},
	}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `{ item(id: "f") { f d wF } }`, nil, nil)
	assertJSONData(t, resp, `{"item": {"f": 0.1, "d": 0.1, "wF": 0.1}}`)
}

func TestListElementErrorPaths(t *testing.T) {
	query := `{ item(id: "c") { id contents { __typename ... on Money { currency } ... on Detail { note } } } }`

	t.Run("valid repeated squash union", func(t *testing.T) {
		svc := &testService{
			getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{
					Id: "c",
					Contents: []*itemsv1.Content{
						{Content: &itemsv1.Content_Money{Money: &itemsv1.Money{Currency: "USD"}}},
						{Content: &itemsv1.Content_Detail{Detail: &itemsv1.Detail{Note: "n"}}},
					},
				}}, nil
			},
		}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, query, nil, nil)
		assertJSONData(t, resp, `{"item": {"id": "c", "contents": [{"__typename": "Money", "currency": "USD"}, {"__typename": "Detail", "note": "n"}]}}`)
	})

	t.Run("unset element reports index path", func(t *testing.T) {
		svc := &testService{
			getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{
					Id: "c",
					Contents: []*itemsv1.Content{
						{Content: &itemsv1.Content_Detail{Detail: &itemsv1.Detail{Note: "n"}}},
						{},
						{Content: &itemsv1.Content_Money{Money: &itemsv1.Money{Currency: "USD"}}},
					},
				}}, nil
			},
		}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, query, nil, nil)
		assertJSONDataOnly(t, resp, `{"item": {"id": "c", "contents": null}}`)
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil {
			t.Fatalf("errors = %+v", resp.Errors)
		}
		if got := pathStrings(resp.Errors[0].Path); len(got) != 3 || got[0] != "item" || got[1] != "contents" || got[2] != "1" {
			t.Fatalf("path = %v, want item.contents[1]", got)
		}
	})

	t.Run("conversion error reports index path", func(t *testing.T) {
		doc := generatedItemsIR(t)
		for _, u := range doc.Unions {
			if u.Name != "Content" {
				continue
			}
			members := u.Members[:0]
			for _, m := range u.Members {
				if m.Type != "Money" {
					members = append(members, m)
				}
			}
			u.Members = members
		}
		svc := &testService{
			getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{
					Id: "c",
					Contents: []*itemsv1.Content{
						{Content: &itemsv1.Content_Detail{Detail: &itemsv1.Detail{Note: "n"}}},
						{Content: &itemsv1.Content_Money{Money: &itemsv1.Money{Currency: "USD"}}},
					},
				}}, nil
			},
		}
		server := connect.NewServer()
		itemsv1connect.RegisterItemServiceHandler(server, svc)
		h, err := graphqlconnect.NewHandler(server, subgraphFromIR(t, doc), defaultOptions()...)
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}
		resp := doGraphQL(t, h, `{ item(id: "c") { id contents { ... on Detail { note } } } }`, nil, nil)
		assertJSONDataOnly(t, resp, `{"item": {"id": "c", "contents": null}}`)
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil {
			t.Fatalf("errors = %+v", resp.Errors)
		}
		if got := pathStrings(resp.Errors[0].Path); len(got) != 3 || got[0] != "item" || got[1] != "contents" || got[2] != "1" {
			t.Fatalf("path = %v, want item.contents[1]", got)
		}
	})
}
