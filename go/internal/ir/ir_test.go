package ir_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

func fullSubgraph() *ir.Subgraph {
	unspecified := int32(0)
	return &ir.Subgraph{
		Version:    ir.Version,
		Service:    "reviews.v1.ReviewService",
		Federation: ir.FederationApollo2,
		Query: []*ir.Field{
			{
				Name: "review",
				Type: ir.TypeRef{Name: "Review", Kind: ir.KindObject, Nullable: true},
				Args: []*ir.Argument{
					{
						Name:              "id",
						Description:       "Review ID.",
						DeprecationReason: "Use reviewId.",
						Type:              ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
						RequestField:      1,
					},
				},
				Lookup: true,
				Source: ir.FieldSource{
					RPC: &ir.RPCSource{
						Procedure:     "/reviews.v1.ReviewService/GetReview",
						ResponseField: 1,
					},
				},
			},
			{
				Name: "subject",
				Type: ir.TypeRef{Name: "ReviewSubject", Kind: ir.KindUnion, Nullable: true},
				Source: ir.FieldSource{
					RPC: &ir.RPCSource{
						Procedure:     "/reviews.v1.ReviewService/GetSubject",
						ResponseField: 1,
					},
				},
			},
		},
		Mutation: []*ir.Field{
			{
				Name: "createReview",
				Type: ir.TypeRef{Name: "CreateReviewResponse", Kind: ir.KindObject},
				Args: []*ir.Argument{
					{
						Name:        "input",
						Description: "Review to create.",
						Type:        ir.TypeRef{Name: "CreateReviewRequestInput", Kind: ir.KindInput},
					},
				},
				Source: ir.FieldSource{
					RPC: &ir.RPCSource{
						Procedure: "/reviews.v1.ReviewService/CreateReview",
						InputArg:  true,
					},
				},
			},
		},
		Objects: []*ir.Object{
			{
				Name:        "Review",
				Description: "A review.",
				Message:     "reviews.v1.Review",
				Fields: []*ir.Field{
					{
						Name:        "id",
						Description: "Review ID.",
						Type:        ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
						Source:      ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}},
					},
					{
						Name:              "body",
						DeprecationReason: "Use content.",
						Type:              ir.TypeRef{Name: "String", Kind: ir.KindScalar},
						Source:            ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 2}},
					},
					{
						Name: "author",
						Type: ir.TypeRef{Name: "User", Kind: ir.KindObject, Nullable: true},
						Source: ir.FieldSource{Reference: &ir.ReferenceSource{
							Number: 3,
							Key:    "id",
						}},
					},
					{
						Name:   "state",
						Type:   ir.TypeRef{Name: "State", Kind: ir.KindEnum},
						Source: ir.FieldSource{Oneof: &ir.OneofSource{Name: "state"}},
					},
					{
						Name: "reviews",
						Type: ir.TypeRef{Name: "Review", Kind: ir.KindObject, List: true},
						Args: []*ir.Argument{
							{
								Name:         "pageSize",
								Type:         ir.TypeRef{Name: "Int", Kind: ir.KindScalar, Nullable: true},
								RequestField: 2,
							},
						},
						Source: ir.FieldSource{RPC: &ir.RPCSource{
							Procedure: "/reviews.v1.ReviewService/ListReviewsByUser",
							Bindings: []*ir.Binding{
								{RequestField: 1, ParentField: "id"},
							},
							ResponseField: 1,
						}},
					},
					{
						Name: "related",
						Type: ir.TypeRef{Name: "Review", Kind: ir.KindObject, List: true, Nullable: true},
						Source: ir.FieldSource{RPC: &ir.RPCSource{
							Procedure: "/reviews.v1.ReviewService/BatchGetReviews",
							Batch: &ir.Batch{
								KeyField:     1,
								EntityField:  1,
								EntityKey:    1,
								Group:        true,
								MaxBatchSize: 100,
							},
						}},
					},
					{
						Name: "deleted",
						Type: ir.TypeRef{Name: "Boolean", Kind: ir.KindScalar},
						Source: ir.FieldSource{RPC: &ir.RPCSource{
							Procedure:   "/reviews.v1.ReviewService/DeleteReview",
							ReturnsTrue: true,
						}},
					},
				},
				Key:       []string{"id"},
				Lookup:    "review",
				Shareable: true,
			},
			{
				Name: "User",
				Fields: []*ir.Field{
					{
						Name:   "id",
						Type:   ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
						Source: ir.FieldSource{Key: &ir.KeySource{}},
					},
				},
				Key: []string{"id"},
			},
			{
				Name:        "Empty",
				Description: "Empty message.",
				Message:     "reviews.v1.Empty",
				Fields: []*ir.Field{
					{
						Name:        "_",
						Description: "noop field",
						Type:        ir.TypeRef{Name: "Boolean", Kind: ir.KindScalar, Nullable: true},
						Source:      ir.FieldSource{Noop: &ir.NoopSource{}},
					},
				},
			},
		},
		Inputs: []*ir.Input{
			{
				Name:        "CreateReviewRequestInput",
				Description: "Input for creating a review.",
				Message:     "reviews.v1.CreateReviewRequest",
				Fields: []*ir.InputField{
					{
						Name:              "body",
						Description:       "Review body.",
						DeprecationReason: "Use content.",
						Type:              ir.TypeRef{Name: "String", Kind: ir.KindScalar},
						Number:            1,
					},
					{
						Name:        "_",
						Description: "noop field",
						Type:        ir.TypeRef{Name: "Boolean", Kind: ir.KindScalar, Nullable: true},
						Number:      0,
					},
				},
			},
		},
		Enums: []*ir.Enum{
			{
				Name:        "State",
				Description: "Review state.",
				Enum:        "reviews.v1.State",
				Values: []*ir.EnumValue{
					{Name: "ACTIVE", Number: 1, Description: "Active review."},
					{Name: "DELETED", Number: 2, DeprecationReason: "Use ACTIVE."},
				},
				Unspecified: &unspecified,
				Ignored:     []int32{3},
			},
		},
		Unions: []*ir.Union{
			{
				Name:        "ReviewSubject",
				Description: "Subject of a review.",
				Message:     "reviews.v1.ReviewSubject",
				Oneof:       "subject",
				Members: []*ir.UnionMember{
					{Type: "Review", Number: 1},
					{Type: "User", Number: 2},
				},
			},
		},
		Scalars: []string{"DateTime"},
	}
}

func TestEncodeMatchesGolden(t *testing.T) {
	t.Parallel()

	want, err := os.ReadFile(filepath.Join("testdata", "ir.json"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	got, err := ir.Encode(fullSubgraph())
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	if got != strings.TrimSuffix(string(want), "\n") {
		t.Errorf("Encode() mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	t.Parallel()

	want := fullSubgraph()
	encoded, err := ir.Encode(want)
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	got, err := ir.Decode(encoded)
	if err != nil {
		t.Fatalf("Decode() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("decoded IR differs from original:\ngot:  %+v\nwant: %+v", got, want)
	}

	reencoded, err := ir.Encode(got)
	if err != nil {
		t.Fatalf("Encode() after Decode error = %v", err)
	}
	if reencoded != encoded {
		t.Errorf("re-encoded IR differs:\ngot:\n%s\nwant:\n%s", reencoded, encoded)
	}
}

func TestEncodeKeyOrderAndIndent(t *testing.T) {
	t.Parallel()

	encoded, err := ir.Encode(fullSubgraph())
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	if !strings.HasPrefix(encoded, "{\n  \"version\": 3,\n  \"service\": ") {
		t.Errorf("Encode() did not start with indented version and service keys:\n%s", encoded)
	}
	keys := []string{`"version"`, `"service"`, `"federation"`, `"query"`, `"mutation"`, `"objects"`, `"inputs"`, `"enums"`, `"unions"`, `"scalars"`}
	last := -1
	for _, key := range keys {
		idx := strings.Index(encoded, key)
		if idx < 0 {
			t.Errorf("Encode() output is missing key %s", key)
			continue
		}
		if idx <= last {
			t.Errorf("Encode() key %s is out of struct field order", key)
		}
		last = idx
	}
}

func TestDecodeRejectsUnknownField(t *testing.T) {
	t.Parallel()

	encoded, err := ir.Encode(fullSubgraph())
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(encoded), &obj); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	obj["unexpected"] = true
	data, err := json.Marshal(obj)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	if _, err := ir.Decode(string(data)); err == nil {
		t.Fatal("Decode() error = nil, want an error for an unknown field")
	}
}

func TestDecodeRejectsUnknownNestedField(t *testing.T) {
	t.Parallel()

	data := `{
  "version": 3,
  "federation": "apollo2",
  "service": "reviews.v1.ReviewService",
  "objects": [
    {"name": "Review", "unexpected": true}
  ]
}`
	if _, err := ir.Decode(data); err == nil {
		t.Fatal("Decode() error = nil, want an error for an unknown nested field")
	}
}

func TestDecodeRejectsVersionMismatch(t *testing.T) {
	t.Parallel()

	for _, version := range []int{0, ir.Version + 1} {
		data := `{"version": ` + strconv.Itoa(version) + `, "service": "reviews.v1.ReviewService"}`
		if _, err := ir.Decode(data); err == nil {
			t.Errorf("Decode() with version %d error = nil, want an error", version)
		}
	}
}

func TestDecodeReportsVersionBeforeUnknownField(t *testing.T) {
	t.Parallel()

	data := `{"version": 4, "service": "reviews.v1.ReviewService", "futureField": true}`
	_, err := ir.Decode(data)
	if err == nil {
		t.Fatal("Decode() error = nil, want a version error")
	}
	if !strings.Contains(err.Error(), "version") {
		t.Errorf("Decode() error = %q, want it to report a version mismatch", err)
	}
}

func TestDecodeRejectsTrailingData(t *testing.T) {
	t.Parallel()

	data := `{"version": 3, "service": "reviews.v1.ReviewService"} {"version": 3}`
	if _, err := ir.Decode(data); err == nil {
		t.Fatal("Decode() error = nil, want an error for trailing data")
	}
}

func TestEncodeDecodeGraphqlFederationFields(t *testing.T) {
	t.Parallel()

	want := &ir.Subgraph{
		Version:    ir.Version,
		Service:    "reviews.v1.ReviewService",
		Federation: ir.FederationGraphQL,
		Query: []*ir.Field{{
			Name:     "userById",
			Type:     ir.TypeRef{Name: "User", Kind: ir.KindObject, Nullable: true},
			Args:     []*ir.Argument{{Name: "id", Type: ir.TypeRef{Name: "ID", Kind: ir.KindScalar}}},
			Lookup:   true,
			Internal: true,
			Source:   ir.FieldSource{KeyObject: &ir.KeyObjectSource{Key: "id"}},
		}},
		Objects: []*ir.Object{{
			Name:   "User",
			Key:    []string{"id"},
			Lookup: "userById",
			Fields: []*ir.Field{{
				Name:   "id",
				Type:   ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
				Source: ir.FieldSource{Key: &ir.KeySource{}},
			}},
		}},
	}
	encoded, err := ir.Encode(want)
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	for _, key := range []string{`"internal": true`, `"keyObject"`, `"lookup": "userById"`} {
		if !strings.Contains(encoded, key) {
			t.Errorf("Encode() output is missing %s:\n%s", key, encoded)
		}
	}
	got, err := ir.Decode(encoded)
	if err != nil {
		t.Fatalf("Decode() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("decoded IR differs from original:\ngot:  %+v\nwant: %+v", got, want)
	}
}

func TestOneOfInputRoundTrip(t *testing.T) {
	t.Parallel()

	want := &ir.Subgraph{
		Version:    ir.Version,
		Service:    "example.v1.ExampleService",
		Federation: ir.FederationApollo2,
		Query: []*ir.Field{{
			Name: "search",
			Type: ir.TypeRef{Name: "Result", Kind: ir.KindObject, Nullable: true},
			Args: []*ir.Argument{{
				Name:  "choice",
				Type:  ir.TypeRef{Name: "SearchRequestChoiceInput", Kind: ir.KindInput},
				Oneof: "choice",
			}},
			Source: ir.FieldSource{RPC: &ir.RPCSource{Procedure: "/example.v1.ExampleService/Search"}},
		}},
		Inputs: []*ir.Input{{
			Name:        "SearchRequestChoiceInput",
			Description: "Choice.",
			Message:     "example.v1.SearchRequest",
			OneOf:       true,
			Oneof:       "choice",
			Fields: []*ir.InputField{{
				Name:   "text",
				Type:   ir.TypeRef{Name: "String", Kind: ir.KindScalar, Nullable: true},
				Number: 1,
			}},
		}},
	}
	encoded, err := ir.Encode(want)
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	for _, key := range []string{`"oneOf": true`, `"oneof": "choice"`} {
		if !strings.Contains(encoded, key) {
			t.Errorf("Encode() output is missing %s:\n%s", key, encoded)
		}
	}
	got, err := ir.Decode(encoded)
	if err != nil {
		t.Fatalf("Decode() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("decoded IR differs from original:\ngot:  %+v\nwant: %+v", got, want)
	}
}
