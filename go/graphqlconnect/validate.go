package graphqlconnect

import (
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/vektah/gqlparser/v2/ast"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

const emptyMessageFullName = "google.protobuf.Empty"

type compiled struct {
	ir     *ir.Subgraph
	schema *ast.Schema
	sdl    string
	server *connect.Server

	specs    map[string]connect.Spec
	methods  map[string]protoreflect.MethodDescriptor
	messages map[string]protoreflect.MessageDescriptor
	scalars  map[string]ScalarCodec

	objects  map[string]*ir.Object
	inputs   map[string]*ir.Input
	enums    map[string]*ir.Enum
	unions   map[string]*ir.Union
	query    map[string]*ir.Field
	mutation map[string]*ir.Field

	entityByName map[string]*ir.Object
	hasEntities  bool
}

type descriptorIndex struct {
	messages map[string]protoreflect.MessageDescriptor
	enums    map[string]protoreflect.EnumDescriptor
}

type mountValidator struct {
	server     *connect.Server
	irDoc      *ir.Subgraph
	opts       options
	scalars    map[string]ScalarCodec
	specs      map[string]connect.Spec
	methods    map[string]protoreflect.MethodDescriptor
	index      *descriptorIndex
	objects    map[string]*ir.Object
	inputs     map[string]*ir.Input
	enums      map[string]*ir.Enum
	unions     map[string]*ir.Union
	query      map[string]*ir.Field
	mutation   map[string]*ir.Field
	errs       []error
	checkedUse map[string]bool
}

func newCompiled(server *connect.Server, sg *Subgraph, opts ...Option) (*compiled, error) {
	var parsed options
	parsed.apply(opts)
	scalars, optErrs := validateScalarOptions(parsed)
	var errs []error
	errs = append(errs, optErrs...)
	if server == nil {
		errs = append(errs, errors.New("graphqlconnect: server is nil"))
	}
	if sg == nil {
		errs = append(errs, errors.New("graphqlconnect: subgraph is nil"))
		return nil, errors.Join(errs...)
	}
	irDoc, err := ir.Decode(sg.definition)
	if err != nil {
		return nil, err
	}
	if nilErrs := checkNilIRElements(irDoc); len(nilErrs) > 0 {
		errs = append(errs, nilErrs...)
		return nil, errors.Join(errs...)
	}
	if !ir.ValidFederation(irDoc.Federation) {
		errs = append(errs, fmt.Errorf("unsupported federation dialect %q (want %q or %q)", irDoc.Federation, ir.FederationGraphQL, ir.FederationApollo2))
		return nil, errors.Join(errs...)
	}
	c := &compiled{
		ir:           irDoc,
		server:       server,
		scalars:      scalars,
		specs:        map[string]connect.Spec{},
		methods:      map[string]protoreflect.MethodDescriptor{},
		objects:      map[string]*ir.Object{},
		inputs:       map[string]*ir.Input{},
		enums:        map[string]*ir.Enum{},
		unions:       map[string]*ir.Union{},
		query:        map[string]*ir.Field{},
		mutation:     map[string]*ir.Field{},
		entityByName: map[string]*ir.Object{},
	}
	for _, o := range irDoc.Objects {
		c.objects[o.Name] = o
	}
	for _, o := range entityObjects(irDoc) {
		c.entityByName[o.Name] = o
	}
	c.hasEntities = len(c.entityByName) > 0
	for _, in := range irDoc.Inputs {
		c.inputs[in.Name] = in
	}
	for _, e := range irDoc.Enums {
		c.enums[e.Name] = e
	}
	for _, u := range irDoc.Unions {
		c.unions[u.Name] = u
	}
	for _, f := range irDoc.Query {
		c.query[f.Name] = f
	}
	for _, f := range irDoc.Mutation {
		c.mutation[f.Name] = f
	}

	v := &mountValidator{
		server:     server,
		irDoc:      irDoc,
		opts:       parsed,
		scalars:    scalars,
		specs:      c.specs,
		methods:    c.methods,
		index:      &descriptorIndex{messages: map[string]protoreflect.MessageDescriptor{}, enums: map[string]protoreflect.EnumDescriptor{}},
		objects:    c.objects,
		inputs:     c.inputs,
		enums:      c.enums,
		unions:     c.unions,
		query:      c.query,
		mutation:   c.mutation,
		checkedUse: map[string]bool{},
	}
	if server != nil {
		for spec := range server.Specs() {
			c.specs[spec.Procedure] = spec
		}
		v.checkProcedures()
		v.buildIndex()
		c.messages = v.index.messages
	}
	v.checkObjects()
	v.checkInputs()
	v.checkEnums()
	v.checkUnions()
	v.checkRootFields()
	v.checkReservedRuntimeNames()
	if len(irDoc.Query) == 0 && irDoc.Federation != ir.FederationApollo2 {
		v.addError("subgraph has no Query fields; declare at least one Query field")
	}
	v.checkTypeRefs()
	v.checkScalarList()
	errs = append(errs, v.errs...)

	schema, printed, schemaErr := buildSchema(irDoc)
	if schemaErr != nil {
		errs = append(errs, schemaErr)
	} else {
		c.schema = schema
		c.sdl = printed
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return c, nil
}

func validateScalarOptions(o options) (map[string]ScalarCodec, []error) {
	scalars := map[string]ScalarCodec{}
	seen := map[string]bool{}
	var errs []error
	for i, sc := range o.scalars {
		pos := i + 1
		invalid := false
		switch {
		case sc.name == "":
			errs = append(errs, fmt.Errorf("WithScalar (option %d): scalar name is empty", pos))
			invalid = true
		case isBuiltinScalar(sc.name):
			errs = append(errs, fmt.Errorf("WithScalar(%q): %q is a built-in scalar and cannot be registered", sc.name, sc.name))
			invalid = true
		}
		if seen[sc.name] {
			errs = append(errs, fmt.Errorf("WithScalar(%q): duplicate scalar registration", sc.name))
			invalid = true
		}
		if isNilCodec(sc.codec) && sc.name != "" {
			errs = append(errs, fmt.Errorf("WithScalar(%q): codec is nil", sc.name))
			invalid = true
		}
		if sc.name != "" {
			seen[sc.name] = true
		}
		if !invalid {
			scalars[sc.name] = sc.codec
		}
	}
	return scalars, errs
}

func (v *mountValidator) addError(format string, args ...any) {
	v.errs = append(v.errs, fmt.Errorf(format, args...))
}

func (v *mountValidator) checkProcedures() {
	var procs []string
	add := func(proc string) {
		for _, existing := range procs {
			if existing == proc {
				return
			}
		}
		procs = append(procs, proc)
	}
	addFields := func(fields []*ir.Field) {
		for _, f := range fields {
			if f.Source.RPC != nil {
				add(f.Source.RPC.Procedure)
			}
		}
	}
	addFields(v.irDoc.Query)
	addFields(v.irDoc.Mutation)
	for _, o := range v.irDoc.Objects {
		addFields(o.Fields)
		if o.EntityResolver != nil {
			add(o.EntityResolver.Procedure)
		}
	}
	for _, proc := range procs {
		spec, ok := v.specs[proc]
		if !ok {
			v.addError("procedure %q is not registered on the Connect server", proc)
			continue
		}
		md, ok := spec.Schema.(protoreflect.MethodDescriptor)
		if !ok || md == nil {
			v.addError("procedure %q: Spec.Schema is not a protoreflect.MethodDescriptor (got %T)", proc, spec.Schema)
			continue
		}
		if spec.StreamType != connect.StreamTypeUnary {
			v.addError("procedure %q: stream type %s is not supported; only unary RPCs can back GraphQL fields", proc, spec.StreamType)
			continue
		}
		v.methods[proc] = md
	}
}

func (v *mountValidator) buildIndex() {
	seenMessages := map[string]bool{}
	seenEnums := map[string]bool{}
	var addMessage func(protoreflect.MessageDescriptor)
	addMessage = func(md protoreflect.MessageDescriptor) {
		name := string(md.FullName())
		if seenMessages[name] {
			return
		}
		seenMessages[name] = true
		v.index.messages[name] = md
		fields := md.Fields()
		for i := 0; i < fields.Len(); i++ {
			fd := fields.Get(i)
			if fd.Kind() == protoreflect.EnumKind {
				ed := fd.Enum()
				ename := string(ed.FullName())
				if !seenEnums[ename] {
					seenEnums[ename] = true
					v.index.enums[ename] = ed
				}
			}
			if fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind {
				addMessage(fd.Message())
			}
		}
	}
	// Method descriptors map iteration order is irrelevant to collected
	// errors because every reachable type is indexed the same way, but visit
	// methods in procedure order for deterministic construction.
	for _, f := range v.irDoc.Query {
		if f.Source.RPC != nil {
			if md := v.methods[f.Source.RPC.Procedure]; md != nil {
				addMessage(md.Input())
				addMessage(md.Output())
			}
		}
	}
	for _, f := range v.irDoc.Mutation {
		if f.Source.RPC != nil {
			if md := v.methods[f.Source.RPC.Procedure]; md != nil {
				addMessage(md.Input())
				addMessage(md.Output())
			}
		}
	}
	for _, o := range v.irDoc.Objects {
		for _, f := range o.Fields {
			if f.Source.RPC != nil {
				if md := v.methods[f.Source.RPC.Procedure]; md != nil {
					addMessage(md.Input())
					addMessage(md.Output())
				}
			}
		}
		if o.EntityResolver != nil {
			if md := v.methods[o.EntityResolver.Procedure]; md != nil {
				addMessage(md.Input())
				addMessage(md.Output())
			}
		}
	}
}

func (v *mountValidator) checkObjects() {
	for _, o := range v.irDoc.Objects {
		ctx := fmt.Sprintf("object type %q", o.Name)
		if v.irDoc.Federation == ir.FederationApollo2 {
			if o.EntityResolver != nil && !o.Resolvable {
				v.addError("%s: entity resolver requires resolvable = true", ctx)
			}
			if o.Message != "" && len(o.Key) == 0 {
				if o.Resolvable {
					v.addError("%s: resolvable requires a key", ctx)
				}
				if o.EntityResolver != nil {
					v.addError("%s: entity resolver requires a key", ctx)
				}
			}
			if o.Message == "" && !o.Resolvable {
				for _, f := range o.Fields {
					if f.Source.RPC != nil {
						v.addError("%s: object type from another subgraph with RPC fields must be resolvable = true", ctx)
						break
					}
				}
			}
		} else {
			if o.Resolvable {
				v.addError("%s: resolvable is only valid in the apollo2 dialect", ctx)
			}
			if o.EntityResolver != nil {
				v.addError("%s: entity resolver is only valid in the apollo2 dialect", ctx)
			}
		}
		var md protoreflect.MessageDescriptor
		if o.Message != "" && len(v.methods) > 0 {
			if found, ok := v.index.messages[o.Message]; ok {
				md = found
			} else {
				v.addError("%s: message %q is not reachable from the RPC descriptors on the server", ctx, o.Message)
			}
		}
		if o.Message == "" {
			if o.EntityResolver != nil {
				v.addError("%s: entity resolver is only valid on an object type with a message", ctx)
			}
			if len(o.Key) != 1 {
				v.addError("%s: object type defined by another subgraph must have exactly one key, got %d", ctx, len(o.Key))
			} else if kf := objectFieldByName(o, o.Key[0]); kf == nil {
				v.addError("%s: key field %q is not defined on the object type", ctx, o.Key[0])
			} else if kf.Source.Key == nil {
				v.addError("%s: key field %q must use a key source", ctx, o.Key[0])
			} else if kf.Type.Kind != ir.KindScalar || kf.Type.List {
				v.addError("%s: key field %q must have a scalar, non-list type", ctx, o.Key[0])
			}
		}
		if o.Lookup != "" {
			f := v.query[o.Lookup]
			if f == nil {
				v.addError("%s: lookup field %q named by the object type is not defined on Query", ctx, o.Lookup)
			} else {
				if !f.Lookup {
					v.addError("%s: Query field %q named by the object type is not marked as a lookup field", ctx, o.Lookup)
				}
				if f.Type.Kind != ir.KindObject || f.Type.Name != o.Name || f.Type.List || !f.Type.Nullable {
					v.addError("%s: Query field %q named by the object type must return nullable object type %q, got %s list=%t nullable=%t", ctx, o.Lookup, o.Name, f.Type.Name, f.Type.List, f.Type.Nullable)
				}
				if o.Message == "" {
					if f.Source.KeyObject == nil {
						v.addError("%s: lookup field %q for a type defined by another subgraph must use a keyObject source", ctx, o.Lookup)
					} else if len(o.Key) == 1 && f.Source.KeyObject.Key != o.Key[0] {
						v.addError("%s: keyObject source key %q does not match the key field %q of the object type", ctx, f.Source.KeyObject.Key, o.Key[0])
					}
				} else if f.Source.RPC == nil && f.Source.KeyObject == nil {
					v.addError("%s: lookup field %q must use an RPC or keyObject source", ctx, o.Lookup)
				}
			}
		}
		if v.irDoc.Federation == ir.FederationApollo2 && o.Message == "" && o.Resolvable && len(o.Key) == 1 {
			if kf := objectFieldByName(o, o.Key[0]); kf != nil && kf.Source.Key != nil {
				v.checkKeyTransportField(kf, ctx)
			}
		}
		if o.Message != "" && len(o.Key) > 0 {
			if v.irDoc.Federation == ir.FederationApollo2 {
				if o.EntityResolver == nil {
					v.addError("%s: object type with a message and key must have an entity resolver", ctx)
				} else {
					v.checkEntityResolver(o, md, ctx)
				}
			} else if o.Lookup == "" {
				v.addError("%s: object type with a message and key must declare a lookup field on Query", ctx)
			}
			if len(o.Key) != 1 {
				v.addError("%s: entity object type requires exactly one key, got %d", ctx, len(o.Key))
			} else if kf := objectFieldByName(o, o.Key[0]); kf == nil {
				v.addError("%s: entity key field %q is not defined on the object type", ctx, o.Key[0])
			} else if kf.Source.ProtoField == nil {
				v.addError("%s: entity key field %q must use a proto field source", ctx, o.Key[0])
			} else if kf.Type.Kind != ir.KindScalar || kf.Type.List {
				v.addError("%s: entity key field %q must have a scalar, non-list type", ctx, o.Key[0])
			}
		}
		for _, f := range o.Fields {
			fctx := fmt.Sprintf("%s field %q", ctx, f.Name)
			src := f.Source
			if f.Lookup {
				v.addError("%s: lookup fields must be defined on Query", fctx)
			}
			if f.Internal && !f.Lookup {
				v.addError("%s: internal requires lookup", fctx)
			}
			if src.KeyObject != nil {
				v.addError("%s: keyObject source is only valid on a Query lookup field", fctx)
			}
			if o.Message == "" {
				if src.ProtoField != nil || src.Oneof != nil || src.Reference != nil {
					v.addError("%s: field on a type defined by another subgraph cannot use a proto field, oneof, or reference source", fctx)
				}
				if src.Key != nil && len(o.Key) == 1 && f.Name != o.Key[0] {
					v.addError("%s: key source field must be the declared key field %q", fctx, o.Key[0])
				}
			} else if src.Key != nil {
				v.addError("%s: key source is only valid on a type defined by another subgraph", fctx)
			}
			if src.ProtoField != nil {
				if md != nil {
					fd := md.Fields().ByNumber(protoreflect.FieldNumber(src.ProtoField.Number))
					if fd == nil {
						v.addError("%s: proto field number %d is not found on %s", fctx, src.ProtoField.Number, o.Message)
					} else {
						v.checkTypeRef(f.Type, fd, fctx)
						v.checkScalarUsage(f.Type, fd, fctx)
					}
				}
			}
			if src.Oneof != nil {
				if f.Type.List || f.Type.Kind != ir.KindUnion {
					v.addError("%s: oneof source requires a non-list union type, got kind %s list=%t", fctx, f.Type.Kind, f.Type.List)
				}
				if md != nil {
					od := md.Oneofs().ByName(protoreflect.Name(src.Oneof.Name))
					if od == nil {
						v.addError("%s: proto oneof %q is not found on %s", fctx, src.Oneof.Name, o.Message)
					} else {
						v.checkUnionForOneof(f.Type, o, od, md, fctx)
					}
				}
			}
			if src.Reference != nil {
				v.checkReferenceField(o, md, f, fctx)
			}
			if src.Key != nil {
				if f.Type.Kind != ir.KindScalar || f.Type.List {
					v.addError("%s: key field must have a scalar, non-list type, got kind %s list=%t", fctx, f.Type.Kind, f.Type.List)
				}
				v.checkScalarUsage(f.Type, nil, fctx)
			}
			if src.RPC != nil {
				v.checkObjectRPCField(o, md, f, fctx)
			}
			if src.Noop != nil {
				if f.Type.Kind != ir.KindScalar || f.Type.Name != "Boolean" || f.Type.List {
					v.addError("%s: noop field must have Boolean type, got %s (kind %s, list=%t)", fctx, f.Type.Name, f.Type.Kind, f.Type.List)
				}
			}
			nonNil := fieldSourceCount(src)
			if nonNil == 0 {
				v.addError("%s: field has no source", fctx)
			} else if nonNil > 1 {
				v.addError("%s: field has %d sources, want exactly one", fctx, nonNil)
			}
		}
	}
}

func objectFieldByName(o *ir.Object, name string) *ir.Field {
	for _, f := range o.Fields {
		if f.Name == name {
			return f
		}
	}
	return nil
}

func isBatchKeyProtoKind(k protoreflect.Kind) bool {
	switch k {
	case protoreflect.StringKind,
		protoreflect.Int32Kind, protoreflect.Int64Kind,
		protoreflect.Uint32Kind, protoreflect.Uint64Kind,
		protoreflect.Sint32Kind, protoreflect.Sint64Kind,
		protoreflect.Fixed32Kind, protoreflect.Fixed64Kind,
		protoreflect.Sfixed32Kind, protoreflect.Sfixed64Kind:
		return true
	default:
		return false
	}
}

func protoKeyCategory(k protoreflect.Kind) string {
	switch k {
	case protoreflect.StringKind:
		return "string"
	case protoreflect.Int32Kind, protoreflect.Int64Kind,
		protoreflect.Uint32Kind, protoreflect.Uint64Kind,
		protoreflect.Sint32Kind, protoreflect.Sint64Kind,
		protoreflect.Fixed32Kind, protoreflect.Fixed64Kind,
		protoreflect.Sfixed32Kind, protoreflect.Sfixed64Kind:
		return "integer"
	default:
		return ""
	}
}

func sameKeyCategory(a, b protoreflect.Kind) bool {
	ca := protoKeyCategory(a)
	cb := protoKeyCategory(b)
	return ca != "" && ca == cb
}

type batchValidation struct {
	keyFD       protoreflect.FieldDescriptor
	entityFD    protoreflect.FieldDescriptor
	entityMsg   protoreflect.MessageDescriptor
	entityKeyFD protoreflect.FieldDescriptor
}

func (v *mountValidator) validateBatch(md protoreflect.MethodDescriptor, b *ir.Batch, ctx string) batchValidation {
	var out batchValidation
	req := md.Input()
	resp := md.Output()
	out.keyFD = req.Fields().ByNumber(protoreflect.FieldNumber(b.KeyField))
	if out.keyFD == nil {
		v.addError("%s: batch key field number %d is not found on request message %s", ctx, b.KeyField, req.FullName())
	} else if !out.keyFD.IsList() || out.keyFD.IsMap() || !isBatchKeyProtoKind(out.keyFD.Kind()) {
		v.addError("%s: batch key field %s must be a repeated string or integer field", ctx, out.keyFD.FullName())
		out.keyFD = nil
	}
	out.entityFD = resp.Fields().ByNumber(protoreflect.FieldNumber(b.EntityField))
	if out.entityFD == nil {
		v.addError("%s: batch entity field number %d is not found on response message %s", ctx, b.EntityField, resp.FullName())
	} else if !out.entityFD.IsList() || out.entityFD.IsMap() || (out.entityFD.Kind() != protoreflect.MessageKind && out.entityFD.Kind() != protoreflect.GroupKind) {
		v.addError("%s: batch entity field %s must be a repeated message field", ctx, out.entityFD.FullName())
		out.entityFD = nil
	} else {
		out.entityMsg = out.entityFD.Message()
	}
	if out.entityMsg != nil {
		msg := out.entityMsg
		out.entityKeyFD = msg.Fields().ByNumber(protoreflect.FieldNumber(b.EntityKey))
		if out.entityKeyFD == nil {
			v.addError("%s: batch entity key field number %d is not found on entity message %s", ctx, b.EntityKey, msg.FullName())
		} else if out.entityKeyFD.IsList() || out.entityKeyFD.IsMap() || !isBatchKeyProtoKind(out.entityKeyFD.Kind()) {
			v.addError("%s: batch entity key field %s must be a non-repeated string or integer field", ctx, out.entityKeyFD.FullName())
			out.entityKeyFD = nil
		}
	}
	if out.keyFD != nil && out.entityKeyFD != nil && !sameKeyCategory(out.keyFD.Kind(), out.entityKeyFD.Kind()) {
		v.addError("%s: batch key field %s and batch entity key field %s must both be strings or both be integers", ctx, out.keyFD.FullName(), out.entityKeyFD.FullName())
	}
	return out
}

func (v *mountValidator) checkReferenceField(o *ir.Object, md protoreflect.MessageDescriptor, f *ir.Field, fctx string) {
	ref := f.Source.Reference
	if f.Type.Kind != ir.KindObject {
		v.addError("%s: reference field must have an object type, got kind %s", fctx, f.Type.Kind)
	}
	target := v.objects[f.Type.Name]
	if target == nil {
		v.addError("%s: reference target type %q is not defined in the IR", fctx, f.Type.Name)
	} else if len(target.Key) != 1 || target.Key[0] != ref.Key {
		v.addError("%s: reference key %q does not match the key of object type %q", fctx, ref.Key, f.Type.Name)
	}
	if md != nil {
		fd := md.Fields().ByNumber(protoreflect.FieldNumber(ref.Number))
		if fd == nil {
			v.addError("%s: reference field number %d is not found on %s", fctx, ref.Number, o.Message)
			return
		}
		if fd.IsMap() || !isBatchKeyProtoKind(fd.Kind()) {
			v.addError("%s: reference field %s must be a string or integer field", fctx, fd.FullName())
			return
		}
		if fd.IsList() != f.Type.List {
			v.addError("%s: reference field %s repeated=%t does not match GraphQL list=%t", fctx, fd.FullName(), fd.IsList(), f.Type.List)
		}
		if target != nil && len(target.Key) == 1 {
			if keyField := objectFieldByName(target, target.Key[0]); keyField != nil {
				if keyField.Type.Kind != ir.KindScalar || keyField.Type.List {
					v.addError("%s: reference target key field %q must have a scalar, non-list type", fctx, keyField.Name)
				}
				v.checkScalarUsage(keyField.Type, fd, fctx+" reference key")
			}
		}
	}
}

func protoBindingsMatch(a, b protoreflect.FieldDescriptor) error {
	if a == nil || b == nil {
		return fmt.Errorf("field descriptor is missing")
	}
	if a.IsMap() || b.IsMap() {
		return fmt.Errorf("map fields cannot be bound")
	}
	if a.Kind() != b.Kind() {
		return fmt.Errorf("proto kind %s does not match %s", a.Kind(), b.Kind())
	}
	if a.IsList() != b.IsList() {
		return fmt.Errorf("repeated=%t does not match repeated=%t", a.IsList(), b.IsList())
	}
	switch a.Kind() {
	case protoreflect.EnumKind:
		if a.Enum().FullName() != b.Enum().FullName() {
			return fmt.Errorf("enum %s does not match %s", a.Enum().FullName(), b.Enum().FullName())
		}
	case protoreflect.MessageKind, protoreflect.GroupKind:
		if a.Message().FullName() != b.Message().FullName() {
			return fmt.Errorf("message %s does not match %s", a.Message().FullName(), b.Message().FullName())
		}
	}
	return nil
}

func (v *mountValidator) checkObjectRPCField(o *ir.Object, md protoreflect.MessageDescriptor, f *ir.Field, fctx string) {
	rpc := f.Source.RPC
	method := v.methods[rpc.Procedure]
	argFields := map[int32]string{}
	if rpc.InputArg {
		v.addError("%s: object field cannot use inputArg", fctx)
	}
	seenOneofArgs := map[string]string{}
	if method == nil {
		if rpc.InputArg {
			v.checkInputArgShape(fctx, f, nil)
		}
	} else {
		req := method.Input()
		resp := method.Output()
		if rpc.InputArg {
			v.checkInputArgShape(fctx, f, req)
		} else {
			for _, arg := range f.Args {
				actx := fmt.Sprintf("%s argument %q", fctx, arg.Name)
				if arg.Oneof != "" {
					if prev, ok := seenOneofArgs[arg.Oneof]; ok {
						v.addError("%s: oneof %q is already used by argument %q", actx, arg.Oneof, prev)
					}
					seenOneofArgs[arg.Oneof] = arg.Name
					v.checkOneofArgument(arg, actx, req)
					continue
				}
				if arg.RequestField == 0 {
					v.addError("%s: request field number 0 is not valid for an object field argument", actx)
					continue
				}
				if prev, ok := argFields[arg.RequestField]; ok {
					v.addError("%s: request field number %d is already used by argument or binding %q", actx, arg.RequestField, prev)
				}
				argFields[arg.RequestField] = fmt.Sprintf("argument %q", arg.Name)
				fd := req.Fields().ByNumber(protoreflect.FieldNumber(arg.RequestField))
				if fd == nil {
					v.addError("%s: proto field number %d is not found on request message %s", actx, arg.RequestField, req.FullName())
					continue
				}
				v.checkFlatOneofMember(actx, fd)
				v.checkTypeRef(arg.Type, fd, actx)
				v.checkScalarUsage(arg.Type, fd, actx)
			}
		}
		if rpc.Batch != nil {
			bv := v.validateBatch(method, rpc.Batch, fctx)
			if rpc.ResponseField != 0 {
				v.addError("%s: batch field cannot set responseField", fctx)
			}
			if rpc.ReturnsTrue {
				v.addError("%s: batch field cannot set returnsTrue", fctx)
			}
			if rpc.Batch.Group != f.Type.List {
				v.addError("%s: batch group=%t does not match GraphQL list=%t", fctx, rpc.Batch.Group, f.Type.List)
			}
			target := v.objects[f.Type.Name]
			if target == nil {
				v.addError("%s: object type %q is not defined in the IR", fctx, f.Type.Name)
			} else if bv.entityMsg != nil && target.Message != string(bv.entityMsg.FullName()) {
				v.addError("%s: batch entity field message %s does not match object type %q message %q", fctx, bv.entityMsg.FullName(), target.Name, target.Message)
			}
			if len(rpc.Bindings) != 1 {
				v.addError("%s: batch field requires exactly one binding, got %d", fctx, len(rpc.Bindings))
			} else if rpc.Bindings[0].RequestField != rpc.Batch.KeyField {
				v.addError("%s: batch binding request field number %d must equal batch key field number %d", fctx, rpc.Bindings[0].RequestField, rpc.Batch.KeyField)
			}
			for _, b := range rpc.Bindings {
				bctx := fmt.Sprintf("%s binding to parent field %q", fctx, b.ParentField)
				parentField := objectFieldByName(o, b.ParentField)
				if parentField == nil {
					v.addError("%s: parent field %q is not defined on object type %q", bctx, b.ParentField, o.Name)
					continue
				}
				if parentField.Source.ProtoField == nil && parentField.Source.Key == nil {
					v.addError("%s: parent field %q must use a proto field or key source", bctx, b.ParentField)
					continue
				}
				if parentField.Type.List {
					v.addError("%s: parent field %q must not be a list", bctx, b.ParentField)
				}
				if parentField.Source.ProtoField != nil && md != nil {
					pfd := md.Fields().ByNumber(protoreflect.FieldNumber(parentField.Source.ProtoField.Number))
					if pfd != nil {
						if pfd.IsList() || pfd.IsMap() {
							v.addError("%s: parent field %s must not be repeated", bctx, pfd.FullName())
						}
						if bv.keyFD != nil && !sameKeyCategory(pfd.Kind(), bv.keyFD.Kind()) {
							v.addError("%s: parent key field %s kind %s does not match batch key field %s kind %s", bctx, pfd.FullName(), pfd.Kind(), bv.keyFD.FullName(), bv.keyFD.Kind())
						}
						if bv.entityKeyFD != nil && !sameKeyCategory(pfd.Kind(), bv.entityKeyFD.Kind()) {
							v.addError("%s: parent key field %s kind %s does not match batch entity key field %s kind %s", bctx, pfd.FullName(), pfd.Kind(), bv.entityKeyFD.FullName(), bv.entityKeyFD.Kind())
						}
					}
				}
				if method != nil {
					if prev, ok := argFields[b.RequestField]; ok {
						v.addError("%s: request field number %d conflicts with %s", bctx, b.RequestField, prev)
					}
					reqFD := method.Input().Fields().ByNumber(protoreflect.FieldNumber(b.RequestField))
					if reqFD == nil {
						v.addError("%s: request field number %d is not found on request message %s", bctx, b.RequestField, method.Input().FullName())
						continue
					}
					if od := reqFD.ContainingOneof(); od != nil && !od.IsSynthetic() {
						for _, arg := range f.Args {
							if arg.Oneof == string(od.Name()) {
								v.addError("%s: bound request field %q belongs to oneof %q, which is still exposed as argument %q; remove the oneof argument or the binding", bctx, reqFD.Name(), od.Name(), arg.Name)
							}
						}
					}
					if parentField.Source.Key != nil {
						if !isBatchKeyProtoKind(reqFD.Kind()) || !reqFD.IsList() {
							v.addError("%s: request field %s must be the repeated string or integer batch key field", bctx, reqFD.FullName())
						}
						v.checkScalarUsage(parentField.Type, reqFD, bctx)
					} else if parentField.Type.Kind == ir.KindScalar {
						v.checkScalarUsage(parentField.Type, reqFD, bctx)
					}
				}
			}
			return
		}
		v.checkResponseField(fctx, rpc, resp, f.Type)
	}
	seenRequestFields := map[int32]string{}
	boundOneofs := map[protoreflect.FullName]string{}
	for _, b := range rpc.Bindings {
		bctx := fmt.Sprintf("%s binding to parent field %q", fctx, b.ParentField)
		if prev, ok := seenRequestFields[b.RequestField]; ok {
			v.addError("%s: request field number %d is already bound by %s", bctx, b.RequestField, prev)
		}
		seenRequestFields[b.RequestField] = fmt.Sprintf("binding to %q", b.ParentField)
		if prev, ok := argFields[b.RequestField]; ok {
			v.addError("%s: request field number %d conflicts with %s", bctx, b.RequestField, prev)
		}
		parentField := objectFieldByName(o, b.ParentField)
		if parentField == nil {
			v.addError("%s: parent field %q is not defined on object type %q", bctx, b.ParentField, o.Name)
			continue
		}
		if parentField.Source.ProtoField == nil && parentField.Source.Key == nil {
			v.addError("%s: parent field %q must use a proto field or key source", bctx, b.ParentField)
			continue
		}
		if method == nil {
			continue
		}
		reqFD := method.Input().Fields().ByNumber(protoreflect.FieldNumber(b.RequestField))
		if reqFD == nil {
			v.addError("%s: request field number %d is not found on request message %s", bctx, b.RequestField, method.Input().FullName())
			continue
		}
		if od := reqFD.ContainingOneof(); od != nil && !od.IsSynthetic() {
			if prev, ok := boundOneofs[od.FullName()]; ok && prev != string(reqFD.Name()) {
				v.addError("%s: field %q conflicts with another member of oneof %q; set at most one member", bctx, reqFD.Name(), od.Name())
				continue
			}
			boundOneofs[od.FullName()] = string(reqFD.Name())
			for _, arg := range f.Args {
				if arg.Oneof == string(od.Name()) {
					v.addError("%s: bound request field %q belongs to oneof %q, which is still exposed as argument %q; remove the oneof argument or the binding", bctx, reqFD.Name(), od.Name(), arg.Name)
				}
			}
		}
		if parentField.Source.ProtoField != nil {
			if md != nil {
				pfd := md.Fields().ByNumber(protoreflect.FieldNumber(parentField.Source.ProtoField.Number))
				if pfd == nil {
					v.addError("%s: proto field number %d is not found on %s", bctx, parentField.Source.ProtoField.Number, o.Message)
					continue
				}
				if err := protoBindingsMatch(pfd, reqFD); err != nil {
					v.addError("%s: parent field %s does not match request field %s: %v", bctx, pfd.FullName(), reqFD.FullName(), err)
					continue
				}
			} else if parentField.Type.List != reqFD.IsList() {
				v.addError("%s: parent field list=%t does not match request field %s repeated=%t", bctx, parentField.Type.List, reqFD.FullName(), reqFD.IsList())
			}
		} else {
			if parentField.Type.List || reqFD.IsList() || reqFD.IsMap() {
				v.addError("%s: binding a key field requires a non-repeated request field, got %s repeated=%t", bctx, reqFD.FullName(), reqFD.IsList())
				continue
			}
			if !isBatchKeyProtoKind(reqFD.Kind()) {
				v.addError("%s: request field %s for a key binding must be a string or integer field", bctx, reqFD.FullName())
				continue
			}
		}
		if parentField.Type.Kind == ir.KindScalar {
			v.checkScalarUsage(parentField.Type, reqFD, bctx)
		}
	}
}

func (v *mountValidator) checkUnionForOneof(tr ir.TypeRef, o *ir.Object, od protoreflect.OneofDescriptor, md protoreflect.MessageDescriptor, ctx string) {
	u := v.unions[tr.Name]
	if u == nil {
		v.addError("%s: union type %q is not defined in the IR", ctx, tr.Name)
		return
	}
	if u.Message != "" && u.Message != o.Message {
		v.addError("%s: union %q belongs to message %q, not %q", ctx, u.Name, u.Message, o.Message)
	}
	if u.Oneof != "" && u.Oneof != string(od.Name()) {
		v.addError("%s: union %q refers to oneof %q, not %q", ctx, u.Name, u.Oneof, od.Name())
	}
	for _, member := range u.Members {
		fd := md.Fields().ByNumber(protoreflect.FieldNumber(member.Number))
		if fd == nil {
			v.addError("%s: union %q member field number %d is not found on %s", ctx, u.Name, member.Number, o.Message)
			continue
		}
		if fd.ContainingOneof() == nil || fd.ContainingOneof().Name() != od.Name() {
			v.addError("%s: union %q member field number %d is not in oneof %q", ctx, u.Name, member.Number, od.Name())
		}
		if fd.Kind() != protoreflect.MessageKind && fd.Kind() != protoreflect.GroupKind {
			v.addError("%s: union %q member field number %d is not a message", ctx, u.Name, member.Number)
			continue
		}
		if target := v.objects[member.Type]; target != nil && target.Message != "" && target.Message != string(fd.Message().FullName()) {
			v.addError("%s: union %q member %q has message %q, but field number %d is message %q", ctx, u.Name, member.Type, target.Message, member.Number, fd.Message().FullName())
		}
	}
}

func (v *mountValidator) checkEntityResolver(o *ir.Object, md protoreflect.MessageDescriptor, ctx string) {
	er := o.EntityResolver
	rctx := ctx + " entity resolver"
	method := v.methods[er.Procedure]
	if method == nil {
		return
	}
	var keyField *ir.Field
	var keyProtoFD protoreflect.FieldDescriptor
	if len(o.Key) == 1 {
		keyField = objectFieldByName(o, o.Key[0])
		if keyField != nil && keyField.Source.ProtoField != nil && md != nil {
			keyProtoFD = md.Fields().ByNumber(protoreflect.FieldNumber(keyField.Source.ProtoField.Number))
		}
	}
	if er.Batch != nil {
		if er.KeyField != 0 || er.ResponseField != 0 {
			v.addError("%s: batch entity resolver cannot set keyField or responseField", rctx)
		}
		if er.Batch.Group {
			v.addError("%s: batch entity resolver cannot use group", rctx)
		}
		bv := v.validateBatch(method, er.Batch, rctx)
		if bv.entityMsg != nil && o.Message != "" && string(bv.entityMsg.FullName()) != o.Message {
			v.addError("%s: batch entity field message %s does not match object message %q", rctx, bv.entityMsg.FullName(), o.Message)
		}
		if keyField != nil {
			if bv.keyFD != nil {
				v.checkScalarUsage(keyField.Type, bv.keyFD, fmt.Sprintf("%s entity key field %q", rctx, keyField.Name))
			}
			if keyProtoFD != nil {
				if bv.keyFD != nil && keyProtoFD.Kind() != bv.keyFD.Kind() {
					v.addError("%s: entity key field %s kind %s does not match batch key field %s kind %s; use matching proto kinds", rctx, keyProtoFD.FullName(), keyProtoFD.Kind(), bv.keyFD.FullName(), bv.keyFD.Kind())
				}
				if bv.entityKeyFD != nil && keyProtoFD.Number() != bv.entityKeyFD.Number() {
					v.addError("%s: entity key field %s does not match batch entity key field %s", rctx, keyProtoFD.FullName(), bv.entityKeyFD.FullName())
				}
			}
		}
		return
	}
	req := method.Input()
	var reqFD protoreflect.FieldDescriptor
	if er.KeyField == 0 {
		v.addError("%s: entity resolver key field number is missing on Get-form resolver", rctx)
	} else {
		reqFD = req.Fields().ByNumber(protoreflect.FieldNumber(er.KeyField))
		if reqFD == nil {
			v.addError("%s: entity resolver key field number %d is not found on request message %s", rctx, er.KeyField, req.FullName())
		} else if reqFD.IsList() || reqFD.IsMap() || !isBatchKeyProtoKind(reqFD.Kind()) {
			v.addError("%s: entity resolver key field %s must be a single string or integer field", rctx, reqFD.FullName())
		} else if keyField != nil {
			v.checkScalarUsage(keyField.Type, reqFD, fmt.Sprintf("%s entity key field %q", rctx, keyField.Name))
			if keyProtoFD != nil && keyProtoFD.Kind() != reqFD.Kind() {
				v.addError("%s: entity key field %s kind %s does not match lookup request field %s kind %s; use matching proto kinds", rctx, keyProtoFD.FullName(), keyProtoFD.Kind(), reqFD.FullName(), reqFD.Kind())
			}
		}
	}
	rpc := &ir.RPCSource{Procedure: er.Procedure, ResponseField: er.ResponseField}
	v.checkResponseField(rctx, rpc, method.Output(), ir.TypeRef{Name: o.Name, Kind: ir.KindObject, Nullable: true})
}

var apollo2RuntimeTypeNames = map[string]bool{
	"FieldSelectionSet":    true,
	"federation__FieldSet": true,
	"link__Import":         true,
	"link__Purpose":        true,
	"_Any":                 true,
	"_Entity":              true,
	"_Service":             true,
}

var apollo2RuntimeQueryFields = map[string]bool{
	"_service":  true,
	"_entities": true,
}

func (v *mountValidator) checkReservedRuntimeNames() {
	addType := func(name, kind string) {
		if apollo2RuntimeTypeNames[name] {
			v.addError("%s type name %q is reserved for the Apollo Federation 2 runtime; rename the type", kind, name)
		}
	}
	for _, o := range v.irDoc.Objects {
		addType(o.Name, "object")
	}
	for _, in := range v.irDoc.Inputs {
		addType(in.Name, "input")
	}
	for _, e := range v.irDoc.Enums {
		addType(e.Name, "enum")
	}
	for _, u := range v.irDoc.Unions {
		addType(u.Name, "union")
	}
	for _, sc := range v.irDoc.Scalars {
		addType(sc, "scalar")
	}
	for _, f := range v.irDoc.Query {
		if apollo2RuntimeQueryFields[f.Name] {
			v.addError("query field %q is reserved for the Apollo Federation 2 runtime; rename the field", f.Name)
		}
	}
}

func (v *mountValidator) checkLookupMatchesEntityResolver(f *ir.Field, rpc *ir.RPCSource, target *ir.Object, ctx string) {
	er := target.EntityResolver
	var diffs []string
	if rpc.Procedure != er.Procedure {
		diffs = append(diffs, fmt.Sprintf("procedure %q does not match %q", rpc.Procedure, er.Procedure))
	}
	if (rpc.Batch == nil) != (er.Batch == nil) {
		form := func(batch bool) string {
			if batch {
				return "BatchGet"
			}
			return "Get"
		}
		diffs = append(diffs, fmt.Sprintf("lookup form %s does not match %s", form(rpc.Batch != nil), form(er.Batch != nil)))
	} else if rpc.Batch != nil {
		if rpc.Batch.KeyField != er.Batch.KeyField {
			diffs = append(diffs, fmt.Sprintf("batch key field %d does not match %d", rpc.Batch.KeyField, er.Batch.KeyField))
		}
		if rpc.Batch.EntityField != er.Batch.EntityField {
			diffs = append(diffs, fmt.Sprintf("batch entity field %d does not match %d", rpc.Batch.EntityField, er.Batch.EntityField))
		}
		if rpc.Batch.EntityKey != er.Batch.EntityKey {
			diffs = append(diffs, fmt.Sprintf("batch entity key field %d does not match %d", rpc.Batch.EntityKey, er.Batch.EntityKey))
		}
		if rpc.Batch.MaxBatchSize != er.Batch.MaxBatchSize {
			diffs = append(diffs, fmt.Sprintf("max batch size %d does not match %d", rpc.Batch.MaxBatchSize, er.Batch.MaxBatchSize))
		}
	} else if len(f.Args) == 1 {
		if f.Args[0].RequestField != er.KeyField {
			diffs = append(diffs, fmt.Sprintf("key request field %d does not match %d", f.Args[0].RequestField, er.KeyField))
		}
		if rpc.ResponseField != er.ResponseField {
			diffs = append(diffs, fmt.Sprintf("response field %d does not match %d", rpc.ResponseField, er.ResponseField))
		}
	}
	if len(diffs) > 0 {
		v.addError("%s: lookup field RPC does not match the entity resolver of object type %q: %s", ctx, target.Name, strings.Join(diffs, "; "))
	}
}

func (v *mountValidator) checkInputs() {
	for _, in := range v.irDoc.Inputs {
		ctx := fmt.Sprintf("input type %q", in.Name)
		var md protoreflect.MessageDescriptor
		if len(v.methods) > 0 {
			if found, ok := v.index.messages[in.Message]; ok {
				md = found
			} else {
				v.addError("%s: message %q is not reachable from the RPC descriptors on the server", ctx, in.Message)
			}
		}
		if in.OneOf {
			v.checkOneofInput(in, md, ctx)
			continue
		}
		seenOneofFields := map[string]string{}
		for _, f := range in.Fields {
			fctx := fmt.Sprintf("%s field %q", ctx, f.Name)
			if f.Oneof != "" {
				if prev, ok := seenOneofFields[f.Oneof]; ok {
					v.addError("%s: oneof %q is already used by field %q", fctx, f.Oneof, prev)
				}
				seenOneofFields[f.Oneof] = f.Name
				v.checkOneofInputField(f, in, md, fctx)
				continue
			}
			if f.Number == 0 {
				continue
			}
			if md == nil {
				continue
			}
			fd := md.Fields().ByNumber(protoreflect.FieldNumber(f.Number))
			if fd == nil {
				v.addError("%s: proto field number %d is not found on %s", fctx, f.Number, in.Message)
				continue
			}
			if od := fd.ContainingOneof(); od != nil && !od.IsSynthetic() {
				v.addError("%s: proto field %s is a member of oneof %q; oneof members must be passed through a OneOf Input Object; regenerate the generated code", fctx, fd.FullName(), od.Name())
			}
			v.checkTypeRef(f.Type, fd, fctx)
			v.checkScalarUsage(f.Type, fd, fctx)
		}
	}
}

func (v *mountValidator) checkOneofInput(in *ir.Input, md protoreflect.MessageDescriptor, ctx string) {
	if in.Oneof == "" {
		v.addError("%s: oneof name is empty", ctx)
	}
	var od protoreflect.OneofDescriptor
	if md != nil && in.Oneof != "" {
		od = md.Oneofs().ByName(protoreflect.Name(in.Oneof))
		if od == nil {
			v.addError("%s: proto oneof %q is not found on %s", ctx, in.Oneof, in.Message)
		}
	}
	for _, f := range in.Fields {
		fctx := fmt.Sprintf("%s field %q", ctx, f.Name)
		if !f.Type.Nullable {
			v.addError("%s: OneOf input field must be nullable", fctx)
		}
		if f.Type.List {
			v.addError("%s: OneOf input field must not be a list", fctx)
		}
		if md == nil {
			continue
		}
		fd := md.Fields().ByNumber(protoreflect.FieldNumber(f.Number))
		if fd == nil {
			v.addError("%s: proto field number %d is not found on %s", fctx, f.Number, in.Message)
			continue
		}
		if od != nil && (fd.ContainingOneof() == nil || fd.ContainingOneof().Name() != od.Name()) {
			v.addError("%s: proto field number %d is not a member of oneof %q", fctx, f.Number, od.Name())
		}
		v.checkTypeRef(f.Type, fd, fctx)
		v.checkScalarUsage(f.Type, fd, fctx)
	}
}

func (v *mountValidator) checkOneofInputField(f *ir.InputField, in *ir.Input, md protoreflect.MessageDescriptor, ctx string) {
	if f.Type.Kind != ir.KindInput || f.Type.List {
		v.addError("%s: oneof field requires a non-list input type, got kind %s list=%t", ctx, f.Type.Kind, f.Type.List)
		return
	}
	target := v.inputs[f.Type.Name]
	if target == nil {
		return
	}
	if !target.OneOf {
		v.addError("%s: oneof field requires a OneOf Input Object type, but %q is not", ctx, target.Name)
		return
	}
	if target.Oneof != f.Oneof {
		v.addError("%s: oneof field refers to oneof %q, but input type %q selects oneof %q", ctx, f.Oneof, target.Name, target.Oneof)
	}
	if md != nil && target.Message != in.Message {
		v.addError("%s: input type %q maps to message %q, but input %q maps to message %q", ctx, target.Name, target.Message, in.Name, in.Message)
	}
}

func (v *mountValidator) checkOneofArgument(arg *ir.Argument, ctx string, req protoreflect.MessageDescriptor) {
	if arg.RequestField != 0 {
		v.addError("%s: oneof argument must have request field number 0, got %d", ctx, arg.RequestField)
	}
	if arg.Type.Kind != ir.KindInput || arg.Type.List {
		v.addError("%s: oneof argument requires a non-list input type, got kind %s list=%t", ctx, arg.Type.Kind, arg.Type.List)
		return
	}
	target := v.inputs[arg.Type.Name]
	if target == nil {
		return
	}
	if !target.OneOf {
		v.addError("%s: oneof argument requires a OneOf Input Object type, but %q is not", ctx, target.Name)
		return
	}
	if target.Oneof != arg.Oneof {
		v.addError("%s: oneof argument refers to oneof %q, but input type %q selects oneof %q", ctx, arg.Oneof, target.Name, target.Oneof)
	}
	if req != nil && target.Message != string(req.FullName()) {
		v.addError("%s: input type %q maps to message %q, but RPC request is %q", ctx, target.Name, target.Message, req.FullName())
	}
}

func (v *mountValidator) checkFlatOneofMember(ctx string, fd protoreflect.FieldDescriptor) {
	if od := fd.ContainingOneof(); od != nil && !od.IsSynthetic() {
		v.addError("%s: proto field %s is a member of oneof %q; oneof members must be passed through a OneOf Input Object; regenerate the generated code", ctx, fd.FullName(), od.Name())
	}
}

func (v *mountValidator) checkEnums() {
	for _, e := range v.irDoc.Enums {
		ctx := fmt.Sprintf("enum %q", e.Name)
		if len(v.methods) == 0 {
			continue
		}
		ed, ok := v.index.enums[e.Enum]
		if !ok {
			v.addError("%s: enum %q is not reachable from the RPC descriptors on the server", ctx, e.Enum)
			continue
		}
		for _, val := range e.Values {
			if ed.Values().ByNumber(protoreflect.EnumNumber(val.Number)) == nil {
				v.addError("%s: value %q has number %d, which is not on %s", ctx, val.Name, val.Number, e.Enum)
			}
		}
		if e.Unspecified != nil {
			if ed.Values().ByNumber(protoreflect.EnumNumber(*e.Unspecified)) == nil {
				v.addError("%s: unspecified value number %d is not on %s", ctx, *e.Unspecified, e.Enum)
			}
		}
		for _, n := range e.Ignored {
			if ed.Values().ByNumber(protoreflect.EnumNumber(n)) == nil {
				v.addError("%s: ignored value number %d is not on %s", ctx, n, e.Enum)
			}
		}
	}
}

func (v *mountValidator) checkUnions() {
	for _, u := range v.irDoc.Unions {
		ctx := fmt.Sprintf("union %q", u.Name)
		if u.Oneof == "" {
			v.addError("%s: oneof name is empty", ctx)
		}
		for _, member := range u.Members {
			if _, ok := v.objects[member.Type]; !ok {
				v.addError("%s: member type %q is not an object type defined in the IR", ctx, member.Type)
			}
		}
		if len(v.methods) == 0 {
			continue
		}
		md, ok := v.index.messages[u.Message]
		if !ok {
			v.addError("%s: message %q is not reachable from the RPC descriptors on the server", ctx, u.Message)
			continue
		}
		if u.Oneof == "" {
			continue
		}
		od := md.Oneofs().ByName(protoreflect.Name(u.Oneof))
		if od == nil {
			v.addError("%s: proto oneof %q is not found on %s", ctx, u.Oneof, u.Message)
			continue
		}
		for _, member := range u.Members {
			fd := md.Fields().ByNumber(protoreflect.FieldNumber(member.Number))
			if fd == nil {
				v.addError("%s: member field number %d is not found on %s", ctx, member.Number, u.Message)
				continue
			}
			if fd.ContainingOneof() == nil || fd.ContainingOneof().Name() != od.Name() {
				v.addError("%s: member field number %d is not in oneof %q", ctx, member.Number, od.Name())
			}
			if fd.Kind() != protoreflect.MessageKind && fd.Kind() != protoreflect.GroupKind {
				v.addError("%s: member field number %d is not a message", ctx, member.Number)
				continue
			}
			if target := v.objects[member.Type]; target != nil && target.Message != "" && target.Message != string(fd.Message().FullName()) {
				v.addError("%s: member %q has message %q, but field number %d is message %q", ctx, member.Type, target.Message, member.Number, fd.Message().FullName())
			}
		}
	}
}

func (v *mountValidator) checkTypeRef(tr ir.TypeRef, fd protoreflect.FieldDescriptor, ctx string) {
	if fd == nil {
		return
	}
	if tr.List != fd.IsList() {
		if tr.List {
			v.addError("%s: GraphQL type is a list, but proto field is not repeated", ctx)
		} else {
			v.addError("%s: GraphQL type is not a list, but proto field is repeated", ctx)
		}
	}
	isMessage := fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind
	switch tr.Kind {
	case ir.KindScalar:
		if fd.Kind() == protoreflect.EnumKind {
			v.addError("%s: GraphQL type %q is a scalar, but proto field is an enum (%s)", ctx, tr.Name, fd.Enum().FullName())
		}
	case ir.KindEnum:
		if fd.Kind() != protoreflect.EnumKind {
			v.addError("%s: GraphQL type %q is an enum, but proto field is %s", ctx, tr.Name, fd.Kind())
			return
		}
		if e := v.enums[tr.Name]; e != nil && e.Enum != string(fd.Enum().FullName()) {
			v.addError("%s: GraphQL enum %q maps to %q, but proto field uses %q", ctx, tr.Name, e.Enum, fd.Enum().FullName())
		}
	case ir.KindObject:
		if !isMessage {
			v.addError("%s: GraphQL type %q is an object, but proto field is %s", ctx, tr.Name, fd.Kind())
			return
		}
		if o := v.objects[tr.Name]; o != nil && o.Message != "" && o.Message != string(fd.Message().FullName()) {
			v.addError("%s: GraphQL object %q maps to message %q, but proto field uses %q", ctx, tr.Name, o.Message, fd.Message().FullName())
		}
	case ir.KindUnion:
		if !isMessage {
			v.addError("%s: GraphQL type %q is a union, but proto field is %s", ctx, tr.Name, fd.Kind())
			return
		}
		if u := v.unions[tr.Name]; u != nil && u.Message != "" && u.Message != string(fd.Message().FullName()) {
			v.addError("%s: GraphQL union %q maps to message %q, but proto field uses %q", ctx, tr.Name, u.Message, fd.Message().FullName())
		}
	case ir.KindInput:
		if !isMessage {
			v.addError("%s: GraphQL type %q is an input object, but proto field is %s", ctx, tr.Name, fd.Kind())
			return
		}
		if in := v.inputs[tr.Name]; in != nil && in.Message != string(fd.Message().FullName()) {
			v.addError("%s: GraphQL input %q maps to message %q, but proto field uses %q", ctx, tr.Name, in.Message, fd.Message().FullName())
		}
	}
}

func (v *mountValidator) checkScalarUsage(tr ir.TypeRef, fd protoreflect.FieldDescriptor, ctx string) {
	if tr.Kind != ir.KindScalar {
		return
	}
	name := tr.Name
	if isBuiltinScalar(name) {
		if fd == nil {
			return
		}
		base := scalarTargetField(fd)
		if !builtinScalarAccepts(name, base) {
			v.addError("%s: proto field type %s cannot be mapped to built-in GraphQL scalar %q; map it to a custom scalar and register a codec with WithScalar", ctx, describeScalarTarget(base), name)
		}
		return
	}
	v.checkedUse[name] = true
	if _, ok := v.scalars[name]; !ok {
		v.addError("%s: custom scalar %q has no codec; register one with WithScalar(%q, ...)", ctx, name, name)
	}
}

func (v *mountValidator) checkScalarList() {
	for _, name := range v.irDoc.Scalars {
		if isBuiltinScalar(name) {
			continue
		}
		if _, ok := v.scalars[name]; !ok && !v.checkedUse[name] {
			v.addError("custom scalar %q has no codec; register one with WithScalar(%q, ...)", name, name)
		}
	}
}

func (v *mountValidator) checkRootFields() {
	check := func(kind string, fields []*ir.Field, isMutation bool) {
		for _, f := range fields {
			ctx := fmt.Sprintf("%s field %q", kind, f.Name)
			if count := fieldSourceCount(f.Source); count != 1 {
				v.addError("%s: field has %d sources, want exactly one", ctx, count)
			}
			if f.Internal && !f.Lookup {
				v.addError("%s: internal requires lookup", ctx)
			}
			if !isMutation && v.irDoc.Federation == ir.FederationApollo2 && f.Internal {
				v.addError("%s: internal lookup fields are not supported in the apollo2 dialect; remove internal", ctx)
			}
			if f.Lookup {
				if isMutation {
					v.addError("%s: lookup fields must be defined on Query", ctx)
				} else {
					v.checkLookupField(f, ctx)
				}
				continue
			}
			if f.Source.KeyObject != nil {
				if isMutation {
					v.addError("%s: keyObject source is only valid on a Query lookup field", ctx)
				} else {
					v.addError("%s: keyObject source requires lookup=true", ctx)
				}
				continue
			}
			rpc := f.Source.RPC
			if rpc == nil {
				v.addError("%s: root fields must have an RPC or keyObject source", ctx)
				continue
			}
			if len(rpc.Bindings) > 0 {
				v.addError("%s: root field RPC source cannot have bindings", ctx)
			}
			if rpc.Batch != nil {
				v.addError("%s: root field RPC source cannot have batch", ctx)
				continue
			}
			md := v.methods[rpc.Procedure]
			if md == nil {
				if rpc.InputArg {
					v.checkInputArgShape(ctx, f, nil)
				}
				continue
			}
			req := md.Input()
			resp := md.Output()
			if rpc.InputArg {
				v.checkInputArgShape(ctx, f, req)
			} else if isMutation {
				if len(f.Args) > 0 {
					v.addError("%s: mutation field arguments require inputArg", ctx)
				}
				seenOneofArgs := map[string]string{}
				for _, arg := range f.Args {
					actx := fmt.Sprintf("%s argument %q", ctx, arg.Name)
					if arg.Oneof != "" {
						if prev, ok := seenOneofArgs[arg.Oneof]; ok {
							v.addError("%s: oneof %q is already used by argument %q", actx, arg.Oneof, prev)
						}
						seenOneofArgs[arg.Oneof] = arg.Name
						v.checkOneofArgument(arg, actx, req)
						continue
					}
					if arg.RequestField == 0 {
						continue
					}
					if fd := req.Fields().ByNumber(protoreflect.FieldNumber(arg.RequestField)); fd != nil {
						v.checkFlatOneofMember(actx, fd)
					}
				}
			} else {
				seenOneofArgs := map[string]string{}
				for _, arg := range f.Args {
					actx := fmt.Sprintf("%s argument %q", ctx, arg.Name)
					if arg.Oneof != "" {
						if prev, ok := seenOneofArgs[arg.Oneof]; ok {
							v.addError("%s: oneof %q is already used by argument %q", actx, arg.Oneof, prev)
						}
						seenOneofArgs[arg.Oneof] = arg.Name
						v.checkOneofArgument(arg, actx, req)
						continue
					}
					if arg.RequestField == 0 {
						v.addError("%s: request field number 0 is not valid for a Query argument", actx)
						continue
					}
					fd := req.Fields().ByNumber(protoreflect.FieldNumber(arg.RequestField))
					if fd == nil {
						v.addError("%s: proto field number %d is not found on request message %s", actx, arg.RequestField, req.FullName())
						continue
					}
					v.checkFlatOneofMember(actx, fd)
					v.checkTypeRef(arg.Type, fd, actx)
					v.checkScalarUsage(arg.Type, fd, actx)
				}
			}
			v.checkResponseField(ctx, rpc, resp, f.Type)
		}
	}
	check("query", v.irDoc.Query, false)
	check("mutation", v.irDoc.Mutation, true)
}

func (v *mountValidator) checkLookupField(f *ir.Field, ctx string) {
	if f.Type.Kind != ir.KindObject || f.Type.List || !f.Type.Nullable {
		v.addError("%s: lookup field must return a nullable object type, got %s (kind %s, list=%t, nullable=%t)", ctx, f.Type.Name, f.Type.Kind, f.Type.List, f.Type.Nullable)
	}
	target := v.objects[f.Type.Name]
	var keyField *ir.Field
	if target == nil {
		if f.Type.Kind == ir.KindObject {
			v.addError("%s: lookup field return type %q is not defined in the IR", ctx, f.Type.Name)
		}
	} else {
		if target.Lookup != f.Name && (v.irDoc.Federation != ir.FederationApollo2 || target.Lookup != "") {
			v.addError("%s: lookup field is not named by object type %q (lookup field %q)", ctx, target.Name, target.Lookup)
		}
		if len(target.Key) != 1 {
			v.addError("%s: lookup field target object type %q must have exactly one key, got %d", ctx, target.Name, len(target.Key))
		} else if keyField = objectFieldByName(target, target.Key[0]); keyField == nil {
			v.addError("%s: lookup field target object type %q has no key field %q", ctx, target.Name, target.Key[0])
		} else if keyField.Type.Kind != ir.KindScalar || keyField.Type.List {
			v.addError("%s: lookup field target key field %q must have a scalar, non-list type", ctx, keyField.Name)
			keyField = nil
		}
	}
	if len(f.Args) != 1 {
		v.addError("%s: lookup field must have exactly one argument, got %d", ctx, len(f.Args))
	} else {
		arg := f.Args[0]
		if arg.Oneof != "" {
			v.addError("%s: lookup argument cannot be a oneof argument", ctx)
		}
		if target != nil && len(target.Key) == 1 && keyField != nil {
			if arg.Name != target.Key[0] {
				v.addError("%s: lookup argument %q must be named %q to match key field %q of object type %q", ctx, arg.Name, target.Key[0], target.Key[0], target.Name)
			}
			if arg.Type.Name != keyField.Type.Name || arg.Type.Kind != keyField.Type.Kind || arg.Type.List || arg.Type.Nullable {
				v.addError("%s: lookup argument %q must have type %s! matching key field %q of object type %q", ctx, arg.Name, keyField.Type.Name, keyField.Name, target.Name)
			}
		}
	}
	if v.irDoc.Federation == ir.FederationApollo2 && target != nil && f.Source.RPC != nil && target.EntityResolver != nil {
		v.checkLookupMatchesEntityResolver(f, f.Source.RPC, target, ctx)
	}
	switch {
	case f.Source.KeyObject != nil:
		src := f.Source.KeyObject
		if v.irDoc.Federation == ir.FederationApollo2 {
			v.addError("%s: keyObject source is not supported in the apollo2 dialect; resolve the type through _entities", ctx)
		}
		if target != nil {
			if target.Message != "" {
				v.addError("%s: keyObject source is only valid for a type defined by another subgraph", ctx)
			}
			if len(target.Key) == 1 && src.Key != target.Key[0] {
				v.addError("%s: keyObject source key %q does not match key field %q of object type %q", ctx, src.Key, target.Key[0], target.Name)
			}
		}
		if len(f.Args) == 1 {
			arg := f.Args[0]
			if src.Key != arg.Name {
				v.addError("%s: keyObject source key %q does not match lookup argument %q", ctx, src.Key, arg.Name)
			}
			if arg.RequestField != 0 {
				v.addError("%s: keyObject lookup argument must have requestField 0, got %d", ctx, arg.RequestField)
			}
			v.checkScalarUsage(arg.Type, nil, ctx+" argument \""+arg.Name+"\"")
		}
		if target != nil && len(target.Key) == 1 {
			if keyField := objectFieldByName(target, target.Key[0]); keyField != nil && keyField.Source.Key != nil {
				v.checkKeyTransportField(keyField, ctx)
			}
		}
	case f.Source.RPC != nil:
		rpc := f.Source.RPC
		md := v.methods[rpc.Procedure]
		if md == nil {
			return
		}
		if rpc.Batch != nil {
			v.checkLookupBatchRPC(f, rpc, md, target, ctx)
		} else {
			v.checkLookupGetRPC(f, rpc, md, target, ctx)
		}
	default:
		v.addError("%s: lookup field must have an RPC or keyObject source", ctx)
	}
}

func (v *mountValidator) checkKeyTransportField(keyField *ir.Field, ctx string) {
	ks := keyField.Source.Key
	if ks.Message == "" || ks.Number == 0 {
		v.addError("%s: key field %q must name the proto field carrying the key for a keyed type from another subgraph", ctx, keyField.Name)
		return
	}
	md, ok := v.index.messages[ks.Message]
	if !ok {
		v.addError("%s: key transport message %q for key field %q is not reachable from the RPC descriptors on the server", ctx, ks.Message, keyField.Name)
		return
	}
	fd := md.Fields().ByNumber(protoreflect.FieldNumber(ks.Number))
	if fd == nil {
		v.addError("%s: key transport field number %d is not found on %s for key field %q", ctx, ks.Number, ks.Message, keyField.Name)
		return
	}
	if fd.IsMap() || !isBatchKeyProtoKind(fd.Kind()) {
		v.addError("%s: key transport field %s for key field %q must be a string or integer field", ctx, fd.FullName(), keyField.Name)
		return
	}
	v.checkScalarUsage(keyField.Type, fd, fmt.Sprintf("%s key transport field %q", ctx, keyField.Name))
}

func (v *mountValidator) checkLookupGetRPC(f *ir.Field, rpc *ir.RPCSource, md protoreflect.MethodDescriptor, target *ir.Object, ctx string) {
	if len(rpc.Bindings) > 0 {
		v.addError("%s: Get lookup field cannot use bindings", ctx)
	}
	if rpc.InputArg {
		v.addError("%s: lookup field cannot use inputArg", ctx)
	}
	if rpc.ReturnsTrue {
		v.addError("%s: lookup field cannot set returnsTrue", ctx)
	}
	req := md.Input()
	if len(f.Args) == 1 && !rpc.InputArg {
		arg := f.Args[0]
		actx := fmt.Sprintf("%s argument %q", ctx, arg.Name)
		if arg.RequestField == 0 {
			v.addError("%s: request field number 0 is not valid for a lookup argument", actx)
		} else if fd := req.Fields().ByNumber(protoreflect.FieldNumber(arg.RequestField)); fd == nil {
			v.addError("%s: proto field number %d is not found on request message %s", actx, arg.RequestField, req.FullName())
		} else {
			v.checkFlatOneofMember(actx, fd)
			v.checkTypeRef(arg.Type, fd, actx)
			v.checkScalarUsage(arg.Type, fd, actx)
			if target != nil {
				if keyFD := v.entityKeyProtoField(target); keyFD != nil && fd.Kind() != keyFD.Kind() {
					v.addError("%s: request field %s has proto kind %s, but key field %s of entity type %q has proto kind %s; use matching proto kinds", actx, fd.FullName(), fd.Kind(), keyFD.FullName(), target.Name, keyFD.Kind())
				}
			}
		}
	}
	v.checkResponseField(ctx, rpc, md.Output(), f.Type)
}

func (v *mountValidator) entityKeyProtoField(target *ir.Object) protoreflect.FieldDescriptor {
	if target == nil || target.Message == "" || len(target.Key) != 1 {
		return nil
	}
	keyField := objectFieldByName(target, target.Key[0])
	if keyField == nil || keyField.Source.ProtoField == nil {
		return nil
	}
	md, ok := v.index.messages[target.Message]
	if !ok {
		return nil
	}
	return md.Fields().ByNumber(protoreflect.FieldNumber(keyField.Source.ProtoField.Number))
}

func (v *mountValidator) checkLookupBatchRPC(f *ir.Field, rpc *ir.RPCSource, md protoreflect.MethodDescriptor, target *ir.Object, ctx string) {
	if rpc.ResponseField != 0 {
		v.addError("%s: batch lookup field cannot set responseField", ctx)
	}
	if rpc.ReturnsTrue {
		v.addError("%s: batch lookup field cannot set returnsTrue", ctx)
	}
	if len(rpc.Bindings) > 0 {
		v.addError("%s: batch lookup field cannot use bindings", ctx)
	}
	if rpc.Batch.Group {
		v.addError("%s: batch lookup cannot use group", ctx)
	}
	bv := v.validateBatch(md, rpc.Batch, ctx)
	if len(f.Args) == 1 {
		arg := f.Args[0]
		actx := fmt.Sprintf("%s argument %q", ctx, arg.Name)
		if arg.RequestField != 0 {
			v.addError("%s: batch lookup argument must have requestField 0, got %d", actx, arg.RequestField)
		}
		if bv.keyFD != nil {
			v.checkScalarUsage(arg.Type, bv.keyFD, actx)
		}
	}
	if target == nil {
		return
	}
	if target.Message == "" {
		v.addError("%s: batch lookup target object type %q must be backed by a message", ctx, target.Name)
	}
	if bv.entityMsg != nil && target.Message != "" && string(bv.entityMsg.FullName()) != target.Message {
		v.addError("%s: batch entity field message %s does not match object type %q message %q", ctx, bv.entityMsg.FullName(), target.Name, target.Message)
	}
	if len(target.Key) != 1 {
		return
	}
	keyField := objectFieldByName(target, target.Key[0])
	if keyField == nil {
		return
	}
	if bv.keyFD != nil {
		v.checkScalarUsage(keyField.Type, bv.keyFD, fmt.Sprintf("%s entity key field %q", ctx, keyField.Name))
	}
	if target.Message == "" || keyField.Source.ProtoField == nil {
		return
	}
	emsg, ok := v.index.messages[target.Message]
	if !ok {
		return
	}
	pfd := emsg.Fields().ByNumber(protoreflect.FieldNumber(keyField.Source.ProtoField.Number))
	if pfd == nil {
		return
	}
	if bv.keyFD != nil && pfd.Kind() != bv.keyFD.Kind() {
		v.addError("%s: entity key field %s kind %s does not match batch key field %s kind %s; use matching proto kinds", ctx, pfd.FullName(), pfd.Kind(), bv.keyFD.FullName(), bv.keyFD.Kind())
	}
	if bv.entityKeyFD != nil && pfd.Number() != bv.entityKeyFD.Number() {
		v.addError("%s: entity key field %s does not match batch entity key field %s", ctx, pfd.FullName(), bv.entityKeyFD.FullName())
	}
}

func (v *mountValidator) checkInputArgShape(ctx string, f *ir.Field, req protoreflect.MessageDescriptor) {
	if len(f.Args) != 1 || f.Args[0].Name != "input" {
		v.addError("%s: inputArg requires exactly one argument named \"input\"", ctx)
		return
	}
	arg := f.Args[0]
	actx := fmt.Sprintf("%s argument %q", ctx, arg.Name)
	if arg.RequestField != 0 {
		v.addError("%s: inputArg argument must have requestField 0, got %d", actx, arg.RequestField)
	}
	if arg.Type.Kind != ir.KindInput || arg.Type.List {
		v.addError("%s: input argument must have a non-list input object type, got kind %s list=%t", actx, arg.Type.Kind, arg.Type.List)
		return
	}
	in := v.inputs[arg.Type.Name]
	if in == nil {
		v.addError("%s: input type %q is not defined in the IR", actx, arg.Type.Name)
		return
	}
	if req != nil && in.Message != string(req.FullName()) {
		v.addError("%s: input type %q maps to message %q, but RPC request is %q", actx, arg.Type.Name, in.Message, req.FullName())
	}
}

func (v *mountValidator) checkTypeRefs() {
	declaredScalars := map[string]bool{}
	for _, name := range v.irDoc.Scalars {
		declaredScalars[name] = true
	}
	check := func(tr ir.TypeRef, ctx string) {
		switch tr.Kind {
		case ir.KindScalar:
			if !isBuiltinScalar(tr.Name) && !declaredScalars[tr.Name] {
				v.addError("%s: scalar type %q is not declared in the IR", ctx, tr.Name)
			}
		case ir.KindEnum:
			if _, ok := v.enums[tr.Name]; !ok {
				v.addError("%s: enum type %q is not defined in the IR", ctx, tr.Name)
			}
		case ir.KindObject:
			if _, ok := v.objects[tr.Name]; !ok {
				v.addError("%s: object type %q is not defined in the IR", ctx, tr.Name)
			}
		case ir.KindUnion:
			if _, ok := v.unions[tr.Name]; !ok {
				v.addError("%s: union type %q is not defined in the IR", ctx, tr.Name)
			}
		case ir.KindInput:
			if _, ok := v.inputs[tr.Name]; !ok {
				v.addError("%s: input type %q is not defined in the IR", ctx, tr.Name)
			}
		default:
			v.addError("%s: unknown GraphQL type kind %q", ctx, tr.Kind)
		}
	}
	checkArgs := func(ctx string, args []*ir.Argument) {
		for _, a := range args {
			check(a.Type, fmt.Sprintf("%s argument %q", ctx, a.Name))
		}
	}
	for _, f := range v.irDoc.Query {
		ctx := fmt.Sprintf("query field %q", f.Name)
		check(f.Type, ctx)
		checkArgs(ctx, f.Args)
	}
	for _, f := range v.irDoc.Mutation {
		ctx := fmt.Sprintf("mutation field %q", f.Name)
		check(f.Type, ctx)
		checkArgs(ctx, f.Args)
	}
	for _, o := range v.irDoc.Objects {
		for _, f := range o.Fields {
			ctx := fmt.Sprintf("object type %q field %q", o.Name, f.Name)
			check(f.Type, ctx)
			checkArgs(ctx, f.Args)
		}
	}
	for _, in := range v.irDoc.Inputs {
		for _, f := range in.Fields {
			check(f.Type, fmt.Sprintf("input type %q field %q", in.Name, f.Name))
		}
	}
}

func (v *mountValidator) checkResponseField(ctx string, rpc *ir.RPCSource, resp protoreflect.MessageDescriptor, typ ir.TypeRef) {
	if rpc.ReturnsTrue {
		if rpc.ResponseField != 0 {
			v.addError("%s: returnsTrue cannot be combined with responseField", ctx)
		}
		if resp.FullName() != emptyMessageFullName {
			v.addError("%s: returnsTrue requires response message google.protobuf.Empty, got %s", ctx, resp.FullName())
		}
		if typ.Kind != ir.KindScalar || typ.Name != "Boolean" || typ.List || typ.Nullable {
			v.addError("%s: returnsTrue requires non-null Boolean type, got %s", ctx, typ.Name)
		}
		return
	}
	if rpc.ResponseField != 0 {
		fd := resp.Fields().ByNumber(protoreflect.FieldNumber(rpc.ResponseField))
		if fd == nil {
			v.addError("%s: response field number %d is not found on %s", ctx, rpc.ResponseField, resp.FullName())
			return
		}
		v.checkTypeRef(typ, fd, ctx)
		v.checkScalarUsage(typ, fd, ctx)
		return
	}
	if typ.Kind != ir.KindObject || typ.List {
		v.addError("%s: whole response must be a single object type, got %s", ctx, typ.Kind)
		return
	}
	o := v.objects[typ.Name]
	if o == nil {
		v.addError("%s: object type %q is not defined in the IR", ctx, typ.Name)
		return
	}
	if o.Message != string(resp.FullName()) {
		v.addError("%s: object type %q maps to message %q, but RPC response is %q", ctx, typ.Name, o.Message, resp.FullName())
	}
}

func fieldSourceCount(src ir.FieldSource) int {
	count := 0
	if src.ProtoField != nil {
		count++
	}
	if src.Oneof != nil {
		count++
	}
	if src.Reference != nil {
		count++
	}
	if src.RPC != nil {
		count++
	}
	if src.Key != nil {
		count++
	}
	if src.KeyObject != nil {
		count++
	}
	if src.Noop != nil {
		count++
	}
	return count
}

func checkNilIRElements(doc *ir.Subgraph) []error {
	var errs []error
	add := func(path string) {
		errs = append(errs, fmt.Errorf("%s is null", path))
	}
	var checkField func(path string, f *ir.Field)
	checkField = func(path string, f *ir.Field) {
		if f == nil {
			add(path)
			return
		}
		for i, a := range f.Args {
			if a == nil {
				add(fmt.Sprintf("%s.args[%d]", path, i))
			}
		}
		if f.Source.RPC != nil {
			for i, b := range f.Source.RPC.Bindings {
				if b == nil {
					add(fmt.Sprintf("%s.source.rpc.bindings[%d]", path, i))
				}
			}
		}
	}
	for i, f := range doc.Query {
		checkField(fmt.Sprintf("query[%d]", i), f)
	}
	for i, f := range doc.Mutation {
		checkField(fmt.Sprintf("mutation[%d]", i), f)
	}
	for i, o := range doc.Objects {
		if o == nil {
			add(fmt.Sprintf("objects[%d]", i))
			continue
		}
		for j, f := range o.Fields {
			checkField(fmt.Sprintf("objects[%d].fields[%d]", i, j), f)
		}
	}
	for i, in := range doc.Inputs {
		if in == nil {
			add(fmt.Sprintf("inputs[%d]", i))
			continue
		}
		for j, f := range in.Fields {
			if f == nil {
				add(fmt.Sprintf("inputs[%d].fields[%d]", i, j))
			}
		}
	}
	for i, e := range doc.Enums {
		if e == nil {
			add(fmt.Sprintf("enums[%d]", i))
			continue
		}
		for j, val := range e.Values {
			if val == nil {
				add(fmt.Sprintf("enums[%d].values[%d]", i, j))
			}
		}
	}
	for i, u := range doc.Unions {
		if u == nil {
			add(fmt.Sprintf("unions[%d]", i))
			continue
		}
		for j, m := range u.Members {
			if m == nil {
				add(fmt.Sprintf("unions[%d].members[%d]", i, j))
			}
		}
	}
	return errs
}
