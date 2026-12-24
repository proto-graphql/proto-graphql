package translate_test

import (
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/bufbuild/protocompile"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	"github.com/proto-graphql/proto-graphql/go/internal/sdl"
	"github.com/proto-graphql/proto-graphql/go/internal/translate"
)

var update = flag.Bool("update", false, "update golden files")

type compiled struct {
	messages map[protoreflect.FullName]protoreflect.MessageDescriptor
}

func compileTestdata(t *testing.T) *compiled {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("testdata", "*.proto"))
	if err != nil {
		t.Fatalf("glob testdata: %v", err)
	}
	files := make([]string, len(paths))
	for i, path := range paths {
		name := filepath.Base(path)
		files[i] = name
	}
	sort.Strings(files)
	compiler := protocompile.Compiler{
		Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{
			ImportPaths: []string{"testdata", "../../../proto"},
		}),
		SourceInfoMode: protocompile.SourceInfoStandard,
	}
	compiledFiles, err := compiler.Compile(context.Background(), files...)
	if err != nil {
		t.Fatalf("compile testdata: %v", err)
	}
	c := &compiled{messages: map[protoreflect.FullName]protoreflect.MessageDescriptor{}}
	for _, file := range compiledFiles {
		collectMessages(file.Messages(), c.messages)
	}
	return c
}

func collectMessages(messages protoreflect.MessageDescriptors, out map[protoreflect.FullName]protoreflect.MessageDescriptor) {
	for i := 0; i < messages.Len(); i++ {
		m := messages.Get(i)
		out[m.FullName()] = m
		collectMessages(m.Messages(), out)
	}
}

func (c *compiled) message(t *testing.T, name string) protoreflect.MessageDescriptor {
	t.Helper()
	m, ok := c.messages[protoreflect.FullName(name)]
	if !ok {
		t.Fatalf("message %s not found in testdata", name)
	}
	return m
}

func (c *compiled) messagesFor(t *testing.T, names []string) []protoreflect.MessageDescriptor {
	t.Helper()
	out := make([]protoreflect.MessageDescriptor, len(names))
	for i, name := range names {
		out[i] = c.message(t, name)
	}
	return out
}

func TestTypesGolden(t *testing.T) {
	data := compileTestdata(t)
	const p = "translate.testdata."
	cases := []struct {
		name    string
		outputs []string
		inputs  []string
		opts    translate.Options
		wantErr bool
	}{
		{
			name:    "type_names",
			outputs: []string{p + "typenames.Root"},
			inputs:  []string{p + "typenames.Root"},
		},
		{
			name:    "field_names",
			outputs: []string{p + "fieldnames.Fields"},
			inputs:  []string{p + "fieldnames.Fields"},
		},
		{
			name:    "nullability",
			outputs: []string{p + "nullability.Null"},
			inputs:  []string{p + "nullability.Null"},
		},
		{
			name:    "nullability_proto2",
			outputs: []string{p + "proto2.M"},
			inputs:  []string{p + "proto2.M"},
		},
		{
			name:    "comments",
			outputs: []string{p + "comments.Commented"},
			inputs:  []string{p + "comments.Commented"},
		},
		{
			name:    "deprecation",
			outputs: []string{p + "deprecation.DeprecatedMessage", p + "deprecation.NotDeprecatedMessage"},
			inputs:  []string{p + "deprecation.NotDeprecatedMessage"},
		},
		{
			name:    "ignore",
			outputs: []string{p + "ignore.Root", p + "ignorefile.IgnoredByFile"},
			inputs:  []string{p + "ignore.Root", p + "ignorefile.IgnoredByFile"},
		},
		{
			name:    "enums",
			outputs: []string{p + "enums.Holder"},
			inputs:  []string{p + "enums.Holder"},
		},
		{
			name:    "oneof",
			outputs: []string{p + "oneof.Parent"},
			inputs:  []string{p + "oneof.Parent"},
		},
		{
			name:    "oneof_non_message",
			outputs: []string{p + "oneofnonmessage.Bad"},
			wantErr: true,
		},
		{
			name:    "squash_union",
			outputs: []string{p + "squash.Wrapper"},
			inputs:  []string{p + "squash.Wrapper"},
		},
		{
			name:    "scalars",
			outputs: []string{p + "scalars.Scalars"},
			inputs:  []string{p + "scalars.Scalars"},
		},
		{
			name:    "scalar_overrides",
			outputs: []string{p + "scalaroverrides.Overridden"},
			inputs:  []string{p + "scalaroverrides.Overridden"},
			opts: translate.Options{Scalars: map[string]string{
				"int64":                      "BigInt",
				"int32":                      "SmallInt",
				p + "scalaroverrides.Custom": "Date",
				"google.protobuf.Timestamp":  "Instant",
			}},
		},
		{
			name:    "ids",
			outputs: []string{p + "ids.User"},
			inputs:  []string{p + "ids.User"},
		},
		{
			name:    "nested",
			outputs: []string{p + "nested.Parent"},
			inputs:  []string{p + "nested.Parent"},
		},
		{
			name: "empty",
			outputs: []string{
				p + "empty.Empty",
				p + "empty.AllRemoved",
				p + "empty.ObjectEmpty",
				p + "empty.InputEmpty",
			},
			inputs: []string{
				p + "empty.Empty",
				p + "empty.AllRemoved",
				p + "empty.ObjectEmpty",
				p + "empty.InputEmpty",
			},
		},
		{
			name:    "reachable",
			outputs: []string{p + "reachable.OutputRoot"},
			inputs:  []string{p + "reachable.InputRoot"},
		},
		{
			name:    "collision",
			outputs: []string{p + "collision.CollisionRoot", p + "collision.OneofCollisionRoot"},
			wantErr: true,
		},
		{
			name:    "unsupported_interface",
			outputs: []string{p + "interface.Root"},
			inputs:  []string{p + "interface.Root"},
			wantErr: true,
		},
		{
			name:    "unsupported_map",
			outputs: []string{p + "map.Root"},
			inputs:  []string{p + "map.Root"},
			wantErr: true,
		},
		{
			name:    "unsupported_schema_options",
			outputs: []string{p + "schemarequests.Req"},
			inputs:  []string{p + "schemaresponses.Resp"},
			wantErr: true,
		},
		{
			name:    "schema_ignore_reqresp",
			outputs: []string{p + "schemaignorereqresp.Normal"},
			inputs:  []string{p + "schemaignorereqresp.Normal"},
		},
		{
			name:    "partial_input_ignored",
			outputs: []string{p + "partial.Root"},
			inputs:  []string{p + "partial.Root"},
		},
		{
			name:    "enum_empty",
			outputs: []string{p + "enumempty.Root"},
			inputs:  []string{p + "enumempty.Root"},
			wantErr: true,
		},
		{
			name:    "multiple_errors",
			outputs: []string{p + "multipleerrors.Root"},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outputs := data.messagesFor(t, tc.outputs)
			inputs := data.messagesFor(t, tc.inputs)
			subgraph, err := translate.Types(outputs, inputs, tc.opts)
			dir := filepath.Join("testdata", "golden", tc.name)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Types() error = nil, want error")
				}
				if subgraph != nil {
					t.Fatalf("Types() subgraph = %v, want nil on error", subgraph)
				}
				compareGolden(t, filepath.Join(dir, "error.txt"), err.Error()+"\n")
				return
			}
			if err != nil {
				t.Fatalf("Types() error = %v", err)
			}
			irJSON, err := ir.Encode(subgraph)
			if err != nil {
				t.Fatalf("ir.Encode() error = %v", err)
			}
			compareGolden(t, filepath.Join(dir, "ir.json"), irJSON+"\n")
			schema := sdl.Print(subgraph)
			compareGolden(t, filepath.Join(dir, "schema.graphql"), schema)
			if _, err := parser.ParseSchema(&ast.Source{Name: tc.name + ".graphql", Input: schema}); err != nil {
				t.Fatalf("ParseSchema() error = %v\n%s", err, schema)
			}
			if _, err := ir.Decode(irJSON); err != nil {
				t.Fatalf("ir.Decode() error = %v", err)
			}
		})
	}
}

func compareGolden(t *testing.T, path, got string) {
	t.Helper()
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir golden dir: %v", err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden %s: %v", path, err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v", path, err)
	}
	if got != string(want) {
		t.Errorf("golden %s mismatch:\ngot:\n%s\nwant:\n%s", path, got, want)
	}
}

func TestTypesErrorsAreDeterministic(t *testing.T) {
	data := compileTestdata(t)
	root := data.message(t, "translate.testdata.multipleerrors.Root")
	var first string
	for i := 0; i < 5; i++ {
		_, err := translate.Types([]protoreflect.MessageDescriptor{root}, nil, translate.Options{})
		if err == nil {
			t.Fatal("Types() error = nil, want error")
		}
		if i == 0 {
			first = err.Error()
			continue
		}
		if err.Error() != first {
			t.Fatalf("error changed between runs:\n%s\nvs\n%s", first, err.Error())
		}
	}
	wantOrder := []string{
		"translate.testdata.multipleerrors.BadEnum:",
		"translate.testdata.multipleerrors.BadInterface:",
		"translate.testdata.multipleerrors.BadMap.labels:",
		"translate.testdata.multipleerrors.BadOneof.count:",
	}
	lines := strings.Split(first, "\n")
	if len(lines) != len(wantOrder) {
		t.Fatalf("got %d errors, want %d:\n%s", len(lines), len(wantOrder), first)
	}
	for i, prefix := range wantOrder {
		if !strings.HasPrefix(lines[i], prefix) {
			t.Errorf("error line %d = %q, want prefix %q", i, lines[i], prefix)
		}
	}
}

func TestErrorsJoined(t *testing.T) {
	data := compileTestdata(t)
	root := data.message(t, "translate.testdata.multipleerrors.Root")
	_, err := translate.Types([]protoreflect.MessageDescriptor{root}, nil, translate.Options{})
	if err == nil {
		t.Fatal("Types() error = nil, want error")
	}
	var unwrap interface{ Unwrap() []error }
	if !errors.As(err, &unwrap) {
		t.Fatalf("error does not wrap multiple errors: %T", err)
	}
	if got := len(unwrap.Unwrap()); got != 4 {
		t.Fatalf("joined error count = %d, want 4: %v", got, err)
	}
}
