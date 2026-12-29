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

	lookup       bool
	internal     bool
	lookupTarget *lookupTarget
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
	t.resolvePendingReferences()

	var pending []pendingField
	for i, j := range jobs {
		parent := j.resolver.GetParent()
		if parent == "" {
			continue
		}
		if parent == "Query" || parent == "Mutation" {
			if j.prepOK && j.returnOK {
				source := &ir.RPCSource{
					Procedure:     procedureName(j.method),
					InputArg:      j.inputArg,
					ResponseField: j.responseField,
					ReturnsTrue:   j.returnsTrue,
				}
				if j.lookup && j.opts.GetBatch() != nil {
					b := j.opts.GetBatch()
					source.ResponseField = 0
					source.Batch = &ir.Batch{
						KeyField:     int32(j.batchKeyField.Number()),
						EntityField:  int32(j.batchEntityField.Number()),
						EntityKey:    int32(j.batchEntityKeyField.Number()),
						MaxBatchSize: b.GetMaxBatchSize(),
					}
				}
				field := t.buildRPCField(j, j.returnType, j.args, source)
				if j.lookup {
					field.Lookup = true
					if j.lookupTarget != nil {
						t.setEntityResolver(j)
						if !j.internal {
							j.lookupTarget.obj.Lookup = field.Name
						}
					}
					if j.internal {
						t.sawQueryFields = true
						if t.queryOrigins[field.Name] == "" {
							t.queryOrigins[field.Name] = string(j.method.FullName())
						}
						continue
					}
				}
				pending = append(pending, pendingField{jobIndex: i, root: parent, field: field})
			}
			continue
		}
		if j.lookup {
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
			var otherOK bool
			obj, otherOK = t.resolveOtherParent(j)
			if !otherOK {
				continue
			}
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

	t.finalizeOtherObjects()
	t.checkDuplicateFields(jobs)
	t.applyPendingFields(jobs, pending)
	t.addAutoLookups()
	t.applyFederationDialect()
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
		resolvers := rpcOpts.GetResolvers()
		if len(resolvers) == 0 {
			continue
		}
		t.graphqlOptions = true
		t.checkDeclaredMessages(md)
		if md.IsStreamingClient() || md.IsStreamingServer() {
			t.addError(ref, "%s: streaming RPC cannot be exposed as a GraphQL field; remove (graphql.rpc).resolvers or set (graphql.rpc).ignore = true", ref)
			continue
		}
		for _, r := range resolvers {
			fed := r.GetFederation()
			jobs = append(jobs, &resolverJob{
				method:   md,
				opts:     rpcOpts,
				resolver: r,
				request:  md.Input(),
				response: md.Output(),
				lookup:   fed.GetLookup(),
				internal: fed.GetInternal(),
			})
		}
	}
	return jobs
}

// checkDeclaredMessages validates options on the request and response messages
// of an RPC that is exposed by the service, whether or not either message
// becomes a GraphQL type.
func (t *Translator) checkDeclaredMessages(md protoreflect.MethodDescriptor) {
	request := md.Input()
	response := md.Output()
	if t.objectTypeOptions(request).GetInterface() {
		t.addInterfaceError(request)
	}
	if t.objectTypeOptions(response).GetInterface() {
		t.addInterfaceError(response)
	}
	t.checkFile(request.ParentFile())
	t.checkFile(response.ParentFile())
	if t.isIgnoredInputType(request) {
		t.addIgnoredRootError(request)
	}
	if t.isIgnoredType(response) {
		t.addIgnoredRootError(response)
	}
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
	if parent == "Query" && reservedQueryFields[name] {
		t.addError(ref, "%s: GraphQL field name %q is reserved for the runtime; set (graphql.rpc).resolvers.field to a different name", ref, name)
	}
	if fed := r.GetFederation(); fed.GetInternal() && !fed.GetLookup() {
		t.addError(ref, "%s: (graphql.rpc).resolvers.federation.internal requires federation.lookup = true on the same resolver; set federation.lookup = true or remove federation.internal", ref)
	}
	if parent == "" {
		t.addError(ref, "%s: resolver parent is empty; set parent to \"Query\", \"Mutation\", or the GraphQL name of an object type", ref)
	} else if parent == "Mutation" {
		return
	}
	if j.lookup && j.opts.GetBatch() != nil {
		return
	}
	exclude := t.argExclusions(j)
	byName := map[string][]string{}
	for i := 0; i < j.request.Fields().Len(); i++ {
		fd := j.request.Fields().Get(i)
		if o := fd.ContainingOneof(); o != nil && !o.IsSynthetic() {
			continue
		}
		if exclude[int32(fd.Number())] {
			continue
		}
		if t.isIgnoredInputField(fd) || fd.IsMap() {
			continue
		}
		argName := t.fieldName(fd)
		t.validateFieldName(argName, string(fd.FullName()))
		byName[argName] = append(byName[argName], string(fd.FullName()))
	}
	for i := 0; i < j.request.Oneofs().Len(); i++ {
		od := j.request.Oneofs().Get(i)
		if !t.oneofExposesInput(od) {
			continue
		}
		if t.oneofMembersExcluded(od, exclude) {
			continue
		}
		argName := camelCase(string(od.Name()))
		t.validateFieldName(argName, string(od.FullName()))
		byName[argName] = append(byName[argName], string(od.FullName()))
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
	if j.lookup {
		return t.prepareLookupJob(j)
	}
	ref := string(j.method.FullName())
	parent := j.resolver.GetParent()
	ok := true
	requestIgnored := t.isIgnoredInputType(j.request)
	if requestIgnored {
		t.addIgnoredRootError(j.request)
		ok = false
	}
	if (parent == "Query" || parent == "Mutation") && len(j.resolver.GetBindings()) > 0 {
		ok = false
		t.addError(ref, "%s: resolvers.parent %q does not allow bindings; remove bindings or set parent to an object type", ref, parent)
	}
	if parent == "Mutation" {
		if !requestIgnored && string(j.request.FullName()) != emptyMessageFullName {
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
		if !requestIgnored && string(j.request.FullName()) != emptyMessageFullName {
			var argsOK bool
			j.args, argsOK = t.buildArguments(j, nil)
			if !argsOK {
				ok = false
			}
		}
	} else if j.opts.GetBatch() != nil {
		prepOK = t.prepareBatchJob(j)
		return ok && prepOK, j.returnOK
	} else if !requestIgnored && string(j.request.FullName()) != emptyMessageFullName {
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

func (t *Translator) prepareLookupJob(j *resolverJob) (bool, bool) {
	ref := string(j.method.FullName())
	parent := j.resolver.GetParent()
	if parent != "Query" {
		t.addError(ref, "%s: a lookup field must have parent \"Query\"; set resolvers.parent to \"Query\" or remove federation.lookup from this resolver", ref)
		return false, false
	}
	ok := true
	if len(j.resolver.GetBindings()) > 0 {
		t.addError(ref, "%s: resolvers.parent %q does not allow bindings; remove bindings or set parent to an object type", ref, parent)
		ok = false
	}
	requestIgnored := t.isIgnoredInputType(j.request)
	if requestIgnored {
		t.addIgnoredRootError(j.request)
		ok = false
	}
	if j.opts.GetBatch() != nil {
		return t.prepareBatchLookupJob(j, ok)
	}
	if !requestIgnored && string(j.request.FullName()) != emptyMessageFullName {
		var argsOK bool
		j.args, argsOK = t.buildArguments(j, nil)
		if !argsOK {
			ok = false
		}
	}
	target, responseField, retOK := t.lookupGetResponse(j)
	if !retOK {
		return false, false
	}
	origin := fmt.Sprintf("%s (Query.%s)", ref, resolverFieldName(j.method, j.resolver))
	candidate := protoreflect.MessageDescriptor(nil)
	if responseField != 0 {
		if fd := fieldByName(j.response, j.resolver.GetResponseField()); fd != nil && (fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind) {
			candidate = fd.Message()
		}
	} else if string(j.response.FullName()) != emptyMessageFullName {
		candidate = j.response
	}
	t.recordLookupDecl(candidate, origin)
	j.lookupTarget = target
	j.responseField = responseField
	j.returnType = ir.TypeRef{Name: target.obj.Name, Kind: ir.KindObject, Nullable: true}
	j.returnOK = true
	if !requestIgnored {
		if !t.validateLookupArgument(ref, j.args, target, j.request) {
			ok = false
		}
	}
	return ok, true
}

func (t *Translator) lookupGetResponse(j *resolverJob) (*lookupTarget, int32, bool) {
	ref := string(j.method.FullName())
	if t.isIgnoredType(j.response) {
		t.addIgnoredRootError(j.response)
		return nil, 0, false
	}
	if string(j.response.FullName()) == emptyMessageFullName {
		t.addError(ref, "%s: a lookup field must return a single entity of this service; google.protobuf.Empty is not an entity; make a lookup of an RPC that returns the entity message", ref)
		return nil, 0, false
	}
	responseField := j.resolver.GetResponseField()
	if responseField != "" {
		fd := fieldByName(j.response, responseField)
		if fd == nil {
			t.addError(ref, "%s: response message %s has no field %q; set resolvers.response_field to a field on the response message or remove it to return the whole response", ref, j.response.FullName(), responseField)
			return nil, 0, false
		}
		if t.isIgnoredOutputField(fd) {
			t.addError(ref, "%s: response field %q on %s is not exposed as an output field (it is ignored or Input only); choose another response_field or remove it", ref, responseField, j.response.FullName())
			return nil, 0, false
		}
		if fd.IsMap() {
			t.addMapError(fd)
			return nil, 0, false
		}
		if refInfo := t.validateFieldReference(fd); refInfo.present {
			t.addError(ref, "%s: response_field %q on %s refers to a field with (graphql.field).federation.reference, which is not supported as response_field; remove response_field to return the whole response", ref, responseField, j.response.FullName())
			return nil, 0, false
		}
		if fd.IsList() {
			if msg, ok := t.lookupResponseEntityFieldError(ref, j.response); ok {
				t.addError(ref, "%s", msg)
				return nil, 0, false
			}
			t.addError(ref, "%s: a lookup field must return a single entity, not a list; choose a non-repeated entity field for response_field %q or remove response_field", ref, responseField)
			return nil, 0, false
		}
		if fd.Kind() != protoreflect.MessageKind && fd.Kind() != protoreflect.GroupKind {
			t.addError(ref, "%s: a lookup field must return a single entity of this service; response_field %q on %s is not an entity message; return an entity message or choose an entity field", ref, responseField, j.response.FullName())
			return nil, 0, false
		}
		if _, ok := t.addOutputField(fd, true); !ok {
			t.addError(ref, "%s: response field %q on %s cannot be translated as an output field; choose another response_field or remove it", ref, responseField, j.response.FullName())
			return nil, 0, false
		}
		target, ok := t.lookupTargetForMessage(ref, fd.Message())
		if !ok {
			return nil, 0, false
		}
		return target, int32(fd.Number()), true
	}
	if t.objectTypeOptions(j.response).GetSquashUnion() {
		t.squashOneof(j.response)
	}
	if ek := t.entityKey(j.response); !ek.declared {
		if msg, ok := t.lookupResponseEntityFieldError(ref, j.response); ok {
			t.addError(ref, "%s", msg)
			return nil, 0, false
		}
	}
	target, ok := t.lookupTargetForMessage(ref, j.response)
	if !ok {
		return nil, 0, false
	}
	return target, 0, true
}

func (t *Translator) lookupResponseEntityFieldError(ref string, response protoreflect.MessageDescriptor) (string, bool) {
	singles, lists := t.lookupResponseEntityFields(response)
	if len(singles) > 0 {
		var target string
		if len(singles) == 1 {
			target = fmt.Sprintf("set resolvers.response_field = %q", singles[0])
		} else {
			quoted := make([]string, len(singles))
			for i, name := range singles {
				quoted[i] = fmt.Sprintf("%q", name)
			}
			target = "set resolvers.response_field to one of " + strings.Join(quoted, ", ")
		}
		return fmt.Sprintf("%s: a lookup field must return a single entity of this service; response message %s is not an entity; if the response message itself is the entity, declare (graphql.object_type).federation.key on %s; to return an entity field, %s", ref, response.FullName(), response.FullName(), target), true
	}
	if len(lists) > 0 {
		return fmt.Sprintf("%s: a lookup field must return a single entity of this service; response message %s is not an entity; a lookup returns one entity, not a list, so choose a non-repeated entity field with response_field, declare (graphql.object_type).federation.key on %s if the response message itself is the entity, or declare (graphql.rpc).batch and use the RPC as a BatchGet-form lookup if it returns a list of entities", ref, response.FullName(), response.FullName()), true
	}
	return "", false
}

func (t *Translator) lookupResponseEntityFields(md protoreflect.MessageDescriptor) (singles, lists []string) {
	for i := 0; i < md.Fields().Len(); i++ {
		fd := md.Fields().Get(i)
		if o := fd.ContainingOneof(); o != nil && !o.IsSynthetic() {
			continue
		}
		if fd.IsMap() {
			continue
		}
		if fd.Kind() != protoreflect.MessageKind && fd.Kind() != protoreflect.GroupKind {
			continue
		}
		if t.isIgnoredOutputField(fd) {
			continue
		}
		if fed := t.fieldOptions(fd).GetFederation(); fed != nil && fed.GetReference() != nil {
			continue
		}
		if ek := t.entityKey(fd.Message()); ek.declared && ek.valid {
			if fd.IsList() {
				lists = append(lists, string(fd.Name()))
			} else {
				singles = append(singles, string(fd.Name()))
			}
		}
	}
	return singles, lists
}

func (t *Translator) prepareBatchLookupJob(j *resolverJob, ok bool) (bool, bool) {
	ref := string(j.method.FullName())
	if t.objectTypeOptions(j.request).GetSquashUnion() {
		t.squashOneof(j.request)
	}
	b := j.opts.GetBatch()
	report := func(format string, args ...any) {
		ok = false
		t.addError(ref, format, args...)
	}
	if j.resolver.GetResponseField() != "" {
		report("%s: a batch lookup field cannot set response_field; remove response_field", ref)
	}
	if b.GetGroup() {
		report("%s: a batch lookup field cannot use batch.group = true; a lookup must return one entity per key; remove group", ref)
	}
	keyFd, entityFd, entityKeyFd := t.validateBatchFields(ref, j.request, j.response, b, report)
	j.batchKeyField, j.batchEntityField, j.batchEntityKeyField = keyFd, entityFd, entityKeyFd
	var entityMsg protoreflect.MessageDescriptor
	if entityFd != nil {
		entityMsg = entityFd.Message()
	} else {
		entityMsg = batchEntityMessage(j.response, b.GetEntityField())
	}
	var target *lookupTarget
	if entityFd != nil {
		ek := t.entityKey(entityMsg)
		if !ek.declared {
			report("%s: batch.entity_field %q message %s is not a federation entity; declare (graphql.object_type).federation.key on the message or choose an entity message", ref, b.GetEntityField(), entityMsg.FullName())
		} else if ek.valid && b.GetEntityKey() != "" && b.GetEntityKey() != string(ek.fd.Name()) {
			report("%s: batch.entity_key %q does not match the federation key field %q of entity message %s; set batch.entity_key to the entity's key field", ref, b.GetEntityKey(), ek.fd.Name(), entityMsg.FullName())
		}
		if ek.declared {
			var targetOK bool
			target, targetOK = t.lookupTargetForMessage(ref, entityMsg)
			if !targetOK {
				ok = false
			}
		}
	}
	t.recordLookupDecl(entityMsg, fmt.Sprintf("%s (Query.%s)", ref, resolverFieldName(j.method, j.resolver)))
	if keyFd != nil {
		for i := 0; i < j.request.Fields().Len(); i++ {
			fd := j.request.Fields().Get(i)
			if fd.Number() == keyFd.Number() {
				continue
			}
			if o := fd.ContainingOneof(); o != nil && !o.IsSynthetic() {
				continue
			}
			if t.isIgnoredInputField(fd) {
				continue
			}
			if t.isRequiredField(fd, inputNullability) && t.deprecationReason(fd) == "" {
				report("%s: lookup request field %s must be nullable in the input because a lookup cannot set request fields other than batch.key_field %q; make the field optional or remove it", ref, fd.FullName(), b.GetKeyField())
			}
		}
		for i := 0; i < j.request.Oneofs().Len(); i++ {
			od := j.request.Oneofs().Get(i)
			if !t.oneofExposesInput(od) {
				continue
			}
			if t.isRequiredField(od, inputNullability) && t.deprecationReason(od) == "" {
				report("%s: lookup request field %s must be nullable in the input because a lookup cannot set request fields other than batch.key_field %q; make the oneof optional or remove it", ref, od.FullName(), b.GetKeyField())
			}
		}
	}
	if target == nil {
		return false, false
	}
	j.lookupTarget = target
	j.returnType = ir.TypeRef{Name: target.obj.Name, Kind: ir.KindObject, Nullable: true}
	j.args = []*ir.Argument{{
		Name: target.keyName,
		Type: ir.TypeRef{Name: target.keyType.Name, Kind: target.keyType.Kind},
	}}
	j.returnOK = true
	if keyFd == nil || entityFd == nil || entityKeyFd == nil || b.GetEntityKey() == "" {
		return false, true
	}
	return ok, true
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
	j.batchKeyField, j.batchEntityField, j.batchEntityKeyField = t.validateBatchFields(ref, j.request, j.response, b, report)
	var entityMsg protoreflect.MessageDescriptor
	if j.batchEntityField != nil {
		entityMsg = j.batchEntityField.Message()
	}
	bindings := r.GetBindings()
	if len(bindings) != 1 {
		report("%s: a batch RPC used as an object field requires exactly one binding whose request_field is batch.key_field %q; found %d bindings", ref, b.GetKeyField(), len(bindings))
	} else if b.GetKeyField() != "" && bindings[0].GetRequestField() != b.GetKeyField() {
		report("%s: binding request_field %q must equal batch.key_field %q; set the binding request_field to batch.key_field", ref, bindings[0].GetRequestField(), b.GetKeyField())
	}
	if !t.isIgnoredInputType(j.request) && string(j.request.FullName()) != emptyMessageFullName {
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

func (t *Translator) oneofMembersExcluded(od protoreflect.OneofDescriptor, exclude map[int32]bool) bool {
	for i := 0; i < od.Fields().Len(); i++ {
		if exclude[int32(od.Fields().Get(i).Number())] {
			return true
		}
	}
	return false
}

func (t *Translator) buildArguments(j *resolverJob, exclude map[int32]bool) ([]*ir.Argument, bool) {
	ref := string(j.method.FullName())
	ok := true
	var args []*ir.Argument
	for i := 0; i < j.request.Fields().Len(); i++ {
		fd := j.request.Fields().Get(i)
		if o := fd.ContainingOneof(); o != nil && !o.IsSynthetic() {
			continue
		}
		if exclude[int32(fd.Number())] {
			continue
		}
		if t.isIgnoredInputField(fd) {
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
			if len(t.errs) == before {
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
	squash := t.objectTypeOptions(j.request).GetSquashUnion()
	var squashOneof protoreflect.OneofDescriptor
	var squashOK bool
	if squash {
		squashOneof, squashOK = t.squashOneof(j.request)
		if squashOK && !t.oneofMembersExcluded(squashOneof, exclude) {
			t.addInputMessage(j.request)
		}
	}
	for i := 0; i < j.request.Oneofs().Len(); i++ {
		od := j.request.Oneofs().Get(i)
		if squash && (!squashOK || od.Name() != squashOneof.Name()) {
			continue
		}
		if !t.oneofExposesInput(od) || t.oneofMembersExcluded(od, exclude) {
			continue
		}
		argName := camelCase(string(od.Name()))
		t.validateFieldName(argName, string(od.FullName()))
		reason := t.deprecationReason(od)
		var typeName string
		if squash {
			typeName = t.inputTypeName(j.request)
		} else {
			oneofIn := t.addOneofInputType(od, j.request)
			if oneofIn == nil {
				continue
			}
			typeName = oneofIn.Name
		}
		args = append(args, &ir.Argument{
			Name:              argName,
			Description:       description(od),
			DeprecationReason: reason,
			Type: ir.TypeRef{
				Name:     typeName,
				Kind:     ir.KindInput,
				Nullable: reason != "" || !t.isRequiredField(od, inputNullability),
			},
			RequestField: 0,
			Oneof:        string(od.Name()),
		})
	}
	return args, ok
}

func (t *Translator) resolveResponse(j *resolverJob) (ir.TypeRef, int32, bool, bool) {
	ref := string(j.method.FullName())
	if t.isIgnoredType(j.response) {
		t.addIgnoredRootError(j.response)
		return ir.TypeRef{}, 0, false, false
	}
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
		if t.isIgnoredOutputField(fd) {
			t.addError(ref, "%s: response field %q on %s is not exposed as an output field (it is ignored or Input only); choose another response_field or remove it", ref, responseField, j.response.FullName())
			return ir.TypeRef{}, 0, false, false
		}
		if fd.IsMap() {
			t.addMapError(fd)
			return ir.TypeRef{}, 0, false, false
		}
		if refInfo := t.validateFieldReference(fd); refInfo.present {
			t.addError(ref, "%s: response_field %q on %s refers to a field with (graphql.field).federation.reference, which is not supported as response_field; remove response_field to return the whole response", ref, responseField, j.response.FullName())
			return ir.TypeRef{}, 0, false, false
		}
		f, ok := t.addOutputField(fd, true)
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
	if kind := t.nonObjectTypeKind(name); kind != "" {
		return nil, kind, false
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
	other := obj.Message == ""
	ok := true
	report := func(format string, args ...any) {
		ok = false
		t.addError(ref, format, args...)
	}
	if other && len(r.GetBindings()) == 0 {
		report("%s: parent type %q is defined by another subgraph and requires bindings; add bindings with request_field and parent_field", ref, obj.Name)
	}
	collectKeys := true
	if other {
		distinct := map[string]bool{}
		for _, b := range r.GetBindings() {
			if name := b.GetParentField(); name != "" {
				distinct[name] = true
			}
		}
		if len(distinct) > 1 {
			names := make([]string, 0, len(distinct))
			for name := range distinct {
				names = append(names, name)
			}
			sort.Strings(names)
			report("%s: composite federation keys are not supported; bindings for parent type %q use multiple parent_field values: %s; use a single parent_field per resolver", ref, obj.Name, strings.Join(names, ", "))
			collectKeys = false
		}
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
		parentOK := true
		if other {
			if parentField == "" {
				report("%s: binding parent_field is empty; set parent_field to the key field of parent type %q", ref, obj.Name)
				parentOK = false
			} else if reason := invalidGraphQLNameReason(parentField); reason != "" {
				report("%s: binding parent_field %q %s; set parent_field to a valid GraphQL field name on %s", ref, parentField, reason, obj.Name)
				parentOK = false
			}
			if parentOK && reqFd != nil {
				if msg := t.otherKeyFieldError(ref, reqFd, false); msg != "" {
					report("%s", msg)
					parentOK = false
				} else if collectKeys {
					if typ, typeOK := t.bindingKeyType(reqFd); typeOK {
						t.addOtherKeyDecl(obj.Name, fmt.Sprintf("binding %s (%s)", j.method.FullName(), reqName), parentField, typ, reqFd)
					} else {
						report("%s: binding request field %s cannot be converted to a GraphQL key type", ref, reqFd.FullName())
						parentOK = false
					}
				}
			}
		} else {
			_, pfd, status := t.lookupParentField(j, obj, parentField)
			switch status {
			case "missing":
				report("%s: binding parent_field %q is not a field on parent type %q; set parent_field to a GraphQL field name on %s or remove the binding", ref, parentField, obj.Name, obj.Name)
				parentOK = false
			case "nonproto-oneof":
				report("%s: binding parent_field %q on parent type %q comes from a oneof, not a proto field; bind to an object field that comes from a proto field", ref, parentField, obj.Name)
				parentOK = false
			case "nonproto-rpc":
				report("%s: binding parent_field %q on parent type %q is an RPC field, not a proto field; bind to an object field that comes from a proto field", ref, parentField, obj.Name)
				parentOK = false
			case "ok":
				if reqFd != nil && pfd != nil && !protoFieldsMatch(reqFd, pfd) {
					report("%s: binding request field %s has proto type %s, but parent field %s has proto type %s; bind fields with the same proto kind and list shape", ref, reqFd.FullName(), protoFieldTypeString(reqFd), pfd.FullName(), protoFieldTypeString(pfd))
					parentOK = false
				}
			default:
				report("%s: binding parent_field %q on parent type %q is not backed by a proto field; bind to an object field that comes from a proto field", ref, parentField, obj.Name)
				parentOK = false
			}
		}
		if reqFd != nil && parentOK {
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
	other := obj.Message == ""
	var bindings []*ir.Binding
	if list := r.GetBindings(); len(list) == 1 {
		bind := list[0]
		parentField := bind.GetParentField()
		reqName := bind.GetRequestField()
		reqFd := fieldByName(j.request, reqName)
		bindingOK := true
		if reqFd == nil {
			report("%s: binding request_field %q is not a field on request message %s; set request_field to a field on the request", ref, reqName, j.request.FullName())
			bindingOK = false
		} else if b.GetKeyField() != "" && reqName != b.GetKeyField() {
			report("%s: binding request_field %q must equal batch.key_field %q; set the binding request_field to batch.key_field", ref, reqName, b.GetKeyField())
			bindingOK = false
		}
		if other {
			if parentField == "" {
				report("%s: binding parent_field is empty; set parent_field to the key field of parent type %q", ref, obj.Name)
				bindingOK = false
			} else if reason := invalidGraphQLNameReason(parentField); reason != "" {
				report("%s: binding parent_field %q %s; set parent_field to a valid GraphQL field name on %s", ref, parentField, reason, obj.Name)
				bindingOK = false
			} else if bindingOK && reqFd != nil && j.batchKeyField != nil && reqFd.Number() == j.batchKeyField.Number() {
				if msg := t.otherKeyFieldError(ref, reqFd, true); msg != "" {
					report("%s", msg)
					bindingOK = false
				} else if typ, typeOK := t.bindingKeyType(reqFd); typeOK {
					t.addOtherKeyDecl(obj.Name, fmt.Sprintf("binding %s (%s)", j.method.FullName(), reqName), parentField, typ, reqFd)
				} else {
					report("%s: binding request field %s cannot be converted to a GraphQL key type", ref, reqFd.FullName())
					bindingOK = false
				}
			}
		} else {
			_, pfd, status := t.lookupParentField(j, obj, parentField)
			switch status {
			case "missing":
				report("%s: binding parent_field %q is not a field on parent type %q; set parent_field to a GraphQL field name on %s or remove the binding", ref, parentField, obj.Name, obj.Name)
				bindingOK = false
			case "nonproto-oneof":
				report("%s: binding parent_field %q on parent type %q comes from a oneof, not a proto field; bind to an object field that comes from a proto field", ref, parentField, obj.Name)
				bindingOK = false
			case "nonproto-rpc":
				report("%s: binding parent_field %q on parent type %q is an RPC field, not a proto field; bind to an object field that comes from a proto field", ref, parentField, obj.Name)
				bindingOK = false
			case "ok":
				if j.batchKeyField != nil && pfd != nil && (pfd.IsList() || pfd.Kind() != j.batchKeyField.Kind()) {
					report("%s: parent field %s has proto type %s, but batch.key_field %s has element kind %s; bind a non-list parent field with the same proto kind", ref, pfd.FullName(), protoFieldTypeString(pfd), j.batchKeyField.FullName(), j.batchKeyField.Kind())
					bindingOK = false
				}
			default:
				report("%s: binding parent_field %q on parent type %q is not backed by a proto field; bind to an object field that comes from a proto field", ref, parentField, obj.Name)
				bindingOK = false
			}
		}
		if bindingOK && reqFd != nil {
			bindings = append(bindings, &ir.Binding{RequestField: int32(reqFd.Number()), ParentField: parentField})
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
	for _, ot := range t.otherObjects {
		if ot.obj == nil {
			continue
		}
		parentObjectFull[ot.obj.Name] = ot.obj.Message
		for _, f := range ot.obj.Fields {
			add(ot.obj.Name, f.Name, t.objectFieldProtoFullName(ot.obj, f), false)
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
	if obj.Message == "" {
		return obj.Name + "." + f.Name
	}
	md := t.messageDescs[obj.Message]
	switch {
	case f.Source.ProtoField != nil && md != nil:
		if fd := md.Fields().ByNumber(protoreflect.FieldNumber(f.Source.ProtoField.Number)); fd != nil {
			return string(fd.FullName())
		}
	case f.Source.Reference != nil && md != nil:
		if fd := md.Fields().ByNumber(protoreflect.FieldNumber(f.Source.Reference.Number)); fd != nil {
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
			if t.queryOrigins[p.field.Name] == "" && p.jobIndex >= 0 && p.jobIndex < len(jobs) {
				t.queryOrigins[p.field.Name] = string(jobs[p.jobIndex].method.FullName())
			}
		case p.root == "Mutation":
			t.mutationFields = append(t.mutationFields, p.field)
		default:
			p.object.Fields = append(p.object.Fields, p.field)
		}
	}
}
