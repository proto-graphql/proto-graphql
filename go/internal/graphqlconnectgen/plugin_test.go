package graphqlconnectgen

import (
	"context"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/bufbuild/protocompile"
	"github.com/vektah/gqlparser/v2"
	gqlast "github.com/vektah/gqlparser/v2/ast"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	"github.com/proto-graphql/proto-graphql/go/internal/sdl"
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
	set := newFixtureSet()
	for _, file := range compiled {
		set.addCompiled(file)
	}
	return set
}

func newFixtureSet() *fixtureSet {
	return &fixtureSet{
		protos:   map[string]*descriptorpb.FileDescriptorProto{},
		services: map[protoreflect.FullName]protoreflect.ServiceDescriptor{},
	}
}

func (s *fixtureSet) addCompiled(files ...protoreflect.FileDescriptor) {
	var visit func(file protoreflect.FileDescriptor)
	visit = func(file protoreflect.FileDescriptor) {
		if file == nil || s.protos[file.Path()] != nil {
			return
		}
		s.protos[file.Path()] = protodesc.ToFileDescriptorProto(file)
		for i := 0; i < file.Services().Len(); i++ {
			svc := file.Services().Get(i)
			s.services[svc.FullName()] = svc
		}
		imports := file.Imports()
		for i := 0; i < imports.Len(); i++ {
			if imp := imports.Get(i); imp.FileDescriptor != nil {
				visit(imp.FileDescriptor)
			}
		}
	}
	for _, file := range files {
		visit(file)
	}
}

func compileProtoSource(t *testing.T, set *fixtureSet, name, source string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir source dir: %v", err)
	}
	if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
		t.Fatalf("write proto source: %v", err)
	}
	compiler := protocompile.Compiler{
		Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{
			ImportPaths: []string{dir, "testdata", "../../../proto"},
		}),
		SourceInfoMode: protocompile.SourceInfoStandard,
	}
	compiled, err := compiler.Compile(context.Background(), name)
	if err != nil {
		t.Fatalf("compile proto source %s: %v", name, err)
	}
	for _, file := range compiled {
		set.addCompiled(file)
	}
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
			name:  "appendix",
			files: []string{"reviews/v1/reviews.proto"},
			wantNames: []string{
				"example.com/gen/reviews/v1/reviewsv1graphqlconnect/reviews.graphqlconnect.go",
				"example.com/gen/reviews/v1/reviewsv1graphqlconnect/reviews.v1.ReviewService.graphql",
			},
			wantPresent: []string{"ReviewServiceSubgraph"},
		},
		{
			name:      "appendix_source_relative",
			files:     []string{"reviews/v1/reviews.proto"},
			parameter: "paths=source_relative",
			wantNames: []string{
				"reviews/v1/reviewsv1graphqlconnect/reviews.graphqlconnect.go",
				"reviews/v1/reviewsv1graphqlconnect/reviews.v1.ReviewService.graphql",
			},
		},
		{
			name:      "appendix_module",
			files:     []string{"reviews/v1/reviews.proto"},
			parameter: "module=example.com/gen",
			wantNames: []string{
				"reviews/v1/reviewsv1graphqlconnect/reviews.graphqlconnect.go",
				"reviews/v1/reviewsv1graphqlconnect/reviews.v1.ReviewService.graphql",
			},
		},
		{
			name:  "mixed_services",
			files: []string{"mixed/v1/mixed.proto"},
			wantNames: []string{
				"example.com/gen/mixed/v1/mixedv1graphqlconnect/mixed.graphqlconnect.go",
				"example.com/gen/mixed/v1/mixedv1graphqlconnect/mixed.v1.MixedService.graphql",
			},
			wantPresent: []string{"MixedServiceSubgraph"},
			wantAbsent:  []string{"PlainServiceSubgraph", "mixed.v1.PlainService"},
		},
		{
			name:  "imports_only",
			files: []string{"imports/v1/imports.proto"},
			wantNames: []string{
				"example.com/gen/imports/v1/importsv1graphqlconnect/imports.graphqlconnect.go",
				"example.com/gen/imports/v1/importsv1graphqlconnect/imports.v1.LocalService.graphql",
			},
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
			wantNames: []string{
				"example.com/gen/custom/v1/customv1graphqlconnect/custom.graphqlconnect.go",
				"example.com/gen/custom/v1/customv1graphqlconnect/custom.v1.OrderService.graphql",
			},
		},
		{
			name:  "backticks",
			files: []string{"backticks/v1/backticks.proto"},
			wantNames: []string{
				"example.com/gen/backticks/v1/backticksv1graphqlconnect/backticks.graphqlconnect.go",
				"example.com/gen/backticks/v1/backticksv1graphqlconnect/backticks.v1.BacktickService.graphql",
			},
		},
		{
			name:  "multiple_services_one_file",
			files: []string{"multiple/v1/multiple.proto"},
			wantNames: []string{
				"example.com/gen/multiple/v1/multiplev1graphqlconnect/multiple.graphqlconnect.go",
				"example.com/gen/multiple/v1/multiplev1graphqlconnect/multiple.v1.AlphaService.graphql",
				"example.com/gen/multiple/v1/multiplev1graphqlconnect/multiple.v1.BetaService.graphql",
			},
			wantPresent: []string{"AlphaServiceSubgraph", "BetaServiceSubgraph"},
		},
		{
			name:  "multiple_files",
			files: []string{"reviews/v1/reviews.proto", "mixed/v1/mixed.proto"},
			wantNames: []string{
				"example.com/gen/mixed/v1/mixedv1graphqlconnect/mixed.graphqlconnect.go",
				"example.com/gen/mixed/v1/mixedv1graphqlconnect/mixed.v1.MixedService.graphql",
				"example.com/gen/reviews/v1/reviewsv1graphqlconnect/reviews.graphqlconnect.go",
				"example.com/gen/reviews/v1/reviewsv1graphqlconnect/reviews.v1.ReviewService.graphql",
			},
		},
		{
			name:      "mapped_import_path",
			files:     []string{"nogo/v1/nogo.proto"},
			parameter: "Mnogo/v1/nogo.proto=example.com/gen/nogo/mappedv1",
			wantNames: []string{
				"example.com/gen/nogo/mappedv1/mappedv1graphqlconnect/nogo.graphqlconnect.go",
				"example.com/gen/nogo/mappedv1/mappedv1graphqlconnect/nogo.v1.NogoService.graphql",
			},
		},
		{
			name:  "noname_go_package",
			files: []string{"noname/v1/noname.proto"},
			wantNames: []string{
				"example.com/gen/noname/v1/v1graphqlconnect/noname.graphqlconnect.go",
				"example.com/gen/noname/v1/v1graphqlconnect/noname.v1.NonameService.graphql",
			},
		},
		{
			name:  "root_proto",
			files: []string{"root.proto"},
			wantNames: []string{
				"example.com/gen/root/rootv1graphqlconnect/root.graphqlconnect.go",
				"example.com/gen/root/rootv1graphqlconnect/root.v1.RootService.graphql",
			},
		},
		{
			name:  "entity_only",
			files: []string{"entity/v1/entity.proto"},
			wantNames: []string{
				"example.com/gen/entity/v1/entityv1graphqlconnect/entity.graphqlconnect.go",
				"example.com/gen/entity/v1/entityv1graphqlconnect/entity.v1.WidgetService.graphql",
			},
			wantPresent: []string{"WidgetServiceSubgraph"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, dialect := range []string{ir.FederationApollo2, ir.FederationGraphQL} {
				t.Run(dialect, func(t *testing.T) {
					parameter := tc.parameter
					if !strings.Contains(parameter, "federation=") {
						if parameter == "" {
							parameter = "federation=" + dialect
						} else {
							parameter += ",federation=" + dialect
						}
					}
					opts := tc.options
					opts.Federation = dialect
					resp := runPlugin(t, set, tc.files, parameter)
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
					checkGeneratedOutputs(t, set, tc.files, opts, files, tc.wantPresent, tc.wantAbsent)
					goldenRoot := filepath.Join("testdata", "golden")
					if dialect == ir.FederationGraphQL {
						goldenRoot = filepath.Join("testdata", "golden_graphql")
					}
					compareGoldenDir(t, filepath.Join(goldenRoot, tc.name), files)
				})
			}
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

const federationDirectiveDefinitions = `
directive @key(fields: FieldSelectionSet!) repeatable on OBJECT | INTERFACE
directive @shareable repeatable on OBJECT | FIELD_DEFINITION
directive @lookup on FIELD_DEFINITION
directive @internal on OBJECT | FIELD_DEFINITION
scalar FieldSelectionSet
`

const apollo2DirectiveDefinitions = `
directive @link(url: String!, as: String, for: link__Purpose, import: [link__Import]) repeatable on SCHEMA
directive @key(fields: federation__FieldSet!, resolvable: Boolean = true) repeatable on OBJECT | INTERFACE
directive @shareable repeatable on OBJECT | FIELD_DEFINITION
scalar federation__FieldSet
scalar link__Import
enum link__Purpose { SECURITY EXECUTION }
`

func checkGeneratedOutputs(t *testing.T, set *fixtureSet, targetFiles []string, opts translate.Options, files map[string]string, wantPresent, wantAbsent []string) {
	t.Helper()
	embeddedByService := map[string]*ir.Subgraph{}
	serviceDirs := map[string]string{}
	for name, content := range files {
		if !strings.HasSuffix(name, ".graphqlconnect.go") {
			continue
		}
		for _, present := range wantPresent {
			if !strings.Contains(content, present) {
				t.Errorf("%s does not contain %q", name, present)
			}
		}
		for _, absent := range wantAbsent {
			if strings.Contains(content, absent) {
				t.Errorf("%s contains %q, want absent", name, absent)
			}
		}
		checkGeneratedFile(t, name, content)
		checkEmbeddedIRMatches(t, set, targetFiles, opts, content)
		for _, subgraph := range embeddedSubgraphs(t, content) {
			embeddedByService[subgraph.Service] = subgraph
			serviceDirs[subgraph.Service] = path.Dir(name)
		}
	}
	sdlServices := map[string]bool{}
	for name, content := range files {
		if !strings.HasSuffix(name, ".graphql") {
			continue
		}
		service := strings.TrimSuffix(path.Base(name), ".graphql")
		subgraph := embeddedByService[service]
		if subgraph == nil {
			t.Errorf("SDL file %s does not match any embedded service", name)
			continue
		}
		if sdlServices[service] {
			t.Errorf("multiple SDL files for service %s", service)
		}
		sdlServices[service] = true
		if dir := path.Dir(name); dir != serviceDirs[service] {
			t.Errorf("SDL file %s directory = %q, want %q (same as the Go file)", name, dir, serviceDirs[service])
		}
		svc := set.services[protoreflect.FullName(service)]
		if svc == nil {
			t.Fatalf("service %q not found in compiled fixtures", service)
		}
		checkGeneratedSDLFile(t, name, content, subgraph, svc.ParentFile().Path())
	}
	for service := range embeddedByService {
		if !sdlServices[service] {
			t.Errorf("service %s has no SDL file", service)
		}
	}
}

func checkGeneratedSDLFile(t *testing.T, name, content string, subgraph *ir.Subgraph, sourcePath string) {
	t.Helper()
	wantHeader := "# Code generated by protoc-gen-graphqlconnect. DO NOT EDIT.\n" +
		"#\n" +
		"# Source: " + sourcePath + "\n" +
		"# Service: " + subgraph.Service + "\n" +
		"# Federation: " + subgraph.Federation + "\n" +
		"\n"
	body, ok := strings.CutPrefix(content, wantHeader)
	if !ok {
		t.Errorf("%s header mismatch:\ngot:\n%s\nwant prefix:\n%s", name, content, wantHeader)
	}
	if !strings.HasSuffix(content, "\n") || strings.HasSuffix(content, "\n\n") {
		t.Errorf("%s must end with exactly one newline", name)
	}
	if want := sdl.Print(subgraph); body != want {
		t.Errorf("%s SDL differs from sdl.Print(embedded IR):\ngot:\n%s\nwant:\n%s", name, body, want)
	}
	checkGeneratedSDLParses(t, name, content)
}

func checkGeneratedSDLParses(t *testing.T, name, content string) {
	t.Helper()
	defs := federationDirectiveDefinitions
	if strings.Contains(content, "@link(") {
		defs = apollo2DirectiveDefinitions
	}
	source := defs + "\n" + content
	if _, err := gqlparser.LoadSchema(&gqlast.Source{Name: name, Input: source}); err != nil {
		t.Errorf("%s: gqlparser.LoadSchema() error = %v\n%s", name, err, content)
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
	first := runPlugin(t, set, []string{"reviews/v1/reviews.proto"}, "federation=apollo2")
	second := runPlugin(t, set, []string{"reviews/v1/reviews.proto"}, "federation=apollo2")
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
			resp := runPlugin(t, set, tc.files, "federation=apollo2")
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
	resp := runPlugin(t, set, []string{"custom/v1/custom.proto"}, "federation=apollo2,"+parameter)
	_, content := outputFileWithSuffix(t, resp, ".graphqlconnect.go")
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
	resp := runPlugin(t, set, []string{"backticks/v1/backticks.proto"}, "federation=apollo2")
	_, content := outputFileWithSuffix(t, resp, ".graphqlconnect.go")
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

func TestGenerateScalarOptionMappings(t *testing.T) {
	set := compileFixtures(t)
	const source = `syntax = "proto3";
package scalarmaps.v1;
import "graphql/schema.proto";
import "google/protobuf/wrappers.proto";
option go_package = "example.com/gen/scalarmaps/v1;scalarmapsv1";
message Money {
  string currency = 1;
}
message GetItemRequest {
  string id = 1 [(graphql.field).id = true];
}
message Item {
  int64 i64 = 1;
  string s = 2;
  int32 i32 = 3;
  google.protobuf.StringValue w_s = 4;
  Money price = 5;
}
service ItemService {
  rpc GetItem(GetItemRequest) returns (Item) {
    option (graphql.rpc) = { resolvers: [{ parent: "Query", field: "item" }] };
  }
}
`
	compileProtoSource(t, set, "scalarmaps/v1/scalarmaps.proto", source)
	cases := []struct {
		name      string
		parameter string
		wantTypes map[string]string
		wantSDL   []string
	}{
		{
			name:      "builtin_mappings",
			parameter: "scalar=int64=ID,scalar=string=ID,scalar=int32=Int",
			wantTypes: map[string]string{"i64": "ID", "s": "ID", "i32": "Int"},
			wantSDL:   []string{"i64: ID!", "s: ID!", "i32: Int!"},
		},
		{
			name:      "custom_scalar_mapping",
			parameter: "scalar=int64=BigInt",
			wantTypes: map[string]string{"i64": "BigInt"},
			wantSDL:   []string{"scalar BigInt", "i64: BigInt!"},
		},
		{
			name:      "message_mapped_to_scalar",
			parameter: "scalar=scalarmaps.v1.Money=Money",
			wantTypes: map[string]string{"price": "Money"},
			wantSDL:   []string{"scalar Money", "price: Money"},
		},
		{
			name:      "wrapper_mapping",
			parameter: "scalar=google.protobuf.StringValue=ID",
			wantTypes: map[string]string{"wS": "ID"},
			wantSDL:   []string{"wS: ID"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parameter := "federation=apollo2,paths=source_relative," + tc.parameter
			resp := runPlugin(t, set, []string{"scalarmaps/v1/scalarmaps.proto"}, parameter)
			files := responseFiles(t, resp)
			_, goContent := outputFileWithSuffix(t, resp, ".graphqlconnect.go")
			_, sdlContent := outputFileWithSuffix(t, resp, ".graphql")
			if len(files) != 2 {
				t.Fatalf("output files = %v, want Go and SDL files", sortedKeys(files))
			}
			embedded := embeddedSubgraphs(t, goContent)
			subgraph := embedded["ItemServiceSubgraph"]
			if subgraph == nil {
				t.Fatalf("ItemServiceSubgraph not found in %v", sortedSubgraphKeys(embedded))
			}
			item := findSubgraphObject(subgraph, "Item")
			if item == nil {
				t.Fatal("Item object not found")
			}
			fields := map[string]*ir.Field{}
			for _, f := range item.Fields {
				fields[f.Name] = f
			}
			for fieldName, wantType := range tc.wantTypes {
				f := fields[fieldName]
				if f == nil {
					t.Fatalf("Item field %q not found; fields = %v", fieldName, fields)
				}
				if f.Type.Name != wantType || f.Type.Kind != ir.KindScalar {
					t.Errorf("Item.%s type = %+v, want scalar %s", fieldName, f.Type, wantType)
				}
			}
			for _, want := range tc.wantSDL {
				if !strings.Contains(sdlContent, want) {
					t.Errorf("SDL missing %q:\n%s", want, sdlContent)
				}
			}
		})
	}
}

func findSubgraphObject(doc *ir.Subgraph, name string) *ir.Object {
	for _, o := range doc.Objects {
		if o.Name == name {
			return o
		}
	}
	return nil
}

func TestGenerateScalarOptionReservedRuntimeNames(t *testing.T) {
	set := compileFixtures(t)
	for _, dialect := range []string{ir.FederationGraphQL, ir.FederationApollo2} {
		for _, name := range translate.RuntimeReservedTypeNames() {
			t.Run(dialect+"/"+name, func(t *testing.T) {
				parameter := "federation=" + dialect + ",scalar=int64=" + name
				resp := runPlugin(t, set, []string{"reviews/v1/reviews.proto"}, parameter)
				errText := resp.GetError()
				if errText == "" {
					t.Fatalf("response error = empty, want reserved runtime name error")
				}
				for _, substr := range []string{"scalar=int64=" + name, name, "collides with"} {
					if !strings.Contains(errText, substr) {
						t.Errorf("response error = %q, want substring %q", errText, substr)
					}
				}
				if len(resp.GetFile()) != 0 {
					t.Errorf("output files = %d, want 0 on option error", len(resp.GetFile()))
				}
			})
		}
	}
}

func TestGenerateScalarOptionFieldSelectionMapRejected(t *testing.T) {
	set := compileFixtures(t)
	for _, dialect := range []string{ir.FederationGraphQL, ir.FederationApollo2} {
		t.Run(dialect, func(t *testing.T) {
			parameter := "federation=" + dialect + ",scalar=int64=FieldSelectionMap"
			resp := runPlugin(t, set, []string{"reviews/v1/reviews.proto"}, parameter)
			want := `scalar=int64=FieldSelectionMap: value "FieldSelectionMap" for "int64" collides with a federation reserved name; use a different GraphQL scalar name`
			if got := resp.GetError(); got != want {
				t.Errorf("response error = %q, want %q", got, want)
			}
			if len(resp.GetFile()) != 0 {
				t.Errorf("output files = %d, want 0 on option error", len(resp.GetFile()))
			}
		})
	}
}

func TestGenerateScalarOptionRootTypeNamesRejected(t *testing.T) {
	set := compileFixtures(t)
	for _, dialect := range []string{ir.FederationGraphQL, ir.FederationApollo2} {
		for _, name := range []string{"Query", "Mutation", "Subscription"} {
			t.Run(dialect+"/"+name, func(t *testing.T) {
				parameter := "federation=" + dialect + ",scalar=int64=" + name
				resp := runPlugin(t, set, []string{"reviews/v1/reviews.proto"}, parameter)
				want := fmt.Sprintf("scalar=int64=%s: value %q for %q collides with a root operation type; use a different GraphQL scalar name", name, name, "int64")
				if got := resp.GetError(); got != want {
					t.Errorf("response error = %q, want %q", got, want)
				}
				if len(resp.GetFile()) != 0 {
					t.Errorf("output files = %d, want 0 on option error", len(resp.GetFile()))
				}
			})
		}
	}
}

func TestGenerateArgumentErrors(t *testing.T) {
	set := compileFixtures(t)
	cases := []struct {
		name       string
		parameter  string
		wantSubstr []string
		wantExact  string
	}{
		{
			name:       "unknown_argument",
			parameter:  "bogus=value",
			wantSubstr: []string{`unsupported plugin argument "bogus"`},
		},
		{
			name:       "scalar_missing_separator",
			parameter:  "scalar=int64",
			wantSubstr: []string{"scalar=int64", "expected scalar=<proto type>=<GraphQL scalar>"},
		},
		{
			name:       "scalar_empty_graphql_name",
			parameter:  "scalar=int64=",
			wantSubstr: []string{"scalar=int64=", "non-empty"},
		},
		{
			name:       "scalar_empty_proto_type",
			parameter:  "scalar==BigInt",
			wantSubstr: []string{"scalar==BigInt", "non-empty"},
		},
		{
			name:       "scalar_invalid_graphql_name",
			parameter:  "scalar=int64=bad-name",
			wantSubstr: []string{"scalar=int64=bad-name", "bad-name", "not a valid GraphQL name"},
		},
		{
			name:       "scalar_reserved_graphql_name",
			parameter:  "scalar=int64=__Big",
			wantSubstr: []string{"scalar=int64=__Big", "__Big", "reserved"},
		},
		{
			name:       "scalar_conflicting_mapping",
			parameter:  "scalar=int64=BigInt,scalar=int64=SmallInt",
			wantSubstr: []string{"scalar=int64=SmallInt", "int64", "BigInt", "SmallInt"},
		},
		{
			name:       "shareable_empty",
			parameter:  "shareable=",
			wantSubstr: []string{"shareable=", "not a valid proto message full name"},
		},
		{
			name:      "federation_missing",
			parameter: "",
			wantExact: "federation: federation is required; set federation=apollo2 for the Apollo Federation 2 subgraph protocol or federation=graphql for the GraphQL Federation specification (experimental)",
		},
		{
			name:      "federation_empty",
			parameter: "federation=",
			wantExact: "federation=: value is empty; set federation=apollo2 for the Apollo Federation 2 subgraph protocol or federation=graphql for the GraphQL Federation specification (experimental)",
		},
		{
			name:      "federation_unknown",
			parameter: "federation=bogus",
			wantExact: `federation=bogus: unknown federation dialect "bogus"; set federation=apollo2 for the Apollo Federation 2 subgraph protocol or federation=graphql for the GraphQL Federation specification (experimental)`,
		},
		{
			name:       "federation_conflicting_twice",
			parameter:  "federation=apollo2,federation=graphql",
			wantSubstr: []string{"federation=graphql", `already set to "apollo2"`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parameter := tc.parameter
			if !strings.HasPrefix(tc.name, "federation_") && !strings.Contains(parameter, "federation=") {
				if parameter == "" {
					parameter = "federation=apollo2"
				} else {
					parameter = "federation=apollo2," + parameter
				}
			}
			resp := runPlugin(t, set, []string{"reviews/v1/reviews.proto"}, parameter)
			errText := resp.GetError()
			if errText == "" {
				t.Fatalf("response error = empty, want error")
			}
			if tc.wantExact != "" {
				if errText != tc.wantExact {
					t.Errorf("response error = %q, want %q", errText, tc.wantExact)
				}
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

func TestGenerateFederationRequiredWithoutServices(t *testing.T) {
	set := compileFixtures(t)
	resp := runPlugin(t, set, []string{"empty/v1/empty.proto"}, "")
	const want = "federation: federation is required; set federation=apollo2 for the Apollo Federation 2 subgraph protocol or federation=graphql for the GraphQL Federation specification (experimental)"
	if errText := resp.GetError(); errText != want {
		t.Errorf("response error = %q, want %q", errText, want)
	}
	if len(resp.GetFile()) != 0 {
		t.Errorf("output files = %d, want 0", len(resp.GetFile()))
	}
}

func TestGenerateFederationSameValueTwiceAllowed(t *testing.T) {
	set := compileFixtures(t)
	for _, parameter := range []string{
		"federation=apollo2,federation=apollo2",
		"federation=graphql,federation=graphql",
	} {
		t.Run(parameter, func(t *testing.T) {
			resp := runPlugin(t, set, []string{"reviews/v1/reviews.proto"}, parameter)
			if err := resp.GetError(); err != "" {
				t.Fatalf("response error = %q, want none", err)
			}
			if len(resp.GetFile()) == 0 {
				t.Fatal("output files = 0, want generated files")
			}
		})
	}
}

func TestGenerateFederationDialectSDL(t *testing.T) {
	set := compileFixtures(t)
	cases := []struct {
		dialect      string
		header       string
		wantContains []string
		wantAbsent   []string
	}{
		{
			dialect: "graphql",
			header:  "# Federation: graphql\n",
			wantContains: []string{
				"review(id: ID!): Review @lookup",
				"userById(id: ID!): User @lookup @internal",
			},
			wantAbsent: []string{"extend schema", "@link("},
		},
		{
			dialect: "apollo2",
			header:  "# Federation: apollo2\n",
			wantContains: []string{
				"extend schema\n  @link(url: \"https://specs.apollo.dev/federation/v2.0\", import: [\"@key\"])",
				"review(id: ID!): Review",
				"type User @key(fields: \"id\")",
			},
			wantAbsent: []string{"@lookup", "@internal", "userById"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.dialect, func(t *testing.T) {
			resp := runPlugin(t, set, []string{"reviews/v1/reviews.proto"}, "federation="+tc.dialect)
			_, content := outputFileWithSuffix(t, resp, ".graphql")
			if !strings.Contains(content, tc.header) {
				t.Errorf("SDL file does not contain header %q:\n%s", tc.header, content)
			}
			if !strings.Contains(content, "# Service: reviews.v1.ReviewService\n"+tc.header) {
				t.Errorf("SDL header must put the Federation line after the Service line:\n%s", content)
			}
			for _, substr := range tc.wantContains {
				if !strings.Contains(content, substr) {
					t.Errorf("SDL file does not contain %q:\n%s", substr, content)
				}
			}
			for _, substr := range tc.wantAbsent {
				if strings.Contains(content, substr) {
					t.Errorf("SDL file contains %q, want absent:\n%s", substr, content)
				}
			}
		})
	}
}

func TestGenerateOptionValueErrors(t *testing.T) {
	set := compileFixtures(t)
	const (
		badScalar     = `scalar=int46=BigInt: key "int46" is not a known proto scalar type name; use a proto scalar name or a message full name containing "."`
		badScalarName = `scalar=int64=bad-name: value "bad-name" for "int64" is not a valid GraphQL name; it must match [_A-Za-z][_0-9A-Za-z]*; use a valid GraphQL scalar name`
		badShareable  = `shareable=.a.B: ".a.B" is not a valid proto message full name; use a fully-qualified message name such as "package.Message"`
	)
	cases := []struct {
		name      string
		files     []string
		parameter string
		want      string
	}{
		{
			name:      "invalid_scalar_proto_type_once_across_services",
			files:     []string{"multiple/v1/multiple.proto"},
			parameter: "scalar=int46=BigInt",
			want:      badScalar,
		},
		{
			name:      "invalid_scalar_proto_type_without_services",
			files:     []string{"empty/v1/empty.proto"},
			parameter: "scalar=int46=BigInt",
			want:      badScalar,
		},
		{
			name:      "invalid_shareable_once_across_services",
			files:     []string{"multiple/v1/multiple.proto"},
			parameter: "shareable=.a.B",
			want:      badShareable,
		},
		{
			name:      "invalid_shareable_without_services",
			files:     []string{"empty/v1/empty.proto"},
			parameter: "shareable=.a.B",
			want:      badShareable,
		},
		{
			name:      "multiple_invalid_values_reported_once_each",
			files:     []string{"multiple/v1/multiple.proto"},
			parameter: "scalar=int46=BigInt,scalar=int64=bad-name,shareable=.a.B",
			want:      strings.Join([]string{badScalar, badScalarName, badShareable}, "\n"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parameter := tc.parameter
			if !strings.Contains(parameter, "federation=") {
				parameter = "federation=apollo2," + parameter
			}
			resp := runPlugin(t, set, tc.files, parameter)
			got := resp.GetError()
			if got != tc.want {
				t.Errorf("response error:\ngot:\n%s\nwant:\n%s", got, tc.want)
			}
			if strings.Contains(got, "Options.") {
				t.Errorf("response error uses internal option name: %q", got)
			}
			if len(resp.GetFile()) != 0 {
				t.Errorf("output files = %d, want 0 on option error", len(resp.GetFile()))
			}
		})
	}
}

func TestGenerateUnsupportedParameters(t *testing.T) {
	set := compileFixtures(t)
	cases := []struct {
		name      string
		parameter string
	}{
		{name: "annotate_code", parameter: "annotate_code=true"},
		{name: "default_api_level", parameter: "default_api_level=API_OPEN"},
		{name: "apilevelM", parameter: "apilevelMreviews/v1/reviews.proto=API_OPEN"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := runPlugin(t, set, []string{"reviews/v1/reviews.proto"}, tc.parameter)
			want := fmt.Sprintf("unsupported plugin argument %q", strings.SplitN(tc.parameter, "=", 2)[0])
			if got := resp.GetError(); got != want {
				t.Errorf("response error = %q, want %q", got, want)
			}
			if len(resp.GetFile()) != 0 {
				t.Errorf("output files = %d, want 0: %v", len(resp.GetFile()), resp.GetFile())
			}
		})
	}
}

func TestGenerateProtogenErrors(t *testing.T) {
	set := compileFixtures(t)
	t.Run("missing_go_package", func(t *testing.T) {
		resp := runPlugin(t, set, []string{"nogo/v1/nogo.proto"}, "federation=apollo2")
		errText := resp.GetError()
		if !strings.Contains(errText, `unable to determine Go import path for "nogo/v1/nogo.proto"`) {
			t.Errorf("response error = %q, want missing Go import path error", errText)
		}
		if len(resp.GetFile()) != 0 {
			t.Errorf("output files = %d, want 0", len(resp.GetFile()))
		}
	})
	t.Run("invalid_paths_value", func(t *testing.T) {
		resp := runPlugin(t, set, []string{"reviews/v1/reviews.proto"}, "paths=bogus,federation=apollo2")
		errText := resp.GetError()
		if !strings.Contains(errText, `unknown path type "bogus"`) {
			t.Errorf("response error = %q, want unknown path type error", errText)
		}
		if len(resp.GetFile()) != 0 {
			t.Errorf("output files = %d, want 0", len(resp.GetFile()))
		}
	})
}

func outputFileWithSuffix(t *testing.T, resp *pluginpb.CodeGeneratorResponse, suffix string) (string, string) {
	t.Helper()
	files := responseFiles(t, resp)
	var matched []string
	for name := range files {
		if strings.HasSuffix(name, suffix) {
			matched = append(matched, name)
		}
	}
	if len(matched) != 1 {
		t.Fatalf("output files with suffix %q = %v, want 1", suffix, sortedKeys(files))
	}
	return matched[0], files[matched[0]]
}

func TestGenerateMultipleServicesOrderAndSpacing(t *testing.T) {
	set := compileFixtures(t)
	resp := runPlugin(t, set, []string{"multiple/v1/multiple.proto"}, "federation=apollo2")
	_, content := outputFileWithSuffix(t, resp, ".graphqlconnect.go")
	alpha := strings.Index(content, "// AlphaServiceSubgraph is the GraphQL subgraph of the multiple.v1.AlphaService service.")
	beta := strings.Index(content, "// BetaServiceSubgraph is the GraphQL subgraph of the multiple.v1.BetaService service.")
	if alpha < 0 || beta < 0 {
		t.Fatalf("service comments not found: alpha=%d beta=%d", alpha, beta)
	}
	if alpha >= beta {
		t.Errorf("AlphaServiceSubgraph index %d must precede BetaServiceSubgraph index %d", alpha, beta)
	}
	const between = "}`)\n\n// BetaServiceSubgraph is the GraphQL subgraph of the multiple.v1.BetaService service.\nvar BetaServiceSubgraph = graphqlconnect.NewSubgraph(`"
	if !strings.Contains(content, between) {
		t.Errorf("generated file does not separate service variables with a blank line:\n%s", content)
	}
}

func TestGenerateImportedCommentsAndOptions(t *testing.T) {
	set := compileFixtures(t)
	resp := runPlugin(t, set, []string{"imports/v1/imports.proto"}, "federation=apollo2")
	_, content := outputFileWithSuffix(t, resp, ".graphqlconnect.go")
	embedded := embeddedSubgraphs(t, content)
	subgraph := embedded["LocalServiceSubgraph"]
	if subgraph == nil {
		t.Fatalf("LocalServiceSubgraph not found")
	}
	var shared *ir.Object
	for _, obj := range subgraph.Objects {
		if obj.Name == "Shared" {
			shared = obj
		}
	}
	if shared == nil {
		t.Fatalf("Shared object missing from imported file")
	}
	const wantDescription = "A record shared with other services."
	if shared.Description != wantDescription {
		t.Errorf("Shared description = %q, want %q", shared.Description, wantDescription)
	}
	fields := map[string]*ir.Field{}
	for _, field := range shared.Fields {
		fields[field.Name] = field
	}
	id := fields["id"]
	if id == nil {
		t.Fatalf("Shared.id missing")
	}
	if id.Type.Name != "ID" || id.Type.Kind != ir.KindScalar {
		t.Errorf("Shared.id type = %+v, want ID scalar", id.Type)
	}
	if id.Type.Nullable {
		t.Errorf("Shared.id is nullable, want non-null")
	}
	if id.Description != "Stable identifier." {
		t.Errorf("Shared.id description = %q, want %q", id.Description, "Stable identifier.")
	}
	owner := fields["owner"]
	if owner == nil {
		t.Fatalf("Shared.owner missing")
	}
	if owner.Type.Name != "Owner" || owner.Type.Nullable {
		t.Errorf("Shared.owner type = %+v, want non-nullable Owner", owner.Type)
	}
	if owner.Description != "Required." {
		t.Errorf("Shared.owner description = %q, want %q", owner.Description, "Required.")
	}
	displayName := fields["displayName"]
	if displayName == nil {
		t.Fatalf("Shared.displayName missing; fields = %v", fields)
	}
	if displayName.Type.Name != "String" || displayName.Type.Nullable {
		t.Errorf("Shared.displayName type = %+v, want non-nullable String", displayName.Type)
	}
	if displayName.Description != "Display name shown to users." {
		t.Errorf("Shared.displayName description = %q, want %q", displayName.Description, "Display name shown to users.")
	}
	if _, ok := fields["name"]; ok {
		t.Errorf("Shared still has unrenamed field name")
	}
	note := fields["note"]
	if note == nil {
		t.Fatalf("Shared.note missing")
	}
	if note.Type.Name != "Note" || !note.Type.Nullable {
		t.Errorf("Shared.note type = %+v, want nullable Note", note.Type)
	}
	if note.Description != "Optional note." {
		t.Errorf("Shared.note description = %q, want %q", note.Description, "Optional note.")
	}
}

func TestGenerateEntityOnlyService(t *testing.T) {
	set := compileFixtures(t)
	resp := runPlugin(t, set, []string{"entity/v1/entity.proto"}, "federation=apollo2")
	_, content := outputFileWithSuffix(t, resp, ".graphqlconnect.go")
	embedded := embeddedSubgraphs(t, content)
	subgraph := embedded["WidgetServiceSubgraph"]
	if subgraph == nil {
		t.Fatalf("WidgetServiceSubgraph not found in %v", sortedSubgraphKeys(embedded))
	}
	if len(subgraph.Query) != 1 || len(subgraph.Mutation) != 0 {
		t.Errorf("query/mutation = %d/%d, want 1/0", len(subgraph.Query), len(subgraph.Mutation))
	}
	queryField := subgraph.Query[0]
	if queryField.Name != "widget" || !queryField.Lookup || queryField.Source.RPC == nil || queryField.Source.RPC.Batch == nil {
		t.Errorf("Query field = %+v, want batch lookup widget", queryField)
	}
	var widget *ir.Object
	for _, obj := range subgraph.Objects {
		if obj.Name == "Widget" {
			widget = obj
		}
	}
	if widget == nil {
		t.Fatalf("Widget object missing")
	}
	if widget.Lookup != "widget" {
		t.Errorf("Widget.Lookup = %q, want widget", widget.Lookup)
	}
}

func TestGenerateBOMInComments(t *testing.T) {
	set := compileFixtures(t)
	const bom = "\ufeff"
	source := "syntax = \"proto3\";\n" +
		"package bom.v1;\n" +
		"import \"graphql/schema.proto\";\n" +
		"option go_package = \"example.com/gen/bom/v1;bomv1\";\n" +
		"\n" +
		"// An item with `code`" + bom + " content.\n" +
		"message Item {\n" +
		"  string id = 1;\n" +
		"  string body = 2;\n" +
		"}\n" +
		"\n" +
		"message GetBomRequest {\n" +
		"  string id = 1 [(graphql.field).id = true];\n" +
		"}\n" +
		"\n" +
		"message GetBomResponse {\n" +
		"  Item item = 1;\n" +
		"}\n" +
		"\n" +
		"service BomService {\n" +
		"  // Returns a `Review`" + bom + " for the given `id`.\n" +
		"  rpc GetBom(GetBomRequest) returns (GetBomResponse) {\n" +
		"    option (graphql.rpc) = {\n" +
		"      resolvers: [{ parent: \"Query\", field: \"bom\", response_field: \"item\" }]\n" +
		"    };\n" +
		"  }\n" +
		"}\n"
	compileProtoSource(t, set, "bom/v1/bom.proto", source)
	resp := runPlugin(t, set, []string{"bom/v1/bom.proto"}, "federation=apollo2")
	name, content := outputFileWithSuffix(t, resp, ".graphqlconnect.go")
	checkGeneratedFile(t, name, content)
	if strings.Contains(content, bom) {
		t.Errorf("generated file contains a raw U+FEFF")
	}
	if !strings.Contains(content, `\ufeff`) {
		t.Errorf("generated file does not escape U+FEFF in the IR JSON")
	}
	embedded := embeddedSubgraphs(t, content)
	subgraph := embedded["BomServiceSubgraph"]
	if subgraph == nil {
		t.Fatalf("BomServiceSubgraph not found")
	}
	if len(subgraph.Query) != 1 {
		t.Fatalf("query = %#v, want one field", subgraph.Query)
	}
	wantQueryDescription := "Returns a `Review`" + bom + " for the given `id`."
	if subgraph.Query[0].Description != wantQueryDescription {
		t.Errorf("query description = %q, want %q", subgraph.Query[0].Description, wantQueryDescription)
	}
	var item *ir.Object
	for _, obj := range subgraph.Objects {
		if obj.Name == "Item" {
			item = obj
		}
	}
	if item == nil {
		t.Fatalf("Item object missing")
	}
	wantItemDescription := "An item with `code`" + bom + " content."
	if item.Description != wantItemDescription {
		t.Errorf("Item description = %q, want %q", item.Description, wantItemDescription)
	}
}

func TestGenerateTranslationErrors(t *testing.T) {
	set := compileFixtures(t)
	t.Run("all_services_and_files", func(t *testing.T) {
		resp := runPlugin(t, set, []string{"errors/v1/errors.proto", "moreerrors/v1/moreerrors.proto"}, "federation=apollo2")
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
		resp := runPlugin(t, set, []string{"reviews/v1/reviews.proto", "errors/v1/errors.proto"}, "federation=apollo2")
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
	resp := runPlugin(t, set, []string{"reviews/v1/reviews.proto"}, "federation=apollo2")
	files := responseFiles(t, resp)
	const (
		goName  = "example.com/gen/reviews/v1/reviewsv1graphqlconnect/reviews.graphqlconnect.go"
		sdlName = "example.com/gen/reviews/v1/reviewsv1graphqlconnect/reviews.v1.ReviewService.graphql"
	)
	if len(files) != 2 {
		t.Fatalf("output files = %v, want %s and %s", sortedKeys(files), goName, sdlName)
	}
	cases := map[string]string{
		goName:  "reviews.graphqlconnect.go",
		sdlName: "reviews.v1.ReviewService.graphql",
	}
	for generatedName, committedName := range cases {
		content, ok := files[generatedName]
		if !ok {
			t.Fatalf("output files = %v, want %s", sortedKeys(files), generatedName)
		}
		committed, err := os.ReadFile(filepath.Join("generated", "reviews", "v1", "reviewsv1graphqlconnect", committedName))
		if err != nil {
			t.Fatalf("read committed generated file %s: %v", committedName, err)
		}
		if content != string(committed) {
			t.Errorf("regenerated %s differs from committed file:\ngot:\n%s\nwant:\n%s", generatedName, content, committed)
		}
	}
}

func TestGenerateSDLFileNameAndLocation(t *testing.T) {
	set := compileFixtures(t)
	cases := []struct {
		name        string
		parameter   string
		wantGoFile  string
		wantSDLFile string
	}{
		{
			name:        "paths_import",
			wantGoFile:  "example.com/gen/reviews/v1/reviewsv1graphqlconnect/reviews.graphqlconnect.go",
			wantSDLFile: "example.com/gen/reviews/v1/reviewsv1graphqlconnect/reviews.v1.ReviewService.graphql",
		},
		{
			name:        "paths_source_relative",
			parameter:   "paths=source_relative",
			wantGoFile:  "reviews/v1/reviewsv1graphqlconnect/reviews.graphqlconnect.go",
			wantSDLFile: "reviews/v1/reviewsv1graphqlconnect/reviews.v1.ReviewService.graphql",
		},
		{
			name:        "module",
			parameter:   "module=example.com/gen",
			wantGoFile:  "reviews/v1/reviewsv1graphqlconnect/reviews.graphqlconnect.go",
			wantSDLFile: "reviews/v1/reviewsv1graphqlconnect/reviews.v1.ReviewService.graphql",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parameter := tc.parameter
			if parameter == "" {
				parameter = "federation=apollo2"
			} else {
				parameter += ",federation=apollo2"
			}
			resp := runPlugin(t, set, []string{"reviews/v1/reviews.proto"}, parameter)
			files := responseFiles(t, resp)
			if path.Dir(tc.wantGoFile) != path.Dir(tc.wantSDLFile) {
				t.Fatalf("test case wants Go file %s and SDL file %s in different directories", tc.wantGoFile, tc.wantSDLFile)
			}
			if _, ok := files[tc.wantGoFile]; !ok {
				t.Errorf("generated files %v do not include Go file %s", sortedKeys(files), tc.wantGoFile)
			}
			content, ok := files[tc.wantSDLFile]
			if !ok {
				t.Fatalf("generated files %v do not include SDL file %s", sortedKeys(files), tc.wantSDLFile)
			}
			checkGeneratedSDLFile(t, tc.wantSDLFile, content, embeddedSubgraphs(t, files[tc.wantGoFile])["ReviewServiceSubgraph"], "reviews/v1/reviews.proto")
		})
	}
}

func TestGenerateSDLFilePerServiceInProto(t *testing.T) {
	set := compileFixtures(t)
	resp := runPlugin(t, set, []string{"multiple/v1/multiple.proto"}, "federation=apollo2")
	files := responseFiles(t, resp)
	const dir = "example.com/gen/multiple/v1/multiplev1graphqlconnect/"
	want := []string{
		dir + "multiple.v1.AlphaService.graphql",
		dir + "multiple.v1.BetaService.graphql",
	}
	var got []string
	for name := range files {
		if strings.HasSuffix(name, ".graphql") {
			got = append(got, name)
		}
	}
	sort.Strings(got)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("SDL files = %v, want %v", got, want)
	}
	for _, name := range want {
		content, ok := files[name]
		if !ok {
			continue
		}
		service := strings.TrimSuffix(path.Base(name), ".graphql")
		if !strings.Contains(content, "# Service: "+service+"\n") {
			t.Errorf("%s does not declare service %s", name, service)
		}
	}
}

func TestGenerateSDLFileOmittedForServiceWithoutResolvers(t *testing.T) {
	set := compileFixtures(t)
	resp := runPlugin(t, set, []string{"mixed/v1/mixed.proto"}, "federation=apollo2")
	files := responseFiles(t, resp)
	const dir = "example.com/gen/mixed/v1/mixedv1graphqlconnect/"
	if _, ok := files[dir+"mixed.v1.MixedService.graphql"]; !ok {
		t.Errorf("generated files %v do not include SDL file for MixedService", sortedKeys(files))
	}
	if _, ok := files[dir+"mixed.v1.PlainService.graphql"]; ok {
		t.Errorf("generated files include an SDL file for PlainService, which has no resolvers")
	}
}

func TestGenerateOutputPathCollisionReturnsErrorAndNoOutput(t *testing.T) {
	set := compileFixtures(t)
	compileProtoSource(t, set, "a/v1/service.proto", serviceProtoSource("a.v1", "AService", "a"))
	compileProtoSource(t, set, "b/v1/service.proto", serviceProtoSource("b.v1", "BService", "b"))
	resp := runPlugin(t, set, []string{"a/v1/service.proto", "b/v1/service.proto"}, "federation=apollo2")
	errText := resp.GetError()
	if errText == "" {
		t.Fatal("response error = empty, want output path collision error")
	}
	const wantPath = "example.com/gen/api/apigraphqlconnect/service.graphqlconnect.go"
	for _, substr := range []string{wantPath, "a/v1/service.proto", "b/v1/service.proto", "go_package"} {
		if !strings.Contains(errText, substr) {
			t.Errorf("response error = %q, want substring %q", errText, substr)
		}
	}
	if len(resp.GetFile()) != 0 {
		t.Fatalf("output files = %d, want 0 on output path collision: %v", len(resp.GetFile()), resp.GetFile())
	}
	again := runPlugin(t, set, []string{"a/v1/service.proto", "b/v1/service.proto"}, "federation=apollo2")
	if again.GetError() != errText {
		t.Errorf("response error is not deterministic:\nfirst:  %q\nsecond: %q", errText, again.GetError())
	}
}

func TestGenerateOutputPathCollisionCaseInsensitiveReturnsErrorAndNoOutput(t *testing.T) {
	set := compileFixtures(t)
	source := `syntax = "proto3";
package x.v1;
import "graphql/schema.proto";
option go_package = "example.com/gen/x/v1;xv1";
message GetRequest { string id = 1 [(graphql.field).id = true]; }
message GetResponse { string value = 1; }
service FooBar {
  rpc Get(GetRequest) returns (GetResponse) {
    option (graphql.rpc) = { resolvers: [{ parent: "Query", field: "fooBar", response_field: "value" }] };
  }
}
service Foobar {
  rpc Get(GetRequest) returns (GetResponse) {
    option (graphql.rpc) = { resolvers: [{ parent: "Query", field: "foobar", response_field: "value" }] };
  }
}
`
	compileProtoSource(t, set, "x/v1/x.proto", source)
	resp := runPlugin(t, set, []string{"x/v1/x.proto"}, "paths=source_relative,federation=apollo2")
	errText := resp.GetError()
	if errText == "" {
		t.Fatal("response error = empty, want case-insensitive output path collision error")
	}
	for _, substr := range []string{
		"x/v1/xv1graphqlconnect/x.v1.FooBar.graphql",
		"x/v1/xv1graphqlconnect/x.v1.Foobar.graphql",
		"case-insensitive",
		"rename one of the services so the output paths differ",
	} {
		if !strings.Contains(errText, substr) {
			t.Errorf("response error = %q, want substring %q", errText, substr)
		}
	}
	for _, unwanted := range []string{"go_package", "rename one of the proto files"} {
		if strings.Contains(errText, unwanted) {
			t.Errorf("response error = %q, must not contain %q", errText, unwanted)
		}
	}
	if len(resp.GetFile()) != 0 {
		t.Fatalf("output files = %d, want 0 on case-insensitive output path collision: %v", len(resp.GetFile()), resp.GetFile())
	}
	fixedSet := compileFixtures(t)
	fixedSource := strings.Replace(source, "service Foobar", "service Foobaz", 1)
	compileProtoSource(t, fixedSet, "x/v1/x.proto", fixedSource)
	fixedResp := runPlugin(t, fixedSet, []string{"x/v1/x.proto"}, "paths=source_relative,federation=apollo2")
	if err := fixedResp.GetError(); err != "" {
		t.Fatalf("after renaming the service, response error = %q, want none", err)
	}
	if len(fixedResp.GetFile()) != 3 {
		t.Errorf("after renaming the service, output files = %d, want 3", len(fixedResp.GetFile()))
	}
}

func TestGenerateOutputPathCollisionGoFilesCaseInsensitiveReturnsErrorAndNoOutput(t *testing.T) {
	set := compileFixtures(t)
	lower := serviceProtoSource("x.v1", "FooService", "foo")
	upper := serviceProtoSource("x.v2", "BarService", "bar")
	compileProtoSource(t, set, "x/v1/x.proto", lower)
	compileProtoSource(t, set, "x/v1/X.proto", upper)
	resp := runPlugin(t, set, []string{"x/v1/x.proto", "x/v1/X.proto"}, "paths=source_relative,federation=apollo2")
	errText := resp.GetError()
	if errText == "" {
		t.Fatal("response error = empty, want case-insensitive output path collision error")
	}
	for _, substr := range []string{
		"x/v1/apigraphqlconnect/X.graphqlconnect.go",
		"x/v1/apigraphqlconnect/x.graphqlconnect.go",
		"x/v1/X.proto",
		"x/v1/x.proto",
		"case-insensitive",
		"rename one of the proto files or change its go_package so the output paths differ",
	} {
		if !strings.Contains(errText, substr) {
			t.Errorf("response error = %q, want substring %q", errText, substr)
		}
	}
	if len(resp.GetFile()) != 0 {
		t.Fatalf("output files = %d, want 0 on case-insensitive output path collision: %v", len(resp.GetFile()), resp.GetFile())
	}
	fixedSet := compileFixtures(t)
	compileProtoSource(t, fixedSet, "x/v1/x.proto", lower)
	compileProtoSource(t, fixedSet, "x/v1/y.proto", upper)
	fixedResp := runPlugin(t, fixedSet, []string{"x/v1/x.proto", "x/v1/y.proto"}, "paths=source_relative,federation=apollo2")
	if err := fixedResp.GetError(); err != "" {
		t.Fatalf("after renaming the proto file, response error = %q, want none", err)
	}
	if len(fixedResp.GetFile()) != 4 {
		t.Errorf("after renaming the proto file, output files = %d, want 4", len(fixedResp.GetFile()))
	}
}

func TestGenerateOutputPathCollisionDifferentProtoSDLCaseInsensitiveReturnsErrorAndNoOutput(t *testing.T) {
	const guidance = "rename one of the services or change the go_package of one of the proto files so the output paths differ"
	sourceFor := func(service, field, goPackage, msgPrefix string) string {
		return `syntax = "proto3";
package x.v1;
import "graphql/schema.proto";
option go_package = "` + goPackage + `";
message ` + msgPrefix + `GetRequest { string id = 1 [(graphql.field).id = true]; }
message ` + msgPrefix + `GetResponse { string value = 1; }
service ` + service + ` {
  rpc Get(` + msgPrefix + `GetRequest) returns (` + msgPrefix + `GetResponse) {
    option (graphql.rpc) = { resolvers: [{ parent: "Query", field: "` + field + `", response_field: "value" }] };
  }
}
`
	}
	const goPackage = "example.com/gen/x/v1;xv1"
	fooBar := sourceFor("FooBar", "fooBar", goPackage, "A")
	foobar := sourceFor("Foobar", "foobar", goPackage, "B")
	checkError := func(t *testing.T, resp *pluginpb.CodeGeneratorResponse) {
		t.Helper()
		errText := resp.GetError()
		if errText == "" {
			t.Fatal("response error = empty, want case-insensitive output path collision error")
		}
		for _, substr := range []string{
			"x/v1/xv1graphqlconnect/x.v1.FooBar.graphql",
			"x/v1/xv1graphqlconnect/x.v1.Foobar.graphql",
			"service x.v1.FooBar in proto file x/v1/a.proto",
			"service x.v1.Foobar in proto file x/v1/b.proto",
			"case-insensitive",
			guidance,
		} {
			if !strings.Contains(errText, substr) {
				t.Errorf("response error = %q, want substring %q", errText, substr)
			}
		}
		for _, unwanted := range []string{
			"rename one of the proto files or change its go_package",
			"rename one of the services so the output paths differ",
		} {
			if strings.Contains(errText, unwanted) {
				t.Errorf("response error = %q, must not contain %q", errText, unwanted)
			}
		}
		if len(resp.GetFile()) != 0 {
			t.Fatalf("output files = %d, want 0 on case-insensitive output path collision: %v", len(resp.GetFile()), resp.GetFile())
		}
	}

	set := compileFixtures(t)
	compileProtoSource(t, set, "x/v1/a.proto", fooBar)
	compileProtoSource(t, set, "x/v1/b.proto", foobar)
	resp := runPlugin(t, set, []string{"x/v1/a.proto", "x/v1/b.proto"}, "paths=source_relative,federation=apollo2")
	checkError(t, resp)

	t.Run("rename_service", func(t *testing.T) {
		fixedSet := compileFixtures(t)
		compileProtoSource(t, fixedSet, "x/v1/a.proto", fooBar)
		compileProtoSource(t, fixedSet, "x/v1/b.proto", strings.Replace(foobar, "service Foobar", "service Foobaz", 1))
		fixedResp := runPlugin(t, fixedSet, []string{"x/v1/a.proto", "x/v1/b.proto"}, "paths=source_relative,federation=apollo2")
		if err := fixedResp.GetError(); err != "" {
			t.Fatalf("after renaming the service, response error = %q, want none", err)
		}
		if len(fixedResp.GetFile()) != 4 {
			t.Errorf("after renaming the service, output files = %d, want 4", len(fixedResp.GetFile()))
		}
	})

	t.Run("change_go_package", func(t *testing.T) {
		fixedSet := compileFixtures(t)
		compileProtoSource(t, fixedSet, "x/v1/a.proto", fooBar)
		compileProtoSource(t, fixedSet, "x/v1/b.proto", sourceFor("Foobar", "foobar", "example.com/gen/y/v1;yv1", "B"))
		fixedResp := runPlugin(t, fixedSet, []string{"x/v1/a.proto", "x/v1/b.proto"}, "paths=source_relative,federation=apollo2")
		if err := fixedResp.GetError(); err != "" {
			t.Fatalf("after changing go_package, response error = %q, want none", err)
		}
		if len(fixedResp.GetFile()) != 4 {
			t.Errorf("after changing go_package, output files = %d, want 4", len(fixedResp.GetFile()))
		}
	})

	t.Run("rename_proto_file", func(t *testing.T) {
		renamedSet := compileFixtures(t)
		compileProtoSource(t, renamedSet, "x/v1/a.proto", fooBar)
		compileProtoSource(t, renamedSet, "x/v1/c.proto", foobar)
		renamedResp := runPlugin(t, renamedSet, []string{"x/v1/a.proto", "x/v1/c.proto"}, "paths=source_relative,federation=apollo2")
		if renamedResp.GetError() == "" {
			t.Fatal("after renaming the proto file, response error = empty, want case-insensitive output path collision error")
		}
		for _, substr := range []string{
			"x/v1/xv1graphqlconnect/x.v1.FooBar.graphql",
			"x/v1/xv1graphqlconnect/x.v1.Foobar.graphql",
			"service x.v1.FooBar in proto file x/v1/a.proto",
			"service x.v1.Foobar in proto file x/v1/c.proto",
			guidance,
		} {
			if !strings.Contains(renamedResp.GetError(), substr) {
				t.Errorf("response error = %q, want substring %q", renamedResp.GetError(), substr)
			}
		}
		if len(renamedResp.GetFile()) != 0 {
			t.Fatalf("after renaming the proto file, output files = %d, want 0 on collision: %v", len(renamedResp.GetFile()), renamedResp.GetFile())
		}
	})
}

func TestGenerateOutputPathCollisionMixedPathsReturnsErrorAndNoOutput(t *testing.T) {
	set := compileFixtures(t)
	compileProtoSource(t, set, "a/v1/service.proto", serviceProtoSource("a.v1", "AService", "a"))
	compileProtoSource(t, set, "b/v1/service.proto", serviceProtoSource("b.v1", "BService", "b"))
	compileProtoSource(t, set, "c/v1/Service.proto", serviceProtoSource("c.v1", "CService", "c"))
	files := []string{"a/v1/service.proto", "b/v1/service.proto", "c/v1/Service.proto"}
	resp := runPlugin(t, set, files, "federation=apollo2")
	errText := resp.GetError()
	if errText == "" {
		t.Fatal("response error = empty, want output path collision error")
	}
	for _, substr := range []string{
		"same path or differ only in case",
		"example.com/gen/api/apigraphqlconnect/service.graphqlconnect.go",
		"example.com/gen/api/apigraphqlconnect/Service.graphqlconnect.go",
		"a/v1/service.proto",
		"b/v1/service.proto",
		"c/v1/Service.proto",
		"go_package",
	} {
		if !strings.Contains(errText, substr) {
			t.Errorf("response error = %q, want substring %q", errText, substr)
		}
	}
	if len(resp.GetFile()) != 0 {
		t.Fatalf("output files = %d, want 0 on output path collision: %v", len(resp.GetFile()), resp.GetFile())
	}
	fixedSet := compileFixtures(t)
	compileProtoSource(t, fixedSet, "a/v1/service.proto", serviceProtoSource("a.v1", "AService", "a"))
	compileProtoSource(t, fixedSet, "b/v1/service_b.proto", serviceProtoSource("b.v1", "BService", "b"))
	compileProtoSource(t, fixedSet, "c/v1/other.proto", serviceProtoSource("c.v1", "CService", "c"))
	fixedFiles := []string{"a/v1/service.proto", "b/v1/service_b.proto", "c/v1/other.proto"}
	fixedResp := runPlugin(t, fixedSet, fixedFiles, "federation=apollo2")
	if err := fixedResp.GetError(); err != "" {
		t.Fatalf("after renaming the proto files, response error = %q, want none", err)
	}
	if len(fixedResp.GetFile()) != 6 {
		t.Errorf("after renaming the proto files, output files = %d, want 6", len(fixedResp.GetFile()))
	}
}

func serviceProtoSource(pkg, service, field string) string {
	return `syntax = "proto3";
package ` + pkg + `;
import "graphql/schema.proto";
option go_package = "example.com/gen/api;api";
message GetRequest { string id = 1 [(graphql.field).id = true]; }
message GetResponse { string value = 1; }
service ` + service + ` {
  rpc Get(GetRequest) returns (GetResponse) {
    option (graphql.rpc) = { resolvers: [{ parent: "Query", field: "` + field + `", response_field: "value" }] };
  }
}
`
}

func TestGenerateSDLFileForServiceWithoutProtoPackage(t *testing.T) {
	set := compileFixtures(t)
	source := `syntax = "proto3";
import "graphql/schema.proto";
option go_package = "example.com/gen/nopkg;nopkg";
message GetRequest { string id = 1 [(graphql.field).id = true]; }
message GetResponse { string value = 1; }
service FooService {
  rpc Get(GetRequest) returns (GetResponse) {
    option (graphql.rpc) = { resolvers: [{ parent: "Query", field: "foo", response_field: "value" }] };
  }
}
`
	compileProtoSource(t, set, "nopkg/v1/foo.proto", source)
	resp := runPlugin(t, set, []string{"nopkg/v1/foo.proto"}, "paths=source_relative,federation=apollo2")
	sdlName, sdlContent := outputFileWithSuffix(t, resp, ".graphql")
	const wantSDLName = "nopkg/v1/nopkggraphqlconnect/FooService.graphql"
	if sdlName != wantSDLName {
		t.Errorf("SDL file name = %q, want %q", sdlName, wantSDLName)
	}
	_, goContent := outputFileWithSuffix(t, resp, ".graphqlconnect.go")
	checkGeneratedSDLFile(t, sdlName, sdlContent, embeddedSubgraphs(t, goContent)["FooServiceSubgraph"], "nopkg/v1/foo.proto")
}

func TestOutputPathCollisionErrorsReportsSharedGoFilePath(t *testing.T) {
	outputs := []outputFile{
		{
			sourcePath: "b/v1/service.proto",
			dir:        "example.com/gen/api/apigraphqlconnect",
			filename:   "example.com/gen/api/apigraphqlconnect/service.graphqlconnect.go",
			services:   []outputService{{fullName: "b.v1.BService"}},
		},
		{
			sourcePath: "a/v1/service.proto",
			dir:        "example.com/gen/api/apigraphqlconnect",
			filename:   "example.com/gen/api/apigraphqlconnect/service.graphqlconnect.go",
			services:   []outputService{{fullName: "a.v1.AService"}},
		},
		{
			sourcePath: "c/v1/service.proto",
			dir:        "example.com/gen/api/apigraphqlconnect",
			filename:   "example.com/gen/api/apigraphqlconnect/service.graphqlconnect.go",
			services:   []outputService{{fullName: "c.v1.CService"}},
		},
	}
	got := outputPathCollisionErrors(outputs)
	want := []string{`output file "example.com/gen/api/apigraphqlconnect/service.graphqlconnect.go" is generated by proto file a/v1/service.proto and proto file b/v1/service.proto and proto file c/v1/service.proto; rename one of the proto files or change its go_package so the output paths differ`}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("outputPathCollisionErrors() = %q, want %q", got, want)
	}
	reversed := []outputFile{outputs[2], outputs[1], outputs[0]}
	if gotReversed := outputPathCollisionErrors(reversed); !reflect.DeepEqual(gotReversed, want) {
		t.Errorf("outputPathCollisionErrors(reversed) = %q, want %q", gotReversed, want)
	}
}

func TestCommittedGeneratedSDLMatchesEmbeddedIR(t *testing.T) {
	roots := []string{
		filepath.Join("..", "testproto", "gen"),
		filepath.Join("..", "testproto", "gengraphql"),
		filepath.Join("..", "..", "examples", "reviews", "gen"),
	}
	expectedSDL := map[string]bool{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(filePath string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() || !strings.HasSuffix(filePath, ".graphqlconnect.go") {
				return nil
			}
			data, err := os.ReadFile(filePath)
			if err != nil {
				return err
			}
			sourcePath := generatedGoSourcePath(t, filePath, string(data))
			subgraphs := embeddedSubgraphs(t, string(data))
			names := sortedSubgraphKeys(subgraphs)
			for _, varName := range names {
				subgraph := subgraphs[varName]
				sdlPath := filepath.Join(filepath.Dir(filePath), subgraph.Service+".graphql")
				sdlData, err := os.ReadFile(sdlPath)
				if err != nil {
					t.Errorf("read SDL file for %s: %v", varName, err)
					continue
				}
				expectedSDL[sdlPath] = true
				checkGeneratedSDLFile(t, filepath.ToSlash(sdlPath), string(sdlData), subgraph, sourcePath)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(filePath string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() || !strings.HasSuffix(filePath, ".graphql") {
				return nil
			}
			if !expectedSDL[filePath] {
				t.Errorf("SDL file %s has no matching embedded service", filepath.ToSlash(filePath))
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
}

func TestCommittedGeneratedSDLParsesWithDirectiveDefinitions(t *testing.T) {
	roots := []string{
		filepath.Join("..", "testproto", "gen"),
		filepath.Join("..", "testproto", "gengraphql"),
		filepath.Join("..", "..", "examples", "reviews", "gen"),
	}
	found := 0
	for _, root := range roots {
		err := filepath.WalkDir(root, func(filePath string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() || !strings.HasSuffix(filePath, ".graphql") {
				return nil
			}
			data, err := os.ReadFile(filePath)
			if err != nil {
				return err
			}
			found++
			checkGeneratedSDLParses(t, filepath.ToSlash(filePath), string(data))
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	if found == 0 {
		t.Fatal("no committed SDL files found")
	}
}

func generatedGoSourcePath(t *testing.T, name, content string) string {
	t.Helper()
	const prefix = "// Code generated by protoc-gen-graphqlconnect. DO NOT EDIT.\n//\n// Source: "
	rest, ok := strings.CutPrefix(content, prefix)
	if !ok {
		t.Fatalf("%s: missing generated header", name)
	}
	sourcePath, _, ok := strings.Cut(rest, "\n")
	if !ok || sourcePath == "" {
		t.Fatalf("%s: missing Source comment", name)
	}
	return sourcePath
}
