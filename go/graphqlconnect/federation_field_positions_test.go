package graphqlconnect_test

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	federationv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1"
	itemsv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1/itemsv1connect"
)

func TestAliasedAndFragmentedFields(t *testing.T) {
	t.Run("aliases call separately", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			review(id: "r1") {
				a: relatedReviews { id }
				b: relatedReviews { id }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{"review": {
			"a": [{"id": "r1"}],
			"b": [{"id": "r1"}]
		}}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.relatedReviewsCalls) != 2 {
			t.Fatalf("ListRelatedReviews calls = %+v, want 2", svc.relatedReviewsCalls)
		}
	})

	t.Run("fragment and inline fragment merge", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `
			fragment R on Review { relatedReviews { id } }
			query {
				review(id: "r1") {
					...R
					... on Review { relatedReviews { id } }
				}
			}
		`, nil, nil)
		assertJSONData(t, resp, `{"review": {"relatedReviews": [{"id": "r1"}]}}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.relatedReviewsCalls) != 1 {
			t.Fatalf("ListRelatedReviews calls = %+v, want 1", svc.relatedReviewsCalls)
		}
	})
}

func TestUnionParentTypesResolveSeparately(t *testing.T) {
	doc := generatedItemsIR(t)
	addItemField := func(objName, parentField string) {
		obj := findObject(doc, objName)
		obj.Fields = append(obj.Fields, &ir.Field{
			Name: "item",
			Type: ir.TypeRef{Name: "Item", Kind: ir.KindObject, Nullable: true},
			Source: ir.FieldSource{RPC: &ir.RPCSource{
				Procedure:     itemsv1connect.ItemServiceGetItemProcedure,
				Bindings:      []*ir.Binding{{RequestField: 1, ParentField: parentField}},
				ResponseField: 1,
			}},
		})
	}
	addItemField("Money", "currency")
	addItemField("Detail", "note")

	svc := &testService{
		getItem: func(_ context.Context, req *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
			if req.GetId() == "c" {
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{
					Id: "c",
					Contents: []*itemsv1.Content{
						{Content: &itemsv1.Content_Money{Money: &itemsv1.Money{Currency: "usd"}}},
						{Content: &itemsv1.Content_Detail{Detail: &itemsv1.Detail{Note: "note"}}},
					},
				}}, nil
			}
			return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: req.GetId()}}, nil
		},
	}
	server := connect.NewServer()
	itemsv1connect.RegisterItemServiceHandler(server, svc)
	h, err := graphqlconnect.NewHandler(server, subgraphFromIR(t, doc), defaultOptions()...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	resp := doGraphQL(t, h, `{
		item(id: "c") {
			id
			contents {
				__typename
				... on Money { item { id } }
				... on Detail { item { id } }
			}
		}
	}`, nil, nil)
	assertJSONData(t, resp, `{"item": {
		"id": "c",
		"contents": [
			{"__typename": "Money", "item": {"id": "usd"}},
			{"__typename": "Detail", "item": {"id": "note"}}
		]
	}}`)
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if svc.getItemCallCount != 3 {
		t.Fatalf("GetItem calls = %d, want root plus one per union member type", svc.getItemCallCount)
	}
}

func TestNonNullListReferenceResolves(t *testing.T) {
	svc := newTestFederationService()
	svc.getTeamFunc = func(context.Context, *federationv1.GetTeamRequest) (*federationv1.GetTeamResponse, error) {
		return &federationv1.GetTeamResponse{Team: &federationv1.Team{
			Id:                 "t1",
			RequiredProductIds: []int32{1, 2},
		}}, nil
	}
	h := buildFederationHandler(t, svc, nil)
	resp := doGraphQL(t, h, `{ team(id: "t1") { requiredProducts { id name } } }`, nil, nil)
	assertJSONData(t, resp, `{"team": {"requiredProducts": [
		{"id": 1, "name": "p-one"},
		{"id": 2, "name": "p-two"}
	]}}`)
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if len(svc.batchProductsCalls) != 1 || fmt.Sprint(svc.batchProductsCalls[0]) != "[1 2]" {
		t.Fatalf("BatchGetProducts calls = %v, want one call with [1 2]", svc.batchProductsCalls)
	}
}

func TestNonBatchRPCFieldErrorsFollowParentOrder(t *testing.T) {
	svc := newTestFederationService()
	svc.recentReviewsFunc = func(_ context.Context, req *federationv1.RecentReviewsByUserRequest) (*federationv1.RecentReviewsByUserResponse, error) {
		return nil, connect.NewError(connect.CodeInvalidArgument, "bad user")
	}
	h := buildFederationHandler(t, svc, nil)
	resp := doGraphQL(t, h, `{
		_entities(representations: [
			{__typename: "User", id: "42"},
			{__typename: "User", id: "43"}
		]) { ... on User { recentReviews { id } } }
	}`, nil, nil)
	assertJSONDataOnly(t, resp, `{"_entities": [
		{"recentReviews": null},
		{"recentReviews": null}
	]}`)
	if len(resp.Errors) != 2 {
		t.Fatalf("errors = %+v, want 2", resp.Errors)
	}
	for i, want := range []string{"_entities.0.recentReviews", "_entities.1.recentReviews"} {
		if got := strings.Join(pathStrings(resp.Errors[i].Path), "."); got != want {
			t.Fatalf("error[%d] path = %s, want %s", i, got, want)
		}
	}
}

func TestMutationRootFieldCompletesDescendantsBeforeNext(t *testing.T) {
	doc := generatedItemsIR(t)
	item := findObject(doc, "Item")
	item.Fields = append(item.Fields, &ir.Field{
		Name: "child",
		Type: ir.TypeRef{Name: "Item", Kind: ir.KindObject, Nullable: true},
		Source: ir.FieldSource{RPC: &ir.RPCSource{
			Procedure:     itemsv1connect.ItemServiceGetItemProcedure,
			Bindings:      []*ir.Binding{{RequestField: 1, ParentField: "id"}},
			ResponseField: 1,
		}},
	})
	var mu sync.Mutex
	childResolved := false
	svc := &testService{
		getItem: func(_ context.Context, req *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
			if req.GetId() == "a" {
				mu.Lock()
				childResolved = true
				mu.Unlock()
			}
			return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: req.GetId()}}, nil
		},
		createItem: func(_ context.Context, req *itemsv1.CreateItemRequest) (*itemsv1.CreateItemResponse, error) {
			if req.GetId() == "b" {
				mu.Lock()
				resolved := childResolved
				mu.Unlock()
				if !resolved {
					return nil, connect.NewError(connect.CodeInternal, "descendant not resolved before next mutation field")
				}
			}
			return &itemsv1.CreateItemResponse{Item: &itemsv1.Item{Id: req.GetId()}}, nil
		},
	}
	server := connect.NewServer()
	itemsv1connect.RegisterItemServiceHandler(server, svc)
	h, err := graphqlconnect.NewHandler(server, subgraphFromIR(t, doc), defaultOptions()...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	resp := doGraphQL(t, h, `mutation {
		a: createItem(input: {id: "a"}) { item { id child { id } } }
		b: createItem(input: {id: "b"}) { item { id } }
	}`, nil, nil)
	assertJSONData(t, resp, `{
		"a": {"item": {"id": "a", "child": {"id": "a"}}},
		"b": {"item": {"id": "b"}}
	}`)
}

func TestReferencesBatchPerFieldPosition(t *testing.T) {
	svc := newTestFederationService()
	h := buildFederationHandler(t, svc, nil)
	resp := doGraphQL(t, h, `{
		team(id: "t1") {
			requiredProducts { name }
			members { product { name } }
		}
	}`, nil, nil)
	assertJSONData(t, resp, `{"team": {
		"requiredProducts": [{"name": "p-two"}],
		"members": [
			{"product": {"name": "p-one"}},
			{"product": {"name": "p-two"}}
		]
	}}`)
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if len(svc.batchProductsCalls) != 2 {
		t.Fatalf("BatchGetProducts calls = %v, want 2 calls (one per field position)", svc.batchProductsCalls)
	}
	var gotCalls []string
	for _, call := range svc.batchProductsCalls {
		gotCalls = append(gotCalls, fmt.Sprint(call))
	}
	sort.Strings(gotCalls)
	if fmt.Sprint(gotCalls) != fmt.Sprint([]string{"[1 2]", "[2]"}) {
		t.Fatalf("BatchGetProducts calls = %v, want [1 2] and [2]", gotCalls)
	}
}
