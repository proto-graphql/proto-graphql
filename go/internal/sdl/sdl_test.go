package sdl_test

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	"github.com/proto-graphql/proto-graphql/go/internal/sdl"
)

func appendixA() *ir.Subgraph {
	return &ir.Subgraph{
		Version: ir.Version,
		Service: "reviews.v1.ReviewService",
		Query: []*ir.Field{
			{
				Name: "review",
				Type: ir.TypeRef{Name: "Review", Kind: ir.KindObject, Nullable: true},
				Args: []*ir.Argument{
					{
						Name:         "id",
						Type:         ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
						RequestField: 1,
					},
				},
				Source: ir.FieldSource{
					RPC: &ir.RPCSource{
						Procedure:     "/reviews.v1.ReviewService/GetReview",
						ResponseField: 1,
					},
				},
			},
			{
				Name: "reviewsByUser",
				Type: ir.TypeRef{Name: "Review", Kind: ir.KindObject, List: true, Nullable: true},
				Args: []*ir.Argument{
					{
						Name:         "userId",
						Type:         ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
						RequestField: 1,
					},
					{
						Name:         "pageSize",
						Type:         ir.TypeRef{Name: "Int", Kind: ir.KindScalar, Nullable: true},
						RequestField: 2,
					},
				},
				Source: ir.FieldSource{
					RPC: &ir.RPCSource{
						Procedure:     "/reviews.v1.ReviewService/ListReviewsByUser",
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
						Name: "input",
						Type: ir.TypeRef{Name: "CreateReviewRequestInput", Kind: ir.KindInput},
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
				Name:    "Review",
				Message: "reviews.v1.Review",
				Fields: []*ir.Field{
					{
						Name:   "id",
						Type:   ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
						Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}},
					},
					{
						Name:   "body",
						Type:   ir.TypeRef{Name: "String", Kind: ir.KindScalar},
						Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 2}},
					},
					{
						Name: "author",
						Type: ir.TypeRef{Name: "User", Kind: ir.KindObject, Nullable: true},
						Source: ir.FieldSource{Reference: &ir.ReferenceSource{
							Number: 3,
							Key:    "id",
						}},
					},
				},
				Key:        []string{"id"},
				Resolvable: true,
				EntityResolver: &ir.Batch{
					Procedure:   "/reviews.v1.ReviewService/BatchGetReviews",
					KeyField:    1,
					EntityField: 1,
					EntityKey:   1,
				},
			},
			{
				Name: "User",
				Fields: []*ir.Field{
					{
						Name: "id",
						Type: ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
					},
					{
						Name: "reviews",
						Type: ir.TypeRef{Name: "Review", Kind: ir.KindObject, List: true, Nullable: true},
						Args: []*ir.Argument{
							{
								Name:         "pageSize",
								Type:         ir.TypeRef{Name: "Int", Kind: ir.KindScalar, Nullable: true},
								RequestField: 2,
							},
						},
						Source: ir.FieldSource{
							RPC: &ir.RPCSource{
								Procedure: "/reviews.v1.ReviewService/ListReviewsByUser",
								Bindings: []*ir.Binding{
									{RequestField: 1, ParentField: "id"},
								},
								ResponseField: 1,
							},
						},
					},
				},
				Key:        []string{"id"},
				Resolvable: true,
			},
			{
				Name:    "CreateReviewResponse",
				Message: "reviews.v1.CreateReviewResponse",
				Fields: []*ir.Field{
					{
						Name:   "review",
						Type:   ir.TypeRef{Name: "Review", Kind: ir.KindObject, Nullable: true},
						Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}},
					},
				},
			},
		},
		Inputs: []*ir.Input{
			{
				Name:    "CreateReviewRequestInput",
				Message: "reviews.v1.CreateReviewRequest",
				Fields: []*ir.InputField{
					{
						Name:   "body",
						Type:   ir.TypeRef{Name: "String", Kind: ir.KindScalar},
						Number: 1,
					},
					{
						Name:   "authorId",
						Type:   ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
						Number: 2,
					},
				},
			},
		},
	}
}

func features() *ir.Subgraph {
	unspecified := int32(0)
	return &ir.Subgraph{
		Version: ir.Version,
		Service: "features.v1.FeatureService",
		Objects: []*ir.Object{
			{
				Name:        "Thing",
				Description: "A documented thing.\nSpans two lines.",
				Message:     "features.v1.Thing",
				Fields: []*ir.Field{
					{
						Name:        "id",
						Description: "The identifier.",
						Type:        ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
						Source:      ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}},
					},
					{
						Name:              "oldName",
						DeprecationReason: `Use "id" instead`,
						Type:              ir.TypeRef{Name: "String", Kind: ir.KindScalar, Nullable: true},
						Source:            ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 2}},
					},
					{
						Name:   "tags",
						Type:   ir.TypeRef{Name: "String", Kind: ir.KindScalar, List: true},
						Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 3}},
					},
					{
						Name:   "reviews",
						Type:   ir.TypeRef{Name: "Thing", Kind: ir.KindObject, List: true, Nullable: true},
						Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 4}},
					},
					{
						Name:        "remark",
						Description: `Ends with a quote"`,
						Type:        ir.TypeRef{Name: "String", Kind: ir.KindScalar},
						Source:      ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 5}},
					},
					{
						Name:        "quoted",
						Description: `Contains """triple quotes""" inside.`,
						Type:        ir.TypeRef{Name: "String", Kind: ir.KindScalar},
						Source:      ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 6}},
					},
					{
						Name: "search",
						Args: []*ir.Argument{
							{
								Name:        "query",
								Description: "Not printed in SDL.",
								Type:        ir.TypeRef{Name: "String", Kind: ir.KindScalar},
							},
						},
						Type:   ir.TypeRef{Name: "Thing", Kind: ir.KindObject, List: true, Nullable: true},
						Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 7}},
					},
				},
				Key:        []string{"id"},
				Resolvable: true,
				Shareable:  true,
			},
			{
				Name:        "External",
				Description: "Defined by another subgraph.",
				Fields: []*ir.Field{
					{
						Name: "id",
						Type: ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
					},
				},
				Key: []string{"id"},
			},
			{
				Name:      "Shared",
				Shareable: true,
				Fields: []*ir.Field{
					{
						Name:   "name",
						Type:   ir.TypeRef{Name: "String", Kind: ir.KindScalar},
						Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}},
					},
				},
			},
		},
		Inputs: []*ir.Input{
			{
				Name:        "ThingFilter",
				Description: "Filter for things.",
				Message:     "features.v1.ThingFilter",
				Fields: []*ir.InputField{
					{
						Name:        "status",
						Description: "Filter by status.",
						Type:        ir.TypeRef{Name: "Status", Kind: ir.KindEnum, Nullable: true},
						Number:      1,
					},
					{
						Name:   "ids",
						Type:   ir.TypeRef{Name: "ID", Kind: ir.KindScalar, List: true, Nullable: true},
						Number: 2,
					},
				},
			},
		},
		Enums: []*ir.Enum{
			{
				Name:        "Status",
				Description: "Life cycle status.",
				Enum:        "features.v1.Status",
				Values: []*ir.EnumValue{
					{Name: "STATUS_UNSPECIFIED", Number: 0},
					{Name: "ACTIVE", Number: 1, Description: "Active item."},
					{Name: "DEPRECATED", Number: 2, DeprecationReason: "Use ACTIVE instead."},
					{Name: "LEGACY", Number: 3},
				},
				Unspecified: &unspecified,
				Ignored:     []int32{3},
			},
		},
		Unions: []*ir.Union{
			{
				Name:        "SearchResult",
				Description: "A search hit.",
				Message:     "features.v1.SearchResult",
				Oneof:       "result",
				Members: []*ir.UnionMember{
					{Type: "Thing", Number: 1},
					{Type: "External", Number: 2},
				},
			},
		},
		Scalars: []string{"DateTime", "Int64"},
	}
}

func plain() *ir.Subgraph {
	return &ir.Subgraph{
		Version: ir.Version,
		Service: "plain.v1.PlainService",
		Objects: []*ir.Object{
			{
				Name:        "Plain",
				Description: "A plain object.",
				Message:     "plain.v1.Plain",
				Fields: []*ir.Field{
					{
						Name:   "name",
						Type:   ir.TypeRef{Name: "String", Kind: ir.KindScalar},
						Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}},
					},
				},
			},
		},
	}
}

func queryOnly() *ir.Subgraph {
	return &ir.Subgraph{
		Version: ir.Version,
		Service: "ping.v1.PingService",
		Query: []*ir.Field{
			{
				Name: "ping",
				Type: ir.TypeRef{Name: "Boolean", Kind: ir.KindScalar},
				Source: ir.FieldSource{
					RPC: &ir.RPCSource{
						Procedure:   "/ping.v1.PingService/Ping",
						ReturnsTrue: true,
					},
				},
			},
		},
	}
}

func TestPrintGolden(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		ir   *ir.Subgraph
	}{
		{name: "appendix_a", ir: appendixA()},
		{name: "features", ir: features()},
		{name: "plain", ir: plain()},
		{name: "query_only", ir: queryOnly()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			want, err := os.ReadFile(filepath.Join("testdata", tc.name+".graphql"))
			if err != nil {
				t.Fatalf("read golden: %v", err)
			}
			got := sdl.Print(tc.ir)
			if got != string(want) {
				t.Errorf("Print() mismatch:\ngot:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestPrintMatchesAppendixASchema(t *testing.T) {
	t.Parallel()

	want, err := os.ReadFile(filepath.Join("testdata", "appendix_a_design.graphql"))
	if err != nil {
		t.Fatalf("read design schema: %v", err)
	}
	got := sdl.Print(appendixA())
	if normalizeSDL(got) != normalizeSDL(string(want)) {
		t.Errorf("Print() differs from the design appendix schema:\ngot:\n%s\nwant:\n%s", normalizeSDL(got), normalizeSDL(string(want)))
	}
}

// normalizeSDL removes comments, ignores definition order, and aligns the
// federation URL version so the printer output can be compared with the
// illustrative schema in the design document.
func normalizeSDL(text string) string {
	text = strings.ReplaceAll(text, "federation/v2.x", "federation/v2.0")
	var defs []string
	var current []string
	flush := func() {
		if len(current) > 0 {
			defs = append(defs, strings.Join(current, "\n"))
			current = nil
		}
	}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		if trimmed == "" {
			flush()
			continue
		}
		current = append(current, strings.TrimRight(line, " \t"))
	}
	flush()
	sort.Strings(defs)
	return strings.Join(defs, "\n\n") + "\n"
}
