package graphqlconnect

import (
	"encoding/json"
	"fmt"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"

	"github.com/vektah/gqlparser/v2/ast"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

type collectedField struct {
	responseKey string
	field       *ast.Field
	selection   ast.SelectionSet
}

type executor struct {
	c       *compiled
	doc     *ast.QueryDocument
	vars    map[string]any
	httpReq *http.Request
	errors  []*graphQLError
}

type panicWithStack struct {
	value any
	stack []byte
}

func (p panicWithStack) Error() string {
	if err, ok := p.value.(error); ok {
		return fmt.Sprintf("panic: %v\n%s", err, p.stack)
	}
	return fmt.Sprintf("panic: %v\n%s", p.value, p.stack)
}

func (p panicWithStack) Unwrap() error {
	err, _ := p.value.(error)
	return err
}

func (ex *executor) addError(path []any, message string, extensions map[string]any) {
	ex.errors = append(ex.errors, &graphQLError{
		Message:    message,
		Path:       append([]any(nil), path...),
		Extensions: extensions,
	})
}

func appendPath(path []any, elem any) []any {
	out := make([]any, len(path)+1)
	copy(out, path)
	out[len(path)] = elem
	return out
}

func pathKey(path []any) string {
	var b strings.Builder
	for i, p := range path {
		switch v := p.(type) {
		case string:
			if i > 0 {
				b.WriteByte('.')
			}
			b.WriteString(v)
		case int:
			fmt.Fprintf(&b, "[%d]", v)
		default:
			fmt.Fprintf(&b, "%v", v)
		}
	}
	return b.String()
}

func prefixPath(path []any, msg string) string {
	if key := pathKey(path); key != "" {
		return key + ": " + msg
	}
	return msg
}

func (ex *executor) execute(op *ast.OperationDefinition) (any, []*graphQLError) {
	if op.Operation != ast.Query && op.Operation != ast.Mutation {
		ex.addError(nil, fmt.Sprintf("operation type %s is not supported", op.Operation), nil)
		return nil, ex.errors
	}
	rootType := "Query"
	obj := objectValue{typeName: rootType}
	isMutation := op.Operation == ast.Mutation
	if isMutation {
		obj.typeName = "Mutation"
	}
	cfs, err := ex.collectFields(obj.typeName, op.SelectionSet)
	if err != nil {
		ex.addError(nil, err.Error(), nil)
		return nil, ex.errors
	}
	if isMutation {
		result := orderedObject{}
		failed := false
		for _, cf := range cfs {
			path := []any{cf.responseKey}
			val, fatal := ex.executeRootField(obj, cf, path)
			if fatal {
				failed = true
				continue
			}
			result.fields = append(result.fields, orderedField{key: cf.responseKey, value: val})
		}
		if failed {
			return nil, ex.errors
		}
		return result, ex.errors
	}

	type slot struct {
		value      any
		fatal      bool
		panicked   bool
		panicValue any
		panicStack []byte
		errs       []*graphQLError
	}
	slots := make([]slot, len(cfs))
	var wg sync.WaitGroup
	for i := range cfs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sub := &executor{c: ex.c, doc: ex.doc, vars: ex.vars, httpReq: ex.httpReq}
			defer func() {
				if r := recover(); r != nil {
					slots[i].panicked = true
					slots[i].panicValue = r
					slots[i].panicStack = debug.Stack()
				}
				slots[i].errs = sub.errors
			}()
			cf := cfs[i]
			path := []any{cf.responseKey}
			val, fatal := sub.executeRootField(obj, cf, path)
			slots[i].value = val
			slots[i].fatal = fatal
		}(i)
	}
	wg.Wait()
	for i := range slots {
		if !slots[i].panicked {
			continue
		}
		if slots[i].panicValue == http.ErrAbortHandler {
			panic(http.ErrAbortHandler)
		}
		panic(panicWithStack{value: slots[i].panicValue, stack: slots[i].panicStack})
	}
	result := orderedObject{fields: make([]orderedField, 0, len(cfs))}
	failed := false
	for i, cf := range cfs {
		ex.errors = append(ex.errors, slots[i].errs...)
		if slots[i].fatal {
			failed = true
			continue
		}
		result.fields = append(result.fields, orderedField{key: cf.responseKey, value: slots[i].value})
	}
	if failed {
		return nil, ex.errors
	}
	return result, ex.errors
}

type valueSlot struct {
	raw  any
	path []any
	err  *fieldError
}

type completion struct {
	value any
	fatal bool
}

func (ex *executor) executeRootField(parent objectValue, cf *collectedField, path []any) (any, bool) {
	astField := cf.field
	name := astField.Name
	if name == "__typename" {
		tr := ex.fieldTypeRef(astField)
		c := ex.completeSingle(literalValue{v: parent.typeName}, tr, false, cf.selection, path)
		return c.value, c.fatal
	}
	if name == "__schema" || name == "__type" {
		ex.addError(path, prefixPath(path, "introspection is not supported"), nil)
		return nil, false
	}
	if parent.typeName == "Query" && name == "_service" {
		tr := ex.fieldTypeRef(astField)
		c := ex.completeSingle(objectValue{typeName: "_Service"}, tr, false, cf.selection, path)
		return c.value, c.fatal
	}
	if parent.typeName == "Query" && name == "_entities" && ex.c.hasEntities {
		tr := ex.fieldTypeRef(astField)
		raw, ferr := ex.resolveEntities(astField, path)
		if ferr != nil {
			ex.addError(path, ferr.message, ferr.extensions)
			if tr.Nullable {
				return nil, false
			}
			return nil, true
		}
		c := ex.completeSingle(raw, tr, true, cf.selection, path)
		return c.value, c.fatal
	}
	if parent.typeName == "Query" || parent.typeName == "Mutation" {
		fields := ex.c.query
		if parent.typeName == "Mutation" {
			fields = ex.c.mutation
		}
		irField := fields[name]
		if irField == nil {
			ex.addError(path, prefixPath(path, fmt.Sprintf("unknown root field %q", name)), nil)
			tr := ex.fieldTypeRef(astField)
			if tr.Nullable {
				return nil, false
			}
			return nil, true
		}
		tr := irField.Type
		raw, ferr := ex.resolveRootField(irField, astField, path)
		if ferr != nil {
			ex.addError(path, ferr.message, ferr.extensions)
			if tr.Nullable {
				return nil, false
			}
			return nil, true
		}
		c := ex.completeSingle(raw, tr, false, cf.selection, path)
		return c.value, c.fatal
	}
	ex.addError(path, prefixPath(path, fmt.Sprintf("unknown object type %q", parent.typeName)), nil)
	return nil, false
}

func (ex *executor) completeSingle(raw any, tr ir.TypeRef, elemNullable bool, sel ast.SelectionSet, path []any) completion {
	return ex.completeBatch([]valueSlot{{raw: raw, path: path}}, tr, elemNullable, sel)[0]
}

func (ex *executor) completeBatch(slots []valueSlot, tr ir.TypeRef, elemNullable bool, sel ast.SelectionSet) []completion {
	comps := make([]completion, len(slots))
	pending := make([]int, 0, len(slots))
	for i := range slots {
		if slots[i].err != nil {
			ex.addError(slots[i].path, slots[i].err.message, slots[i].err.extensions)
			if !tr.Nullable {
				comps[i].fatal = true
			}
			continue
		}
		pending = append(pending, i)
	}
	if len(pending) == 0 {
		return comps
	}
	if tr.List {
		type rangeSlot struct {
			slot  int
			start int
			end   int
		}
		var elemSlots []valueSlot
		var ranges []rangeSlot
		for _, i := range pending {
			s := slots[i]
			if s.raw == nil {
				comps[i] = ex.nullCompletion(tr, s.path)
				continue
			}
			items, ok := s.raw.([]any)
			if !ok {
				comps[i] = ex.failCompletion(tr, s.path, fmt.Errorf("expected a list, got %T", s.raw))
				continue
			}
			start := len(elemSlots)
			for j, item := range items {
				itemPath := appendPath(s.path, j)
				if elemErr, ok := item.(listElementError); ok {
					elemSlots = append(elemSlots, valueSlot{
						path: itemPath,
						err:  &fieldError{message: prefixPath(itemPath, elemErr.err.Error())},
					})
					continue
				}
				elemSlots = append(elemSlots, valueSlot{raw: item, path: itemPath})
			}
			ranges = append(ranges, rangeSlot{slot: i, start: start, end: len(elemSlots)})
		}
		elemType := tr
		elemType.List = false
		elemType.Nullable = elemNullable
		elemComps := ex.completeBatch(elemSlots, elemType, false, sel)
		for _, r := range ranges {
			out := make([]any, 0, r.end-r.start)
			failed := false
			for k := r.start; k < r.end; k++ {
				if elemComps[k].fatal {
					failed = true
					break
				}
				out = append(out, elemComps[k].value)
			}
			if failed {
				if !tr.Nullable {
					comps[r.slot].fatal = true
				}
				continue
			}
			comps[r.slot] = completion{value: out}
		}
		return comps
	}

	type objectSlot struct {
		slot int
		inst *selInstance
	}
	var objSlots []objectSlot
	for _, i := range pending {
		s := slots[i]
		if s.raw == nil {
			comps[i] = ex.nullCompletion(tr, s.path)
			continue
		}
		switch v := s.raw.(type) {
		case protoValue:
			if tr.Kind != ir.KindScalar {
				comps[i] = ex.failCompletion(tr, s.path, fmt.Errorf("got a scalar value for %s", tr.Kind))
				continue
			}
			out, err := ex.c.encodeScalar(tr, v)
			if err != nil {
				comps[i] = ex.failCompletion(tr, s.path, err)
				continue
			}
			if out == nil {
				comps[i] = ex.nullCompletion(tr, s.path)
				continue
			}
			comps[i] = completion{value: out}
		case enumRaw:
			comps[i] = ex.completeEnum(tr, s.path, v)
		case literalValue:
			if v.v == nil {
				comps[i] = ex.nullCompletion(tr, s.path)
				continue
			}
			comps[i] = completion{value: v.v}
		case objectValue:
			if tr.Kind != ir.KindObject && tr.Kind != ir.KindUnion {
				comps[i] = ex.failCompletion(tr, s.path, fmt.Errorf("got an object value for %s", tr.Kind))
				continue
			}
			objSlots = append(objSlots, objectSlot{slot: i, inst: &selInstance{obj: v, path: s.path}})
		default:
			comps[i] = ex.failCompletion(tr, s.path, fmt.Errorf("unexpected value type %T", s.raw))
		}
	}
	if len(objSlots) > 0 {
		insts := make([]*selInstance, len(objSlots))
		for i, os := range objSlots {
			insts[i] = os.inst
		}
		results := ex.executeSelectionBatch(insts, sel)
		for k, os := range objSlots {
			i := os.slot
			if results[k].fatal {
				if !tr.Nullable {
					comps[i].fatal = true
				}
				continue
			}
			comps[i] = completion{value: results[k].obj}
		}
	}
	return comps
}

func (ex *executor) nullCompletion(tr ir.TypeRef, path []any) completion {
	if tr.Nullable {
		return completion{}
	}
	ex.addError(path, prefixPath(path, "non-null field returned null"), nil)
	return completion{fatal: true}
}

func (ex *executor) failCompletion(tr ir.TypeRef, path []any, err error) completion {
	ex.addError(path, prefixPath(path, err.Error()), nil)
	if tr.Nullable {
		return completion{}
	}
	return completion{fatal: true}
}

func (ex *executor) completeEnum(tr ir.TypeRef, path []any, v enumRaw) completion {
	if tr.Kind != ir.KindEnum {
		return ex.failCompletion(tr, path, fmt.Errorf("got an enum value for %s", tr.Kind))
	}
	e := ex.c.enums[tr.Name]
	if e == nil {
		return ex.failCompletion(tr, path, fmt.Errorf("enum %q is not defined", tr.Name))
	}
	for _, n := range e.Ignored {
		if n == v.number {
			return ex.failCompletion(tr, path, fmt.Errorf("enum %s value number %d is ignored", tr.Name, v.number))
		}
	}
	if e.Unspecified != nil && *e.Unspecified == v.number {
		if tr.Nullable {
			return completion{}
		}
		return ex.failCompletion(tr, path, fmt.Errorf("enum %s has unspecified value number %d in a non-null position", tr.Name, v.number))
	}
	for _, val := range e.Values {
		if val.Number == v.number {
			return completion{value: val.Name}
		}
	}
	return ex.failCompletion(tr, path, fmt.Errorf("enum %s has unknown value number %d", tr.Name, v.number))
}

type selInstance struct {
	obj  objectValue
	path []any
}

type selResult struct {
	obj   orderedObject
	fatal bool
}

type typeFields struct {
	cfs   []*collectedField
	index map[string]int
	err   error
}

func (ex *executor) executeSelectionBatch(instances []*selInstance, selection ast.SelectionSet) []selResult {
	results := make([]selResult, len(instances))
	if len(instances) == 0 {
		return results
	}
	infos := map[string]*typeFields{}
	getInfo := func(tn string) *typeFields {
		if ti := infos[tn]; ti != nil {
			return ti
		}
		cfs, err := ex.collectFields(tn, selection)
		ti := &typeFields{cfs: cfs, index: map[string]int{}, err: err}
		if err == nil {
			for i, cf := range cfs {
				ti.index[cf.responseKey] = i
			}
		}
		infos[tn] = ti
		return ti
	}
	active := make([]bool, len(instances))
	failed := make([]bool, len(instances))
	outs := make([][]any, len(instances))
	for i, inst := range instances {
		ti := getInfo(inst.obj.typeName)
		if ti.err != nil {
			ex.addError(inst.path, prefixPath(inst.path, ti.err.Error()), nil)
			failed[i] = true
			continue
		}
		active[i] = true
		outs[i] = make([]any, len(ti.cfs))
	}
	type fieldGroup struct {
		typeName    string
		responseKey string
		fieldIndex  int
		cf          *collectedField
		members     []int
	}
	var groups []*fieldGroup
	groupByKey := map[string]*fieldGroup{}
	for i, inst := range instances {
		if !active[i] {
			continue
		}
		tn := inst.obj.typeName
		ti := getInfo(tn)
		for fi, cf := range ti.cfs {
			key := tn + "\x00" + cf.responseKey
			g := groupByKey[key]
			if g == nil {
				g = &fieldGroup{typeName: tn, responseKey: cf.responseKey, fieldIndex: fi, cf: cf}
				groupByKey[key] = g
				groups = append(groups, g)
			}
			g.members = append(g.members, i)
		}
	}
	for _, g := range groups {
		var parentIdx []int
		var parents []*selInstance
		for _, m := range g.members {
			if active[m] {
				parentIdx = append(parentIdx, m)
				parents = append(parents, instances[m])
			}
		}
		if len(parents) == 0 {
			continue
		}
		tr, fieldResults := ex.resolveFieldGroup(parents, g.typeName, g.cf)
		slots := make([]valueSlot, len(parents))
		for i, p := range parents {
			slots[i] = valueSlot{
				raw:  fieldResults[i].raw,
				path: appendPath(p.path, g.responseKey),
				err:  fieldResults[i].err,
			}
		}
		comps := ex.completeBatch(slots, tr, false, g.cf.selection)
		for i, pidx := range parentIdx {
			if comps[i].fatal {
				failed[pidx] = true
				active[pidx] = false
				continue
			}
			outs[pidx][g.fieldIndex] = comps[i].value
		}
	}
	for i, inst := range instances {
		if failed[i] {
			results[i].fatal = true
			continue
		}
		if !active[i] {
			continue
		}
		ti := getInfo(inst.obj.typeName)
		fields := make([]orderedField, len(ti.cfs))
		for k, cf := range ti.cfs {
			fields[k] = orderedField{key: cf.responseKey, value: outs[i][k]}
		}
		results[i].obj = orderedObject{fields: fields}
	}
	return results
}

type fieldResolution struct {
	raw any
	err *fieldError
}

func (ex *executor) resolveFieldGroup(parents []*selInstance, typeName string, cf *collectedField) (ir.TypeRef, []fieldResolution) {
	astField := cf.field
	name := astField.Name
	results := make([]fieldResolution, len(parents))
	if name == "__typename" {
		tr := ex.fieldTypeRef(astField)
		for i, p := range parents {
			results[i].raw = literalValue{v: p.obj.typeName}
		}
		return tr, results
	}
	if typeName == "_Service" {
		tr := ex.fieldTypeRef(astField)
		for i, p := range parents {
			path := appendPath(p.path, cf.responseKey)
			if name == "sdl" {
				results[i].raw = literalValue{v: ex.c.sdl}
			} else {
				results[i].err = &fieldError{message: prefixPath(path, fmt.Sprintf("unknown field %q on _Service", name))}
			}
		}
		return tr, results
	}
	objDef := ex.c.objects[typeName]
	if objDef == nil {
		tr := ex.fieldTypeRef(astField)
		for i, p := range parents {
			path := appendPath(p.path, cf.responseKey)
			results[i].err = &fieldError{message: prefixPath(path, fmt.Sprintf("unknown object type %q", typeName))}
		}
		return tr, results
	}
	var irField *ir.Field
	for _, f := range objDef.Fields {
		if f.Name == name {
			irField = f
			break
		}
	}
	if irField == nil {
		tr := ex.fieldTypeRef(astField)
		for i, p := range parents {
			path := appendPath(p.path, cf.responseKey)
			results[i].err = &fieldError{message: prefixPath(path, fmt.Sprintf("unknown field %q on %s", name, typeName))}
		}
		return tr, results
	}
	tr := irField.Type
	src := irField.Source
	switch {
	case src.Reference != nil:
		return tr, ex.resolveReferenceGroup(parents, objDef, irField, cf)
	case src.RPC != nil:
		if src.RPC.Batch != nil {
			return tr, ex.resolveBatchRPCGroup(parents, objDef, irField, cf)
		}
		return tr, ex.resolveSingleRPCGroup(parents, objDef, irField, cf)
	default:
		for i, p := range parents {
			path := appendPath(p.path, cf.responseKey)
			raw, err := ex.c.resolveObjectField(p.obj, irField)
			if err != nil {
				results[i].err = &fieldError{message: prefixPath(path, err.Error())}
				continue
			}
			results[i].raw = raw
		}
		return tr, results
	}
}

func (ex *executor) resolveRootField(irField *ir.Field, astField *ast.Field, path []any) (any, *fieldError) {
	rpc := irField.Source.RPC
	if rpc == nil {
		return nil, &fieldError{message: prefixPath(path, "root field has no RPC source")}
	}
	method := ex.c.methods[rpc.Procedure]
	if method == nil {
		return nil, &fieldError{message: prefixPath(path, fmt.Sprintf("procedure %q is not registered on the Connect server", rpc.Procedure))}
	}
	args, err := ex.resolveArguments(astField, irField.Args)
	if err != nil {
		return nil, &fieldError{message: prefixPath(path, "argument error: "+err.Error())}
	}
	req, err := ex.c.buildRequest(method, irField, args)
	if err != nil {
		return nil, &fieldError{message: prefixPath(path, err.Error())}
	}
	resp, ferr := ex.callRPC(irField, req)
	if ferr != nil {
		return nil, ferr
	}
	return ex.readRPCResponse(irField, rpc, resp, path)
}

func (ex *executor) readRPCResponse(irField *ir.Field, rpc *ir.RPCSource, resp interface{ ProtoReflect() protoreflect.Message }, path []any) (any, *fieldError) {
	if rpc.ReturnsTrue {
		return literalValue{v: true}, nil
	}
	respMsg := resp.ProtoReflect()
	if rpc.ResponseField != 0 {
		fd := respMsg.Descriptor().Fields().ByNumber(protoreflect.FieldNumber(rpc.ResponseField))
		if fd == nil {
			return nil, &fieldError{message: prefixPath(path, fmt.Sprintf("response field number %d is not found on the received response", rpc.ResponseField))}
		}
		raw, err := ex.c.readProtoFieldValue(respMsg, fd, irField.Type)
		if err != nil {
			return nil, &fieldError{message: prefixPath(path, err.Error())}
		}
		return raw, nil
	}
	if irField.Type.Kind != ir.KindObject || irField.Type.List {
		return nil, &fieldError{message: prefixPath(path, "whole response is not a single object")}
	}
	return objectValue{msg: respMsg, typeName: irField.Type.Name}, nil
}

func (c *compiled) resolveObjectField(parent objectValue, field *ir.Field) (any, error) {
	src := field.Source
	switch {
	case src.ProtoField != nil:
		if parent.msg == nil {
			return nil, fmt.Errorf("object %s has no proto message", parent.typeName)
		}
		fd := parent.msg.Descriptor().Fields().ByNumber(protoreflect.FieldNumber(src.ProtoField.Number))
		if fd == nil {
			return nil, fmt.Errorf("proto field number %d is not found on %s", src.ProtoField.Number, parent.msg.Descriptor().FullName())
		}
		return c.readProtoFieldValue(parent.msg, fd, field.Type)
	case src.Oneof != nil:
		if parent.msg == nil {
			return nil, fmt.Errorf("object %s has no proto message", parent.typeName)
		}
		od := parent.msg.Descriptor().Oneofs().ByName(protoreflect.Name(src.Oneof.Name))
		if od == nil {
			return nil, fmt.Errorf("proto oneof %q is not found on %s", src.Oneof.Name, parent.msg.Descriptor().FullName())
		}
		fd := parent.msg.WhichOneof(od)
		if fd == nil {
			return nil, nil
		}
		if fd.Kind() != protoreflect.MessageKind && fd.Kind() != protoreflect.GroupKind {
			return nil, fmt.Errorf("oneof member field number %d is not a message", fd.Number())
		}
		u := c.unions[field.Type.Name]
		if u == nil {
			return nil, fmt.Errorf("union %q is not defined", field.Type.Name)
		}
		memberType := ""
		for _, m := range u.Members {
			if m.Number == int32(fd.Number()) {
				memberType = m.Type
				break
			}
		}
		if memberType == "" {
			return nil, fmt.Errorf("union %q has no member for proto field number %d", u.Name, fd.Number())
		}
		return objectValue{msg: parent.msg.Get(fd).Message(), typeName: memberType}, nil
	case src.Key != nil:
		if parent.keys == nil {
			return nil, fmt.Errorf("object %s has no key value", parent.typeName)
		}
		v, ok := parent.keys[field.Name]
		if !ok {
			return nil, fmt.Errorf("key field %q is missing on %s", field.Name, parent.typeName)
		}
		return literalValue{v: v}, nil
	case src.Noop != nil:
		return literalValue{v: true}, nil
	default:
		return nil, fmt.Errorf("field source is not supported")
	}
}

type listElementError struct {
	err error
}

func (c *compiled) readProtoFieldValue(msg protoreflect.Message, fd protoreflect.FieldDescriptor, tr ir.TypeRef) (any, error) {
	if fd.IsList() {
		list := msg.Get(fd).List()
		items := make([]any, 0, list.Len())
		elemType := tr
		elemType.List = false
		elemType.Nullable = false
		for i := 0; i < list.Len(); i++ {
			raw, err := c.readSingleProtoValue(fd, list.Get(i), elemType)
			if err != nil {
				raw = listElementError{err: err}
			}
			items = append(items, raw)
		}
		return items, nil
	}
	if tr.List {
		return nil, fmt.Errorf("GraphQL type is a list, but proto field %s is not repeated", fd.FullName())
	}
	if fd.HasPresence() && !msg.Has(fd) {
		return nil, nil
	}
	return c.readSingleProtoValue(fd, msg.Get(fd), tr)
}

func (c *compiled) readSingleProtoValue(fd protoreflect.FieldDescriptor, v protoreflect.Value, tr ir.TypeRef) (any, error) {
	switch tr.Kind {
	case ir.KindScalar:
		return makeProtoValue(fd, v), nil
	case ir.KindEnum:
		if fd.Kind() != protoreflect.EnumKind {
			return nil, fmt.Errorf("proto field %s is not an enum", fd.FullName())
		}
		return enumRaw{number: int32(v.Enum())}, nil
	case ir.KindObject:
		if fd.Kind() != protoreflect.MessageKind && fd.Kind() != protoreflect.GroupKind {
			return nil, fmt.Errorf("proto field %s is not a message", fd.FullName())
		}
		return objectValue{msg: v.Message(), typeName: tr.Name}, nil
	case ir.KindUnion:
		if fd.Kind() != protoreflect.MessageKind && fd.Kind() != protoreflect.GroupKind {
			return nil, fmt.Errorf("proto field %s is not a message", fd.FullName())
		}
		u := c.unions[tr.Name]
		if u == nil {
			return nil, fmt.Errorf("union %q is not defined", tr.Name)
		}
		msg := v.Message()
		if u.Oneof == "" {
			return nil, fmt.Errorf("union %q has no oneof", u.Name)
		}
		od := msg.Descriptor().Oneofs().ByName(protoreflect.Name(u.Oneof))
		if od == nil {
			return nil, fmt.Errorf("proto oneof %q is not found on %s", u.Oneof, msg.Descriptor().FullName())
		}
		memberFD := msg.WhichOneof(od)
		if memberFD == nil {
			return nil, nil
		}
		if memberFD.Kind() != protoreflect.MessageKind && memberFD.Kind() != protoreflect.GroupKind {
			return nil, fmt.Errorf("union %q member field number %d is not a message", u.Name, memberFD.Number())
		}
		memberType := ""
		for _, m := range u.Members {
			if m.Number == int32(memberFD.Number()) {
				memberType = m.Type
				break
			}
		}
		if memberType == "" {
			return nil, fmt.Errorf("union %q has no member for proto field number %d", u.Name, memberFD.Number())
		}
		return objectValue{msg: msg.Get(memberFD).Message(), typeName: memberType}, nil
	default:
		return nil, fmt.Errorf("unsupported output type kind %s", tr.Kind)
	}
}

func (ex *executor) collectFields(runtimeType string, selection ast.SelectionSet) ([]*collectedField, error) {
	var out []*collectedField
	index := map[string]*collectedField{}
	visited := map[string]bool{}
	if err := ex.collectInto(runtimeType, selection, visited, &out, index); err != nil {
		return nil, err
	}
	return out, nil
}

func (ex *executor) collectInto(runtimeType string, selection ast.SelectionSet, visited map[string]bool, out *[]*collectedField, index map[string]*collectedField) error {
	for _, sel := range selection {
		switch s := sel.(type) {
		case *ast.Field:
			include, err := ex.shouldInclude(s.Directives)
			if err != nil {
				return err
			}
			if !include {
				continue
			}
			key := s.Alias
			if key == "" {
				key = s.Name
			}
			if cf, ok := index[key]; ok {
				cf.selection = append(cf.selection, s.SelectionSet...)
				continue
			}
			cf := &collectedField{
				responseKey: key,
				field:       s,
				selection:   append(ast.SelectionSet(nil), s.SelectionSet...),
			}
			index[key] = cf
			*out = append(*out, cf)
		case *ast.FragmentSpread:
			include, err := ex.shouldInclude(s.Directives)
			if err != nil {
				return err
			}
			if !include {
				continue
			}
			if visited[s.Name] {
				continue
			}
			visited[s.Name] = true
			frag := ex.doc.Fragments.ForName(s.Name)
			if frag == nil {
				return fmt.Errorf("fragment %q is not defined", s.Name)
			}
			include, err = ex.shouldInclude(frag.Directives)
			if err != nil {
				return err
			}
			if !include {
				continue
			}
			if !ex.typeConditionMatches(frag.TypeCondition, runtimeType) {
				continue
			}
			if err := ex.collectInto(runtimeType, frag.SelectionSet, visited, out, index); err != nil {
				return err
			}
		case *ast.InlineFragment:
			include, err := ex.shouldInclude(s.Directives)
			if err != nil {
				return err
			}
			if !include {
				continue
			}
			if s.TypeCondition != "" && !ex.typeConditionMatches(s.TypeCondition, runtimeType) {
				continue
			}
			if err := ex.collectInto(runtimeType, s.SelectionSet, visited, out, index); err != nil {
				return err
			}
		}
	}
	return nil
}

func (ex *executor) shouldInclude(directives ast.DirectiveList) (bool, error) {
	for _, d := range directives {
		if d.Name != "skip" && d.Name != "include" {
			continue
		}
		arg := d.Arguments.ForName("if")
		if arg == nil {
			return false, fmt.Errorf("directive @%s is missing its if argument", d.Name)
		}
		val, present, err := ex.evalValue(arg.Value)
		if err != nil {
			return false, err
		}
		b, ok := val.(bool)
		if !present || !ok {
			return false, fmt.Errorf("directive @%s: argument if must be a Boolean", d.Name)
		}
		if d.Name == "skip" && b {
			return false, nil
		}
		if d.Name == "include" && !b {
			return false, nil
		}
	}
	return true, nil
}

func (ex *executor) typeConditionMatches(condition, runtimeType string) bool {
	if condition == "" || condition == runtimeType {
		return true
	}
	def := ex.c.schema.Types[condition]
	if def == nil {
		return false
	}
	if def.Kind == ast.Union {
		for _, name := range def.Types {
			if name == runtimeType {
				return true
			}
		}
	}
	for _, possible := range ex.c.schema.GetPossibleTypes(def) {
		if possible != nil && possible.Name == runtimeType {
			return true
		}
	}
	return false
}

func (ex *executor) resolveArguments(astField *ast.Field, irArgs []*ir.Argument) (map[string]argInput, error) {
	out := make(map[string]argInput, len(irArgs))
	for _, argDef := range irArgs {
		if astArg := astField.Arguments.ForName(argDef.Name); astArg != nil {
			val, present, err := ex.evalValue(astArg.Value)
			if err != nil {
				return nil, fmt.Errorf("argument %q: %w", argDef.Name, err)
			}
			if present {
				out[argDef.Name] = argInput{present: true, value: val}
				continue
			}
		}
		if astField.Definition != nil {
			if def := astField.Definition.Arguments.ForName(argDef.Name); def != nil && def.DefaultValue != nil {
				val, present, err := ex.evalValue(def.DefaultValue)
				if err != nil {
					return nil, fmt.Errorf("argument %q default: %w", argDef.Name, err)
				}
				if present {
					out[argDef.Name] = argInput{present: true, value: val}
					continue
				}
			}
		}
		out[argDef.Name] = argInput{present: false}
	}
	return out, nil
}

// evalValue evaluates an AST input value to the canonical JSON shape. The
// boolean result is false only when a variable reference has no value.
func (ex *executor) evalValue(v *ast.Value) (any, bool, error) {
	if v == nil {
		return nil, true, nil
	}
	switch v.Kind {
	case ast.Variable:
		val, ok := ex.vars[v.Raw]
		if !ok {
			return nil, false, nil
		}
		return normalizeInputValue(val), true, nil
	case ast.IntValue, ast.FloatValue:
		return json.Number(v.Raw), true, nil
	case ast.StringValue, ast.BlockValue, ast.EnumValue:
		return v.Raw, true, nil
	case ast.BooleanValue:
		b, err := strconv.ParseBool(v.Raw)
		if err != nil {
			return nil, true, fmt.Errorf("invalid boolean %q", v.Raw)
		}
		return b, true, nil
	case ast.NullValue:
		return nil, true, nil
	case ast.ListValue:
		out := make([]any, 0, len(v.Children))
		for _, child := range v.Children {
			val, present, err := ex.evalValue(child.Value)
			if err != nil {
				return nil, true, err
			}
			if !present {
				val = nil
			}
			out = append(out, val)
		}
		return out, true, nil
	case ast.ObjectValue:
		out := make(map[string]any, len(v.Children))
		for _, child := range v.Children {
			val, present, err := ex.evalValue(child.Value)
			if err != nil {
				return nil, true, err
			}
			if !present {
				continue
			}
			out[child.Name] = val
		}
		return out, true, nil
	default:
		return nil, true, fmt.Errorf("unsupported input value kind %d", v.Kind)
	}
}

func (ex *executor) fieldTypeRef(f *ast.Field) ir.TypeRef {
	if f != nil && f.Definition != nil && f.Definition.Type != nil {
		if tr, err := typeRefFromASTType(ex.c.schema, f.Definition.Type); err == nil {
			return tr
		}
	}
	return ir.TypeRef{Name: "String", Kind: ir.KindScalar, Nullable: true}
}

func typeRefFromASTType(schema *ast.Schema, t *ast.Type) (ir.TypeRef, error) {
	name := t.Name()
	tr := ir.TypeRef{
		Name:     name,
		List:     t.Elem != nil,
		Nullable: !t.NonNull,
	}
	def := schema.Types[name]
	if def == nil {
		return ir.TypeRef{}, fmt.Errorf("type %q is not in the schema", name)
	}
	switch def.Kind {
	case ast.Scalar:
		tr.Kind = ir.KindScalar
	case ast.Enum:
		tr.Kind = ir.KindEnum
	case ast.Object:
		tr.Kind = ir.KindObject
	case ast.Union:
		tr.Kind = ir.KindUnion
	case ast.InputObject:
		tr.Kind = ir.KindInput
	default:
		return ir.TypeRef{}, fmt.Errorf("type %q has unsupported kind %s", name, def.Kind)
	}
	return tr, nil
}
