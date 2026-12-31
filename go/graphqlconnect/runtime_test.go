package graphqlconnect_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	itemsv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1/itemsv1connect"
	itemsv1graphqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1/itemsv1graphqlconnect"
)

func defaultOptions() []graphqlconnect.Option {
	return []graphqlconnect.Option{
		graphqlconnect.WithScalar("Int64", graphqlconnect.Int64String),
		graphqlconnect.WithScalar("Byte", graphqlconnect.ByteBase64),
		graphqlconnect.WithScalar("DateTime", graphqlconnect.DateTimeISO8601),
	}
}

type testService struct {
	mu sync.Mutex

	getItem      func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error)
	directItem   func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.Item, error)
	featuredItem func(context.Context, *emptypb.Empty) (*itemsv1.GetItemResponse, error)
	listItems    func(context.Context, *itemsv1.ListItemsRequest) (*itemsv1.ListItemsResponse, error)
	previewItem  func(context.Context, *itemsv1.CreateItemRequest) (*itemsv1.CreateItemResponse, error)
	ping         func(context.Context, *emptypb.Empty) (*emptypb.Empty, error)
	waitA        func(context.Context, *emptypb.Empty) (*emptypb.Empty, error)
	waitB        func(context.Context, *emptypb.Empty) (*emptypb.Empty, error)
	createItem   func(context.Context, *itemsv1.CreateItemRequest) (*itemsv1.CreateItemResponse, error)
	pickItem     func(context.Context, *itemsv1.PickItemRequest) (*itemsv1.GetItemResponse, error)
	pickMutation func(context.Context, *itemsv1.PickItemRequest) (*itemsv1.CreateItemResponse, error)

	previewRequests       []*itemsv1.CreateItemRequest
	createRequests        []*itemsv1.CreateItemRequest
	pickRequests          []*itemsv1.PickItemRequest
	pickMutationRequests  []*itemsv1.PickItemRequest
	previewSquashRequests []*itemsv1.SquashRequest
	createSquashRequests  []*itemsv1.SquashRequest
	createStarted         []string
	createFinished        []string
	getItemCallCount      int
}

func (s *testService) recordCreateStart(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.createStarted = append(s.createStarted, id)
}

func (s *testService) recordCreateFinish(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.createFinished = append(s.createFinished, id)
}

func (s *testService) GetItem(ctx context.Context, req *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
	s.mu.Lock()
	s.getItemCallCount++
	s.mu.Unlock()
	if s.getItem != nil {
		return s.getItem(ctx, req)
	}
	return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: req.GetId()}}, nil
}

func (s *testService) DirectItem(ctx context.Context, req *itemsv1.GetItemRequest) (*itemsv1.Item, error) {
	if s.directItem != nil {
		return s.directItem(ctx, req)
	}
	return &itemsv1.Item{Id: req.GetId()}, nil
}

func (s *testService) FeaturedItem(ctx context.Context, req *emptypb.Empty) (*itemsv1.GetItemResponse, error) {
	if s.featuredItem != nil {
		return s.featuredItem(ctx, req)
	}
	return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: "featured"}}, nil
}

func (s *testService) ListItems(ctx context.Context, req *itemsv1.ListItemsRequest) (*itemsv1.ListItemsResponse, error) {
	if s.listItems != nil {
		return s.listItems(ctx, req)
	}
	return &itemsv1.ListItemsResponse{}, nil
}

func (s *testService) PreviewItem(ctx context.Context, req *itemsv1.CreateItemRequest) (*itemsv1.CreateItemResponse, error) {
	s.mu.Lock()
	s.previewRequests = append(s.previewRequests, req)
	s.mu.Unlock()
	if s.previewItem != nil {
		return s.previewItem(ctx, req)
	}
	return &itemsv1.CreateItemResponse{Item: &itemsv1.Item{Id: req.GetId()}}, nil
}

func (s *testService) Ping(ctx context.Context, req *emptypb.Empty) (*emptypb.Empty, error) {
	if s.ping != nil {
		return s.ping(ctx, req)
	}
	return &emptypb.Empty{}, nil
}

func (s *testService) WaitA(ctx context.Context, req *emptypb.Empty) (*emptypb.Empty, error) {
	if s.waitA != nil {
		return s.waitA(ctx, req)
	}
	return &emptypb.Empty{}, nil
}

func (s *testService) WaitB(ctx context.Context, req *emptypb.Empty) (*emptypb.Empty, error) {
	if s.waitB != nil {
		return s.waitB(ctx, req)
	}
	return &emptypb.Empty{}, nil
}

func (s *testService) CreateItem(ctx context.Context, req *itemsv1.CreateItemRequest) (*itemsv1.CreateItemResponse, error) {
	s.mu.Lock()
	s.createRequests = append(s.createRequests, req)
	s.mu.Unlock()
	s.recordCreateStart(req.GetId())
	defer s.recordCreateFinish(req.GetId())
	if s.createItem != nil {
		return s.createItem(ctx, req)
	}
	return &itemsv1.CreateItemResponse{Item: &itemsv1.Item{Id: req.GetId()}}, nil
}

func (s *testService) PickItem(ctx context.Context, req *itemsv1.PickItemRequest) (*itemsv1.GetItemResponse, error) {
	s.mu.Lock()
	s.pickRequests = append(s.pickRequests, req)
	s.mu.Unlock()
	if s.pickItem != nil {
		return s.pickItem(ctx, req)
	}
	return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: "picked"}}, nil
}

func (s *testService) PickItemMutation(ctx context.Context, req *itemsv1.PickItemRequest) (*itemsv1.CreateItemResponse, error) {
	s.mu.Lock()
	s.pickMutationRequests = append(s.pickMutationRequests, req)
	s.mu.Unlock()
	if s.pickMutation != nil {
		return s.pickMutation(ctx, req)
	}
	return &itemsv1.CreateItemResponse{Item: &itemsv1.Item{Id: "picked"}}, nil
}

func (s *testService) PreviewSquash(ctx context.Context, req *itemsv1.SquashRequest) (*itemsv1.GetItemResponse, error) {
	s.mu.Lock()
	s.previewSquashRequests = append(s.previewSquashRequests, req)
	s.mu.Unlock()
	return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: "squashed"}}, nil
}

func (s *testService) CreateSquash(ctx context.Context, req *itemsv1.SquashRequest) (*itemsv1.CreateItemResponse, error) {
	s.mu.Lock()
	s.createSquashRequests = append(s.createSquashRequests, req)
	s.mu.Unlock()
	return &itemsv1.CreateItemResponse{Item: &itemsv1.Item{Id: "squashed"}}, nil
}

func buildHandler(t *testing.T, svc *testService, server *connect.Server, opts []graphqlconnect.Option) http.Handler {
	t.Helper()
	if server == nil {
		server = connect.NewServer()
		itemsv1connect.RegisterItemServiceHandler(server, svc)
	}
	if opts == nil {
		opts = defaultOptions()
	}
	h, err := graphqlconnect.NewHandler(server, itemsv1graphqlconnect.ItemServiceSubgraph, opts...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	return h
}

type gqlHTTPResponse struct {
	Status  int
	Header  http.Header
	Body    []byte
	Data    any
	Errors  []gqlError
	HasData bool
}

type gqlError struct {
	Message    string         `json:"message"`
	Path       []any          `json:"path"`
	Extensions map[string]any `json:"extensions"`
}

func doRequest(t *testing.T, h http.Handler, method, contentType string, body []byte, headers map[string]string) *gqlHTTPResponse {
	t.Helper()
	req := httptest.NewRequest(method, "/graphql", bytes.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	resp := &gqlHTTPResponse{
		Status: rec.Code,
		Header: rec.Header().Clone(),
		Body:   rec.Body.Bytes(),
	}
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
			var data any
			d := json.NewDecoder(bytes.NewReader(parsed.Data))
			d.UseNumber()
			if err := d.Decode(&data); err == nil {
				resp.Data = data
			}
		}
	}
	return resp
}

func doGraphQL(t *testing.T, h http.Handler, query string, variables any, headers map[string]string) *gqlHTTPResponse {
	t.Helper()
	payload := map[string]any{"query": query}
	if variables != nil {
		payload["variables"] = variables
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	return doRequest(t, h, http.MethodPost, "application/json", body, headers)
}

func doGraphQLNamed(t *testing.T, h http.Handler, query, operationName string, variables any) *gqlHTTPResponse {
	t.Helper()
	payload := map[string]any{"query": query, "operationName": operationName}
	if variables != nil {
		payload["variables"] = variables
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	return doRequest(t, h, http.MethodPost, "application/json", body, nil)
}

func assertNoErrors(t *testing.T, resp *gqlHTTPResponse) {
	t.Helper()
	if resp.Status != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", resp.Status, resp.Body)
	}
	if len(resp.Errors) != 0 {
		t.Fatalf("unexpected errors: %+v; body=%s", resp.Errors, resp.Body)
	}
}

func decodeJSONValue(t *testing.T, s string) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader([]byte(s)))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode %q: %v", s, err)
	}
	return v
}

func assertJSONData(t *testing.T, resp *gqlHTTPResponse, want string) {
	t.Helper()
	assertNoErrors(t, resp)
	wantVal := decodeJSONValue(t, want)
	if !reflect.DeepEqual(resp.Data, wantVal) {
		gotBytes, _ := json.Marshal(resp.Data)
		t.Fatalf("data mismatch\ngot:  %s\nwant: %s", gotBytes, want)
	}
}

func pathStrings(path []any) []string {
	out := make([]string, len(path))
	for i, p := range path {
		out[i] = fmt.Sprint(p)
	}
	return out
}

func assertJSONDataOnly(t *testing.T, resp *gqlHTTPResponse, want string) {
	t.Helper()
	if resp.Status != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", resp.Status, resp.Body)
	}
	wantVal := decodeJSONValue(t, want)
	if !reflect.DeepEqual(resp.Data, wantVal) {
		gotBytes, _ := json.Marshal(resp.Data)
		t.Fatalf("data mismatch\ngot:  %s\nwant: %s", gotBytes, want)
	}
}

type funcCodec struct {
	encode func(protoreflect.FieldDescriptor, protoreflect.Value) (any, error)
	decode func(protoreflect.FieldDescriptor, any) (protoreflect.Value, error)
}

func (c funcCodec) Encode(fd protoreflect.FieldDescriptor, v protoreflect.Value) (any, error) {
	return c.encode(fd, v)
}

func (c funcCodec) Decode(fd protoreflect.FieldDescriptor, v any) (protoreflect.Value, error) {
	return c.decode(fd, v)
}

func optionsWithInt64(codec graphqlconnect.ScalarCodec) []graphqlconnect.Option {
	return []graphqlconnect.Option{
		graphqlconnect.WithScalar("Int64", codec),
		graphqlconnect.WithScalar("Byte", graphqlconnect.ByteBase64),
		graphqlconnect.WithScalar("DateTime", graphqlconnect.DateTimeISO8601),
	}
}

func optionsWithDateTime(codec graphqlconnect.ScalarCodec) []graphqlconnect.Option {
	return []graphqlconnect.Option{
		graphqlconnect.WithScalar("Int64", graphqlconnect.Int64String),
		graphqlconnect.WithScalar("Byte", graphqlconnect.ByteBase64),
		graphqlconnect.WithScalar("DateTime", codec),
	}
}

func callHandlerRecover(t *testing.T, h http.Handler, query string) any {
	t.Helper()
	body, _ := jsonMarshal(map[string]any{"query": query})
	req := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		h.ServeHTTP(rec, req)
	}()
	return recovered
}
