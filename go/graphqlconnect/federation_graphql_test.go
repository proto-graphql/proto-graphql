package graphqlconnect_test

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	catalogv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/catalog/v1"
	catalogv1connect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/catalog/v1/catalogv1connect"
	catalogapollographqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/catalog/v1/catalogv1graphqlconnect"
	federationv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1/federationv1connect"
	itemsv1connect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1/itemsv1connect"
	cataloggqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gengraphql/catalog/v1/catalogv1graphqlconnect"
	federationgqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gengraphql/federation/v1/federationv1graphqlconnect"
	itemsgqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gengraphql/items/v1/itemsv1graphqlconnect"
)

const federationGraphqlGeneratedIRPath = "../internal/testproto/gengraphql/federation/v1/federationv1graphqlconnect/federation.graphqlconnect.go"

func buildGraphqlFederationHandler(t *testing.T, svc *testFederationService, server *connect.Server) http.Handler {
	t.Helper()
	if server == nil {
		server = connect.NewServer()
		federationv1connect.RegisterFederationServiceHandler(server, svc)
	}
	h, err := graphqlconnect.NewHandler(server, federationgqlconnect.FederationServiceSubgraph, defaultOptions()...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	return h
}

func buildGraphqlItemsHandler(t *testing.T, svc *testService, server *connect.Server, opts []graphqlconnect.Option) http.Handler {
	t.Helper()
	if server == nil {
		server = connect.NewServer()
		itemsv1connect.RegisterItemServiceHandler(server, svc)
	}
	if opts == nil {
		opts = defaultOptions()
	}
	h, err := graphqlconnect.NewHandler(server, itemsgqlconnect.ItemServiceSubgraph, opts...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	return h
}

func TestGraphqlAutomaticLookupResolvesOtherSubgraphFields(t *testing.T) {
	t.Run("automatic lookup resolves fields on type from another subgraph", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildGraphqlFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			userById(id: "u1") {
				__typename
				id
				reviews { id body }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"userById": {
				"__typename": "User",
				"id": "u1",
				"reviews": [{"id": "r2", "body": "b2"}, {"id": "r1", "body": "b1"}]
			}
		}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %+v, want none", resp.Errors)
		}
		svc.mu.Lock()
		userCalls := append([][]string(nil), svc.userReviewsCalls...)
		svc.mu.Unlock()
		if len(userCalls) != 1 || fmt.Sprint(userCalls[0]) != "[u1]" {
			t.Fatalf("BatchGetUserReviews calls = %v, want one call with [u1]", userCalls)
		}
	})
}

func TestGraphqlBatchFieldMissingKey(t *testing.T) {
	t.Run("grouped batch field missing key gives empty list", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildGraphqlFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			userById(id: "nouser") { id reviews { id } }
		}`, nil, nil)
		assertJSONData(t, resp, `{"userById": {"id": "nouser", "reviews": []}}`)
	})
}

func TestGraphqlNonBatchRPCFieldResolution(t *testing.T) {
	t.Run("other subgraph parent calls per parent with ID key", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildGraphqlFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			a: userById(id: "42") { recentReviews(limit: 2) { id } }
			b: userById(id: 43) { recentReviews(limit: 2) { id } }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"a": {"recentReviews": [{"id": "recent-42"}]},
			"b": {"recentReviews": [{"id": "recent-43"}]}
		}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.recentReviewsCalls) != 2 {
			t.Fatalf("RecentReviewsByUser calls = %+v, want 2", svc.recentReviewsCalls)
		}
		ids := []string{svc.recentReviewsCalls[0].userID, svc.recentReviewsCalls[1].userID}
		sort.Strings(ids)
		if fmt.Sprint(ids) != "[42 43]" {
			t.Fatalf("user_id values = %v, want 42 and 43", ids)
		}
		for _, call := range svc.recentReviewsCalls {
			if call.limit == nil || *call.limit != 2 {
				t.Fatalf("limit = %v, want 2", call.limit)
			}
		}
	})

	t.Run("per-parent calls run concurrently", func(t *testing.T) {
		started := make(chan struct{}, 2)
		release := make(chan struct{})
		var once sync.Once
		svc := newTestFederationService()
		svc.recentReviewsFunc = func(_ context.Context, req *federationv1.RecentReviewsByUserRequest) (*federationv1.RecentReviewsByUserResponse, error) {
			started <- struct{}{}
			once.Do(func() {
				go func() {
					<-started
					<-started
					close(release)
				}()
			})
			select {
			case <-release:
			case <-time.After(2 * time.Second):
				return nil, connect.NewError(connect.CodeDeadlineExceeded, "calls did not run concurrently")
			}
			return &federationv1.RecentReviewsByUserResponse{Reviews: []*federationv1.Review{{Id: "recent-" + req.GetUserId()}}}, nil
		}
		h := buildGraphqlFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			a: userById(id: "42") { recentReviews { id } }
			b: userById(id: "43") { recentReviews { id } }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"a": {"recentReviews": [{"id": "recent-42"}]},
			"b": {"recentReviews": [{"id": "recent-43"}]}
		}`)
	})

	t.Run("per-parent abort panic is not wrapped", func(t *testing.T) {
		svc := newTestFederationService()
		svc.recentReviewsFunc = func(context.Context, *federationv1.RecentReviewsByUserRequest) (*federationv1.RecentReviewsByUserResponse, error) {
			panic(http.ErrAbortHandler)
		}
		h := buildGraphqlFederationHandler(t, svc, nil)
		query := `{ userById(id: "42") { recentReviews { id } } }`
		if recovered := callHandlerRecover(t, h, query); recovered != http.ErrAbortHandler {
			t.Fatalf("recovered = %v, want http.ErrAbortHandler", recovered)
		}
	})

	t.Run("per-parent panic propagates with stack", func(t *testing.T) {
		svc := newTestFederationService()
		svc.recentReviewsFunc = func(context.Context, *federationv1.RecentReviewsByUserRequest) (*federationv1.RecentReviewsByUserResponse, error) {
			panic("recent boom")
		}
		h := buildGraphqlFederationHandler(t, svc, nil)
		query := `{
			a: userById(id: "42") { recentReviews { id } }
			b: userById(id: "43") { recentReviews { id } }
		}`
		recovered := callHandlerRecover(t, h, query)
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "recent boom") || !strings.Contains(err.Error(), "goroutine") {
			t.Fatalf("recovered = %v, want panic with recent boom and stack", recovered)
		}
	})
}

func TestGraphqlIDKeyInIntegerProtoFieldsAutomaticLookup(t *testing.T) {
	t.Run("automatic lookup", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildGraphqlFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			a: accountById(id: "42") { id label }
			b: accountById(id: 43) { id label }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"a": {"id": "42", "label": "account-42"},
			"b": {"id": "43", "label": "account-43"}
		}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %+v, want none", resp.Errors)
		}

		resp = doGraphQL(t, h, `{ accountById(id: "abc") { id label } }`, nil, nil)
		assertJSONDataOnly(t, resp, `{"accountById": null}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "accountById" {
			t.Fatalf("path = %s, want accountById", got)
		}
		if resp.Errors[0].Extensions != nil {
			t.Fatalf("extensions = %v, want none", resp.Errors[0].Extensions)
		}
		if !strings.Contains(resp.Errors[0].Message, "cannot be parsed as a decimal") {
			t.Fatalf("message = %q, want ID decode error", resp.Errors[0].Message)
		}
	})
}

func TestAutomaticLookupKeyCodec(t *testing.T) {
	t.Run("Int64 key rejects invalid value", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildGraphqlFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{ ownerById(id: "abc") { id } }`, nil, nil)
		assertJSONDataOnly(t, resp, `{"ownerById": null}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "ownerById" {
			t.Fatalf("path = %s, want ownerById", got)
		}
		if resp.Errors[0].Extensions != nil {
			t.Fatalf("extensions = %v, want none", resp.Errors[0].Extensions)
		}
		if !strings.Contains(resp.Errors[0].Message, "64-bit signed integer") {
			t.Fatalf("message = %q, want Int64 decode error", resp.Errors[0].Message)
		}
	})

	t.Run("Int64 key normalizes number and string", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildGraphqlFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			a: ownerById(id: 7) { id label }
			b: ownerById(id: "7") { id label }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"a": {"id": "7", "label": "owner-7"},
			"b": {"id": "7", "label": "owner-7"}
		}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %+v, want none", resp.Errors)
		}
	})

	t.Run("ID key coerces integer to string", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildGraphqlFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			a: userById(id: 43) { id }
			b: userById(id: "43") { id }
		}`, nil, nil)
		assertJSONData(t, resp, `{"a": {"id": "43"}, "b": {"id": "43"}}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %+v, want none", resp.Errors)
		}
	})

	t.Run("automatic lookup reaches fields carried by multiple bindings", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildGraphqlFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			userById(id: "u1") {
				id
				reviews { id }
				featuredReview { id }
				recentReviews { id }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"userById": {
				"id": "u1",
				"reviews": [{"id": "r2"}, {"id": "r1"}],
				"featuredReview": {"id": "r2"},
				"recentReviews": [{"id": "recent-u1"}]
			}
		}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %+v, want none", resp.Errors)
		}
	})

	t.Run("String and Int keys preserve values", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildGraphqlFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			groupById(id: "g1") { id label }
			shelfById(id: 3) { id label }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"groupById": {"id": "g1", "label": "group-g1"},
			"shelfById": {"id": 3, "label": "shelf-3"}
		}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %+v, want none", resp.Errors)
		}
	})
}

func TestAutomaticLookupCustomScalarVariable(t *testing.T) {
	svc := newTestFederationService()
	h := buildGraphqlFederationHandler(t, svc, nil)
	for _, value := range []any{"7", 7} {
		resp := doGraphQL(t, h, `query($id: Int64!) {
			ownerById(id: $id) { id label }
		}`, map[string]any{"id": value}, nil)
		assertJSONData(t, resp, `{"ownerById": {"id": "7", "label": "owner-7"}}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("variable %v: errors = %+v, want none", value, resp.Errors)
		}
	}
}

func TestNonBatchRPCFieldPartialParentError(t *testing.T) {
	svc := newTestFederationService()
	svc.recentReviewsFunc = func(_ context.Context, req *federationv1.RecentReviewsByUserRequest) (*federationv1.RecentReviewsByUserResponse, error) {
		if req.GetUserId() == "42" {
			return nil, connect.NewError(connect.CodeInvalidArgument, "bad user 42")
		}
		return &federationv1.RecentReviewsByUserResponse{Reviews: []*federationv1.Review{{
			Id: "recent-" + req.GetUserId(),
		}}}, nil
	}
	h := buildGraphqlFederationHandler(t, svc, nil)
	resp := doGraphQL(t, h, `{
		a: userById(id: "42") { recentReviews { id } }
		b: userById(id: "43") { recentReviews { id } }
	}`, nil, nil)
	assertJSONDataOnly(t, resp, `{
		"a": {"recentReviews": null},
		"b": {"recentReviews": [{"id": "recent-43"}]}
	}`)
	if len(resp.Errors) != 1 {
		t.Fatalf("errors = %+v, want 1", resp.Errors)
	}
	if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "a.recentReviews" {
		t.Fatalf("path = %s", got)
	}
	if resp.Errors[0].Message != "bad user 42" || resp.Errors[0].Extensions["code"] != "INVALID_ARGUMENT" {
		t.Fatalf("error = %+v", resp.Errors[0])
	}
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if len(svc.recentReviewsCalls) != 2 {
		t.Fatalf("RecentReviewsByUser calls = %+v, want 2", svc.recentReviewsCalls)
	}
}

func TestNonBatchRPCFieldErrorsFollowParentOrder(t *testing.T) {
	svc := newTestFederationService()
	svc.recentReviewsFunc = func(_ context.Context, req *federationv1.RecentReviewsByUserRequest) (*federationv1.RecentReviewsByUserResponse, error) {
		return nil, connect.NewError(connect.CodeInvalidArgument, "bad user")
	}
	h := buildGraphqlFederationHandler(t, svc, nil)
	resp := doGraphQL(t, h, `{
		a: userById(id: "42") { recentReviews { id } }
		b: userById(id: "43") { recentReviews { id } }
	}`, nil, nil)
	assertJSONDataOnly(t, resp, `{
		"a": {"recentReviews": null},
		"b": {"recentReviews": null}
	}`)
	if len(resp.Errors) != 2 {
		t.Fatalf("errors = %+v, want 2", resp.Errors)
	}
	for i, want := range []string{"a.recentReviews", "b.recentReviews"} {
		if got := strings.Join(pathStrings(resp.Errors[i].Path), "."); got != want {
			t.Fatalf("error[%d] path = %s, want %s", i, got, want)
		}
	}
}

func TestLocalParentBatchFieldWithArgsAndUnsetKey(t *testing.T) {
	svc := newTestFederationService()
	h := buildGraphqlFederationHandler(t, svc, nil)
	resp := doGraphQL(t, h, `{
		userById(id: "u1") {
			reviews {
				id
				reviewsByRegion(limit: 1) { id }
			}
		}
	}`, nil, nil)
	assertJSONData(t, resp, `{"userById": {"reviews": [
		{"id": "r2", "reviewsByRegion": null},
		{"id": "r1", "reviewsByRegion": {"id": "r1"}}
	]}}`)
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if len(svc.regionCalls) != 1 {
		t.Fatalf("BatchGetReviewsByRegion calls = %+v, want 1", svc.regionCalls)
	}
	call := svc.regionCalls[0]
	if strings.Join(call.regions, ",") != "us" {
		t.Fatalf("regions = %v, want us", call.regions)
	}
	if call.limit == nil || *call.limit != 1 {
		t.Fatalf("limit = %v, want 1", call.limit)
	}
}

func buildCatalogArchiveHandler(t *testing.T, svc *testArchiveService, dialect string) http.Handler {
	t.Helper()
	server := connect.NewServer()
	catalogv1connect.RegisterArchiveServiceHandler(server, svc)
	sg := cataloggqlconnect.ArchiveServiceSubgraph
	if dialect == ir.FederationApollo2 {
		sg = catalogapollographqlconnect.ArchiveServiceSubgraph
	}
	h, err := graphqlconnect.NewHandler(server, sg, defaultOptions()...)
	if err != nil {
		t.Fatalf("NewHandler (%s): %v", dialect, err)
	}
	return h
}

func buildCatalogReferenceHandler(t *testing.T, svc *testReferenceService, dialect string) http.Handler {
	t.Helper()
	server := connect.NewServer()
	catalogv1connect.RegisterReferenceServiceHandler(server, svc)
	sg := cataloggqlconnect.ReferenceServiceSubgraph
	if dialect == ir.FederationApollo2 {
		sg = catalogapollographqlconnect.ReferenceServiceSubgraph
	}
	h, err := graphqlconnect.NewHandler(server, sg, defaultOptions()...)
	if err != nil {
		t.Fatalf("NewHandler (%s): %v", dialect, err)
	}
	return h
}

func TestDialectReferenceRPCBehaviorMatches(t *testing.T) {
	dialects := []string{ir.FederationGraphQL, ir.FederationApollo2}
	newArchive := func() *testArchiveService {
		return &testArchiveService{
			records: map[string]*catalogv1.ArchiveRecord{
				"a1": {Id: "a1", Title: "first"},
			},
		}
	}
	newReference := func() *testReferenceService {
		return &testReferenceService{
			authors: map[string]*catalogv1.Author{
				"a1": {Id: "a1", Name: "Ada"},
			},
		}
	}

	t.Run("internal lookup reference", func(t *testing.T) {
		t.Run("single reference", func(t *testing.T) {
			run := func(dialect string) (string, archiveCallSnapshot) {
				svc := newArchive()
				h := buildCatalogArchiveHandler(t, svc, dialect)
				resp := doGraphQL(t, h, `{ archiveFolder(id: "f1") { id record { id title } } }`, nil, nil)
				return string(resp.Body), svc.snapshotCalls()
			}
			graphqlBody, graphqlCalls := run(dialects[0])
			apollo2Body, apollo2Calls := run(dialects[1])
			if graphqlBody != apollo2Body {
				t.Fatalf("response differs between dialects:\ngraphql: %s\napollo2: %s", graphqlBody, apollo2Body)
			}
			if !reflect.DeepEqual(graphqlCalls, apollo2Calls) {
				t.Fatalf("calls differ: graphql=%+v apollo2=%+v", graphqlCalls, apollo2Calls)
			}
			if !reflect.DeepEqual(graphqlCalls.records, []string{"a1"}) {
				t.Fatalf("GetArchiveRecord calls = %v, want [a1]", graphqlCalls.records)
			}
		})

		t.Run("null parent skips reference RPC", func(t *testing.T) {
			run := func(dialect string) (string, archiveCallSnapshot) {
				svc := newArchive()
				svc.folders = map[string]*catalogv1.ArchiveFolder{
					"f1": {Id: "f1", RecordId: "a1", RequiredStatus: catalogv1.Status_STATUS_UNSPECIFIED, RequiredRecordId: "a1"},
				}
				h := buildCatalogArchiveHandler(t, svc, dialect)
				resp := doGraphQL(t, h, `{ archiveFolder(id: "f1") { requiredStatus record { id title } } }`, nil, nil)
				return string(resp.Body), svc.snapshotCalls()
			}
			graphqlBody, graphqlCalls := run(dialects[0])
			apollo2Body, apollo2Calls := run(dialects[1])
			if graphqlBody != apollo2Body {
				t.Fatalf("response differs between dialects:\ngraphql: %s\napollo2: %s", graphqlBody, apollo2Body)
			}
			if !reflect.DeepEqual(graphqlCalls, apollo2Calls) {
				t.Fatalf("calls differ: graphql=%+v apollo2=%+v", graphqlCalls, apollo2Calls)
			}
			if len(graphqlCalls.records) != 0 {
				t.Fatalf("GetArchiveRecord calls = %v, want none", graphqlCalls.records)
			}
		})

		t.Run("reference RPC runs concurrently with sibling RPC field", func(t *testing.T) {
			run := func(dialect string) (string, archiveCallSnapshot) {
				svc := newArchive()
				barrier := newTwoWayBarrier()
				svc.getArchiveRecordFunc = func(_ context.Context, req *catalogv1.GetArchiveRecordRequest) (*catalogv1.ArchiveRecordResponse, error) {
					if err := barrier.wait(); err != nil {
						return nil, connect.NewError(connect.CodeUnavailable, err.Error())
					}
					return &catalogv1.ArchiveRecordResponse{Record: svc.records[req.GetId()]}, nil
				}
				svc.listFolderNotesFunc = func(_ context.Context, req *catalogv1.ListFolderNotesRequest) (*catalogv1.ListFolderNotesResponse, error) {
					if err := barrier.wait(); err != nil {
						return nil, connect.NewError(connect.CodeUnavailable, err.Error())
					}
					return &catalogv1.ListFolderNotesResponse{Notes: []string{"note-" + req.GetFolderId()}}, nil
				}
				h := buildCatalogArchiveHandler(t, svc, dialect)
				resp := doGraphQL(t, h, `{ archiveFolder(id: "f1") { notes record { id title } } }`, nil, nil)
				return string(resp.Body), svc.snapshotCalls()
			}
			graphqlBody, graphqlCalls := run(dialects[0])
			apollo2Body, apollo2Calls := run(dialects[1])
			if graphqlBody != apollo2Body {
				t.Fatalf("response differs between dialects:\ngraphql: %s\napollo2: %s", graphqlBody, apollo2Body)
			}
			if !reflect.DeepEqual(graphqlCalls, apollo2Calls) {
				t.Fatalf("calls differ: graphql=%+v apollo2=%+v", graphqlCalls, apollo2Calls)
			}
			if len(graphqlCalls.records) != 1 || len(graphqlCalls.notes) != 1 {
				t.Fatalf("calls = %+v, want one reference and one sibling RPC", graphqlCalls)
			}
		})

		t.Run("failing sibling RPC and non-null reference match", func(t *testing.T) {
			run := func(dialect string) (string, archiveCallSnapshot) {
				svc := newArchive()
				svc.getArchiveRecordFunc = func(context.Context, *catalogv1.GetArchiveRecordRequest) (*catalogv1.ArchiveRecordResponse, error) {
					return nil, connect.NewError(connect.CodeUnavailable, "record down")
				}
				svc.listFolderNotesFunc = func(context.Context, *catalogv1.ListFolderNotesRequest) (*catalogv1.ListFolderNotesResponse, error) {
					return nil, connect.NewError(connect.CodeUnavailable, "notes down")
				}
				h := buildCatalogArchiveHandler(t, svc, dialect)
				resp := doGraphQL(t, h, `{ archiveFolder(id: "f1") { notes requiredRecord { id } } }`, nil, nil)
				return string(resp.Body), svc.snapshotCalls()
			}
			graphqlBody, graphqlCalls := run(dialects[0])
			apollo2Body, apollo2Calls := run(dialects[1])
			if graphqlBody != apollo2Body {
				t.Fatalf("response differs between dialects:\ngraphql: %s\napollo2: %s", graphqlBody, apollo2Body)
			}
			if !reflect.DeepEqual(graphqlCalls, apollo2Calls) {
				t.Fatalf("calls differ: graphql=%+v apollo2=%+v", graphqlCalls, apollo2Calls)
			}
			if len(graphqlCalls.records) != 1 || len(graphqlCalls.notes) != 1 {
				t.Fatalf("calls = %+v, want both failing RPCs called", graphqlCalls)
			}
		})
	})

	t.Run("public lookup reference", func(t *testing.T) {
		t.Run("single reference", func(t *testing.T) {
			run := func(dialect string) (string, referenceCallSnapshot) {
				svc := newReference()
				h := buildCatalogReferenceHandler(t, svc, dialect)
				resp := doGraphQL(t, h, `{ note(id: "n1") { id author { id name } } }`, nil, nil)
				return string(resp.Body), svc.snapshotCalls()
			}
			graphqlBody, graphqlCalls := run(dialects[0])
			apollo2Body, apollo2Calls := run(dialects[1])
			if graphqlBody != apollo2Body {
				t.Fatalf("response differs between dialects:\ngraphql: %s\napollo2: %s", graphqlBody, apollo2Body)
			}
			if !reflect.DeepEqual(graphqlCalls, apollo2Calls) {
				t.Fatalf("calls differ: graphql=%+v apollo2=%+v", graphqlCalls, apollo2Calls)
			}
			if !reflect.DeepEqual(graphqlCalls.authors, []string{"a1"}) {
				t.Fatalf("GetAuthor calls = %v, want [a1]", graphqlCalls.authors)
			}
		})

		t.Run("null parent skips reference RPC", func(t *testing.T) {
			run := func(dialect string) (string, referenceCallSnapshot) {
				svc := newReference()
				svc.notes = map[string]*catalogv1.Note{
					"n1": {
						Id:               "n1",
						Body:             "body",
						GhostId:          "g1",
						AuthorId:         "a1",
						RequiredStatus:   catalogv1.Status_STATUS_UNSPECIFIED,
						RequiredAuthorId: "a1",
					},
				}
				h := buildCatalogReferenceHandler(t, svc, dialect)
				resp := doGraphQL(t, h, `{ note(id: "n1") { requiredStatus author { id name } } }`, nil, nil)
				return string(resp.Body), svc.snapshotCalls()
			}
			graphqlBody, graphqlCalls := run(dialects[0])
			apollo2Body, apollo2Calls := run(dialects[1])
			if graphqlBody != apollo2Body {
				t.Fatalf("response differs between dialects:\ngraphql: %s\napollo2: %s", graphqlBody, apollo2Body)
			}
			if !reflect.DeepEqual(graphqlCalls, apollo2Calls) {
				t.Fatalf("calls differ: graphql=%+v apollo2=%+v", graphqlCalls, apollo2Calls)
			}
			if len(graphqlCalls.authors) != 0 {
				t.Fatalf("GetAuthor calls = %v, want none", graphqlCalls.authors)
			}
		})

		t.Run("reference RPC runs concurrently with sibling RPC field", func(t *testing.T) {
			run := func(dialect string) (string, referenceCallSnapshot) {
				svc := newReference()
				barrier := newTwoWayBarrier()
				svc.getAuthorFunc = func(_ context.Context, req *catalogv1.GetAuthorRequest) (*catalogv1.GetAuthorResponse, error) {
					if err := barrier.wait(); err != nil {
						return nil, connect.NewError(connect.CodeUnavailable, err.Error())
					}
					return &catalogv1.GetAuthorResponse{Author: svc.authors[req.GetId()]}, nil
				}
				svc.listNoteTagsFunc = func(_ context.Context, req *catalogv1.ListNoteTagsRequest) (*catalogv1.ListNoteTagsResponse, error) {
					if err := barrier.wait(); err != nil {
						return nil, connect.NewError(connect.CodeUnavailable, err.Error())
					}
					return &catalogv1.ListNoteTagsResponse{Tags: []string{"tag-" + req.GetNoteId()}}, nil
				}
				h := buildCatalogReferenceHandler(t, svc, dialect)
				resp := doGraphQL(t, h, `{ note(id: "n1") { tags author { id name } } }`, nil, nil)
				return string(resp.Body), svc.snapshotCalls()
			}
			graphqlBody, graphqlCalls := run(dialects[0])
			apollo2Body, apollo2Calls := run(dialects[1])
			if graphqlBody != apollo2Body {
				t.Fatalf("response differs between dialects:\ngraphql: %s\napollo2: %s", graphqlBody, apollo2Body)
			}
			if !reflect.DeepEqual(graphqlCalls, apollo2Calls) {
				t.Fatalf("calls differ: graphql=%+v apollo2=%+v", graphqlCalls, apollo2Calls)
			}
			if len(graphqlCalls.authors) != 1 || len(graphqlCalls.tags) != 1 {
				t.Fatalf("calls = %+v, want one reference and one sibling RPC", graphqlCalls)
			}
		})

		t.Run("failing sibling RPC and non-null reference match", func(t *testing.T) {
			run := func(dialect string) (string, referenceCallSnapshot) {
				svc := newReference()
				svc.getAuthorFunc = func(context.Context, *catalogv1.GetAuthorRequest) (*catalogv1.GetAuthorResponse, error) {
					return nil, connect.NewError(connect.CodeUnavailable, "author down")
				}
				svc.listNoteTagsFunc = func(context.Context, *catalogv1.ListNoteTagsRequest) (*catalogv1.ListNoteTagsResponse, error) {
					return nil, connect.NewError(connect.CodeUnavailable, "tags down")
				}
				h := buildCatalogReferenceHandler(t, svc, dialect)
				resp := doGraphQL(t, h, `{ note(id: "n1") { tags requiredAuthor { id name } } }`, nil, nil)
				return string(resp.Body), svc.snapshotCalls()
			}
			graphqlBody, graphqlCalls := run(dialects[0])
			apollo2Body, apollo2Calls := run(dialects[1])
			if graphqlBody != apollo2Body {
				t.Fatalf("response differs between dialects:\ngraphql: %s\napollo2: %s", graphqlBody, apollo2Body)
			}
			if !reflect.DeepEqual(graphqlCalls, apollo2Calls) {
				t.Fatalf("calls differ: graphql=%+v apollo2=%+v", graphqlCalls, apollo2Calls)
			}
			if len(graphqlCalls.authors) != 1 || len(graphqlCalls.tags) != 1 {
				t.Fatalf("calls = %+v, want both failing RPCs called", graphqlCalls)
			}
		})
	})
}

type federationCallSnapshot struct {
	batchProducts [][]int32
}

func (s *testFederationService) snapshotBatchProductCalls() federationCallSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	calls := make([][]int32, len(s.batchProductsCalls))
	for i, call := range s.batchProductsCalls {
		calls[i] = append([]int32(nil), call...)
	}
	sort.Slice(calls, func(i, j int) bool {
		return fmt.Sprint(calls[i]) < fmt.Sprint(calls[j])
	})
	return federationCallSnapshot{batchProducts: calls}
}

func buildDialectFederationHandler(t *testing.T, svc *testFederationService, dialect string) http.Handler {
	t.Helper()
	if dialect == ir.FederationApollo2 {
		return buildApollo2FederationHandler(t, svc, nil)
	}
	return buildGraphqlFederationHandler(t, svc, nil)
}

func TestDialectBatchLookupReferenceMatches(t *testing.T) {
	dialects := []string{ir.FederationGraphQL, ir.FederationApollo2}
	const query = `{ team(id: "t1") { members { product { id name } } } }`
	members := func(productIDs ...int32) func(context.Context, *federationv1.GetTeamRequest) (*federationv1.GetTeamResponse, error) {
		return func(context.Context, *federationv1.GetTeamRequest) (*federationv1.GetTeamResponse, error) {
			team := &federationv1.Team{Id: "t1"}
			for i, id := range productIDs {
				team.Members = append(team.Members, &federationv1.Member{
					Id:        fmt.Sprintf("m%d", i+1),
					ProductId: id,
				})
			}
			return &federationv1.GetTeamResponse{Team: team}, nil
		}
	}
	scenarios := []struct {
		name  string
		setup func(*testFederationService)
	}{
		{
			name:  "batched references deduplicate keys",
			setup: func(s *testFederationService) { s.getTeamFunc = members(1, 2, 1) },
		},
		{
			name:  "split references by max batch size",
			setup: func(s *testFederationService) { s.getTeamFunc = members(1, 2, 3, 4) },
		},
		{
			name:  "missing key returns null",
			setup: func(s *testFederationService) { s.getTeamFunc = members(999, 1) },
		},
		{
			name: "batch RPC error marks every parent",
			setup: func(s *testFederationService) {
				s.getTeamFunc = members(1, 2)
				s.batchProductsFunc = func([]int32) ([]*federationv1.Product, error) {
					return nil, connect.NewError(connect.CodeUnavailable, "products down")
				}
			},
		},
	}
	for _, tc := range scenarios {
		t.Run(tc.name, func(t *testing.T) {
			run := func(dialect string) (string, federationCallSnapshot) {
				svc := newTestFederationService()
				tc.setup(svc)
				h := buildDialectFederationHandler(t, svc, dialect)
				resp := doGraphQL(t, h, query, nil, nil)
				return string(resp.Body), svc.snapshotBatchProductCalls()
			}
			graphqlBody, graphqlCalls := run(dialects[0])
			apollo2Body, apollo2Calls := run(dialects[1])
			if graphqlBody != apollo2Body {
				t.Fatalf("response differs between dialects:\ngraphql: %s\napollo2: %s", graphqlBody, apollo2Body)
			}
			if !reflect.DeepEqual(graphqlCalls, apollo2Calls) {
				t.Fatalf("calls differ: graphql=%+v apollo2=%+v", graphqlCalls, apollo2Calls)
			}
			if len(graphqlCalls.batchProducts) == 0 {
				t.Fatal("expected BatchGetProducts calls")
			}
		})
	}
}
