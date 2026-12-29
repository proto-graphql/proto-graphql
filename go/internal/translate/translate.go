// Package translate converts protobuf messages, enums, and oneofs into GraphQL
// types in the subgraph IR.
package translate

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/proto-graphql/proto-graphql/go/graphqlpb"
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

var protoScalarNames = map[string]bool{
	"int32": true, "int64": true, "uint32": true, "uint64": true,
	"sint32": true, "sint64": true, "fixed32": true, "fixed64": true,
	"sfixed32": true, "sfixed64": true, "float": true, "double": true,
	"string": true, "bool": true, "bytes": true,
}

// Translator accumulates translated GraphQL types. Add roots and fields to
// it, then call Build to validate and obtain the subgraph IR.
type Translator struct {
	scalars            map[string]string
	objects            map[string]*ir.Object
	inputs             map[string]*ir.Input
	oneofInputs        map[string]*ir.Input
	enums              map[string]*ir.Enum
	unions             map[string]*ir.Union
	doneObjects        map[string]bool
	doneInputs         map[string]bool
	doneOneofInputs    map[string]bool
	doneEnums          map[string]bool
	doneUnions         map[string]bool
	usedScalars        map[string]bool
	owners             map[string][]typeOwner
	checkedFiles       map[string]bool
	errs               []translationError
	errSeen            map[string]bool
	skipResolverErrors map[string]bool
	service            string
	federation         string
	queryFields        []*ir.Field
	sawQueryFields     bool
	mutationFields     []*ir.Field
	rpcFieldNames      map[string]map[string]bool
	messageDescs       map[string]protoreflect.MessageDescriptor
	inputFieldProtos   map[string]map[string]string

	shareableOptions   map[string]bool
	entityKeys         map[string]*entityKeyInfo
	references         map[string]*referenceInfo
	pendingReferences  []*pendingReference
	referencesResolved bool
	otherObjects       map[string]*otherSubgraphObject
	otherFinalized     bool

	lookupClaimed  map[string]bool
	lookupDecls    map[string][]string
	graphqlOptions bool
	queryOrigins   map[string]string
}

// New creates a Translator with the given options.
func New(opts Options) *Translator {
	scalars := make(map[string]string, len(defaultScalarMapping)+len(opts.Scalars))
	for k, v := range defaultScalarMapping {
		scalars[k] = v
	}
	for k, v := range opts.Scalars {
		scalars[k] = v
	}
	t := &Translator{
		scalars:            scalars,
		federation:         opts.Federation,
		objects:            map[string]*ir.Object{},
		inputs:             map[string]*ir.Input{},
		oneofInputs:        map[string]*ir.Input{},
		enums:              map[string]*ir.Enum{},
		unions:             map[string]*ir.Union{},
		doneObjects:        map[string]bool{},
		doneInputs:         map[string]bool{},
		doneOneofInputs:    map[string]bool{},
		doneEnums:          map[string]bool{},
		doneUnions:         map[string]bool{},
		usedScalars:        map[string]bool{},
		owners:             map[string][]typeOwner{},
		checkedFiles:       map[string]bool{},
		errSeen:            map[string]bool{},
		skipResolverErrors: map[string]bool{},
		messageDescs:       map[string]protoreflect.MessageDescriptor{},
		inputFieldProtos:   map[string]map[string]string{},

		shareableOptions: map[string]bool{},
		entityKeys:       map[string]*entityKeyInfo{},
		references:       map[string]*referenceInfo{},
		otherObjects:     map[string]*otherSubgraphObject{},
		lookupClaimed:    map[string]bool{},
		lookupDecls:      map[string][]string{},
		queryOrigins:     map[string]string{},
	}
	t.validateOptions(opts)
	return t
}

// Types translates the given root messages and everything reachable from them.
// outputs are translated as object types, inputs as input types.
func Types(outputs, inputs []protoreflect.MessageDescriptor, opts Options) (*ir.Subgraph, error) {
	t := New(opts)
	for _, md := range outputs {
		t.AddOutputMessage(md)
	}
	for _, md := range inputs {
		t.AddInputMessage(md)
	}
	return t.Build()
}

// AddOutputMessage adds md as an output root and returns its GraphQL type.
// The returned TypeRef has only Name and Kind set; the caller sets List and
// Nullable on the field it is building. It reports false when no type was
// produced (for example, an ignored message).
func (t *Translator) AddOutputMessage(md protoreflect.MessageDescriptor) (ir.TypeRef, bool) {
	if t.isIgnoredType(md) {
		t.addIgnoredRootError(md)
		return ir.TypeRef{}, false
	}
	name, kind, ok := t.resolveObjectMessageType(md)
	if !ok {
		return ir.TypeRef{}, false
	}
	return ir.TypeRef{Name: name, Kind: kind}, true
}

// AddInputMessage adds md as an input root and returns its GraphQL type. The
// returned TypeRef has only Name and Kind set; the caller sets List and
// Nullable on the field it is building. It reports false when no type was
// produced (for example, an ignored message).
func (t *Translator) AddInputMessage(md protoreflect.MessageDescriptor) (ir.TypeRef, bool) {
	if t.isIgnoredInputType(md) {
		t.addIgnoredRootError(md)
		return ir.TypeRef{}, false
	}
	name, kind, ok := t.resolveInputMessageType(md)
	if !ok {
		return ir.TypeRef{}, false
	}
	return ir.TypeRef{Name: name, Kind: kind}, true
}

// AddOutputField converts fd as an object field and returns the field. It
// reports false when the field is ignored or filtered out.
func (t *Translator) AddOutputField(fd protoreflect.FieldDescriptor) (*ir.Field, bool) {
	return t.addOutputField(fd, false)
}

func (t *Translator) addOutputField(fd protoreflect.FieldDescriptor, forceRemoveOnly bool) (*ir.Field, bool) {
	if t.isIgnoredOutputField(fd) {
		return nil, false
	}
	if t.fieldOptions(fd).GetSkipResolver() {
		t.addSkipResolverError(fd, !forceRemoveOnly && !t.isEntityKeyField(fd))
	}
	if fd.IsMap() {
		t.addMapError(fd)
		return nil, false
	}
	return t.objectField(fd)
}

// AddInputField converts fd as an input field and returns the field. It
// reports false when the field is ignored or filtered out.
func (t *Translator) AddInputField(fd protoreflect.FieldDescriptor) (*ir.InputField, bool) {
	if t.isIgnoredInputField(fd) {
		return nil, false
	}
	if fd.IsMap() {
		t.addMapError(fd)
		return nil, false
	}
	return t.inputField(fd)
}

// Build validates the accumulated types and returns the subgraph IR.
func (t *Translator) Build() (*ir.Subgraph, error) {
	t.resolvePendingReferences()
	t.finalizeOtherObjects()
	t.checkLookupDecls()
	t.checkLookupCorrespondence()
	t.checkQueryPresent()
	t.addNameValidationErrors()
	t.addCollisionErrors()
	t.flushSkipResolverErrors()
	t.checkInhabitableInputs()
	if err := t.err(); err != nil {
		return nil, err
	}

	s := &ir.Subgraph{
		Version:    ir.Version,
		Service:    t.service,
		Federation: t.federation,
		Query:      t.queryFields,
		Mutation:   t.mutationFields,
	}
	s.Objects = t.allObjects()
	inputs := make(map[string]*ir.Input, len(t.inputs)+len(t.oneofInputs))
	for k, in := range t.inputs {
		inputs[k] = in
	}
	for k, in := range t.oneofInputs {
		inputs[k] = in
	}
	for _, in := range sortedByName(inputs, func(in *ir.Input) string { return in.Name }) {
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

type namedMember struct {
	name      string
	protoFull string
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

func (t *Translator) addError(key, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	seenKey := key + "\x00" + msg
	if t.errSeen[seenKey] {
		return
	}
	t.errSeen[seenKey] = true
	t.errs = append(t.errs, translationError{key: key, msg: msg})
}

func (t *Translator) err() error {
	if len(t.errs) == 0 {
		return nil
	}
	sort.SliceStable(t.errs, func(i, j int) bool {
		if t.errs[i].key != t.errs[j].key {
			return t.errs[i].key < t.errs[j].key
		}
		return t.errs[i].msg < t.errs[j].msg
	})
	errs := make([]error, len(t.errs))
	for i, e := range t.errs {
		errs[i] = errors.New(e.msg)
	}
	return errors.Join(errs...)
}

func (t *Translator) registerType(name, kind, identity, protoName string) {
	id := kind + ":" + identity
	for _, owner := range t.owners[name] {
		if owner.identity == id {
			return
		}
	}
	t.owners[name] = append(t.owners[name], typeOwner{identity: id, protoName: protoName})
}

func (t *Translator) addCollisionErrors() {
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

func (t *Translator) addReservedTypeNameError(name, protoFull string) {
	if category, ok := reservedTypeNames[name]; ok {
		t.addError(protoFull, "%s: GraphQL type name %q collides with a %s; set (graphql.object_type).name or (graphql.enum_type).name, or rename the proto type, to avoid the collision", protoFull, name, category)
	}
}

func (t *Translator) addNameValidationErrors() {
	names := make([]string, 0, len(t.owners))
	for name := range t.owners {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		owners := t.owners[name]
		protoNames := make([]string, 0, len(owners))
		for _, o := range owners {
			protoNames = append(protoNames, o.protoName)
		}
		sort.Strings(protoNames)
		protoNames = uniqueStrings(protoNames)
		if reason := invalidGraphQLNameReason(name); reason != "" {
			for _, pn := range protoNames {
				t.addError(pn, "%s: GraphQL type name %q %s; set a different (graphql.object_type).name or (graphql.enum_type).name, or rename the proto type", pn, name, reason)
			}
			continue
		}
		if category, ok := reservedTypeNames[name]; ok {
			for _, pn := range protoNames {
				t.addError(pn, "%s: GraphQL type name %q collides with a %s; set (graphql.object_type).name or (graphql.enum_type).name, or rename the proto type, to avoid the collision", pn, name, category)
			}
		} else if t.usedScalars[name] {
			for _, pn := range protoNames {
				t.addError(pn, "%s: GraphQL type name %q collides with a custom scalar in use; set (graphql.object_type).name or (graphql.enum_type).name, or change the scalar mapping, to avoid the collision", pn, name)
			}
		}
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

func (t *Translator) validateFieldName(name, protoFull string) {
	if reason := invalidGraphQLNameReason(name); reason != "" {
		t.addError(protoFull, "%s: GraphQL field name %q %s; set (graphql.field).name or rename the proto field", protoFull, name, reason)
	}
}

func (t *Translator) validateEnumValueName(name, protoFull string) {
	if reason := invalidGraphQLNameReason(name); reason != "" {
		t.addError(protoFull, "%s: GraphQL enum value name %q %s; rename the proto value so the name after prefix removal is valid", protoFull, name, reason)
	}
}

func (t *Translator) checkDuplicateNames(kind, typeName, typeFull string, members []namedMember) {
	grouped := map[string][]string{}
	for _, m := range members {
		grouped[m.name] = append(grouped[m.name], m.protoFull)
	}
	names := make([]string, 0, len(grouped))
	for name := range grouped {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		protos := grouped[name]
		if len(protos) < 2 {
			continue
		}
		protoNames := append([]string(nil), protos...)
		sort.Strings(protoNames)
		var hint string
		switch kind {
		case "object field":
			hint = "set (graphql.field).name or rename the proto fields so the names are unique"
		case "input field":
			hint = "set (graphql.field).name or rename the proto fields so the names are unique"
		case "enum value":
			hint = "rename the proto values so their names are unique after removing the enum prefix"
		default:
			hint = "rename the proto declarations so their names are unique"
		}
		plural := kind + "s"
		if kind == "enum value" {
			plural = "enum values"
		}
		t.addError(typeFull, "%s: GraphQL %s name %q is used by multiple %s: %s; %s", typeFull, kind, name, plural, strings.Join(protoNames, ", "), hint)
	}
}

func (t *Translator) useScalar(name string) {
	switch name {
	case "", "Int", "Float", "String", "Boolean", "ID":
		return
	}
	t.usedScalars[name] = true
}

func (t *Translator) checkFile(f protoreflect.FileDescriptor) {
	path := f.Path()
	if t.checkedFiles[path] {
		return
	}
	t.checkedFiles[path] = true
	options := t.schemaOptions(f)
	if options.GetRequestsAsInputs() {
		t.addError(path, "%s: (graphql.schema).requests_as_inputs is not supported; remove the option or translate the request type explicitly", path)
	}
	if options.GetResponsesAsPayloads() {
		t.addError(path, "%s: (graphql.schema).responses_as_payloads is not supported; remove the option or translate the response type explicitly", path)
	}
}

func (t *Translator) addInterfaceError(m protoreflect.MessageDescriptor) {
	full := string(m.FullName())
	t.addError(full, "%s: (graphql.object_type).interface is not supported; use an object type or remove the option", full)
}

func (t *Translator) addIgnoredRootError(m protoreflect.MessageDescriptor) {
	full := string(m.FullName())
	t.addError(full, "%s: ignored message cannot be used as a translation root; remove the ignore option or stop using it as a root", full)
}

func (t *Translator) addMapError(fd protoreflect.FieldDescriptor) {
	t.addError(string(fd.FullName()), "%s: map fields are not supported; replace the map with a repeated message field", fd.FullName())
}

func (t *Translator) addSkipResolverError(fd protoreflect.FieldDescriptor, allowIgnore bool) {
	full := string(fd.FullName())
	if allow, seen := t.skipResolverErrors[full]; seen {
		if !allowIgnore && allow {
			t.skipResolverErrors[full] = false
		}
		return
	}
	t.skipResolverErrors[full] = allowIgnore
}

func (t *Translator) flushSkipResolverErrors() {
	names := make([]string, 0, len(t.skipResolverErrors))
	for name := range t.skipResolverErrors {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, full := range names {
		if t.skipResolverErrors[full] {
			t.addError(full, "%s: (graphql.field).skip_resolver is not supported because the Go implementation cannot call a resolver written by hand; remove the option or set (graphql.field).ignore = true to omit this field", full)
		} else {
			t.addError(full, "%s: (graphql.field).skip_resolver is not supported because the Go implementation cannot call a resolver written by hand; remove the option", full)
		}
	}
}

func (t *Translator) isEntityKeyField(fd protoreflect.FieldDescriptor) bool {
	parent, ok := fd.Parent().(protoreflect.MessageDescriptor)
	if !ok {
		return false
	}
	for _, key := range t.objectTypeOptions(parent).GetFederation().GetKey() {
		if key == string(fd.Name()) {
			return true
		}
	}
	return false
}

func (t *Translator) resolveObjectMessageType(md protoreflect.MessageDescriptor) (string, ir.TypeKind, bool) {
	if scalar, ok := t.scalars[string(md.FullName())]; ok {
		t.checkEntityNeedsObject(md, "is mapped to a scalar")
		t.useScalar(scalar)
		return scalar, ir.KindScalar, true
	}
	if t.isIgnoredType(md) {
		return "", "", false
	}
	options := t.objectTypeOptions(md)
	if options.GetInterface() {
		t.checkEntityNeedsObject(md, "is translated as an interface")
		t.addInterfaceError(md)
		return "", "", false
	}
	if options.GetSquashUnion() {
		t.checkEntityNeedsObject(md, "is translated as a union")
		return t.addSquashedUnion(md), ir.KindUnion, true
	}
	t.addObjectMessage(md)
	return t.gqlTypeName(md), ir.KindObject, true
}

func (t *Translator) resolveInputMessageType(md protoreflect.MessageDescriptor) (string, ir.TypeKind, bool) {
	if scalar, ok := t.scalars[string(md.FullName())]; ok {
		t.useScalar(scalar)
		return scalar, ir.KindScalar, true
	}
	if t.isIgnoredInputType(md) {
		return "", "", false
	}
	if t.objectTypeOptions(md).GetInterface() {
		t.addInterfaceError(md)
		return "", "", false
	}
	t.addInputMessage(md)
	return t.inputTypeName(md), ir.KindInput, true
}

func (t *Translator) addObjectMessage(m protoreflect.MessageDescriptor) {
	full := string(m.FullName())
	if t.isIgnoredType(m) || t.doneObjects[full] {
		return
	}
	t.doneObjects[full] = true
	t.messageDescs[full] = m
	t.checkFile(m.ParentFile())
	options := t.objectTypeOptions(m)
	if options.GetInterface() {
		t.checkEntityNeedsObject(m, "is translated as an interface")
		t.addInterfaceError(m)
		return
	}
	if options.GetSquashUnion() {
		t.checkEntityNeedsObject(m, "is translated as a union")
		t.addSquashedUnion(m)
		return
	}
	name := t.gqlTypeName(m)
	t.registerType(name, "object", full, full)

	obj := &ir.Object{
		Name:        name,
		Description: description(m),
		Message:     full,
	}
	t.applyObjectFederation(m, obj)
	var fields []*ir.Field
	var members []namedMember
	for i := 0; i < m.Fields().Len(); i++ {
		fd := m.Fields().Get(i)
		if o := fd.ContainingOneof(); o != nil && !o.IsSynthetic() {
			continue
		}
		field, ok := t.AddOutputField(fd)
		if !ok {
			continue
		}
		fields = append(fields, field)
		t.recordInputFieldProto(name, field.Name, string(fd.FullName()))
		members = append(members, namedMember{name: field.Name, protoFull: string(fd.FullName())})
	}
	for i := 0; i < m.Oneofs().Len(); i++ {
		od := m.Oneofs().Get(i)
		if od.IsSynthetic() {
			continue
		}
		if isInputOnlyField(od) || t.isIgnoredField(od) {
			continue
		}
		fieldName := camelCase(string(od.Name()))
		t.validateFieldName(fieldName, string(od.FullName()))
		unionName := t.addOneofUnion(od)
		fields = append(fields, &ir.Field{
			Name:              fieldName,
			Description:       description(od),
			DeprecationReason: t.deprecationReason(od),
			Type: ir.TypeRef{
				Name:     unionName,
				Kind:     ir.KindUnion,
				Nullable: !t.isRequiredField(od, outputNullability),
			},
			Source: ir.FieldSource{Oneof: &ir.OneofSource{Name: string(od.Name())}},
		})
		members = append(members, namedMember{name: fieldName, protoFull: string(od.FullName())})
	}
	if len(fields) == 0 {
		fields = append(fields, &ir.Field{
			Name:        "_",
			Description: "noop field",
			Type:        ir.TypeRef{Name: "Boolean", Kind: ir.KindScalar, Nullable: true},
			Source:      ir.FieldSource{Noop: &ir.NoopSource{}},
		})
	}
	t.checkDuplicateNames("object field", name, full, members)
	obj.Fields = fields
	t.objects[full] = obj
}

func (t *Translator) objectField(fd protoreflect.FieldDescriptor) (*ir.Field, bool) {
	if ref := t.validateFieldReference(fd); ref.present {
		if !ref.valid {
			return nil, false
		}
		return t.referenceField(fd, ref.opts), true
	}
	name, kind, ok := t.resolveObjectFieldType(fd)
	if !ok {
		return nil, false
	}
	gqlName := t.fieldName(fd)
	t.validateFieldName(gqlName, string(fd.FullName()))
	return &ir.Field{
		Name:              gqlName,
		Description:       description(fd),
		DeprecationReason: t.deprecationReason(fd),
		Type: ir.TypeRef{
			Name:     name,
			Kind:     kind,
			List:     fd.IsList(),
			Nullable: !t.isRequiredField(fd, outputNullability),
		},
		Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: int32(fd.Number())}},
	}, true
}

func (t *Translator) resolveObjectFieldType(fd protoreflect.FieldDescriptor) (string, ir.TypeKind, bool) {
	if t.fieldOptions(fd).GetId() {
		t.useScalar("ID")
		return "ID", ir.KindScalar, true
	}
	switch fd.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return t.resolveObjectMessageType(fd.Message())
	case protoreflect.EnumKind:
		ed := fd.Enum()
		if t.isIgnoredType(ed) {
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

func (t *Translator) addOneofUnion(od protoreflect.OneofDescriptor) string {
	parent := od.Parent().(protoreflect.MessageDescriptor)
	fullName := string(parent.FullName()) + "." + string(od.Name())
	key := "oneof:" + fullName
	name := t.unionTypeName(od)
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
		Members:     t.oneofMembers(fullName, name, od),
	}
	t.unions[key] = u
	return name
}

func (t *Translator) addSquashedUnion(m protoreflect.MessageDescriptor) string {
	full := string(m.FullName())
	key := "squash:" + full
	name := t.squashUnionTypeName(m)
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
	if od, ok := t.squashOneof(m); ok {
		u.Oneof = string(od.Name())
		if isInputOnlyField(od) {
			t.addError(full, "%s: squash_union message oneof %q is Input only, but the message is used as an output type; remove Input only from the oneof or stop using the message as an output type", full, od.Name())
		} else {
			u.Members = t.oneofMembers(full, name, od)
		}
	}
	t.unions[key] = u
	return name
}

func (t *Translator) squashOneof(m protoreflect.MessageDescriptor) (protoreflect.OneofDescriptor, bool) {
	full := string(m.FullName())
	var oneofs []protoreflect.OneofDescriptor
	for i := 0; i < m.Oneofs().Len(); i++ {
		od := m.Oneofs().Get(i)
		if !od.IsSynthetic() {
			oneofs = append(oneofs, od)
		}
	}
	if len(oneofs) != 1 {
		t.addError(full, "%s: squash_union requires exactly one non-synthetic oneof, found %d; declare one oneof containing every field or remove squash_union", full, len(oneofs))
		return nil, false
	}
	od := oneofs[0]
	if t.isIgnoredField(od) {
		t.addError(full, "%s: squash_union oneof %q is ignored; remove (graphql.oneof).ignore or remove squash_union", full, od.Name())
		return nil, false
	}
	var outside []string
	for i := 0; i < m.Fields().Len(); i++ {
		fd := m.Fields().Get(i)
		containing := fd.ContainingOneof()
		if containing == nil || containing.Name() != od.Name() {
			outside = append(outside, string(fd.FullName()))
		}
	}
	if len(outside) > 0 {
		sort.Strings(outside)
		t.addError(full, "%s: squash_union message has fields outside oneof %q: %s; move every field into the oneof or remove squash_union", full, od.Name(), strings.Join(outside, ", "))
		return nil, false
	}
	return od, true
}

func (t *Translator) oneofMembers(unionFull, unionName string, od protoreflect.OneofDescriptor) []*ir.UnionMember {
	var members []*ir.UnionMember
	seenFields := map[string][]string{}
	for i := 0; i < od.Fields().Len(); i++ {
		fd := od.Fields().Get(i)
		if t.isIgnoredOutputField(fd) {
			continue
		}
		if t.fieldOptions(fd).GetSkipResolver() {
			t.addSkipResolverError(fd, !t.isEntityKeyField(fd))
		}
		t.validateFieldReference(fd)
		fieldFull := string(fd.FullName())
		if fd.IsMap() {
			t.addMapError(fd)
			continue
		}
		if t.fieldOptions(fd).GetId() {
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
		if t.isIgnoredType(md) {
			continue
		}
		options := t.objectTypeOptions(md)
		if options.GetInterface() {
			t.addInterfaceError(md)
			continue
		}
		if options.GetSquashUnion() {
			t.addError(fieldFull, "%s: oneof member %s is a squash_union message; oneof members must be message types that become GraphQL object types", fieldFull, md.FullName())
			continue
		}
		t.addObjectMessage(md)
		typeName := t.gqlTypeName(md)
		seenFields[typeName] = append(seenFields[typeName], fieldFull)
		members = append(members, &ir.UnionMember{
			Type:   typeName,
			Number: int32(fd.Number()),
		})
	}
	if len(members) == 0 {
		t.addError(unionFull, "%s: union %q has no members after removing ignored and input-only fields; keep at least one message member or ignore the whole union", unionFull, unionName)
	}
	typeNames := make([]string, 0, len(seenFields))
	for typeName := range seenFields {
		typeNames = append(typeNames, typeName)
	}
	sort.Strings(typeNames)
	for _, typeName := range typeNames {
		fields := seenFields[typeName]
		if len(fields) < 2 {
			continue
		}
		sort.Strings(fields)
		t.addError(unionFull, "%s: union %q has multiple members of GraphQL type %q (%s); a union cannot contain the same type twice, which is not supported; ignore one member with (graphql.field).ignore or split the members into different types", unionFull, unionName, typeName, strings.Join(fields, ", "))
	}
	return members
}

func (t *Translator) addInputMessage(m protoreflect.MessageDescriptor) {
	full := string(m.FullName())
	if t.isIgnoredInputType(m) || t.doneInputs[full] {
		return
	}
	t.doneInputs[full] = true
	t.checkFile(m.ParentFile())
	if t.objectTypeOptions(m).GetInterface() {
		t.addInterfaceError(m)
		return
	}
	if t.objectTypeOptions(m).GetSquashUnion() {
		t.addSquashInputMessage(m)
		return
	}
	t.addReservedTypeNameError(t.gqlTypeName(m), full)
	name := t.inputTypeName(m)
	t.registerType(name, "input", full, full)

	in := &ir.Input{
		Name:        name,
		Description: description(m),
		Message:     full,
	}
	var fields []*ir.InputField
	var members []namedMember
	for i := 0; i < m.Fields().Len(); i++ {
		fd := m.Fields().Get(i)
		if o := fd.ContainingOneof(); o != nil && !o.IsSynthetic() {
			continue
		}
		field, ok := t.AddInputField(fd)
		if !ok {
			continue
		}
		fields = append(fields, field)
		t.recordInputFieldProto(name, field.Name, string(fd.FullName()))
		members = append(members, namedMember{name: field.Name, protoFull: string(fd.FullName())})
	}
	for i := 0; i < m.Oneofs().Len(); i++ {
		od := m.Oneofs().Get(i)
		if od.IsSynthetic() || isOutputOnlyField(od) || t.isIgnoredField(od) {
			continue
		}
		oneofIn := t.addOneofInputType(od, m)
		if oneofIn == nil {
			continue
		}
		fieldName := camelCase(string(od.Name()))
		t.validateFieldName(fieldName, string(od.FullName()))
		reason := t.deprecationReason(od)
		fields = append(fields, &ir.InputField{
			Name:              fieldName,
			Description:       description(od),
			DeprecationReason: reason,
			Type: ir.TypeRef{
				Name:     oneofIn.Name,
				Kind:     ir.KindInput,
				Nullable: reason != "" || !t.isRequiredField(od, inputNullability),
			},
			Number: 0,
			Oneof:  string(od.Name()),
		})
		t.recordInputFieldProto(name, fieldName, string(od.FullName()))
		members = append(members, namedMember{name: fieldName, protoFull: string(od.FullName())})
	}
	if len(fields) == 0 {
		fields = append(fields, &ir.InputField{
			Name:        "_",
			Description: "noop field",
			Type:        ir.TypeRef{Name: "Boolean", Kind: ir.KindScalar, Nullable: true},
			Number:      0,
		})
	}
	t.checkDuplicateNames("input field", name, full, members)
	in.Fields = fields
	t.inputs[full] = in
}

func (t *Translator) addSquashInputMessage(m protoreflect.MessageDescriptor) {
	full := string(m.FullName())
	t.addReservedTypeNameError(t.gqlTypeName(m), full)
	name := t.inputTypeName(m)
	t.registerType(name, "input", full, full)
	in := &ir.Input{
		Name:        name,
		Description: description(m),
		Message:     full,
		OneOf:       true,
	}
	t.inputs[full] = in
	od, ok := t.squashOneof(m)
	if !ok {
		return
	}
	in.Oneof = string(od.Name())
	if isOutputOnlyField(od) {
		t.addError(full, "%s: squash_union message oneof %q is Output only, but the message is used as an input type; remove Output only from the oneof or stop using the message as an input type", full, od.Name())
		return
	}
	if !t.oneofHasInputMembers(od) {
		t.addError(full, "%s: squash_union input type %q has no input fields; keep at least one oneof member exposed as input or ignore the whole message", full, name)
		return
	}
	fields, members := t.oneofInputFields(od)
	for _, m := range members {
		t.recordInputFieldProto(name, m.name, m.protoFull)
	}
	t.checkDuplicateNames("input field", name, full, members)
	in.Fields = fields
}

func (t *Translator) addOneofInputType(od protoreflect.OneofDescriptor, parent protoreflect.MessageDescriptor) *ir.Input {
	fullName := string(parent.FullName()) + "." + string(od.Name())
	key := "oneof:" + fullName
	if t.doneOneofInputs[key] {
		return t.oneofInputs[key]
	}
	t.doneOneofInputs[key] = true
	t.checkFile(parent.ParentFile())
	if !t.oneofHasInputMembers(od) {
		return nil
	}
	t.addReservedTypeNameError(t.gqlTypeName(od), fullName)
	name := t.gqlTypeName(od) + "Input"
	t.registerType(name, "input", key, fullName)
	in := &ir.Input{
		Name:        name,
		Description: description(od),
		Message:     string(parent.FullName()),
		OneOf:       true,
		Oneof:       string(od.Name()),
	}
	t.oneofInputs[key] = in
	fields, members := t.oneofInputFields(od)
	for _, m := range members {
		t.recordInputFieldProto(name, m.name, m.protoFull)
	}
	t.checkDuplicateNames("input field", name, fullName, members)
	in.Fields = fields
	return in
}

func (t *Translator) recordInputFieldProto(typeName, fieldName, protoFull string) {
	m := t.inputFieldProtos[typeName]
	if m == nil {
		m = map[string]string{}
		t.inputFieldProtos[typeName] = m
	}
	m[fieldName] = protoFull
}

func (t *Translator) inputFieldProto(typeName string, in *ir.Input, fieldName string) string {
	if m := t.inputFieldProtos[typeName]; m != nil {
		if full := m[fieldName]; full != "" {
			return full
		}
	}
	return in.Message + "." + fieldName
}

func (t *Translator) oneofInputFields(od protoreflect.OneofDescriptor) ([]*ir.InputField, []namedMember) {
	var fields []*ir.InputField
	var members []namedMember
	for i := 0; i < od.Fields().Len(); i++ {
		fd := od.Fields().Get(i)
		if t.isIgnoredInputField(fd) {
			continue
		}
		fieldFull := string(fd.FullName())
		if t.fieldOptions(fd).GetInputNullability() == graphqlpb.Nullability_NON_NULL {
			t.addError(fieldFull, "%s: oneof member cannot be non-null in a OneOf Input Object because every field of a OneOf Input Object must be nullable; remove (graphql.field).input_nullability = NON_NULL from the member", fieldFull)
		}
		if hasBehavior(fd, "Required") {
			t.addError(fieldFull, "%s: oneof member has a Required behavior comment, but every field of a OneOf Input Object must be nullable; remove Required from the member's comment", fieldFull)
		}
		t.validateFieldReference(fd)
		if fd.IsMap() {
			t.addMapError(fd)
			continue
		}
		name, kind, ok := t.resolveInputFieldType(fd)
		if !ok {
			continue
		}
		gqlName := t.fieldName(fd)
		t.validateFieldName(gqlName, fieldFull)
		fields = append(fields, &ir.InputField{
			Name:              gqlName,
			Description:       description(fd),
			DeprecationReason: t.deprecationReason(fd),
			Type: ir.TypeRef{
				Name:     name,
				Kind:     kind,
				List:     fd.IsList(),
				Nullable: true,
			},
			Number: int32(fd.Number()),
		})
		members = append(members, namedMember{name: gqlName, protoFull: fieldFull})
	}
	return fields, members
}

func (t *Translator) oneofHasInputMembers(od protoreflect.OneofDescriptor) bool {
	for i := 0; i < od.Fields().Len(); i++ {
		if !t.isIgnoredInputField(od.Fields().Get(i)) {
			return true
		}
	}
	return false
}

func (t *Translator) oneofExposesInput(od protoreflect.OneofDescriptor) bool {
	if od.IsSynthetic() || t.isIgnoredField(od) || isOutputOnlyField(od) {
		return false
	}
	return t.oneofHasInputMembers(od)
}

func (t *Translator) checkInhabitableInputs() {
	inputs := make(map[string]*ir.Input, len(t.inputs)+len(t.oneofInputs))
	for _, in := range t.inputs {
		inputs[in.Name] = in
	}
	for _, in := range t.oneofInputs {
		inputs[in.Name] = in
	}
	names := make([]string, 0, len(inputs))
	for name := range inputs {
		names = append(names, name)
	}
	sort.Strings(names)
	inhabitable := map[string]bool{}
	// A OneOf Input Object with no fields can be registered while its member
	// conversion fails; its error is already reported, so it must not seed a
	// second inhabitable-cycle error.
	for _, name := range names {
		in := inputs[name]
		if in.OneOf && len(in.Fields) == 0 {
			inhabitable[name] = true
		}
	}
	typeInhabitable := func(tr ir.TypeRef) bool {
		if tr.List {
			return true
		}
		switch tr.Kind {
		case ir.KindScalar, ir.KindEnum:
			return true
		case ir.KindInput:
			ok, known := inhabitable[tr.Name]
			if !known {
				if _, exists := inputs[tr.Name]; !exists {
					return true
				}
			}
			return ok
		default:
			return true
		}
	}
	for {
		changed := false
		for _, name := range names {
			if inhabitable[name] {
				continue
			}
			in := inputs[name]
			ok := !in.OneOf
			if in.OneOf {
				for _, f := range in.Fields {
					if typeInhabitable(f.Type) {
						ok = true
						break
					}
				}
			} else {
				for _, f := range in.Fields {
					if f.Type.List || f.Type.Nullable {
						continue
					}
					if !typeInhabitable(f.Type) {
						ok = false
						break
					}
				}
			}
			if ok {
				inhabitable[name] = true
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	for _, name := range names {
		if inhabitable[name] {
			continue
		}
		in := inputs[name]
		if in.OneOf {
			full := in.Message
			if in.Oneof != "" {
				full = in.Message + "." + in.Oneof
			}
			members := make([]string, 0, len(in.Fields))
			for _, f := range in.Fields {
				members = append(members, fmt.Sprintf("%s (%s)", t.inputFieldProto(in.Name, in, f.Name), f.Type.Name))
			}
			sort.Strings(members)
			t.addError(in.Name, "%s: GraphQL input type %q (proto oneof %s) cannot represent any finite value because none of its members can represent a finite value: %s; add a member whose type can represent a value or remove the non-null requirement that forces this oneof", in.Name, in.Name, full, strings.Join(members, ", "))
			continue
		}
		type ref struct {
			field    string
			typeName string
		}
		var refs []ref
		for _, f := range in.Fields {
			if f.Type.List || f.Type.Nullable {
				continue
			}
			if typeInhabitable(f.Type) {
				continue
			}
			refs = append(refs, ref{field: t.inputFieldProto(in.Name, in, f.Name), typeName: f.Type.Name})
		}
		sort.Slice(refs, func(i, j int) bool {
			if refs[i].field != refs[j].field {
				return refs[i].field < refs[j].field
			}
			return refs[i].typeName < refs[j].typeName
		})
		if len(refs) == 1 {
			t.addError(in.Name, "%s: GraphQL input type %q (proto message %s) cannot represent any finite value because required field %s has type %q, which cannot represent any finite value; remove the non-null requirement from %s or add a field that can represent a value to %q", in.Name, in.Name, in.Message, refs[0].field, refs[0].typeName, refs[0].field, refs[0].typeName)
			continue
		}
		parts := make([]string, len(refs))
		for i, r := range refs {
			parts[i] = fmt.Sprintf("%s has type %q", r.field, r.typeName)
		}
		t.addError(in.Name, "%s: GraphQL input type %q (proto message %s) cannot represent any finite value because required fields %s, which cannot represent any finite value; remove the non-null requirement from those fields or add a field that can represent a value to those types", in.Name, in.Name, in.Message, strings.Join(parts, "; "))
	}
}

func (t *Translator) inputField(fd protoreflect.FieldDescriptor) (*ir.InputField, bool) {
	t.validateFieldReference(fd)
	name, kind, ok := t.resolveInputFieldType(fd)
	if !ok {
		return nil, false
	}
	gqlName := t.fieldName(fd)
	t.validateFieldName(gqlName, string(fd.FullName()))
	reason := t.deprecationReason(fd)
	return &ir.InputField{
		Name:              gqlName,
		Description:       description(fd),
		DeprecationReason: reason,
		Type: ir.TypeRef{
			Name:     name,
			Kind:     kind,
			List:     fd.IsList(),
			Nullable: reason != "" || !t.isRequiredField(fd, inputNullability),
		},
		Number: int32(fd.Number()),
	}, true
}

func (t *Translator) resolveInputFieldType(fd protoreflect.FieldDescriptor) (string, ir.TypeKind, bool) {
	if t.fieldOptions(fd).GetId() {
		t.useScalar("ID")
		return "ID", ir.KindScalar, true
	}
	switch fd.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return t.resolveInputMessageType(fd.Message())
	case protoreflect.EnumKind:
		ed := fd.Enum()
		if t.isIgnoredType(ed) {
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

func (t *Translator) addEnum(ed protoreflect.EnumDescriptor) string {
	full := string(ed.FullName())
	if t.isIgnoredType(ed) {
		return ""
	}
	name := t.gqlTypeName(ed)
	if t.doneEnums[full] {
		if e := t.enums[full]; e != nil {
			return e.Name
		}
		return name
	}
	t.doneEnums[full] = true
	t.checkFile(ed.ParentFile())
	t.registerType(name, "enum", full, full)
	t.checkEnumAliases(ed, full)

	e := &ir.Enum{
		Name:        name,
		Description: description(ed),
		Enum:        full,
	}
	prefix := constantCase(string(ed.Name())) + "_"
	unspecifiedName := constantCase(string(ed.Name())) + "_UNSPECIFIED"
	var emitted []namedMember
	for i := 0; i < ed.Values().Len(); i++ {
		vd := ed.Values().Get(i)
		ignored := t.isIgnoredField(vd)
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
		valueName := strings.TrimPrefix(string(vd.Name()), prefix)
		valueFull := string(vd.FullName())
		t.validateEnumValueName(valueName, valueFull)
		e.Values = append(e.Values, &ir.EnumValue{
			Name:              valueName,
			Number:            int32(vd.Number()),
			Description:       description(vd),
			DeprecationReason: t.deprecationReason(vd),
		})
		emitted = append(emitted, namedMember{name: valueName, protoFull: valueFull})
	}
	if len(e.Values) == 0 {
		t.addError(full, "%s: enum has no values exposed in GraphQL; keep at least one value other than %s and ignored values", full, unspecifiedName)
	}
	t.checkDuplicateNames("enum value", name, full, emitted)
	t.enums[full] = e
	return name
}

func (t *Translator) checkEnumAliases(ed protoreflect.EnumDescriptor, full string) {
	byNumber := map[int32][]string{}
	for i := 0; i < ed.Values().Len(); i++ {
		vd := ed.Values().Get(i)
		number := int32(vd.Number())
		byNumber[number] = append(byNumber[number], string(vd.FullName()))
	}
	var numbers []int
	for number, names := range byNumber {
		if len(names) > 1 {
			numbers = append(numbers, int(number))
		}
	}
	if len(numbers) == 0 {
		return
	}
	sort.Ints(numbers)
	parts := make([]string, 0, len(numbers))
	for _, number := range numbers {
		names := append([]string(nil), byNumber[int32(number)]...)
		sort.Strings(names)
		parts = append(parts, fmt.Sprintf("%d (%s)", number, strings.Join(names, ", ")))
	}
	t.addError(full, "%s: enum has multiple values with the same number (allow_alias), which is not supported: %s; give each value a distinct number or remove the alias values", full, strings.Join(parts, "; "))
}

func (t *Translator) fieldName(fd protoreflect.FieldDescriptor) string {
	if name := t.fieldOptions(fd).GetName(); name != "" {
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
