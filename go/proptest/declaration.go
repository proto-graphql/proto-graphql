package proptest

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/bufbuild/protocompile"
	"github.com/bufbuild/protocompile/linker"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"pgregory.net/rapid"
)

// declaration is an annotated proto service. Every declaration that
// drawDeclaration returns is meant to be valid, so a translation or mount error
// is a defect in the generator or in the checks.
//
// Declarations refer to types by an index that wraps around the number of
// candidates. Removing any element therefore leaves a valid declaration, which
// lets rapid shrink a counterexample one element at a time.
type declaration struct {
	// strict makes object fields non-null by default, so that a failure nulls
	// several levels of the response.
	strict     bool
	messages   []messageDecl
	unions     []unionDecl
	extraRoots []resultDecl
	typeFields []typeFieldDecl
}

type messageDecl struct {
	// keyType is the proto type of the entity key, or empty for a message that
	// is not an entity.
	keyType      string
	optionalName bool
	lookup       lookupDecl
	root         resultDecl
	fields       []fieldDecl
}

// unionDecl is a message with squash_union, which becomes a union type.
type unionDecl struct {
	members []int
}

type fieldForm int

const (
	formScalar fieldForm = iota
	formComposite
	formReference
	formOneof
)

type fieldDecl struct {
	form        fieldForm
	scalar      string
	target      int
	members     []int
	repeated    bool
	optional    bool
	nullability string
	renamed     bool
	required    bool
}

// lookupDecl declares how an entity is resolved from its key.
type lookupDecl struct {
	internal     bool
	batch        bool
	maxBatchSize int
}

// resultDecl declares an RPC by its arguments and by what it returns.
type resultDecl struct {
	arguments   []string
	form        resultForm
	scalar      string
	target      int
	repeated    bool
	nullability string
	// whole exposes the response message instead of its only field.
	whole bool
}

type resultForm int

const (
	resultComposite resultForm = iota
	resultScalar
	resultEmpty
)

// typeFieldDecl declares a field that an RPC adds to an object type.
type typeFieldDecl struct {
	parent       int
	batch        bool
	group        bool
	maxBatchSize int
	result       resultDecl
}

const (
	maxMessages = 4
	idOption    = "[(graphql.field).id = true]"
)

// scalarTypes starts with the types that make the simplest counterexample. The
// enums are repeated because they have more cases to cover than other types.
var scalarTypes = []string{
	"string", "int32", "bool", "Color", "Size", "int64", "uint32", "uint64", "float", "double", "bytes",
	"sint32", "sfixed64", "google.protobuf.Timestamp", "google.protobuf.StringValue",
	"google.protobuf.UInt32Value", "google.protobuf.Int64Value", "google.protobuf.BoolValue",
	"Color", "Color", "Size",
}

// externalTypes are the GraphQL types owned by other subgraphs. Their key is
// always a string field exposed as `id: ID!`.
var externalTypes = []string{"Ext0", "Ext1"}

func oneIn(t *rapid.T, n int, label string) bool {
	return rapid.IntRange(0, n-1).Draw(t, label) == n-1
}

func drawDeclaration(t *rapid.T) *declaration {
	d := &declaration{
		strict:     rapid.Bool().Draw(t, "strict"),
		messages:   rapid.SliceOfN(rapid.Custom(drawMessageDecl), 1, maxMessages).Draw(t, "messages"),
		unions:     rapid.SliceOfN(rapid.Custom(drawUnionDecl), 0, 1).Draw(t, "unions"),
		extraRoots: rapid.SliceOfN(rapid.Custom(drawResultDecl), 0, 1).Draw(t, "extra root fields"),
		typeFields: rapid.SliceOfN(rapid.Custom(drawTypeFieldDecl), 0, 6).Draw(t, "type fields"),
	}
	if oneIn(t, 3, "recursive") {
		// With a single type, every RPC field can be selected again below its own
		// result. Long chains of calls in several branches are rare otherwise.
		d.strict, d.messages = true, d.messages[:1]
		d.typeFields = append(d.typeFields,
			typeFieldDecl{parent: len(externalTypes), result: resultDecl{repeated: true}},
			typeFieldDecl{parent: len(externalTypes), batch: true})
	}
	return d
}

func drawMessageDecl(t *rapid.T) messageDecl {
	m := messageDecl{
		keyType:      rapid.SampledFrom([]string{"", "string", "int64", "uint32"}).Draw(t, "key type"),
		optionalName: rapid.Bool().Draw(t, "optional name"),
		root:         drawResultDecl(t),
		fields:       rapid.SliceOfN(rapid.Custom(drawFieldDecl), 0, 4).Draw(t, "fields"),
	}
	if m.keyType != "" {
		m.lookup = lookupDecl{internal: oneIn(t, 4, "internal"), batch: rapid.Bool().Draw(t, "batch")}
	}
	if m.lookup.batch {
		m.lookup.maxBatchSize = drawMaxBatchSize(t)
	}
	return m
}

func drawMaxBatchSize(t *rapid.T) int {
	return rapid.IntRange(0, 3).Draw(t, "max batch size")
}

func drawTarget(t *rapid.T) int {
	return rapid.IntRange(0, 2*maxMessages).Draw(t, "target")
}

func drawMembers(t *rapid.T) []int {
	return rapid.SliceOfNDistinct(rapid.IntRange(0, maxMessages-1), 1, 3, rapid.ID[int]).Draw(t, "members")
}

func drawNullability(t *rapid.T) string {
	return rapid.SampledFrom([]string{"", "NON_NULL", "NULLABLE"}).Draw(t, "nullability")
}

func drawUnionDecl(t *rapid.T) unionDecl {
	return unionDecl{members: drawMembers(t)}
}

func drawFieldDecl(t *rapid.T) fieldDecl {
	f := fieldDecl{form: rapid.SampledFrom([]fieldForm{
		formScalar, formComposite, formReference, formOneof, formReference,
	}).Draw(t, "form")}
	switch f.form {
	case formOneof:
		f.members = drawMembers(t)
		f.required = rapid.Bool().Draw(t, "required")
		return f
	case formScalar:
		f.scalar = rapid.SampledFrom(scalarTypes).Draw(t, "scalar")
		f.optional = rapid.Bool().Draw(t, "optional")
	default:
		f.target = drawTarget(t)
	}
	f.repeated = rapid.Bool().Draw(t, "repeated")
	f.nullability = drawNullability(t)
	f.renamed = oneIn(t, 8, "renamed")
	return f
}

func drawResultDecl(t *rapid.T) resultDecl {
	r := resultDecl{
		arguments: rapid.SliceOfN(rapid.SampledFrom([]string{
			"optional int32", "optional string", "optional bool", "int32", "string", "bool",
		}), 0, 2).Draw(t, "arguments"),
		form: rapid.SampledFrom([]resultForm{
			resultComposite, resultComposite, resultComposite, resultScalar, resultEmpty,
		}).Draw(t, "form"),
	}
	switch r.form {
	case resultEmpty:
		return r
	case resultScalar:
		r.scalar = rapid.SampledFrom(scalarTypes).Draw(t, "scalar")
	default:
		r.target = drawTarget(t)
	}
	r.repeated = rapid.Bool().Draw(t, "repeated")
	r.nullability = drawNullability(t)
	r.whole = oneIn(t, 4, "whole")
	return r
}

func drawTypeFieldDecl(t *rapid.T) typeFieldDecl {
	f := typeFieldDecl{parent: drawTarget(t), result: drawResultDecl(t)}
	if f.batch = rapid.Bool().Draw(t, "batch"); f.batch {
		f.group = rapid.Bool().Draw(t, "group")
		f.maxBatchSize = drawMaxBatchSize(t)
	}
	return f
}

// GoString keeps the draw log of a failing case readable. The failure message
// contains the proto source.
func (d *declaration) GoString() string { return "declaration" }

func messageName(i int) string { return fmt.Sprintf("T%d", i) }

func pick[E any](candidates []E, index int) E { return candidates[index%len(candidates)] }

// composites lists the messages that become object or union types.
func (d *declaration) composites() []string {
	var out []string
	for i := range d.messages {
		out = append(out, messageName(i))
	}
	for i := range d.unions {
		out = append(out, fmt.Sprintf("U%d", i))
	}
	return out
}

// referenceTargets maps the types that a field may refer to to the proto type
// of their key.
func (d *declaration) referenceTargets() (names []string, keyTypes map[string]string) {
	keyTypes = map[string]string{}
	for i, m := range d.messages {
		if m.keyType != "" {
			names = append(names, messageName(i))
			keyTypes[messageName(i)] = m.keyType
		}
	}
	for _, name := range externalTypes {
		names = append(names, name)
		keyTypes[name] = "string"
	}
	return names, keyTypes
}

func (d *declaration) members(indexes []int) []string {
	var out []string
	for _, i := range indexes {
		if name := messageName(i % len(d.messages)); !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// source renders the declaration as a proto file.
func (d *declaration) source() string {
	w := &protoWriter{d: d}
	w.line(`syntax = "proto3";`)
	w.line(`package gen.v1;`)
	w.line(`import "google/protobuf/empty.proto";`)
	w.line(`import "google/protobuf/timestamp.proto";`)
	w.line(`import "google/protobuf/wrappers.proto";`)
	w.line(`import "graphql/schema.proto";`)
	w.line(`enum Color { COLOR_UNSPECIFIED = 0; COLOR_RED = 1; COLOR_BLUE = 2; }`)
	w.line(`enum Size { SIZE_SMALL = 0; SIZE_LARGE = 1; }`)
	for i, m := range d.messages {
		w.message(i, m)
	}
	for i, u := range d.unions {
		w.line("message U%d {", i)
		w.line("  option (graphql.object_type).squash_union = true;")
		w.oneof("value", 1, u.members)
		w.line("}")
	}
	for i, m := range d.messages {
		if m.keyType != "" {
			w.lookup(fmt.Sprintf("lookup%d", i), messageName(i), m)
		}
		// A message that no RPC returns is not part of the subgraph, and naming
		// it as a parent type would declare a type of another subgraph.
		root := m.root
		root.form, root.target = resultComposite, i
		w.rootField(fmt.Sprintf("root%d", i), root)
	}
	for i, r := range d.extraRoots {
		w.rootField(fmt.Sprintf("extra%d", i), r)
	}
	for i, f := range d.typeFields {
		w.typeField(fmt.Sprintf("field%d", i), f)
	}
	w.line("service S {")
	w.b.WriteString(w.service.String())
	w.line("}")
	return w.b.String()
}

type protoWriter struct {
	d       *declaration
	b       strings.Builder
	service strings.Builder
	rpcs    int
}

func (w *protoWriter) line(format string, args ...any) {
	fmt.Fprintf(&w.b, format+"\n", args...)
}

func (w *protoWriter) message(index int, m messageDecl) {
	w.line("message %s {", messageName(index))
	if m.keyType != "" {
		w.line(`  option (graphql.object_type).federation = { key: ["id"] };`)
		w.line("  %s id = 1 %s;", m.keyType, idOption)
	}
	w.line("  %sstring name = 2;", when(m.optionalName, "optional "))
	number := 3
	for _, f := range m.fields {
		number = w.field(f, number)
	}
	w.line("}")
}

// outputNullability renders the nullability of a field, or nothing when the
// default of the translation applies.
func (w *protoWriter) outputNullability(drawn string, object bool) string {
	if drawn == "" && object && w.d.strict {
		drawn = "NON_NULL"
	}
	return when(drawn != "", " output_nullability: "+drawn)
}

func when(ok bool, text string) string {
	if ok {
		return text
	}
	return ""
}

// field writes f with the given field number and returns the next free number.
func (w *protoWriter) field(f fieldDecl, number int) int {
	label := when(f.repeated, "repeated ")
	typ, nullability := f.scalar, f.nullability
	switch f.form {
	case formOneof:
		if f.required {
			w.line("  // Required.")
		}
		return w.oneof(fmt.Sprintf("choice%d", number), number, f.members)
	case formReference:
		options := w.outputNullability(nullability, true)
		names, keyTypes := w.d.referenceTargets()
		target := pick(names, f.target)
		w.line(`  %s%s ref%d_id = %d [(graphql.field) = { id: true federation: { reference: { type: %q key: "id" name: "ref%d" } }%s }];`,
			label, keyTypes[target], number, number, target, number, options)
		return number + 1
	case formComposite:
		typ = pick(w.d.composites(), f.target)
	default:
		if f.optional && !f.repeated && !strings.HasPrefix(typ, "google.protobuf.") {
			label = "optional "
		}
	}
	options := w.outputNullability(nullability, f.form == formComposite)
	options += when(f.renamed, fmt.Sprintf(" name: \"renamed%d\"", number))
	w.line("  %s%s f%d = %d%s;", label, typ, number, number, when(options != "", " [(graphql.field) = {"+options+" }]"))
	return number + 1
}

func (w *protoWriter) oneof(name string, number int, indexes []int) int {
	w.line("  oneof %s {", name)
	members := w.d.members(indexes)
	for i, member := range members {
		w.line("    %s %s_member%d = %d;", member, name, i, number+i)
	}
	w.line("  }")
	return number + len(members)
}

func (w *protoWriter) rpc(request, response, options string) {
	i := w.rpcs
	w.rpcs++
	w.line("message Request%d { %s }", i, request)
	responseType := "google.protobuf.Empty"
	if response != "" {
		responseType = fmt.Sprintf("Response%d", i)
		w.line("message %s { %s }", responseType, response)
	}
	fmt.Fprintf(&w.service, "  rpc Call%d(Request%d) returns (%s) { option (graphql.rpc) = { %s }; }\n", i, i, responseType, options)
}

func maxBatchSizeOption(n int) string {
	return when(n > 0, fmt.Sprintf(" max_batch_size: %d", n))
}

func (w *protoWriter) lookup(field, typeName string, m messageDecl) {
	federation := "lookup: true" + when(m.lookup.internal, " internal: true")
	if m.lookup.batch {
		w.rpc(
			fmt.Sprintf("repeated %s ids = 1 %s;", m.keyType, idOption),
			fmt.Sprintf("repeated %s items = 1;", typeName),
			fmt.Sprintf(`batch: { key_field: "ids" entity_field: "items" entity_key: "id"%s } resolvers: [{ parent: "Query" field: %q federation: { %s } }]`,
				maxBatchSizeOption(m.lookup.maxBatchSize), field, federation))
		return
	}
	w.rpc(
		fmt.Sprintf("%s id = 1 %s;", m.keyType, idOption),
		fmt.Sprintf("%s item = 1;", typeName),
		fmt.Sprintf(`resolvers: [{ parent: "Query" field: %q response_field: "item" federation: { %s } }]`, field, federation))
}

// requestFields renders request fields that become GraphQL arguments. Field number
// 1 is left for a bound field.
func (r resultDecl) requestFields() string {
	var b strings.Builder
	for i, typ := range r.arguments {
		fmt.Fprintf(&b, " %s arg%d = %d;", typ, i, i+2)
	}
	return b.String()
}

// result renders the response fields, and the resolver option that selects the
// returned field.
func (w *protoWriter) result(r resultDecl) (response, option string) {
	typ := r.scalar
	switch r.form {
	case resultEmpty:
		return "", ""
	case resultComposite:
		typ = pick(w.d.composites(), r.target)
	}
	options := w.outputNullability(r.nullability, r.form == resultComposite)
	options = when(options != "", " [(graphql.field) = {"+options+" }]")
	response = fmt.Sprintf("%s%s result = 1%s;", when(r.repeated, "repeated "), typ, options)
	return response, when(!r.whole, ` response_field: "result"`)
}

func (w *protoWriter) rootField(field string, r resultDecl) {
	response, option := w.result(r)
	w.rpc(r.requestFields(), response, fmt.Sprintf(`resolvers: [{ parent: "Query" field: %q%s }]`, field, option))
}

func (w *protoWriter) typeField(field string, f typeFieldDecl) {
	parents := append([]string(nil), externalTypes...)
	for i := range w.d.messages {
		parents = append(parents, messageName(i))
	}
	parent, parentField, keyOption := pick(parents, f.parent), "name", ""
	if slices.Contains(externalTypes, parent) {
		parentField, keyOption = "id", " "+idOption
	}
	if !f.batch {
		response, option := w.result(f.result)
		w.rpc(
			fmt.Sprintf("string key = 1%s;%s", keyOption, f.result.requestFields()),
			response,
			fmt.Sprintf(`resolvers: [{ parent: %q field: %q%s bindings: [{ request_field: "key" parent_field: %q }] }]`,
				parent, field, option, parentField))
		return
	}
	w.rpc(
		fmt.Sprintf("repeated string keys = 1%s;%s", keyOption, f.result.requestFields()),
		fmt.Sprintf("repeated %s items = 1;", messageName(f.result.target%len(w.d.messages))),
		fmt.Sprintf(`batch: { key_field: "keys" entity_field: "items" entity_key: "name"%s%s } resolvers: [{ parent: %q field: %q bindings: [{ request_field: "keys" parent_field: %q }] }]`,
			when(f.group, " group: true"), maxBatchSizeOption(f.maxBatchSize), parent, field, parentField))
}

var protoImports = []string{
	"google/protobuf/empty.proto",
	"google/protobuf/timestamp.proto",
	"google/protobuf/wrappers.proto",
	"graphql/schema.proto",
}

// compiledImports holds the descriptors of protoImports. Compiling them for
// every declaration would take most of the time of a test case.
var compiledImports = sync.OnceValues(func() (linker.Files, error) {
	compiler := protocompile.Compiler{
		Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{ImportPaths: []string{"../../proto"}}),
	}
	return compiler.Compile(context.Background(), protoImports...)
})

func compile(source string) (protoreflect.ServiceDescriptor, error) {
	imports, err := compiledImports()
	if err != nil {
		return nil, err
	}
	const path = "gen.proto"
	compiler := protocompile.Compiler{
		Resolver: protocompile.ResolverFunc(func(name string) (protocompile.SearchResult, error) {
			if name == path {
				return protocompile.SearchResult{Source: strings.NewReader(source)}, nil
			}
			if file := imports.FindFileByPath(name); file != nil {
				return protocompile.SearchResult{Desc: file}, nil
			}
			return protocompile.SearchResult{}, protoregistry.NotFound
		}),
		SourceInfoMode: protocompile.SourceInfoStandard,
	}
	files, err := compiler.Compile(context.Background(), path)
	if err != nil {
		return nil, err
	}
	return files[0].Services().Get(0), nil
}
