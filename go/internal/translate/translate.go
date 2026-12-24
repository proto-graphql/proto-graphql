// Package translate converts protobuf messages, enums, and oneofs into GraphQL
// types in the subgraph IR.
package translate

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

var defaultScalarMapping = map[string]string{
	"int32":                         "Int",
	"int64":                         "Int64",
	"uint32":                        "Int",
	"uint64":                        "Int64",
	"sint32":                        "Int",
	"sint64":                        "Int64",
	"fixed32":                       "Int",
	"fixed64":                       "Int64",
	"sfixed32":                      "Int",
	"sfixed64":                      "Int64",
	"float":                         "Float",
	"double":                        "Float",
	"string":                        "String",
	"bool":                          "Boolean",
	"bytes":                         "Byte",
	"google.protobuf.Int32Value":    "Int",
	"google.protobuf.Int64Value":    "Int64",
	"google.protobuf.UInt32Value":   "Int",
	"google.protobuf.UInt64Value":   "Int64",
	"google.protobuf.SInt32Value":   "Int",
	"google.protobuf.SInt64Value":   "Int64",
	"google.protobuf.Fixed32Value":  "Int",
	"google.protobuf.Fixed64Value":  "Int64",
	"google.protobuf.SFixed32Value": "Int",
	"google.protobuf.SFixed64Value": "Int64",
	"google.protobuf.FloatValue":    "Float",
	"google.protobuf.DoubleValue":   "Float",
	"google.protobuf.StringValue":   "String",
	"google.protobuf.BoolValue":     "Boolean",
	"google.protobuf.BytesValue":    "Byte",
	"google.protobuf.Timestamp":     "DateTime",
}

// Types translates the given root messages and everything reachable from them.
// outputs are translated as object types, inputs as input types.
func Types(outputs, inputs []protoreflect.MessageDescriptor, opts Options) (*ir.Subgraph, error) {
	scalars := make(map[string]string, len(defaultScalarMapping)+len(opts.Scalars))
	for k, v := range defaultScalarMapping {
		scalars[k] = v
	}
	for k, v := range opts.Scalars {
		scalars[k] = v
	}
	t := &translator{
		scalars:      scalars,
		objects:      map[string]*ir.Object{},
		inputs:       map[string]*ir.Input{},
		enums:        map[string]*ir.Enum{},
		unions:       map[string]*ir.Union{},
		doneObjects:  map[string]bool{},
		doneInputs:   map[string]bool{},
		doneEnums:    map[string]bool{},
		doneUnions:   map[string]bool{},
		usedScalars:  map[string]bool{},
		owners:       map[string][]typeOwner{},
		checkedFiles: map[string]bool{},
		errSeen:      map[string]bool{},
	}
	for _, md := range outputs {
		t.addObjectMessage(md)
	}
	for _, md := range inputs {
		t.addInputMessage(md)
	}
	t.addCollisionErrors()
	if err := t.err(); err != nil {
		return nil, err
	}

	s := &ir.Subgraph{Version: ir.Version}
	for _, o := range sortedByName(t.objects, func(o *ir.Object) string { return o.Name }) {
		s.Objects = append(s.Objects, o)
	}
	for _, in := range sortedByName(t.inputs, func(in *ir.Input) string { return in.Name }) {
		s.Inputs = append(s.Inputs, in)
	}
	for _, e := range sortedByName(t.enums, func(e *ir.Enum) string { return e.Name }) {
		s.Enums = append(s.Enums, e)
	}
	for _, u := range sortedByName(t.unions, func(u *ir.Union) string { return u.Name }) {
		s.Unions = append(s.Unions, u)
	}
	for name := range t.usedScalars {
		s.Scalars = append(s.Scalars, name)
	}
	sort.Strings(s.Scalars)
	return s, nil
}

type typeOwner struct {
	identity  string
	protoName string
}

type translationError struct {
	key string
	msg string
}

type translator struct {
	scalars      map[string]string
	objects      map[string]*ir.Object
	inputs       map[string]*ir.Input
	enums        map[string]*ir.Enum
	unions       map[string]*ir.Union
	doneObjects  map[string]bool
	doneInputs   map[string]bool
	doneEnums    map[string]bool
	doneUnions   map[string]bool
	usedScalars  map[string]bool
	owners       map[string][]typeOwner
	checkedFiles map[string]bool
	errors       []translationError
	errSeen      map[string]bool
}

func sortedByName[T any](m map[string]T, name func(T) string) []T {
	out := make([]T, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		return name(out[i]) < name(out[j])
	})
	return out
}

func (t *translator) addError(key, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	seenKey := key + "\x00" + msg
	if t.errSeen[seenKey] {
		return
	}
	t.errSeen[seenKey] = true
	t.errors = append(t.errors, translationError{key: key, msg: msg})
}

func (t *translator) err() error {
	if len(t.errors) == 0 {
		return nil
	}
	sort.SliceStable(t.errors, func(i, j int) bool {
		if t.errors[i].key != t.errors[j].key {
			return t.errors[i].key < t.errors[j].key
		}
		return t.errors[i].msg < t.errors[j].msg
	})
	errs := make([]error, len(t.errors))
	for i, e := range t.errors {
		errs[i] = errors.New(e.msg)
	}
	return errors.Join(errs...)
}

func (t *translator) registerType(name, kind, identity, protoName string) {
	id := kind + ":" + identity
	for _, owner := range t.owners[name] {
		if owner.identity == id {
			return
		}
	}
	t.owners[name] = append(t.owners[name], typeOwner{identity: id, protoName: protoName})
}

func (t *translator) addCollisionErrors() {
	names := make([]string, 0, len(t.owners))
	for name := range t.owners {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		owners := t.owners[name]
		if len(owners) < 2 {
			continue
		}
		protoNames := make([]string, 0, len(owners))
		for _, o := range owners {
			protoNames = append(protoNames, o.protoName)
		}
		sort.Strings(protoNames)
		protoNames = uniqueStrings(protoNames)
		t.addError(protoNames[0],
			"GraphQL type name %q is used by multiple proto types: %s; set (graphql.object_type).name or (graphql.enum_type).name, or rename the proto type, to make them unique",
			name, strings.Join(protoNames, ", "))
	}
}

func uniqueStrings(in []string) []string {
	out := in[:0]
	for i, s := range in {
		if i == 0 || s != in[i-1] {
			out = append(out, s)
		}
	}
	return out
}

func (t *translator) useScalar(name string) {
	switch name {
	case "", "Int", "Float", "String", "Boolean", "ID":
		return
	}
	t.usedScalars[name] = true
}

func (t *translator) checkFile(f protoreflect.FileDescriptor) {
	path := f.Path()
	if t.checkedFiles[path] {
		return
	}
	t.checkedFiles[path] = true
	options := schemaOptionsOf(f)
	if options.GetRequestsAsInputs() {
		t.addError(path, "%s: (graphql.schema).requests_as_inputs is not supported; remove the option or translate the request type explicitly", path)
	}
	if options.GetResponsesAsPayloads() {
		t.addError(path, "%s: (graphql.schema).responses_as_payloads is not supported; remove the option or translate the response type explicitly", path)
	}
}

func (t *translator) addInterfaceError(m protoreflect.MessageDescriptor) {
	full := string(m.FullName())
	t.addError(full, "%s: (graphql.object_type).interface is not supported; use an object type or remove the option", full)
}

func (t *translator) addObjectMessage(m protoreflect.MessageDescriptor) {
	full := string(m.FullName())
	if isIgnoredType(m) || t.doneObjects[full] {
		return
	}
	t.doneObjects[full] = true
	t.checkFile(m.ParentFile())
	options := objectTypeOptionsOf(m)
	if options.GetInterface() {
		t.addInterfaceError(m)
		return
	}
	if options.GetSquashUnion() {
		t.addSquashedUnion(m)
		return
	}
	name := gqlTypeName(m)
	t.registerType(name, "object", full, full)

	obj := &ir.Object{
		Name:        name,
		Description: description(m),
		Message:     full,
	}
	var fields []*ir.Field
	for i := 0; i < m.Fields().Len(); i++ {
		fd := m.Fields().Get(i)
		if o := fd.ContainingOneof(); o != nil && !o.IsSynthetic() {
			continue
		}
		if isInputOnlyField(fd) || isIgnoredField(fd) {
			continue
		}
		if fd.IsMap() {
			t.addError(string(fd.FullName()), "%s: map fields are not supported; replace the map with a repeated message field", fd.FullName())
			continue
		}
		field, ok := t.objectField(fd)
		if !ok {
			continue
		}
		fields = append(fields, field)
	}
	for i := 0; i < m.Oneofs().Len(); i++ {
		od := m.Oneofs().Get(i)
		if od.IsSynthetic() {
			continue
		}
		if isInputOnlyField(od) || isIgnoredField(od) {
			continue
		}
		unionName := t.addOneofUnion(od)
		fields = append(fields, &ir.Field{
			Name:              camelCase(string(od.Name())),
			Description:       description(od),
			DeprecationReason: deprecationReason(od),
			Type: ir.TypeRef{
				Name:     unionName,
				Kind:     ir.KindUnion,
				Nullable: !isRequiredField(od, outputNullability),
			},
			Source: ir.FieldSource{Oneof: &ir.OneofSource{Name: string(od.Name())}},
		})
	}
	if len(fields) == 0 {
		fields = append(fields, &ir.Field{
			Name:        "_",
			Description: "noop field",
			Type:        ir.TypeRef{Name: "Boolean", Kind: ir.KindScalar, Nullable: true},
			Source:      ir.FieldSource{Noop: &ir.NoopSource{}},
		})
	}
	obj.Fields = fields
	t.objects[full] = obj
}

func (t *translator) objectField(fd protoreflect.FieldDescriptor) (*ir.Field, bool) {
	name, kind, ok := t.resolveObjectFieldType(fd)
	if !ok {
		return nil, false
	}
	return &ir.Field{
		Name:              fieldName(fd),
		Description:       description(fd),
		DeprecationReason: deprecationReason(fd),
		Type: ir.TypeRef{
			Name:     name,
			Kind:     kind,
			List:     fd.IsList(),
			Nullable: !isRequiredField(fd, outputNullability),
		},
		Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: int32(fd.Number())}},
	}, true
}

func (t *translator) resolveObjectFieldType(fd protoreflect.FieldDescriptor) (string, ir.TypeKind, bool) {
	if fieldOptionsOf(fd).GetId() {
		t.useScalar("ID")
		return "ID", ir.KindScalar, true
	}
	switch fd.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		md := fd.Message()
		if scalar, ok := t.scalars[string(md.FullName())]; ok {
			t.useScalar(scalar)
			return scalar, ir.KindScalar, true
		}
		if isIgnoredType(md) {
			return "", "", false
		}
		options := objectTypeOptionsOf(md)
		if options.GetInterface() {
			t.addInterfaceError(md)
			return "", "", false
		}
		if options.GetSquashUnion() {
			return t.addSquashedUnion(md), ir.KindUnion, true
		}
		t.addObjectMessage(md)
		return gqlTypeName(md), ir.KindObject, true
	case protoreflect.EnumKind:
		ed := fd.Enum()
		if isIgnoredType(ed) {
			return "", "", false
		}
		name := t.addEnum(ed)
		if name == "" {
			return "", "", false
		}
		return name, ir.KindEnum, true
	default:
		scalar, ok := t.scalars[protoScalarName(fd.Kind())]
		if !ok {
			return "", "", false
		}
		t.useScalar(scalar)
		return scalar, ir.KindScalar, true
	}
}

func (t *translator) addOneofUnion(od protoreflect.OneofDescriptor) string {
	parent := od.Parent().(protoreflect.MessageDescriptor)
	fullName := string(parent.FullName()) + "." + string(od.Name())
	key := "oneof:" + fullName
	name := unionTypeName(od)
	if t.doneUnions[key] {
		if u := t.unions[key]; u != nil {
			return u.Name
		}
		return name
	}
	t.doneUnions[key] = true
	t.checkFile(parent.ParentFile())
	t.registerType(name, "union", fullName, fullName)
	u := &ir.Union{
		Name:        name,
		Description: description(od),
		Message:     string(parent.FullName()),
		Oneof:       string(od.Name()),
		Members:     t.oneofMembers(od),
	}
	t.unions[key] = u
	return name
}

func (t *translator) addSquashedUnion(m protoreflect.MessageDescriptor) string {
	full := string(m.FullName())
	key := "squash:" + full
	name := squashUnionTypeName(m)
	if t.doneUnions[key] {
		if u := t.unions[key]; u != nil {
			return u.Name
		}
		return name
	}
	t.doneUnions[key] = true
	t.checkFile(m.ParentFile())
	t.registerType(name, "union", full, full)
	u := &ir.Union{
		Name:        name,
		Description: description(m),
		Message:     full,
	}
	if m.Oneofs().Len() == 0 {
		t.addError(full, "%s: squash_union message must declare a oneof; add a oneof or remove squash_union", full)
		t.unions[key] = u
		return name
	}
	od := m.Oneofs().Get(0)
	u.Oneof = string(od.Name())
	u.Members = t.oneofMembers(od)
	t.unions[key] = u
	return name
}

func (t *translator) oneofMembers(od protoreflect.OneofDescriptor) []*ir.UnionMember {
	var members []*ir.UnionMember
	for i := 0; i < od.Fields().Len(); i++ {
		fd := od.Fields().Get(i)
		if isIgnoredField(fd) || isInputOnlyField(fd) {
			continue
		}
		fieldFull := string(fd.FullName())
		if fd.IsMap() {
			t.addError(fieldFull, "%s: map fields are not supported; replace the map with a repeated message field", fieldFull)
			continue
		}
		if fieldOptionsOf(fd).GetId() {
			t.addError(fieldFull, "%s: oneof member must be a message type that becomes a GraphQL object type; (graphql.field).id maps the field to a scalar", fieldFull)
			continue
		}
		if fd.Kind() != protoreflect.MessageKind && fd.Kind() != protoreflect.GroupKind {
			t.addError(fieldFull, "%s: oneof member must be a message type that becomes a GraphQL object type; move scalar or enum members out of the oneof", fieldFull)
			continue
		}
		md := fd.Message()
		if scalar, ok := t.scalars[string(md.FullName())]; ok {
			t.addError(fieldFull, "%s: oneof member %s is mapped to scalar %s; oneof members must be message types that become GraphQL object types", fieldFull, md.FullName(), scalar)
			continue
		}
		if isIgnoredType(md) {
			continue
		}
		options := objectTypeOptionsOf(md)
		if options.GetInterface() {
			t.addInterfaceError(md)
			continue
		}
		if options.GetSquashUnion() {
			t.addError(fieldFull, "%s: oneof member %s is a squash_union message; oneof members must be message types that become GraphQL object types", fieldFull, md.FullName())
			continue
		}
		t.addObjectMessage(md)
		members = append(members, &ir.UnionMember{
			Type:   gqlTypeName(md),
			Number: int32(fd.Number()),
		})
	}
	return members
}

func (t *translator) addInputMessage(m protoreflect.MessageDescriptor) {
	full := string(m.FullName())
	if isIgnoredInputType(m) || t.doneInputs[full] {
		return
	}
	t.doneInputs[full] = true
	t.checkFile(m.ParentFile())
	if objectTypeOptionsOf(m).GetInterface() {
		t.addInterfaceError(m)
		return
	}
	name := inputTypeName(m)
	t.registerType(name, "input", full, full)

	in := &ir.Input{
		Name:        name,
		Description: description(m),
		Message:     full,
	}
	var fields []*ir.InputField
	for i := 0; i < m.Fields().Len(); i++ {
		fd := m.Fields().Get(i)
		if isOutputOnlyField(fd) || isIgnoredField(fd) {
			continue
		}
		if fd.IsMap() {
			t.addError(string(fd.FullName()), "%s: map fields are not supported; replace the map with a repeated message field", fd.FullName())
			continue
		}
		field, ok := t.inputField(fd)
		if !ok {
			continue
		}
		fields = append(fields, field)
	}
	if len(fields) == 0 {
		fields = append(fields, &ir.InputField{
			Name:        "_",
			Description: "noop field",
			Type:        ir.TypeRef{Name: "Boolean", Kind: ir.KindScalar, Nullable: true},
			Number:      0,
		})
	}
	in.Fields = fields
	t.inputs[full] = in
}

func (t *translator) inputField(fd protoreflect.FieldDescriptor) (*ir.InputField, bool) {
	name, kind, ok := t.resolveInputFieldType(fd)
	if !ok {
		return nil, false
	}
	reason := deprecationReason(fd)
	nullable := reason != "" || !isRequiredField(fd, inputNullability)
	return &ir.InputField{
		Name:              fieldName(fd),
		Description:       description(fd),
		DeprecationReason: reason,
		Type: ir.TypeRef{
			Name:     name,
			Kind:     kind,
			List:     fd.IsList(),
			Nullable: nullable,
		},
		Number: int32(fd.Number()),
	}, true
}

func (t *translator) resolveInputFieldType(fd protoreflect.FieldDescriptor) (string, ir.TypeKind, bool) {
	if fieldOptionsOf(fd).GetId() {
		t.useScalar("ID")
		return "ID", ir.KindScalar, true
	}
	switch fd.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		md := fd.Message()
		if scalar, ok := t.scalars[string(md.FullName())]; ok {
			t.useScalar(scalar)
			return scalar, ir.KindScalar, true
		}
		if isIgnoredInputType(md) {
			return "", "", false
		}
		if objectTypeOptionsOf(md).GetInterface() {
			t.addInterfaceError(md)
			return "", "", false
		}
		t.addInputMessage(md)
		return inputTypeName(md), ir.KindInput, true
	case protoreflect.EnumKind:
		ed := fd.Enum()
		if isIgnoredType(ed) {
			return "", "", false
		}
		name := t.addEnum(ed)
		if name == "" {
			return "", "", false
		}
		return name, ir.KindEnum, true
	default:
		scalar, ok := t.scalars[protoScalarName(fd.Kind())]
		if !ok {
			return "", "", false
		}
		t.useScalar(scalar)
		return scalar, ir.KindScalar, true
	}
}

func (t *translator) addEnum(ed protoreflect.EnumDescriptor) string {
	full := string(ed.FullName())
	if isIgnoredType(ed) {
		return ""
	}
	name := gqlTypeName(ed)
	if t.doneEnums[full] {
		if e := t.enums[full]; e != nil {
			return e.Name
		}
		return name
	}
	t.doneEnums[full] = true
	t.checkFile(ed.ParentFile())
	t.registerType(name, "enum", full, full)

	e := &ir.Enum{
		Name:        name,
		Description: description(ed),
		Enum:        full,
	}
	prefix := constantCase(string(ed.Name())) + "_"
	unspecifiedName := constantCase(string(ed.Name())) + "_UNSPECIFIED"
	for i := 0; i < ed.Values().Len(); i++ {
		vd := ed.Values().Get(i)
		ignored := isIgnoredField(vd)
		unspecified := vd.Number() == 0 && string(vd.Name()) == unspecifiedName
		if ignored {
			e.Ignored = append(e.Ignored, int32(vd.Number()))
		}
		if unspecified {
			number := int32(vd.Number())
			e.Unspecified = &number
		}
		if ignored || unspecified {
			continue
		}
		e.Values = append(e.Values, &ir.EnumValue{
			Name:              strings.TrimPrefix(string(vd.Name()), prefix),
			Number:            int32(vd.Number()),
			Description:       description(vd),
			DeprecationReason: deprecationReason(vd),
		})
	}
	if len(e.Values) == 0 {
		t.addError(full, "%s: enum has no values exposed in GraphQL; keep at least one value other than %s and ignored values", full, unspecifiedName)
	}
	t.enums[full] = e
	return name
}

func fieldName(fd protoreflect.FieldDescriptor) string {
	if name := fieldOptionsOf(fd).GetName(); name != "" {
		return name
	}
	if name := fd.JSONName(); name != "" {
		return name
	}
	return camelCase(string(fd.Name()))
}

func protoScalarName(kind protoreflect.Kind) string {
	switch kind {
	case protoreflect.BoolKind:
		return "bool"
	case protoreflect.Int32Kind:
		return "int32"
	case protoreflect.Sint32Kind:
		return "sint32"
	case protoreflect.Uint32Kind:
		return "uint32"
	case protoreflect.Int64Kind:
		return "int64"
	case protoreflect.Sint64Kind:
		return "sint64"
	case protoreflect.Uint64Kind:
		return "uint64"
	case protoreflect.Sfixed32Kind:
		return "sfixed32"
	case protoreflect.Fixed32Kind:
		return "fixed32"
	case protoreflect.FloatKind:
		return "float"
	case protoreflect.Sfixed64Kind:
		return "sfixed64"
	case protoreflect.Fixed64Kind:
		return "fixed64"
	case protoreflect.DoubleKind:
		return "double"
	case protoreflect.StringKind:
		return "string"
	case protoreflect.BytesKind:
		return "bytes"
	default:
		return ""
	}
}
