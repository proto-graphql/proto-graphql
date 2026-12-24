package translate

import (
	"fmt"
	"sort"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/proto-graphql/proto-graphql/go/graphqlpb"
	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

const emptyMessageFullName = "google.protobuf.Empty"

type resolverJob struct {
	method   protoreflect.MethodDescriptor
	opts     *graphqlpb.GraphqlRpcOptions
	resolver *graphqlpb.GraphqlRpcResolver
	request  protoreflect.MessageDescriptor
	response protoreflect.MessageDescriptor

	args          []*ir.Argument
	inputArg      bool
	returnType    ir.TypeRef
	responseField int32
	returnsTrue   bool
	returnOK      bool
	prepOK        bool

	batchKeyField       protoreflect.FieldDescriptor
	batchEntityField    protoreflect.FieldDescriptor
	batchEntityKeyField protoreflect.FieldDescriptor
	batchKeyElement     ir.TypeRef
}

type pendingField struct {
	jobIndex int
	root     string // "Query", "Mutation", or ""
	object   *ir.Object
	field    *ir.Field
}

// Service translates one proto service into the IR of one subgraph.
func Service(svc protoreflect.ServiceDescriptor, opts Options) (*ir.Subgraph, error) {
	t := New(opts)
	t.service = string(svc.FullName())

	var jobs []*resolverJob
	for i := 0; i < svc.Methods().Len(); i++ {
		md := svc.Methods().Get(i)
		rpcOpts := t.methodOptions(md)
		if rpcOpts == nil || rpcOpts.GetIgnore() {
			continue
		}
		ref := string(md.FullName())
		if rpcOpts.GetFederation() != nil {
			t.addError(ref, "%s: (graphql.rpc).federation is not supported yet; remove the federation option", ref)
		}
		if len(rpcOpts.GetResolvers()) == 0 {
			continue
		}
		if md.IsStreamingClient() || md.IsStreamingServer() {
			t.addError(ref, "%s: streaming RPC cannot be exposed as a GraphQL field; remove (graphql.rpc).resolvers or set (graphql.rpc).ignore = true", ref)
			continue
		}
		for _, r := range rpcOpts.GetResolvers() {
			jobs = append(jobs, &resolverJob{
				method:   md,
				opts:     rpcOpts,
				resolver: r,
				request:  md.Input(),
				response: md.Output(),
			})
		}
	}

	t.rpcFieldNames = map[string]map[string]bool{}
	for _, j := range jobs {
		parent := j.resolver.GetParent()
		if parent == "" || parent == "Query" || parent == "Mutation" {
			continue
		}
		if t.rpcFieldNames[parent] == nil {
			t.rpcFieldNames[parent] = map[string]bool{}
		}
		t.rpcFieldNames[parent][resolverFieldName(j.method, j.resolver)] = true
	}
	for _, j := range jobs {
		j.prepOK, j.returnOK = t.prepareJob(j)
	}

	resolved := make([]bool, len(jobs))
	var pending []pendingField
	for {
		progress := false
		for i, j := range jobs {
			if resolved[i] {
				continue
			}
			parent := j.resolver.GetParent()
			if parent == "Query" || parent == "Mutation" {
				if j.prepOK && j.returnOK {
					field := t.buildRPCField(j, j.returnType, j.args, &ir.RPCSource{
						Procedure:     procedureName(j.method),
						InputArg:      j.inputArg,
						ResponseField: j.responseField,
						ReturnsTrue:   j.returnsTrue,
					})
					pending = append(pending, pendingField{jobIndex: i, root: parent, field: field})
				}
				resolved[i] = true
				progress = true
				continue
			}
			obj, nonObject, decisive := t.findParentObject(parent)
			if decisive && obj == nil && nonObject == "" {
				resolved[i] = true
				progress = true
				continue
			}
			if nonObject != "" {
				ref := string(j.method.FullName())
				t.addError(ref, "%s: parent type %q is a GraphQL %s, not an object type; set resolvers.parent to an object type name", ref, parent, nonObject)
				resolved[i] = true
				progress = true
				continue
			}
			if obj == nil {
				continue
			}
			field, phaseOK := t.processObjectJob(j, obj)
			if j.prepOK && phaseOK && field != nil {
				pending = append(pending, pendingField{jobIndex: i, object: obj, field: field})
			}
			resolved[i] = true
			progress = true
		}
		if !progress {
			break
		}
	}
	for i, j := range jobs {
		if resolved[i] || j.resolver.GetParent() == "" {
			continue
		}
		ref := string(j.method.FullName())
		t.addError(ref, "%s: parent type %q is not a reachable object type in this service; adding a field to a type from another subgraph is not supported yet; use an object type defined in this service or remove this resolver", ref, j.resolver.GetParent())
	}

	t.applyPendingFields(jobs, pending)
	return t.Build()
}

func procedureName(md protoreflect.MethodDescriptor) string {
	return "/" + string(md.Parent().FullName()) + "/" + string(md.Name())
}

func resolverFieldName(md protoreflect.MethodDescriptor, r *graphqlpb.GraphqlRpcResolver) string {
	if name := r.GetField(); name != "" {
		return name
	}
	return camelCase(string(md.Name()))
}

func fieldByName(md protoreflect.MessageDescriptor, name string) protoreflect.FieldDescriptor {
	if md == nil || name == "" {
		return nil
	}
	return md.Fields().ByName(protoreflect.Name(name))
}

func isBatchKeyKind(kind protoreflect.Kind) bool {
	switch kind {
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

func sameGraphQLType(a, b ir.TypeRef) bool {
	return a.Name == b.Name && a.List == b.List
}

func graphQLTypeString(t ir.TypeRef) string {
	name := t.Name
	if t.List {
		name = "[" + name + "!]"
	}
	if !t.Nullable {
		name += "!"
	}
	return name
}

func (t *Translator) prepareJob(j *resolverJob) (prepOK, returnOK bool) {
	ref := string(j.method.FullName())
	r := j.resolver
	parent := r.GetParent()
	ok := true
	report := func(format string, args ...any) {
		ok = false
		t.addError(ref, format, args...)
	}
	if parent == "" {
		report("%s: resolver parent is empty; set parent to \"Query\", \"Mutation\", or the GraphQL name of an object type", ref)
	}
	if parent == "Query" || parent == "Mutation" {
		if len(r.GetBindings()) > 0 {
			report("%s: resolvers.parent %q does not allow bindings; remove bindings or set parent to an object type", ref, parent)
		}
		if parent == "Mutation" {
			if string(j.request.FullName()) != emptyMessageFullName {
				refType, inOK := t.AddInputMessage(j.request)
				if inOK {
					j.inputArg = true
					j.args = []*ir.Argument{{
						Name: "input",
						Type: ir.TypeRef{Name: refType.Name, Kind: refType.Kind, Nullable: false},
					}}
				} else {
					ok = false
				}
			}
		} else if string(j.request.FullName()) != emptyMessageFullName {
			j.args, ok = t.buildArguments(j, nil)
		}
		typ, responseField, returnsTrue, retOK := t.resolveResponse(j)
		j.returnType, j.responseField, j.returnsTrue, j.returnOK = typ, responseField, returnsTrue, retOK
		return ok && j.returnOK, j.returnOK
	}
	if parent == "" {
		return false, false
	}
	if j.opts.GetBatch() != nil {
		prepOK = t.prepareBatchJob(j)
		return ok && prepOK, j.returnOK
	}
	exclude := map[int32]bool{}
	for _, b := range r.GetBindings() {
		if fd := fieldByName(j.request, b.GetRequestField()); fd != nil {
			exclude[int32(fd.Number())] = true
		}
	}
	if string(j.request.FullName()) != emptyMessageFullName {
		j.args, ok = t.buildArguments(j, exclude)
	}
	typ, responseField, returnsTrue, retOK := t.resolveResponse(j)
	j.returnType, j.responseField, j.returnsTrue, j.returnOK = typ, responseField, returnsTrue, retOK
	return ok && j.returnOK, j.returnOK
}

func (t *Translator) prepareBatchJob(j *resolverJob) bool {
	ref := string(j.method.FullName())
	r := j.resolver
	b := j.opts.GetBatch()
	ok := true
	report := func(format string, args ...any) {
		ok = false
		t.addError(ref, format, args...)
	}
	if r.GetResponseField() != "" {
		report("%s: a batch RPC used as an object field cannot set response_field; remove response_field", ref)
	}
	if b.GetKeyField() == "" {
		report("%s: batch.key_field is required; set (graphql.rpc).batch.key_field to a repeated string or 32/64-bit integer field on the request", ref)
	}
	if b.GetEntityField() == "" {
		report("%s: batch.entity_field is required; set (graphql.rpc).batch.entity_field to a repeated message field on the response", ref)
	}
	if b.GetEntityKey() == "" {
		report("%s: batch.entity_key is required; set (graphql.rpc).batch.entity_key to a non-repeated key field on the entity message", ref)
	}
	if b.GetKeyField() != "" {
		keyFd := fieldByName(j.request, b.GetKeyField())
		if keyFd == nil {
			report("%s: batch.key_field %q is not a field on request message %s; set batch.key_field to a repeated string or 32/64-bit integer field on the request", ref, b.GetKeyField(), j.request.FullName())
		} else if !keyFd.IsList() || keyFd.IsMap() {
			report("%s: batch.key_field %q on %s must be a repeated scalar field; set batch.key_field to a repeated string or 32/64-bit integer field", ref, b.GetKeyField(), j.request.FullName())
		} else if !isBatchKeyKind(keyFd.Kind()) {
			report("%s: batch.key_field %q on %s has unsupported element type %s; use a repeated string or 32/64-bit integer field", ref, b.GetKeyField(), j.request.FullName(), keyFd.Kind())
		} else {
			name, kind, typeOK := t.resolveInputFieldType(keyFd)
			if typeOK {
				j.batchKeyField = keyFd
				j.batchKeyElement = ir.TypeRef{Name: name, Kind: kind}
			} else {
				report("%s: batch.key_field %q on %s cannot be translated to a GraphQL scalar type; use a repeated string or 32/64-bit integer field", ref, b.GetKeyField(), j.request.FullName())
			}
		}
	}
	var entityMsg protoreflect.MessageDescriptor
	if b.GetEntityField() != "" {
		ef := fieldByName(j.response, b.GetEntityField())
		if ef == nil {
			report("%s: batch.entity_field %q is not a field on response message %s; set batch.entity_field to a repeated message field on the response", ref, b.GetEntityField(), j.response.FullName())
		} else if !ef.IsList() || ef.IsMap() || (ef.Kind() != protoreflect.MessageKind && ef.Kind() != protoreflect.GroupKind) {
			report("%s: batch.entity_field %q on %s must be a repeated message field; set batch.entity_field to one", ref, b.GetEntityField(), j.response.FullName())
		} else {
			j.batchEntityField = ef
			entityMsg = ef.Message()
		}
	}
	if b.GetEntityKey() != "" && entityMsg != nil {
		ek := fieldByName(entityMsg, b.GetEntityKey())
		if ek == nil {
			report("%s: batch.entity_key %q is not a field on entity message %s; set batch.entity_key to a non-repeated field whose type matches batch.key_field", ref, b.GetEntityKey(), entityMsg.FullName())
		} else if ek.IsList() || ek.IsMap() {
			report("%s: batch.entity_key %q on %s must not be repeated; set batch.entity_key to a single key field", ref, b.GetEntityKey(), entityMsg.FullName())
		} else if j.batchKeyElement.Name != "" {
			name, _, typeOK := t.resolveObjectFieldType(ek)
			if !typeOK {
				report("%s: batch.entity_key %q on %s cannot be translated to a GraphQL type; use a scalar key field", ref, b.GetEntityKey(), entityMsg.FullName())
			} else if name != j.batchKeyElement.Name {
				report("%s: batch.entity_key %q on %s has GraphQL type %s, but batch.key_field %q has element type %s; make the key types match", ref, b.GetEntityKey(), entityMsg.FullName(), name, b.GetKeyField(), j.batchKeyElement.Name)
			} else {
				j.batchEntityKeyField = ek
			}
		}
	}
	bindings := r.GetBindings()
	if len(bindings) != 1 {
		report("%s: a batch RPC used as an object field requires exactly one binding whose request_field is batch.key_field %q; found %d bindings", ref, b.GetKeyField(), len(bindings))
	} else if b.GetKeyField() != "" && bindings[0].GetRequestField() != b.GetKeyField() {
		report("%s: binding request_field %q must equal batch.key_field %q; set the binding request_field to batch.key_field", ref, bindings[0].GetRequestField(), b.GetKeyField())
	}
	exclude := map[int32]bool{}
	if b.GetKeyField() != "" {
		if keyFd := fieldByName(j.request, b.GetKeyField()); keyFd != nil {
			exclude[int32(keyFd.Number())] = true
		}
	}
	if string(j.request.FullName()) != emptyMessageFullName {
		var argsOK bool
		j.args, argsOK = t.buildArguments(j, exclude)
		if !argsOK {
			ok = false
		}
	}
	if entityMsg != nil && j.batchEntityField != nil {
		refType, outOK := t.AddOutputMessage(entityMsg)
		if outOK {
			if refType.Kind != ir.KindObject {
				report("%s: batch.entity_field %q on %s must refer to a message that becomes a GraphQL object type; use a message without squash_union or scalar mapping", ref, b.GetEntityField(), j.response.FullName())
			} else {
				j.returnType = ir.TypeRef{Name: refType.Name, Kind: refType.Kind, List: b.GetGroup(), Nullable: !b.GetGroup()}
				j.returnOK = true
			}
		} else {
			ok = false
		}
	}
	if j.batchKeyField == nil || j.batchEntityKeyField == nil {
		j.returnOK = false
	}
	return ok
}

func (t *Translator) buildArguments(j *resolverJob, exclude map[int32]bool) ([]*ir.Argument, bool) {
	ref := string(j.method.FullName())
	ok := true
	var args []*ir.Argument
	byName := map[string][]string{}
	for i := 0; i < j.request.Fields().Len(); i++ {
		fd := j.request.Fields().Get(i)
		if exclude[int32(fd.Number())] {
			continue
		}
		f, fieldOK := t.AddInputField(fd)
		if !fieldOK {
			continue
		}
		args = append(args, &ir.Argument{
			Name:              f.Name,
			Description:       f.Description,
			DeprecationReason: f.DeprecationReason,
			Type:              f.Type,
			RequestField:      f.Number,
		})
		byName[f.Name] = append(byName[f.Name], string(fd.FullName()))
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		protos := byName[name]
		if len(protos) < 2 {
			continue
		}
		sort.Strings(protos)
		t.addError(ref, "%s: GraphQL argument name %q is used by multiple request fields: %s; set (graphql.field).name or rename the proto fields so argument names are unique", ref, name, strings.Join(protos, ", "))
		ok = false
	}
	return args, ok
}

func (t *Translator) resolveResponse(j *resolverJob) (ir.TypeRef, int32, bool, bool) {
	ref := string(j.method.FullName())
	responseField := j.resolver.GetResponseField()
	if string(j.response.FullName()) == emptyMessageFullName {
		if responseField != "" {
			t.addError(ref, "%s: response message google.protobuf.Empty cannot use response_field %q; remove response_field", ref, responseField)
			return ir.TypeRef{}, 0, false, false
		}
		return ir.TypeRef{Name: "Boolean", Kind: ir.KindScalar, Nullable: false}, 0, true, true
	}
	if responseField != "" {
		fd := fieldByName(j.response, responseField)
		if fd == nil {
			t.addError(ref, "%s: response message %s has no field %q; set resolvers.response_field to a field on the response message or remove it to return the whole response", ref, j.response.FullName(), responseField)
			return ir.TypeRef{}, 0, false, false
		}
		if isInputOnlyField(fd) || t.isIgnoredField(fd) {
			t.addError(ref, "%s: response field %q on %s is not exposed as an output field (it is ignored or Input only); choose another response_field or remove it", ref, responseField, j.response.FullName())
			return ir.TypeRef{}, 0, false, false
		}
		f, ok := t.AddOutputField(fd)
		if !ok {
			if !fd.IsMap() {
				t.addError(ref, "%s: response field %q on %s cannot be translated as an output field; choose another response_field or remove it", ref, responseField, j.response.FullName())
			}
			return ir.TypeRef{}, 0, false, false
		}
		return f.Type, int32(fd.Number()), false, true
	}
	refType, ok := t.AddOutputMessage(j.response)
	if !ok {
		return ir.TypeRef{}, 0, false, false
	}
	return ir.TypeRef{Name: refType.Name, Kind: refType.Kind, Nullable: false}, 0, false, true
}

func (t *Translator) findParentObject(name string) (obj *ir.Object, nonObjectKind string, decisive bool) {
	var matches []*ir.Object
	for _, o := range t.objects {
		if o.Name == name {
			matches = append(matches, o)
		}
	}
	if len(matches) == 1 {
		return matches[0], "", true
	}
	if len(matches) > 1 {
		return nil, "", true
	}
	for _, in := range t.inputs {
		if in.Name == name {
			return nil, "input type", true
		}
	}
	for _, e := range t.enums {
		if e.Name == name {
			return nil, "enum type", true
		}
	}
	for _, u := range t.unions {
		if u.Name == name {
			return nil, "union type", true
		}
	}
	if isBuiltinScalar(name) || t.usedScalars[name] || t.isScalarName(name) {
		return nil, "scalar type", true
	}
	return nil, "", false
}

func (t *Translator) isScalarName(name string) bool {
	for _, scalar := range t.scalars {
		if scalar == name {
			return true
		}
	}
	return false
}

func isBuiltinScalar(name string) bool {
	switch name {
	case "Int", "Float", "String", "Boolean", "ID":
		return true
	default:
		return false
	}
}

func (t *Translator) processObjectJob(j *resolverJob, obj *ir.Object) (*ir.Field, bool) {
	if j.opts.GetBatch() != nil {
		return t.processBatchObjectJob(j, obj)
	}
	ref := string(j.method.FullName())
	r := j.resolver
	ok := true
	report := func(format string, args ...any) {
		ok = false
		t.addError(ref, format, args...)
	}
	var bindings []*ir.Binding
	seen := map[string]bool{}
	for _, b := range r.GetBindings() {
		reqName := b.GetRequestField()
		parentField := b.GetParentField()
		if seen[reqName] {
			report("%s: binding request_field %q is specified more than once; bind each request field once", ref, reqName)
			continue
		}
		seen[reqName] = true
		reqFd := fieldByName(j.request, reqName)
		var reqType ir.TypeRef
		reqOK := false
		if reqFd == nil {
			report("%s: binding request_field %q is not a field on request message %s; set request_field to a field on the request or remove the binding", ref, reqName, j.request.FullName())
		} else if reqFd.IsMap() {
			t.addMapError(reqFd)
			ok = false
		} else if name, kind, typeOK := t.resolveInputFieldType(reqFd); typeOK {
			reqType = ir.TypeRef{Name: name, Kind: kind, List: reqFd.IsList()}
			reqOK = true
		} else {
			report("%s: binding request_field %q on %s cannot be translated to an input type; use a translatable field", ref, reqName, j.request.FullName())
		}
		pf, status := t.lookupParentField(j, obj, parentField)
		switch status {
		case "missing":
			report("%s: binding parent_field %q is not a field on parent type %q; set parent_field to a GraphQL field name on %s or remove the binding", ref, parentField, obj.Name, obj.Name)
		case "nonproto-oneof":
			report("%s: binding parent_field %q on parent type %q comes from a oneof, not a proto field; bind to an object field that comes from a proto field", ref, parentField, obj.Name)
		case "nonproto-rpc":
			report("%s: binding parent_field %q on parent type %q is an RPC field, not a proto field; bind to an object field that comes from a proto field", ref, parentField, obj.Name)
		case "ok":
			if reqOK && !sameGraphQLType(reqType, pf.Type) {
				report("%s: binding request field %q has GraphQL type %s, but parent field %q on %q has GraphQL type %s; bind fields with the same scalar type and list shape", ref, reqName, graphQLTypeString(reqType), parentField, obj.Name, graphQLTypeString(pf.Type))
			}
		default:
			report("%s: binding parent_field %q on parent type %q is not backed by a proto field; bind to an object field that comes from a proto field", ref, parentField, obj.Name)
		}
		if reqFd != nil && pf != nil && status == "ok" {
			bindings = append(bindings, &ir.Binding{RequestField: int32(reqFd.Number()), ParentField: parentField})
		}
	}
	return t.buildRPCField(j, j.returnType, j.args, &ir.RPCSource{
		Procedure:     procedureName(j.method),
		Bindings:      bindings,
		ResponseField: j.responseField,
		ReturnsTrue:   j.returnsTrue,
	}), ok
}

func (t *Translator) processBatchObjectJob(j *resolverJob, obj *ir.Object) (*ir.Field, bool) {
	ref := string(j.method.FullName())
	r := j.resolver
	b := j.opts.GetBatch()
	ok := true
	report := func(format string, args ...any) {
		ok = false
		t.addError(ref, format, args...)
	}
	var bindings []*ir.Binding
	if list := r.GetBindings(); len(list) == 1 {
		bind := list[0]
		parentField := bind.GetParentField()
		reqName := bind.GetRequestField()
		reqFd := fieldByName(j.request, reqName)
		if reqFd == nil {
			report("%s: binding request_field %q is not a field on request message %s; set request_field to a field on the request", ref, reqName, j.request.FullName())
		} else if b.GetKeyField() != "" && reqName != b.GetKeyField() {
			report("%s: binding request_field %q must equal batch.key_field %q; set the binding request_field to batch.key_field", ref, reqName, b.GetKeyField())
		} else {
			bindings = append(bindings, &ir.Binding{RequestField: int32(reqFd.Number()), ParentField: parentField})
		}
		pf, status := t.lookupParentField(j, obj, parentField)
		switch status {
		case "missing":
			report("%s: binding parent_field %q is not a field on parent type %q; set parent_field to a GraphQL field name on %s or remove the binding", ref, parentField, obj.Name, obj.Name)
		case "nonproto-oneof":
			report("%s: binding parent_field %q on parent type %q comes from a oneof, not a proto field; bind to an object field that comes from a proto field", ref, parentField, obj.Name)
		case "nonproto-rpc":
			report("%s: binding parent_field %q on parent type %q is an RPC field, not a proto field; bind to an object field that comes from a proto field", ref, parentField, obj.Name)
		case "ok":
			if j.batchKeyElement.Name != "" && (pf.Type.List || pf.Type.Name != j.batchKeyElement.Name) {
				report("%s: parent field %q on %q has GraphQL type %s, but batch.key_field %q has element type %s; bind a non-list parent field with the same scalar type", ref, parentField, obj.Name, graphQLTypeString(pf.Type), b.GetKeyField(), j.batchKeyElement.Name)
			}
		default:
			report("%s: binding parent_field %q on parent type %q is not backed by a proto field; bind to an object field that comes from a proto field", ref, parentField, obj.Name)
		}
	}
	if !j.returnOK || j.batchKeyField == nil || j.batchEntityField == nil || j.batchEntityKeyField == nil {
		return nil, false
	}
	return t.buildRPCField(j, j.returnType, j.args, &ir.RPCSource{
		Procedure: procedureName(j.method),
		Bindings:  bindings,
		Batch: &ir.Batch{
			KeyField:     int32(j.batchKeyField.Number()),
			EntityField:  int32(j.batchEntityField.Number()),
			EntityKey:    int32(j.batchEntityKeyField.Number()),
			Group:        b.GetGroup(),
			MaxBatchSize: b.GetMaxBatchSize(),
		},
	}), ok
}

func (t *Translator) lookupParentField(j *resolverJob, obj *ir.Object, name string) (*ir.Field, string) {
	for _, f := range obj.Fields {
		if f.Name != name {
			continue
		}
		if f.Source.ProtoField != nil {
			return f, "ok"
		}
		if f.Source.Oneof != nil {
			return nil, "nonproto-oneof"
		}
		return nil, "nonproto-other"
	}
	if t.rpcFieldNames[j.resolver.GetParent()][name] {
		return nil, "nonproto-rpc"
	}
	if name == "_" {
		return nil, "nonproto-other"
	}
	return nil, "missing"
}

func (t *Translator) buildRPCField(j *resolverJob, typ ir.TypeRef, args []*ir.Argument, source *ir.RPCSource) *ir.Field {
	ref := string(j.method.FullName())
	name := resolverFieldName(j.method, j.resolver)
	if reason := invalidGraphQLNameReason(name); reason != "" {
		t.addError(ref, "%s: GraphQL field name %q %s; set (graphql.rpc).resolvers.field or rename the RPC", ref, name, reason)
	}
	var deprecation string
	if t.methodDeprecated(j.method) {
		deprecation = fmt.Sprintf("%s.%s is mark as deprecated in a *.proto file.", j.method.Parent().FullName(), j.method.Name())
	}
	return &ir.Field{
		Name:              name,
		Description:       description(j.method),
		DeprecationReason: deprecation,
		Type:              typ,
		Args:              args,
		Source:            ir.FieldSource{RPC: source},
	}
}

func (t *Translator) applyPendingFields(jobs []*resolverJob, pending []pendingField) {
	sort.SliceStable(pending, func(i, j int) bool {
		return pending[i].jobIndex < pending[j].jobIndex
	})
	rpcOrigins := map[*ir.Field]string{}
	for _, p := range pending {
		origin := string(jobs[p.jobIndex].method.FullName())
		rpcOrigins[p.field] = origin
		switch {
		case p.root == "Query":
			t.queryFields = append(t.queryFields, p.field)
		case p.root == "Mutation":
			t.mutationFields = append(t.mutationFields, p.field)
		default:
			p.object.Fields = append(p.object.Fields, p.field)
		}
	}
	t.checkRootFieldDuplicates("Query", t.queryFields, rpcOrigins)
	t.checkRootFieldDuplicates("Mutation", t.mutationFields, rpcOrigins)
	for _, obj := range t.objects {
		t.checkObjectFieldDuplicates(obj, rpcOrigins)
	}
}

func (t *Translator) checkRootFieldDuplicates(typeName string, fields []*ir.Field, origins map[*ir.Field]string) {
	if len(fields) == 0 {
		return
	}
	grouped := map[string][]string{}
	for _, f := range fields {
		grouped[f.Name] = append(grouped[f.Name], origins[f])
	}
	names := make([]string, 0, len(grouped))
	for name := range grouped {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		origins := grouped[name]
		if len(origins) < 2 {
			continue
		}
		sort.Strings(origins)
		origins = uniqueStrings(origins)
		t.addError(typeName, "%s: GraphQL field name %q is defined more than once on %s: %s; set distinct (graphql.rpc).resolvers.field values or rename the RPCs so field names are unique", typeName, name, typeName, strings.Join(origins, ", "))
	}
}

func (t *Translator) checkObjectFieldDuplicates(obj *ir.Object, rpcOrigins map[*ir.Field]string) {
	grouped := map[string][]string{}
	hasRPC := map[string]bool{}
	for _, f := range obj.Fields {
		origin := rpcOrigins[f]
		if origin == "" {
			origin = objectFieldOrigin(obj, f)
		} else {
			hasRPC[f.Name] = true
		}
		grouped[f.Name] = append(grouped[f.Name], origin)
	}
	names := make([]string, 0, len(grouped))
	for name := range grouped {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		origins := grouped[name]
		if len(origins) < 2 || !hasRPC[name] {
			continue
		}
		sort.Strings(origins)
		origins = uniqueStrings(origins)
		key := obj.Message
		if key == "" {
			key = obj.Name
		}
		t.addError(key, "%s: GraphQL field name %q is defined more than once on type %q: %s; set distinct (graphql.rpc).resolvers.field or (graphql.field).name values, or rename the RPC or proto field so the names are unique", key, name, obj.Name, strings.Join(origins, ", "))
	}
}

func objectFieldOrigin(obj *ir.Object, f *ir.Field) string {
	switch {
	case f.Source.Oneof != nil:
		return obj.Message + "." + f.Source.Oneof.Name
	case f.Source.ProtoField != nil:
		return obj.Message + "." + f.Name
	default:
		return obj.Message + "." + f.Name
	}
}
