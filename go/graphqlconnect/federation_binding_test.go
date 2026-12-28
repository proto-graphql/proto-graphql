package graphqlconnect_test

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	federationv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1/federationv1connect"
)

func buildFederationHandlerWithOptions(t *testing.T, svc *testFederationService, opts ...graphqlconnect.Option) http.Handler {
	t.Helper()
	server := connect.NewServer()
	federationv1connect.RegisterFederationServiceHandler(server, svc)
	if opts == nil {
		opts = defaultOptions()
	}
	h, err := graphqlconnect.NewHandler(server, subgraphFromIR(t, generatedSubgraphIR(t, federationGeneratedIRPath)), opts...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	return h
}

func buildFederationHandlerFromIR(t *testing.T, doc *ir.Subgraph, svc *testFederationService, opts ...graphqlconnect.Option) http.Handler {
	t.Helper()
	server := connect.NewServer()
	federationv1connect.RegisterFederationServiceHandler(server, svc)
	if opts == nil {
		opts = defaultOptions()
	}
	h, err := graphqlconnect.NewHandler(server, subgraphFromIR(t, doc), opts...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	return h
}

func TestBindingCopiesProtoValues(t *testing.T) {
	svc := newTestFederationService()
	h := buildFederationHandler(t, svc, nil)
	resp := doGraphQL(t, h, `{
		a: review(id: "r1") { id byColors { id } }
		b: review(id: "r2") { id byColors { id } }
		c: review(id: "r3") { id byColors { id } }
	}`, nil, nil)
	assertJSONData(t, resp, `{
		"a": {"id": "r1", "byColors": [{"id": "r1"}]},
		"b": {"id": "r2", "byColors": [{"id": "r2"}]},
		"c": {"id": "r3", "byColors": [{"id": "r3"}]}
	}`)
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if len(svc.colorCalls) != 3 {
		t.Fatalf("ListReviewsByColor calls = %+v, want 3", svc.colorCalls)
	}
	byID := map[string]colorCall{}
	for _, call := range svc.colorCalls {
		byID[call.reviewID] = call
	}
	r1, ok := byID["r1"]
	if !ok || r1.color != federationv1.Color_COLOR_UNSPECIFIED ||
		fmt.Sprint(r1.colors) != fmt.Sprint([]federationv1.Color{
			federationv1.Color_COLOR_UNSPECIFIED,
			federationv1.Color_COLOR_BLUE,
			federationv1.Color_COLOR_RED,
		}) {
		t.Fatalf("r1 color call = %+v, want unspecified, blue, red", r1)
	}
	r2, ok := byID["r2"]
	if !ok || r2.color != federationv1.Color_COLOR_BLUE || len(r2.colors) != 0 {
		t.Fatalf("r2 color call = %+v, want ignored blue", r2)
	}
	r3, ok := byID["r3"]
	if !ok || r3.color != federationv1.Color_COLOR_GREEN || len(r3.colors) != 0 {
		t.Fatalf("r3 color call = %+v, want green", r3)
	}
}

type namedString string

type namedStringKeyCodec struct{}

func (namedStringKeyCodec) Encode(fd protoreflect.FieldDescriptor, v protoreflect.Value) (any, error) {
	switch {
	case fd.Kind() == protoreflect.StringKind:
		return namedString(v.String()), nil
	case isSignedForTest(fd.Kind()):
		return namedString(strconv.FormatInt(v.Int(), 10)), nil
	case isUnsignedForTest(fd.Kind()):
		return namedString(strconv.FormatUint(v.Uint(), 10)), nil
	default:
		return nil, fmt.Errorf("unsupported encode kind %s", fd.Kind())
	}
}

func (namedStringKeyCodec) Decode(fd protoreflect.FieldDescriptor, v any) (protoreflect.Value, error) {
	s, ok := v.(string)
	if !ok {
		return protoreflect.Value{}, fmt.Errorf("expected string, got %T", v)
	}
	switch fd.Kind() {
	case protoreflect.StringKind:
		return protoreflect.ValueOfString(s), nil
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		n, err := strconv.ParseInt(s, 10, 32)
		if err != nil {
			return protoreflect.Value{}, err
		}
		return protoreflect.ValueOfInt32(int32(n)), nil
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return protoreflect.Value{}, err
		}
		return protoreflect.ValueOfUint64(n), nil
	default:
		return protoreflect.Value{}, fmt.Errorf("unsupported decode kind %s", fd.Kind())
	}
}

func isSignedForTest(k protoreflect.Kind) bool {
	switch k {
	case protoreflect.Int32Kind, protoreflect.Int64Kind, protoreflect.Sint32Kind, protoreflect.Sint64Kind, protoreflect.Sfixed32Kind, protoreflect.Sfixed64Kind:
		return true
	default:
		return false
	}
}

func isUnsignedForTest(k protoreflect.Kind) bool {
	switch k {
	case protoreflect.Uint32Kind, protoreflect.Uint64Kind, protoreflect.Fixed32Kind, protoreflect.Fixed64Kind:
		return true
	default:
		return false
	}
}

func namedKeyOptions() []graphqlconnect.Option {
	return []graphqlconnect.Option{
		graphqlconnect.WithScalar("Int64", namedStringKeyCodec{}),
		graphqlconnect.WithScalar("Byte", graphqlconnect.ByteBase64),
		graphqlconnect.WithScalar("DateTime", graphqlconnect.DateTimeISO8601),
	}
}

func TestCustomScalarKeys(t *testing.T) {
	t.Run("uint64 max key with named encode and reference", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandlerWithOptions(t, svc, namedKeyOptions()...)
		resp := doGraphQL(t, h, `{ review(id: "rbig") { bigItem { id label } } }`, nil, nil)
		assertJSONData(t, resp, `{"review": {"bigItem": {
			"id": "18446744073709551615",
			"label": "big-max"
		}}}`)
		resp = doGraphQL(t, h, `{
			bigItem(id: "18446744073709551615") { id label }
		}`, nil, nil)
		assertJSONData(t, resp, `{"bigItem": {
			"id": "18446744073709551615",
			"label": "big-max"
		}}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.batchBigItemsCalls) != 2 {
			t.Fatalf("BatchGetBigItems calls = %v, want 2", svc.batchBigItemsCalls)
		}
		for _, call := range svc.batchBigItemsCalls {
			if len(call) != 1 || call[0] != math.MaxUint64 {
				t.Fatalf("BatchGetBigItems call = %v, want [%d]", call, uint64(math.MaxUint64))
			}
		}
	})

	t.Run("invalid batch lookup key is a field error", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{ bigItem(id: "abc") { id label } }`, nil, nil)
		assertJSONDataOnly(t, resp, `{"bigItem": null}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "bigItem" {
			t.Fatalf("path = %s, want bigItem", got)
		}
		if resp.Errors[0].Extensions != nil {
			t.Fatalf("extensions = %v, want none", resp.Errors[0].Extensions)
		}
		if !strings.Contains(resp.Errors[0].Message, "is not a valid 64-bit") {
			t.Fatalf("message = %q, want Int64 decode error", resp.Errors[0].Message)
		}
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.batchBigItemsCalls) != 0 {
			t.Fatalf("BatchGetBigItems calls = %v, want none", svc.batchBigItemsCalls)
		}
	})

	t.Run("negative integer key", func(t *testing.T) {
		svc := newTestFederationService()
		svc.getTeamFunc = func(context.Context, *federationv1.GetTeamRequest) (*federationv1.GetTeamResponse, error) {
			return &federationv1.GetTeamResponse{Team: &federationv1.Team{
				Id:      "t1",
				Members: []*federationv1.Member{{Id: "m1", ProductId: -3}},
			}}, nil
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			product(id: -3) { id name }
			team(id: "t1") { members { product { id name } } }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"product": {"id": -3, "name": "p-neg"},
			"team": {"members": [{"product": {"id": -3, "name": "p-neg"}}]}
		}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.batchProductsCalls) != 2 {
			t.Fatalf("BatchGetProducts calls = %v, want 2", svc.batchProductsCalls)
		}
		for _, call := range svc.batchProductsCalls {
			if fmt.Sprint(call) != "[-3]" {
				t.Fatalf("BatchGetProducts call = %v, want [-3]", call)
			}
		}
	})
}

func TestNamedScalarEncodeNormalizedForOtherSubgraphBinding(t *testing.T) {
	doc := generatedSubgraphIR(t, federationGeneratedIRPath)
	findField(findObject(doc, "User"), "id").Type = ir.TypeRef{Name: "KeyText", Kind: ir.KindScalar}
	findFieldIn(doc, "query", "userById").Args[0].Type = ir.TypeRef{Name: "KeyText", Kind: ir.KindScalar}
	doc.Scalars = append(doc.Scalars, "KeyText")
	opts := append(defaultOptions(), graphqlconnect.WithScalar("KeyText", namedStringKeyCodec{}))
	svc := newTestFederationService()
	h := buildFederationHandlerFromIR(t, doc, svc, opts...)
	resp := doGraphQL(t, h, `{
		review(id: "rnum") { author { id recentReviews { id } } }
	}`, nil, nil)
	assertJSONData(t, resp, `{"review": {"author": {
		"id": "42",
		"recentReviews": [{"id": "recent-42"}]
	}}}`)
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if len(svc.recentReviewsCalls) != 1 || svc.recentReviewsCalls[0].userID != "42" {
		t.Fatalf("RecentReviewsByUser calls = %+v, want user_id 42", svc.recentReviewsCalls)
	}
}

func TestLookupArgumentKeyCoercion(t *testing.T) {
	t.Run("ID key coerces integer to string", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			a: userById(id: 43) { id }
			b: userById(id: "u1") { id }
		}`, nil, nil)
		assertJSONData(t, resp, `{"a": {"id": "43"}, "b": {"id": "u1"}}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %+v, want none", resp.Errors)
		}
	})

	t.Run("String key rejects number", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		user := findObject(doc, "User")
		findField(user, "id").Type = ir.TypeRef{Name: "String", Kind: ir.KindScalar}
		findFieldIn(doc, "query", "userById").Args[0].Type = ir.TypeRef{Name: "String", Kind: ir.KindScalar}
		fields := user.Fields[:0]
		for _, f := range user.Fields {
			if f.Name != "recentReviews" {
				fields = append(fields, f)
			}
		}
		user.Fields = fields
		h := buildFederationHandlerFromIR(t, doc, newTestFederationService(), defaultOptions()...)
		resp := doGraphQL(t, h, `query($id: String!) {
			userById(id: $id) { id }
		}`, map[string]any{"id": 42}, nil)
		if resp.HasData || len(resp.Errors) != 1 {
			t.Fatalf("response = %s, want one variable coercion error", resp.Body)
		}
		if !strings.Contains(resp.Errors[0].Message, "String") {
			t.Fatalf("error = %+v, want String conversion error", resp.Errors[0])
		}
	})
}

func TestLookupArgumentWithVariable(t *testing.T) {
	svc := newTestFederationService()
	h := buildFederationHandler(t, svc, nil)
	resp := doGraphQL(t, h, `query($id: ID!) {
		review(id: $id) { id body }
	}`, map[string]any{"id": "r1"}, nil)
	assertJSONData(t, resp, `{"review": {"id": "r1", "body": "b1"}}`)
}

func TestOneofArguments(t *testing.T) {
	svc := newTestFederationService()
	h := buildFederationHandler(t, svc, nil)
	resp := doGraphQL(t, h, `{ review(id: "r1") { byPick(pick: { text: "x" }) { id } } }`, nil, nil)
	assertJSONData(t, resp, `{"review": {"byPick": [{"id": "r1"}]}}`)
	svc.mu.Lock()
	if len(svc.pickRequests) != 1 || svc.pickRequests[0].GetText() != "x" || svc.pickRequests[0].GetCount() != 0 {
		svc.mu.Unlock()
		t.Fatalf("ListReviewsByPick requests = %+v, want text x", svc.pickRequests)
	}
	svc.mu.Unlock()

	resp = doGraphQL(t, h, `query Q($pick: ListReviewsByPickRequestPickInput) {
		review(id: "r1") { byPick(pick: $pick) { id } }
	}`, map[string]any{"pick": map[string]any{"count": 2}}, nil)
	assertJSONData(t, resp, `{"review": {"byPick": [{"id": "r1"}]}}`)
	svc.mu.Lock()
	if len(svc.pickRequests) != 2 || svc.pickRequests[1].GetCount() != 2 || svc.pickRequests[1].GetText() != "" {
		svc.mu.Unlock()
		t.Fatalf("ListReviewsByPick requests = %+v, want count 2", svc.pickRequests)
	}
	svc.mu.Unlock()

	resp = doGraphQL(t, h, `{ review(id: "r1") { byPick(pick: { text: "x", count: 1 }) { id } } }`, nil, nil)
	if resp.HasData || len(resp.Errors) == 0 {
		t.Fatalf("response = %s, want validation errors", resp.Body)
	}
	if !strings.Contains(resp.Errors[0].Message, "exactly one") {
		t.Fatalf("message = %q, want oneOf error", resp.Errors[0].Message)
	}
}
