package translate

import (
	"fmt"
	"sort"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/proto-graphql/proto-graphql/go/graphqlpb"
	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

type entityKeyInfo struct {
	declared bool
	valid    bool
	fd       protoreflect.FieldDescriptor
	gqlName  string
}

type lookupTarget struct {
	message protoreflect.MessageDescriptor
	obj     *ir.Object
	keyName string
	keyType ir.TypeRef
	keyFD   protoreflect.FieldDescriptor
}

type referenceInfo struct {
	present bool
	valid   bool
	opts    *graphqlpb.GraphqlReferenceOptions
}

type pendingReference struct {
	fd    protoreflect.FieldDescriptor
	field *ir.Field
	ref   *graphqlpb.GraphqlReferenceOptions
}

type keyDecl struct {
	origin string
	name   string
	typ    ir.TypeRef
	fd     protoreflect.FieldDescriptor
}

type otherSubgraphObject struct {
	name     string
	obj      *ir.Object
	decls    []keyDecl
	extended bool
}

func validProtoFullName(name string) bool {
	if name == "" {
		return false
	}
	for _, part := range strings.Split(name, ".") {
		if part == "" {
			return false
		}
		for i := 0; i < len(part); i++ {
			c := part[i]
			if isASCIILetter(c) || c == '_' {
				continue
			}
			if i > 0 && isASCIIDigit(c) {
				continue
			}
			return false
		}
	}
	return true
}

// entityKey reads and validates (graphql.object_type).federation.key for md.
// The result is cached so every caller sees the same validation outcome.
func (t *Translator) entityKey(md protoreflect.MessageDescriptor) *entityKeyInfo {
	full := string(md.FullName())
	if info, ok := t.entityKeys[full]; ok {
		return info
	}
	info := &entityKeyInfo{}
	t.entityKeys[full] = info

	opts := t.objectTypeOptions(md)
	fed := opts.GetFederation()
	if fed == nil || len(fed.GetKey()) == 0 {
		return info
	}
	info.declared = true
	keys := fed.GetKey()
	if len(keys) > 1 || strings.ContainsAny(keys[0], " \t\r\n") {
		t.addError(full, "%s: composite federation keys are not supported; set (graphql.object_type).federation.key to exactly one string or 32/64-bit integer field name", full)
		return info
	}
	name := keys[0]
	if name == "" {
		t.addError(full, "%s: federation key field name is empty; set (graphql.object_type).federation.key to a string or 32/64-bit integer field of the message", full)
		return info
	}
	fd := md.Fields().ByName(protoreflect.Name(name))
	if fd == nil {
		t.addError(full, "%s: federation key field %q is not a field on %s; set (graphql.object_type).federation.key to a string or 32/64-bit integer field of the message", full, name, full)
		return info
	}
	if fd.IsList() {
		t.addError(full, "%s: federation key field %q must not be repeated; set (graphql.object_type).federation.key to a single string or 32/64-bit integer field", full, name)
		return info
	}
	if !isBatchKeyKind(fd.Kind()) {
		t.addError(full, "%s: federation key field %q has unsupported proto type %s; use a string or 32/64-bit integer field", full, name, fd.Kind())
		return info
	}
	if od := fd.ContainingOneof(); od != nil && !od.IsSynthetic() {
		t.addError(full, "%s: federation key field %q is a oneof member; move the key field out of the oneof or remove (graphql.object_type).federation.key", full, name)
		return info
	}
	if t.isIgnoredOutputField(fd) {
		t.addError(full, "%s: federation key field %q is not exposed in the object type; remove the ignore or Input only behavior from the key field, or remove (graphql.object_type).federation.key", full, name)
		return info
	}
	info.valid = true
	info.fd = fd
	info.gqlName = t.fieldName(fd)
	return info
}

// checkIgnoredEntity reports an error when a message with federation options
// is ignored as an object type.
func (t *Translator) checkIgnoredEntity(md protoreflect.MessageDescriptor) {
	opts := t.objectTypeOptions(md)
	if !opts.GetIgnore() {
		return
	}
	fed := opts.GetFederation()
	if fed == nil {
		return
	}
	full := string(md.FullName())
	if len(fed.GetKey()) > 0 {
		t.addError(full, "%s: (graphql.object_type).ignore = true cannot be combined with (graphql.object_type).federation.key; remove the ignore option or remove the federation key", full)
	}
	if fed.GetShareable() {
		t.addError(full, "%s: (graphql.object_type).ignore = true cannot be combined with (graphql.object_type).federation.shareable; remove the ignore option or remove the federation shareable option", full)
	}
}

// checkEntityNeedsObject reports an error when a message declares a federation
// key or shareable flag but is translated as something other than an object
// type.
func (t *Translator) checkEntityNeedsObject(md protoreflect.MessageDescriptor, reason string) {
	ek := t.entityKey(md)
	full := string(md.FullName())
	if ek.declared {
		t.addError(full, "%s: (graphql.object_type).federation.key requires an object type, but this message %s; remove the federation key or change the message so it becomes an object type", full, reason)
	}
	if t.objectTypeOptions(md).GetFederation().GetShareable() {
		t.addError(full, "%s: (graphql.object_type).federation.shareable requires an object type, but this message %s; remove the federation option or change the message so it becomes an object type", full, reason)
	}
}

// applyObjectFederation fills the federation fields of a newly created object.
func (t *Translator) applyObjectFederation(md protoreflect.MessageDescriptor, obj *ir.Object) {
	full := string(md.FullName())
	if ek := t.entityKey(md); ek.valid {
		obj.Key = []string{ek.gqlName}
	}
	if t.objectTypeOptions(md).GetFederation().GetShareable() || t.shareableOptions[full] {
		obj.Shareable = true
	}
}

// validateFieldReference validates (graphql.field).federation.reference on fd.
// Validation is cached because a field may be translated once as an object
// field and once as an input field.
func (t *Translator) validateFieldReference(fd protoreflect.FieldDescriptor) *referenceInfo {
	full := string(fd.FullName())
	if info, ok := t.references[full]; ok {
		return info
	}
	info := &referenceInfo{}
	t.references[full] = info

	fed := t.fieldOptions(fd).GetFederation()
	if fed == nil || fed.GetReference() == nil {
		return info
	}
	info.present = true
	ref := fed.GetReference()
	info.opts = ref
	valid := true
	report := func(format string, args ...any) {
		valid = false
		t.addError(full, format, args...)
	}
	if ref.GetType() == "" {
		report("%s: reference type is required; set (graphql.field).federation.reference.type to the referenced GraphQL object type name", full)
	} else if reason := invalidGraphQLNameReason(ref.GetType()); reason != "" {
		report("%s: GraphQL type name %q %s; set (graphql.field).federation.reference.type to a valid GraphQL object type name", full, ref.GetType(), reason)
	}
	if ref.GetKey() == "" {
		report("%s: reference key is required; set (graphql.field).federation.reference.key to the referenced entity's key field name", full)
	} else if reason := invalidGraphQLNameReason(ref.GetKey()); reason != "" {
		report("%s: GraphQL field name %q %s; set (graphql.field).federation.reference.key to a valid GraphQL field name", full, ref.GetKey(), reason)
	}
	if ref.GetName() == "" {
		report("%s: reference name is required; set (graphql.field).federation.reference.name to the GraphQL field name that replaces this field", full)
	} else if reason := invalidGraphQLNameReason(ref.GetName()); reason != "" {
		report("%s: GraphQL field name %q %s; set (graphql.field).federation.reference.name to a valid GraphQL field name", full, ref.GetName(), reason)
	}
	if fd.IsMap() || !isBatchKeyKind(fd.Kind()) {
		report("%s: reference field must have proto type string or 32/64-bit integer; use a string or integer field to hold the key", full)
	}
	if od := fd.ContainingOneof(); od != nil && !od.IsSynthetic() {
		report("%s: a reference cannot be set on a oneof member; move the field out of the oneof or remove (graphql.field).federation.reference", full)
	}
	if parent, ok := fd.Parent().(protoreflect.MessageDescriptor); ok {
		for _, key := range t.objectTypeOptions(parent).GetFederation().GetKey() {
			if key == string(fd.Name()) {
				report("%s: a reference cannot be set on the entity key field; remove (graphql.field).federation.reference from the key field", full)
				break
			}
		}
	}
	info.valid = valid
	return info
}

func (t *Translator) referenceField(fd protoreflect.FieldDescriptor, ref *graphqlpb.GraphqlReferenceOptions) *ir.Field {
	nullable := t.fieldOptions(fd).GetOutputNullability() != graphqlpb.Nullability_NON_NULL
	field := &ir.Field{
		Name:              ref.GetName(),
		Description:       description(fd),
		DeprecationReason: t.deprecationReason(fd),
		Type: ir.TypeRef{
			Name:     ref.GetType(),
			Kind:     ir.KindObject,
			List:     fd.IsList(),
			Nullable: nullable,
		},
		Source: ir.FieldSource{Reference: &ir.ReferenceSource{
			Number: int32(fd.Number()),
			Key:    ref.GetKey(),
		}},
	}
	t.pendingReferences = append(t.pendingReferences, &pendingReference{fd: fd, field: field, ref: ref})
	return field
}

func (t *Translator) resolvePendingReferences() {
	if t.referencesResolved {
		return
	}
	t.referencesResolved = true
	for _, pr := range t.pendingReferences {
		fd := pr.fd
		fieldFull := string(fd.FullName())
		typeName := pr.ref.GetType()

		var matches []*ir.Object
		for _, o := range t.objects {
			if o.Message != "" && o.Name == typeName {
				matches = append(matches, o)
			}
		}
		if len(matches) > 1 {
			// Duplicate GraphQL type names are reported by collision checks.
			continue
		}
		if len(matches) == 1 {
			obj := matches[0]
			ek := t.entityKeys[obj.Message]
			if ek != nil && ek.declared && !ek.valid {
				// The key declaration error is already reported on the entity.
				continue
			}
			if len(obj.Key) == 0 {
				t.addError(fieldFull, "%s: reference target type %q is not a federation entity in this service; add (graphql.object_type).federation.key to the entity message, or point the reference at a type from another subgraph", fieldFull, typeName)
				continue
			}
			if t.service != "" && !t.lookupClaimed[obj.Message] {
				// Missing or invalid lookup fields are reported by the
				// entity/service check or by the RPC's own errors.
				continue
			}
			if pr.ref.GetKey() != obj.Key[0] {
				t.addError(fieldFull, "%s: reference key %q does not match the federation key %q of entity type %q; set (graphql.field).federation.reference.key to %q", fieldFull, pr.ref.GetKey(), obj.Key[0], typeName, obj.Key[0])
				continue
			}
			if ek != nil && ek.valid && fd.Kind() != ek.fd.Kind() {
				t.addError(fieldFull, "%s: reference field has proto kind %s, but the key field %s of entity type %q has proto kind %s; use matching proto kinds", fieldFull, fd.Kind(), ek.fd.Name(), typeName, ek.fd.Kind())
			}
			continue
		}

		if category, ok := reservedTypeNames[typeName]; ok {
			t.addError(fieldFull, "%s: reference type %q collides with a %s; rename the referenced type or remove the reference", fieldFull, typeName, category)
			continue
		}
		if kind := t.nonObjectTypeKind(typeName); kind != "" {
			t.addError(fieldFull, "%s: reference type %q is a GraphQL %s in this service, not an object type; point the reference at an object type from another subgraph or an entity resolved by this service", fieldFull, typeName, kind)
			continue
		}
		typ, ok := t.referenceKeyType(fd)
		if !ok {
			continue
		}
		t.addOtherKeyDecl(typeName, "reference "+fieldFull, pr.ref.GetKey(), typ, fd)
	}
}

func (t *Translator) referenceKeyType(fd protoreflect.FieldDescriptor) (ir.TypeRef, bool) {
	name, kind, ok := t.resolveObjectFieldType(fd)
	if !ok {
		return ir.TypeRef{}, false
	}
	return ir.TypeRef{Name: name, Kind: kind}, true
}

// otherKeyFieldError reports why fd cannot carry a key value for a binding to
// a type from another subgraph.
func (t *Translator) otherKeyFieldError(ref string, fd protoreflect.FieldDescriptor, batch bool) string {
	if batch {
		if !fd.IsList() || fd.IsMap() || !isBatchKeyKind(fd.Kind()) {
			return fmt.Sprintf("%s: binding request field %s for a batch RPC on a type from another subgraph must be batch.key_field, a repeated string or 32/64-bit integer field; bind batch.key_field", ref, fd.FullName())
		}
		return ""
	}
	if fd.IsList() || fd.IsMap() {
		return fmt.Sprintf("%s: binding request field %s for a type from another subgraph must be a single (non-repeated) string or 32/64-bit integer field; use a batch RPC for repeated keys", ref, fd.FullName())
	}
	if !isBatchKeyKind(fd.Kind()) {
		return fmt.Sprintf("%s: binding request field %s for a type from another subgraph must have proto type string or 32/64-bit integer, got %s", ref, fd.FullName(), fd.Kind())
	}
	return ""
}

func (t *Translator) bindingKeyType(fd protoreflect.FieldDescriptor) (ir.TypeRef, bool) {
	name, kind, ok := t.resolveInputFieldType(fd)
	if !ok {
		return ir.TypeRef{}, false
	}
	return ir.TypeRef{Name: name, Kind: kind}, true
}

func (t *Translator) otherObject(name string) *otherSubgraphObject {
	if ot, ok := t.otherObjects[name]; ok {
		return ot
	}
	ot := &otherSubgraphObject{
		name: name,
		obj:  &ir.Object{Name: name},
	}
	t.otherObjects[name] = ot
	return ot
}

func (t *Translator) addOtherKeyDecl(typeName, origin, keyName string, typ ir.TypeRef, fd protoreflect.FieldDescriptor) {
	ot := t.otherObject(typeName)
	ot.decls = append(ot.decls, keyDecl{origin: origin, name: keyName, typ: typ, fd: fd})
}

func (t *Translator) nonObjectTypeKind(name string) string {
	for _, in := range t.inputs {
		if in.Name == name {
			return "input type"
		}
	}
	for _, in := range t.oneofInputs {
		if in.Name == name {
			return "input type"
		}
	}
	for _, e := range t.enums {
		if e.Name == name {
			return "enum type"
		}
	}
	for _, u := range t.unions {
		if u.Name == name {
			return "union type"
		}
	}
	if isBuiltinScalar(name) || t.usedScalars[name] || t.isScalarName(name) {
		return "scalar type"
	}
	return ""
}

func keyTypeString(t ir.TypeRef) string {
	if t.Kind == "" {
		return t.Name
	}
	return fmt.Sprintf("%s (%s)", t.Name, t.Kind)
}

func describeKeyDecls(decls []keyDecl) string {
	parts := make([]string, 0, len(decls))
	for _, d := range decls {
		parts = append(parts, fmt.Sprintf("%s declares key %q with type %s", d.origin, d.name, keyTypeString(d.typ)))
	}
	return strings.Join(parts, "; ")
}

func describeKeyProtoDecls(decls []keyDecl) string {
	parts := make([]string, 0, len(decls))
	for _, d := range decls {
		field := "<unknown>"
		kind := "<unknown>"
		if d.fd != nil {
			field = string(d.fd.FullName())
			kind = d.fd.Kind().String()
		}
		parts = append(parts, fmt.Sprintf("%s has proto kind %s on %s", d.origin, kind, field))
	}
	return strings.Join(parts, "; ")
}

func sameKeyType(a, b ir.TypeRef) bool {
	return a.Name == b.Name && a.Kind == b.Kind
}

func (t *Translator) finalizeOtherObjects() {
	if t.otherFinalized {
		return
	}
	t.otherFinalized = true
	names := make([]string, 0, len(t.otherObjects))
	for name := range t.otherObjects {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		ot := t.otherObjects[name]
		if len(ot.decls) == 0 {
			continue
		}
		decls := append([]keyDecl(nil), ot.decls...)
		sort.SliceStable(decls, func(i, j int) bool {
			if decls[i].origin != decls[j].origin {
				return decls[i].origin < decls[j].origin
			}
			if decls[i].name != decls[j].name {
				return decls[i].name < decls[j].name
			}
			return keyTypeString(decls[i].typ) < keyTypeString(decls[j].typ)
		})
		namesSet := map[string]bool{}
		for _, d := range decls {
			namesSet[d.name] = true
		}
		if len(namesSet) > 1 {
			t.addError(name, "%s: conflicting federation key field names for type %q: %s; make (graphql.field).federation.reference.key and resolvers.bindings.parent_field agree on one key field name", name, name, describeKeyDecls(decls))
			continue
		}
		keyName := decls[0].name
		typeConflict := false
		for _, d := range decls[1:] {
			if !sameKeyType(decls[0].typ, d.typ) {
				typeConflict = true
				break
			}
		}
		if typeConflict {
			t.addError(name, "%s: conflicting federation key types for key %q on type %q: %s; make the fields carrying the key map to the same GraphQL type (for example, set (graphql.field).id = true consistently)", name, keyName, name, describeKeyDecls(decls))
			continue
		}
		protoConflict := false
		if decls[0].fd != nil {
			baseKind := decls[0].fd.Kind()
			for _, d := range decls[1:] {
				if d.fd == nil || d.fd.Kind() != baseKind {
					protoConflict = true
					break
				}
			}
		}
		if protoConflict {
			t.addError(name, "%s: conflicting proto kinds for key %q on type %q: %s; use matching proto kinds for the fields carrying the key", name, keyName, name, describeKeyProtoDecls(decls))
			continue
		}
		keyType := decls[0].typ
		var carry ir.KeySource
		for _, d := range decls {
			if d.fd == nil {
				continue
			}
			md, ok := d.fd.Parent().(protoreflect.MessageDescriptor)
			if !ok {
				continue
			}
			carry = ir.KeySource{Message: string(md.FullName()), Number: int32(d.fd.Number())}
			break
		}
		ot.obj.Key = []string{keyName}
		ot.obj.Shareable = false
		if t.apollo2Dialect() {
			ot.obj.Resolvable = ot.extended
		}
		ot.obj.Fields = []*ir.Field{{
			Name:   keyName,
			Type:   ir.TypeRef{Name: keyType.Name, Kind: keyType.Kind},
			Source: ir.FieldSource{Key: &carry},
		}}
	}
}

func (t *Translator) allObjects() []*ir.Object {
	out := make([]*ir.Object, 0, len(t.objects)+len(t.otherObjects))
	for _, o := range t.objects {
		out = append(out, o)
	}
	for _, ot := range t.otherObjects {
		if ot.obj != nil {
			out = append(out, ot.obj)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Message < out[j].Message
	})
	return out
}

// validateBatchFields checks the fields referenced by (graphql.rpc).batch.
// It is shared by object-field batch RPCs and batch lookup RPCs.
func (t *Translator) validateBatchFields(ref string, request, response protoreflect.MessageDescriptor, b *graphqlpb.GraphqlRpcBatchOptions, report func(string, ...any)) (keyFd, entityFd, entityKeyFd protoreflect.FieldDescriptor) {
	if b.GetKeyField() == "" {
		report("%s: batch.key_field is required; set (graphql.rpc).batch.key_field to a repeated string or 32/64-bit integer field on the request", ref)
	}
	if b.GetEntityField() == "" {
		report("%s: batch.entity_field is required; set (graphql.rpc).batch.entity_field to a repeated message field on the response", ref)
	}
	if b.GetEntityKey() == "" {
		report("%s: batch.entity_key is required; set (graphql.rpc).batch.entity_key to a non-repeated scalar field on the entity message", ref)
	}
	if b.GetKeyField() != "" {
		candidate := fieldByName(request, b.GetKeyField())
		if candidate == nil {
			report("%s: batch.key_field %q is not a field on request message %s; set batch.key_field to a repeated string or 32/64-bit integer field on the request", ref, b.GetKeyField(), request.FullName())
		} else if !candidate.IsList() || candidate.IsMap() {
			report("%s: batch.key_field %q on %s must be a repeated scalar field; set batch.key_field to a repeated string or 32/64-bit integer field", ref, b.GetKeyField(), request.FullName())
		} else if !isBatchKeyKind(candidate.Kind()) {
			report("%s: batch.key_field %q on %s has unsupported element type %s; use a repeated string or 32/64-bit integer field (wrapper message types are not supported)", ref, b.GetKeyField(), request.FullName(), candidate.Kind())
		} else {
			keyFd = candidate
		}
	}
	var entityMsg protoreflect.MessageDescriptor
	if b.GetEntityField() != "" {
		ef := fieldByName(response, b.GetEntityField())
		if ef == nil {
			report("%s: batch.entity_field %q is not a field on response message %s; set batch.entity_field to a repeated message field on the response", ref, b.GetEntityField(), response.FullName())
		} else if !ef.IsList() || ef.IsMap() || (ef.Kind() != protoreflect.MessageKind && ef.Kind() != protoreflect.GroupKind) {
			report("%s: batch.entity_field %q on %s must be a repeated message field; set batch.entity_field to one", ref, b.GetEntityField(), response.FullName())
		} else if t.isIgnoredOutputField(ef) {
			report("%s: batch.entity_field %q on %s must be an output field; remove the ignore or Input only behavior from the field", ref, b.GetEntityField(), response.FullName())
		} else {
			if t.fieldOptions(ef).GetSkipResolver() {
				t.addSkipResolverError(ef, false)
			}
			entityFd = ef
			entityMsg = ef.Message()
		}
	}
	if b.GetEntityKey() != "" && entityMsg != nil {
		ek := fieldByName(entityMsg, b.GetEntityKey())
		if ek == nil {
			report("%s: batch.entity_key %q is not a field on entity message %s; set batch.entity_key to a non-repeated scalar field matching batch.key_field", ref, b.GetEntityKey(), entityMsg.FullName())
		} else if ek.IsList() || ek.IsMap() {
			report("%s: batch.entity_key %q on %s must not be repeated; set batch.entity_key to a single key field", ref, b.GetEntityKey(), entityMsg.FullName())
		} else if !isBatchKeyKind(ek.Kind()) {
			report("%s: batch.entity_key %q on %s must have a scalar proto kind (string or 32/64-bit integer), got %s; wrapper message types are not supported", ref, b.GetEntityKey(), entityMsg.FullName(), ek.Kind())
		} else if keyFd != nil && ek.Kind() != keyFd.Kind() {
			report("%s: batch.entity_key %q on %s has proto kind %s, but batch.key_field %q has element kind %s; make the proto kinds match", ref, b.GetEntityKey(), entityMsg.FullName(), ek.Kind(), b.GetKeyField(), keyFd.Kind())
		} else {
			entityKeyFd = ek
		}
	}
	return keyFd, entityFd, entityKeyFd
}

// batchEntityMessage returns the entity message named by batch.entity_field
// when that field is a repeated message, even if the field itself is not
// exposed as an output field.
func batchEntityMessage(response protoreflect.MessageDescriptor, entityField string) protoreflect.MessageDescriptor {
	ef := fieldByName(response, entityField)
	if ef == nil || !ef.IsList() || ef.IsMap() {
		return nil
	}
	if ef.Kind() != protoreflect.MessageKind && ef.Kind() != protoreflect.GroupKind {
		return nil
	}
	return ef.Message()
}

func translateObjectField(o *ir.Object, name string) *ir.Field {
	for _, f := range o.Fields {
		if f.Name == name {
			return f
		}
	}
	return nil
}

func formatTypeRef(t ir.TypeRef) string {
	name := t.Name
	if t.List {
		name = "[" + name + "!]"
	}
	if !t.Nullable {
		name += "!"
	}
	return name
}

func formatArguments(args []*ir.Argument) string {
	if len(args) == 0 {
		return "0 arguments"
	}
	parts := make([]string, 0, len(args))
	for _, a := range args {
		parts = append(parts, a.Name+": "+formatTypeRef(a.Type))
	}
	return fmt.Sprintf("%d arguments (%s)", len(args), strings.Join(parts, ", "))
}

// lookupTargetForMessage validates that md is an entity of this service and
// returns the object type and key field that a lookup of md must match.
func (t *Translator) lookupTargetForMessage(ref string, md protoreflect.MessageDescriptor) (*lookupTarget, bool) {
	full := string(md.FullName())
	ek := t.entityKey(md)
	if !ek.declared {
		t.addError(ref, "%s: a lookup field must return an entity of this service; declare (graphql.object_type).federation.key on message %s or return an entity message", ref, full)
		return nil, false
	}
	if !ek.valid {
		return nil, false
	}
	refType, ok := t.AddOutputMessage(md)
	if !ok {
		return nil, false
	}
	if refType.Kind != ir.KindObject {
		t.addError(ref, "%s: a lookup field must return a single entity object of this service; message %s becomes a GraphQL %s type %q, not an object type; remove the scalar mapping or squash_union option from the message or return an entity message", ref, full, refType.Kind, refType.Name)
		return nil, false
	}
	obj := t.objects[full]
	if obj == nil || len(obj.Key) != 1 {
		return nil, false
	}
	keyName := obj.Key[0]
	keyField := translateObjectField(obj, keyName)
	if keyField == nil {
		return nil, false
	}
	if keyField.Type.Kind != ir.KindScalar {
		t.addError(ref, "%s: key field %q of entity type %q must have a scalar type for a lookup argument", ref, keyName, obj.Name)
		return nil, false
	}
	return &lookupTarget{
		message: md,
		obj:     obj,
		keyName: keyName,
		keyType: ir.TypeRef{Name: keyField.Type.Name, Kind: keyField.Type.Kind},
		keyFD:   ek.fd,
	}, true
}

func (t *Translator) validateLookupArgument(ref string, args []*ir.Argument, target *lookupTarget, request protoreflect.MessageDescriptor) bool {
	if len(args) == 1 {
		a := args[0]
		if a.Name == target.keyName && a.Type.Name == target.keyType.Name && a.Type.Kind == target.keyType.Kind && !a.Type.List {
			var requestFD protoreflect.FieldDescriptor
			if request != nil && a.RequestField != 0 {
				requestFD = request.Fields().ByNumber(protoreflect.FieldNumber(a.RequestField))
			}
			if requestFD != nil && target.keyFD != nil && requestFD.Kind() != target.keyFD.Kind() {
				t.addError(ref, "%s: lookup argument %q on request field %s has proto kind %s, but key field %s of entity type %q has proto kind %s; use matching proto kinds", ref, target.keyName, requestFD.FullName(), requestFD.Kind(), target.keyFD.FullName(), target.obj.Name, target.keyFD.Kind())
				return false
			}
			if !a.Type.Nullable {
				return true
			}
			deprecated := a.DeprecationReason != ""
			deprecationRemovalFixes := false
			deprecationSource := "the request field"
			if deprecated && requestFD != nil {
				deprecationRemovalFixes = t.isRequiredField(requestFD, inputNullability)
				deprecationSource = t.deprecationSourceDescription(requestFD)
			}
			switch {
			case deprecated && deprecationRemovalFixes:
				t.addError(ref, "%s: lookup argument %q must be non-null with type %s matching key field %q of entity type %q, found %s; remove deprecation from %s", ref, target.keyName, formatTypeRef(target.keyType), target.keyName, target.obj.Name, formatArguments(args), deprecationSource)
			case deprecated:
				t.addError(ref, "%s: lookup argument %q must be non-null with type %s matching key field %q of entity type %q, found %s; remove deprecation from %s, then remove \"optional\" from the request field or set (graphql.field).input_nullability = NON_NULL", ref, target.keyName, formatTypeRef(target.keyType), target.keyName, target.obj.Name, formatArguments(args), deprecationSource)
			default:
				t.addError(ref, "%s: lookup argument %q must be non-null with type %s matching key field %q of entity type %q, found %s; remove \"optional\" from the request field or set (graphql.field).input_nullability = NON_NULL", ref, target.keyName, formatTypeRef(target.keyType), target.keyName, target.obj.Name, formatArguments(args))
			}
			return false
		}
	}
	t.addError(ref, "%s: a lookup field must have exactly one argument named %q of type %s matching key field %q of entity type %q, found %s; set (graphql.field).name = %q on the request field, match (graphql.field).id and the proto type to the key field, and set (graphql.field).ignore = true on other request fields", ref, target.keyName, formatTypeRef(target.keyType), target.keyName, target.obj.Name, formatArguments(args), target.keyName)
	return false
}

func (t *Translator) deprecationSourceDescription(desc protoreflect.Descriptor) string {
	switch d := t.deprecationSource(desc).(type) {
	case protoreflect.FileDescriptor:
		return fmt.Sprintf("file %q", d.Path())
	case protoreflect.MessageDescriptor:
		return "message " + string(d.FullName())
	case protoreflect.FieldDescriptor:
		return "field " + string(d.FullName())
	case protoreflect.EnumDescriptor:
		return "enum " + string(d.FullName())
	case protoreflect.EnumValueDescriptor:
		return "enum value " + string(d.FullName())
	case protoreflect.OneofDescriptor:
		return "oneof " + string(d.FullName())
	default:
		return "the deprecated declaration"
	}
}

func (t *Translator) recordLookupDecl(entityMsg protoreflect.MessageDescriptor, origin string) {
	if entityMsg == nil {
		return
	}
	full := string(entityMsg.FullName())
	if !t.lookupClaimed[full] {
		t.lookupClaimed[full] = true
	}
	t.lookupDecls[full] = append(t.lookupDecls[full], origin)
}

func (t *Translator) checkLookupDecls() {
	names := make([]string, 0, len(t.lookupDecls))
	for name := range t.lookupDecls {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, full := range names {
		decls := t.lookupDecls[full]
		if len(decls) < 2 {
			continue
		}
		if ek := t.entityKeys[full]; ek == nil || !ek.valid {
			continue
		}
		sorted := append([]string(nil), decls...)
		sort.Strings(sorted)
		sorted = uniqueStrings(sorted)
		if len(sorted) < 2 {
			continue
		}
		t.addError(full, "%s: entity has multiple lookup fields: %s; keep exactly one (graphql.rpc).resolvers.federation.lookup field per entity", full, strings.Join(sorted, ", "))
	}
}

func (t *Translator) checkLookupCorrespondence() {
	if t.service == "" {
		return
	}
	for _, obj := range t.objects {
		if obj.Message == "" || len(obj.Key) == 0 {
			continue
		}
		if obj.Lookup != "" || t.lookupClaimed[obj.Message] {
			continue
		}
		t.addError(obj.Message, "%s: entity %q is returned by this service but has no lookup field; add a Query resolver with (graphql.rpc).resolvers.federation.lookup = true returning %q, or replace the entity with an ID field and a reference", obj.Message, obj.Name, obj.Name)
	}
}

func (t *Translator) checkQueryPresent() {
	if t.service == "" || !t.graphqlOptions || len(t.queryFields) > 0 || t.sawQueryFields || len(t.errs) > 0 {
		return
	}
	t.addError(t.service, "%s: service has no Query fields; declare at least one resolver with parent: \"Query\" in (graphql.rpc).resolvers", t.service)
}

func lookupFieldName(typeName, keyName string) string {
	if typeName == "" || keyName == "" {
		return ""
	}
	return strings.ToLower(typeName[:1]) + typeName[1:] + "By" + strings.ToUpper(keyName[:1]) + keyName[1:]
}

// addAutoLookups appends the automatic internal lookup of each type from
// another subgraph that this service adds fields to.
func (t *Translator) addAutoLookups() {
	names := make([]string, 0, len(t.otherObjects))
	for name := range t.otherObjects {
		names = append(names, name)
	}
	sort.Strings(names)
	autoByField := map[string]string{}
	for _, name := range names {
		ot := t.otherObjects[name]
		if !ot.extended || ot.obj == nil || len(ot.obj.Key) != 1 {
			continue
		}
		obj := ot.obj
		keyName := obj.Key[0]
		keyField := translateObjectField(obj, keyName)
		if keyField == nil || keyField.Type.Kind != ir.KindScalar {
			continue
		}
		fieldName := lookupFieldName(obj.Name, keyName)
		if origin := t.queryOrigins[fieldName]; origin != "" {
			t.addError(origin, "%s: automatic lookup field %q for type %q conflicts with a Query field declared by %s; set a different (graphql.rpc).resolvers.field on the RPC so the names are unique", origin, fieldName, obj.Name, origin)
			continue
		}
		if prevType := autoByField[fieldName]; prevType != "" {
			t.addError(obj.Name, "%s: automatic lookup field %q for type %q conflicts with the automatic lookup for type %q; rename one of the types or change their key fields so the lookup names are unique", obj.Name, fieldName, obj.Name, prevType)
			continue
		}
		autoByField[fieldName] = obj.Name
		obj.Lookup = fieldName
		t.queryFields = append(t.queryFields, &ir.Field{
			Name: fieldName,
			Type: ir.TypeRef{
				Name:     obj.Name,
				Kind:     ir.KindObject,
				Nullable: true,
			},
			Args: []*ir.Argument{{
				Name: keyName,
				Type: ir.TypeRef{
					Name: keyField.Type.Name,
					Kind: keyField.Type.Kind,
				},
			}},
			Lookup:   true,
			Internal: true,
			Source:   ir.FieldSource{KeyObject: &ir.KeyObjectSource{Key: keyName}},
		})
	}
}

func (t *Translator) apollo2Dialect() bool {
	return t.federation == ir.FederationApollo2
}

// setEntityResolver records the lookup RPC of an entity for the apollo2
// dialect so _entities can resolve the entity without a Query lookup field.
func (t *Translator) setEntityResolver(j *resolverJob) {
	if j.lookupTarget == nil {
		return
	}
	er := &ir.EntityResolver{Procedure: procedureName(j.method)}
	if b := j.opts.GetBatch(); b != nil {
		if j.batchKeyField == nil || j.batchEntityField == nil || j.batchEntityKeyField == nil {
			return
		}
		er.Batch = &ir.Batch{
			KeyField:     int32(j.batchKeyField.Number()),
			EntityField:  int32(j.batchEntityField.Number()),
			EntityKey:    int32(j.batchEntityKeyField.Number()),
			MaxBatchSize: b.GetMaxBatchSize(),
		}
	} else {
		if len(j.args) != 1 {
			return
		}
		er.KeyField = j.args[0].RequestField
		er.ResponseField = j.responseField
	}
	j.lookupTarget.obj.EntityResolver = er
}

// applyFederationDialect shapes the IR for the apollo2 dialect after all
// checks have run. Validation stays identical across dialects; only the Query
// field list and the entity resolution metadata differ.
func (t *Translator) applyFederationDialect() {
	if !t.apollo2Dialect() {
		return
	}
	t.sawQueryFields = len(t.queryFields) > 0
	internalLookups := map[string]bool{}
	for _, f := range t.queryFields {
		if f.Internal {
			internalLookups[f.Name] = true
		}
	}
	for _, obj := range t.objects {
		if len(obj.Key) > 0 && obj.Message != "" {
			obj.Resolvable = true
		}
		if obj.Lookup != "" && internalLookups[obj.Lookup] {
			obj.Lookup = ""
		}
	}
	for _, ot := range t.otherObjects {
		if ot.obj != nil && ot.extended {
			ot.obj.Lookup = ""
		}
	}
	kept := t.queryFields[:0]
	for _, f := range t.queryFields {
		if f.Lookup && (f.Internal || f.Source.KeyObject != nil) {
			continue
		}
		kept = append(kept, f)
	}
	t.queryFields = kept
}

func (t *Translator) resolveOtherParent(j *resolverJob) (*ir.Object, bool) {
	ref := string(j.method.FullName())
	parent := j.resolver.GetParent()
	if reason := invalidGraphQLNameReason(parent); reason != "" {
		t.addError(ref, "%s: GraphQL type name %q %s; set resolvers.parent to a valid GraphQL object type name", ref, parent, reason)
		return nil, false
	}
	if category, ok := reservedTypeNames[parent]; ok {
		t.addError(ref, "%s: parent type %q collides with a %s; set resolvers.parent to an object type name", ref, parent, category)
		return nil, false
	}
	ot := t.otherObject(parent)
	ot.extended = true
	return ot.obj, true
}
