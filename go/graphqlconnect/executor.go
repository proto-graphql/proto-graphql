package graphqlconnect

import (
	"encoding/json"
	"fmt"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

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
	c          *compiled
	doc        *ast.QueryDocument
	vars       map[string]any
	httpReq    *http.Request
	rootLookup <-chan rootLookupOutcome
	rpcCache   *rpcSelectionCache
	cache      rpcSelectionCache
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

func errAt(path []any, message string, extensions map[string]any) *graphQLError {
	return &graphQLError{
		Message:    message,
		Path:       append([]any(nil), path...),
		Extensions: extensions,
	}
}

func errorsAt(path []any, err *fieldError) []*graphQLError {
	return []*graphQLError{errAt(path, err.message, err.extensions)}
}

func (ex *executor) execute(op *ast.OperationDefinition) (any, []*graphQLError) {
	if op.Operation != ast.Query && op.Operation != ast.Mutation {
		return nil, []*graphQLError{{Message: fmt.Sprintf("operation type %s is not supported", op.Operation)}}
	}
	if ex.rpcCache == nil {
		ex.rpcCache = &ex.cache
	}
	rootType := "Query"
	obj := objectValue{typeName: rootType}
	isMutation := op.Operation == ast.Mutation
	if isMutation {
		obj.typeName = "Mutation"
	}
	cfs, err := ex.collectFields(obj.typeName, op.SelectionSet)
	if err != nil {
		return nil, []*graphQLError{{Message: err.Error()}}
	}
	if isMutation {
		result := orderedObject{}
		failed := false
		var firstFatal *graphQLError
		var errs []*graphQLError
		for _, cf := range cfs {
			path := []any{cf.responseKey}
			val, fatal, ferrs := ex.executeRootField(obj, cf, path)
			if fatal {
				if !failed && len(ferrs) > 0 {
					firstFatal = ferrs[0]
				}
				failed = true
				continue
			}
			errs = append(errs, ferrs...)
			result.fields = append(result.fields, orderedField{key: cf.responseKey, value: val})
		}
		if failed {
			if firstFatal != nil {
				return nil, []*graphQLError{firstFatal}
			}
			return nil, nil
		}
		return result, errs
	}

	type slot struct {
		value      any
		fatal      bool
		panicked   bool
		panicValue any
		panicStack []byte
		errs       []*graphQLError
	}
	lookupChans, tasks := ex.rootBatchLookupTasks(cfs)
	slots := make([]slot, len(cfs))
	for i := range cfs {
		i := i
		concurrent := false
		if len(cfs) > 1 {
			concurrent = ex.rootFieldCallsRPC(cfs[i])
		}
		tasks = append(tasks, task{
			concurrent: concurrent,
			run: func() {
				var lookupCh <-chan rootLookupOutcome
				if i < len(lookupChans) {
					lookupCh = lookupChans[i]
				}
				sub := &executor{c: ex.c, doc: ex.doc, vars: ex.vars, httpReq: ex.httpReq, rootLookup: lookupCh, rpcCache: ex.rpcCache}
				defer func() {
					if r := recover(); r != nil {
						slots[i].panicked = true
						slots[i].panicValue = r
						slots[i].panicStack = debug.Stack()
					}
				}()
				cf := cfs[i]
				path := []any{cf.responseKey}
				val, fatal, ferrs := sub.executeRootField(obj, cf, path)
				slots[i].value = val
				slots[i].fatal = fatal
				slots[i].errs = ferrs
			},
		})
	}
	runTasks(tasks)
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
	var firstFatal *graphQLError
	var errs []*graphQLError
	for i, cf := range cfs {
		if slots[i].fatal {
			if !failed && len(slots[i].errs) > 0 {
				firstFatal = slots[i].errs[0]
			}
			failed = true
			continue
		}
		errs = append(errs, slots[i].errs...)
		result.fields = append(result.fields, orderedField{key: cf.responseKey, value: slots[i].value})
	}
	if failed {
		if firstFatal != nil {
			return nil, []*graphQLError{firstFatal}
		}
		return nil, nil
	}
	return result, errs
}

type valueSlot struct {
	raw  any
	path []any
	err  *fieldError
}

type completion struct {
	value  any
	fatal  bool
	errors []*graphQLError
}

type listOwner struct {
	aborted atomic.Bool
}

type ownerLink struct {
	owner     *listOwner
	propagate bool
}

type slotShallow struct {
	path         []any
	nullable     bool
	done         bool
	value        any
	fatal        bool
	errors       []*graphQLError
	isList       bool
	elemNullable bool
	elements     []slotShallow
	single       *objectValue
	listOwner    *listOwner
}

func (ex *executor) executeRootField(parent objectValue, cf *collectedField, path []any) (any, bool, []*graphQLError) {
	astField := cf.field
	name := astField.Name
	if name == "__typename" {
		tr := ex.fieldTypeRef(astField)
		c := ex.completeSingle(literalValue{v: parent.typeName}, tr, false, cf.selection, path)
		return c.value, c.fatal, c.errors
	}
	if name == "__schema" || name == "__type" {
		return nil, false, []*graphQLError{errAt(path, prefixPath(path, "introspection is not supported"), nil)}
	}
	if parent.typeName == "Query" && name == "_service" {
		tr := ex.fieldTypeRef(astField)
		c := ex.completeSingle(objectValue{typeName: "_Service"}, tr, false, cf.selection, path)
		return c.value, c.fatal, c.errors
	}
	if parent.typeName == "Query" && name == "_entities" && ex.c.hasEntities {
		tr := ex.fieldTypeRef(astField)
		raw, repErrs, ferr := ex.resolveEntities(astField, path)
		if ferr != nil {
			errs := append(repErrs, errorsAt(path, ferr)...)
			if tr.Nullable {
				return nil, false, errs
			}
			return nil, true, errs
		}
		c := ex.completeSingle(raw, tr, true, cf.selection, path)
		return c.value, c.fatal, mergeEntityErrors(repErrs, c.errors)
	}
	if parent.typeName == "Query" || parent.typeName == "Mutation" {
		fields := ex.c.query
		if parent.typeName == "Mutation" {
			fields = ex.c.mutation
		}
		irField := fields[name]
		if irField == nil {
			tr := ex.fieldTypeRef(astField)
			errs := []*graphQLError{errAt(path, prefixPath(path, fmt.Sprintf("unknown root field %q", name)), nil)}
			if tr.Nullable {
				return nil, false, errs
			}
			return nil, true, errs
		}
		tr := irField.Type
		if irField.Lookup && irField.Source.RPC != nil && irField.Source.RPC.Batch != nil {
			if ex.rootLookup == nil {
				errs := []*graphQLError{errAt(path, prefixPath(path, "batch lookup was not prepared"), nil)}
				if tr.Nullable {
					return nil, false, errs
				}
				return nil, true, errs
			}
			outcome := <-ex.rootLookup
			if outcome.panicked {
				if outcome.panicValue == http.ErrAbortHandler {
					panic(http.ErrAbortHandler)
				}
				panic(panicWithStack{value: outcome.panicValue, stack: outcome.panicStack})
			}
			if outcome.err != nil {
				errs := errorsAt(path, outcome.err)
				if tr.Nullable {
					return nil, false, errs
				}
				return nil, true, errs
			}
			c := ex.completeSingle(outcome.raw, tr, false, cf.selection, path)
			return c.value, c.fatal, c.errors
		}
		raw, ferr := ex.resolveRootField(irField, astField, path)
		if ferr != nil {
			errs := errorsAt(path, ferr)
			if tr.Nullable {
				return nil, false, errs
			}
			return nil, true, errs
		}
		c := ex.completeSingle(raw, tr, false, cf.selection, path)
		return c.value, c.fatal, c.errors
	}
	errs := []*graphQLError{errAt(path, prefixPath(path, fmt.Sprintf("unknown object type %q", parent.typeName)), nil)}
	return nil, false, errs
}

// mergeEntityErrors combines representation-level errors with selection
// errors under _entities in representation order.
func mergeEntityErrors(repErrs, selErrs []*graphQLError) []*graphQLError {
	if len(repErrs) == 0 {
		return selErrs
	}
	if len(selErrs) == 0 {
		return repErrs
	}
	index := func(err *graphQLError) int {
		if err != nil && len(err.Path) >= 2 {
			if i, ok := err.Path[1].(int); ok {
				return i
			}
		}
		return -1
	}
	out := make([]*graphQLError, 0, len(repErrs)+len(selErrs))
	i, j := 0, 0
	for i < len(repErrs) && j < len(selErrs) {
		if index(repErrs[i]) <= index(selErrs[j]) {
			out = append(out, repErrs[i])
			i++
			continue
		}
		out = append(out, selErrs[j])
		j++
	}
	out = append(out, repErrs[i:]...)
	out = append(out, selErrs[j:]...)
	return out
}

func (ex *executor) completeSingle(raw any, tr ir.TypeRef, elemNullable bool, sel ast.SelectionSet, path []any) completion {
	return ex.completeFieldSlots([]valueSlot{{raw: raw, path: path}}, tr, elemNullable, sel)[0]
}

func (ex *executor) completeFieldSlots(slots []valueSlot, tr ir.TypeRef, elemNullable bool, sel ast.SelectionSet) []completion {
	shallows := ex.shallowCompleteGroup(slots, tr, elemNullable, sel)
	var refs []childRef
	var childInstances []*selInstance
	for i := range shallows {
		s := &shallows[i]
		if s.done {
			continue
		}
		if s.single != nil {
			refs = append(refs, childRef{slot: i, elem: -1, childIdx: len(childInstances)})
			childInstances = append(childInstances, &selInstance{obj: *s.single, path: s.path})
			continue
		}
		if s.isList {
			for j := range s.elements {
				e := &s.elements[j]
				if e.done || e.single == nil {
					continue
				}
				refs = append(refs, childRef{slot: i, elem: j, childIdx: len(childInstances)})
				var owners []ownerLink
				if s.listOwner != nil {
					owners = []ownerLink{{owner: s.listOwner, propagate: true}}
				}
				childInstances = append(childInstances, &selInstance{obj: *e.single, path: e.path, owners: owners})
			}
		}
	}
	var childResults []selResult
	if len(childInstances) > 0 {
		childResults = ex.executeSelectionBatch(childInstances, sel)
	}
	refMap := map[[2]int]int{}
	for _, r := range refs {
		refMap[[2]int{r.slot, r.elem}] = r.childIdx
	}
	return ex.finalizeShallowGroup(shallows, tr, childResults, refMap)
}

func (ex *executor) shallowCompleteGroup(slots []valueSlot, tr ir.TypeRef, elemNullable bool, sel ast.SelectionSet) []slotShallow {
	out := make([]slotShallow, len(slots))
	for i, s := range slots {
		out[i] = ex.shallowSlot(s, tr, elemNullable, sel)
	}
	return out
}

func (ex *executor) shallowSlot(s valueSlot, tr ir.TypeRef, elemNullable bool, sel ast.SelectionSet) slotShallow {
	res := slotShallow{path: s.path, nullable: tr.Nullable}
	if s.err != nil {
		res.done = true
		res.errors = errorsAt(s.path, s.err)
		res.fatal = !tr.Nullable
		return res
	}
	if tr.List {
		return ex.shallowList(s, tr, elemNullable, sel)
	}
	raw := s.raw
	if raw == nil {
		return ex.shallowNull(res)
	}
	switch v := raw.(type) {
	case protoValue:
		if tr.Kind != ir.KindScalar {
			return ex.shallowFail(res, fmt.Errorf("got a scalar value for %s", tr.Kind))
		}
		out, err := ex.c.encodeScalar(tr, v)
		if err != nil {
			return ex.shallowFail(res, err)
		}
		if out == nil {
			return ex.shallowNull(res)
		}
		res.done = true
		res.value = out
		return res
	case enumRaw:
		return ex.shallowEnum(res, tr, v)
	case literalValue:
		if v.v == nil {
			return ex.shallowNull(res)
		}
		res.done = true
		res.value = v.v
		return res
	case objectValue:
		if tr.Kind != ir.KindObject && tr.Kind != ir.KindUnion {
			return ex.shallowFail(res, fmt.Errorf("got an object value for %s", tr.Kind))
		}
		obj := v
		res.single = &obj
		return res
	default:
		return ex.shallowFail(res, fmt.Errorf("unexpected value type %T", raw))
	}
}

func (ex *executor) shallowList(s valueSlot, tr ir.TypeRef, elemNullable bool, sel ast.SelectionSet) slotShallow {
	res := slotShallow{path: s.path, nullable: tr.Nullable, isList: true, elemNullable: elemNullable}
	if s.raw == nil {
		return ex.shallowNull(res)
	}
	items, ok := s.raw.([]any)
	if !ok {
		return ex.shallowFail(res, fmt.Errorf("expected a list, got %T", s.raw))
	}
	elemType := tr
	elemType.List = false
	elemType.Nullable = elemNullable
	elemSlots := make([]valueSlot, len(items))
	for j, item := range items {
		itemPath := appendPath(s.path, j)
		if elemErr, ok := item.(listElementError); ok {
			elemSlots[j] = valueSlot{path: itemPath, err: &fieldError{message: prefixPath(itemPath, elemErr.err.Error())}}
		} else {
			elemSlots[j] = valueSlot{raw: item, path: itemPath}
		}
	}
	elems := ex.shallowCompleteGroup(elemSlots, elemType, false, sel)
	for j := range elems {
		if elems[j].done && elems[j].fatal {
			res.done = true
			res.errors = append([]*graphQLError(nil), elems[j].errors...)
			res.fatal = !tr.Nullable
			return res
		}
	}
	if len(elems) == 0 {
		res.done = true
		res.value = []any{}
		return res
	}
	res.elements = elems
	if !elemNullable {
		res.listOwner = &listOwner{}
	}
	return res
}

func (ex *executor) shallowNull(res slotShallow) slotShallow {
	res.done = true
	if res.nullable {
		return res
	}
	res.fatal = true
	res.errors = []*graphQLError{errAt(res.path, prefixPath(res.path, "non-null field returned null"), nil)}
	return res
}

func (ex *executor) shallowFail(res slotShallow, err error) slotShallow {
	res.done = true
	res.errors = []*graphQLError{errAt(res.path, prefixPath(res.path, err.Error()), nil)}
	if !res.nullable {
		res.fatal = true
	}
	return res
}

func (ex *executor) shallowEnum(res slotShallow, tr ir.TypeRef, v enumRaw) slotShallow {
	if tr.Kind != ir.KindEnum {
		return ex.shallowFail(res, fmt.Errorf("got an enum value for %s", tr.Kind))
	}
	e := ex.c.enums[tr.Name]
	if e == nil {
		return ex.shallowFail(res, fmt.Errorf("enum %q is not defined", tr.Name))
	}
	for _, n := range e.Ignored {
		if n == v.number {
			return ex.shallowFail(res, fmt.Errorf("enum %s value number %d is ignored", tr.Name, v.number))
		}
	}
	if e.Unspecified != nil && *e.Unspecified == v.number {
		if tr.Nullable {
			res.done = true
			return res
		}
		return ex.shallowFail(res, fmt.Errorf("enum %s has unspecified value number %d in a non-null position", tr.Name, v.number))
	}
	for _, val := range e.Values {
		if val.Number == v.number {
			res.done = true
			res.value = val.Name
			return res
		}
	}
	return ex.shallowFail(res, fmt.Errorf("enum %s has unknown value number %d", tr.Name, v.number))
}

type childRef struct {
	slot     int
	elem     int
	childIdx int
}

func (ex *executor) finalizeShallowGroup(shallows []slotShallow, tr ir.TypeRef, childResults []selResult, refMap map[[2]int]int) []completion {
	out := make([]completion, len(shallows))
	for i := range shallows {
		s := &shallows[i]
		if s.done {
			out[i] = completion{value: s.value, fatal: s.fatal, errors: s.errors}
			continue
		}
		if s.single != nil {
			idx, ok := refMap[[2]int{i, -1}]
			if !ok {
				continue
			}
			child := childResults[idx]
			if child.fatal {
				out[i] = completion{fatal: !s.nullable, errors: child.errors}
				continue
			}
			out[i] = completion{value: child.obj, errors: child.errors}
			continue
		}
		if s.isList {
			elemComps := make([]completion, len(s.elements))
			for j := range s.elements {
				e := &s.elements[j]
				if e.done {
					elemComps[j] = completion{value: e.value, fatal: e.fatal, errors: e.errors}
					continue
				}
				if e.single == nil {
					continue
				}
				idx, ok := refMap[[2]int{i, j}]
				if !ok {
					continue
				}
				child := childResults[idx]
				if child.fatal {
					elemComps[j] = completion{fatal: !e.nullable, errors: child.errors}
				} else {
					elemComps[j] = completion{value: child.obj, errors: child.errors}
				}
			}
			firstFatal := -1
			for j := range elemComps {
				if elemComps[j].fatal {
					firstFatal = j
					break
				}
			}
			if firstFatal >= 0 {
				// A failed element nulls the list: keep only the lowest-index
				// element's causal error and discard errors under the nulled list.
				out[i] = completion{fatal: !tr.Nullable, errors: elemComps[firstFatal].errors}
				continue
			}
			values := make([]any, len(elemComps))
			var errs []*graphQLError
			for j := range elemComps {
				values[j] = elemComps[j].value
				// Errors are ordered by response traversal: element index
				// order, with each element's fields in selection order.
				errs = append(errs, elemComps[j].errors...)
			}
			out[i] = completion{value: values, errors: errs}
		}
	}
	return out
}

type selInstance struct {
	obj    objectValue
	path   []any
	owners []ownerLink
}

func (inst *selInstance) isPruned() bool {
	for _, link := range inst.owners {
		if link.owner.aborted.Load() {
			return true
		}
	}
	return false
}

// localizeOwnerLinks gives a branch its own writable copies of inherited null
// marks. The copies start with the state fixed before the branch starts, and
// writes in the branch never affect sibling branches.
func localizeOwnerLinks(links []ownerLink, local map[*listOwner]*listOwner) []ownerLink {
	if len(links) == 0 {
		return nil
	}
	out := make([]ownerLink, 0, len(links))
	for _, link := range links {
		owner := local[link.owner]
		if owner == nil {
			owner = &listOwner{}
			owner.aborted.Store(link.owner.aborted.Load())
			local[link.owner] = owner
		}
		out = append(out, ownerLink{owner: owner, propagate: link.propagate})
	}
	return out
}

func inheritOwnerLinks(links []ownerLink, fieldNullable bool) []ownerLink {
	if len(links) == 0 {
		return nil
	}
	out := make([]ownerLink, 0, len(links))
	for _, link := range links {
		out = append(out, ownerLink{owner: link.owner, propagate: link.propagate && !fieldNullable})
	}
	return out
}

type selResult struct {
	obj    orderedObject
	fatal  bool
	errors []*graphQLError
}

type typeFields struct {
	cfs   []*collectedField
	index map[string]int
	err   error
}

// executeSelectionBatch resolves a selection set across object instances at
// one field position. Non-RPC fields are resolved first so null propagation
// through local values can prune RPC fields and deeper targets before they
// start. RPC fields at the same level then run concurrently. Errors are
// collected in response order: fields in selection order, list elements in
// index order, and all errors under an object before the next object. A nulled
// position keeps only the first causal error.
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
			failed[i] = true
			results[i].fatal = true
			results[i].errors = []*graphQLError{errAt(inst.path, prefixPath(inst.path, ti.err.Error()), nil)}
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
		callsRPC    bool
		skipped     bool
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
				g = &fieldGroup{
					typeName:    tn,
					responseKey: cf.responseKey,
					fieldIndex:  fi,
					cf:          cf,
					callsRPC:    ex.fieldCallsRPC(tn, cf),
				}
				groupByKey[key] = g
				groups = append(groups, g)
			}
			g.members = append(g.members, i)
		}
	}
	type shallowOutcome struct {
		tr         ir.TypeRef
		slots      []slotShallow
		panicked   bool
		panicValue any
		panicStack []byte
	}
	outcomes := make([]shallowOutcome, len(groups))
	runShallow := func(gi int) {
		g := groups[gi]
		defer func() {
			if r := recover(); r != nil {
				outcomes[gi].panicked = true
				outcomes[gi].panicValue = r
				outcomes[gi].panicStack = debug.Stack()
			}
		}()
		parents := make([]*selInstance, len(g.members))
		for i, m := range g.members {
			parents[i] = instances[m]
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
		outcomes[gi].tr = tr
		outcomes[gi].slots = ex.shallowCompleteGroup(slots, tr, false, g.cf.selection)
	}
	var shallowTasks []task
	for gi := range groups {
		if !groups[gi].callsRPC {
			gi := gi
			shallowTasks = append(shallowTasks, task{run: func() { runShallow(gi) }})
		}
	}
	runTasks(shallowTasks)
	for gi := range outcomes {
		if !outcomes[gi].panicked {
			continue
		}
		if outcomes[gi].panicValue == http.ErrAbortHandler {
			panic(http.ErrAbortHandler)
		}
		panic(panicWithStack{value: outcomes[gi].panicValue, stack: outcomes[gi].panicStack})
	}
	immediateFatal := make([]bool, len(instances))
	markNonRPCFatal := func() {
		for gi, g := range groups {
			if g.callsRPC || g.skipped {
				continue
			}
			for pi, pidx := range g.members {
				if outcomes[gi].slots[pi].done && outcomes[gi].slots[pi].fatal {
					immediateFatal[pidx] = true
				}
			}
		}
		for i := range instances {
			if !immediateFatal[i] {
				continue
			}
			for _, link := range instances[i].owners {
				if link.propagate {
					link.owner.aborted.Store(true)
				}
			}
		}
	}
	markNonRPCFatal()
	for _, g := range groups {
		if !g.callsRPC {
			continue
		}
		kept := g.members[:0]
		for _, pidx := range g.members {
			if !active[pidx] || immediateFatal[pidx] || instances[pidx].isPruned() {
				continue
			}
			kept = append(kept, pidx)
		}
		g.members = kept
		if len(g.members) == 0 {
			g.skipped = true
		}
	}
	shallowTasks = shallowTasks[:0]
	for gi := range groups {
		if groups[gi].callsRPC && !groups[gi].skipped {
			gi := gi
			shallowTasks = append(shallowTasks, task{concurrent: true, run: func() { runShallow(gi) }})
		}
	}
	runTasks(shallowTasks)
	for gi := range outcomes {
		if !outcomes[gi].panicked {
			continue
		}
		if outcomes[gi].panicValue == http.ErrAbortHandler {
			panic(http.ErrAbortHandler)
		}
		panic(panicWithStack{value: outcomes[gi].panicValue, stack: outcomes[gi].panicStack})
	}
	for gi, g := range groups {
		if !g.callsRPC || g.skipped {
			continue
		}
		for pi, pidx := range g.members {
			if outcomes[gi].slots[pi].done && outcomes[gi].slots[pi].fatal {
				immediateFatal[pidx] = true
			}
		}
	}
	for i := range instances {
		if !immediateFatal[i] {
			continue
		}
		for _, link := range instances[i].owners {
			if link.propagate {
				link.owner.aborted.Store(true)
			}
		}
	}
	type groupResult struct {
		completions []completion
		panicked    bool
		panicValue  any
		panicStack  []byte
	}
	gresults := make([]groupResult, len(groups))
	childGroupCount := 0
	for gi := range groups {
		if !groups[gi].skipped {
			childGroupCount++
		}
	}
	hasChildInstances := func(gi int) bool {
		g := groups[gi]
		out := &outcomes[gi]
		for pi, pidx := range g.members {
			s := &out.slots[pi]
			if s.done || immediateFatal[pidx] || instances[pidx].isPruned() {
				continue
			}
			if s.single != nil {
				return true
			}
			if s.isList {
				for j := range s.elements {
					e := &s.elements[j]
					if !e.done && e.single != nil {
						return true
					}
				}
			}
		}
		return false
	}
	childTasks := make([]task, 0, childGroupCount)
	for gi := range groups {
		g := groups[gi]
		if g.skipped {
			continue
		}
		gi := gi
		concurrent := false
		if childGroupCount > 1 && hasChildInstances(gi) {
			concurrent = ex.selectionCallsRPC(outcomes[gi].tr, g.cf.selection)
		}
		childTasks = append(childTasks, task{
			concurrent: concurrent,
			run: func() {
				g := groups[gi]
				out := &outcomes[gi]
				defer func() {
					if r := recover(); r != nil {
						gresults[gi].panicked = true
						gresults[gi].panicValue = r
						gresults[gi].panicStack = debug.Stack()
					}
				}()
				var refs []childRef
				var childInstances []*selInstance
				localOwners := map[*listOwner]*listOwner{}
				for pi, pidx := range g.members {
					s := &out.slots[pi]
					if s.done {
						continue
					}
					if immediateFatal[pidx] {
						continue
					}
					parent := instances[pidx]
					if parent.isPruned() {
						continue
					}
					parentOwners := localizeOwnerLinks(parent.owners, localOwners)
					if s.single != nil {
						refs = append(refs, childRef{slot: pi, elem: -1, childIdx: len(childInstances)})
						childInstances = append(childInstances, &selInstance{
							obj:    *s.single,
							path:   s.path,
							owners: inheritOwnerLinks(parentOwners, out.tr.Nullable),
						})
						continue
					}
					if s.isList {
						for j := range s.elements {
							e := &s.elements[j]
							if e.done || e.single == nil {
								continue
							}
							refs = append(refs, childRef{slot: pi, elem: j, childIdx: len(childInstances)})
							var owners []ownerLink
							if s.listOwner != nil {
								owners = append(owners, ownerLink{owner: s.listOwner, propagate: true})
								owners = append(owners, inheritOwnerLinks(parentOwners, out.tr.Nullable)...)
							} else {
								// Nullable list elements do not null their list when they fail.
								owners = append(owners, inheritOwnerLinks(parentOwners, true)...)
							}
							childInstances = append(childInstances, &selInstance{
								obj:    *e.single,
								path:   e.path,
								owners: owners,
							})
						}
					}
				}
				var childResults []selResult
				if len(childInstances) > 0 {
					childResults = ex.executeSelectionBatch(childInstances, g.cf.selection)
				}
				refMap := map[[2]int]int{}
				for _, r := range refs {
					refMap[[2]int{r.slot, r.elem}] = r.childIdx
				}
				gresults[gi].completions = ex.finalizeShallowGroup(out.slots, out.tr, childResults, refMap)
			},
		})
	}
	runTasks(childTasks)
	for gi := range gresults {
		if !gresults[gi].panicked {
			continue
		}
		if gresults[gi].panicValue == http.ErrAbortHandler {
			panic(http.ErrAbortHandler)
		}
		panic(panicWithStack{value: gresults[gi].panicValue, stack: gresults[gi].panicStack})
	}
	type groupSlot struct {
		groupIdx int
		pos      int
	}
	// Index each group's members once so final assembly costs work linear in
	// the number of parent values rather than scanning every group per value.
	slotsByInstance := make([][]groupSlot, len(instances))
	for gi, g := range groups {
		if g.skipped {
			continue
		}
		for pi, pidx := range g.members {
			if active[pidx] {
				slotsByInstance[pidx] = append(slotsByInstance[pidx], groupSlot{groupIdx: gi, pos: pi})
			}
		}
	}
	// Errors for an object are assembled in response order: its fields in
	// selection order, and each field's subtree before the next field. When
	// null propagation nulls the object, keep only the first causal error.
	for i, inst := range instances {
		if !active[i] {
			continue
		}
		fatal := immediateFatal[i]
		var cause *graphQLError
		var errs []*graphQLError
		vals := make([]any, len(outs[i]))
		for _, gs := range slotsByInstance[i] {
			g := groups[gs.groupIdx]
			c := gresults[gs.groupIdx].completions[gs.pos]
			vals[g.fieldIndex] = c.value
			if c.fatal {
				fatal = true
				if cause == nil && len(c.errors) > 0 {
					cause = c.errors[0]
				}
			}
			errs = append(errs, c.errors...)
		}
		if fatal {
			failed[i] = true
			results[i].fatal = true
			if cause != nil {
				results[i].errors = []*graphQLError{cause}
			} else if len(errs) > 0 {
				results[i].errors = []*graphQLError{errs[0]}
			}
			continue
		}
		ti := getInfo(inst.obj.typeName)
		fields := make([]orderedField, len(ti.cfs))
		for k, cf := range ti.cfs {
			fields[k] = orderedField{key: cf.responseKey, value: vals[k]}
		}
		results[i].obj = orderedObject{fields: fields}
		results[i].errors = errs
	}
	for i := range instances {
		if !results[i].fatal {
			continue
		}
		for _, link := range instances[i].owners {
			if link.propagate {
				link.owner.aborted.Store(true)
			}
		}
	}
	return results
}

func (ex *executor) fieldCallsRPC(typeName string, cf *collectedField) bool {
	return ex.fieldNameCallsRPC(typeName, cf.field.Name)
}

func (ex *executor) fieldNameCallsRPC(typeName, name string) bool {
	if name == "__typename" {
		return false
	}
	obj := ex.c.objects[typeName]
	if obj == nil {
		return false
	}
	f := objectFieldIR(obj, name)
	if f == nil {
		return false
	}
	if f.Source.RPC != nil {
		return true
	}
	if f.Source.Reference != nil {
		return ex.referenceCallsRPC(f.Type.Name)
	}
	return false
}

func (ex *executor) rootFieldCallsRPC(cf *collectedField) bool {
	name := cf.field.Name
	switch name {
	case "__typename", "__schema", "__type", "_service":
		return false
	}
	if name == "_entities" && ex.c.hasEntities {
		return ex.entitiesCallsRPC(cf.field, cf.selection)
	}
	f := ex.c.query[name]
	if f == nil || f.Source.RPC == nil {
		return false
	}
	if f.Lookup && f.Source.RPC.Batch != nil {
		return ex.selectionCallsRPC(f.Type, cf.selection)
	}
	return true
}

func (ex *executor) entitiesCallsRPC(astField *ast.Field, selection ast.SelectionSet) bool {
	astArg := astField.Arguments.ForName("representations")
	if astArg == nil {
		return false
	}
	val, present, err := ex.evalValue(astArg.Value)
	if err != nil || !present || val == nil {
		return false
	}
	return ex.entitiesValueCallsRPC(val, selection)
}

func (ex *executor) entitiesValueCallsRPC(val any, selection ast.SelectionSet) bool {
	reps, ok := val.([]any)
	if !ok {
		m, isMap := val.(map[string]any)
		if !isMap {
			return false
		}
		reps = []any{m}
	}
	for _, rawRep := range reps {
		m, ok := rawRep.(map[string]any)
		if !ok {
			continue
		}
		if typeName, ok := m["__typename"].(string); ok && ex.entityTypeCallsRPC(typeName, selection) {
			return true
		}
	}
	return false
}

func (ex *executor) entityTypeCallsRPC(typeName string, selection ast.SelectionSet) bool {
	obj := ex.c.entityByName[typeName]
	if obj == nil {
		return false
	}
	return obj.EntityResolver != nil || ex.objectSelectionCallsRPC(typeName, selection)
}

type rpcSelectionKey struct {
	typeName string
	first    *ast.Selection
}

type rpcSelectionCache struct {
	mu        sync.Mutex
	results   map[rpcSelectionKey]bool
	fragments map[string]*ast.FragmentDefinition
}

func (ex *executor) lookupFragment(name string) *ast.FragmentDefinition {
	cache := ex.rpcCache
	cache.mu.Lock()
	frag, ok := cache.fragments[name]
	cache.mu.Unlock()
	if ok {
		return frag
	}
	frag = ex.doc.Fragments.ForName(name)
	cache.mu.Lock()
	if cache.fragments == nil {
		cache.fragments = map[string]*ast.FragmentDefinition{}
	}
	cache.fragments[name] = frag
	cache.mu.Unlock()
	return frag
}

func (ex *executor) selectionCallsRPC(tr ir.TypeRef, selection ast.SelectionSet) bool {
	if len(selection) == 0 {
		return false
	}
	switch tr.Kind {
	case ir.KindObject:
		return ex.objectSelectionCallsRPC(tr.Name, selection)
	case ir.KindUnion:
		u := ex.c.unions[tr.Name]
		if u == nil {
			return false
		}
		for _, m := range u.Members {
			if ex.objectSelectionCallsRPC(m.Type, selection) {
				return true
			}
		}
	}
	return false
}

func (ex *executor) objectSelectionCallsRPC(typeName string, selection ast.SelectionSet) bool {
	if len(selection) == 0 {
		return false
	}
	obj := ex.c.objects[typeName]
	if obj == nil {
		return false
	}
	key := rpcSelectionKey{typeName: typeName, first: &selection[0]}
	cache := ex.rpcCache
	cache.mu.Lock()
	if result, ok := cache.results[key]; ok {
		cache.mu.Unlock()
		return result
	}
	cache.mu.Unlock()
	result := ex.computeObjectSelectionCallsRPC(obj, typeName, selection)
	cache.mu.Lock()
	if cache.results == nil {
		cache.results = map[rpcSelectionKey]bool{}
	}
	cache.results[key] = result
	cache.mu.Unlock()
	return result
}

func (ex *executor) computeObjectSelectionCallsRPC(obj *ir.Object, typeName string, selection ast.SelectionSet) bool {
	for _, sel := range selection {
		switch s := sel.(type) {
		case *ast.Field:
			include, err := ex.shouldInclude(s.Directives)
			if err != nil {
				return false
			}
			if !include {
				continue
			}
			if ex.fieldNameCallsRPC(typeName, s.Name) {
				return true
			}
			if len(s.SelectionSet) == 0 {
				continue
			}
			f := objectFieldIR(obj, s.Name)
			if f == nil {
				continue
			}
			if ex.selectionCallsRPC(f.Type, s.SelectionSet) {
				return true
			}
		case *ast.FragmentSpread:
			include, err := ex.shouldInclude(s.Directives)
			if err != nil {
				return false
			}
			if !include {
				continue
			}
			frag := ex.lookupFragment(s.Name)
			if frag == nil {
				return false
			}
			include, err = ex.shouldInclude(frag.Directives)
			if err != nil {
				return false
			}
			if !include {
				continue
			}
			if !ex.typeConditionMatches(frag.TypeCondition, typeName) {
				continue
			}
			if ex.objectSelectionCallsRPC(typeName, frag.SelectionSet) {
				return true
			}
		case *ast.InlineFragment:
			include, err := ex.shouldInclude(s.Directives)
			if err != nil {
				return false
			}
			if !include {
				continue
			}
			if s.TypeCondition != "" && !ex.typeConditionMatches(s.TypeCondition, typeName) {
				continue
			}
			if ex.objectSelectionCallsRPC(typeName, s.SelectionSet) {
				return true
			}
		}
	}
	return false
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

func (c *compiled) keyTransportField(keyField *ir.Field) (protoreflect.FieldDescriptor, error) {
	ks := keyField.Source.Key
	if ks == nil || ks.Message == "" || ks.Number == 0 {
		return nil, fmt.Errorf("key field %q does not name the proto field carrying the key", keyField.Name)
	}
	md := c.messages[ks.Message]
	if md == nil {
		return nil, fmt.Errorf("key transport message %q is not reachable from the RPC descriptors on the server", ks.Message)
	}
	fd := md.Fields().ByNumber(protoreflect.FieldNumber(ks.Number))
	if fd == nil {
		return nil, fmt.Errorf("key transport field number %d is not found on %s", ks.Number, ks.Message)
	}
	return fd, nil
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
		if irField.Lookup && isNotFoundFieldError(ferr) {
			return nil, nil
		}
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
