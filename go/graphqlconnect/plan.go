package graphqlconnect

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

type fieldSourceKind uint8

const (
	fieldSourceProtoField fieldSourceKind = iota + 1
	fieldSourceOneof
	fieldSourceReference
	fieldSourceRPC
	fieldSourceKey
	fieldSourceNoop
	fieldSourceLiteral
)

type referenceMode uint8

const (
	refLookupNone referenceMode = iota
	refLookupKeyObject
	refLookupBatch
	refLookupGet
)

// plan is built once at mount and only read during execution.
type plan struct {
	objects  map[string]*objectPlan
	inputs   map[string]*inputPlan
	enums    map[string]*enumPlan
	unions   map[string]*unionPlan
	query    map[string]*rootFieldPlan
	mutation map[string]*rootFieldPlan
	entities map[string]*entityPlan
	scalars  map[string]*scalarOutputPlan

	typePlans map[typePlanKey]*typePlan

	service *objectPlan

	typenameTypeRef  ir.TypeRef
	typenameTypePlan *typePlan
	serviceTypeRef   ir.TypeRef
	serviceTypePlan  *typePlan
	entitiesTypeRef  ir.TypeRef
	entitiesTypePlan *typePlan
}

type typePlanKey struct {
	kind ir.TypeKind
	name string
}

type typePlan struct {
	kind   ir.TypeKind
	name   string
	scalar *scalarOutputPlan
	enum   *enumPlan
	object *objectPlan
	union  *unionPlan
}

type scalarOutputPlan struct {
	name    string
	builtin bool
	codec   ScalarCodec
}

func (s *scalarOutputPlan) encode(pv protoValue) (any, error) {
	if s.builtin {
		return encodeBuiltinScalar(s.name, pv.fd, pv.v)
	}
	if s.codec == nil {
		return nil, fmt.Errorf("no codec is registered for scalar %q", s.name)
	}
	out, err := s.codec.Encode(pv.fd, pv.v)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("codec for scalar %q returned a value that cannot be encoded as JSON: %w", s.name, err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var canonical any
	if err := dec.Decode(&canonical); err != nil {
		return nil, fmt.Errorf("codec for scalar %q returned an invalid JSON value: %w", s.name, err)
	}
	return canonical, nil
}

func (p *responsePlan) readResponse(resp interface{ ProtoReflect() protoreflect.Message }, path []any) (any, *fieldError) {
	if p.returnsTrue {
		return literalValue{v: true}, nil
	}
	respMsg := resp.ProtoReflect()
	if p.responseField != 0 {
		if p.fd == nil || p.value == nil {
			return nil, &fieldError{message: prefixPath(path, fmt.Sprintf("response field number %d is not found on the received response", p.responseField))}
		}
		value := p.value
		if value.owner != nil && respMsg.Descriptor() != value.owner {
			fd := respMsg.Descriptor().Fields().ByNumber(protoreflect.FieldNumber(p.responseField))
			if fd == nil {
				return nil, &fieldError{message: prefixPath(path, fmt.Sprintf("response field number %d is not found on the received response", p.responseField))}
			}
			value = value.withField(fd, respMsg.Descriptor())
		}
		raw, err := readProtoFieldValuePlanAdapted(respMsg, value)
		if err != nil {
			return nil, &fieldError{message: prefixPath(path, err.Error())}
		}
		return raw, nil
	}
	if p.tr.Kind != ir.KindObject || p.tr.List {
		return nil, &fieldError{message: prefixPath(path, "whole response is not a single object")}
	}
	return objectValue{msg: respMsg, typeName: p.tr.Name}, nil
}

func (br *batchResponsePlan) byKey(resp proto.Message) (map[string][]protoreflect.Message, error) {
	respMsg := resp.ProtoReflect()
	entityFD := br.entityFD
	entityKeyFD := br.entityKeyFD
	desc := respMsg.Descriptor()
	if br.responseDesc != desc || entityFD == nil || entityKeyFD == nil {
		efd := desc.Fields().ByNumber(protoreflect.FieldNumber(br.entityFieldNumber))
		if efd == nil {
			return nil, fmt.Errorf("batch entity field number %d is not found on response message %s", br.entityFieldNumber, desc.FullName())
		}
		if !efd.IsList() || efd.IsMap() || (efd.Kind() != protoreflect.MessageKind && efd.Kind() != protoreflect.GroupKind) {
			return nil, fmt.Errorf("batch entity field %s is not a repeated message field", efd.FullName())
		}
		msgDesc := efd.Message()
		kfd := msgDesc.Fields().ByNumber(protoreflect.FieldNumber(br.entityKeyNumber))
		if kfd == nil {
			return nil, fmt.Errorf("batch entity key field number %d is not found on %s", br.entityKeyNumber, msgDesc.FullName())
		}
		if kfd.IsList() || kfd.IsMap() {
			return nil, fmt.Errorf("batch entity key field %s must not be repeated", kfd.FullName())
		}
		entityFD = efd
		entityKeyFD = kfd
	}
	list := respMsg.Get(entityFD).List()
	out := map[string][]protoreflect.Message{}
	for i := 0; i < list.Len(); i++ {
		m := list.Get(i).Message()
		token, err := protoKeyToken(entityKeyFD, m.Get(entityKeyFD))
		if err != nil {
			return nil, err
		}
		out[token] = append(out[token], m)
	}
	return out, nil
}

func (p *protoReadPlan) withField(fd protoreflect.FieldDescriptor, owner protoreflect.MessageDescriptor) *protoReadPlan {
	cp := *p
	cp.fd = fd
	cp.owner = owner
	cp.fdIsList = fd.IsList()
	cp.fdHasPresence = fd.HasPresence()
	cp.fdIsEnum = fd.Kind() == protoreflect.EnumKind
	cp.fdIsMessage = fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind
	cp.wrapper = false
	cp.wrapperInnerFD = nil
	if cp.fdIsMessage && isWrapperMessage(fd.Message()) {
		cp.wrapper = true
		cp.wrapperInnerFD = fd.Message().Fields().ByName("value")
	}
	return &cp
}

type enumPlan struct {
	name           string
	values         map[int32]string
	numbers        map[string]int32
	ignored        map[int32]struct{}
	hasUnspecified bool
	unspecified    int32
}

type objectPlan struct {
	ir             *ir.Object
	name           string
	messageName    string
	message        protoreflect.MessageDescriptor
	fields         map[string]*fieldPlan
	fieldList      []*fieldPlan
	key            []string
	keyField       *fieldPlan
	resolvable     bool
	lookup         string
	entityResolver *entityResolverPlan
}

type fieldPlan struct {
	ir           *ir.Field
	name         string
	tr           ir.TypeRef
	typePlan     *typePlan
	source       fieldSourceKind
	callsRPC     bool
	protoFD      protoreflect.FieldDescriptor
	protoOwner   protoreflect.MessageDescriptor
	protoNumber  int32
	read         *protoReadPlan
	oneof        *oneofPlan
	reference    *referencePlan
	rpc          *rpcCallPlan
	keyTransport *keyTransportPlan
	literal      any
}

type protoReadPlan struct {
	fd             protoreflect.FieldDescriptor
	owner          protoreflect.MessageDescriptor
	tr             ir.TypeRef
	typePlan       *typePlan
	fdIsList       bool
	fdHasPresence  bool
	fdIsEnum       bool
	fdIsMessage    bool
	wrapper        bool
	wrapperInnerFD protoreflect.FieldDescriptor
}

type unionPlan struct {
	name        string
	messageName string
	oneofName   string
	owner       protoreflect.MessageDescriptor
	od          protoreflect.OneofDescriptor
	memberTypes map[protoreflect.FieldNumber]string
	memberPlans []*objectPlan
}

type oneofPlan struct {
	name        string
	objectName  string
	owner       protoreflect.MessageDescriptor
	od          protoreflect.OneofDescriptor
	union       *unionPlan
	memberTypes map[protoreflect.FieldNumber]string
}

type keyTransportPlan struct {
	fd         protoreflect.FieldDescriptor
	errMsg     string
	conv       *inputConversionPlan
	scalarPlan *typePlan
}

type referencePlan struct {
	targetName      string
	target          *objectPlan
	targetKeyName   string
	targetKeyField  *fieldPlan
	keyType         ir.TypeRef
	keyTypePlan     *typePlan
	refKeyName      string
	targetCallsRPC  bool
	mode            referenceMode
	sourceNumber    int32
	sourceFD        protoreflect.FieldDescriptor
	sourceOwner     protoreflect.MessageDescriptor
	sourceFDIsMap   bool
	sourceFDIsList  bool
	sourceFDHasPres bool
	resolver        *entityResolverPlan
}

type entityPlan struct {
	object       *objectPlan
	keyLen       int
	keyName      string
	keyField     *fieldPlan
	keyType      ir.TypeRef
	keyTypePlan  *typePlan
	resolver     *entityResolverPlan
	keyTransport *keyTransportPlan
}

type entityResolverPlan struct {
	procedure    string
	spec         connect.Spec
	specOK       bool
	method       protoreflect.MethodDescriptor
	methodOK     bool
	requestDesc  protoreflect.MessageDescriptor
	responseDesc protoreflect.MessageDescriptor
	isBatch      bool
	batch        *entityBatchPlan
	get          *entityGetPlan
}

type entityBatchPlan struct {
	keyFieldNumber int32
	keyFD          protoreflect.FieldDescriptor
	keyConv        *inputConversionPlan
	response       *batchResponsePlan
	maxBatchSize   uint32
}

type entityGetPlan struct {
	keyFieldNumber int32
	keyFD          protoreflect.FieldDescriptor
	keyConv        *inputConversionPlan
	responseField  int32
	response       *responsePlan
}

type batchResponsePlan struct {
	responseDesc      protoreflect.MessageDescriptor
	entityFieldNumber int32
	entityKeyNumber   int32
	entityFD          protoreflect.FieldDescriptor
	entityKeyFD       protoreflect.FieldDescriptor
	responseName      string
	entityFieldName   string
	entityMsgName     string
	entityKeyName     string
	entityFDIsMessage bool
}

type rpcCallPlan struct {
	procedure    string
	spec         connect.Spec
	specOK       bool
	method       protoreflect.MethodDescriptor
	methodOK     bool
	requestDesc  protoreflect.MessageDescriptor
	responseDesc protoreflect.MessageDescriptor
	args         []*argumentPlan
	inputArgMode bool
	inputArg     *argumentPlan
	bindings     []*bindingPlan
	batch        *objectBatchPlan
	response     *responsePlan
	returnsTrue  bool
}

type argumentPlan struct {
	ir           *ir.Argument
	name         string
	tr           ir.TypeRef
	requestField int32
	oneof        string
	requestFD    protoreflect.FieldDescriptor
	conversion   *inputConversionPlan
	oneofInput   *inputPlan
	input        *inputPlan
}

type bindingPlan struct {
	requestField  int32
	objectName    string
	parentName    string
	parentField   *fieldPlan
	requestFD     protoreflect.FieldDescriptor
	parentProtoFD protoreflect.FieldDescriptor
	keyConv       *inputConversionPlan
}

type objectBatchPlan struct {
	keyFieldNumber int32
	keyFD          protoreflect.FieldDescriptor
	maxBatchSize   uint32
	group          bool
	response       *batchResponsePlan
	keyBinding     *bindingPlan
	keyParentField *fieldPlan
	keyParentConv  *inputConversionPlan
}

type responsePlan struct {
	tr             ir.TypeRef
	typePlan       *typePlan
	returnsTrue    bool
	responseField  int32
	fd             protoreflect.FieldDescriptor
	value          *protoReadPlan
	outputDescName string
}

type rootFieldPlan struct {
	field       *ir.Field
	name        string
	tr          ir.TypeRef
	typePlan    *typePlan
	lookup      bool
	rpc         *rpcCallPlan
	batchLookup *batchLookupPlan
}

type batchLookupPlan struct {
	keyFieldNumber int32
	keyFD          protoreflect.FieldDescriptor
	response       *batchResponsePlan
	maxBatchSize   uint32
	argName        string
	argConv        *inputConversionPlan
}

type inputPlan struct {
	ir           *ir.Input
	name         string
	messageName  string
	message      protoreflect.MessageDescriptor
	oneOf        bool
	oneofName    string
	fieldList    []*inputFieldPlan
	fieldsByName map[string]*inputFieldPlan
}

type inputFieldPlan struct {
	ir         *ir.InputField
	name       string
	tr         ir.TypeRef
	number     int32
	oneof      string
	fd         protoreflect.FieldDescriptor
	conv       *inputConversionPlan
	oneofInput *inputPlan
}

type inputConversionPlan struct {
	tr            ir.TypeRef
	kind          ir.TypeKind
	name          string
	fd            protoreflect.FieldDescriptor
	scalar        *scalarInputPlan
	enum          *enumPlan
	input         *inputPlan
	fdKind        string
	fdIsMessage   bool
	targetMessage protoreflect.MessageDescriptor
}

type scalarInputPlan struct {
	name           string
	builtin        bool
	builtinName    string
	codec          ScalarCodec
	builtinBaseFD  protoreflect.FieldDescriptor
	codecFD        protoreflect.FieldDescriptor
	hasWrapper     bool
	wrapperMD      protoreflect.MessageDescriptor
	wrapperInnerFD protoreflect.FieldDescriptor
}

type planBuilder struct {
	c    *compiled
	p    *plan
	errs []error
}

func buildPlan(c *compiled) (*plan, error) {
	b := &planBuilder{
		c: c,
		p: &plan{
			objects:   map[string]*objectPlan{},
			inputs:    map[string]*inputPlan{},
			enums:     map[string]*enumPlan{},
			unions:    map[string]*unionPlan{},
			query:     map[string]*rootFieldPlan{},
			mutation:  map[string]*rootFieldPlan{},
			entities:  map[string]*entityPlan{},
			scalars:   map[string]*scalarOutputPlan{},
			typePlans: map[typePlanKey]*typePlan{},
		},
	}
	b.build()
	if len(b.errs) > 0 {
		return nil, errors.Join(b.errs...)
	}
	return b.p, nil
}

func (b *planBuilder) addError(format string, args ...any) {
	b.errs = append(b.errs, fmt.Errorf(format, args...))
}

func (b *planBuilder) scalarPlan(name string) *scalarOutputPlan {
	if sp, ok := b.p.scalars[name]; ok {
		return sp
	}
	sp := &scalarOutputPlan{name: name, builtin: isBuiltinScalar(name)}
	if !sp.builtin {
		sp.codec = b.c.scalars[name]
	}
	b.p.scalars[name] = sp
	return sp
}

func (b *planBuilder) typePlanFor(tr ir.TypeRef) *typePlan {
	key := typePlanKey{kind: tr.Kind, name: tr.Name}
	if tp, ok := b.p.typePlans[key]; ok {
		return tp
	}
	tp := &typePlan{kind: tr.Kind, name: tr.Name}
	switch tr.Kind {
	case ir.KindScalar:
		tp.scalar = b.scalarPlan(tr.Name)
	case ir.KindEnum:
		tp.enum = b.p.enums[tr.Name]
	case ir.KindObject:
		tp.object = b.p.objects[tr.Name]
	case ir.KindUnion:
		tp.union = b.p.unions[tr.Name]
	}
	b.p.typePlans[key] = tp
	return tp
}

func (b *planBuilder) build() {
	for _, name := range []string{"String", "Boolean", "Int", "Float", "ID"} {
		b.scalarPlan(name)
	}
	for _, name := range b.c.ir.Scalars {
		b.scalarPlan(name)
	}

	for _, o := range b.c.ir.Objects {
		op := &objectPlan{
			ir:          o,
			name:        o.Name,
			messageName: o.Message,
			fields:      map[string]*fieldPlan{},
			key:         append([]string(nil), o.Key...),
			resolvable:  o.Resolvable,
			lookup:      o.Lookup,
		}
		if o.Message != "" {
			op.message = b.c.messages[o.Message]
			if op.message == nil && len(b.c.methods) > 0 {
				b.addError("object type %q: message %q is not reachable from the RPC descriptors on the server", o.Name, o.Message)
			}
		}
		b.p.objects[o.Name] = op
		b.typePlanFor(ir.TypeRef{Name: o.Name, Kind: ir.KindObject})
	}

	serviceObj := &objectPlan{name: "_Service", fields: map[string]*fieldPlan{}}
	b.p.objects["_Service"] = serviceObj
	b.p.service = serviceObj

	for _, e := range b.c.ir.Enums {
		ep := &enumPlan{
			name:    e.Name,
			values:  map[int32]string{},
			numbers: map[string]int32{},
			ignored: map[int32]struct{}{},
		}
		for _, val := range e.Values {
			if _, ok := ep.values[val.Number]; !ok {
				ep.values[val.Number] = val.Name
			}
			if _, ok := ep.numbers[val.Name]; !ok {
				ep.numbers[val.Name] = val.Number
			}
		}
		for _, n := range e.Ignored {
			ep.ignored[n] = struct{}{}
		}
		if e.Unspecified != nil {
			ep.hasUnspecified = true
			ep.unspecified = *e.Unspecified
		}
		b.p.enums[e.Name] = ep
		b.typePlanFor(ir.TypeRef{Name: e.Name, Kind: ir.KindEnum})
	}

	for _, u := range b.c.ir.Unions {
		up := &unionPlan{
			name:        u.Name,
			messageName: u.Message,
			oneofName:   u.Oneof,
			memberTypes: map[protoreflect.FieldNumber]string{},
		}
		for _, m := range u.Members {
			if _, ok := up.memberTypes[protoreflect.FieldNumber(m.Number)]; !ok {
				up.memberTypes[protoreflect.FieldNumber(m.Number)] = m.Type
			}
			up.memberPlans = append(up.memberPlans, b.p.objects[m.Type])
		}
		if u.Message != "" {
			if md := b.c.messages[u.Message]; md != nil && u.Oneof != "" {
				up.owner = md
				od := md.Oneofs().ByName(protoreflect.Name(u.Oneof))
				if od == nil && len(b.c.methods) > 0 {
					b.addError("union %q: proto oneof %q is not found on %s", u.Name, u.Oneof, u.Message)
				}
				up.od = od
			}
		}
		b.p.unions[u.Name] = up
		b.typePlanFor(ir.TypeRef{Name: u.Name, Kind: ir.KindUnion})
	}

	for _, in := range b.c.ir.Inputs {
		ip := &inputPlan{
			ir:           in,
			name:         in.Name,
			messageName:  in.Message,
			oneOf:        in.OneOf,
			oneofName:    in.Oneof,
			fieldsByName: map[string]*inputFieldPlan{},
		}
		if in.Message != "" {
			ip.message = b.c.messages[in.Message]
			if ip.message == nil && len(b.c.methods) > 0 {
				b.addError("input type %q: message %q is not reachable from the RPC descriptors on the server", in.Name, in.Message)
			}
		}
		b.p.inputs[in.Name] = ip
	}
	for _, in := range b.c.ir.Inputs {
		b.fillInputPlan(b.p.inputs[in.Name])
	}

	for _, o := range b.c.ir.Objects {
		b.fillObjectSkeletons(b.p.objects[o.Name])
	}
	for _, o := range b.c.ir.Objects {
		b.fillObjectRPCPlans(b.p.objects[o.Name])
	}

	for _, o := range b.c.ir.Objects {
		op := b.p.objects[o.Name]
		if o.EntityResolver != nil {
			op.entityResolver = b.buildEntityResolverPlan(op, o.EntityResolver)
		}
	}
	for _, o := range entityObjects(b.c.ir) {
		b.buildEntityPlan(b.p.objects[o.Name])
	}
	for _, o := range b.c.ir.Objects {
		op := b.p.objects[o.Name]
		for _, fp := range op.fieldList {
			if fp.source == fieldSourceReference {
				b.buildReferencePlan(op, fp)
			}
		}
	}

	for _, f := range b.c.ir.Query {
		rfp := b.buildRootFieldPlan(f, "query")
		b.p.query[f.Name] = rfp
	}
	for _, f := range b.c.ir.Mutation {
		rfp := b.buildRootFieldPlan(f, "mutation")
		b.p.mutation[f.Name] = rfp
	}

	sdlTypeRef := ir.TypeRef{Name: "String", Kind: ir.KindScalar}
	serviceObj.fieldList = append(serviceObj.fieldList, &fieldPlan{
		name:     "sdl",
		tr:       sdlTypeRef,
		typePlan: b.typePlanFor(sdlTypeRef),
		source:   fieldSourceLiteral,
		literal:  b.c.sdl,
	})
	serviceObj.fields["sdl"] = serviceObj.fieldList[0]

	b.p.serviceTypeRef = ir.TypeRef{Name: "_Service", Kind: ir.KindObject}
	b.p.serviceTypePlan = b.typePlanFor(b.p.serviceTypeRef)
	b.p.typenameTypeRef = ir.TypeRef{Name: "String", Kind: ir.KindScalar, Nullable: true}
	b.p.typenameTypePlan = b.typePlanFor(b.p.typenameTypeRef)
	b.p.entitiesTypeRef = ir.TypeRef{Name: "_Entity", Kind: ir.KindUnion, List: true}
	b.p.entitiesTypePlan = b.typePlanFor(b.p.entitiesTypeRef)
}

func (b *planBuilder) fillInputPlan(ip *inputPlan) {
	for _, f := range ip.ir.Fields {
		fp := &inputFieldPlan{
			ir:     f,
			name:   f.Name,
			tr:     f.Type,
			number: f.Number,
			oneof:  f.Oneof,
		}
		if !ip.oneOf && f.Oneof != "" {
			fp.oneofInput = b.p.inputs[f.Type.Name]
		} else if ip.oneOf || f.Number != 0 {
			if ip.message != nil {
				fd := ip.message.Fields().ByNumber(protoreflect.FieldNumber(f.Number))
				if fd == nil {
					if len(b.c.methods) > 0 {
						b.addError("input type %q field %q: proto field number %d is not found on %s", ip.name, f.Name, f.Number, ip.messageName)
					}
				} else {
					fp.fd = fd
					fp.conv = b.buildInputConversion(f.Type, fd)
				}
			}
		}
		ip.fieldList = append(ip.fieldList, fp)
		if _, ok := ip.fieldsByName[f.Name]; !ok {
			ip.fieldsByName[f.Name] = fp
		}
	}
}

func (b *planBuilder) buildInputConversion(tr ir.TypeRef, fd protoreflect.FieldDescriptor) *inputConversionPlan {
	cp := &inputConversionPlan{
		tr:   tr,
		kind: tr.Kind,
		name: tr.Name,
		fd:   fd,
	}
	if fd != nil {
		cp.fdKind = fd.Kind().String()
	}
	switch tr.Kind {
	case ir.KindScalar:
		sp := &scalarInputPlan{name: tr.Name}
		if isBuiltinScalar(tr.Name) {
			sp.builtin = true
			sp.builtinName = tr.Name
			sp.builtinBaseFD = scalarTargetField(fd)
		} else {
			sp.codec = b.c.scalars[tr.Name]
			sp.codecFD = fd
			if fd != nil && (fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind) && isWrapperMessage(fd.Message()) {
				sp.codecFD = fd.Message().Fields().ByName("value")
			}
		}
		if fd != nil && (fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind) && isWrapperMessage(fd.Message()) {
			sp.hasWrapper = true
			sp.wrapperMD = fd.Message()
			sp.wrapperInnerFD = fd.Message().Fields().ByName("value")
		}
		cp.scalar = sp
	case ir.KindEnum:
		cp.enum = b.p.enums[tr.Name]
	case ir.KindInput:
		cp.input = b.p.inputs[tr.Name]
		if fd != nil && (fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind) {
			cp.fdIsMessage = true
			cp.targetMessage = fd.Message()
		}
	}
	return cp
}

func (b *planBuilder) buildProtoReadPlan(fd protoreflect.FieldDescriptor, tr ir.TypeRef, tp *typePlan) *protoReadPlan {
	p := &protoReadPlan{
		fd:            fd,
		owner:         fd.ContainingMessage(),
		tr:            tr,
		typePlan:      tp,
		fdIsList:      fd.IsList(),
		fdHasPresence: fd.HasPresence(),
		fdIsEnum:      fd.Kind() == protoreflect.EnumKind,
		fdIsMessage:   fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind,
	}
	if p.fdIsMessage && isWrapperMessage(fd.Message()) {
		p.wrapper = true
		p.wrapperInnerFD = fd.Message().Fields().ByName("value")
	}
	return p
}

func (b *planBuilder) buildKeyTransportPlan(field *ir.Field, tp *typePlan) *keyTransportPlan {
	kt := &keyTransportPlan{scalarPlan: tp}
	ks := field.Source.Key
	if ks == nil || ks.Message == "" || ks.Number == 0 {
		kt.errMsg = fmt.Sprintf("key field %q does not name the proto field carrying the key", field.Name)
		return kt
	}
	md := b.c.messages[ks.Message]
	if md == nil {
		kt.errMsg = fmt.Sprintf("key transport message %q is not reachable from the RPC descriptors on the server", ks.Message)
		return kt
	}
	fd := md.Fields().ByNumber(protoreflect.FieldNumber(ks.Number))
	if fd == nil {
		kt.errMsg = fmt.Sprintf("key transport field number %d is not found on %s", ks.Number, ks.Message)
		return kt
	}
	kt.fd = fd
	kt.conv = b.buildInputConversion(field.Type, fd)
	return kt
}

func (b *planBuilder) fillObjectSkeletons(op *objectPlan) {
	for _, f := range op.ir.Fields {
		fp := &fieldPlan{
			ir:       f,
			name:     f.Name,
			tr:       f.Type,
			typePlan: b.typePlanFor(f.Type),
		}
		src := f.Source
		switch {
		case src.ProtoField != nil:
			fp.source = fieldSourceProtoField
			fp.protoNumber = src.ProtoField.Number
			if op.message != nil {
				fd := op.message.Fields().ByNumber(protoreflect.FieldNumber(fp.protoNumber))
				if fd == nil {
					if len(b.c.methods) > 0 {
						b.addError("object type %q field %q: proto field number %d is not found on %s", op.name, f.Name, fp.protoNumber, op.messageName)
					}
				} else {
					fp.protoFD = fd
					fp.protoOwner = fd.ContainingMessage()
					fp.read = b.buildProtoReadPlan(fd, f.Type, fp.typePlan)
				}
			}
		case src.Oneof != nil:
			fp.source = fieldSourceOneof
			opn := &oneofPlan{
				name:       src.Oneof.Name,
				objectName: op.messageName,
				owner:      op.message,
				union:      fp.typePlan.union,
			}
			if opn.union != nil {
				opn.memberTypes = opn.union.memberTypes
			}
			if op.message != nil && src.Oneof.Name != "" {
				od := op.message.Oneofs().ByName(protoreflect.Name(src.Oneof.Name))
				if od == nil {
					if len(b.c.methods) > 0 {
						b.addError("object type %q field %q: proto oneof %q is not found on %s", op.name, f.Name, src.Oneof.Name, op.messageName)
					}
				} else {
					opn.od = od
				}
			}
			fp.oneof = opn
		case src.Reference != nil:
			fp.source = fieldSourceReference
			fp.protoNumber = src.Reference.Number
		case src.RPC != nil:
			fp.source = fieldSourceRPC
		case src.Key != nil:
			fp.source = fieldSourceKey
			fp.keyTransport = b.buildKeyTransportPlan(f, fp.typePlan)
		case src.Noop != nil:
			fp.source = fieldSourceNoop
		default:
			b.addError("object type %q field %q: field has %d sources, want exactly one", op.name, f.Name, fieldSourceCount(src))
		}
		op.fields[fp.name] = fp
		op.fieldList = append(op.fieldList, fp)
	}
	if len(op.key) == 1 {
		op.keyField = op.fields[op.key[0]]
	}
}

func (b *planBuilder) fillObjectRPCPlans(op *objectPlan) {
	for _, fp := range op.fieldList {
		if fp.source != fieldSourceRPC {
			continue
		}
		rpc := fp.ir.Source.RPC
		p := b.buildRPCBase(fp.ir, rpc)
		for _, bin := range rpc.Bindings {
			bp := &bindingPlan{
				requestField: bin.RequestField,
				objectName:   op.name,
				parentName:   bin.ParentField,
				parentField:  op.fields[bin.ParentField],
			}
			if p.requestDesc != nil {
				if fd := p.requestDesc.Fields().ByNumber(protoreflect.FieldNumber(bin.RequestField)); fd == nil {
					if len(b.c.methods) > 0 {
						b.addError("object type %q field %q binding to parent field %q: request field number %d is not found on %s", op.name, fp.name, bin.ParentField, bin.RequestField, p.requestDesc.FullName())
					}
				} else {
					bp.requestFD = fd
				}
			}
			if bp.parentField == nil {
				if len(b.c.methods) > 0 {
					b.addError("object type %q field %q: parent field %q is not defined on object type %q", op.name, fp.name, bin.ParentField, op.name)
				}
			} else {
				switch bp.parentField.source {
				case fieldSourceKey:
					if bp.requestFD != nil {
						bp.keyConv = b.buildInputConversion(bp.parentField.tr, bp.requestFD)
					}
				case fieldSourceProtoField:
					bp.parentProtoFD = bp.parentField.protoFD
				}
			}
			p.bindings = append(p.bindings, bp)
		}
		if rpc.Batch != nil {
			p.batch = b.buildObjectBatchPlan(op, fp, rpc, p)
		} else {
			p.returnsTrue = rpc.ReturnsTrue
			p.response = b.buildResponsePlan(rpc, p.responseDesc, fp.tr, fp.typePlan, fmt.Sprintf("object type %q field %q", op.name, fp.name))
		}
		fp.rpc = p
		fp.callsRPC = true
	}
}

func (b *planBuilder) buildRPCBase(field *ir.Field, rpc *ir.RPCSource) *rpcCallPlan {
	p := &rpcCallPlan{procedure: rpc.Procedure, inputArgMode: rpc.InputArg}
	if spec, ok := b.c.specs[rpc.Procedure]; ok {
		p.spec = spec
		p.specOK = true
	} else {
		b.addError("procedure %q is not registered on the Connect server", rpc.Procedure)
	}
	if md := b.c.methods[rpc.Procedure]; md != nil {
		p.method = md
		p.methodOK = true
		p.requestDesc = md.Input()
		p.responseDesc = md.Output()
	}
	for _, arg := range field.Args {
		ap := b.buildArgumentPlan(arg, p.requestDesc)
		p.args = append(p.args, ap)
		if rpc.InputArg && arg.Name == "input" && p.inputArg == nil {
			p.inputArg = ap
		}
	}
	return p
}

func (b *planBuilder) buildArgumentPlan(arg *ir.Argument, requestDesc protoreflect.MessageDescriptor) *argumentPlan {
	ap := &argumentPlan{
		ir:           arg,
		name:         arg.Name,
		tr:           arg.Type,
		requestField: arg.RequestField,
		oneof:        arg.Oneof,
	}
	if arg.Type.Kind == ir.KindInput {
		ap.input = b.p.inputs[arg.Type.Name]
	}
	if arg.Oneof != "" {
		ap.oneofInput = b.p.inputs[arg.Type.Name]
		return ap
	}
	if arg.RequestField != 0 && requestDesc != nil {
		fd := requestDesc.Fields().ByNumber(protoreflect.FieldNumber(arg.RequestField))
		if fd == nil {
			if len(b.c.methods) > 0 {
				b.addError("argument %q: proto field number %d is not found on %s", arg.Name, arg.RequestField, requestDesc.FullName())
			}
		} else {
			ap.requestFD = fd
			ap.conversion = b.buildInputConversion(arg.Type, fd)
		}
	}
	return ap
}

func (b *planBuilder) buildObjectBatchPlan(op *objectPlan, fp *fieldPlan, rpc *ir.RPCSource, p *rpcCallPlan) *objectBatchPlan {
	ctx := fmt.Sprintf("object type %q field %q", op.name, fp.name)
	batch := rpc.Batch
	bp := &objectBatchPlan{
		keyFieldNumber: batch.KeyField,
		maxBatchSize:   batch.MaxBatchSize,
		group:          batch.Group,
	}
	if p.requestDesc != nil {
		fd := p.requestDesc.Fields().ByNumber(protoreflect.FieldNumber(batch.KeyField))
		if fd == nil || !fd.IsList() || fd.IsMap() {
			if len(b.c.methods) > 0 {
				b.addError("%s: batch key field number %d is not valid on request message %s", ctx, batch.KeyField, p.requestDesc.FullName())
			}
		} else {
			bp.keyFD = fd
		}
	}
	var keyBinding *bindingPlan
	for _, bin := range p.bindings {
		if bin.requestField == batch.KeyField {
			if keyBinding != nil {
				b.addError("%s: batch field has multiple bindings for key field %d", ctx, batch.KeyField)
			} else {
				keyBinding = bin
			}
		}
	}
	if keyBinding == nil {
		if len(b.c.methods) > 0 {
			b.addError("%s: batch field has no binding for key field %d", ctx, batch.KeyField)
		}
	} else {
		bp.keyBinding = keyBinding
		bp.keyParentField = keyBinding.parentField
		if keyBinding.parentField != nil && keyBinding.parentField.source == fieldSourceKey && bp.keyFD != nil {
			bp.keyParentConv = b.buildInputConversion(keyBinding.parentField.tr, bp.keyFD)
		}
	}
	bp.response = b.buildBatchResponsePlan(p.responseDesc, batch.EntityField, batch.EntityKey, ctx)
	return bp
}

func (b *planBuilder) buildBatchResponsePlan(responseDesc protoreflect.MessageDescriptor, entityField, entityKey int32, ctx string) *batchResponsePlan {
	br := &batchResponsePlan{
		responseDesc:      responseDesc,
		entityFieldNumber: entityField,
		entityKeyNumber:   entityKey,
	}
	if responseDesc == nil {
		return br
	}
	br.responseName = string(responseDesc.FullName())
	efd := responseDesc.Fields().ByNumber(protoreflect.FieldNumber(entityField))
	if efd == nil {
		if len(b.c.methods) > 0 {
			b.addError("%s: batch entity field number %d is not found on response message %s", ctx, entityField, responseDesc.FullName())
		}
		return br
	}
	if !efd.IsList() || efd.IsMap() || (efd.Kind() != protoreflect.MessageKind && efd.Kind() != protoreflect.GroupKind) {
		if len(b.c.methods) > 0 {
			b.addError("%s: batch entity field %s must be a repeated message field", ctx, efd.FullName())
		}
		return br
	}
	br.entityFD = efd
	br.entityFDIsMessage = true
	br.entityFieldName = string(efd.FullName())
	msgDesc := efd.Message()
	br.entityMsgName = string(msgDesc.FullName())
	kfd := msgDesc.Fields().ByNumber(protoreflect.FieldNumber(entityKey))
	if kfd == nil {
		if len(b.c.methods) > 0 {
			b.addError("%s: batch entity key field number %d is not found on %s", ctx, entityKey, msgDesc.FullName())
		}
		return br
	}
	if kfd.IsList() || kfd.IsMap() {
		if len(b.c.methods) > 0 {
			b.addError("%s: batch entity key field %s must not be repeated", ctx, kfd.FullName())
		}
		return br
	}
	br.entityKeyFD = kfd
	br.entityKeyName = string(kfd.FullName())
	return br
}

func (b *planBuilder) buildResponsePlan(rpc *ir.RPCSource, responseDesc protoreflect.MessageDescriptor, tr ir.TypeRef, tp *typePlan, ctx string) *responsePlan {
	rp := &responsePlan{
		tr:            tr,
		typePlan:      tp,
		returnsTrue:   rpc.ReturnsTrue,
		responseField: rpc.ResponseField,
	}
	if responseDesc != nil {
		rp.outputDescName = string(responseDesc.FullName())
	}
	if rpc.ReturnsTrue {
		return rp
	}
	if rpc.ResponseField != 0 {
		if responseDesc == nil {
			return rp
		}
		fd := responseDesc.Fields().ByNumber(protoreflect.FieldNumber(rpc.ResponseField))
		if fd == nil {
			if len(b.c.methods) > 0 {
				b.addError("%s: response field number %d is not found on %s", ctx, rpc.ResponseField, responseDesc.FullName())
			}
			return rp
		}
		rp.fd = fd
		rp.value = b.buildProtoReadPlan(fd, tr, tp)
	}
	return rp
}

func (b *planBuilder) buildEntityResolverPlan(op *objectPlan, er *ir.EntityResolver) *entityResolverPlan {
	ctx := fmt.Sprintf("object type %q entity resolver", op.name)
	rp := &entityResolverPlan{procedure: er.Procedure}
	if spec, ok := b.c.specs[er.Procedure]; ok {
		rp.spec = spec
		rp.specOK = true
	} else {
		b.addError("%s: procedure %q is not registered on the Connect server", ctx, er.Procedure)
	}
	if md := b.c.methods[er.Procedure]; md != nil {
		rp.method = md
		rp.methodOK = true
		rp.requestDesc = md.Input()
		rp.responseDesc = md.Output()
	}
	var keyType ir.TypeRef
	var haveKeyType bool
	if op.keyField != nil {
		keyType = op.keyField.tr
		keyType.List = false
		haveKeyType = true
	} else if len(op.key) == 1 {
		b.addError("%s: entity key field %q is not defined on the object type", ctx, op.key[0])
	}
	if er.Batch != nil {
		rp.isBatch = true
		ep := &entityBatchPlan{
			keyFieldNumber: er.Batch.KeyField,
			maxBatchSize:   er.Batch.MaxBatchSize,
		}
		if rp.requestDesc != nil {
			fd := rp.requestDesc.Fields().ByNumber(protoreflect.FieldNumber(er.Batch.KeyField))
			if fd == nil || !fd.IsList() || fd.IsMap() {
				if len(b.c.methods) > 0 {
					b.addError("%s: batch key field number %d is not valid on request message %s", ctx, er.Batch.KeyField, rp.requestDesc.FullName())
				}
			} else {
				ep.keyFD = fd
				if haveKeyType {
					ep.keyConv = b.buildInputConversion(keyType, fd)
				}
			}
		}
		ep.response = b.buildBatchResponsePlan(rp.responseDesc, er.Batch.EntityField, er.Batch.EntityKey, ctx)
		rp.batch = ep
		return rp
	}
	ep := &entityGetPlan{
		keyFieldNumber: er.KeyField,
		responseField:  er.ResponseField,
	}
	if rp.requestDesc != nil {
		fd := rp.requestDesc.Fields().ByNumber(protoreflect.FieldNumber(er.KeyField))
		if fd == nil || fd.IsList() || fd.IsMap() {
			if len(b.c.methods) > 0 {
				b.addError("%s: entity resolver key field number %d is not valid on request message %s", ctx, er.KeyField, rp.requestDesc.FullName())
			}
		} else {
			ep.keyFD = fd
			if haveKeyType {
				ep.keyConv = b.buildInputConversion(keyType, fd)
			}
		}
	}
	tr := ir.TypeRef{Name: op.name, Kind: ir.KindObject, Nullable: true}
	rpc := &ir.RPCSource{Procedure: er.Procedure, ResponseField: er.ResponseField}
	ep.response = b.buildResponsePlan(rpc, rp.responseDesc, tr, b.typePlanFor(tr), ctx)
	rp.get = ep
	return rp
}

func (b *planBuilder) buildEntityPlan(op *objectPlan) {
	ep := &entityPlan{
		object:   op,
		keyLen:   len(op.key),
		resolver: op.entityResolver,
	}
	if len(op.key) == 1 {
		ep.keyName = op.key[0]
		ep.keyField = op.fields[ep.keyName]
		if ep.keyField != nil {
			ep.keyType = ep.keyField.tr
			ep.keyTypePlan = ep.keyField.typePlan
			ep.keyTransport = ep.keyField.keyTransport
		}
	}
	b.p.entities[op.name] = ep
}

func (b *planBuilder) buildReferencePlan(op *objectPlan, fp *fieldPlan) {
	src := fp.ir.Source.Reference
	rp := &referencePlan{
		targetName:     fp.tr.Name,
		target:         fp.typePlan.object,
		keyType:        ir.TypeRef{},
		refKeyName:     src.Key,
		sourceNumber:   src.Number,
		targetCallsRPC: false,
		mode:           refLookupNone,
	}
	if op.message != nil {
		if fd := op.message.Fields().ByNumber(protoreflect.FieldNumber(src.Number)); fd == nil {
			if len(b.c.methods) > 0 {
				b.addError("object type %q field %q: reference field number %d is not found on %s", op.name, fp.name, src.Number, op.messageName)
			}
		} else {
			rp.sourceFD = fd
			rp.sourceOwner = fd.ContainingMessage()
			rp.sourceFDIsMap = fd.IsMap()
			rp.sourceFDIsList = fd.IsList()
			rp.sourceFDHasPres = fd.HasPresence()
		}
	}
	target := rp.target
	if target == nil {
		b.addError("object type %q field %q: reference target type %q is not defined in the IR", op.name, fp.name, fp.tr.Name)
		fp.reference = rp
		return
	}
	if len(target.key) != 1 {
		b.addError("object type %q field %q: reference target type %q must have exactly one key", op.name, fp.name, fp.tr.Name)
	} else {
		rp.targetKeyName = target.key[0]
		rp.targetKeyField = target.keyField
		if rp.targetKeyField == nil {
			b.addError("object type %q field %q: reference target type %q has no key field %q", op.name, fp.name, fp.tr.Name, rp.targetKeyName)
		} else {
			rp.keyType = rp.targetKeyField.tr
			rp.keyTypePlan = rp.targetKeyField.typePlan
		}
	}
	rp.resolver = target.entityResolver
	if rp.resolver != nil {
		rp.targetCallsRPC = true
		if rp.resolver.isBatch {
			rp.mode = refLookupBatch
		} else {
			rp.mode = refLookupGet
		}
	} else if target.messageName == "" {
		rp.mode = refLookupKeyObject
	}
	fp.reference = rp
	fp.callsRPC = rp.targetCallsRPC
}

func stripList(tr ir.TypeRef) ir.TypeRef {
	tr.List = false
	return tr
}

func (b *planBuilder) buildRootFieldPlan(field *ir.Field, kind string) *rootFieldPlan {
	rfp := &rootFieldPlan{
		field:    field,
		name:     field.Name,
		tr:       field.Type,
		typePlan: b.typePlanFor(field.Type),
		lookup:   field.Lookup,
	}
	ctx := fmt.Sprintf("%s field %q", kind, field.Name)
	rpc := field.Source.RPC
	if rpc == nil {
		b.addError("%s: root fields must have an RPC source", ctx)
		return rfp
	}
	rfp.rpc = b.buildRPCBase(field, rpc)
	if field.Lookup && rpc.Batch != nil {
		bl := &batchLookupPlan{
			keyFieldNumber: rpc.Batch.KeyField,
			maxBatchSize:   rpc.Batch.MaxBatchSize,
		}
		if rfp.rpc.requestDesc != nil {
			fd := rfp.rpc.requestDesc.Fields().ByNumber(protoreflect.FieldNumber(rpc.Batch.KeyField))
			if fd == nil || !fd.IsList() || fd.IsMap() {
				if len(b.c.methods) > 0 {
					b.addError("%s: batch key field number %d is not valid on request message %s", ctx, rpc.Batch.KeyField, rfp.rpc.requestDesc.FullName())
				}
			} else {
				bl.keyFD = fd
			}
		}
		if len(rfp.rpc.args) == 1 {
			arg := rfp.rpc.args[0]
			bl.argName = arg.name
			if bl.keyFD != nil {
				bl.argConv = b.buildInputConversion(arg.tr, bl.keyFD)
			}
		}
		bl.response = b.buildBatchResponsePlan(rfp.rpc.responseDesc, rpc.Batch.EntityField, rpc.Batch.EntityKey, ctx)
		rfp.batchLookup = bl
		return rfp
	}
	rfp.rpc.returnsTrue = rpc.ReturnsTrue
	rfp.rpc.response = b.buildResponsePlan(rpc, rfp.rpc.responseDesc, field.Type, rfp.typePlan, ctx)
	return rfp
}

func readProtoFieldValuePlan(msg protoreflect.Message, p *protoReadPlan) (any, error) {
	if p.owner != nil && msg.Descriptor() != p.owner {
		fd := msg.Descriptor().Fields().ByNumber(p.fd.Number())
		if fd == nil {
			return nil, fmt.Errorf("proto field number %d is not found on %s", p.fd.Number(), msg.Descriptor().FullName())
		}
		p = p.withField(fd, msg.Descriptor())
	}
	return readProtoFieldValuePlanAdapted(msg, p)
}

func readProtoFieldValuePlanAdapted(msg protoreflect.Message, p *protoReadPlan) (any, error) {
	if p.fdIsList {
		list := msg.Get(p.fd).List()
		items := make([]any, 0, list.Len())
		for i := 0; i < list.Len(); i++ {
			raw, err := readSingleProtoValuePlan(p, list.Get(i))
			if err != nil {
				raw = listElementError{err: err}
			}
			items = append(items, raw)
		}
		return items, nil
	}
	if p.tr.List {
		return nil, fmt.Errorf("GraphQL type is a list, but proto field %s is not repeated", p.fd.FullName())
	}
	if p.fdHasPresence && !msg.Has(p.fd) {
		return nil, nil
	}
	return readSingleProtoValuePlan(p, msg.Get(p.fd))
}

func readSingleProtoValuePlan(p *protoReadPlan, v protoreflect.Value) (any, error) {
	kind := p.tr.Kind
	if p.typePlan != nil {
		kind = p.typePlan.kind
	}
	switch kind {
	case ir.KindScalar:
		if p.wrapper {
			return protoValue{fd: p.wrapperInnerFD, v: v.Message().Get(p.wrapperInnerFD)}, nil
		}
		return protoValue{fd: p.fd, v: v}, nil
	case ir.KindEnum:
		if !p.fdIsEnum {
			return nil, fmt.Errorf("proto field %s is not an enum", p.fd.FullName())
		}
		return enumRaw{number: int32(v.Enum())}, nil
	case ir.KindObject:
		if !p.fdIsMessage {
			return nil, fmt.Errorf("proto field %s is not a message", p.fd.FullName())
		}
		return objectValue{msg: v.Message(), typeName: p.tr.Name}, nil
	case ir.KindUnion:
		if !p.fdIsMessage {
			return nil, fmt.Errorf("proto field %s is not a message", p.fd.FullName())
		}
		var u *unionPlan
		if p.typePlan != nil {
			u = p.typePlan.union
		}
		if u == nil {
			return nil, fmt.Errorf("union %q is not defined", p.tr.Name)
		}
		msg := v.Message()
		if u.oneofName == "" {
			return nil, fmt.Errorf("union %q has no oneof", u.name)
		}
		od := u.od
		if od == nil || u.owner == nil || u.owner != msg.Descriptor() {
			od = msg.Descriptor().Oneofs().ByName(protoreflect.Name(u.oneofName))
			if od == nil {
				return nil, fmt.Errorf("proto oneof %q is not found on %s", u.oneofName, msg.Descriptor().FullName())
			}
		}
		memberFD := msg.WhichOneof(od)
		if memberFD == nil {
			return nil, nil
		}
		if memberFD.Kind() != protoreflect.MessageKind && memberFD.Kind() != protoreflect.GroupKind {
			return nil, fmt.Errorf("union %q member field number %d is not a message", u.name, memberFD.Number())
		}
		memberType := u.memberTypes[memberFD.Number()]
		if memberType == "" {
			return nil, fmt.Errorf("union %q has no member for proto field number %d", u.name, memberFD.Number())
		}
		return objectValue{msg: msg.Get(memberFD).Message(), typeName: memberType}, nil
	default:
		return nil, fmt.Errorf("unsupported output type kind %s", p.tr.Kind)
	}
}

type listElementError struct {
	err error
}
