package graphqlconnect

import (
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"strconv"
	"sync"

	"github.com/vektah/gqlparser/v2/ast"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

func objectFieldIR(o *ir.Object, name string) *ir.Field {
	if o == nil {
		return nil
	}
	for _, f := range o.Fields {
		if f.Name == name {
			return f
		}
	}
	return nil
}

func fieldPaths(parents []*selInstance, responseKey string) [][]any {
	paths := make([][]any, len(parents))
	for i, p := range parents {
		paths[i] = appendPath(p.path, responseKey)
	}
	return paths
}

func protoKeyIsZero(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
	switch fd.Kind() {
	case protoreflect.StringKind:
		return v.String() == ""
	case protoreflect.Int32Kind, protoreflect.Int64Kind,
		protoreflect.Sint32Kind, protoreflect.Sint64Kind,
		protoreflect.Sfixed32Kind, protoreflect.Sfixed64Kind:
		return v.Int() == 0
	case protoreflect.Uint32Kind, protoreflect.Uint64Kind,
		protoreflect.Fixed32Kind, protoreflect.Fixed64Kind:
		return v.Uint() == 0
	default:
		return false
	}
}

func protoKeyToken(fd protoreflect.FieldDescriptor, v protoreflect.Value) (string, error) {
	switch fd.Kind() {
	case protoreflect.StringKind:
		return "s:" + v.String(), nil
	case protoreflect.Int32Kind, protoreflect.Int64Kind,
		protoreflect.Sint32Kind, protoreflect.Sint64Kind,
		protoreflect.Sfixed32Kind, protoreflect.Sfixed64Kind:
		return "i:" + strconv.FormatInt(v.Int(), 10), nil
	case protoreflect.Uint32Kind, protoreflect.Uint64Kind,
		protoreflect.Fixed32Kind, protoreflect.Fixed64Kind:
		return "i:" + strconv.FormatUint(v.Uint(), 10), nil
	default:
		return "", fmt.Errorf("key field %s must be a string or integer field", fd.FullName())
	}
}

func chunkKeys(keys []string, maxBatchSize uint32) [][]string {
	if len(keys) == 0 {
		return nil
	}
	if maxBatchSize == 0 {
		return [][]string{keys}
	}
	size := int(maxBatchSize)
	var chunks [][]string
	for i := 0; i < len(keys); i += size {
		end := i + size
		if end > len(keys) {
			end = len(keys)
		}
		chunks = append(chunks, keys[i:end])
	}
	return chunks
}

func batchResponseByKey(resp proto.Message, entityField, entityKey int32) (map[string][]protoreflect.Message, error) {
	respMsg := resp.ProtoReflect()
	efd := respMsg.Descriptor().Fields().ByNumber(protoreflect.FieldNumber(entityField))
	if efd == nil {
		return nil, fmt.Errorf("batch entity field number %d is not found on response message %s", entityField, respMsg.Descriptor().FullName())
	}
	if !efd.IsList() || efd.IsMap() || (efd.Kind() != protoreflect.MessageKind && efd.Kind() != protoreflect.GroupKind) {
		return nil, fmt.Errorf("batch entity field %s is not a repeated message field", efd.FullName())
	}
	msgDesc := efd.Message()
	keyFD := msgDesc.Fields().ByNumber(protoreflect.FieldNumber(entityKey))
	if keyFD == nil {
		return nil, fmt.Errorf("batch entity key field number %d is not found on %s", entityKey, msgDesc.FullName())
	}
	if keyFD.IsList() || keyFD.IsMap() {
		return nil, fmt.Errorf("batch entity key field %s must not be repeated", keyFD.FullName())
	}
	list := respMsg.Get(efd).List()
	out := map[string][]protoreflect.Message{}
	for i := 0; i < list.Len(); i++ {
		m := list.Get(i).Message()
		token, err := protoKeyToken(keyFD, m.Get(keyFD))
		if err != nil {
			return nil, err
		}
		out[token] = append(out[token], m)
	}
	return out, nil
}

func (ex *executor) resolveSingleRPCGroup(parents []*selInstance, objDef *ir.Object, irField *ir.Field, cf *collectedField) []fieldResolution {
	results := make([]fieldResolution, len(parents))
	paths := fieldPaths(parents, cf.responseKey)
	failAll := func(msg string) []fieldResolution {
		for i := range parents {
			results[i].err = &fieldError{message: prefixPath(paths[i], msg)}
		}
		return results
	}
	rpc := irField.Source.RPC
	method := ex.c.methods[rpc.Procedure]
	if method == nil {
		return failAll(fmt.Sprintf("procedure %q is not registered on the Connect server", rpc.Procedure))
	}
	args, err := ex.resolveArguments(cf.field, irField.Args)
	if err != nil {
		return failAll("argument error: " + err.Error())
	}
	baseReq, err := ex.c.buildRequest(method, irField, args)
	if err != nil {
		return failAll(err.Error())
	}
	type callSlot struct {
		prepared   bool
		req        proto.Message
		prepErr    error
		resp       proto.Message
		ferr       *fieldError
		panicked   bool
		panicValue any
		panicStack []byte
	}
	slots := make([]callSlot, len(parents))
	for i, p := range parents {
		req := proto.Clone(baseReq)
		if err := ex.fillRequestBindings(req.ProtoReflect(), p.obj, objDef, rpc.Bindings); err != nil {
			slots[i].prepErr = err
			continue
		}
		slots[i].prepared = true
		slots[i].req = req
	}
	var wg sync.WaitGroup
	for i := range slots {
		if !slots[i].prepared {
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					slots[i].panicked = true
					slots[i].panicValue = r
					slots[i].panicStack = debug.Stack()
				}
			}()
			slots[i].resp, slots[i].ferr = ex.callProcedure(rpc.Procedure, slots[i].req)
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
	for i := range parents {
		if slots[i].prepErr != nil {
			results[i].err = &fieldError{message: prefixPath(paths[i], "binding error: "+slots[i].prepErr.Error())}
			continue
		}
		if slots[i].ferr != nil {
			results[i].err = slots[i].ferr
			continue
		}
		raw, ferr := ex.readRPCResponse(irField, rpc, slots[i].resp, paths[i])
		if ferr != nil {
			results[i].err = ferr
			continue
		}
		results[i].raw = raw
	}
	return results
}

func (ex *executor) fillRequestBindings(reqMsg protoreflect.Message, parent objectValue, objDef *ir.Object, bindings []*ir.Binding) error {
	reqDesc := reqMsg.Descriptor()
	for _, b := range bindings {
		reqFD := reqDesc.Fields().ByNumber(protoreflect.FieldNumber(b.RequestField))
		if reqFD == nil {
			return fmt.Errorf("request field number %d is not found on %s", b.RequestField, reqDesc.FullName())
		}
		parentField := objectFieldIR(objDef, b.ParentField)
		if parentField == nil {
			return fmt.Errorf("parent field %q is not defined on object type %q", b.ParentField, objDef.Name)
		}
		switch {
		case parentField.Source.Key != nil:
			if parent.keys == nil {
				return fmt.Errorf("object %s holds no key value", parent.typeName)
			}
			val, ok := parent.keys[parentField.Name]
			if !ok || val == nil {
				continue
			}
			if err := ex.c.setInputField(reqMsg, reqFD, parentField.Type, normalizeInputValue(val)); err != nil {
				return fmt.Errorf("binding %q: %w", parentField.Name, err)
			}
		case parentField.Source.ProtoField != nil:
			if parent.msg == nil {
				return fmt.Errorf("object %s has no proto message", parent.typeName)
			}
			pfd := parent.msg.Descriptor().Fields().ByNumber(protoreflect.FieldNumber(parentField.Source.ProtoField.Number))
			if pfd == nil {
				return fmt.Errorf("proto field number %d is not found on %s", parentField.Source.ProtoField.Number, parent.msg.Descriptor().FullName())
			}
			if pfd.HasPresence() && !parent.msg.Has(pfd) {
				continue
			}
			if err := copyProtoFieldValue(reqMsg, reqFD, parent.msg, pfd); err != nil {
				return fmt.Errorf("binding %q: %w", parentField.Name, err)
			}
		default:
			return fmt.Errorf("parent field %q is not backed by a proto field or key", b.ParentField)
		}
	}
	return nil
}

func (c *compiled) protoFieldToInput(msg protoreflect.Message, fd protoreflect.FieldDescriptor, tr ir.TypeRef) (any, error) {
	if fd.IsList() {
		if !tr.List {
			return nil, fmt.Errorf("GraphQL type is not a list, but proto field %s is repeated", fd.FullName())
		}
		list := msg.Get(fd).List()
		out := make([]any, 0, list.Len())
		elemType := tr
		elemType.List = false
		elemType.Nullable = false
		for i := 0; i < list.Len(); i++ {
			v, err := c.singleProtoToInput(fd, list.Get(i), elemType)
			if err != nil {
				return nil, fmt.Errorf("[%d]: %w", i, err)
			}
			out = append(out, v)
		}
		return out, nil
	}
	if tr.List {
		return nil, fmt.Errorf("GraphQL type is a list, but proto field %s is not repeated", fd.FullName())
	}
	return c.singleProtoToInput(fd, msg.Get(fd), tr)
}

func (c *compiled) singleProtoToInput(fd protoreflect.FieldDescriptor, v protoreflect.Value, tr ir.TypeRef) (any, error) {
	switch tr.Kind {
	case ir.KindScalar:
		out, err := c.encodeScalar(tr, makeProtoValue(fd, v))
		if err != nil {
			return nil, err
		}
		if out == nil {
			return nil, nil
		}
		return normalizeInputValue(out), nil
	case ir.KindEnum:
		if fd.Kind() != protoreflect.EnumKind {
			return nil, fmt.Errorf("proto field %s is not an enum", fd.FullName())
		}
		e := c.enums[tr.Name]
		if e == nil {
			return nil, fmt.Errorf("enum %q is not defined", tr.Name)
		}
		n := int32(v.Enum())
		for _, ignored := range e.Ignored {
			if ignored == n {
				return nil, fmt.Errorf("enum %s value number %d is ignored", tr.Name, n)
			}
		}
		for _, val := range e.Values {
			if val.Number == n {
				return val.Name, nil
			}
		}
		return nil, fmt.Errorf("enum %s has no value number %d", tr.Name, n)
	default:
		return nil, fmt.Errorf("unsupported binding type kind %s", tr.Kind)
	}
}

func copyProtoFieldValue(dst protoreflect.Message, dstFD protoreflect.FieldDescriptor, src protoreflect.Message, srcFD protoreflect.FieldDescriptor) error {
	if srcFD.IsList() {
		if !dstFD.IsList() {
			return fmt.Errorf("proto field %s is repeated, but request field %s is not", srcFD.FullName(), dstFD.FullName())
		}
		srcList := src.Get(srcFD).List()
		dstList := dst.Mutable(dstFD).List()
		for i := 0; i < srcList.Len(); i++ {
			v, err := convertProtoValueForCopy(srcFD, srcList.Get(i), dstFD)
			if err != nil {
				return fmt.Errorf("[%d]: %w", i, err)
			}
			dstList.Append(v)
		}
		return nil
	}
	if dstFD.IsList() {
		return fmt.Errorf("request field %s is repeated, but proto field %s is not", dstFD.FullName(), srcFD.FullName())
	}
	v, err := convertProtoValueForCopy(srcFD, src.Get(srcFD), dstFD)
	if err != nil {
		return err
	}
	dst.Set(dstFD, v)
	return nil
}

func convertProtoValueForCopy(srcFD protoreflect.FieldDescriptor, v protoreflect.Value, dstFD protoreflect.FieldDescriptor) (protoreflect.Value, error) {
	if srcFD.Kind() != dstFD.Kind() {
		return protoreflect.Value{}, fmt.Errorf("proto kind %s does not match %s", srcFD.Kind(), dstFD.Kind())
	}
	switch srcFD.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		if srcFD.Message().FullName() != dstFD.Message().FullName() {
			return protoreflect.Value{}, fmt.Errorf("message %s does not match %s", srcFD.Message().FullName(), dstFD.Message().FullName())
		}
		if v.Message().Descriptor() == dstFD.Message() {
			return v, nil
		}
		b, err := proto.Marshal(v.Message().Interface())
		if err != nil {
			return protoreflect.Value{}, err
		}
		m := dynamicpb.NewMessage(dstFD.Message())
		if err := proto.Unmarshal(b, m); err != nil {
			return protoreflect.Value{}, err
		}
		return protoreflect.ValueOfMessage(m), nil
	case protoreflect.EnumKind:
		if srcFD.Enum().FullName() != dstFD.Enum().FullName() {
			return protoreflect.Value{}, fmt.Errorf("enum %s does not match %s", srcFD.Enum().FullName(), dstFD.Enum().FullName())
		}
		return v, nil
	default:
		return v, nil
	}
}

func (ex *executor) batchKeyProtoValue(parent objectValue, objDef *ir.Object, fieldName string, keyFD protoreflect.FieldDescriptor) (protoreflect.Value, bool, error) {
	fieldIR := objectFieldIR(objDef, fieldName)
	if fieldIR == nil {
		return protoreflect.Value{}, false, fmt.Errorf("parent field %q is not defined on object type %q", fieldName, objDef.Name)
	}
	if fieldIR.Source.ProtoField != nil {
		if parent.msg == nil {
			return protoreflect.Value{}, false, fmt.Errorf("object %s has no proto message", parent.typeName)
		}
		pfd := parent.msg.Descriptor().Fields().ByNumber(protoreflect.FieldNumber(fieldIR.Source.ProtoField.Number))
		if pfd == nil {
			return protoreflect.Value{}, false, fmt.Errorf("proto field number %d is not found on %s", fieldIR.Source.ProtoField.Number, parent.msg.Descriptor().FullName())
		}
		if pfd.IsList() || pfd.IsMap() {
			return protoreflect.Value{}, false, fmt.Errorf("parent key field %q must not be repeated", fieldName)
		}
		if pfd.HasPresence() && !parent.msg.Has(pfd) {
			return protoreflect.Value{}, false, nil
		}
		pv, err := convertProtoKeyValueForRequest(pfd, parent.msg.Get(pfd), keyFD)
		if err != nil {
			return protoreflect.Value{}, false, err
		}
		return pv, true, nil
	}
	if fieldIR.Source.Key != nil {
		if parent.keys == nil {
			return protoreflect.Value{}, false, fmt.Errorf("object %s holds no key value", parent.typeName)
		}
		val, ok := parent.keys[fieldName]
		if !ok || val == nil {
			return protoreflect.Value{}, false, nil
		}
		if fieldIR.Type.Kind != ir.KindScalar {
			return protoreflect.Value{}, false, fmt.Errorf("parent key field %q must have a scalar type", fieldName)
		}
		tr := fieldIR.Type
		tr.List = false
		pv, err := ex.c.convertNonListInput(tr, keyFD, normalizeInputValue(val))
		if err != nil {
			return protoreflect.Value{}, false, err
		}
		return pv, true, nil
	}
	return protoreflect.Value{}, false, fmt.Errorf("parent field %q is not backed by a proto field or key", fieldName)
}

func convertProtoKeyValueForRequest(srcFD protoreflect.FieldDescriptor, v protoreflect.Value, dstFD protoreflect.FieldDescriptor) (protoreflect.Value, error) {
	srcKind := srcFD.Kind()
	dstKind := dstFD.Kind()
	if srcKind == protoreflect.StringKind || dstKind == protoreflect.StringKind {
		if srcKind != protoreflect.StringKind || dstKind != protoreflect.StringKind {
			return protoreflect.Value{}, fmt.Errorf("key proto kind %s does not match %s", srcKind, dstKind)
		}
		return protoreflect.ValueOfString(v.String()), nil
	}
	srcSigned := isSignedKeyKind(srcKind)
	srcUnsigned := isUnsignedKeyKind(srcKind)
	dstSigned := isSignedKeyKind(dstKind)
	dstUnsigned := isUnsignedKeyKind(dstKind)
	if (!srcSigned && !srcUnsigned) || (!dstSigned && !dstUnsigned) {
		return protoreflect.Value{}, fmt.Errorf("key proto kind %s or %s is not a string or integer", srcKind, dstKind)
	}
	if srcSigned {
		n := v.Int()
		if dstSigned {
			switch dstKind {
			case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
				if n < -1<<31 || n > 1<<31-1 {
					return protoreflect.Value{}, fmt.Errorf("integer %d is out of range for %s", n, dstKind)
				}
				return protoreflect.ValueOfInt32(int32(n)), nil
			default:
				return protoreflect.ValueOfInt64(n), nil
			}
		}
		if n < 0 {
			return protoreflect.Value{}, fmt.Errorf("negative integer %d cannot be stored in %s", n, dstKind)
		}
		return convertUintKey(uint64(n), dstKind)
	}
	u := v.Uint()
	if dstUnsigned {
		return convertUintKey(u, dstKind)
	}
	switch dstKind {
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		if u > 1<<31-1 {
			return protoreflect.Value{}, fmt.Errorf("integer %d is out of range for %s", u, dstKind)
		}
		return protoreflect.ValueOfInt32(int32(u)), nil
	default:
		if u > 1<<63-1 {
			return protoreflect.Value{}, fmt.Errorf("integer %d is out of range for %s", u, dstKind)
		}
		return protoreflect.ValueOfInt64(int64(u)), nil
	}
}

func convertUintKey(u uint64, dstKind protoreflect.Kind) (protoreflect.Value, error) {
	switch dstKind {
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		if u > 1<<32-1 {
			return protoreflect.Value{}, fmt.Errorf("integer %d is out of range for %s", u, dstKind)
		}
		return protoreflect.ValueOfUint32(uint32(u)), nil
	default:
		return protoreflect.ValueOfUint64(u), nil
	}
}

func isSignedKeyKind(k protoreflect.Kind) bool {
	switch k {
	case protoreflect.Int32Kind, protoreflect.Int64Kind,
		protoreflect.Sint32Kind, protoreflect.Sint64Kind,
		protoreflect.Sfixed32Kind, protoreflect.Sfixed64Kind:
		return true
	default:
		return false
	}
}

func isUnsignedKeyKind(k protoreflect.Kind) bool {
	switch k {
	case protoreflect.Uint32Kind, protoreflect.Uint64Kind,
		protoreflect.Fixed32Kind, protoreflect.Fixed64Kind:
		return true
	default:
		return false
	}
}

func (ex *executor) resolveBatchRPCGroup(parents []*selInstance, objDef *ir.Object, irField *ir.Field, cf *collectedField) []fieldResolution {
	results := make([]fieldResolution, len(parents))
	paths := fieldPaths(parents, cf.responseKey)
	failAll := func(msg string) []fieldResolution {
		for i := range parents {
			results[i].err = &fieldError{message: prefixPath(paths[i], msg)}
		}
		return results
	}
	rpc := irField.Source.RPC
	b := rpc.Batch
	method := ex.c.methods[rpc.Procedure]
	if method == nil {
		return failAll(fmt.Sprintf("procedure %q is not registered on the Connect server", rpc.Procedure))
	}
	args, err := ex.resolveArguments(cf.field, irField.Args)
	if err != nil {
		return failAll("argument error: " + err.Error())
	}
	baseReq, err := ex.c.buildRequest(method, irField, args)
	if err != nil {
		return failAll(err.Error())
	}
	keyFD := method.Input().Fields().ByNumber(protoreflect.FieldNumber(b.KeyField))
	if keyFD == nil || !keyFD.IsList() || keyFD.IsMap() {
		return failAll(fmt.Sprintf("batch key field number %d is not valid on request message %s", b.KeyField, method.Input().FullName()))
	}
	var keyBinding *ir.Binding
	for _, bind := range rpc.Bindings {
		if bind.RequestField == b.KeyField {
			if keyBinding != nil {
				return failAll(fmt.Sprintf("batch field has multiple bindings for key field %d", b.KeyField))
			}
			keyBinding = bind
		}
	}
	if keyBinding == nil {
		return failAll(fmt.Sprintf("batch field has no binding for key field %d", b.KeyField))
	}
	type parentKey struct {
		hasKey   bool
		token    string
		protoVal protoreflect.Value
		result   any
		err      *fieldError
	}
	keys := make([]parentKey, len(parents))
	for i, p := range parents {
		pv, present, err := ex.batchKeyProtoValue(p.obj, objDef, keyBinding.ParentField, keyFD)
		if err != nil {
			keys[i].err = &fieldError{message: prefixPath(paths[i], err.Error())}
			continue
		}
		if !present {
			continue
		}
		token, err := protoKeyToken(keyFD, pv)
		if err != nil {
			keys[i].err = &fieldError{message: prefixPath(paths[i], err.Error())}
			continue
		}
		keys[i].hasKey = true
		keys[i].token = token
		keys[i].protoVal = pv
	}
	var uniqueTokens []string
	uniqueVals := map[string]protoreflect.Value{}
	for i := range keys {
		if !keys[i].hasKey {
			continue
		}
		if _, ok := uniqueVals[keys[i].token]; !ok {
			uniqueVals[keys[i].token] = keys[i].protoVal
			uniqueTokens = append(uniqueTokens, keys[i].token)
		}
	}
	type chunkOutcome struct {
		chunk      []string
		chunkSet   map[string]bool
		minParent  int
		byToken    map[string][]protoreflect.Message
		ferr       *fieldError
		localErr   error
		panicked   bool
		panicValue any
		panicStack []byte
	}
	var chunks []*chunkOutcome
	for _, chunk := range chunkKeys(uniqueTokens, b.MaxBatchSize) {
		chunkSet := map[string]bool{}
		for _, tok := range chunk {
			chunkSet[tok] = true
		}
		minParent := -1
		for i := range keys {
			if keys[i].hasKey && chunkSet[keys[i].token] {
				minParent = i
				break
			}
		}
		chunks = append(chunks, &chunkOutcome{chunk: chunk, chunkSet: chunkSet, minParent: minParent})
	}
	var wg sync.WaitGroup
	for _, co := range chunks {
		wg.Add(1)
		go func(co *chunkOutcome) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					co.panicked = true
					co.panicValue = r
					co.panicStack = debug.Stack()
				}
			}()
			req := proto.Clone(baseReq)
			list := req.ProtoReflect().Mutable(keyFD).List()
			for _, tok := range co.chunk {
				list.Append(uniqueVals[tok])
			}
			resp, ferr := ex.callProcedure(rpc.Procedure, req)
			if ferr != nil {
				co.ferr = ferr
				return
			}
			byToken, err := batchResponseByKey(resp, b.EntityField, b.EntityKey)
			if err != nil {
				co.localErr = err
				return
			}
			co.byToken = byToken
		}(co)
	}
	wg.Wait()
	panicChunk := -1
	for ci, co := range chunks {
		if !co.panicked {
			continue
		}
		if panicChunk < 0 || co.minParent < chunks[panicChunk].minParent {
			panicChunk = ci
		}
	}
	if panicChunk >= 0 {
		co := chunks[panicChunk]
		if co.panicValue == http.ErrAbortHandler {
			panic(http.ErrAbortHandler)
		}
		panic(panicWithStack{value: co.panicValue, stack: co.panicStack})
	}
	for _, co := range chunks {
		if co.ferr != nil {
			for i := range keys {
				if keys[i].err == nil && keys[i].hasKey && co.chunkSet[keys[i].token] {
					keys[i].err = co.ferr
				}
			}
			continue
		}
		if co.localErr != nil {
			for i := range keys {
				if keys[i].err == nil && keys[i].hasKey && co.chunkSet[keys[i].token] {
					keys[i].err = &fieldError{message: prefixPath(paths[i], co.localErr.Error())}
				}
			}
			continue
		}
		for i := range keys {
			if keys[i].err != nil || !keys[i].hasKey || !co.chunkSet[keys[i].token] {
				continue
			}
			matches := co.byToken[keys[i].token]
			if b.Group {
				out := make([]any, 0, len(matches))
				for _, m := range matches {
					out = append(out, objectValue{msg: m, typeName: irField.Type.Name})
				}
				keys[i].result = out
				continue
			}
			switch len(matches) {
			case 0:
				keys[i].result = nil
			case 1:
				keys[i].result = objectValue{msg: matches[0], typeName: irField.Type.Name}
			default:
				keys[i].err = &fieldError{message: prefixPath(paths[i], fmt.Sprintf("multiple entities returned for key %q", keys[i].token))}
			}
		}
	}
	for i := range keys {
		if keys[i].err != nil {
			results[i].err = keys[i].err
			continue
		}
		if !keys[i].hasKey {
			if b.Group {
				results[i].raw = []any{}
			} else {
				results[i].raw = nil
			}
			continue
		}
		results[i].raw = keys[i].result
	}
	return results
}

func (ex *executor) resolveReferenceGroup(parents []*selInstance, objDef *ir.Object, irField *ir.Field, cf *collectedField) []fieldResolution {
	results := make([]fieldResolution, len(parents))
	paths := fieldPaths(parents, cf.responseKey)
	failAll := func(msg string) []fieldResolution {
		for i := range parents {
			results[i].err = &fieldError{message: prefixPath(paths[i], msg)}
		}
		return results
	}
	src := irField.Source.Reference
	targetName := irField.Type.Name
	target := ex.c.objects[targetName]
	if target == nil {
		return failAll(fmt.Sprintf("reference target type %q is not defined", targetName))
	}
	if len(target.Key) != 1 {
		return failAll(fmt.Sprintf("reference target type %q must have exactly one key", targetName))
	}
	targetKeyField := objectFieldIR(target, target.Key[0])
	if targetKeyField == nil {
		return failAll(fmt.Sprintf("reference target type %q has no key field %q", targetName, target.Key[0]))
	}
	keyType := targetKeyField.Type
	if keyType.Kind != ir.KindScalar {
		return failAll(fmt.Sprintf("reference key field %q on %s must have a scalar type", targetKeyField.Name, targetName))
	}
	resolver := target.EntityResolver
	var method protoreflect.MethodDescriptor
	var reqKeyFD protoreflect.FieldDescriptor
	if resolver != nil {
		method = ex.c.methods[resolver.Procedure]
		if method == nil {
			return failAll(fmt.Sprintf("procedure %q is not registered on the Connect server", resolver.Procedure))
		}
		reqKeyFD = method.Input().Fields().ByNumber(protoreflect.FieldNumber(resolver.Batch.KeyField))
		if reqKeyFD == nil || !reqKeyFD.IsList() || reqKeyFD.IsMap() {
			return failAll(fmt.Sprintf("batch key field number %d is not valid on request message %s", resolver.Batch.KeyField, method.Input().FullName()))
		}
	}
	type occurrence struct {
		parent   int
		elem     int
		token    string
		protoVal protoreflect.Value
	}
	type parentState struct {
		err    *fieldError
		list   bool
		items  []any
		scalar any
	}
	states := make([]parentState, len(parents))
	var occs []occurrence
	for i, p := range parents {
		if p.obj.msg == nil {
			states[i].err = &fieldError{message: prefixPath(paths[i], fmt.Sprintf("object %s has no proto message", p.obj.typeName))}
			continue
		}
		fd := p.obj.msg.Descriptor().Fields().ByNumber(protoreflect.FieldNumber(src.Number))
		if fd == nil {
			states[i].err = &fieldError{message: prefixPath(paths[i], fmt.Sprintf("proto field number %d is not found on %s", src.Number, p.obj.msg.Descriptor().FullName()))}
			continue
		}
		if fd.IsMap() {
			states[i].err = &fieldError{message: prefixPath(paths[i], fmt.Sprintf("reference field %s must not be a map", fd.FullName()))}
			continue
		}
		if irField.Type.List != fd.IsList() {
			states[i].err = &fieldError{message: prefixPath(paths[i], fmt.Sprintf("reference field %s does not match the GraphQL list type", fd.FullName()))}
			continue
		}
		if fd.IsList() {
			states[i].list = true
			list := p.obj.msg.Get(fd).List()
			items := make([]any, 0, list.Len())
			for j := 0; j < list.Len(); j++ {
				v := list.Get(j)
				if protoKeyIsZero(fd, v) {
					items = append(items, nil)
					continue
				}
				kv, err := ex.c.encodeScalar(keyType, protoValue{fd: fd, v: v})
				if err != nil {
					items = append(items, listElementError{err: err})
					continue
				}
				if resolver == nil {
					items = append(items, objectValue{typeName: targetName, keys: map[string]any{src.Key: kv}})
					continue
				}
				tr := keyType
				tr.List = false
				pv, err := ex.c.convertNonListInput(tr, reqKeyFD, normalizeInputValue(kv))
				if err != nil {
					items = append(items, listElementError{err: fmt.Errorf("key conversion failed: %w", err)})
					continue
				}
				token, err := protoKeyToken(reqKeyFD, pv)
				if err != nil {
					items = append(items, listElementError{err: err})
					continue
				}
				items = append(items, nil)
				occs = append(occs, occurrence{parent: i, elem: j, token: token, protoVal: pv})
			}
			states[i].items = items
			continue
		}
		if fd.HasPresence() && !p.obj.msg.Has(fd) {
			continue
		}
		v := p.obj.msg.Get(fd)
		if protoKeyIsZero(fd, v) {
			continue
		}
		kv, err := ex.c.encodeScalar(keyType, protoValue{fd: fd, v: v})
		if err != nil {
			states[i].err = &fieldError{message: prefixPath(paths[i], err.Error())}
			continue
		}
		if resolver == nil {
			states[i].scalar = objectValue{typeName: targetName, keys: map[string]any{src.Key: kv}}
			continue
		}
		tr := keyType
		tr.List = false
		pv, err := ex.c.convertNonListInput(tr, reqKeyFD, normalizeInputValue(kv))
		if err != nil {
			states[i].err = &fieldError{message: prefixPath(paths[i], fmt.Sprintf("key conversion failed: %v", err))}
			continue
		}
		token, err := protoKeyToken(reqKeyFD, pv)
		if err != nil {
			states[i].err = &fieldError{message: prefixPath(paths[i], err.Error())}
			continue
		}
		occs = append(occs, occurrence{parent: i, elem: -1, token: token, protoVal: pv})
	}
	if resolver != nil && len(occs) > 0 {
		var uniqueTokens []string
		uniqueVals := map[string]protoreflect.Value{}
		for _, occ := range occs {
			if _, ok := uniqueVals[occ.token]; !ok {
				uniqueVals[occ.token] = occ.protoVal
				uniqueTokens = append(uniqueTokens, occ.token)
			}
		}
		type chunkOutcome struct {
			chunk      []string
			chunkSet   map[string]bool
			minParent  int
			byToken    map[string][]protoreflect.Message
			ferr       *fieldError
			localErr   error
			panicked   bool
			panicValue any
			panicStack []byte
		}
		var chunks []*chunkOutcome
		for _, chunk := range chunkKeys(uniqueTokens, resolver.Batch.MaxBatchSize) {
			chunkSet := map[string]bool{}
			for _, tok := range chunk {
				chunkSet[tok] = true
			}
			minParent := -1
			for _, occ := range occs {
				if chunkSet[occ.token] && (minParent < 0 || occ.parent < minParent) {
					minParent = occ.parent
				}
			}
			chunks = append(chunks, &chunkOutcome{chunk: chunk, chunkSet: chunkSet, minParent: minParent})
		}
		var wg sync.WaitGroup
		for _, co := range chunks {
			wg.Add(1)
			go func(co *chunkOutcome) {
				defer wg.Done()
				defer func() {
					if r := recover(); r != nil {
						co.panicked = true
						co.panicValue = r
						co.panicStack = debug.Stack()
					}
				}()
				req := dynamicpb.NewMessage(method.Input())
				list := req.Mutable(reqKeyFD).List()
				for _, tok := range co.chunk {
					list.Append(uniqueVals[tok])
				}
				resp, ferr := ex.callProcedure(resolver.Procedure, req)
				if ferr != nil {
					co.ferr = ferr
					return
				}
				byToken, err := batchResponseByKey(resp, resolver.Batch.EntityField, resolver.Batch.EntityKey)
				if err != nil {
					co.localErr = err
					return
				}
				co.byToken = byToken
			}(co)
		}
		wg.Wait()
		panicChunk := -1
		for ci, co := range chunks {
			if !co.panicked {
				continue
			}
			if panicChunk < 0 || co.minParent < chunks[panicChunk].minParent {
				panicChunk = ci
			}
		}
		if panicChunk >= 0 {
			co := chunks[panicChunk]
			if co.panicValue == http.ErrAbortHandler {
				panic(http.ErrAbortHandler)
			}
			panic(panicWithStack{value: co.panicValue, stack: co.panicStack})
		}
		for _, co := range chunks {
			if co.ferr != nil {
				for _, occ := range occs {
					if co.chunkSet[occ.token] && states[occ.parent].err == nil {
						states[occ.parent].err = co.ferr
					}
				}
				continue
			}
			if co.localErr != nil {
				for _, occ := range occs {
					if co.chunkSet[occ.token] && states[occ.parent].err == nil {
						states[occ.parent].err = &fieldError{message: prefixPath(paths[occ.parent], co.localErr.Error())}
					}
				}
				continue
			}
			for _, occ := range occs {
				if !co.chunkSet[occ.token] || states[occ.parent].err != nil {
					continue
				}
				matches := co.byToken[occ.token]
				switch len(matches) {
				case 0:
				case 1:
					obj := objectValue{msg: matches[0], typeName: targetName}
					if occ.elem < 0 {
						states[occ.parent].scalar = obj
					} else {
						states[occ.parent].items[occ.elem] = obj
					}
				default:
					msg := fmt.Sprintf("multiple entities returned for key %q", occ.token)
					if occ.elem < 0 {
						states[occ.parent].err = &fieldError{message: prefixPath(paths[occ.parent], msg)}
					} else if states[occ.parent].items[occ.elem] == nil {
						states[occ.parent].items[occ.elem] = listElementError{err: errors.New(msg)}
					}
				}
			}
		}
	}
	for i := range states {
		if states[i].err != nil {
			results[i].err = states[i].err
			continue
		}
		if states[i].list {
			results[i].raw = states[i].items
		} else {
			results[i].raw = states[i].scalar
		}
	}
	return results
}

func (ex *executor) resolveEntities(astField *ast.Field, path []any) (any, []*graphQLError, *fieldError) {
	astArg := astField.Arguments.ForName("representations")
	if astArg == nil {
		return nil, nil, &fieldError{message: prefixPath(path, "argument \"representations\" is required")}
	}
	val, present, err := ex.evalValue(astArg.Value)
	if err != nil {
		return nil, nil, &fieldError{message: prefixPath(path, "argument error: "+err.Error())}
	}
	if !present || val == nil {
		return nil, nil, &fieldError{message: prefixPath(path, "argument \"representations\": non-null argument is missing or null")}
	}
	reps, ok := val.([]any)
	if !ok {
		if m, isMap := val.(map[string]any); isMap {
			reps = []any{m}
		} else {
			return nil, nil, &fieldError{message: prefixPath(path, "argument \"representations\": expected a list")}
		}
	}
	results := make([]any, len(reps))
	repErrs := make([][]*graphQLError, len(reps))
	type entityEntry struct {
		repIndex int
		token    string
	}
	type entityGroup struct {
		obj         *ir.Object
		resolver    *ir.EntityResolver
		method      protoreflect.MethodDescriptor
		reqKeyFD    protoreflect.FieldDescriptor
		keyType     ir.TypeRef
		entries     []entityEntry
		uniqueOrder []string
		uniqueVals  map[string]protoreflect.Value
	}
	var groups []*entityGroup
	groupByName := map[string]*entityGroup{}
	for i, rawRep := range reps {
		repPath := appendPath(path, i)
		m, ok := rawRep.(map[string]any)
		if !ok {
			repErrs[i] = append(repErrs[i], errAt(repPath, prefixPath(repPath, "representation must be an object"), nil))
			continue
		}
		rawTypeName, ok := m["__typename"]
		if !ok {
			repErrs[i] = append(repErrs[i], errAt(repPath, prefixPath(repPath, "representation is missing __typename"), nil))
			continue
		}
		typeName, ok := rawTypeName.(string)
		if !ok {
			repErrs[i] = append(repErrs[i], errAt(repPath, prefixPath(repPath, "__typename must be a string"), nil))
			continue
		}
		obj := ex.c.entityByName[typeName]
		if obj == nil {
			repErrs[i] = append(repErrs[i], errAt(repPath, prefixPath(repPath, fmt.Sprintf("type %q is not an entity of this subgraph", typeName)), nil))
			continue
		}
		if len(obj.Key) != 1 {
			repErrs[i] = append(repErrs[i], errAt(repPath, prefixPath(repPath, fmt.Sprintf("entity %q has an invalid key declaration", typeName)), nil))
			continue
		}
		keyName := obj.Key[0]
		rawKey, ok := m[keyName]
		if !ok || rawKey == nil {
			repErrs[i] = append(repErrs[i], errAt(repPath, prefixPath(repPath, fmt.Sprintf("representation of %s is missing key field %q", typeName, keyName)), nil))
			continue
		}
		keyField := objectFieldIR(obj, keyName)
		if keyField == nil {
			repErrs[i] = append(repErrs[i], errAt(repPath, prefixPath(repPath, fmt.Sprintf("entity %q has no key field %q", typeName, keyName)), nil))
			continue
		}
		if obj.EntityResolver == nil {
			if keyField.Type.Kind != ir.KindScalar {
				repErrs[i] = append(repErrs[i], errAt(repPath, prefixPath(repPath, fmt.Sprintf("key field %q of %s must have a scalar type", keyName, typeName)), nil))
				continue
			}
			coerced, err := coerceScalarVariable(keyField.Type.Name, rawKey, pathKey(repPath))
			if err != nil {
				repErrs[i] = append(repErrs[i], errAt(repPath, err.Error(), nil))
				continue
			}
			results[i] = objectValue{typeName: typeName, keys: map[string]any{keyName: coerced}}
			continue
		}
		group := groupByName[typeName]
		if group == nil {
			method := ex.c.methods[obj.EntityResolver.Procedure]
			if method == nil {
				repErrs[i] = append(repErrs[i], errAt(repPath, prefixPath(repPath, fmt.Sprintf("procedure %q is not registered on the Connect server", obj.EntityResolver.Procedure)), nil))
				continue
			}
			reqKeyFD := method.Input().Fields().ByNumber(protoreflect.FieldNumber(obj.EntityResolver.Batch.KeyField))
			if reqKeyFD == nil || !reqKeyFD.IsList() || reqKeyFD.IsMap() {
				repErrs[i] = append(repErrs[i], errAt(repPath, prefixPath(repPath, fmt.Sprintf("batch key field number %d is not valid on request message %s", obj.EntityResolver.Batch.KeyField, method.Input().FullName())), nil))
				continue
			}
			group = &entityGroup{
				obj:        obj,
				resolver:   obj.EntityResolver,
				method:     method,
				reqKeyFD:   reqKeyFD,
				keyType:    keyField.Type,
				uniqueVals: map[string]protoreflect.Value{},
			}
			groupByName[typeName] = group
			groups = append(groups, group)
		}
		tr := group.keyType
		tr.List = false
		pv, err := ex.c.convertNonListInput(tr, group.reqKeyFD, normalizeInputValue(rawKey))
		if err != nil {
			repErrs[i] = append(repErrs[i], errAt(repPath, prefixPath(repPath, fmt.Sprintf("key field %q: %v", keyName, err)), nil))
			continue
		}
		token, err := protoKeyToken(group.reqKeyFD, pv)
		if err != nil {
			repErrs[i] = append(repErrs[i], errAt(repPath, prefixPath(repPath, fmt.Sprintf("key field %q: %v", keyName, err)), nil))
			continue
		}
		group.entries = append(group.entries, entityEntry{repIndex: i, token: token})
		if _, seen := group.uniqueVals[token]; !seen {
			group.uniqueVals[token] = pv
			group.uniqueOrder = append(group.uniqueOrder, token)
		}
	}
	type chunkTask struct {
		group      *entityGroup
		chunk      []string
		chunkSet   map[string]bool
		minRep     int
		byToken    map[string][]protoreflect.Message
		ferr       *fieldError
		localErr   error
		panicked   bool
		panicValue any
		panicStack []byte
	}
	var tasks []*chunkTask
	for _, group := range groups {
		for _, chunk := range chunkKeys(group.uniqueOrder, group.resolver.Batch.MaxBatchSize) {
			chunkSet := map[string]bool{}
			for _, tok := range chunk {
				chunkSet[tok] = true
			}
			minRep := -1
			for _, entry := range group.entries {
				if chunkSet[entry.token] && (minRep < 0 || entry.repIndex < minRep) {
					minRep = entry.repIndex
				}
			}
			tasks = append(tasks, &chunkTask{group: group, chunk: chunk, chunkSet: chunkSet, minRep: minRep})
		}
	}
	var wg sync.WaitGroup
	for _, task := range tasks {
		wg.Add(1)
		go func(task *chunkTask) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					task.panicked = true
					task.panicValue = r
					task.panicStack = debug.Stack()
				}
			}()
			req := dynamicpb.NewMessage(task.group.method.Input())
			list := req.Mutable(task.group.reqKeyFD).List()
			for _, tok := range task.chunk {
				list.Append(task.group.uniqueVals[tok])
			}
			resp, ferr := ex.callProcedure(task.group.resolver.Procedure, req)
			if ferr != nil {
				task.ferr = ferr
				return
			}
			byToken, err := batchResponseByKey(resp, task.group.resolver.Batch.EntityField, task.group.resolver.Batch.EntityKey)
			if err != nil {
				task.localErr = err
				return
			}
			task.byToken = byToken
		}(task)
	}
	wg.Wait()
	panicTask := -1
	for ti, task := range tasks {
		if !task.panicked {
			continue
		}
		if panicTask < 0 || task.minRep < tasks[panicTask].minRep {
			panicTask = ti
		}
	}
	if panicTask >= 0 {
		task := tasks[panicTask]
		if task.panicValue == http.ErrAbortHandler {
			panic(http.ErrAbortHandler)
		}
		panic(panicWithStack{value: task.panicValue, stack: task.panicStack})
	}
	for _, task := range tasks {
		for _, entry := range task.group.entries {
			if !task.chunkSet[entry.token] {
				continue
			}
			repPath := appendPath(path, entry.repIndex)
			if task.ferr != nil {
				repErrs[entry.repIndex] = append(repErrs[entry.repIndex], errAt(repPath, task.ferr.message, task.ferr.extensions))
				results[entry.repIndex] = nil
				continue
			}
			if task.localErr != nil {
				repErrs[entry.repIndex] = append(repErrs[entry.repIndex], errAt(repPath, prefixPath(repPath, task.localErr.Error()), nil))
				results[entry.repIndex] = nil
				continue
			}
			matches := task.byToken[entry.token]
			switch len(matches) {
			case 0:
				results[entry.repIndex] = nil
			case 1:
				results[entry.repIndex] = objectValue{msg: matches[0], typeName: task.group.obj.Name}
			default:
				repErrs[entry.repIndex] = append(repErrs[entry.repIndex], errAt(repPath, prefixPath(repPath, fmt.Sprintf("multiple entities returned for key %q", entry.token)), nil))
				results[entry.repIndex] = nil
			}
		}
	}
	var errs []*graphQLError
	for i := range reps {
		errs = append(errs, repErrs[i]...)
	}
	return results, errs, nil
}
