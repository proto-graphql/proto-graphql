package graphqlconnect_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	"github.com/proto-graphql/proto-graphql/go/internal/sdl"
	catalogv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/catalog/v1"
	catalogv1connect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/catalog/v1/catalogv1connect"
	cataloggraphqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/catalog/v1/catalogv1graphqlconnect"
	federationv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1/federationv1connect"
	federationgraphqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1/federationv1graphqlconnect"
	itemsv1connect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1/itemsv1connect"
	itemsv1graphqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1/itemsv1graphqlconnect"
	legacyv1connect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/legacy/v1/legacyv1connect"
	legacyv1graphqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/legacy/v1/legacyv1graphqlconnect"
	reviewsconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/reviews/v1/reviewsconnect"
	reviewsgraphqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/reviews/v1/reviewsgraphqlconnect"
)

const federationApollo2GeneratedIRPath = "../internal/testproto/gen/federation/v1/federationv1graphqlconnect/federation.graphqlconnect.go"

func buildApollo2FederationHandler(t *testing.T, svc *testFederationService, server *connect.Server) http.Handler {
	t.Helper()
	if server == nil {
		server = connect.NewServer()
		federationv1connect.RegisterFederationServiceHandler(server, svc)
	}
	h, err := graphqlconnect.NewHandler(server, federationgraphqlconnect.FederationServiceSubgraph, defaultOptions()...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	return h
}

func buildApollo2FederationHandlerFromIR(t *testing.T, doc *ir.Subgraph, svc *testFederationService, opts ...graphqlconnect.Option) http.Handler {
	t.Helper()
	server := connect.NewServer()
	federationv1connect.RegisterFederationServiceHandler(server, svc)
	if len(opts) == 0 {
		opts = defaultOptions()
	}
	h, err := graphqlconnect.NewHandler(server, subgraphFromIR(t, doc), opts...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	return h
}

func buildApollo2FederationHandlerWithOptions(t *testing.T, svc *testFederationService, opts ...graphqlconnect.Option) http.Handler {
	t.Helper()
	server := connect.NewServer()
	federationv1connect.RegisterFederationServiceHandler(server, svc)
	h, err := graphqlconnect.NewHandler(server, federationgraphqlconnect.FederationServiceSubgraph, opts...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	return h
}

func TestApollo2ServiceSDL(t *testing.T) {
	svc := newTestFederationService()
	h := buildApollo2FederationHandler(t, svc, nil)
	resp := doGraphQL(t, h, `{ _service { sdl } }`, nil, nil)
	assertNoErrors(t, resp)
	data, ok := resp.Data.(map[string]any)
	if !ok {
		t.Fatalf("data = %T, want object", resp.Data)
	}
	service, ok := data["_service"].(map[string]any)
	if !ok {
		t.Fatalf("_service = %#v, want object", data["_service"])
	}
	got, ok := service["sdl"].(string)
	if !ok {
		t.Fatalf("_service.sdl = %#v, want string", service["sdl"])
	}
	want := sdl.Print(generatedSubgraphIR(t, federationApollo2GeneratedIRPath))
	if got != want {
		t.Fatalf("_service.sdl differs from sdl.Print:\ngot:\n%s\nwant:\n%s", got, want)
	}
	for _, runtimeDef := range []string{"scalar _Any", "union _Entity", "type _Service", "_entities(", "_service:"} {
		if strings.Contains(got, runtimeDef) {
			t.Errorf("_service.sdl contains runtime definition %q:\n%s", runtimeDef, got)
		}
	}
}

func TestApollo2ServiceSDLMatchesGeneratedSDLFile(t *testing.T) {
	cases := []struct {
		name     string
		sdlPath  string
		subgraph *graphqlconnect.Subgraph
		register func(*connect.Server)
	}{
		{
			name:     "catalog.v1.ArchiveService",
			sdlPath:  "../internal/testproto/gen/catalog/v1/catalogv1graphqlconnect/catalog.v1.ArchiveService.graphql",
			subgraph: cataloggraphqlconnect.ArchiveServiceSubgraph,
			register: func(server *connect.Server) {
				catalogv1connect.RegisterArchiveServiceHandler(server, catalogv1connect.UnimplementedArchiveServiceHandler{})
			},
		},
		{
			name:     "catalog.v1.ReferenceService",
			sdlPath:  "../internal/testproto/gen/catalog/v1/catalogv1graphqlconnect/catalog.v1.ReferenceService.graphql",
			subgraph: cataloggraphqlconnect.ReferenceServiceSubgraph,
			register: func(server *connect.Server) {
				catalogv1connect.RegisterReferenceServiceHandler(server, catalogv1connect.UnimplementedReferenceServiceHandler{})
			},
		},
		{
			name:     "federation.v1.FederationService",
			sdlPath:  "../internal/testproto/gen/federation/v1/federationv1graphqlconnect/federation.v1.FederationService.graphql",
			subgraph: federationgraphqlconnect.FederationServiceSubgraph,
			register: func(server *connect.Server) {
				federationv1connect.RegisterFederationServiceHandler(server, federationv1connect.UnimplementedFederationServiceHandler{})
			},
		},
		{
			name:     "items.v1.ItemService",
			sdlPath:  "../internal/testproto/gen/items/v1/itemsv1graphqlconnect/items.v1.ItemService.graphql",
			subgraph: itemsv1graphqlconnect.ItemServiceSubgraph,
			register: func(server *connect.Server) {
				itemsv1connect.RegisterItemServiceHandler(server, itemsv1connect.UnimplementedItemServiceHandler{})
			},
		},
		{
			name:     "legacy.v1.ItemService",
			sdlPath:  "../internal/testproto/gen/legacy/v1/legacyv1graphqlconnect/legacy.v1.ItemService.graphql",
			subgraph: legacyv1graphqlconnect.ItemServiceSubgraph,
			register: func(server *connect.Server) {
				legacyv1connect.RegisterItemServiceHandler(server, legacyv1connect.UnimplementedItemServiceHandler{})
			},
		},
		{
			name:     "reviews.v1.ReviewService",
			sdlPath:  "../internal/testproto/gen/reviews/v1/reviewsgraphqlconnect/reviews.v1.ReviewService.graphql",
			subgraph: reviewsgraphqlconnect.ReviewServiceSubgraph,
			register: func(server *connect.Server) {
				reviewsconnect.RegisterReviewServiceHandler(server, reviewsconnect.UnimplementedReviewServiceHandler{})
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data, err := os.ReadFile(tc.sdlPath)
			if err != nil {
				t.Fatalf("read generated SDL file: %v", err)
			}
			_, want, ok := strings.Cut(string(data), "\n\n")
			if !ok {
				t.Fatalf("generated SDL file has no blank line after the header:\n%s", data)
			}
			server := connect.NewServer()
			tc.register(server)
			h, err := graphqlconnect.NewHandler(server, tc.subgraph, defaultOptions()...)
			if err != nil {
				t.Fatalf("NewHandler: %v", err)
			}
			resp := doGraphQL(t, h, `{ _service { sdl } }`, nil, nil)
			assertNoErrors(t, resp)
			dataObj, ok := resp.Data.(map[string]any)
			if !ok {
				t.Fatalf("data = %T, want object", resp.Data)
			}
			service, ok := dataObj["_service"].(map[string]any)
			if !ok {
				t.Fatalf("_service = %#v, want object", dataObj["_service"])
			}
			got, ok := service["sdl"].(string)
			if !ok {
				t.Fatalf("_service.sdl = %#v, want string", service["sdl"])
			}
			if got != want {
				t.Fatalf("_service.sdl differs from generated SDL file:\ngot:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestApollo2EntitiesGetForm(t *testing.T) {
	t.Run("calls once per unique key and missing returns null", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `query($reps: [_Any!]!) {
			_entities(representations: $reps) {
				__typename
				... on Review { id body }
			}
		}`, map[string]any{"reps": []any{
			map[string]any{"__typename": "Review", "id": "r1"},
			map[string]any{"__typename": "Review", "id": "missing"},
			map[string]any{"__typename": "Review", "id": "r3"},
			map[string]any{"__typename": "Review", "id": "r1"},
		}}, nil)
		assertJSONData(t, resp, `{"_entities": [
			{"__typename": "Review", "id": "r1", "body": "b1"},
			null,
			{"__typename": "Review", "id": "r3", "body": "b3"},
			{"__typename": "Review", "id": "r1", "body": "b1"}
		]}`)
		svc.mu.Lock()
		calls := append([]string(nil), svc.getReviewCalls...)
		svc.mu.Unlock()
		sort.Strings(calls)
		if fmt.Sprint(calls) != "[missing r1 r3]" {
			t.Fatalf("GetReview calls = %v, want [missing r1 r3]", calls)
		}
	})

	t.Run("NOT_FOUND returns null without errors", func(t *testing.T) {
		svc := newTestFederationService()
		svc.getReviewFunc = func(context.Context, *federationv1.GetReviewRequest) (*federationv1.GetReviewResponse, error) {
			return nil, connect.NewError(connect.CodeNotFound, "review not found")
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "Review", id: "r1"},
				{__typename: "Review", id: "r2"}
			]) { ... on Review { id } }
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [null, null]}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.getReviewCalls) != 2 {
			t.Fatalf("GetReview calls = %v, want 2", svc.getReviewCalls)
		}
	})

	t.Run("other RPC error is reported per position", func(t *testing.T) {
		svc := newTestFederationService()
		svc.getReviewFunc = func(context.Context, *federationv1.GetReviewRequest) (*federationv1.GetReviewResponse, error) {
			return nil, connect.NewError(connect.CodeUnavailable, "review down")
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "Review", id: "r1"},
				{__typename: "Review", id: "r2"}
			]) { ... on Review { id } }
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"_entities": [null, null]}`)
		if len(resp.Errors) != 2 {
			t.Fatalf("errors = %+v, want 2", resp.Errors)
		}
		for i, wantPath := range []string{"_entities.0", "_entities.1"} {
			if got := strings.Join(pathStrings(resp.Errors[i].Path), "."); got != wantPath {
				t.Fatalf("error[%d] path = %s, want %s", i, got, wantPath)
			}
			if resp.Errors[i].Message != "review down" || resp.Errors[i].Extensions["code"] != "UNAVAILABLE" {
				t.Fatalf("error[%d] = %+v", i, resp.Errors[i])
			}
		}
	})

	t.Run("mixed types keep representation order and error paths", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "Product", id: 1},
				{__typename: "Review", id: 1.5},
				{__typename: "BigItem", id: "7"}
			]) {
				__typename
				... on Product { productId: id name }
				... on Review { reviewId: id body }
				... on BigItem { itemId: id label }
			}
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"_entities": [
			{"__typename": "Product", "productId": 1, "name": "p-one"},
			null,
			{"__typename": "BigItem", "itemId": "7", "label": "big-seven"}
		]}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "_entities.1" {
			t.Fatalf("error path = %s, want _entities.1", got)
		}
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.getReviewCalls) != 0 {
			t.Fatalf("GetReview calls = %v, want none for an invalid representation key", svc.getReviewCalls)
		}
	})

	t.Run("numeric key converts through ID and proto kinds", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "NumericRecord", id: "5"},
				{__typename: "NumericRecord", id: 6}
			]) { ... on NumericRecord { id label } }
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [
			{"id": "5", "label": "record-5"},
			{"id": "6", "label": "record-6"}
		]}`)
	})

	t.Run("unset response field returns null", func(t *testing.T) {
		svc := newTestFederationService()
		svc.getReviewFunc = func(context.Context, *federationv1.GetReviewRequest) (*federationv1.GetReviewResponse, error) {
			return &federationv1.GetReviewResponse{}, nil
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [{__typename: "Review", id: "r1"}]) {
				... on Review { id }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [null]}`)
	})
}

func TestApollo2EntitiesBatchForm(t *testing.T) {
	t.Run("single call with missing key", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `query($reps: [_Any!]!) {
			_entities(representations: $reps) {
				__typename
				... on BigItem { id label }
			}
		}`, map[string]any{"reps": []any{
			map[string]any{"__typename": "BigItem", "id": "7"},
			map[string]any{"__typename": "BigItem", "id": "99"},
			map[string]any{"__typename": "BigItem", "id": "18446744073709551615"},
		}}, nil)
		assertJSONData(t, resp, `{"_entities": [
			{"__typename": "BigItem", "id": "7", "label": "big-seven"},
			null,
			{"__typename": "BigItem", "id": "18446744073709551615", "label": "big-max"}
		]}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		want := "[7 99 18446744073709551615]"
		if len(svc.batchBigItemsCalls) != 1 || fmt.Sprint(svc.batchBigItemsCalls[0]) != want {
			t.Fatalf("BatchGetBigItems calls = %v, want one call with %s", svc.batchBigItemsCalls, want)
		}
	})

	t.Run("mixed types keep representation order", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "Product", id: 1},
				{__typename: "Review", id: "r2"},
				{__typename: "BigItem", id: "7"},
				{__typename: "Review", id: "r3"}
			]) {
				__typename
				... on Product { productId: id name }
				... on Review { reviewId: id body }
				... on BigItem { itemId: id label }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [
			{"__typename": "Product", "productId": 1, "name": "p-one"},
			{"__typename": "Review", "reviewId": "r2", "body": "b2"},
			{"__typename": "BigItem", "itemId": "7", "label": "big-seven"},
			{"__typename": "Review", "reviewId": "r3", "body": "b3"}
		]}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.batchProductsCalls) != 1 || len(svc.batchBigItemsCalls) != 1 || len(svc.getReviewCalls) != 2 {
			t.Fatalf("calls: products=%v bigItems=%v getReview=%v", svc.batchProductsCalls, svc.batchBigItemsCalls, svc.getReviewCalls)
		}
	})

	t.Run("numeric batch key converts through ID", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "NumericBatchRecord", id: "1"},
				{__typename: "NumericBatchRecord", id: 2}
			]) { ... on NumericBatchRecord { id label } }
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [
			{"id": "1", "label": "record-1"},
			{"id": "2", "label": "record-2"}
		]}`)
	})

	t.Run("duplicate keys are sent once", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "BigItem", id: "7"},
				{__typename: "BigItem", id: "7"},
				{__typename: "Product", id: 1},
				{__typename: "Product", id: 1}
			]) { __typename }
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [
			{"__typename": "BigItem"},
			{"__typename": "BigItem"},
			{"__typename": "Product"},
			{"__typename": "Product"}
		]}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.batchBigItemsCalls) != 1 || fmt.Sprint(svc.batchBigItemsCalls[0]) != "[7]" {
			t.Fatalf("BatchGetBigItems calls = %v", svc.batchBigItemsCalls)
		}
		if len(svc.batchProductsCalls) != 1 || fmt.Sprint(svc.batchProductsCalls[0]) != "[1]" {
			t.Fatalf("BatchGetProducts calls = %v", svc.batchProductsCalls)
		}
	})

	t.Run("max batch size splits calls", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "Product", id: 1},
				{__typename: "Product", id: 2},
				{__typename: "Product", id: 3},
				{__typename: "Product", id: 4},
				{__typename: "Product", id: 5},
				{__typename: "Product", id: 1}
			]) { ... on Product { id name } }
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [
			{"id": 1, "name": "p-one"},
			{"id": 2, "name": "p-two"},
			{"id": 3, "name": "p-three"},
			{"id": 4, "name": "p-four"},
			null,
			{"id": 1, "name": "p-one"}
		]}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		var got []string
		for _, call := range svc.batchProductsCalls {
			got = append(got, fmt.Sprint(call))
		}
		sort.Strings(got)
		want := []string{"[1 2]", "[3 4]", "[5]"}
		sort.Strings(want)
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("BatchGetProducts calls = %v, want chunks %v", got, want)
		}
	})

	t.Run("duplicate entity result errors per position", func(t *testing.T) {
		svc := newTestFederationService()
		svc.batchBigItemsFunc = func([]uint64) ([]*federationv1.BigItem, error) {
			return []*federationv1.BigItem{
				{Id: 7, Label: "first"},
				{Id: 7, Label: "second"},
				{Id: 8, Label: "eight"},
			}, nil
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "BigItem", id: "7"},
				{__typename: "BigItem", id: "8"}
			]) { ... on BigItem { id label } }
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"_entities": [null, {"id": "8", "label": "eight"}]}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "_entities.0" {
			t.Fatalf("path = %s, want _entities.0", got)
		}
		if !strings.Contains(resp.Errors[0].Message, "multiple") {
			t.Fatalf("message = %q", resp.Errors[0].Message)
		}
	})

	t.Run("RPC error marks every representation in the chunk", func(t *testing.T) {
		svc := newTestFederationService()
		svc.batchProductsFunc = func(ids []int32) ([]*federationv1.Product, error) {
			for _, id := range ids {
				if id >= 3 {
					return nil, connect.NewError(connect.CodeUnavailable, "chunk failed")
				}
			}
			var out []*federationv1.Product
			for _, id := range ids {
				if p := svc.products[id]; p != nil {
					out = append(out, p)
				}
			}
			return out, nil
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "Product", id: 1},
				{__typename: "Product", id: 2},
				{__typename: "Product", id: 3},
				{__typename: "Product", id: 4}
			]) { ... on Product { id name } }
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"_entities": [
			{"id": 1, "name": "p-one"},
			{"id": 2, "name": "p-two"},
			null,
			null
		]}`)
		if len(resp.Errors) != 2 {
			t.Fatalf("errors = %+v, want 2", resp.Errors)
		}
		for i, want := range []string{"_entities.2", "_entities.3"} {
			if got := strings.Join(pathStrings(resp.Errors[i].Path), "."); got != want {
				t.Fatalf("error[%d] path = %s, want %s", i, got, want)
			}
			if resp.Errors[i].Message != "chunk failed" || resp.Errors[i].Extensions["code"] != "UNAVAILABLE" {
				t.Fatalf("error[%d] = %+v", i, resp.Errors[i])
			}
		}
	})

	t.Run("NOT_FOUND is an error for a batch entity", func(t *testing.T) {
		svc := newTestFederationService()
		svc.batchBigItemsFunc = func([]uint64) ([]*federationv1.BigItem, error) {
			return nil, connect.NewError(connect.CodeNotFound, "items not found")
		}
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "BigItem", id: "7"},
				{__typename: "BigItem", id: "8"}
			]) { ... on BigItem { id } }
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"_entities": [null, null]}`)
		if len(resp.Errors) != 2 {
			t.Fatalf("errors = %+v, want 2", resp.Errors)
		}
		for i, want := range []string{"_entities.0", "_entities.1"} {
			if got := strings.Join(pathStrings(resp.Errors[i].Path), "."); got != want {
				t.Fatalf("error[%d] path = %s, want %s", i, got, want)
			}
			if resp.Errors[i].Message != "items not found" || resp.Errors[i].Extensions["code"] != "NOT_FOUND" {
				t.Fatalf("error[%d] = %+v", i, resp.Errors[i])
			}
		}
	})
}

func TestApollo2EntitiesOtherSubgraphType(t *testing.T) {
	t.Run("returns key only without RPC and resolves added fields", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [{__typename: "User", id: "u1"}]) {
				... on User { __typename id reviews { id body } }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [
			{"__typename": "User", "id": "u1", "reviews": [{"id": "r2", "body": "b2"}, {"id": "r1", "body": "b1"}]}
		]}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.getReviewCalls) != 0 || len(svc.batchProductsCalls) != 0 || len(svc.batchBigItemsCalls) != 0 {
			t.Fatalf("unexpected RPC calls: getReview=%v products=%v bigItems=%v", svc.getReviewCalls, svc.batchProductsCalls, svc.batchBigItemsCalls)
		}
		if len(svc.userReviewsCalls) != 1 || fmt.Sprint(svc.userReviewsCalls[0]) != "[u1]" {
			t.Fatalf("BatchGetUserReviews calls = %v, want one call with [u1]", svc.userReviewsCalls)
		}
	})

	t.Run("missing key gives empty list for grouped field", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [{__typename: "User", id: "nouser"}]) {
				... on User { id reviews { id } }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{"_entities": [{"id": "nouser", "reviews": []}]}`)
	})

	t.Run("ID key coerces integer to string", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "User", id: 43},
				{__typename: "User", id: 1.5},
				{__typename: "User", id: "u1"}
			]) { ... on User { id } }
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"_entities": [{"id": "43"}, null, {"id": "u1"}]}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "_entities.1" {
			t.Fatalf("error path = %s, want _entities.1", got)
		}
		if !strings.Contains(resp.Errors[0].Message, "ID") {
			t.Fatalf("error = %+v, want ID conversion error", resp.Errors[0])
		}
	})

	t.Run("String key rejects number", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		user := findObject(doc, "User")
		findField(user, "id").Type = ir.TypeRef{Name: "String", Kind: ir.KindScalar}
		h := buildApollo2FederationHandlerFromIR(t, doc, newTestFederationService(), defaultOptions()...)
		resp := doGraphQL(t, h, `{
			_entities(representations: [
				{__typename: "User", id: 42},
				{__typename: "User", id: "u1"}
			]) { ... on User { id } }
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"_entities": [null, {"id": "u1"}]}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "_entities.0" {
			t.Fatalf("error path = %s, want _entities.0", got)
		}
		if !strings.Contains(resp.Errors[0].Message, "String") {
			t.Fatalf("error = %+v, want String conversion error", resp.Errors[0])
		}
	})

	t.Run("named scalar encodes normalized key for binding", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "User"), "id").Type = ir.TypeRef{Name: "KeyText", Kind: ir.KindScalar}
		doc.Scalars = append(doc.Scalars, "KeyText")
		opts := append(defaultOptions(), graphqlconnect.WithScalar("KeyText", namedStringKeyCodec{}))
		h := buildApollo2FederationHandlerFromIR(t, doc, newTestFederationService(), opts...)
		resp := doGraphQL(t, h, `{
			review(id: "rnum") { author { id recentReviews { id } } }
		}`, nil, nil)
		assertJSONData(t, resp, `{"review": {"author": {
			"id": "42",
			"recentReviews": [{"id": "recent-42"}]
		}}}`)
	})
}

func TestApollo2EntitiesOtherSubgraphKeyScalars(t *testing.T) {
	t.Run("Int64 key normalizes number and string", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `query($reps: [_Any!]!) {
			_entities(representations: $reps) {
				... on Owner { id label }
			}
		}`, map[string]any{"reps": []any{
			map[string]any{"__typename": "Owner", "id": "7"},
			map[string]any{"__typename": "Owner", "id": 7},
			map[string]any{"__typename": "Owner", "id": "abc"},
		}}, nil)
		assertJSONDataOnly(t, resp, `{"_entities": [
			{"id": "7", "label": "owner-7"},
			{"id": "7", "label": "owner-7"},
			null
		]}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "_entities.2" {
			t.Fatalf("error path = %s, want _entities.2", got)
		}
		if !strings.Contains(resp.Errors[0].Message, "64-bit") {
			t.Fatalf("error = %+v, want Int64 decode error", resp.Errors[0])
		}
		svc.mu.Lock()
		defer svc.mu.Unlock()
		calls := append([]int64(nil), svc.ownerLabelCalls...)
		sort.Slice(calls, func(i, j int) bool { return calls[i] < calls[j] })
		if len(calls) != 2 || calls[0] != 7 || calls[1] != 7 {
			t.Fatalf("ListOwnerLabel calls = %v, want [7 7]", calls)
		}
	})

	t.Run("ID key normalizes number and string", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `query($reps: [_Any!]!) {
			_entities(representations: $reps) {
				... on Account { id label }
			}
		}`, map[string]any{"reps": []any{
			map[string]any{"__typename": "Account", "id": 42},
			map[string]any{"__typename": "Account", "id": "42"},
			map[string]any{"__typename": "Account", "id": 1.5},
		}}, nil)
		assertJSONDataOnly(t, resp, `{"_entities": [
			{"id": "42", "label": "account-42"},
			{"id": "42", "label": "account-42"},
			null
		]}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "_entities.2" {
			t.Fatalf("error path = %s, want _entities.2", got)
		}
		if !strings.Contains(resp.Errors[0].Message, "integer") {
			t.Fatalf("error = %+v, want ID integer conversion error", resp.Errors[0])
		}
		svc.mu.Lock()
		defer svc.mu.Unlock()
		calls := append([]int64(nil), svc.accountLabelCalls...)
		sort.Slice(calls, func(i, j int) bool { return calls[i] < calls[j] })
		if len(calls) != 2 || calls[0] != 42 || calls[1] != 42 {
			t.Fatalf("ListAccountLabel calls = %v, want [42 42]", calls)
		}
	})

	t.Run("String key rejects number", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `query($reps: [_Any!]!) {
			_entities(representations: $reps) {
				... on Group { id label }
			}
		}`, map[string]any{"reps": []any{
			map[string]any{"__typename": "Group", "id": "g1"},
			map[string]any{"__typename": "Group", "id": 42},
		}}, nil)
		assertJSONDataOnly(t, resp, `{"_entities": [
			{"id": "g1", "label": "group-g1"},
			null
		]}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "_entities.1" {
			t.Fatalf("error path = %s, want _entities.1", got)
		}
		if !strings.Contains(resp.Errors[0].Message, "String") {
			t.Fatalf("error = %+v, want String conversion error", resp.Errors[0])
		}
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if fmt.Sprint(svc.groupLabelCalls) != "[g1]" {
			t.Fatalf("ListGroupLabel calls = %v, want [g1]", svc.groupLabelCalls)
		}
	})

	t.Run("Int key accepts number and rejects string", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildApollo2FederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `query($reps: [_Any!]!) {
			_entities(representations: $reps) {
				... on Shelf { id label }
			}
		}`, map[string]any{"reps": []any{
			map[string]any{"__typename": "Shelf", "id": 5},
			map[string]any{"__typename": "Shelf", "id": "5"},
		}}, nil)
		assertJSONDataOnly(t, resp, `{"_entities": [
			{"id": 5, "label": "shelf-5"},
			null
		]}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "_entities.1" {
			t.Fatalf("error path = %s, want _entities.1", got)
		}
		if !strings.Contains(resp.Errors[0].Message, "Int") {
			t.Fatalf("error = %+v, want Int conversion error", resp.Errors[0])
		}
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if fmt.Sprint(svc.shelfLabelCalls) != "[5]" {
			t.Fatalf("ListShelfLabel calls = %v, want [5]", svc.shelfLabelCalls)
		}
	})
}

func TestApollo2EntitiesRepresentationErrors(t *testing.T) {
	svc := newTestFederationService()
	h := buildApollo2FederationHandler(t, svc, nil)
	resp := doGraphQL(t, h, `query($reps: [_Any!]!) {
		_entities(representations: $reps) {
			__typename
			... on Review { id }
		}
	}`, map[string]any{"reps": []any{
		"not-an-object",
		map[string]any{"id": "r1"},
		map[string]any{"__typename": 123, "id": "r1"},
		map[string]any{"__typename": "Unknown", "id": "r1"},
		map[string]any{"__typename": "User"},
		map[string]any{"__typename": "User", "id": nil},
		map[string]any{"__typename": "Review", "id": true},
		map[string]any{"__typename": "Review", "id": "r1"},
	}}, nil)
	assertJSONDataOnly(t, resp, `{"_entities": [null, null, null, null, null, null, null, {"__typename": "Review", "id": "r1"}]}`)
	if len(resp.Errors) != 7 {
		t.Fatalf("errors = %+v, want 7", resp.Errors)
	}
	for i, e := range resp.Errors {
		want := fmt.Sprintf("_entities.%d", i)
		if got := strings.Join(pathStrings(e.Path), "."); got != want {
			t.Fatalf("error[%d] path = %s, want %s", i, got, want)
		}
	}
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if len(svc.getReviewCalls) != 1 || svc.getReviewCalls[0] != "r1" {
		t.Fatalf("GetReview calls = %v, want [r1]", svc.getReviewCalls)
	}
}

type testArchiveService struct {
	mu      sync.Mutex
	records map[string]*catalogv1.ArchiveRecord
	folders map[string]*catalogv1.ArchiveFolder
	calls   []string

	folderCalls          []string
	folderNotesCalls     []string
	getArchiveRecordFunc func(context.Context, *catalogv1.GetArchiveRecordRequest) (*catalogv1.ArchiveRecordResponse, error)
	listFolderNotesFunc  func(context.Context, *catalogv1.ListFolderNotesRequest) (*catalogv1.ListFolderNotesResponse, error)
}

func (s *testArchiveService) GetArchiveRecord(ctx context.Context, req *catalogv1.GetArchiveRecordRequest) (*catalogv1.ArchiveRecordResponse, error) {
	s.mu.Lock()
	s.calls = append(s.calls, req.GetId())
	hook := s.getArchiveRecordFunc
	s.mu.Unlock()
	if hook != nil {
		return hook(ctx, req)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return &catalogv1.ArchiveRecordResponse{Record: s.records[req.GetId()]}, nil
}

func (s *testArchiveService) GetArchiveFolder(_ context.Context, req *catalogv1.GetArchiveFolderRequest) (*catalogv1.ArchiveFolder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.folderCalls = append(s.folderCalls, req.GetId())
	if f := s.folders[req.GetId()]; f != nil {
		return f, nil
	}
	return &catalogv1.ArchiveFolder{Id: req.GetId(), RecordId: "a1", RequiredStatus: catalogv1.Status_STATUS_OK, RequiredRecordId: "a1"}, nil
}

func (s *testArchiveService) ListFolderNotes(ctx context.Context, req *catalogv1.ListFolderNotesRequest) (*catalogv1.ListFolderNotesResponse, error) {
	s.mu.Lock()
	s.folderNotesCalls = append(s.folderNotesCalls, req.GetFolderId())
	hook := s.listFolderNotesFunc
	s.mu.Unlock()
	if hook != nil {
		return hook(ctx, req)
	}
	return &catalogv1.ListFolderNotesResponse{Notes: []string{"note-" + req.GetFolderId()}}, nil
}

func TestApollo2InternalLookupEntity(t *testing.T) {
	svc := &testArchiveService{
		records: map[string]*catalogv1.ArchiveRecord{
			"a1": {Id: "a1", Title: "first"},
		},
	}
	server := connect.NewServer()
	catalogv1connect.RegisterArchiveServiceHandler(server, svc)
	h, err := graphqlconnect.NewHandler(server, cataloggraphqlconnect.ArchiveServiceSubgraph, defaultOptions()...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	resp := doGraphQL(t, h, `{ archiveRecord(id: "a1") { id title } }`, nil, nil)
	if resp.Status != 200 || resp.HasData || len(resp.Errors) == 0 {
		t.Fatalf("archiveRecord query = %s, want validation error without data", resp.Body)
	}
	if !strings.Contains(resp.Errors[0].Message, "archiveRecord") {
		t.Fatalf("error = %q, want mention of archiveRecord", resp.Errors[0].Message)
	}

	resp = doGraphQL(t, h, `{
		_entities(representations: [
			{__typename: "ArchiveRecord", id: "a1"},
			{__typename: "ArchiveRecord", id: "missing"}
		]) {
			... on ArchiveRecord { id title }
		}
	}`, nil, nil)
	assertJSONData(t, resp, `{"_entities": [
		{"id": "a1", "title": "first"},
		null
	]}`)
	svc.mu.Lock()
	defer svc.mu.Unlock()
	sort.Strings(svc.calls)
	if fmt.Sprint(svc.calls) != "[a1 missing]" {
		t.Fatalf("GetArchiveRecord calls = %v, want [a1 missing]", svc.calls)
	}
}

func TestApollo2InternalLookupEntityReference(t *testing.T) {
	svc := &testArchiveService{
		records: map[string]*catalogv1.ArchiveRecord{
			"a1": {Id: "a1", Title: "first"},
		},
	}
	server := connect.NewServer()
	catalogv1connect.RegisterArchiveServiceHandler(server, svc)
	h, err := graphqlconnect.NewHandler(server, cataloggraphqlconnect.ArchiveServiceSubgraph, defaultOptions()...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	resp := doGraphQL(t, h, `{ archiveFolder(id: "f1") { id record { id title } } }`, nil, nil)
	assertJSONData(t, resp, `{"archiveFolder": {"id": "f1", "record": {"id": "a1", "title": "first"}}}`)
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if fmt.Sprint(svc.calls) != "[a1]" {
		t.Fatalf("GetArchiveRecord calls = %v, want [a1]", svc.calls)
	}
}

type testReferenceService struct {
	mu      sync.Mutex
	authors map[string]*catalogv1.Author
	notes   map[string]*catalogv1.Note
	calls   []string

	noteCalls        []string
	tagCalls         []string
	getAuthorFunc    func(context.Context, *catalogv1.GetAuthorRequest) (*catalogv1.GetAuthorResponse, error)
	listNoteTagsFunc func(context.Context, *catalogv1.ListNoteTagsRequest) (*catalogv1.ListNoteTagsResponse, error)
}

func (s *testReferenceService) GetNote(_ context.Context, req *catalogv1.GetNoteRequest) (*catalogv1.Note, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noteCalls = append(s.noteCalls, req.GetId())
	if n := s.notes[req.GetId()]; n != nil {
		return n, nil
	}
	return &catalogv1.Note{
		Id:               req.GetId(),
		Body:             "body",
		GhostId:          "g1",
		AuthorId:         "a1",
		RequiredStatus:   catalogv1.Status_STATUS_OK,
		RequiredAuthorId: "a1",
	}, nil
}

func (s *testReferenceService) GetAuthor(ctx context.Context, req *catalogv1.GetAuthorRequest) (*catalogv1.GetAuthorResponse, error) {
	s.mu.Lock()
	s.calls = append(s.calls, req.GetId())
	hook := s.getAuthorFunc
	s.mu.Unlock()
	if hook != nil {
		return hook(ctx, req)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return &catalogv1.GetAuthorResponse{Author: s.authors[req.GetId()]}, nil
}

func (s *testReferenceService) ListNoteTags(ctx context.Context, req *catalogv1.ListNoteTagsRequest) (*catalogv1.ListNoteTagsResponse, error) {
	s.mu.Lock()
	s.tagCalls = append(s.tagCalls, req.GetNoteId())
	hook := s.listNoteTagsFunc
	s.mu.Unlock()
	if hook != nil {
		return hook(ctx, req)
	}
	return &catalogv1.ListNoteTagsResponse{Tags: []string{"tag-" + req.GetNoteId()}}, nil
}

func TestApollo2ReferenceOnlyTypeIsNotEntity(t *testing.T) {
	svc := &testReferenceService{
		authors: map[string]*catalogv1.Author{
			"a1": {Id: "a1", Name: "Ada"},
		},
	}
	server := connect.NewServer()
	catalogv1connect.RegisterReferenceServiceHandler(server, svc)
	h, err := graphqlconnect.NewHandler(server, cataloggraphqlconnect.ReferenceServiceSubgraph, defaultOptions()...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	resp := doGraphQL(t, h, `{
		_entities(representations: [
			{__typename: "Author", id: "a1"},
			{__typename: "Ghost", id: "g1"}
		]) {
			__typename
			... on Author { id name }
		}
	}`, nil, nil)
	assertJSONDataOnly(t, resp, `{"_entities": [{"__typename": "Author", "id": "a1", "name": "Ada"}, null]}`)
	if len(resp.Errors) != 1 {
		t.Fatalf("errors = %+v, want 1", resp.Errors)
	}
	if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "_entities.1" {
		t.Fatalf("error path = %s, want _entities.1", got)
	}
	if !strings.Contains(resp.Errors[0].Message, "not an entity") {
		t.Fatalf("error = %+v, want not an entity error", resp.Errors[0])
	}

	resp = doGraphQL(t, h, `{ note(id: "n1") { id ghost { id } author { id name } } }`, nil, nil)
	assertJSONData(t, resp, `{"note": {
		"id": "n1",
		"ghost": {"id": "g1"},
		"author": {"id": "a1", "name": "Ada"}
	}}`)
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if fmt.Sprint(svc.calls) != "[a1 a1]" {
		t.Fatalf("GetAuthor calls = %v, want two calls for the two positions", svc.calls)
	}
}

func TestApollo2SubgraphWithoutEntitiesHasServiceButNoEntities(t *testing.T) {
	svc := &testService{}
	server := connect.NewServer()
	itemsv1connect.RegisterItemServiceHandler(server, svc)
	doc := generatedSubgraphIR(t, "../internal/testproto/gen/items/v1/itemsv1graphqlconnect/items.graphqlconnect.go")
	h, err := graphqlconnect.NewHandler(server, subgraphFromIR(t, doc), defaultOptions()...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	resp := doGraphQL(t, h, `{ _entities(representations: []) { __typename } }`, nil, nil)
	if resp.Status != 200 || resp.HasData || len(resp.Errors) == 0 {
		t.Fatalf("_entities query = %s, want validation error without data", resp.Body)
	}
	if !strings.Contains(resp.Errors[0].Message, "_entities") {
		t.Fatalf("error = %q, want mention of _entities", resp.Errors[0].Message)
	}
	resp = doGraphQL(t, h, `{ _service { sdl } }`, nil, nil)
	assertNoErrors(t, resp)
	service := resp.Data.(map[string]any)["_service"].(map[string]any)
	if _, ok := service["sdl"].(string); !ok {
		t.Fatalf("_service.sdl = %#v, want string", service["sdl"])
	}
}
