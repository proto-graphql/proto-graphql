package graphqlconnect_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	itemsv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1"
	legacyv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/legacy/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/legacy/v1/legacyv1connect"
	legacyv1graphqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/legacy/v1/legacyv1graphqlconnect"
)

func TestRPCErrorScrubbing(t *testing.T) {
	cases := []struct {
		name     string
		hook     func(context.Context) error
		wantCode string
		wantMsg  string
		leak     string
	}{
		{
			name: "remote error",
			hook: func(context.Context) error {
				return connect.NewError(connect.CodeNotFound, "remote secret").WithRemote()
			},
			wantCode: "INTERNAL",
			wantMsg:  "internal",
			leak:     "remote secret",
		},
		{
			name: "wrapped local connect error",
			hook: func(context.Context) error {
				return fmt.Errorf("outer: %w", connect.NewError(connect.CodeNotFound, "wrapped message"))
			},
			wantCode: "NOT_FOUND",
			wantMsg:  "wrapped message",
		},
		{
			name:     "context canceled",
			hook:     func(context.Context) error { return context.Canceled },
			wantCode: "CANCELED",
			wantMsg:  "canceled",
		},
		{
			name:     "context deadline exceeded",
			hook:     func(context.Context) error { return context.DeadlineExceeded },
			wantCode: "DEADLINE_EXCEEDED",
			wantMsg:  "deadline_exceeded",
		},
		{
			name:     "os deadline exceeded",
			hook:     func(context.Context) error { return os.ErrDeadlineExceeded },
			wantCode: "DEADLINE_EXCEEDED",
			wantMsg:  "deadline_exceeded",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &testService{
				getItem: func(ctx context.Context, _ *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
					return nil, tc.hook(ctx)
				},
			}
			h := buildHandler(t, svc, nil, nil)
			resp := doGraphQL(t, h, `{ item(id: "x") { id } }`, nil, nil)
			assertJSONDataOnly(t, resp, `{"item": null}`)
			if len(resp.Errors) != 1 {
				t.Fatalf("errors = %+v, want 1", resp.Errors)
			}
			e := resp.Errors[0]
			if e.Message != tc.wantMsg {
				t.Fatalf("message = %q, want %q", e.Message, tc.wantMsg)
			}
			if e.Extensions["code"] != tc.wantCode {
				t.Fatalf("extensions = %v, want code %s", e.Extensions, tc.wantCode)
			}
			if tc.leak != "" && strings.Contains(string(resp.Body), tc.leak) {
				t.Fatalf("body leaked %q: %s", tc.leak, resp.Body)
			}
		})
	}
}

func TestRPCErrorRemoteWithFinishedContext(t *testing.T) {
	t.Run("canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		svc := &testService{
			getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				cancel()
				return nil, connect.NewError(connect.CodeNotFound, "remote canceled secret").WithRemote()
			},
		}
		h := buildHandler(t, svc, nil, nil)
		req := httptest.NewRequest(http.MethodPost, "/graphql", strings.NewReader(`{"query":"{ item(id: \"x\") { id } }"}`))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(ctx)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		resp := parseHTTPResponse(t, rec)
		assertJSONDataOnly(t, resp, `{"item": null}`)
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions["code"] != "CANCELED" || resp.Errors[0].Message != "canceled" {
			t.Fatalf("errors = %+v", resp.Errors)
		}
		if strings.Contains(string(resp.Body), "secret") {
			t.Fatalf("body leaked remote message: %s", resp.Body)
		}
	})

	t.Run("deadline exceeded", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		svc := &testService{
			getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				return nil, connect.NewError(connect.CodeNotFound, "remote deadline secret").WithRemote()
			},
		}
		h := buildHandler(t, svc, nil, nil)
		req := httptest.NewRequest(http.MethodPost, "/graphql", strings.NewReader(`{"query":"{ item(id: \"x\") { id } }"}`))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(ctx)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		resp := parseHTTPResponse(t, rec)
		assertJSONDataOnly(t, resp, `{"item": null}`)
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions["code"] != "DEADLINE_EXCEEDED" || resp.Errors[0].Message != "deadline_exceeded" {
			t.Fatalf("errors = %+v", resp.Errors)
		}
		if strings.Contains(string(resp.Body), "secret") {
			t.Fatalf("body leaked remote message: %s", resp.Body)
		}
	})
}

func parseHTTPResponse(t *testing.T, rec *httptest.ResponseRecorder) *gqlHTTPResponse {
	t.Helper()
	resp := &gqlHTTPResponse{Status: rec.Code, Header: rec.Header().Clone(), Body: rec.Body.Bytes()}
	dec := json.NewDecoder(bytes.NewReader(resp.Body))
	dec.UseNumber()
	var parsed struct {
		Data   json.RawMessage `json:"data"`
		Errors []gqlError      `json:"errors"`
	}
	if err := dec.Decode(&parsed); err == nil {
		resp.Errors = parsed.Errors
		if parsed.Data != nil {
			resp.HasData = true
			d := json.NewDecoder(bytes.NewReader(parsed.Data))
			d.UseNumber()
			var data any
			if err := d.Decode(&data); err == nil {
				resp.Data = data
			}
		}
	}
	return resp
}

func TestSendTwiceReturnsError(t *testing.T) {
	md := legacyv1.File_legacy_v1_legacy_proto.Services().ByName("ItemService").Methods().ByName("GetItem")
	server := connect.NewServer()
	server.Register(connect.Method{
		Spec: connect.Spec{
			Procedure:  legacyv1connect.ItemServiceGetItemProcedure,
			Schema:     md,
			StreamType: connect.StreamTypeUnary,
		},
		Handler: func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			var r legacyv1.GetItemRequest
			if err := stream.Receive(&r); err != nil {
				return err
			}
			if err := stream.Send(&legacyv1.GetItemResponse{Item: &legacyv1.Item{Id: 1}}); err != nil {
				return err
			}
			if err := stream.Send(&legacyv1.GetItemResponse{Item: &legacyv1.Item{Id: 2}}); err == nil {
				return connect.NewError(connect.CodeInternal, "second Send succeeded")
			}
			return nil
		},
	})
	h, err := graphqlconnect.NewHandler(server, legacyv1graphqlconnect.ItemServiceSubgraph)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	resp := doGraphQL(t, h, `{ item(id: "x") { id } }`, nil, nil)
	assertJSONData(t, resp, `{"item": {"id": "1"}}`)
}
