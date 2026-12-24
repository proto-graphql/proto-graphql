package graphqlconnect

import (
	"errors"
	"fmt"

	"connectrpc.com/connect/v2"
	"github.com/vektah/gqlparser/v2/ast"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

const emptyMessageFullName = "google.protobuf.Empty"

type compiled struct {
	ir     *ir.Subgraph
	sdl    string
	schema *ast.Schema
	server *connect.Server

	specs   map[string]connect.Spec
	methods map[string]protoreflect.MethodDescriptor
	scalars map[string]ScalarCodec

	objects  map[string]*ir.Object
	inputs   map[string]*ir.Input
	enums    map[string]*ir.Enum
	unions   map[string]*ir.Union
	query    map[string]*ir.Field
	mutation map[string]*ir.Field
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
	c := &compiled{
		ir:       irDoc,
		server:   server,
		scalars:  scalars,
		specs:    map[string]connect.Spec{},
		methods:  map[string]protoreflect.MethodDescriptor{},
		objects:  map[string]*ir.Object{},
		inputs:   map[string]*ir.Input{},
		enums:    map[string]*ir.Enum{},
		unions:   map[string]*ir.Union{},
		query:    map[string]*ir.Field{},
		mutation: map[string]*ir.Field{},
	}
	for _, o := range irDoc.Objects {
		c.objects[o.Name] = o
	}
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
	}
	v.checkObjects()
	v.checkInputs()
	v.checkEnums()
	v.checkUnions()
	v.checkRootFields()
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
		if proc == "" {
			return
		}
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
	}
}

func (v *mountValidator) checkObjects() {
	for _, o := range v.irDoc.Objects {
		ctx := fmt.Sprintf("object type %q", o.Name)
		if len(o.Key) > 0 {
			v.addError("%s: federation entities are not yet supported (object has a key)", ctx)
		}
		if o.Message == "" {
			v.addError("%s: types defined by another subgraph are not yet supported (message is empty)", ctx)
		}
		var md protoreflect.MessageDescriptor
		if o.Message != "" && len(v.methods) > 0 {
			if found, ok := v.index.messages[o.Message]; ok {
				md = found
			} else {
				v.addError("%s: message %q is not reachable from the RPC descriptors on the server", ctx, o.Message)
			}
		}
		for _, f := range o.Fields {
			fctx := fmt.Sprintf("%s field %q", ctx, f.Name)
			src := f.Source
			if src.Reference != nil {
				v.addError("%s: reference fields are not yet supported", fctx)
			}
			if src.Key != nil {
				v.addError("%s: key fields are not yet supported", fctx)
			}
			if src.RPC != nil {
				v.addError("%s: RPC fields on object types are not yet supported", fctx)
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
				if f.Type.Kind != ir.KindUnion {
					v.addError("%s: oneof source requires a union type, got %s", fctx, f.Type.Kind)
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
			if src.Noop != nil {
			}
			nonNil := 0
			if src.ProtoField != nil {
				nonNil++
			}
			if src.Oneof != nil {
				nonNil++
			}
			if src.Reference != nil {
				nonNil++
			}
			if src.RPC != nil {
				nonNil++
			}
			if src.Key != nil {
				nonNil++
			}
			if src.Noop != nil {
				nonNil++
			}
			if nonNil == 0 {
				v.addError("%s: field has no source", fctx)
			} else if nonNil > 1 {
				v.addError("%s: field has multiple sources", fctx)
			}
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
		for _, f := range in.Fields {
			if f.Number == 0 {
				continue
			}
			fctx := fmt.Sprintf("%s field %q", ctx, f.Name)
			if md == nil {
				continue
			}
			fd := md.Fields().ByNumber(protoreflect.FieldNumber(f.Number))
			if fd == nil {
				v.addError("%s: proto field number %d is not found on %s", fctx, f.Number, in.Message)
				continue
			}
			v.checkTypeRef(f.Type, fd, fctx)
			v.checkScalarUsage(f.Type, fd, fctx)
		}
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
	if tr.Kind != ir.KindScalar || fd == nil {
		return
	}
	name := tr.Name
	if isBuiltinScalar(name) {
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
			rpc := f.Source.RPC
			if rpc == nil {
				v.addError("%s: root fields must have an RPC source", ctx)
				continue
			}
			md := v.methods[rpc.Procedure]
			if md == nil {
				continue
			}
			req := md.Input()
			resp := md.Output()
			if isMutation {
				if rpc.InputArg {
					var inputArg *ir.Argument
					for _, a := range f.Args {
						if a.Name == "input" {
							inputArg = a
							break
						}
					}
					if inputArg == nil {
						v.addError("%s: mutation field with inputArg must have an argument named \"input\"", ctx)
					} else {
						actx := fmt.Sprintf("%s argument %q", ctx, inputArg.Name)
						if inputArg.Type.Kind != ir.KindInput {
							v.addError("%s: input argument must have an input object type, got %s", actx, inputArg.Type.Kind)
						} else if in := v.inputs[inputArg.Type.Name]; in == nil {
							v.addError("%s: input type %q is not defined in the IR", actx, inputArg.Type.Name)
						} else if in.Message != string(req.FullName()) {
							v.addError("%s: input type %q maps to message %q, but RPC request is %q", actx, inputArg.Type.Name, in.Message, req.FullName())
						}
					}
				} else if len(f.Args) > 0 {
					v.addError("%s: mutation field arguments require inputArg", ctx)
				}
			} else {
				for _, arg := range f.Args {
					actx := fmt.Sprintf("%s argument %q", ctx, arg.Name)
					if arg.RequestField == 0 {
						v.addError("%s: request field number 0 is not valid for a Query argument", actx)
						continue
					}
					fd := req.Fields().ByNumber(protoreflect.FieldNumber(arg.RequestField))
					if fd == nil {
						v.addError("%s: proto field number %d is not found on request message %s", actx, arg.RequestField, req.FullName())
						continue
					}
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

func (v *mountValidator) checkResponseField(ctx string, rpc *ir.RPCSource, resp protoreflect.MessageDescriptor, typ ir.TypeRef) {
	if rpc.ReturnsTrue {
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
