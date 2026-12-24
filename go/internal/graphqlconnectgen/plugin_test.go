package graphqlconnectgen

import (
	"context"
	"flag"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	"github.com/proto-graphql/proto-graphql/go/internal/translate"
)

var update = flag.Bool("update", false, "update golden files")

type fixtureSet struct {
	protos   map[string]*descriptorpb.FileDescriptorProto
	services map[protoreflect.FullName]protoreflect.ServiceDescriptor
}

func compileFixtures(t *testing.T) *fixtureSet {
	t.Helper()
	var names []string
	err := filepath.WalkDir("testdata", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || filepath.Ext(path) != ".proto" {
			return nil
		}
		rel, err := filepath.Rel("testdata", path)
		if err != nil {
			return err
		}
		names = append(names, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("walk testdata: %v", err)
	}
	sort.Strings(names)
	compiler := protocompile.Compiler{
		Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{
			ImportPaths: []string{"testdata", "../../../proto"},
		}),
		SourceInfoMode: protocompile.SourceInfoStandard,
	}
	compiled, err := compiler.Compile(context.Background(), names...)
	if err != nil {
		t.Fatalf("compile testdata: %v", err)
	}
	set := &fixtureSet{
		protos:   map[string]*descriptorpb.FileDescriptorProto{},
		services: map[protoreflect.FullName]protoreflect.ServiceDescriptor{},
	}
	seen := map[string]bool{}
	var visit func(file protoreflect.FileDescriptor)
	visit = func(file protoreflect.FileDescriptor) {
		if file == nil || seen[file.Path()] {
			return
		}
		seen[file.Path()] = true
		set.protos[file.Path()] = protodesc.ToFileDescriptorProto(file)
		for i := 0; i < file.Services().Len(); i++ {
			svc := file.Services().Get(i)
			set.services[svc.FullName()] = svc
		}
		imports := file.Imports()
		for i := 0; i < imports.Len(); i++ {
			if imp := imports.Get(i); imp.FileDescriptor != nil {
				visit(imp.FileDescriptor)
			}
		}
	}
	for _, file := range compiled {
		visit(file)
	}
	return set
}

func buildRequest(t *testing.T, set *fixtureSet, toGenerate []string, parameter string) *pluginpb.CodeGeneratorRequest {
	t.Helper()
	var files []*descriptorpb.FileDescriptorProto
	seen := map[string]bool{}
	var add func(name string)
	add = func(name string) {
		if seen[name] {
			return
		}
		desc := set.protos[name]
		if desc == nil {
			t.Fatalf("no descriptor for %q", name)
		}
		seen[name] = true
		for _, dep := range desc.GetDependency() {
			add(dep)
		}
		files = append(files, desc)
	}
	for _, name := range toGenerate {
		add(name)
	}
	return &pluginpb.CodeGeneratorRequest{
		FileToGenerate: toGenerate,
		Parameter:      proto.String(parameter),
		ProtoFile:      files,
		CompilerVersion: &pluginpb.Version{
			Major: proto.Int32(0),
			Minor: proto.Int32(0),
			Patch: proto.Int32(1),
		},
	}
}

func runPlugin(t *testing.T, set *fixtureSet, toGenerate []string, parameter string) *pluginpb.CodeGeneratorResponse {
	t.Helper()
	req := buildRequest(t, set, toGenerate, parameter)
	data, err := proto.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	decoded := &pluginpb.CodeGeneratorRequest{}
	if err := proto.Unmarshal(data, decoded); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}
	return Generate(decoded)
}

func responseFiles(t *testing.T, resp *pluginpb.CodeGeneratorResponse) map[string]string {
	t.Helper()
	if err := resp.GetError(); err != "" {
		t.Fatalf("response error = %q, want none", err)
	}
	files := map[string]string{}
	for _, file := range resp.GetFile() {
		if _, ok := files[file.GetName()]; ok {
			t.Fatalf("duplicate output file %q", file.GetName())
		}
		files[file.GetName()] = file.GetContent()
	}
	return files
}

func compareGoldenDir(t *testing.T, dir string, got map[string]string) {
	t.Helper()
	if *update {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatalf("remove golden dir %s: %v", dir, err)
		}
		for name, content := range got {
			path := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatalf("mkdir golden dir: %v", err)
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatalf("write golden %s: %v", path, err)
			}
		}
		return
	}
	want := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		want[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	if err != nil {
		t.Fatalf("read golden dir %s: %v", dir, err)
	}
	if !reflect.DeepEqual(got, want) {
		gotNames := sortedKeys(got)
		wantNames := sortedKeys(want)
		t.Errorf("golden %s mismatch:\ngot files:  %v\nwant files: %v", dir, gotNames, wantNames)
		for _, name := range gotNames {
			if wantContent, ok := want[name]; ok && wantContent != got[name] {
				t.Errorf("golden %s content mismatch:\ngot:\n%s\nwant:\n%s", name, got[name], wantContent)
			}
		}
	}
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func TestGenerateGolden(t *testing.T) {
	set := compileFixtures(t)
	cases := []struct {
		name        string
		files       []string
		parameter   string
		options     translate.Options
		wantNames   []string
		wantPresent []string
		wantAbsent  []string
	}{
		{
			name:        "appendix",
			files:       []string{"reviews/v1/reviews.proto"},
			wantNames:   []string{"example.com/gen/reviews/v1/reviewsv1graphqlconnect/reviews.graphqlconnect.go"},
			wantPresent: []string{"ReviewServiceSubgraph"},
		},
		{
			name:      "appendix_source_relative",
			files:     []string{"reviews/v1/reviews.proto"},
			parameter: "paths=source_relative",
			wantNames: []string{"reviews/v1/reviewsv1graphqlconnect/reviews.graphqlconnect.go"},
		},
		{
			name:      "appendix_module",
			files:     []string{"reviews/v1/reviews.proto"},
			parameter: "module=example.com/gen",
			wantNames: []string{"reviews/v1/reviewsv1graphqlconnect/reviews.graphqlconnect.go"},
		},
		{
			name:        "mixed_services",
			files:       []string{"mixed/v1/mixed.proto"},
			wantNames:   []string{"example.com/gen/mixed/v1/mixedv1graphqlconnect/mixed.graphqlconnect.go"},
			wantPresent: []string{"MixedServiceSubgraph"},
			wantAbsent:  []string{"PlainServiceSubgraph"},
		},
		{
			name:        "imports_only",
			files:       []string{"imports/v1/imports.proto"},
			wantNames:   []string{"example.com/gen/imports/v1/importsv1graphqlconnect/imports.graphqlconnect.go"},
			wantPresent: []string{"LocalServiceSubgraph"},
			wantAbsent:  []string{"ExternalServiceSubgraph"},
		},
		{
			name:      "custom_options",
			files:     []string{"custom/v1/custom.proto"},
			parameter: "scalar=int64=BigInt,scalar=custom.v1.Stamp=Instant,shareable=custom.v1.Money,shareable=custom.v1.Tag",
			options: translate.Options{
				Scalars:   map[string]string{"int64": "BigInt", "custom.v1.Stamp": "Instant"},
				Shareable: []string{"custom.v1.Money", "custom.v1.Tag"},
			},
			wantNames: []string{"example.com/gen/custom/v1/customv1graphqlconnect/custom.graphqlconnect.go"},
		},
		{
			name:      "backticks",
			files:     []string{"backticks/v1/backticks.proto"},
			wantNames: []string{"example.com/gen/backticks/v1/backticksv1graphqlconnect/backticks.graphqlconnect.go"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := runPlugin(t, set, tc.files, tc.parameter)
			if resp.GetSupportedFeatures() != uint64(pluginpb.CodeGeneratorResponse_FEATURE_PROTO3_OPTIONAL) {
				t.Errorf("SupportedFeatures = %d, want %d", resp.GetSupportedFeatures(), pluginpb.CodeGeneratorResponse_FEATURE_PROTO3_OPTIONAL)
			}
			if resp.MinimumEdition != nil || resp.MaximumEdition != nil {
				t.Errorf("editions declared: minimum=%v maximum=%v", resp.MinimumEdition, resp.MaximumEdition)
			}
			files := responseFiles(t, resp)
			var gotNames []string
			for name := range files {
				gotNames = append(gotNames, name)
			}
			sort.Strings(gotNames)
			if !reflect.DeepEqual(gotNames, tc.wantNames) {
				t.Fatalf("output files = %v, want %v", gotNames, tc.wantNames)
			}
			for name, content := range files {
				for _, present := range tc.wantPresent {
					if !strings.Contains(content, present) {
						t.Errorf("%s does not contain %q", name, present)
					}
				}
				for _, absent := range tc.wantAbsent {
					if strings.Contains(content, absent) {
						t.Errorf("%s contains %q, want absent", name, absent)
					}
				}
				checkGeneratedFile(t, name, content)
				checkEmbeddedIRMatches(t, set, tc.files, tc.options, content)
			}
			compareGoldenDir(t, filepath.Join("testdata", "golden", tc.name), files)
		})
	}
}

func checkGeneratedFile(t *testing.T, name, content string) {
	t.Helper()
	formatted, err := format.Source([]byte(content))
	if err != nil {
		t.Fatalf("%s: format.Source() error = %v", name, err)
	}
	if string(formatted) != content {
		t.Errorf("%s is not gofmt-clean:\ngot:\n%s\ngofmt:\n%s", name, content, formatted)
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, content, parser.ParseComments)
	if err != nil {
		t.Fatalf("%s: parser.ParseFile() error = %v", name, err)
	}
	if len(file.Imports) != 1 {
		t.Fatalf("%s: imports = %d, want 1", name, len(file.Imports))
	}
	importPath, err := strconv.Unquote(file.Imports[0].Path.Value)
	if err != nil {
		t.Fatalf("%s: unquote import path: %v", name, err)
	}
	if importPath != string(graphqlconnectImportPath) {
		t.Errorf("%s: import path = %q, want %q", name, importPath, graphqlconnectImportPath)
	}
}

var subgraphComment = regexp.MustCompile(`^// (\w+)Subgraph is the GraphQL subgraph of the (\S+) service\.$`)

func checkEmbeddedIRMatches(t *testing.T, set *fixtureSet, targetFiles []string, opts translate.Options, content string) {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "generated.go", content, parser.ParseComments)
	if err != nil {
		t.Fatalf("parser.ParseFile() error = %v", err)
	}
	comments := map[string]string{}
	for _, group := range file.Comments {
		if len(group.List) == 1 {
			if m := subgraphComment.FindStringSubmatch(group.List[0].Text); m != nil {
				comments[m[1]+"Subgraph"] = m[2]
			}
		}
	}
	found := map[string]bool{}
	for _, decl := range file.Decls {
		genDecl, ok := decl.(*ast.GenDecl)
		if !ok || genDecl.Tok != token.VAR {
			continue
		}
		for _, spec := range genDecl.Specs {
			valueSpec, ok := spec.(*ast.ValueSpec)
			if !ok {
				t.Fatalf("unexpected var spec %T", spec)
			}
			for i, name := range valueSpec.Names {
				call, ok := valueSpec.Values[i].(*ast.CallExpr)
				if !ok || len(call.Args) != 1 {
					t.Fatalf("var %s: value is not a one-argument call", name.Name)
				}
				lit, ok := call.Args[0].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					t.Fatalf("var %s: argument is not a string literal", name.Name)
				}
				definition, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatalf("var %s: unquote definition: %v", name.Name, err)
				}
				embedded, err := ir.Decode(definition)
				if err != nil {
					t.Fatalf("var %s: ir.Decode() error = %v", name.Name, err)
				}
				serviceFullName, ok := comments[name.Name]
				if !ok {
					t.Fatalf("var %s: no service comment found", name.Name)
				}
				if embedded.Service != serviceFullName {
					t.Errorf("var %s: embedded service = %q, want %q", name.Name, embedded.Service, serviceFullName)
				}
				svc := set.services[protoreflect.FullName(serviceFullName)]
				if svc == nil {
					t.Fatalf("service %q not found in compiled fixtures", serviceFullName)
				}
				direct, err := translate.Service(svc, opts)
				if err != nil {
					t.Fatalf("translate.Service(%s) error = %v", serviceFullName, err)
				}
				directJSON, err := ir.Encode(direct)
				if err != nil {
					t.Fatalf("ir.Encode() error = %v", err)
				}
				directDecoded, err := ir.Decode(directJSON)
				if err != nil {
					t.Fatalf("ir.Decode(direct) error = %v", err)
				}
				if !reflect.DeepEqual(embedded, directDecoded) {
					t.Errorf("var %s: embedded IR differs from direct translate.Service result", name.Name)
				}
				found[name.Name] = true
			}
		}
	}
	for name := range comments {
		if !found[name] {
			t.Errorf("comment for %s has no matching var", name)
		}
	}
}

func TestGenerateDeterministic(t *testing.T) {
	set := compileFixtures(t)
	first := runPlugin(t, set, []string{"reviews/v1/reviews.proto"}, "")
	second := runPlugin(t, set, []string{"reviews/v1/reviews.proto"}, "")
	if first.GetError() != "" || second.GetError() != "" {
		t.Fatalf("responses have errors: %q, %q", first.GetError(), second.GetError())
	}
	if !proto.Equal(first, second) {
		t.Fatal("two runs on the same request produced different responses")
	}
}

func TestGenerateNoOutput(t *testing.T) {
	set := compileFixtures(t)
	cases := []struct {
		name  string
		files []string
	}{
		{name: "no_services", files: []string{"empty/v1/empty.proto"}},
		{name: "no_graphql_services", files: []string{"plain/v1/plain.proto"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := runPlugin(t, set, tc.files, "")
			if err := resp.GetError(); err != "" {
				t.Fatalf("response error = %q, want none", err)
			}
			if len(resp.GetFile()) != 0 {
				t.Fatalf("output files = %d, want 0: %v", len(resp.GetFile()), resp.GetFile())
			}
		})
	}
}

func TestGenerateOptionsAffectIR(t *testing.T) {
	set := compileFixtures(t)
	parameter := "scalar=int64=BigInt,scalar=int64=BigInt,scalar=custom.v1.Stamp=Instant,shareable=custom.v1.Money,shareable=custom.v1.Tag"
	resp := runPlugin(t, set, []string{"custom/v1/custom.proto"}, parameter)
	files := responseFiles(t, resp)
	if len(files) != 1 {
		t.Fatalf("output files = %d, want 1", len(files))
	}
	var content string
	for _, v := range files {
		content = v
	}
	embedded := embeddedSubgraphs(t, content)
	subgraph, ok := embedded["OrderServiceSubgraph"]
	if !ok {
		t.Fatalf("OrderServiceSubgraph not found in %v", sortedSubgraphKeys(embedded))
	}
	if len(subgraph.Query) != 1 || subgraph.Query[0].Name != "getOrder" {
		t.Fatalf("query = %#v, want single getOrder field", subgraph.Query)
	}
	var sinceType string
	for _, arg := range subgraph.Query[0].Args {
		if arg.Name == "since" {
			sinceType = arg.Type.Name
		}
	}
	if sinceType != "BigInt" {
		t.Errorf("since arg type = %q, want BigInt", sinceType)
	}
	objects := map[string]*ir.Object{}
	for _, obj := range subgraph.Objects {
		objects[obj.Name] = obj
	}
	money := objects["Money"]
	if money == nil {
		t.Fatalf("Money object missing; objects = %v", objects)
	}
	if !money.Shareable {
		t.Errorf("Money.Shareable = false, want true")
	}
	for _, field := range money.Fields {
		if field.Name == "amount" && field.Type.Name != "BigInt" {
			t.Errorf("Money.amount type = %q, want BigInt", field.Type.Name)
		}
	}
	tag := objects["Tag"]
	if tag == nil {
		t.Fatalf("Tag object missing")
	}
	if !tag.Shareable {
		t.Errorf("Tag.Shareable = false, want true")
	}
	responseObj := objects["GetOrderResponse"]
	if responseObj == nil {
		t.Fatalf("GetOrderResponse object missing")
	}
	fields := map[string]*ir.Field{}
	for _, field := range responseObj.Fields {
		fields[field.Name] = field
	}
	if fields["createdAt"] == nil || fields["createdAt"].Type.Name != "Instant" {
		t.Errorf("createdAt = %#v, want Instant scalar", fields["createdAt"])
	}
	if fields["counts"] == nil || !fields["counts"].Type.List || fields["counts"].Type.Name != "BigInt" {
		t.Errorf("counts = %#v, want list of BigInt", fields["counts"])
	}
}

func embeddedSubgraphs(t *testing.T, content string) map[string]*ir.Subgraph {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "generated.go", content, parser.ParseComments)
	if err != nil {
		t.Fatalf("parser.ParseFile() error = %v", err)
	}
	out := map[string]*ir.Subgraph{}
	for _, decl := range file.Decls {
		genDecl, ok := decl.(*ast.GenDecl)
		if !ok || genDecl.Tok != token.VAR {
			continue
		}
		for _, spec := range genDecl.Specs {
			valueSpec := spec.(*ast.ValueSpec)
			for i, name := range valueSpec.Names {
				call := valueSpec.Values[i].(*ast.CallExpr)
				lit := call.Args[0].(*ast.BasicLit)
				definition, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatalf("var %s: unquote definition: %v", name.Name, err)
				}
				subgraph, err := ir.Decode(definition)
				if err != nil {
					t.Fatalf("var %s: ir.Decode() error = %v", name.Name, err)
				}
				out[name.Name] = subgraph
			}
		}
	}
	return out
}

func sortedSubgraphKeys(m map[string]*ir.Subgraph) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func TestGenerateBackticks(t *testing.T) {
	set := compileFixtures(t)
	resp := runPlugin(t, set, []string{"backticks/v1/backticks.proto"}, "")
	files := responseFiles(t, resp)
	if len(files) != 1 {
		t.Fatalf("output files = %d, want 1", len(files))
	}
	var content string
	for _, v := range files {
		content = v
	}
	if strings.Count(content, "`") != 2 {
		t.Errorf("generated file contains %d backticks, want 2 raw string delimiters", strings.Count(content, "`"))
	}
	if !strings.Contains(content, `\u0060Review\u0060`) {
		t.Errorf("generated file does not escape backticks in the IR JSON")
	}
	embedded := embeddedSubgraphs(t, content)
	subgraph := embedded["BacktickServiceSubgraph"]
	if subgraph == nil {
		t.Fatalf("BacktickServiceSubgraph not found")
	}
	if len(subgraph.Query) != 1 {
		t.Fatalf("query = %#v, want one field", subgraph.Query)
	}
	const wantQueryDescription = "Returns a `Review` for the given `id`."
	if subgraph.Query[0].Description != wantQueryDescription {
		t.Errorf("query description = %q, want %q", subgraph.Query[0].Description, wantQueryDescription)
	}
	var review *ir.Object
	for _, obj := range subgraph.Objects {
		if obj.Name == "Review" {
			review = obj
		}
	}
	if review == nil {
		t.Fatalf("Review object missing")
	}
	const wantObjectDescription = "A review whose body may contain `backticks` and a lone backtick: `."
	if review.Description != wantObjectDescription {
		t.Errorf("Review description = %q, want %q", review.Description, wantObjectDescription)
	}
	for _, field := range review.Fields {
		switch field.Name {
		case "id":
			if want := "The review's `id` field."; field.Description != want {
				t.Errorf("id description = %q, want %q", field.Description, want)
			}
		case "body":
			if want := "The body with `code` formatting."; field.Description != want {
				t.Errorf("body description = %q, want %q", field.Description, want)
			}
		}
	}
}

func TestGenerateArgumentErrors(t *testing.T) {
	set := compileFixtures(t)
	cases := []struct {
		name       string
		parameter  string
		wantSubstr []string
	}{
		{
			name:       "unknown_argument",
			parameter:  "bogus=value",
			wantSubstr: []string{`unknown plugin argument "bogus"`},
		},
		{
			name:       "scalar_missing_separator",
			parameter:  "scalar=int64",
			wantSubstr: []string{"scalar", "int64"},
		},
		{
			name:       "scalar_empty_graphql_name",
			parameter:  "scalar=int64=",
			wantSubstr: []string{"scalar", "int64="},
		},
		{
			name:       "scalar_empty_proto_type",
			parameter:  "scalar==BigInt",
			wantSubstr: []string{"scalar", "=BigInt"},
		},
		{
			name:       "scalar_invalid_graphql_name",
			parameter:  "scalar=int64=bad-name",
			wantSubstr: []string{"scalar", "bad-name"},
		},
		{
			name:       "scalar_reserved_graphql_name",
			parameter:  "scalar=int64=__Big",
			wantSubstr: []string{"scalar", "__Big"},
		},
		{
			name:       "scalar_conflicting_mapping",
			parameter:  "scalar=int64=BigInt,scalar=int64=SmallInt",
			wantSubstr: []string{"scalar", "int64", "BigInt", "SmallInt"},
		},
		{
			name:       "shareable_empty",
			parameter:  "shareable=",
			wantSubstr: []string{"shareable"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := runPlugin(t, set, []string{"reviews/v1/reviews.proto"}, tc.parameter)
			errText := resp.GetError()
			if errText == "" {
				t.Fatalf("response error = empty, want error")
			}
			for _, substr := range tc.wantSubstr {
				if !strings.Contains(errText, substr) {
					t.Errorf("response error = %q, want substring %q", errText, substr)
				}
			}
			if len(resp.GetFile()) != 0 {
				t.Errorf("output files = %d, want 0 on argument error", len(resp.GetFile()))
			}
		})
	}
}

func TestGenerateTranslationErrors(t *testing.T) {
	set := compileFixtures(t)
	t.Run("all_services_and_files", func(t *testing.T) {
		resp := runPlugin(t, set, []string{"errors/v1/errors.proto", "moreerrors/v1/moreerrors.proto"}, "")
		want := strings.Join([]string{
			"errors.v1.BadStreamService.Stream: streaming RPC cannot be exposed as a GraphQL field; remove (graphql.rpc).resolvers or set (graphql.rpc).ignore = true",
			`errors.v1.BadParentService.Get: resolver parent is empty; set parent to "Query", "Mutation", or the GraphQL name of an object type`,
			"moreerrors.v1.MoreBadStreamService.Stream: streaming RPC cannot be exposed as a GraphQL field; remove (graphql.rpc).resolvers or set (graphql.rpc).ignore = true",
		}, "\n")
		if got := resp.GetError(); got != want {
			t.Errorf("response error:\ngot:\n%s\nwant:\n%s", got, want)
		}
		if len(resp.GetFile()) != 0 {
			t.Errorf("output files = %d, want 0 on translation error", len(resp.GetFile()))
		}
	})
	t.Run("valid_file_with_failing_file", func(t *testing.T) {
		resp := runPlugin(t, set, []string{"reviews/v1/reviews.proto", "errors/v1/errors.proto"}, "")
		errText := resp.GetError()
		if !strings.Contains(errText, "errors.v1.BadStreamService.Stream") {
			t.Errorf("response error = %q, want errors.v1.BadStreamService.Stream", errText)
		}
		if strings.Contains(errText, "ValidService") {
			t.Errorf("response error = %q, must not mention ValidService", errText)
		}
		if len(resp.GetFile()) != 0 {
			t.Errorf("output files = %d, want 0 on translation error", len(resp.GetFile()))
		}
	})
}

func TestGenerateCommittedOutputMatches(t *testing.T) {
	set := compileFixtures(t)
	resp := runPlugin(t, set, []string{"reviews/v1/reviews.proto"}, "")
	files := responseFiles(t, resp)
	const name = "example.com/gen/reviews/v1/reviewsv1graphqlconnect/reviews.graphqlconnect.go"
	content, ok := files[name]
	if !ok {
		t.Fatalf("output files = %v, want %s", sortedKeys(files), name)
	}
	committed, err := os.ReadFile(filepath.Join("generated", "reviews", "v1", "reviewsv1graphqlconnect", "reviews.graphqlconnect.go"))
	if err != nil {
		t.Fatalf("read committed generated file: %v", err)
	}
	if content != string(committed) {
		t.Errorf("regenerated content differs from committed file:\ngot:\n%s\nwant:\n%s", content, committed)
	}
}
