package graphqlconnect_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	federationv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1"
	itemsv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1"
)

func TestListElementErrorsReportedOnce(t *testing.T) {
	t.Run("scalar list", func(t *testing.T) {
		svc := &testService{
			getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{
					Id:       "x",
					Statuses: []itemsv1.Status{itemsv1.Status_STATUS_UNSPECIFIED, itemsv1.Status_STATUS_UNSPECIFIED},
				}}, nil
			},
		}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `{ item(id: "x") { id statuses } }`, nil, nil)
		assertJSONDataOnly(t, resp, `{"item": {"id": "x", "statuses": null}}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "item.statuses.0" {
			t.Fatalf("path = %s, want item.statuses.0", got)
		}
	})

	t.Run("object list immediate element errors", func(t *testing.T) {
		svc := &testService{
			getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{
					Id: "c",
					Contents: []*itemsv1.Content{
						{Content: &itemsv1.Content_Detail{Detail: &itemsv1.Detail{Note: "ok"}}},
						{},
						{},
					},
				}}, nil
			},
		}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `{ item(id: "c") { id contents { ... on Detail { note } } } }`, nil, nil)
		assertJSONDataOnly(t, resp, `{"item": {"id": "c", "contents": null}}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "item.contents.1" {
			t.Fatalf("path = %s, want item.contents.1", got)
		}
	})

	t.Run("object list field errors", func(t *testing.T) {
		svc := &testService{
			listItems: func(context.Context, *itemsv1.ListItemsRequest) (*itemsv1.ListItemsResponse, error) {
				return &itemsv1.ListItemsResponse{Items: []*itemsv1.Item{
					{Id: "a", RequiredStatus: itemsv1.Status_STATUS_UNSPECIFIED},
					{Id: "b", RequiredStatus: itemsv1.Status_STATUS_UNSPECIFIED},
				}}, nil
			},
		}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `{ items { id requiredStatus } }`, nil, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "items.0.requiredStatus" {
			t.Fatalf("path = %s, want items.0.requiredStatus", got)
		}
	})
}

func TestNulledParentSkipsNestedRPCs(t *testing.T) {
	t.Run("object parent", func(t *testing.T) {
		svc := newTestFederationService()
		svc.getTeamFunc = func(context.Context, *federationv1.GetTeamRequest) (*federationv1.GetTeamResponse, error) {
			return &federationv1.GetTeamResponse{Team: &federationv1.Team{
				Id:                 "t1",
				RequiredProductIds: []int32{0},
				Members:            []*federationv1.Member{{Id: "m1", ProductId: 1}},
			}}, nil
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			team(id: "t1") {
				requiredProducts { name }
				members { product { name } }
			}
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"team": null}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "team.requiredProducts.0" {
			t.Fatalf("path = %s", got)
		}
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.batchProductsCalls) != 0 {
			t.Fatalf("BatchGetProducts calls = %v, want none", svc.batchProductsCalls)
		}
	})

	t.Run("list parent", func(t *testing.T) {
		svc := newTestFederationService()
		svc.listTeamsFunc = func(context.Context, *federationv1.ListTeamsRequest) (*federationv1.ListTeamsResponse, error) {
			return &federationv1.ListTeamsResponse{Teams: []*federationv1.Team{
				{
					Id:                 "t1",
					RequiredProductIds: []int32{0},
					Members:            []*federationv1.Member{{Id: "m1", ProductId: 1}},
				},
				{
					Id:      "t2",
					Members: []*federationv1.Member{{Id: "m2", ProductId: 1}},
				},
			}}, nil
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			teams {
				requiredProducts { name }
				members { product { name } }
			}
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"teams": null}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "teams.0.requiredProducts.0" {
			t.Fatalf("path = %s", got)
		}
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.batchProductsCalls) != 0 {
			t.Fatalf("BatchGetProducts calls = %v, want none", svc.batchProductsCalls)
		}
	})
}

func TestLocalParentBatchFieldWithArgsAndUnsetKey(t *testing.T) {
	svc := newTestFederationService()
	h := buildFederationHandler(t, svc, nil)
	resp := doGraphQL(t, h, `{
		_entities(representations: [
			{__typename: "Review", id: "r1"},
			{__typename: "Review", id: "r2"},
			{__typename: "Review", id: "r3"}
		]) {
			... on Review { id reviewsByRegion(limit: 1) { id } }
		}
	}`, nil, nil)
	assertJSONData(t, resp, `{"_entities": [
		{"id": "r1", "reviewsByRegion": {"id": "r1"}},
		{"id": "r2", "reviewsByRegion": null},
		{"id": "r3", "reviewsByRegion": {"id": "r3"}}
	]}`)
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if len(svc.regionCalls) != 1 {
		t.Fatalf("BatchGetReviewsByRegion calls = %+v, want 1", svc.regionCalls)
	}
	call := svc.regionCalls[0]
	if strings.Join(call.regions, ",") != "us,eu" {
		t.Fatalf("regions = %v, want us,eu", call.regions)
	}
	if call.limit == nil || *call.limit != 1 {
		t.Fatalf("limit = %v, want 1", call.limit)
	}
}

func TestNullPositionReportsSingleCause(t *testing.T) {
	t.Run("list with two non-null field failures", func(t *testing.T) {
		svc := &testService{
			listItems: func(context.Context, *itemsv1.ListItemsRequest) (*itemsv1.ListItemsResponse, error) {
				return &itemsv1.ListItemsResponse{Items: []*itemsv1.Item{
					{Id: "a", RequiredStatus: itemsv1.Status_STATUS_UNSPECIFIED},
					{Id: "b", RequiredStatus: itemsv1.Status_STATUS_UNSPECIFIED},
				}}, nil
			},
		}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `{ items { a: requiredStatus b: requiredStatus } }`, nil, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "items.0.a" {
			t.Fatalf("path = %s, want items.0.a", got)
		}
	})

	t.Run("list suppresses sibling nullable error", func(t *testing.T) {
		svc := &testService{
			listItems: func(context.Context, *itemsv1.ListItemsRequest) (*itemsv1.ListItemsResponse, error) {
				return &itemsv1.ListItemsResponse{Items: []*itemsv1.Item{{
					Id:             "a",
					Statuses:       []itemsv1.Status{itemsv1.Status_STATUS_UNSPECIFIED},
					RequiredStatus: itemsv1.Status_STATUS_UNSPECIFIED,
				}}}, nil
			},
		}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `{ items { statuses requiredStatus } }`, nil, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "items.0.requiredStatus" {
			t.Fatalf("path = %s, want items.0.requiredStatus", got)
		}
	})

	t.Run("single object with two non-null field failures", func(t *testing.T) {
		svc := &testService{
			getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{
					Id:             "x",
					RequiredStatus: itemsv1.Status_STATUS_UNSPECIFIED,
				}}, nil
			},
		}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `{ item(id: "x") { a: requiredStatus b: requiredStatus } }`, nil, nil)
		assertJSONDataOnly(t, resp, `{"item": null}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "item.a" {
			t.Fatalf("path = %s, want item.a", got)
		}
	})

	t.Run("single object suppresses sibling nullable error", func(t *testing.T) {
		svc := &testService{
			getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{
					Id:             "x",
					Statuses:       []itemsv1.Status{itemsv1.Status_STATUS_UNSPECIFIED},
					RequiredStatus: itemsv1.Status_STATUS_UNSPECIFIED,
				}}, nil
			},
		}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `{ item(id: "x") { statuses requiredStatus } }`, nil, nil)
		assertJSONDataOnly(t, resp, `{"item": null}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "item.requiredStatus" {
			t.Fatalf("path = %s, want item.requiredStatus", got)
		}
	})
}

func TestLargeListSelectionResult(t *testing.T) {
	const count = 4000
	items := make([]*itemsv1.Item, count)
	for i := range items {
		items[i] = &itemsv1.Item{Id: fmt.Sprintf("id-%d", i), I32: int32(i), S: fmt.Sprintf("value-%d", i)}
	}
	svc := &testService{
		listItems: func(context.Context, *itemsv1.ListItemsRequest) (*itemsv1.ListItemsResponse, error) {
			return &itemsv1.ListItemsResponse{Items: items}, nil
		},
	}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `{
		items { id i32 i64 u32 u64 s32 s64 s b status }
	}`, nil, nil)
	assertNoErrors(t, resp)
	data := resp.Data.(map[string]any)
	got, ok := data["items"].([]any)
	if !ok || len(got) != count {
		t.Fatalf("items length = %d, want %d", len(got), count)
	}
	last := got[count-1].(map[string]any)
	if fmt.Sprint(last["id"]) != "id-3999" || fmt.Sprint(last["i32"]) != "3999" || fmt.Sprint(last["s"]) != "value-3999" {
		t.Fatalf("last item = %+v", last)
	}
}
