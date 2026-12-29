package sdl_test

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	"github.com/proto-graphql/proto-graphql/go/internal/sdl"
)

func appendixA() *ir.Subgraph {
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
						Name:         "id",
						Type:         ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
						RequestField: 1,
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
				Lookup:     "review",
				Resolvable: true,
			},
			{
				Name: "User",
				Fields: []*ir.Field{
					{
						Name:   "id",
						Type:   ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
						Source: ir.FieldSource{Key: &ir.KeySource{}},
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
		Version:    ir.Version,
		Service:    "features.v1.FeatureService",
		Federation: ir.FederationApollo2,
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
								Description: "Search query.",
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
					{Name: "ACTIVE", Number: 1, Description: "Active item."},
					{Name: "DEPRECATED", Number: 2, DeprecationReason: "Use ACTIVE instead."},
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
		Version:    ir.Version,
		Service:    "plain.v1.PlainService",
		Federation: ir.FederationApollo2,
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
		Version:    ir.Version,
		Service:    "ping.v1.PingService",
		Federation: ir.FederationApollo2,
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

func shareableOnly() *ir.Subgraph {
	return &ir.Subgraph{
		Version:    ir.Version,
		Service:    "shared.v1.SharedService",
		Federation: ir.FederationApollo2,
		Objects: []*ir.Object{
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
	}
}

func details() *ir.Subgraph {
	return &ir.Subgraph{
		Version:    ir.Version,
		Service:    "details.v1.DetailService",
		Federation: ir.FederationApollo2,
		Query: []*ir.Field{
			{
				Name:        "search",
				Description: "Searches things across\nmultiple lines.",
				Type:        ir.TypeRef{Name: "Thing", Kind: ir.KindObject, List: true, Nullable: true},
				Args: []*ir.Argument{
					{
						Name:         "pageSize",
						Description:  "Maximum number of items.\nLine two.",
						Type:         ir.TypeRef{Name: "Int", Kind: ir.KindScalar, Nullable: true},
						RequestField: 1,
					},
					{
						Name:              "cursor",
						DeprecationReason: "Use \"pageSize\" and\nnon-ASCII: 検索\\path",
						Type:              ir.TypeRef{Name: "String", Kind: ir.KindScalar, Nullable: true},
						RequestField:      2,
					},
				},
				Source: ir.FieldSource{RPC: &ir.RPCSource{
					Procedure:     "/details.v1.DetailService/Search",
					ResponseField: 1,
				}},
			},
		},
		Objects: []*ir.Object{
			{
				Name:        "Thing",
				Description: `A thing with """triple quotes""" inside.`,
				Message:     "details.v1.Thing",
				Fields: []*ir.Field{
					{
						Name:   "id",
						Type:   ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
						Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}},
					},
					{
						Name:        "note",
						Description: `Ends with a backslash\`,
						Type:        ir.TypeRef{Name: "String", Kind: ir.KindScalar, Nullable: true},
						Source:      ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 2}},
					},
					{
						Name:        "banner",
						Description: "Control \x1b char",
						Type:        ir.TypeRef{Name: "String", Kind: ir.KindScalar, Nullable: true},
						Source:      ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 3}},
					},
					{
						Name:        "multi",
						Description: "First line.\nSecond line.",
						Type:        ir.TypeRef{Name: "String", Kind: ir.KindScalar, Nullable: true},
						Source:      ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 4}},
					},
				},
			},
			{
				Name:        "Empty",
				Description: "Message with no fields.",
				Message:     "details.v1.Empty",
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
				Name:        "EmptyInput",
				Description: "Input for an empty message.",
				Message:     "details.v1.Empty",
				Fields: []*ir.InputField{
					{
						Name:        "_",
						Description: "noop field",
						Type:        ir.TypeRef{Name: "Boolean", Kind: ir.KindScalar, Nullable: true},
						Number:      0,
					},
				},
			},
			{
				Name:    "ThingFilter",
				Message: "details.v1.ThingFilter",
				Fields: []*ir.InputField{
					{
						Name:              "old",
						Description:       "Old filter.",
						DeprecationReason: `Backslash \ and "quote"`,
						Type:              ir.TypeRef{Name: "String", Kind: ir.KindScalar, Nullable: true},
						Number:            1,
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
		{name: "shareable_only", ir: shareableOnly()},
		{name: "details", ir: details()},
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

func TestGoldenParsesWithGQLParser(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		ir   *ir.Subgraph
	}{
		{name: "appendix_a", ir: appendixA()},
		{name: "features", ir: features()},
		{name: "plain", ir: plain()},
		{name: "query_only", ir: queryOnly()},
		{name: "shareable_only", ir: shareableOnly()},
		{name: "details", ir: details()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			golden, err := os.ReadFile(filepath.Join("testdata", tc.name+".graphql"))
			if err != nil {
				t.Fatalf("read golden: %v", err)
			}
			doc, err := parser.ParseSchema(&ast.Source{Name: tc.name + ".graphql", Input: string(golden)})
			if err != nil {
				t.Fatalf("ParseSchema() error = %v\n%s", err, golden)
			}
			if got, want := astDescriptions(doc), irDescriptions(tc.ir); !reflect.DeepEqual(got, want) {
				t.Errorf("descriptions differ:\ngot:  %q\nwant: %q", got, want)
			}
			if got, want := astDeprecations(doc), irDeprecations(tc.ir); !reflect.DeepEqual(got, want) {
				t.Errorf("deprecation reasons differ:\ngot:  %q\nwant: %q", got, want)
			}
		})
	}
}

func astDescriptions(doc *ast.SchemaDocument) []string {
	descriptions := []string{}
	for _, def := range doc.Definitions {
		if def.Description != "" {
			descriptions = append(descriptions, def.Description)
		}
		for _, f := range def.Fields {
			if f.Description != "" {
				descriptions = append(descriptions, f.Description)
			}
			for _, a := range f.Arguments {
				if a.Description != "" {
					descriptions = append(descriptions, a.Description)
				}
			}
		}
		for _, ev := range def.EnumValues {
			if ev.Description != "" {
				descriptions = append(descriptions, ev.Description)
			}
		}
	}
	return descriptions
}

func irDescriptions(s *ir.Subgraph) []string {
	descriptions := []string{}
	addField := func(f *ir.Field) {
		if f.Description != "" {
			descriptions = append(descriptions, f.Description)
		}
		for _, a := range f.Args {
			if a.Description != "" {
				descriptions = append(descriptions, a.Description)
			}
		}
	}
	for _, f := range s.Query {
		addField(f)
	}
	for _, f := range s.Mutation {
		addField(f)
	}
	for _, o := range s.Objects {
		if o.Description != "" {
			descriptions = append(descriptions, o.Description)
		}
		for _, f := range o.Fields {
			addField(f)
		}
	}
	for _, in := range s.Inputs {
		if in.Description != "" {
			descriptions = append(descriptions, in.Description)
		}
		for _, f := range in.Fields {
			if f.Description != "" {
				descriptions = append(descriptions, f.Description)
			}
		}
	}
	for _, e := range s.Enums {
		if e.Description != "" {
			descriptions = append(descriptions, e.Description)
		}
		for _, v := range e.Values {
			if v.Description != "" {
				descriptions = append(descriptions, v.Description)
			}
		}
	}
	for _, u := range s.Unions {
		if u.Description != "" {
			descriptions = append(descriptions, u.Description)
		}
	}
	return descriptions
}

func astDeprecations(doc *ast.SchemaDocument) []string {
	reasons := []string{}
	for _, def := range doc.Definitions {
		for _, f := range def.Fields {
			if r := deprecationReason(f.Directives); r != "" {
				reasons = append(reasons, r)
			}
			for _, a := range f.Arguments {
				if r := deprecationReason(a.Directives); r != "" {
					reasons = append(reasons, r)
				}
			}
		}
		for _, ev := range def.EnumValues {
			if r := deprecationReason(ev.Directives); r != "" {
				reasons = append(reasons, r)
			}
		}
	}
	return reasons
}

func deprecationReason(directives ast.DirectiveList) string {
	d := directives.ForName("deprecated")
	if d == nil {
		return ""
	}
	arg := d.Arguments.ForName("reason")
	if arg == nil {
		return ""
	}
	return arg.Value.Raw
}

func irDeprecations(s *ir.Subgraph) []string {
	reasons := []string{}
	addField := func(f *ir.Field) {
		if f.DeprecationReason != "" {
			reasons = append(reasons, f.DeprecationReason)
		}
		for _, a := range f.Args {
			if a.DeprecationReason != "" {
				reasons = append(reasons, a.DeprecationReason)
			}
		}
	}
	for _, f := range s.Query {
		addField(f)
	}
	for _, f := range s.Mutation {
		addField(f)
	}
	for _, o := range s.Objects {
		for _, f := range o.Fields {
			addField(f)
		}
	}
	for _, in := range s.Inputs {
		for _, f := range in.Fields {
			if f.DeprecationReason != "" {
				reasons = append(reasons, f.DeprecationReason)
			}
		}
	}
	for _, e := range s.Enums {
		for _, v := range e.Values {
			if v.DeprecationReason != "" {
				reasons = append(reasons, v.DeprecationReason)
			}
		}
	}
	return reasons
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

func TestPrintOneOfInput(t *testing.T) {
	t.Parallel()

	s := &ir.Subgraph{
		Version:    ir.Version,
		Federation: ir.FederationApollo2,
		Inputs: []*ir.Input{
			{
				Name:    "ParentInput",
				Message: "example.v1.Parent",
				Fields:  []*ir.InputField{{Name: "normal", Type: ir.TypeRef{Name: "String", Kind: ir.KindScalar}, Number: 1}},
			},
			{
				Name:    "ParentRequiredOneofInput",
				Message: "example.v1.Parent",
				OneOf:   true,
				Oneof:   "required_oneof",
			},
		},
	}
	s.Inputs[0].Fields = append(s.Inputs[0].Fields, &ir.InputField{
		Name:  "requiredOneof",
		Type:  ir.TypeRef{Name: "ParentRequiredOneofInput", Kind: ir.KindInput},
		Oneof: "required_oneof",
	})
	s.Inputs[1].Fields = []*ir.InputField{
		{Name: "a", Type: ir.TypeRef{Name: "AInput", Kind: ir.KindInput, Nullable: true}, Number: 2},
		{Name: "b", Type: ir.TypeRef{Name: "BInput", Kind: ir.KindInput, Nullable: true}, Number: 3},
	}
	got := sdl.Print(s)
	want := `extend schema
  @link(url: "https://specs.apollo.dev/federation/v2.0")

input ParentInput {
  normal: String!
  requiredOneof: ParentRequiredOneofInput!
}

input ParentRequiredOneofInput @oneOf {
  a: AInput
  b: BInput
}
`
	if got != want {
		t.Errorf("Print() mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
	if strings.Contains(got, "directive @oneOf") {
		t.Errorf("Print() must not declare @oneOf:\n%s", got)
	}
}

func TestPrintFederationDirectives(t *testing.T) {
	t.Parallel()

	s := &ir.Subgraph{
		Version:    ir.Version,
		Federation: ir.FederationApollo2,
		Query: []*ir.Field{{
			Name:   "review",
			Type:   ir.TypeRef{Name: "Review", Kind: ir.KindObject, Nullable: true},
			Args:   []*ir.Argument{{Name: "id", Type: ir.TypeRef{Name: "ID", Kind: ir.KindScalar}}},
			Lookup: true,
			Source: ir.FieldSource{RPC: &ir.RPCSource{Procedure: "/r.R/GetReview"}},
		}},
		Objects: []*ir.Object{
			{
				Name:    "Review",
				Message: "r.Review",
				Fields: []*ir.Field{{
					Name:   "id",
					Type:   ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
					Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}},
				}},
				Key:        []string{"id"},
				Resolvable: true,
			},
			{
				Name: "User",
				Fields: []*ir.Field{
					{
						Name:   "id",
						Type:   ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
						Source: ir.FieldSource{Key: &ir.KeySource{}},
					},
					{
						Name:   "reviews",
						Type:   ir.TypeRef{Name: "Review", Kind: ir.KindObject, List: true, Nullable: true},
						Source: ir.FieldSource{RPC: &ir.RPCSource{Procedure: "/r.R/ListReviews"}},
					},
				},
				Key:        []string{"id"},
				Resolvable: true,
			},
			{
				Name: "Ghost",
				Fields: []*ir.Field{{
					Name:   "id",
					Type:   ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
					Source: ir.FieldSource{Key: &ir.KeySource{}},
				}},
				Key: []string{"id"},
			},
			{
				Name:      "Shared",
				Shareable: true,
				Fields: []*ir.Field{{
					Name:   "name",
					Type:   ir.TypeRef{Name: "String", Kind: ir.KindScalar},
					Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}},
				}},
			},
		},
	}
	got := sdl.Print(s)
	want := `extend schema
  @link(url: "https://specs.apollo.dev/federation/v2.0", import: ["@key", "@shareable"])

type Query {
  review(id: ID!): Review
}

type Review @key(fields: "id") {
  id: ID!
}

type User @key(fields: "id") {
  id: ID!
  reviews: [Review!]
}

type Ghost @key(fields: "id", resolvable: false) {
  id: ID!
}

type Shared @shareable {
  name: String!
}
`
	if got != want {
		t.Errorf("Print() mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
	if strings.Contains(got, "@lookup") || strings.Contains(got, "@internal") {
		t.Errorf("Print() must not emit @lookup or @internal:\n%s", got)
	}
}

func TestPrintLinkWithoutImports(t *testing.T) {
	t.Parallel()

	s := &ir.Subgraph{
		Version:    ir.Version,
		Federation: ir.FederationApollo2,
		Objects: []*ir.Object{{
			Name:   "Plain",
			Fields: []*ir.Field{{Name: "name", Type: ir.TypeRef{Name: "String", Kind: ir.KindScalar}}},
		}},
	}
	got := sdl.Print(s)
	if !strings.HasPrefix(got, "extend schema\n  @link(url: \"https://specs.apollo.dev/federation/v2.0\")\n") {
		t.Errorf("Print() = %q, want @link without import", got)
	}
}

func TestPrintDoesNotEmitLinkDirective(t *testing.T) {
	t.Parallel()

	for name, base := range map[string]*ir.Subgraph{
		"appendix_a": appendixA(),
		"features":   features(),
		"plain":      plain(),
	} {
		s := *base
		s.Federation = ir.FederationGraphQL
		got := sdl.Print(&s)
		if strings.Contains(got, "@link") || strings.Contains(got, "extend schema") {
			t.Errorf("%s: Print() must not emit @link:\n%s", name, got)
		}
	}
}

func TestPrintGraphqlDialectDirectives(t *testing.T) {
	t.Parallel()

	s := &ir.Subgraph{
		Version:    ir.Version,
		Federation: ir.FederationGraphQL,
		Query: []*ir.Field{
			{
				Name:     "review",
				Type:     ir.TypeRef{Name: "Review", Kind: ir.KindObject, Nullable: true},
				Args:     []*ir.Argument{{Name: "id", Type: ir.TypeRef{Name: "ID", Kind: ir.KindScalar}}},
				Lookup:   true,
				Internal: true,
				Source:   ir.FieldSource{RPC: &ir.RPCSource{Procedure: "/r.R/GetReview"}},
			},
		},
		Objects: []*ir.Object{{
			Name:    "Review",
			Message: "r.Review",
			Fields: []*ir.Field{{
				Name:   "id",
				Type:   ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
				Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}},
			}},
			Key: []string{"id"},
		}},
	}
	got := sdl.Print(s)
	want := `type Query {
  review(id: ID!): Review @lookup @internal
}

type Review @key(fields: "id") {
  id: ID!
}
`
	if got != want {
		t.Errorf("Print() mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestPrintApollo2Dialect(t *testing.T) {
	t.Parallel()

	s := &ir.Subgraph{
		Version:    ir.Version,
		Federation: ir.FederationApollo2,
		Query: []*ir.Field{{
			Name:   "review",
			Type:   ir.TypeRef{Name: "Review", Kind: ir.KindObject, Nullable: true},
			Args:   []*ir.Argument{{Name: "id", Type: ir.TypeRef{Name: "ID", Kind: ir.KindScalar}}},
			Lookup: true,
			Source: ir.FieldSource{RPC: &ir.RPCSource{Procedure: "/r.R/GetReview"}},
		}},
		Objects: []*ir.Object{
			{
				Name:    "Review",
				Message: "r.Review",
				Fields: []*ir.Field{{
					Name:   "id",
					Type:   ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
					Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}},
				}},
				Key:        []string{"id"},
				Resolvable: true,
			},
			{
				Name: "User",
				Fields: []*ir.Field{
					{
						Name:   "id",
						Type:   ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
						Source: ir.FieldSource{Key: &ir.KeySource{}},
					},
					{
						Name:   "reviews",
						Type:   ir.TypeRef{Name: "Review", Kind: ir.KindObject, List: true, Nullable: true},
						Source: ir.FieldSource{RPC: &ir.RPCSource{Procedure: "/r.R/ListReviews"}},
					},
				},
				Key:        []string{"id"},
				Resolvable: true,
			},
			{
				Name: "Ghost",
				Fields: []*ir.Field{{
					Name:   "id",
					Type:   ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
					Source: ir.FieldSource{Key: &ir.KeySource{}},
				}},
				Key: []string{"id"},
			},
			{
				Name:      "Shared",
				Shareable: true,
				Fields: []*ir.Field{{
					Name:   "name",
					Type:   ir.TypeRef{Name: "String", Kind: ir.KindScalar},
					Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}},
				}},
			},
		},
	}
	got := sdl.Print(s)
	want := `extend schema
  @link(url: "https://specs.apollo.dev/federation/v2.0", import: ["@key", "@shareable"])

type Query {
  review(id: ID!): Review
}

type Review @key(fields: "id") {
  id: ID!
}

type User @key(fields: "id") {
  id: ID!
  reviews: [Review!]
}

type Ghost @key(fields: "id", resolvable: false) {
  id: ID!
}

type Shared @shareable {
  name: String!
}
`
	if got != want {
		t.Errorf("Print() mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
	if strings.Contains(got, "@lookup") || strings.Contains(got, "@internal") {
		t.Errorf("apollo2 Print() must not emit @lookup or @internal:\n%s", got)
	}
}

func TestPrintApollo2LinkWithoutImports(t *testing.T) {
	t.Parallel()

	s := &ir.Subgraph{
		Version:    ir.Version,
		Federation: ir.FederationApollo2,
		Objects: []*ir.Object{{
			Name:   "Plain",
			Fields: []*ir.Field{{Name: "name", Type: ir.TypeRef{Name: "String", Kind: ir.KindScalar}}},
		}},
	}
	got := sdl.Print(s)
	if !strings.HasPrefix(got, "extend schema\n  @link(url: \"https://specs.apollo.dev/federation/v2.0\")\n") {
		t.Errorf("Print() = %q, want @link without import", got)
	}
}
