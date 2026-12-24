package graphqlconnect

import (
	"encoding/json"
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
			tr := parentField.Type
			if tr.Kind == ir.KindScalar || tr.Kind == ir.KindEnum {
				val, err := ex.c.protoFieldToInput(parent.msg, pfd, tr)
				if err != nil {
					return fmt.Errorf("binding %q: %w", parentField.Name, err)
				}
				if val == nil {
					continue
				}
				if err := ex.c.setInputField(reqMsg, reqFD, tr, val); err != nil {
					return fmt.Errorf("binding %q: %w", parentField.Name, err)
				}
			} else if err := copyProtoFieldValue(reqMsg, reqFD, parent.msg, pfd); err != nil {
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

func (ex *executor) parentKeyGraphQLValue(parent objectValue, objDef *ir.Object, fieldName string) (ir.TypeRef, any, bool, error) {
	fieldIR := objectFieldIR(objDef, fieldName)
	if fieldIR == nil {
		return ir.TypeRef{}, nil, false, fmt.Errorf("parent field %q is not defined on object type %q", fieldName, objDef.Name)
	}
	tr := fieldIR.Type
	if fieldIR.Source.Key != nil {
		if parent.keys == nil {
			return tr, nil, false, fmt.Errorf("object %s holds no key value", parent.typeName)
		}
		val, ok := parent.keys[fieldName]
		if !ok || val == nil {
			return tr, nil, false, nil
		}
		return tr, val, true, nil
	}
	if fieldIR.Source.ProtoField == nil {
		return tr, nil, false, fmt.Errorf("parent field %q is not backed by a proto field or key", fieldName)
	}
	if parent.msg == nil {
		return tr, nil, false, fmt.Errorf("object %s has no proto message", parent.typeName)
	}
	fd := parent.msg.Descriptor().Fields().ByNumber(protoreflect.FieldNumber(fieldIR.Source.ProtoField.Number))
	if fd == nil {
		return tr, nil, false, fmt.Errorf("proto field number %d is not found on %s", fieldIR.Source.ProtoField.Number, parent.msg.Descriptor().FullName())
	}
	if fd.IsList() || fd.IsMap() {
		return tr, nil, false, fmt.Errorf("parent key field %q must not be repeated", fieldName)
	}
	if fd.HasPresence() && !parent.msg.Has(fd) {
		return tr, nil, false, nil
	}
	if tr.Kind != ir.KindScalar {
		return tr, nil, false, fmt.Errorf("parent key field %q must have a scalar type", fieldName)
	}
	out, err := ex.c.encodeScalar(tr, protoValue{fd: fd, v: parent.msg.Get(fd)})
	if err != nil {
		return tr, nil, false, err
	}
	if out == nil {
		return tr, nil, false, nil
	}
	return tr, out, true, nil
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
		keyType, keyVal, present, err := ex.parentKeyGraphQLValue(p.obj, objDef, keyBinding.ParentField)
		if err != nil {
			keys[i].err = &fieldError{message: prefixPath(paths[i], err.Error())}
			continue
		}
		if !present {
			continue
		}
		if keyType.List {
			keys[i].err = &fieldError{message: prefixPath(paths[i], fmt.Sprintf("parent key field %q must not be repeated", keyBinding.ParentField))}
			continue
		}
		tr := keyType
		tr.List = false
		pv, err := ex.c.convertNonListInput(tr, keyFD, normalizeInputValue(keyVal))
		if err != nil {
			keys[i].err = &fieldError{message: prefixPath(paths[i], fmt.Sprintf("key conversion failed: %v", err))}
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
	for _, chunk := range chunkKeys(uniqueTokens, b.MaxBatchSize) {
		chunkSet := map[string]bool{}
		for _, tok := range chunk {
			chunkSet[tok] = true
		}
		req := proto.Clone(baseReq)
		list := req.ProtoReflect().Mutable(keyFD).List()
		for _, tok := range chunk {
			list.Append(uniqueVals[tok])
		}
		resp, ferr := ex.callProcedure(rpc.Procedure, req)
		if ferr != nil {
			for i := range keys {
				if keys[i].err == nil && keys[i].hasKey && chunkSet[keys[i].token] {
					keys[i].err = ferr
				}
			}
			continue
		}
		byToken, err := batchResponseByKey(resp, b.EntityField, b.EntityKey)
		if err != nil {
			for i := range keys {
				if keys[i].err == nil && keys[i].hasKey && chunkSet[keys[i].token] {
					keys[i].err = &fieldError{message: prefixPath(paths[i], err.Error())}
				}
			}
			continue
		}
		for i := range keys {
			if keys[i].err != nil || !keys[i].hasKey || !chunkSet[keys[i].token] {
				continue
			}
			matches := byToken[keys[i].token]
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
		for _, chunk := range chunkKeys(uniqueTokens, resolver.Batch.MaxBatchSize) {
			chunkSet := map[string]bool{}
			for _, tok := range chunk {
				chunkSet[tok] = true
			}
			req := dynamicpb.NewMessage(method.Input())
			list := req.Mutable(reqKeyFD).List()
			for _, tok := range chunk {
				list.Append(uniqueVals[tok])
			}
			resp, ferr := ex.callProcedure(resolver.Procedure, req)
			if ferr != nil {
				for _, occ := range occs {
					if chunkSet[occ.token] && states[occ.parent].err == nil {
						states[occ.parent].err = ferr
					}
				}
				continue
			}
			byToken, err := batchResponseByKey(resp, resolver.Batch.EntityField, resolver.Batch.EntityKey)
			if err != nil {
				for _, occ := range occs {
					if chunkSet[occ.token] && states[occ.parent].err == nil {
						states[occ.parent].err = &fieldError{message: prefixPath(paths[occ.parent], err.Error())}
					}
				}
				continue
			}
			for _, occ := range occs {
				if !chunkSet[occ.token] || states[occ.parent].err != nil {
					continue
				}
				matches := byToken[occ.token]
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

func (ex *executor) resolveEntities(astField *ast.Field, path []any) (any, *fieldError) {
	astArg := astField.Arguments.ForName("representations")
	if astArg == nil {
		return nil, &fieldError{message: prefixPath(path, "argument \"representations\" is required")}
	}
	val, present, err := ex.evalValue(astArg.Value)
	if err != nil {
		return nil, &fieldError{message: prefixPath(path, "argument error: "+err.Error())}
	}
	if !present || val == nil {
		return nil, &fieldError{message: prefixPath(path, "argument \"representations\": non-null argument is missing or null")}
	}
	reps, ok := val.([]any)
	if !ok {
		if m, isMap := val.(map[string]any); isMap {
			reps = []any{m}
		} else {
			return nil, &fieldError{message: prefixPath(path, "argument \"representations\": expected a list")}
		}
	}
	results := make([]any, len(reps))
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
			ex.addError(repPath, prefixPath(repPath, "representation must be an object"), nil)
			continue
		}
		rawTypeName, ok := m["__typename"]
		if !ok {
			ex.addError(repPath, prefixPath(repPath, "representation is missing __typename"), nil)
			continue
		}
		typeName, ok := rawTypeName.(string)
		if !ok {
			ex.addError(repPath, prefixPath(repPath, "__typename must be a string"), nil)
			continue
		}
		obj := ex.c.entityByName[typeName]
		if obj == nil {
			ex.addError(repPath, prefixPath(repPath, fmt.Sprintf("type %q is not an entity of this subgraph", typeName)), nil)
			continue
		}
		if len(obj.Key) != 1 {
			ex.addError(repPath, prefixPath(repPath, fmt.Sprintf("entity %q has an invalid key declaration", typeName)), nil)
			continue
		}
		keyName := obj.Key[0]
		rawKey, ok := m[keyName]
		if !ok || rawKey == nil {
			ex.addError(repPath, prefixPath(repPath, fmt.Sprintf("representation of %s is missing key field %q", typeName, keyName)), nil)
			continue
		}
		keyField := objectFieldIR(obj, keyName)
		if keyField == nil {
			ex.addError(repPath, prefixPath(repPath, fmt.Sprintf("entity %q has no key field %q", typeName, keyName)), nil)
			continue
		}
		if obj.EntityResolver == nil {
			if !isGraphQLKeyValue(rawKey) {
				ex.addError(repPath, prefixPath(repPath, fmt.Sprintf("key field %q of %s must be a string or number", keyName, typeName)), nil)
				continue
			}
			results[i] = objectValue{typeName: typeName, keys: map[string]any{keyName: rawKey}}
			continue
		}
		group := groupByName[typeName]
		if group == nil {
			method := ex.c.methods[obj.EntityResolver.Procedure]
			if method == nil {
				ex.addError(repPath, prefixPath(repPath, fmt.Sprintf("procedure %q is not registered on the Connect server", obj.EntityResolver.Procedure)), nil)
				continue
			}
			reqKeyFD := method.Input().Fields().ByNumber(protoreflect.FieldNumber(obj.EntityResolver.Batch.KeyField))
			if reqKeyFD == nil || !reqKeyFD.IsList() || reqKeyFD.IsMap() {
				ex.addError(repPath, prefixPath(repPath, fmt.Sprintf("batch key field number %d is not valid on request message %s", obj.EntityResolver.Batch.KeyField, method.Input().FullName())), nil)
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
			ex.addError(repPath, prefixPath(repPath, fmt.Sprintf("key field %q: %v", keyName, err)), nil)
			continue
		}
		token, err := protoKeyToken(group.reqKeyFD, pv)
		if err != nil {
			ex.addError(repPath, prefixPath(repPath, fmt.Sprintf("key field %q: %v", keyName, err)), nil)
			continue
		}
		group.entries = append(group.entries, entityEntry{repIndex: i, token: token})
		if _, seen := group.uniqueVals[token]; !seen {
			group.uniqueVals[token] = pv
			group.uniqueOrder = append(group.uniqueOrder, token)
		}
	}
	for _, group := range groups {
		for _, chunk := range chunkKeys(group.uniqueOrder, group.resolver.Batch.MaxBatchSize) {
			chunkSet := map[string]bool{}
			for _, tok := range chunk {
				chunkSet[tok] = true
			}
			req := dynamicpb.NewMessage(group.method.Input())
			list := req.Mutable(group.reqKeyFD).List()
			for _, tok := range chunk {
				list.Append(group.uniqueVals[tok])
			}
			resp, ferr := ex.callProcedure(group.resolver.Procedure, req)
			if ferr != nil {
				for _, entry := range group.entries {
					if !chunkSet[entry.token] {
						continue
					}
					repPath := appendPath(path, entry.repIndex)
					ex.addError(repPath, ferr.message, ferr.extensions)
				}
				continue
			}
			byToken, err := batchResponseByKey(resp, group.resolver.Batch.EntityField, group.resolver.Batch.EntityKey)
			if err != nil {
				for _, entry := range group.entries {
					if !chunkSet[entry.token] {
						continue
					}
					repPath := appendPath(path, entry.repIndex)
					ex.addError(repPath, prefixPath(repPath, err.Error()), nil)
				}
				continue
			}
			for _, entry := range group.entries {
				if !chunkSet[entry.token] {
					continue
				}
				repPath := appendPath(path, entry.repIndex)
				matches := byToken[entry.token]
				switch len(matches) {
				case 0:
					results[entry.repIndex] = nil
				case 1:
					results[entry.repIndex] = objectValue{msg: matches[0], typeName: group.obj.Name}
				default:
					ex.addError(repPath, prefixPath(repPath, fmt.Sprintf("multiple entities returned for key %q", entry.token)), nil)
					results[entry.repIndex] = nil
				}
			}
		}
	}
	return results, nil
}

func isGraphQLKeyValue(v any) bool {
	switch v.(type) {
	case string, json.Number,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		float32, float64:
		return true
	default:
		return false
	}
}
