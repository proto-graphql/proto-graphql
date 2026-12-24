package graphqlconnect_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	"github.com/proto-graphql/proto-graphql/go/internal/sdl"
	itemsv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1/itemsv1connect"
	itemsv1graphqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1/itemsv1graphqlconnect"
	legacyv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/legacy/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/legacy/v1/legacyv1connect"
	legacyv1graphqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/legacy/v1/legacyv1graphqlconnect"
)

func TestGraphQLFeatures(t *testing.T) {
	svc := &testService{
		getItem: func(_ context.Context, req *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
			return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: req.GetId(), S: "str", I32: 3}}, nil
		},
	}
	h := buildHandler(t, svc, nil, nil)

	t.Run("alias and fragment and typename", func(t *testing.T) {
		resp := doGraphQL(t, h, `
			fragment Core on Item { id s }
			query {
				renamed: item(id: "a") {
					...Core
					... on Item { i32 __typename }
				}
			}`, nil, nil)
		assertJSONData(t, resp, `{"renamed": {"id": "a", "s": "str", "i32": 3, "__typename": "Item"}}`)
	})

	t.Run("skip and include with variables", func(t *testing.T) {
		query := `query($skip: Boolean!, $inc: Boolean!) {
			item(id: "a") {
				id
				s @skip(if: $skip)
				i32 @include(if: $inc)
			}
		}`
		resp := doGraphQL(t, h, query, map[string]any{"skip": true, "inc": false}, nil)
		assertJSONData(t, resp, `{"item": {"id": "a"}}`)

		resp = doGraphQL(t, h, query, map[string]any{"skip": false, "inc": true}, nil)
		assertJSONData(t, resp, `{"item": {"id": "a", "s": "str", "i32": 3}}`)
	})

	t.Run("skip on fragment spread", func(t *testing.T) {
		resp := doGraphQL(t, h, `query($skip: Boolean!) {
			item(id: "a") { id ...F @skip(if: $skip) }
		}
		fragment F on Item { s }`, map[string]any{"skip": true}, nil)
		assertJSONData(t, resp, `{"item": {"id": "a"}}`)
	})

	t.Run("variables and defaults", func(t *testing.T) {
		resp := doGraphQL(t, h, `query($id: ID = "default-id") {
			item(id: $id) { id }
		}`, nil, nil)
		assertJSONData(t, resp, `{"item": {"id": "default-id"}}`)

		resp = doGraphQL(t, h, `query($id: ID!) { item(id: $id) { id } }`, map[string]any{"id": "var-id"}, nil)
		assertJSONData(t, resp, `{"item": {"id": "var-id"}}`)
	})

	t.Run("duplicate field selection merges and runs once", func(t *testing.T) {
		before := svc.getItemCallCount
		resp := doGraphQL(t, h, `{ item(id: "a") { id } item(id: "a") { s } }`, nil, nil)
		assertJSONData(t, resp, `{"item": {"id": "a", "s": "str"}}`)
		if got := svc.getItemCallCount - before; got != 1 {
			t.Fatalf("RPC call count = %d, want 1", got)
		}
	})

	t.Run("response field order and root field order", func(t *testing.T) {
		resp := doGraphQL(t, h, `{ z: item(id: "a") { z: id a: s m: i32 } ping }`, nil, nil)
		assertNoErrors(t, resp)
		want := `{"data":{"z":{"z":"a","a":"str","m":3},"ping":true}}`
		if string(resp.Body) != want {
			t.Fatalf("body = %s, want %s", resp.Body, want)
		}
	})

	t.Run("root typename", func(t *testing.T) {
		resp := doGraphQL(t, h, `{ __typename }`, nil, nil)
		assertJSONData(t, resp, `{"__typename": "Query"}`)
	})
}

func TestOperationSelection(t *testing.T) {
	svc := &testService{}
	h := buildHandler(t, svc, nil, nil)
	doc := `query A { ping } query B { featuredItem { id } }`

	resp := doGraphQLNamed(t, h, doc, "B", nil)
	assertJSONData(t, resp, `{"featuredItem": {"id": "featured"}}`)

	resp = doGraphQLNamed(t, h, doc, "A", nil)
	assertJSONData(t, resp, `{"ping": true}`)

	resp = doGraphQL(t, h, doc, nil, nil)
	if resp.Status != http.StatusOK || resp.HasData || len(resp.Errors) != 1 {
		t.Fatalf("without operationName: status=%d data=%v errors=%+v", resp.Status, resp.HasData, resp.Errors)
	}

	resp = doGraphQLNamed(t, h, doc, "Missing", nil)
	if resp.Status != http.StatusOK || resp.HasData || len(resp.Errors) != 1 {
		t.Fatalf("unknown operationName: status=%d data=%v errors=%+v", resp.Status, resp.HasData, resp.Errors)
	}
}

func TestServiceSDLMatchesPrint(t *testing.T) {
	svc := &testService{}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `{ _service { sdl } }`, nil, nil)
	assertNoErrors(t, resp)
	data := resp.Data.(map[string]any)
	service := data["_service"].(map[string]any)
	got := service["sdl"].(string)

	source, err := os.ReadFile("../internal/testproto/gen/items/v1/itemsv1graphqlconnect/items.graphqlconnect.go")
	if err != nil {
		t.Fatalf("read generated subgraph: %v", err)
	}
	m := regexp.MustCompile("(?s)`(\\{.*\\})`").FindSubmatch(source)
	if m == nil {
		t.Fatal("definition not found in generated subgraph")
	}
	irDoc, err := ir.Decode(string(m[1]))
	if err != nil {
		t.Fatalf("decode generated IR: %v", err)
	}
	want := sdl.Print(irDoc)
	if got != want {
		t.Fatalf("_service.sdl differs from sdl.Print:\ngot:  %q\nwant: %q", got, want)
	}
}

func TestEmptyQuerySubgraphStillHasServiceField(t *testing.T) {
	server := connect.NewServer()
	sg := graphqlconnect.NewSubgraph(fmt.Sprintf(`{"version": %d}`, ir.Version))
	h, err := graphqlconnect.NewHandler(server, sg)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	resp := doGraphQL(t, h, `{ _service { sdl } }`, nil, nil)
	assertNoErrors(t, resp)
	data := resp.Data.(map[string]any)
	got := data["_service"].(map[string]any)["sdl"].(string)
	want := sdl.Print(&ir.Subgraph{Version: ir.Version})
	if got != want {
		t.Fatalf("_service.sdl = %q, want %q", got, want)
	}
}

func TestQueryRootFieldsRunConcurrently(t *testing.T) {
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var once sync.Once
	barrier := func() error {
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
			return nil
		case <-time.After(2 * time.Second):
			return errors.New("fields did not run concurrently")
		}
	}
	svc := &testService{
		waitA: func(context.Context, *emptypb.Empty) (*emptypb.Empty, error) {
			if err := barrier(); err != nil {
				return nil, err
			}
			return &emptypb.Empty{}, nil
		},
		waitB: func(context.Context, *emptypb.Empty) (*emptypb.Empty, error) {
			if err := barrier(); err != nil {
				return nil, err
			}
			return &emptypb.Empty{}, nil
		},
	}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `{ waitA waitB }`, nil, nil)
	assertJSONData(t, resp, `{"waitA": true, "waitB": true}`)
}

func TestMutationRootFieldsRunSeriallyInOrder(t *testing.T) {
	svc := &testService{
		createItem: func(ctx context.Context, req *itemsv1.CreateItemRequest) (*itemsv1.CreateItemResponse, error) {
			if req.GetId() == "a" {
				time.Sleep(50 * time.Millisecond)
			}
			return &itemsv1.CreateItemResponse{Item: &itemsv1.Item{Id: req.GetId()}}, nil
		},
	}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `mutation {
		a: createItem(input: { id: "a" }) { item { id } }
		b: createItem(input: { id: "b" }) { item { id } }
	}`, nil, nil)
	assertJSONData(t, resp, `{"a": {"item": {"id": "a"}}, "b": {"item": {"id": "b"}}}`)
	if strings.Join(svc.createStarted, ",") != "a,b" || strings.Join(svc.createFinished, ",") != "a,b" {
		t.Fatalf("started=%v finished=%v, want a,b serial order", svc.createStarted, svc.createFinished)
	}
}

func TestRPCHandlerErrors(t *testing.T) {
	t.Run("connect error", func(t *testing.T) {
		svc := &testService{
			getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				return nil, connect.NewError(connect.CodeNotFound, "item not found")
			},
		}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `{ item(id: "x") { id } }`, nil, nil)
		assertJSONDataOnly(t, resp, `{"item": null}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		e := resp.Errors[0]
		if e.Message != "item not found" {
			t.Fatalf("message = %q", e.Message)
		}
		if e.Extensions["code"] != "NOT_FOUND" {
			t.Fatalf("extensions = %v", e.Extensions)
		}
		if len(e.Path) != 1 || fmt.Sprint(e.Path[0]) != "item" {
			t.Fatalf("path = %v", e.Path)
		}
	})

	t.Run("non connect error hides text", func(t *testing.T) {
		svc := &testService{
			getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				return nil, errors.New("secret detail")
			},
		}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `{ item(id: "x") { id } }`, nil, nil)
		assertJSONDataOnly(t, resp, `{"item": null}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		e := resp.Errors[0]
		if e.Message != "unknown" {
			t.Fatalf("message = %q, want unknown", e.Message)
		}
		if e.Extensions["code"] != "UNKNOWN" {
			t.Fatalf("extensions = %v", e.Extensions)
		}
		if strings.Contains(string(resp.Body), "secret detail") {
			t.Fatalf("body leaked internal error: %s", resp.Body)
		}
	})

	t.Run("handler panic propagates to HTTP goroutine", func(t *testing.T) {
		svc := &testService{
			getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				panic("boom")
			},
		}
		h := buildHandler(t, svc, nil, nil)
		body, _ := jsonMarshal(map[string]any{"query": `{ item(id: "x") { id } }`})
		req := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			h.ServeHTTP(rec, req)
		}()
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "boom") || !strings.Contains(err.Error(), "goroutine") {
			t.Fatalf("recovered = %v, want panic with boom and stack", recovered)
		}
	})

	t.Run("mutation handler panic propagates to HTTP goroutine", func(t *testing.T) {
		svc := &testService{
			createItem: func(context.Context, *itemsv1.CreateItemRequest) (*itemsv1.CreateItemResponse, error) {
				panic("mutation boom")
			},
		}
		h := buildHandler(t, svc, nil, nil)
		body, _ := jsonMarshal(map[string]any{"query": `mutation { createItem(input: { id: "x" }) { item { id } } }`})
		req := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			h.ServeHTTP(rec, req)
		}()
		if recovered != "mutation boom" {
			t.Fatalf("recovered = %v, want mutation boom", recovered)
		}
	})
}

func jsonMarshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func TestInterceptorsAndCallInfo(t *testing.T) {
	var mu sync.Mutex
	var order []string
	var records []struct {
		procedure string
		peer      string
		protocol  string
		codec     string
		reqEnc    string
		respEnc   string
		auth      string
		host      string
		multi     []string
	}
	recording := func(name string) connect.ServerInterceptor {
		return func(next connect.ServerFunc) connect.ServerFunc {
			return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
				mu.Lock()
				order = append(order, name)
				info, ok := connect.CallInfoForServerContext(ctx)
				if !ok {
					mu.Unlock()
					return connect.NewError(connect.CodeInternal, "missing call info")
				}
				records = append(records, struct {
					procedure string
					peer      string
					protocol  string
					codec     string
					reqEnc    string
					respEnc   string
					auth      string
					host      string
					multi     []string
				}{
					procedure: spec.Procedure,
					peer:      info.PeerAddr,
					protocol:  info.Protocol,
					codec:     info.Codec,
					reqEnc:    info.RequestEncoding,
					respEnc:   info.ResponseEncoding,
					auth:      info.RequestHeader().Get("Authorization"),
					host:      info.RequestHeader().Get("Host"),
					multi:     info.RequestHeader().Values("X-Multi"),
				})
				mu.Unlock()
				return next(ctx, spec, stream)
			}
		}
	}
	svc := &testService{}
	server := connect.NewServer(recording("first"), recording("second"))
	itemsv1connect.RegisterItemServiceHandler(server, svc)
	h := buildHandler(t, svc, server, defaultOptions())

	req := httptest.NewRequest(http.MethodPost, "/graphql", strings.NewReader(`{"query":"{ item(id: \"x\") { id } }"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer token")
	req.Header.Add("X-Multi", "one")
	req.Header.Add("X-Multi", "two")
	req.Host = "graphql.example.test"
	req.RemoteAddr = "192.0.2.1:1234"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(order, ",") != "first,second" {
		t.Fatalf("interceptor order = %v, want first,second", order)
	}
	if len(records) != 2 {
		t.Fatalf("records = %d", len(records))
	}
	r := records[0]
	if r.procedure != itemsv1connect.ItemServiceGetItemProcedure || r.peer != "192.0.2.1:1234" ||
		r.protocol != "graphql" || r.codec != "json" || r.reqEnc != "identity" || r.respEnc != "identity" {
		t.Fatalf("call info = %+v", r)
	}
	if r.auth != "Bearer token" || r.host != "graphql.example.test" || len(r.multi) != 2 || r.multi[0] != "one" || r.multi[1] != "two" {
		t.Fatalf("headers = %+v", r)
	}
}

func TestInterceptorHeaderMutationIsPerCall(t *testing.T) {
	var mu sync.Mutex
	var entered []string
	svc := &testService{}
	mutate := func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			info, _ := connect.CallInfoForServerContext(ctx)
			mu.Lock()
			entered = append(entered, info.RequestHeader().Get("Authorization"))
			mu.Unlock()
			info.RequestHeader().Set("Authorization", "mutated")
			return next(ctx, spec, stream)
		}
	}
	server := connect.NewServer(mutate)
	itemsv1connect.RegisterItemServiceHandler(server, svc)
	h := buildHandler(t, svc, server, defaultOptions())
	resp := doGraphQL(t, h, `{ a: item(id: "1") { id } b: item(id: "2") { id } }`, nil, map[string]string{"Authorization": "Bearer original"})
	assertJSONData(t, resp, `{"a": {"id": "1"}, "b": {"id": "2"}}`)
	mu.Lock()
	defer mu.Unlock()
	if len(entered) != 2 || entered[0] != "Bearer original" || entered[1] != "Bearer original" {
		t.Fatalf("interceptor entries = %v, want original header for both calls", entered)
	}
}

func TestInterceptorShortCircuit(t *testing.T) {
	auth := func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			info, _ := connect.CallInfoForServerContext(ctx)
			if info.RequestHeader().Get("Authorization") != "Bearer ok" {
				return connect.NewError(connect.CodeUnauthenticated, "missing token")
			}
			return next(ctx, spec, stream)
		}
	}
	svc := &testService{}
	server := connect.NewServer(auth)
	itemsv1connect.RegisterItemServiceHandler(server, svc)
	h := buildHandler(t, svc, server, defaultOptions())

	resp := doGraphQL(t, h, `{ item(id: "x") { id } }`, nil, nil)
	assertJSONDataOnly(t, resp, `{"item": null}`)
	if len(resp.Errors) != 1 {
		t.Fatalf("errors = %+v", resp.Errors)
	}
	if resp.Errors[0].Extensions["code"] != "UNAUTHENTICATED" {
		t.Fatalf("extensions = %v", resp.Errors[0].Extensions)
	}
	if svc.getItemCallCount != 0 {
		t.Fatalf("implementation called despite interceptor error")
	}

	resp = doGraphQL(t, h, `{ item(id: "x") { id } }`, nil, map[string]string{"Authorization": "Bearer ok"})
	assertJSONData(t, resp, `{"item": {"id": "x"}}`)
	if svc.getItemCallCount != 1 {
		t.Fatalf("implementation call count = %d", svc.getItemCallCount)
	}
}

func TestSameServerViaConnectAndGraphQL(t *testing.T) {
	var mu sync.Mutex
	interceptorCalls := 0
	ic := func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			mu.Lock()
			interceptorCalls++
			mu.Unlock()
			return next(ctx, spec, stream)
		}
	}
	svc := &testService{}
	server := connect.NewServer(ic)
	itemsv1connect.RegisterItemServiceHandler(server, svc)

	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	if err := graphqlconnect.Mount(mux, "/graphql", server, itemsv1graphqlconnect.ItemServiceSubgraph, defaultOptions()...); err != nil {
		t.Fatalf("Mount: %v", err)
	}
	if err := graphqlconnect.Mount(mux, "", server, itemsv1graphqlconnect.ItemServiceSubgraph, defaultOptions()...); err == nil {
		t.Fatal("Mount with empty pattern succeeded")
	}
	ts := httptest.NewServer(mux)
	defer ts.Close()

	client := itemsv1connect.NewItemServiceClient(connect.NewClient(connecthttp.NewTransport(ts.Client(), ts.URL)))
	connectResp, err := client.GetItem(context.Background(), &itemsv1.GetItemRequest{Id: "connect"})
	if err != nil {
		t.Fatalf("Connect GetItem: %v", err)
	}
	if connectResp.GetItem().GetId() != "connect" {
		t.Fatalf("Connect response = %+v", connectResp)
	}

	body, _ := jsonMarshal(map[string]any{"query": `{ item(id: "graphql") { id } }`})
	httpResp, err := ts.Client().Post(ts.URL+"/graphql", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("GraphQL POST: %v", err)
	}
	defer httpResp.Body.Close()
	var payload struct {
		Data struct {
			Item struct {
				ID string `json:"id"`
			} `json:"item"`
		} `json:"data"`
	}
	if err := json.NewDecoder(httpResp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode GraphQL response: %v", err)
	}
	if payload.Data.Item.ID != "graphql" {
		t.Fatalf("GraphQL response = %+v", payload)
	}
	mu.Lock()
	defer mu.Unlock()
	if interceptorCalls != 2 {
		t.Fatalf("interceptor calls = %d, want 2", interceptorCalls)
	}
}

func TestResponseHeadersFromRPCNotPropagated(t *testing.T) {
	svc := &testService{
		getItem: func(ctx context.Context, req *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
			info, _ := connect.CallInfoForServerContext(ctx)
			info.ResponseHeader().Set("X-RPC-Header", "hidden")
			info.ResponseTrailer().Set("X-RPC-Trailer", "hidden")
			return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: req.GetId()}}, nil
		},
	}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `{ item(id: "x") { id } }`, nil, nil)
	assertJSONData(t, resp, `{"item": {"id": "x"}}`)
	if resp.Header.Get("X-RPC-Header") != "" || resp.Header.Get("X-RPC-Trailer") != "" {
		t.Fatalf("RPC headers leaked into GraphQL response: %v", resp.Header)
	}
}

func compileLegacyDescriptor(t *testing.T) protoreflect.MethodDescriptor {
	t.Helper()
	compiler := protocompile.Compiler{
		Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{
			ImportPaths: []string{"../internal/testproto/proto", "../../proto"},
		}),
		SourceInfoMode: protocompile.SourceInfoStandard,
	}
	files, err := compiler.Compile(context.Background(), "legacy/v1/legacy.proto")
	if err != nil {
		t.Fatalf("compile legacy.proto: %v", err)
	}
	svc := files[0].Services().ByName("ItemService")
	if svc == nil {
		t.Fatal("ItemService not found in recompiled descriptor")
	}
	m := svc.Methods().ByName("GetItem")
	if m == nil {
		t.Fatal("GetItem not found in recompiled descriptor")
	}
	return m
}

func TestRPCReceiveWithDifferentDescriptor(t *testing.T) {
	md := compileLegacyDescriptor(t)
	generatedMD := legacyv1.File_legacy_v1_legacy_proto.Services().ByName("ItemService").Methods().ByName("GetItem")
	if md == protoreflect.MethodDescriptor(generatedMD) {
		t.Fatal("recompiled descriptor is the same instance as the generated one")
	}
	server := connect.NewServer()
	server.Register(connect.Method{
		Spec: connect.Spec{
			Procedure:  legacyv1connect.ItemServiceGetItemProcedure,
			Schema:     md,
			StreamType: connect.StreamTypeUnary,
		},
		Handler: func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			var req legacyv1.GetItemRequest
			if err := stream.Receive(&req); err != nil {
				return err
			}
			if req.GetId() != "diff" {
				return connect.NewError(connect.CodeInvalidArgument, "unexpected id "+req.GetId())
			}
			if err := stream.Receive(&req); !errors.Is(err, io.EOF) {
				return connect.NewError(connect.CodeInternal, fmt.Sprintf("second receive = %v", err))
			}
			return stream.Send(&legacyv1.GetItemResponse{Item: &legacyv1.Item{Id: 42, I64: "i"}})
		},
	})
	h, err := graphqlconnect.NewHandler(server, legacyv1graphqlconnect.ItemServiceSubgraph)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	resp := doGraphQL(t, h, `{ item(id: "diff") { id i64 } }`, nil, nil)
	assertJSONData(t, resp, `{"item": {"id": "42", "i64": "i"}}`)
}

func TestRPCHandlerSendsNoResponse(t *testing.T) {
	md := legacyv1.File_legacy_v1_legacy_proto.Services().ByName("ItemService").Methods().ByName("GetItem")
	server := connect.NewServer()
	server.Register(connect.Method{
		Spec: connect.Spec{
			Procedure:  legacyv1connect.ItemServiceGetItemProcedure,
			Schema:     md,
			StreamType: connect.StreamTypeUnary,
		},
		Handler: func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			var req legacyv1.GetItemRequest
			if err := stream.Receive(&req); err != nil {
				return err
			}
			return nil
		},
	})
	h, err := graphqlconnect.NewHandler(server, legacyv1graphqlconnect.ItemServiceSubgraph)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	resp := doGraphQL(t, h, `{ item(id: "x") { id } }`, nil, nil)
	assertJSONDataOnly(t, resp, `{"item": null}`)
	if len(resp.Errors) != 1 {
		t.Fatalf("errors = %+v, want 1", resp.Errors)
	}
	if resp.Errors[0].Extensions != nil {
		t.Fatalf("extensions = %v, want nil", resp.Errors[0].Extensions)
	}
}
