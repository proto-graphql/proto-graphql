package proptest

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

// reference executes a query by following the GraphQL execution rules
// literally. It resolves every selected field of every object, even below a
// position that is already known to be null, and records the calls and the null
// positions so that schedule can tell which calls the runtime has to make.
type reference struct {
	doc     *ir.Subgraph
	backend *backend
	objects map[string]*ir.Object
	calls   []call
	// nulled includes the null positions below another null position, which the
	// result of execute leaves out.
	nulled []nullPosition
	seen   observations
}

// observations counts the queries that exercise a feature.
type observations map[string]int

func newReference(doc *ir.Subgraph, backend *backend) *reference {
	x := &reference{doc: doc, backend: backend, objects: map[string]*ir.Object{}, seen: observations{}}
	for _, o := range doc.Objects {
		x.objects[o.Name] = o
	}
	return x
}

type (
	// orderedObject keeps the fields of a response object in response order.
	orderedObject []objectMember

	objectMember struct {
		key   string
		value any
	}
)

// failure is a reason why a field has no value. Its path is a list of response
// keys and list indexes joined with "/".
type failure struct {
	path string
	// code and message are empty for errors that do not come from an RPC.
	code    string // extensions.code
	message string
	at      site
}

// same reports whether f and other describe the same error.
func (f failure) same(other failure) bool {
	return f.path == other.path && f.code == other.code && f.message == other.message
}

func (f failure) String() string {
	if f.code == "" {
		return f.path
	}
	return fmt.Sprintf("%s: %s: %s", f.path, f.code, f.message)
}

// nullPosition is a position that became null because of failures at or below
// it.
type nullPosition struct {
	path   string
	causes []failure
}

func (n nullPosition) String() string {
	return fmt.Sprintf("%q nulled by %v", n.path, n.causes)
}

// outcome is the result of resolving one position. When causes is not empty,
// the position has no value and its parent must become null as well.
type outcome struct {
	value  any
	nulls  []nullPosition
	causes []failure
}

// objectValue is an object to resolve: a proto message, or the key of a type
// that another subgraph owns.
type objectValue struct {
	typeName string
	message  protoreflect.Message
	key      any
}

// leaf is a completed scalar or enum value.
type leaf struct{ value any }

func (x *reference) execute(root []*selection) (any, []nullPosition) {
	out := x.object(objectValue{typeName: "Query"}, root, "", "")
	if len(out.causes) > 0 {
		out = x.absorb(true, "", out.causes)
	}
	return out.value, out.nulls
}

// collect merges the selections that apply to typeName, in response order.
func collect(nodes []*selection, typeName string) []*selection {
	var out []*selection
	index := map[string]int{}
	add := func(s *selection) {
		if i, ok := index[s.key]; ok {
			merged := *out[i]
			merged.sub = append(append([]*selection(nil), merged.sub...), s.sub...)
			out[i] = &merged
			return
		}
		index[s.key] = len(out)
		out = append(out, s)
	}
	for _, s := range nodes {
		switch {
		case s.excluded:
		case s.field != "":
			add(s)
		case s.on == "" || s.on == typeName:
			for _, nested := range collect(s.sub, typeName) {
				add(nested)
			}
		}
	}
	return out
}

func (x *reference) object(o objectValue, nodes []*selection, path, level string) outcome {
	var out outcome
	fields := orderedObject{}
	for _, s := range collect(nodes, o.typeName) {
		field := x.field(o, s, newSite(o, s, path, level))
		fields = append(fields, objectMember{key: s.key, value: field.value})
		out.nulls = append(out.nulls, field.nulls...)
		out.causes = append(out.causes, field.causes...)
	}
	if len(out.causes) > 0 {
		return outcome{causes: out.causes}
	}
	out.value = fields
	return out
}

func (x *reference) field(o objectValue, s *selection, at site) outcome {
	if s.field == "__typename" {
		return outcome{value: o.typeName}
	}
	if s.field == "_entities" {
		at.rpc = true
		return x.entities(s, at)
	}
	fields := x.doc.Query
	if o.typeName != "Query" {
		fields = x.objects[o.typeName].Fields
	}
	f := findField(fields, s.field)
	at.rpc = x.mayCall(f)
	value, err := x.resolve(o, f, s, at)
	if err != nil {
		return x.absorb(f.Type.Nullable, at.path, []failure{at.failure(err)})
	}
	return x.complete(value, f.Type, s, at)
}

func (x *reference) mayCall(f *ir.Field) bool {
	if f.Source.Reference != nil {
		return x.objects[f.Type.Name].EntityResolver != nil
	}
	return f.Source.RPC != nil
}

func findField(fields []*ir.Field, name string) *ir.Field {
	for _, f := range fields {
		if f.Name == name {
			return f
		}
	}
	panic("unknown field " + name)
}

// absorb turns failures into a null at path when the position is nullable, and
// passes them to the parent otherwise.
func (x *reference) absorb(nullable bool, path string, causes []failure) outcome {
	if !nullable {
		return outcome{causes: causes}
	}
	n := nullPosition{path: path, causes: causes}
	x.nulled = append(x.nulled, n)
	return outcome{nulls: []nullPosition{n}}
}

func (x *reference) complete(value any, typ ir.TypeRef, s *selection, at site) outcome {
	if value == nil {
		if typ.Nullable {
			return outcome{}
		}
		return outcome{causes: []failure{at.failure(&fieldError{})}}
	}
	if typ.List {
		element := typ
		element.List, element.Nullable = false, false
		return x.completeList(value.([]any), element, typ.Nullable, s, at)
	}
	switch v := value.(type) {
	case *fieldError:
		return x.absorb(typ.Nullable, at.path, []failure{at.failure(v)})
	case leaf:
		return outcome{value: v.value}
	case objectValue:
		x.seen[string(typ.Kind)+" value"]++
		out := x.object(v, s.sub, at.path, at.below)
		if len(out.causes) > 0 {
			return x.absorb(typ.Nullable, at.path, out.causes)
		}
		return out
	default:
		panic(fmt.Sprintf("unexpected value %T", value))
	}
}

func (x *reference) completeList(items []any, element ir.TypeRef, nullable bool, s *selection, at site) outcome {
	var out outcome
	values := []any{}
	for i, item := range items {
		o := x.complete(item, element, s, at.element(i))
		values = append(values, o.value)
		out.nulls = append(out.nulls, o.nulls...)
		out.causes = append(out.causes, o.causes...)
	}
	if len(out.causes) > 0 {
		x.seen["null list"]++
		return x.absorb(nullable, at.path, out.causes)
	}
	out.value = values
	return out
}

func (x *reference) entities(s *selection, at site) outcome {
	items := make([]any, len(s.reps))
	for i, r := range s.reps {
		items[i] = x.entity(r, at)
	}
	element := ir.TypeRef{Name: "_Entity", Kind: ir.KindUnion, Nullable: true}
	return x.completeList(items, element, false, s, at)
}

func (x *reference) entity(r representation, at site) any {
	o := x.objects[r.typeName]
	if o == nil || !o.Resolvable || r.key == nil {
		x.seen["malformed representation"]++
		return &fieldError{}
	}
	if o.EntityResolver == nil {
		x.seen["entity of another subgraph"]++
		return objectValue{typeName: o.Name, key: fmt.Sprint(r.key)}
	}
	value, err := x.lookup(o, r.key, at, at.below+" "+o.Name)
	if err != nil {
		return err
	}
	return value
}

// fieldError is an error that belongs to a single position.
type fieldError struct{ code, message string }

func (a *answer) fieldError() *fieldError {
	return &fieldError{code: strings.ToUpper(a.code.String()), message: a.message}
}

func (x *reference) resolve(o objectValue, f *ir.Field, s *selection, at site) (any, *fieldError) {
	switch source := f.Source; {
	case source.ProtoField != nil:
		return x.read(o.message, source.ProtoField.Number, f.Type), nil
	case source.Oneof != nil:
		oneof := o.message.Descriptor().Oneofs().ByName(protoreflect.Name(source.Oneof.Name))
		return x.member(o.message, oneof, f.Type.Name), nil
	case source.Key != nil:
		return leaf{o.key}, nil
	case source.Noop != nil:
		return leaf{true}, nil
	case source.Reference != nil:
		return x.reference(o.message, source.Reference.Number, f.Type.Name, at)
	case source.RPC != nil && f.Lookup:
		group := at.path
		if source.RPC.Batch != nil {
			group = "Query." + f.Name
		}
		return x.lookup(x.objects[f.Type.Name], s.args[0].value, at, group)
	case source.RPC != nil:
		return x.call(o, f, s, at)
	default:
		panic("field " + f.Name + " has no source")
	}
}

// reference resolves the entities whose keys are stored in a proto field. A
// zero key means that there is no entity to refer to.
func (x *reference) reference(m protoreflect.Message, number int32, typeName string, at site) (any, *fieldError) {
	fd := m.Descriptor().Fields().ByNumber(protoreflect.FieldNumber(number))
	target := x.objects[typeName]
	resolve := func(v protoreflect.Value) (any, *fieldError) {
		key := fmt.Sprint(v.Interface())
		if key == "" || key == "0" {
			return nil, nil
		}
		if target.EntityResolver == nil {
			x.seen["reference to another subgraph"]++
			return objectValue{typeName: typeName, key: key}, nil
		}
		x.seen["reference to an entity"]++
		return x.lookup(target, key, at, at.below)
	}
	if !fd.IsList() {
		return resolve(m.Get(fd))
	}
	items := []any{}
	var failed *fieldError
	for i := range m.Get(fd).List().Len() {
		item, err := resolve(m.Get(fd).List().Get(i))
		switch {
		case err == nil:
			items = append(items, item)
		case err.code == "":
			items = append(items, err)
		case failed == nil:
			// An RPC error belongs to the whole field because one call may
			// resolve several elements.
			failed = err
		}
	}
	if failed != nil {
		return nil, failed
	}
	return items, nil
}

func (x *reference) lookup(o *ir.Object, key any, at site, group string) (any, *fieldError) {
	resolver := o.EntityResolver
	md := x.backend.method(resolver.Procedure)
	request := dynamicpb.NewMessage(md.Input())
	number := resolver.KeyField
	if resolver.Batch != nil {
		number = resolver.Batch.KeyField
	}
	fd := md.Input().Fields().ByNumber(protoreflect.FieldNumber(number))
	v, ok := inputValue(fd, key)
	if !ok {
		x.seen["invalid key"]++
		return nil, &fieldError{}
	}
	if resolver.Batch != nil {
		x.seen["batch lookup"]++
		request.Mutable(fd).List().Append(v)
		return x.batch(resolver.Procedure, request, resolver.Batch, o.Name, at, group)
	}
	x.seen["get lookup"]++
	request.Set(fd, v)
	x.record(at, resolver.Procedure, request, group)
	a := x.backend.unary(resolver.Procedure, request)
	if a.code == connect.CodeNotFound {
		return nil, nil
	}
	if a.code != 0 {
		return nil, a.fieldError()
	}
	return x.read(a.response, resolver.ResponseField, ir.TypeRef{Name: o.Name, Kind: ir.KindObject}), nil
}

func (x *reference) record(at site, procedure string, request protoreflect.Message, group string) {
	x.calls = append(x.calls, call{at: at, procedure: procedure, request: callKey(procedure, request), group: group})
}

func (x *reference) batch(procedure string, request protoreflect.Message, batch *ir.Batch, typeName string, at site, group string) (any, *fieldError) {
	x.record(at, procedure, request, group)
	a := x.backend.batchKey(procedure, request)
	if a.code != 0 {
		return nil, a.fieldError()
	}
	items := []any{}
	for _, entity := range a.entities {
		items = append(items, objectValue{typeName: typeName, message: entity})
	}
	switch {
	case batch.Group:
		return items, nil
	case len(items) == 0:
		return nil, nil
	case len(items) == 1:
		return items[0], nil
	default:
		x.seen["duplicate entity"]++
		return nil, &fieldError{}
	}
}

// call resolves a field backed by an RPC that is not a lookup.
func (x *reference) call(o objectValue, f *ir.Field, s *selection, at site) (any, *fieldError) {
	rpc := f.Source.RPC
	md := x.backend.method(rpc.Procedure)
	request := dynamicpb.NewMessage(md.Input())
	for _, a := range s.args {
		if a.value == nil {
			continue
		}
		fd := md.Input().Fields().ByNumber(protoreflect.FieldNumber(findArgument(f, a.name).RequestField))
		v, ok := inputValue(fd, a.value)
		if !ok {
			return nil, &fieldError{}
		}
		request.Set(fd, v)
	}
	for _, b := range rpc.Bindings {
		fd := md.Input().Fields().ByNumber(protoreflect.FieldNumber(b.RequestField))
		v, ok := x.parentValue(o, b.ParentField)
		switch {
		case ok && fd.IsList():
			request.Mutable(fd).List().Append(v)
		case ok:
			request.Set(fd, v)
		case rpc.Batch != nil:
			// A parent without a key is left out of the batch call.
			x.seen["batch parent without key"]++
			if rpc.Batch.Group {
				return []any{}, nil
			}
			return nil, nil
		}
	}
	if rpc.Batch != nil {
		x.seen["batch field"]++
		return x.batch(rpc.Procedure, request, rpc.Batch, f.Type.Name, at, at.below)
	}
	x.seen["single field"]++
	x.record(at, rpc.Procedure, request, at.path)
	a := x.backend.unary(rpc.Procedure, request)
	if a.code != 0 {
		return nil, a.fieldError()
	}
	switch {
	case rpc.ReturnsTrue:
		return leaf{true}, nil
	case rpc.ResponseField == 0:
		return objectValue{typeName: f.Type.Name, message: a.response}, nil
	default:
		return x.read(a.response, rpc.ResponseField, f.Type), nil
	}
}

func findArgument(f *ir.Field, name string) *ir.Argument {
	for _, a := range f.Args {
		if a.Name == name {
			return a
		}
	}
	panic("unknown argument " + name)
}

// parentValue returns the value that a binding takes from the parent object.
func (x *reference) parentValue(o objectValue, field string) (protoreflect.Value, bool) {
	f := findField(x.objects[o.typeName].Fields, field)
	if f.Source.Key != nil {
		return protoreflect.ValueOf(o.key), true
	}
	fd := o.message.Descriptor().Fields().ByNumber(protoreflect.FieldNumber(f.Source.ProtoField.Number))
	if fd.HasPresence() && !o.message.Has(fd) {
		return protoreflect.Value{}, false
	}
	return o.message.Get(fd), true
}

// inputValue converts a GraphQL input value to the type of a request field. It
// reports false when the field cannot hold the value.
func inputValue(fd protoreflect.FieldDescriptor, v any) (protoreflect.Value, bool) {
	text := fmt.Sprint(v)
	switch fd.Kind() {
	case protoreflect.StringKind:
		return protoreflect.ValueOf(text), true
	case protoreflect.BoolKind:
		return protoreflect.ValueOf(v), true
	case protoreflect.Int32Kind:
		n, err := strconv.ParseInt(text, 10, 32)
		return protoreflect.ValueOf(int32(n)), err == nil
	case protoreflect.Int64Kind:
		n, err := strconv.ParseInt(text, 10, 64)
		return protoreflect.ValueOf(n), err == nil
	case protoreflect.Uint32Kind:
		n, err := strconv.ParseUint(text, 10, 32)
		return protoreflect.ValueOf(uint32(n)), err == nil
	default:
		panic(fmt.Sprintf("unsupported request field kind %s", fd.Kind()))
	}
}

// read returns the value of a proto field: nil when it is unset, a slice for a
// repeated field, and a *fieldError for a value that has no GraphQL
// representation.
func (x *reference) read(m protoreflect.Message, number int32, typ ir.TypeRef) any {
	fd := m.Descriptor().Fields().ByNumber(protoreflect.FieldNumber(number))
	if fd.IsList() {
		items := []any{}
		for i := range m.Get(fd).List().Len() {
			items = append(items, x.value(fd, m.Get(fd).List().Get(i), typ))
		}
		return items
	}
	if fd.HasPresence() && !m.Has(fd) {
		return nil
	}
	return x.value(fd, m.Get(fd), typ)
}

func (x *reference) value(fd protoreflect.FieldDescriptor, v protoreflect.Value, typ ir.TypeRef) any {
	switch typ.Kind {
	case ir.KindObject:
		return objectValue{typeName: typ.Name, message: v.Message()}
	case ir.KindUnion:
		return x.member(v.Message(), v.Message().Descriptor().Oneofs().Get(0), typ.Name)
	case ir.KindEnum:
		x.seen["enum"]++
		return x.enum(typ.Name, int32(v.Enum()))
	default:
		out := scalar(fd, v, typ.Name)
		if _, ok := out.(*fieldError); ok {
			x.seen["unrepresentable scalar"]++
		}
		return out
	}
}

func (x *reference) member(m protoreflect.Message, oneof protoreflect.OneofDescriptor, unionName string) any {
	fd := m.WhichOneof(oneof)
	if fd == nil {
		return nil
	}
	for _, u := range x.doc.Unions {
		if u.Name != unionName {
			continue
		}
		for _, member := range u.Members {
			if member.Number == int32(fd.Number()) {
				return objectValue{typeName: member.Type, message: m.Get(fd).Message()}
			}
		}
	}
	panic("unknown union member " + string(fd.FullName()))
}

func (x *reference) enum(name string, number int32) any {
	for _, e := range x.doc.Enums {
		if e.Name != name {
			continue
		}
		if e.Unspecified != nil && *e.Unspecified == number {
			x.seen["unspecified enum value"]++
			return nil
		}
		for _, v := range e.Values {
			if v.Number == number {
				return leaf{v.Name}
			}
		}
	}
	return &fieldError{}
}

func scalar(fd protoreflect.FieldDescriptor, v protoreflect.Value, name string) any {
	if md := fd.Message(); md != nil {
		if md.FullName() == "google.protobuf.Timestamp" {
			seconds := v.Message().Get(md.Fields().ByName("seconds")).Int()
			nanos := v.Message().Get(md.Fields().ByName("nanos")).Int()
			if seconds < -62135596800 || seconds > 253402300799 || nanos < 0 || nanos > 999999999 {
				return &fieldError{}
			}
			return leaf{time.Unix(seconds, nanos).UTC().Format(time.RFC3339Nano)}
		}
		wrapped := md.Fields().ByName("value")
		return scalar(wrapped, v.Message().Get(wrapped), name)
	}
	switch name {
	case "Int":
		if n, ok := v.Interface().(uint32); ok && n > math.MaxInt32 {
			return &fieldError{}
		}
		return leaf{json.Number(v.String())}
	case "Float":
		if math.IsNaN(v.Float()) || math.IsInf(v.Float(), 0) {
			return &fieldError{}
		}
		bits := 64
		if fd.Kind() == protoreflect.FloatKind {
			bits = 32
		}
		return leaf{json.Number(strconv.FormatFloat(v.Float(), 'g', -1, bits))}
	case "Byte":
		return leaf{base64.StdEncoding.EncodeToString(v.Bytes())}
	case "Int64", "ID":
		return leaf{v.String()}
	case "String", "Boolean":
		return leaf{v.Interface()}
	default:
		panic("unsupported scalar " + name)
	}
}
