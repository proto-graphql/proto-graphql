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

	jobs := t.collectJobs(svc)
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
		t.validateJobNames(j)
	}
	// All declarations' arguments and return types seed reachability in one
	// pass, so object parents can be looked up once afterwards.
	for _, j := range jobs {
		j.prepOK, j.returnOK = t.prepareJob(j)
	}
	t.checkDuplicateFields(jobs)

	var pending []pendingField
	for i, j := range jobs {
		parent := j.resolver.GetParent()
		if parent == "" {
			continue
		}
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
			continue
		}
		obj, nonObjectKind, ambiguous := t.findParentObject(parent)
		if ambiguous {
			continue
		}
		if nonObjectKind != "" {
			ref := string(j.method.FullName())
			t.addError(ref, "%s: parent type %q is a GraphQL %s, not an object type; set resolvers.parent to an object type name", ref, parent, nonObjectKind)
			continue
		}
		if obj == nil {
			ref := string(j.method.FullName())
			t.addError(ref, "%s: parent type %q is not a reachable object type in this service; adding a field to a type from another subgraph is not supported yet; use an object type defined in this service or remove this resolver", ref, parent)
			continue
		}
		var field *ir.Field
		var phaseOK bool
		if j.opts.GetBatch() != nil {
			field, phaseOK = t.processBatchObjectJob(j, obj)
		} else {
			field, phaseOK = t.processObjectJob(j, obj)
		}
		if j.prepOK && phaseOK && field != nil {
			pending = append(pending, pendingField{jobIndex: i, object: obj, field: field})
		}
	}

	t.applyPendingFields(jobs, pending)
	return t.Build()
}

func (t *Translator) collectJobs(svc protoreflect.ServiceDescriptor) []*resolverJob {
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
	return jobs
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

func protoFieldsMatch(a, b protoreflect.FieldDescriptor) bool {
	if a == nil || b == nil {
		return false
	}
	if a.Kind() != b.Kind() || a.IsList() != b.IsList() {
		return false
	}
	switch a.Kind() {
	case protoreflect.EnumKind:
		return a.Enum().FullName() == b.Enum().FullName()
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return a.Message().FullName() == b.Message().FullName()
	default:
		return true
	}
}

func protoFieldTypeString(fd protoreflect.FieldDescriptor) string {
	if fd == nil {
		return "<unknown>"
	}
	prefix := ""
	if fd.IsList() {
		prefix = "repeated "
	}
	switch fd.Kind() {
	case protoreflect.EnumKind:
		return prefix + "enum " + string(fd.Enum().FullName())
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return prefix + fd.Kind().String() + " " + string(fd.Message().FullName())
	default:
		return prefix + fd.Kind().String()
	}
}

func (t *Translator) validateJobNames(j *resolverJob) {
	ref := string(j.method.FullName())
	r := j.resolver
	parent := r.GetParent()
	name := resolverFieldName(j.method, r)
	if reason := invalidGraphQLNameReason(name); reason != "" {
		t.addError(ref, "%s: GraphQL field name %q %s; set (graphql.rpc).resolvers.field or rename the RPC", ref, name, reason)
	}
	if parent == "" {
		t.addError(ref, "%s: resolver parent is empty; set parent to \"Query\", \"Mutation\", or the GraphQL name of an object type", ref)
	} else if parent == "Mutation" {
		return
	}
	exclude := t.argExclusions(j)
	byName := map[string][]string{}
	for i := 0; i < j.request.Fields().Len(); i++ {
		fd := j.request.Fields().Get(i)
		if exclude[int32(fd.Number())] {
			continue
		}
		if isOutputOnlyField(fd) || t.isIgnoredField(fd) || fd.IsMap() {
			continue
		}
		argName := t.fieldName(fd)
		t.validateFieldName(argName, string(fd.FullName()))
		byName[argName] = append(byName[argName], string(fd.FullName()))
	}
	names := make([]string, 0, len(byName))
	for argName := range byName {
		names = append(names, argName)
	}
	sort.Strings(names)
	for _, argName := range names {
		protos := byName[argName]
		if len(protos) < 2 {
			continue
		}
		sort.Strings(protos)
		t.addError(ref, "%s: GraphQL argument name %q is used by multiple request fields: %s; set (graphql.field).name or rename the proto fields so argument names are unique", ref, argName, strings.Join(protos, ", "))
	}
}

// argExclusions returns the request fields that are supplied by the parent or
// hidden because a sibling of their oneof is bound. Setting a bound oneof
// member together with another member of the same oneof would conflict with
// the value passed from the parent.
func (t *Translator) argExclusions(j *resolverJob) map[int32]bool {
	parent := j.resolver.GetParent()
	if parent == "Query" || parent == "Mutation" {
		return nil
	}
	var names []string
	if j.opts.GetBatch() != nil {
		if key := j.opts.GetBatch().GetKeyField(); key != "" {
			names = append(names, key)
		}
	}
	for _, b := range j.resolver.GetBindings() {
		if name := b.GetRequestField(); name != "" {
			names = append(names, name)
		}
	}
	return t.excludeRequestFields(j.request, names)
}

func (t *Translator) excludeRequestFields(md protoreflect.MessageDescriptor, names []string) map[int32]bool {
	out := map[int32]bool{}
	for _, name := range names {
		fd := fieldByName(md, name)
		if fd == nil {
			continue
		}
		out[int32(fd.Number())] = true
		if od := fd.ContainingOneof(); od != nil && !od.IsSynthetic() {
			for i := 0; i < od.Fields().Len(); i++ {
				out[int32(od.Fields().Get(i).Number())] = true
			}
		}
	}
	return out
}

func (t *Translator) prepareJob(j *resolverJob) (prepOK, returnOK bool) {
	ref := string(j.method.FullName())
	parent := j.resolver.GetParent()
	ok := true
	if (parent == "Query" || parent == "Mutation") && len(j.resolver.GetBindings()) > 0 {
		ok = false
		t.addError(ref, "%s: resolvers.parent %q does not allow bindings; remove bindings or set parent to an object type", ref, parent)
	}
	if parent == "Mutation" {
		if string(j.request.FullName()) != emptyMessageFullName {
			refType, inOK := t.AddInputMessage(j.request)
			if !inOK {
				ok = false
			} else if refType.Kind != ir.KindInput {
				ok = false
				t.addError(ref, "%s: mutation request message %s becomes a GraphQL %s type %q, not an input type; remove the scalar mapping for this message or expose the RPC differently", ref, j.request.FullName(), refType.Kind, refType.Name)
			} else {
				j.inputArg = true
				j.args = []*ir.Argument{{
					Name: "input",
					Type: ir.TypeRef{Name: refType.Name, Kind: refType.Kind, Nullable: false},
				}}
			}
		}
	} else if parent == "Query" {
		if string(j.request.FullName()) != emptyMessageFullName {
			var argsOK bool
			j.args, argsOK = t.buildArguments(j, nil)
			if !argsOK {
				ok = false
			}
		}
	} else if j.opts.GetBatch() != nil {
		prepOK = t.prepareBatchJob(j)
		return ok && prepOK, j.returnOK
	} else if string(j.request.FullName()) != emptyMessageFullName {
		exclude := t.argExclusions(j)
		var argsOK bool
		j.args, argsOK = t.buildArguments(j, exclude)
		if !argsOK {
			ok = false
		}
	}
	typ, responseField, returnsTrue, retOK := t.resolveResponse(j)
	j.returnType, j.responseField, j.returnsTrue, j.returnOK = typ, responseField, returnsTrue, retOK
	return ok && retOK, retOK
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
		report("%s: batch.entity_key is required; set (graphql.rpc).batch.entity_key to a non-repeated scalar field on the entity message", ref)
	}
	if b.GetKeyField() != "" {
		keyFd := fieldByName(j.request, b.GetKeyField())
		if keyFd == nil {
			report("%s: batch.key_field %q is not a field on request message %s; set batch.key_field to a repeated string or 32/64-bit integer field on the request", ref, b.GetKeyField(), j.request.FullName())
		} else if !keyFd.IsList() || keyFd.IsMap() {
			report("%s: batch.key_field %q on %s must be a repeated scalar field; set batch.key_field to a repeated string or 32/64-bit integer field", ref, b.GetKeyField(), j.request.FullName())
		} else if !isBatchKeyKind(keyFd.Kind()) {
			report("%s: batch.key_field %q on %s has unsupported element type %s; use a repeated string or 32/64-bit integer field (wrapper message types are not supported)", ref, b.GetKeyField(), j.request.FullName(), keyFd.Kind())
		} else {
			j.batchKeyField = keyFd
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
			report("%s: batch.entity_key %q is not a field on entity message %s; set batch.entity_key to a non-repeated scalar field matching batch.key_field", ref, b.GetEntityKey(), entityMsg.FullName())
		} else if ek.IsList() || ek.IsMap() {
			report("%s: batch.entity_key %q on %s must not be repeated; set batch.entity_key to a single key field", ref, b.GetEntityKey(), entityMsg.FullName())
		} else if !isBatchKeyKind(ek.Kind()) {
			report("%s: batch.entity_key %q on %s must have a scalar proto kind (string or 32/64-bit integer), got %s; wrapper message types are not supported", ref, b.GetEntityKey(), entityMsg.FullName(), ek.Kind())
		} else if j.batchKeyField != nil && ek.Kind() != j.batchKeyField.Kind() {
			report("%s: batch.entity_key %q on %s has proto kind %s, but batch.key_field %q has element kind %s; make the proto kinds match", ref, b.GetEntityKey(), entityMsg.FullName(), ek.Kind(), b.GetKeyField(), j.batchKeyField.Kind())
		} else {
			j.batchEntityKeyField = ek
		}
	}
	bindings := r.GetBindings()
	if len(bindings) != 1 {
		report("%s: a batch RPC used as an object field requires exactly one binding whose request_field is batch.key_field %q; found %d bindings", ref, b.GetKeyField(), len(bindings))
	} else if b.GetKeyField() != "" && bindings[0].GetRequestField() != b.GetKeyField() {
		report("%s: binding request_field %q must equal batch.key_field %q; set the binding request_field to batch.key_field", ref, bindings[0].GetRequestField(), b.GetKeyField())
	}
	if string(j.request.FullName()) != emptyMessageFullName {
		var argsOK bool
		j.args, argsOK = t.buildArguments(j, t.argExclusions(j))
		if !argsOK {
			ok = false
		}
	}
	if entityMsg != nil && j.batchEntityField != nil {
		refType, outOK := t.AddOutputMessage(entityMsg)
		if outOK {
			if refType.Kind != ir.KindObject {
				report("%s: batch.entity_field %q on %s becomes a GraphQL %s type %q, not an object type; use an entity message that becomes an object type", ref, b.GetEntityField(), j.response.FullName(), refType.Kind, refType.Name)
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
	for i := 0; i < j.request.Fields().Len(); i++ {
		fd := j.request.Fields().Get(i)
		if exclude[int32(fd.Number())] {
			continue
		}
		if isOutputOnlyField(fd) || t.isIgnoredField(fd) {
			continue
		}
		if fd.IsMap() {
			t.addMapError(fd)
			ok = false
			continue
		}
		before := len(t.errs)
		f, fieldOK := t.AddInputField(fd)
		if !fieldOK {
			ok = false
			if (fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind) && t.isIgnoredInputType(fd.Message()) {
				t.addError(ref, "%s: request field %s references message %s whose input type is not generated (ignored via (graphql.input_type).ignore); remove the ignore option or set (graphql.rpc).ignore = true", ref, fd.FullName(), fd.Message().FullName())
			} else if len(t.errs) == before {
				t.addError(ref, "%s: request field %s cannot be translated to a GraphQL argument type; make the field translatable or set (graphql.rpc).ignore = true", ref, fd.FullName())
			}
			continue
		}
		args = append(args, &ir.Argument{
			Name:              f.Name,
			Description:       f.Description,
			DeprecationReason: f.DeprecationReason,
			Type:              f.Type,
			RequestField:      f.Number,
		})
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
		if fd.IsMap() {
			t.addMapError(fd)
			return ir.TypeRef{}, 0, false, false
		}
		f, ok := t.AddOutputField(fd)
		if !ok {
			t.addError(ref, "%s: response field %q on %s cannot be translated as an output field; choose another response_field or remove it", ref, responseField, j.response.FullName())
			return ir.TypeRef{}, 0, false, false
		}
		return f.Type, int32(fd.Number()), false, true
	}
	refType, ok := t.AddOutputMessage(j.response)
	if !ok {
		return ir.TypeRef{}, 0, false, false
	}
	if refType.Kind != ir.KindObject {
		t.addError(ref, "%s: response message %s becomes a GraphQL %s type %q, not an object type; set resolvers.response_field to return a field of the response instead", ref, j.response.FullName(), refType.Kind, refType.Name)
		return ir.TypeRef{}, 0, false, false
	}
	return ir.TypeRef{Name: refType.Name, Kind: refType.Kind, Nullable: false}, 0, false, true
}

func (t *Translator) findParentObject(name string) (obj *ir.Object, nonObjectKind string, ambiguous bool) {
	var matches []*ir.Object
	for _, o := range t.objects {
		if o.Name == name {
			matches = append(matches, o)
		}
	}
	if len(matches) == 1 {
		return matches[0], "", false
	}
	if len(matches) > 1 {
		return nil, "", true
	}
	for _, in := range t.inputs {
		if in.Name == name {
			return nil, "input type", false
		}
	}
	for _, e := range t.enums {
		if e.Name == name {
			return nil, "enum type", false
		}
	}
	for _, u := range t.unions {
		if u.Name == name {
			return nil, "union type", false
		}
	}
	if isBuiltinScalar(name) || t.usedScalars[name] || t.isScalarName(name) {
		return nil, "scalar type", false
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
	ref := string(j.method.FullName())
	r := j.resolver
	ok := true
	report := func(format string, args ...any) {
		ok = false
		t.addError(ref, format, args...)
	}
	var bindings []*ir.Binding
	seen := map[string]bool{}
	boundOneof := map[protoreflect.FullName]protoreflect.FieldDescriptor{}
	for _, b := range r.GetBindings() {
		reqName := b.GetRequestField()
		parentField := b.GetParentField()
		if seen[reqName] {
			report("%s: binding request_field %q is specified more than once; bind each request field once", ref, reqName)
			continue
		}
		seen[reqName] = true
		reqFd := fieldByName(j.request, reqName)
		if reqFd == nil {
			report("%s: binding request_field %q is not a field on request message %s; set request_field to a field on the request or remove the binding", ref, reqName, j.request.FullName())
		} else if reqFd.IsMap() {
			t.addMapError(reqFd)
			ok = false
		} else if od := reqFd.ContainingOneof(); od != nil && !od.IsSynthetic() {
			oneofKey := od.FullName()
			if first, exists := boundOneof[oneofKey]; exists {
				report("%s: binding request fields %s and %s are members of the same oneof %s; bind at most one member of a oneof", ref, first.FullName(), reqFd.FullName(), od.FullName())
			} else {
				boundOneof[oneofKey] = reqFd
			}
		}
		pf, pfd, status := t.lookupParentField(j, obj, parentField)
		switch status {
		case "missing":
			report("%s: binding parent_field %q is not a field on parent type %q; set parent_field to a GraphQL field name on %s or remove the binding", ref, parentField, obj.Name, obj.Name)
		case "nonproto-oneof":
			report("%s: binding parent_field %q on parent type %q comes from a oneof, not a proto field; bind to an object field that comes from a proto field", ref, parentField, obj.Name)
		case "nonproto-rpc":
			report("%s: binding parent_field %q on parent type %q is an RPC field, not a proto field; bind to an object field that comes from a proto field", ref, parentField, obj.Name)
		case "ok":
			if reqFd != nil && pfd != nil && !protoFieldsMatch(reqFd, pfd) {
				report("%s: binding request field %s has proto type %s, but parent field %s has proto type %s; bind fields with the same proto kind and list shape", ref, reqFd.FullName(), protoFieldTypeString(reqFd), pfd.FullName(), protoFieldTypeString(pfd))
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
		_, pfd, status := t.lookupParentField(j, obj, parentField)
		switch status {
		case "missing":
			report("%s: binding parent_field %q is not a field on parent type %q; set parent_field to a GraphQL field name on %s or remove the binding", ref, parentField, obj.Name, obj.Name)
		case "nonproto-oneof":
			report("%s: binding parent_field %q on parent type %q comes from a oneof, not a proto field; bind to an object field that comes from a proto field", ref, parentField, obj.Name)
		case "nonproto-rpc":
			report("%s: binding parent_field %q on parent type %q is an RPC field, not a proto field; bind to an object field that comes from a proto field", ref, parentField, obj.Name)
		case "ok":
			if j.batchKeyField != nil && pfd != nil && (pfd.IsList() || pfd.Kind() != j.batchKeyField.Kind()) {
				report("%s: parent field %s has proto type %s, but batch.key_field %s has element kind %s; bind a non-list parent field with the same proto kind", ref, pfd.FullName(), protoFieldTypeString(pfd), j.batchKeyField.FullName(), j.batchKeyField.Kind())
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

func (t *Translator) lookupParentField(j *resolverJob, obj *ir.Object, name string) (*ir.Field, protoreflect.FieldDescriptor, string) {
	for _, f := range obj.Fields {
		if f.Name != name {
			continue
		}
		if f.Source.ProtoField == nil {
			if f.Source.Oneof != nil {
				return nil, nil, "nonproto-oneof"
			}
			return nil, nil, "nonproto-other"
		}
		return f, t.parentProtoField(obj, f.Source.ProtoField.Number), "ok"
	}
	if t.rpcFieldNames[j.resolver.GetParent()][name] {
		return nil, nil, "nonproto-rpc"
	}
	if name == "_" {
		return nil, nil, "nonproto-other"
	}
	return nil, nil, "missing"
}

func (t *Translator) parentProtoField(obj *ir.Object, number int32) protoreflect.FieldDescriptor {
	md := t.messageDescs[obj.Message]
	if md == nil {
		return nil
	}
	return md.Fields().ByNumber(protoreflect.FieldNumber(number))
}

func (t *Translator) buildRPCField(j *resolverJob, typ ir.TypeRef, args []*ir.Argument, source *ir.RPCSource) *ir.Field {
	var deprecation string
	if t.methodDeprecated(j.method) {
		deprecation = fmt.Sprintf("%s.%s is mark as deprecated in a *.proto file.", j.method.Parent().FullName(), j.method.Name())
	}
	return &ir.Field{
		Name:              resolverFieldName(j.method, j.resolver),
		Description:       description(j.method),
		DeprecationReason: deprecation,
		Type:              typ,
		Args:              args,
		Source:            ir.FieldSource{RPC: source},
	}
}

type duplicateFieldEntry struct {
	origin string
	rpc    bool
}

func (t *Translator) checkDuplicateFields(jobs []*resolverJob) {
	groups := map[string]map[string][]duplicateFieldEntry{}
	add := func(parent, field, origin string, rpc bool) {
		if groups[parent] == nil {
			groups[parent] = map[string][]duplicateFieldEntry{}
		}
		groups[parent][field] = append(groups[parent][field], duplicateFieldEntry{origin: origin, rpc: rpc})
	}
	for _, j := range jobs {
		add(j.resolver.GetParent(), resolverFieldName(j.method, j.resolver), string(j.method.FullName()), true)
	}
	parentObjectFull := map[string]string{}
	for _, obj := range t.objects {
		parentObjectFull[obj.Name] = obj.Message
		for _, f := range obj.Fields {
			add(obj.Name, f.Name, t.objectFieldProtoFullName(obj, f), false)
		}
	}
	parents := make([]string, 0, len(groups))
	for parent := range groups {
		parents = append(parents, parent)
	}
	sort.Strings(parents)
	for _, parent := range parents {
		fields := groups[parent]
		names := make([]string, 0, len(fields))
		for name := range fields {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			entries := fields[name]
			if len(entries) < 2 {
				continue
			}
			hasRPC := false
			origins := make([]string, 0, len(entries))
			for _, e := range entries {
				if e.rpc {
					hasRPC = true
				}
				origins = append(origins, e.origin)
			}
			if !hasRPC {
				continue
			}
			sort.Strings(origins)
			origins = uniqueStrings(origins)
			if parent == "Query" || parent == "Mutation" {
				t.addError(parent, "%s: GraphQL field name %q is defined more than once on %s: %s; set distinct (graphql.rpc).resolvers.field values or rename the RPCs so field names are unique", parent, name, parent, strings.Join(origins, ", "))
				continue
			}
			key := parent
			if full := parentObjectFull[parent]; full != "" {
				key = full
			}
			t.addError(key, "%s: GraphQL field name %q is defined more than once on type %q: %s; set distinct (graphql.rpc).resolvers.field or (graphql.field).name values, or rename the RPC or proto field so the names are unique", key, name, parent, strings.Join(origins, ", "))
		}
	}
}

func (t *Translator) objectFieldProtoFullName(obj *ir.Object, f *ir.Field) string {
	md := t.messageDescs[obj.Message]
	switch {
	case f.Source.ProtoField != nil && md != nil:
		if fd := md.Fields().ByNumber(protoreflect.FieldNumber(f.Source.ProtoField.Number)); fd != nil {
			return string(fd.FullName())
		}
	case f.Source.Oneof != nil && md != nil:
		if od := md.Oneofs().ByName(protoreflect.Name(f.Source.Oneof.Name)); od != nil {
			return string(od.FullName())
		}
	}
	return obj.Message + "." + f.Name
}

func (t *Translator) applyPendingFields(jobs []*resolverJob, pending []pendingField) {
	sort.SliceStable(pending, func(i, j int) bool {
		return pending[i].jobIndex < pending[j].jobIndex
	})
	for _, p := range pending {
		switch {
		case p.root == "Query":
			t.queryFields = append(t.queryFields, p.field)
		case p.root == "Mutation":
			t.mutationFields = append(t.mutationFields, p.field)
		default:
			p.object.Fields = append(p.object.Fields, p.field)
		}
	}
}
