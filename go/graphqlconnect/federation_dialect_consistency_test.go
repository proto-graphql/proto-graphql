package graphqlconnect_test

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"testing"

	"connectrpc.com/connect/v2"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	catalogv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/catalog/v1"
	catalogv1connect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/catalog/v1/catalogv1connect"
	cataloggraphqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/catalog/v1/catalogv1graphqlconnect"
	federationv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1"
	catalogapollographqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/genapollo2/catalog/v1/catalogv1graphqlconnect"
)

func buildCatalogArchiveHandler(t *testing.T, svc *testArchiveService, dialect string) http.Handler {
	t.Helper()
	server := connect.NewServer()
	catalogv1connect.RegisterArchiveServiceHandler(server, svc)
	sg := cataloggraphqlconnect.ArchiveServiceSubgraph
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
	sg := cataloggraphqlconnect.ReferenceServiceSubgraph
	if dialect == ir.FederationApollo2 {
		sg = catalogapollographqlconnect.ReferenceServiceSubgraph
	}
	h, err := graphqlconnect.NewHandler(server, sg, defaultOptions()...)
	if err != nil {
		t.Fatalf("NewHandler (%s): %v", dialect, err)
	}
	return h
}

type archiveCallSnapshot struct {
	records []string
	folders []string
	notes   []string
}

func (s *testArchiveService) snapshotCalls() archiveCallSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	copySorted := func(in []string) []string {
		out := append([]string(nil), in...)
		sort.Strings(out)
		return out
	}
	return archiveCallSnapshot{
		records: copySorted(s.calls),
		folders: copySorted(s.folderCalls),
		notes:   copySorted(s.folderNotesCalls),
	}
}

type referenceCallSnapshot struct {
	notes   []string
	authors []string
	tags    []string
}

func (s *testReferenceService) snapshotCalls() referenceCallSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	copySorted := func(in []string) []string {
		out := append([]string(nil), in...)
		sort.Strings(out)
		return out
	}
	return referenceCallSnapshot{
		notes:   copySorted(s.noteCalls),
		authors: copySorted(s.calls),
		tags:    copySorted(s.tagCalls),
	}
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
	return buildFederationHandler(t, svc, nil)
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
