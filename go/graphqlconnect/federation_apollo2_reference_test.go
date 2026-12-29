package graphqlconnect_test

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"testing"

	"connectrpc.com/connect/v2"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	catalogv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/catalog/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/catalog/v1/catalogv1connect"
	cataloggraphqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/catalog/v1/catalogv1graphqlconnect"
)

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

func newArchiveGraphQLHandler(t *testing.T, svc *testArchiveService) (server *connect.Server, handler http.Handler) {
	t.Helper()
	server = connect.NewServer()
	catalogv1connect.RegisterArchiveServiceHandler(server, svc)
	h, err := graphqlconnect.NewHandler(server, cataloggraphqlconnect.ArchiveServiceSubgraph, defaultOptions()...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	return server, h
}

func newReferenceGraphQLHandler(t *testing.T, svc *testReferenceService) (server *connect.Server, handler http.Handler) {
	t.Helper()
	server = connect.NewServer()
	catalogv1connect.RegisterReferenceServiceHandler(server, svc)
	h, err := graphqlconnect.NewHandler(server, cataloggraphqlconnect.ReferenceServiceSubgraph, defaultOptions()...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	return server, h
}

func TestApollo2ReferenceRPCBehavior(t *testing.T) {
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
			svc := newArchive()
			_, h := newArchiveGraphQLHandler(t, svc)
			resp := doGraphQL(t, h, `{ archiveFolder(id: "f1") { id record { id title } } }`, nil, nil)
			assertJSONDataOnly(t, resp, `{"archiveFolder": {"id": "f1", "record": {"id": "a1", "title": "first"}}}`)
			assertNoErrors(t, resp)
			if got, want := fmt.Sprintf("%+v", svc.snapshotCalls()), "{records:[a1] folders:[f1] notes:[]}"; got != want {
				t.Fatalf("calls = %s, want %s", got, want)
			}
		})

		t.Run("null parent skips reference RPC", func(t *testing.T) {
			svc := newArchive()
			svc.folders = map[string]*catalogv1.ArchiveFolder{
				"f1": {Id: "f1", RecordId: "a1", RequiredStatus: catalogv1.Status_STATUS_UNSPECIFIED, RequiredRecordId: "a1"},
			}
			_, h := newArchiveGraphQLHandler(t, svc)
			resp := doGraphQL(t, h, `{ archiveFolder(id: "f1") { requiredStatus record { id title } } }`, nil, nil)
			assertJSONDataOnly(t, resp, `null`)
			if len(resp.Errors) != 1 {
				t.Fatalf("errors = %+v, want 1", resp.Errors)
			}
			if got, want := resp.Errors[0].Message, "archiveFolder.requiredStatus: enum Status has unspecified value number 0 in a non-null position"; got != want {
				t.Fatalf("error message = %q, want %q", got, want)
			}
			if got, want := fmt.Sprint(pathStrings(resp.Errors[0].Path)), "[archiveFolder requiredStatus]"; got != want {
				t.Fatalf("error path = %s, want %s", got, want)
			}
			if got, want := fmt.Sprintf("%+v", svc.snapshotCalls()), "{records:[] folders:[f1] notes:[]}"; got != want {
				t.Fatalf("calls = %s, want %s", got, want)
			}
		})

		t.Run("reference RPC runs concurrently with sibling RPC field", func(t *testing.T) {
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
			_, h := newArchiveGraphQLHandler(t, svc)
			resp := doGraphQL(t, h, `{ archiveFolder(id: "f1") { notes record { id title } } }`, nil, nil)
			assertJSONDataOnly(t, resp, `{"archiveFolder": {"notes": ["note-f1"], "record": {"id": "a1", "title": "first"}}}`)
			assertNoErrors(t, resp)
			if got, want := fmt.Sprintf("%+v", svc.snapshotCalls()), "{records:[a1] folders:[f1] notes:[f1]}"; got != want {
				t.Fatalf("calls = %s, want %s", got, want)
			}
		})

		t.Run("failing sibling RPC and non-null reference", func(t *testing.T) {
			svc := newArchive()
			svc.getArchiveRecordFunc = func(context.Context, *catalogv1.GetArchiveRecordRequest) (*catalogv1.ArchiveRecordResponse, error) {
				return nil, connect.NewError(connect.CodeUnavailable, "record down")
			}
			svc.listFolderNotesFunc = func(context.Context, *catalogv1.ListFolderNotesRequest) (*catalogv1.ListFolderNotesResponse, error) {
				return nil, connect.NewError(connect.CodeUnavailable, "notes down")
			}
			_, h := newArchiveGraphQLHandler(t, svc)
			resp := doGraphQL(t, h, `{ archiveFolder(id: "f1") { notes requiredRecord { id } } }`, nil, nil)
			assertJSONDataOnly(t, resp, `null`)
			if len(resp.Errors) != 1 {
				t.Fatalf("errors = %+v, want 1", resp.Errors)
			}
			if got, want := resp.Errors[0].Message, "notes down"; got != want {
				t.Fatalf("error message = %q, want %q", got, want)
			}
			if got, want := fmt.Sprint(pathStrings(resp.Errors[0].Path)), "[archiveFolder notes]"; got != want {
				t.Fatalf("error path = %s, want %s", got, want)
			}
			if got := resp.Errors[0].Extensions["code"]; got != "UNAVAILABLE" {
				t.Fatalf("error code = %v, want UNAVAILABLE", got)
			}
			if got, want := fmt.Sprintf("%+v", svc.snapshotCalls()), "{records:[a1] folders:[f1] notes:[f1]}"; got != want {
				t.Fatalf("calls = %s, want %s", got, want)
			}
		})
	})

	t.Run("public lookup reference", func(t *testing.T) {
		t.Run("single reference", func(t *testing.T) {
			svc := newReference()
			_, h := newReferenceGraphQLHandler(t, svc)
			resp := doGraphQL(t, h, `{ note(id: "n1") { id author { id name } } }`, nil, nil)
			assertJSONDataOnly(t, resp, `{"note": {"id": "n1", "author": {"id": "a1", "name": "Ada"}}}`)
			assertNoErrors(t, resp)
			if got, want := fmt.Sprintf("%+v", svc.snapshotCalls()), "{notes:[n1] authors:[a1] tags:[]}"; got != want {
				t.Fatalf("calls = %s, want %s", got, want)
			}
		})

		t.Run("null parent skips reference RPC", func(t *testing.T) {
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
			_, h := newReferenceGraphQLHandler(t, svc)
			resp := doGraphQL(t, h, `{ note(id: "n1") { requiredStatus author { id name } } }`, nil, nil)
			assertJSONDataOnly(t, resp, `null`)
			if len(resp.Errors) != 1 {
				t.Fatalf("errors = %+v, want 1", resp.Errors)
			}
			if got, want := resp.Errors[0].Message, "note.requiredStatus: enum Status has unspecified value number 0 in a non-null position"; got != want {
				t.Fatalf("error message = %q, want %q", got, want)
			}
			if got, want := fmt.Sprint(pathStrings(resp.Errors[0].Path)), "[note requiredStatus]"; got != want {
				t.Fatalf("error path = %s, want %s", got, want)
			}
			if got, want := fmt.Sprintf("%+v", svc.snapshotCalls()), "{notes:[n1] authors:[] tags:[]}"; got != want {
				t.Fatalf("calls = %s, want %s", got, want)
			}
		})

		t.Run("reference RPC runs concurrently with sibling RPC field", func(t *testing.T) {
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
			_, h := newReferenceGraphQLHandler(t, svc)
			resp := doGraphQL(t, h, `{ note(id: "n1") { tags author { id name } } }`, nil, nil)
			assertJSONDataOnly(t, resp, `{"note": {"tags": ["tag-n1"], "author": {"id": "a1", "name": "Ada"}}}`)
			assertNoErrors(t, resp)
			if got, want := fmt.Sprintf("%+v", svc.snapshotCalls()), "{notes:[n1] authors:[a1] tags:[n1]}"; got != want {
				t.Fatalf("calls = %s, want %s", got, want)
			}
		})

		t.Run("failing sibling RPC and non-null reference", func(t *testing.T) {
			svc := newReference()
			svc.getAuthorFunc = func(context.Context, *catalogv1.GetAuthorRequest) (*catalogv1.GetAuthorResponse, error) {
				return nil, connect.NewError(connect.CodeUnavailable, "author down")
			}
			svc.listNoteTagsFunc = func(context.Context, *catalogv1.ListNoteTagsRequest) (*catalogv1.ListNoteTagsResponse, error) {
				return nil, connect.NewError(connect.CodeUnavailable, "tags down")
			}
			_, h := newReferenceGraphQLHandler(t, svc)
			resp := doGraphQL(t, h, `{ note(id: "n1") { tags requiredAuthor { id name } } }`, nil, nil)
			assertJSONDataOnly(t, resp, `null`)
			if len(resp.Errors) != 1 {
				t.Fatalf("errors = %+v, want 1", resp.Errors)
			}
			if got, want := resp.Errors[0].Message, "tags down"; got != want {
				t.Fatalf("error message = %q, want %q", got, want)
			}
			if got, want := fmt.Sprint(pathStrings(resp.Errors[0].Path)), "[note tags]"; got != want {
				t.Fatalf("error path = %s, want %s", got, want)
			}
			if got := resp.Errors[0].Extensions["code"]; got != "UNAVAILABLE" {
				t.Fatalf("error code = %v, want UNAVAILABLE", got)
			}
			if got, want := fmt.Sprintf("%+v", svc.snapshotCalls()), "{notes:[n1] authors:[a1] tags:[n1]}"; got != want {
				t.Fatalf("calls = %s, want %s", got, want)
			}
		})
	})
}
