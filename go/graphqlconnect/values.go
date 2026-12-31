package graphqlconnect

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

type protoValue struct {
	fd protoreflect.FieldDescriptor
	v  protoreflect.Value
}

type enumRaw struct {
	number int32
}

type objectValue struct {
	msg      protoreflect.Message
	typeName string
	keys     map[string]any // key values of a value that only holds a key
}

type literalValue struct {
	v any
}

func encodeBuiltinScalar(name string, fd protoreflect.FieldDescriptor, v protoreflect.Value) (any, error) {
	if fd == nil {
		return nil, fmt.Errorf("cannot encode %s without a proto field descriptor", name)
	}
	switch name {
	case "String":
		if fd.Kind() != protoreflect.StringKind {
			return nil, fmt.Errorf("cannot encode proto %s as String", fd.Kind())
		}
		return v.String(), nil
	case "Boolean":
		if fd.Kind() != protoreflect.BoolKind {
			return nil, fmt.Errorf("cannot encode proto %s as Boolean", fd.Kind())
		}
		return v.Bool(), nil
	case "Int":
		switch fd.Kind() {
		case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
			return v.Int(), nil
		case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
			n := v.Uint()
			if n > math.MaxInt32 {
				return nil, fmt.Errorf("value %d overflows GraphQL Int (max %d)", n, math.MaxInt32)
			}
			return int64(n), nil
		default:
			return nil, fmt.Errorf("cannot encode proto %s as Int", fd.Kind())
		}
	case "Float":
		switch fd.Kind() {
		case protoreflect.FloatKind:
			f := v.Float()
			if !floatIsFinite(f) {
				return nil, fmt.Errorf("non-finite float value %v cannot be encoded as GraphQL Float", f)
			}
			return float32(f), nil
		case protoreflect.DoubleKind:
			f := v.Float()
			if !floatIsFinite(f) {
				return nil, fmt.Errorf("non-finite float value %v cannot be encoded as GraphQL Float", f)
			}
			return f, nil
		default:
			return nil, fmt.Errorf("cannot encode proto %s as Float", fd.Kind())
		}
	case "ID":
		switch {
		case fd.Kind() == protoreflect.StringKind:
			return v.String(), nil
		case isSignedIntegerKind(fd.Kind()):
			return strconv.FormatInt(v.Int(), 10), nil
		case isUnsignedIntegerKind(fd.Kind()):
			return strconv.FormatUint(v.Uint(), 10), nil
		default:
			return nil, fmt.Errorf("cannot encode proto %s as ID", fd.Kind())
		}
	default:
		return nil, fmt.Errorf("unknown built-in scalar %q", name)
	}
}

func isSignedIntegerKind(k protoreflect.Kind) bool {
	switch k {
	case protoreflect.Int32Kind, protoreflect.Int64Kind,
		protoreflect.Sint32Kind, protoreflect.Sint64Kind,
		protoreflect.Sfixed32Kind, protoreflect.Sfixed64Kind:
		return true
	default:
		return false
	}
}

func isUnsignedIntegerKind(k protoreflect.Kind) bool {
	switch k {
	case protoreflect.Uint32Kind, protoreflect.Uint64Kind,
		protoreflect.Fixed32Kind, protoreflect.Fixed64Kind:
		return true
	default:
		return false
	}
}

func normalizeInputValue(v any) any {
	switch val := v.(type) {
	case nil, string, bool, json.Number:
		return val
	case int:
		return json.Number(strconv.FormatInt(int64(val), 10))
	case int8:
		return json.Number(strconv.FormatInt(int64(val), 10))
	case int16:
		return json.Number(strconv.FormatInt(int64(val), 10))
	case int32:
		return json.Number(strconv.FormatInt(int64(val), 10))
	case int64:
		return json.Number(strconv.FormatInt(val, 10))
	case uint:
		return json.Number(strconv.FormatUint(uint64(val), 10))
	case uint8:
		return json.Number(strconv.FormatUint(uint64(val), 10))
	case uint16:
		return json.Number(strconv.FormatUint(uint64(val), 10))
	case uint32:
		return json.Number(strconv.FormatUint(uint64(val), 10))
	case uint64:
		return json.Number(strconv.FormatUint(val, 10))
	case float32:
		return json.Number(strconv.FormatFloat(float64(val), 'g', -1, 32))
	case float64:
		return json.Number(strconv.FormatFloat(val, 'g', -1, 64))
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = normalizeInputValue(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			out[k] = normalizeInputValue(item)
		}
		return out
	default:
		return v
	}
}

func inputIntegerString(v any) (string, error) {
	switch val := v.(type) {
	case json.Number:
		return string(val), nil
	case string:
		return val, nil
	case int:
		return strconv.FormatInt(int64(val), 10), nil
	case int8:
		return strconv.FormatInt(int64(val), 10), nil
	case int16:
		return strconv.FormatInt(int64(val), 10), nil
	case int32:
		return strconv.FormatInt(int64(val), 10), nil
	case int64:
		return strconv.FormatInt(val, 10), nil
	case uint:
		return strconv.FormatUint(uint64(val), 10), nil
	case uint8:
		return strconv.FormatUint(uint64(val), 10), nil
	case uint16:
		return strconv.FormatUint(uint64(val), 10), nil
	case uint32:
		return strconv.FormatUint(uint64(val), 10), nil
	case uint64:
		return strconv.FormatUint(val, 10), nil
	case float32:
		f := float64(val)
		if math.Trunc(f) != f {
			return "", fmt.Errorf("expected an integer, got %v", val)
		}
		return strconv.FormatFloat(f, 'f', -1, 64), nil
	case float64:
		if math.Trunc(val) != val {
			return "", fmt.Errorf("expected an integer, got %v", val)
		}
		return strconv.FormatFloat(val, 'f', -1, 64), nil
	default:
		return "", fmt.Errorf("expected an integer, got %T", v)
	}
}

func inputFloat64(v any) (float64, error) {
	switch val := v.(type) {
	case json.Number:
		f, err := strconv.ParseFloat(string(val), 64)
		if err != nil {
			return 0, fmt.Errorf("%q is not a valid number", val)
		}
		return f, nil
	case float64:
		return val, nil
	case float32:
		return float64(val), nil
	case int:
		return float64(val), nil
	case int8:
		return float64(val), nil
	case int16:
		return float64(val), nil
	case int32:
		return float64(val), nil
	case int64:
		return float64(val), nil
	case uint:
		return float64(val), nil
	case uint8:
		return float64(val), nil
	case uint16:
		return float64(val), nil
	case uint32:
		return float64(val), nil
	case uint64:
		return float64(val), nil
	default:
		return 0, fmt.Errorf("expected a number, got %T", v)
	}
}

func graphqlIntValue(v any) (int64, error) {
	var s string
	switch val := v.(type) {
	case string:
		return 0, errors.New("GraphQL Int input must be a number, not a string")
	case json.Number:
		var err error
		s, err = jsonIntegerString(string(val))
		if err != nil {
			return 0, err
		}
	case int:
		s = strconv.FormatInt(int64(val), 10)
	case int8:
		s = strconv.FormatInt(int64(val), 10)
	case int16:
		s = strconv.FormatInt(int64(val), 10)
	case int32:
		s = strconv.FormatInt(int64(val), 10)
	case int64:
		s = strconv.FormatInt(val, 10)
	case uint:
		s = strconv.FormatUint(uint64(val), 10)
	case uint8:
		s = strconv.FormatUint(uint64(val), 10)
	case uint16:
		s = strconv.FormatUint(uint64(val), 10)
	case uint32:
		s = strconv.FormatUint(uint64(val), 10)
	case uint64:
		s = strconv.FormatUint(val, 10)
	case float32:
		var err error
		s, err = jsonIntegerString(strconv.FormatFloat(float64(val), 'g', -1, 32))
		if err != nil {
			return 0, err
		}
	case float64:
		var err error
		s, err = jsonIntegerString(strconv.FormatFloat(val, 'g', -1, 64))
		if err != nil {
			return 0, err
		}
	default:
		return 0, fmt.Errorf("expected an integer, got %T", v)
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a valid integer", s)
	}
	if n < math.MinInt32 || n > math.MaxInt32 {
		return 0, fmt.Errorf("integer %d is outside the GraphQL Int range", n)
	}
	return n, nil
}

func valueOfIntKind(k protoreflect.Kind, n int64) (protoreflect.Value, error) {
	switch k {
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		if n < math.MinInt32 || n > math.MaxInt32 {
			return protoreflect.Value{}, fmt.Errorf("integer %d is out of range for %s", n, k)
		}
		return protoreflect.ValueOfInt32(int32(n)), nil
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return protoreflect.ValueOfInt64(n), nil
	default:
		return protoreflect.Value{}, fmt.Errorf("unsupported integer proto kind %s", k)
	}
}

func valueOfUintKind(k protoreflect.Kind, n uint64) (protoreflect.Value, error) {
	switch k {
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		if n > math.MaxUint32 {
			return protoreflect.Value{}, fmt.Errorf("integer %d is out of range for %s", n, k)
		}
		return protoreflect.ValueOfUint32(uint32(n)), nil
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return protoreflect.ValueOfUint64(n), nil
	default:
		return protoreflect.Value{}, fmt.Errorf("unsupported unsigned proto kind %s", k)
	}
}

func decodeBuiltinScalar(name string, baseFD protoreflect.FieldDescriptor, v any) (protoreflect.Value, error) {
	if baseFD == nil {
		return protoreflect.Value{}, fmt.Errorf("cannot decode %s without a proto field descriptor", name)
	}
	k := baseFD.Kind()
	switch name {
	case "String":
		s, ok := v.(string)
		if !ok || k != protoreflect.StringKind {
			return protoreflect.Value{}, fmt.Errorf("expected a string for String")
		}
		return protoreflect.ValueOfString(s), nil
	case "Boolean":
		b, ok := v.(bool)
		if !ok || k != protoreflect.BoolKind {
			return protoreflect.Value{}, fmt.Errorf("expected a boolean for Boolean")
		}
		return protoreflect.ValueOfBool(b), nil
	case "Int":
		n, err := graphqlIntValue(v)
		if err != nil {
			return protoreflect.Value{}, err
		}
		switch k {
		case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
			return valueOfIntKind(k, n)
		case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
			if n < 0 {
				return protoreflect.Value{}, fmt.Errorf("negative value %d cannot be stored in unsigned proto type %s", n, k)
			}
			return valueOfUintKind(k, uint64(n))
		default:
			return protoreflect.Value{}, fmt.Errorf("proto type %s is not compatible with GraphQL Int", k)
		}
	case "Float":
		f, err := inputFloat64(v)
		if err != nil {
			return protoreflect.Value{}, err
		}
		if !floatIsFinite(f) {
			return protoreflect.Value{}, fmt.Errorf("non-finite value %v cannot be stored in GraphQL Float", f)
		}
		switch k {
		case protoreflect.FloatKind:
			if f > math.MaxFloat32 || f < -math.MaxFloat32 {
				return protoreflect.Value{}, fmt.Errorf("value %v overflows 32-bit float", f)
			}
			return protoreflect.ValueOfFloat32(float32(f)), nil
		case protoreflect.DoubleKind:
			return protoreflect.ValueOfFloat64(f), nil
		default:
			return protoreflect.Value{}, fmt.Errorf("proto type %s is not compatible with GraphQL Float", k)
		}
	case "ID":
		return decodeIDValue(baseFD, v)
	default:
		return protoreflect.Value{}, fmt.Errorf("unknown built-in scalar %q", name)
	}
}

func decodeIDValue(fd protoreflect.FieldDescriptor, v any) (protoreflect.Value, error) {
	k := fd.Kind()
	if k == protoreflect.StringKind {
		if s, ok := v.(string); ok {
			return protoreflect.ValueOfString(s), nil
		}
		s, err := idIntegerString(v)
		if err != nil {
			return protoreflect.Value{}, fmt.Errorf("ID must be a string or an integer: %w", err)
		}
		return protoreflect.ValueOfString(s), nil
	}
	s, err := idIntegerString(v)
	if err != nil {
		return protoreflect.Value{}, err
	}
	if isSignedIntegerKind(k) {
		bits := 64
		if k == protoreflect.Int32Kind || k == protoreflect.Sint32Kind || k == protoreflect.Sfixed32Kind {
			bits = 32
		}
		n, err := strconv.ParseInt(s, 10, bits)
		if err != nil {
			return protoreflect.Value{}, fmt.Errorf("ID %q cannot be parsed as a decimal %d-bit signed integer", s, bits)
		}
		return valueOfIntKind(k, n)
	}
	if isUnsignedIntegerKind(k) {
		bits := 64
		if k == protoreflect.Uint32Kind || k == protoreflect.Fixed32Kind {
			bits = 32
		}
		n, err := strconv.ParseUint(s, 10, bits)
		if err != nil {
			return protoreflect.Value{}, fmt.Errorf("ID %q cannot be parsed as a decimal %d-bit unsigned integer", s, bits)
		}
		return valueOfUintKind(k, n)
	}
	return protoreflect.Value{}, fmt.Errorf("proto type %s is not compatible with GraphQL ID", k)
}

func idIntegerString(v any) (string, error) {
	switch val := v.(type) {
	case string:
		return val, nil
	case json.Number:
		return jsonIntegerString(string(val))
	default:
		s, err := inputIntegerString(v)
		if err != nil {
			return "", fmt.Errorf("ID must be a string or an integer: %w", err)
		}
		if _, err := jsonIntegerString(s); err != nil {
			return "", fmt.Errorf("ID must be an integer: %w", err)
		}
		return s, nil
	}
}

func validateDecodedValue(fd protoreflect.FieldDescriptor, val protoreflect.Value) error {
	if fd == nil {
		return errors.New("target field descriptor is missing")
	}
	if !val.IsValid() {
		return errors.New("returned protoreflect.Value is empty")
	}
	iface := val.Interface()
	switch fd.Kind() {
	case protoreflect.BoolKind:
		if _, ok := iface.(bool); !ok {
			return fmt.Errorf("expected bool for %s, got %T", fd.Kind(), iface)
		}
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		if _, ok := iface.(int32); !ok {
			return fmt.Errorf("expected int32 for %s, got %T", fd.Kind(), iface)
		}
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		if _, ok := iface.(int64); !ok {
			return fmt.Errorf("expected int64 for %s, got %T", fd.Kind(), iface)
		}
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		if _, ok := iface.(uint32); !ok {
			return fmt.Errorf("expected uint32 for %s, got %T", fd.Kind(), iface)
		}
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		if _, ok := iface.(uint64); !ok {
			return fmt.Errorf("expected uint64 for %s, got %T", fd.Kind(), iface)
		}
	case protoreflect.FloatKind:
		if _, ok := iface.(float32); !ok {
			return fmt.Errorf("expected float32 for %s, got %T", fd.Kind(), iface)
		}
	case protoreflect.DoubleKind:
		if _, ok := iface.(float64); !ok {
			return fmt.Errorf("expected float64 for %s, got %T", fd.Kind(), iface)
		}
	case protoreflect.StringKind:
		if _, ok := iface.(string); !ok {
			return fmt.Errorf("expected string for %s, got %T", fd.Kind(), iface)
		}
	case protoreflect.BytesKind:
		if _, ok := iface.([]byte); !ok {
			return fmt.Errorf("expected bytes for %s, got %T", fd.Kind(), iface)
		}
	case protoreflect.EnumKind:
		if _, ok := iface.(protoreflect.EnumNumber); !ok {
			return fmt.Errorf("expected enum for %s, got %T", fd.Kind(), iface)
		}
	case protoreflect.MessageKind, protoreflect.GroupKind:
		msg, ok := iface.(protoreflect.Message)
		if !ok || msg == nil {
			return fmt.Errorf("expected message for %s, got %T", fd.Kind(), iface)
		}
		if msg.Descriptor() != fd.Message() {
			return fmt.Errorf("message descriptor %s does not match field message %s", msg.Descriptor().FullName(), fd.Message().FullName())
		}
	default:
		return fmt.Errorf("unsupported target proto kind %s", fd.Kind())
	}
	return nil
}

func (sp *scalarInputPlan) wrap(val protoreflect.Value) (protoreflect.Value, error) {
	if !sp.hasWrapper {
		return val, nil
	}
	if sp.wrapperInnerFD == nil {
		return protoreflect.Value{}, errors.New("wrapper message has no value field")
	}
	msg := dynamicpb.NewMessage(sp.wrapperMD)
	msg.Set(sp.wrapperInnerFD, val)
	return protoreflect.ValueOfMessage(msg), nil
}

func (cp *inputConversionPlan) convertNonList(v any) (protoreflect.Value, error) {
	if v == nil {
		return protoreflect.Value{}, errors.New("null is not a valid non-null input value")
	}
	switch cp.kind {
	case ir.KindScalar:
		sp := cp.scalar
		if sp == nil {
			return protoreflect.Value{}, fmt.Errorf("no codec is registered for scalar %q", cp.name)
		}
		if sp.builtin {
			val, err := decodeBuiltinScalar(sp.builtinName, sp.builtinBaseFD, v)
			if err != nil {
				return protoreflect.Value{}, err
			}
			return sp.wrap(val)
		}
		if sp.codec == nil {
			return protoreflect.Value{}, fmt.Errorf("no codec is registered for scalar %q", cp.name)
		}
		if sp.codecFD == nil {
			return protoreflect.Value{}, fmt.Errorf("wrapper message for scalar %q has no value field", cp.name)
		}
		val, err := sp.codec.Decode(sp.codecFD, normalizeInputValue(v))
		if err != nil {
			return protoreflect.Value{}, err
		}
		if err := validateDecodedValue(sp.codecFD, val); err != nil {
			return protoreflect.Value{}, fmt.Errorf("codec for scalar %q returned an invalid value: %w", cp.name, err)
		}
		return sp.wrap(val)
	case ir.KindEnum:
		s, ok := v.(string)
		if !ok {
			return protoreflect.Value{}, fmt.Errorf("expected an enum name string, got %T", v)
		}
		if cp.enum == nil {
			return protoreflect.Value{}, fmt.Errorf("enum type %q is not defined", cp.name)
		}
		if n, ok := cp.enum.numbers[s]; ok {
			return protoreflect.ValueOfEnum(protoreflect.EnumNumber(n)), nil
		}
		return protoreflect.Value{}, fmt.Errorf("%q is not a valid value for enum %s", s, cp.name)
	case ir.KindInput:
		m, ok := v.(map[string]any)
		if !ok {
			return protoreflect.Value{}, fmt.Errorf("expected an input object, got %T", v)
		}
		if cp.input == nil {
			return protoreflect.Value{}, fmt.Errorf("input type %q is not defined", cp.name)
		}
		if !cp.fdIsMessage {
			return protoreflect.Value{}, fmt.Errorf("proto type %s is not a message for input %s", cp.fdKind, cp.name)
		}
		md := cp.targetMessage
		if md == nil {
			md = cp.input.message
		}
		msg := dynamicpb.NewMessage(md)
		if err := cp.input.fillMessage(msg, m); err != nil {
			return protoreflect.Value{}, err
		}
		return protoreflect.ValueOfMessage(msg), nil
	default:
		return protoreflect.Value{}, fmt.Errorf("type kind %s cannot be used as an input value", cp.kind)
	}
}

func (cp *inputConversionPlan) setInputField(msg protoreflect.Message, v any) error {
	if v == nil {
		return nil
	}
	if cp.tr.List {
		items, ok := v.([]any)
		if !ok {
			items = []any{v}
		}
		list := msg.Mutable(cp.fd).List()
		for i, item := range items {
			if item == nil {
				return fmt.Errorf("list element %d is null", i)
			}
			val, err := cp.convertNonList(item)
			if err != nil {
				return fmt.Errorf("[%d]: %w", i, err)
			}
			list.Append(val)
		}
		return nil
	}
	val, err := cp.convertNonList(v)
	if err != nil {
		return err
	}
	msg.Set(cp.fd, val)
	return nil
}

func (ip *inputPlan) fillMessage(msg protoreflect.Message, values map[string]any) error {
	if ip.oneOf {
		return ip.fillOneOf(msg, values)
	}
	for _, f := range ip.fieldList {
		if f.oneof != "" {
			v, ok := values[f.name]
			if !ok || v == nil {
				if !f.tr.Nullable {
					return fmt.Errorf("input field %q: non-null field is missing or null", f.name)
				}
				continue
			}
			child := f.oneofInput
			if child == nil || !child.oneOf {
				return fmt.Errorf("input field %q: input type %q is not a OneOf Input Object", f.name, f.tr.Name)
			}
			m, ok := v.(map[string]any)
			if !ok {
				return fmt.Errorf("input field %q: expected an input object, got %T", f.name, v)
			}
			if err := child.fillOneOf(msg, m); err != nil {
				return fmt.Errorf("input field %q: %w", f.name, err)
			}
			continue
		}
		if f.number == 0 {
			continue
		}
		v, ok := values[f.name]
		if !ok || v == nil {
			if !f.tr.Nullable {
				return fmt.Errorf("input field %q: non-null field is missing or null", f.name)
			}
			continue
		}
		if f.fd == nil || f.conv == nil {
			return fmt.Errorf("input field %q: proto field number %d is not found on %s", f.name, f.number, ip.messageName)
		}
		if err := f.conv.setInputField(msg, v); err != nil {
			return fmt.Errorf("input field %q: %w", f.name, err)
		}
	}
	return nil
}

func (ip *inputPlan) fillOneOf(msg protoreflect.Message, values map[string]any) error {
	if len(values) != 1 {
		return fmt.Errorf("oneof input %q must specify exactly one field, got %d", ip.name, len(values))
	}
	var name string
	var val any
	for k, v := range values {
		name, val = k, v
	}
	if val == nil {
		return fmt.Errorf("oneof input %q field %q must not be null", ip.name, name)
	}
	field := ip.fieldsByName[name]
	if field == nil {
		return fmt.Errorf("oneof input %q has no field %q", ip.name, name)
	}
	if field.fd == nil || field.conv == nil {
		return fmt.Errorf("oneof input %q field %q: proto field number %d is not found on %s", ip.name, name, field.number, ip.messageName)
	}
	if err := field.conv.setInputField(msg, val); err != nil {
		return fmt.Errorf("oneof input %q field %q: %w", ip.name, name, err)
	}
	return nil
}

// argInput is a resolved GraphQL argument value. present is false when the
// argument was omitted (and had no default); value may be nil for an explicit
// null.
type argInput struct {
	present bool
	value   any
}

func (rp *rpcCallPlan) buildRequest(args map[string]argInput) (*dynamicpb.Message, error) {
	reqDesc := rp.requestDesc
	req := dynamicpb.NewMessage(reqDesc)
	if rp.inputArgMode {
		inputArg := rp.inputArg
		if inputArg == nil {
			return nil, errors.New("argument \"input\" is missing from the IR field")
		}
		arg := args["input"]
		if !arg.present || arg.value == nil {
			if inputArg.tr.Nullable {
				return req, nil
			}
			return nil, errors.New("argument \"input\": non-null argument is missing or null")
		}
		in := inputArg.input
		if in == nil {
			return nil, fmt.Errorf("argument \"input\": input type %q is not defined", inputArg.tr.Name)
		}
		m, ok := arg.value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("argument \"input\": expected an input object, got %T", arg.value)
		}
		if err := in.fillMessage(req, m); err != nil {
			return nil, err
		}
		return req, nil
	}
	for _, a := range rp.args {
		arg := args[a.name]
		if !arg.present || arg.value == nil {
			if !a.tr.Nullable {
				return nil, fmt.Errorf("argument %q: non-null argument is missing or null", a.name)
			}
			continue
		}
		if a.oneof != "" {
			child := a.oneofInput
			if child == nil || !child.oneOf {
				return nil, fmt.Errorf("argument %q: input type %q is not a OneOf Input Object", a.name, a.tr.Name)
			}
			m, ok := arg.value.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("argument %q: expected an input object, got %T", a.name, arg.value)
			}
			if err := child.fillOneOf(req, m); err != nil {
				return nil, fmt.Errorf("argument %q: %w", a.name, err)
			}
			continue
		}
		if a.requestField == 0 {
			return nil, fmt.Errorf("argument %q: request field number 0 is not valid for an argument that does not select a oneof member", a.name)
		}
		fd := a.requestFD
		if fd == nil {
			fd = reqDesc.Fields().ByNumber(protoreflect.FieldNumber(a.requestField))
			if fd == nil {
				return nil, fmt.Errorf("argument %q: proto field number %d is not found on %s", a.name, a.requestField, reqDesc.FullName())
			}
		}
		if a.conversion == nil {
			return nil, fmt.Errorf("argument %q: proto field number %d is not found on %s", a.name, a.requestField, reqDesc.FullName())
		}
		if err := a.conversion.setInputField(req, arg.value); err != nil {
			return nil, fmt.Errorf("argument %q: %w", a.name, err)
		}
	}
	return req, nil
}

func makeProtoValue(fd protoreflect.FieldDescriptor, v protoreflect.Value) protoValue {
	if (fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind) && isWrapperMessage(fd.Message()) {
		innerFD := fd.Message().Fields().ByName("value")
		return protoValue{fd: innerFD, v: v.Message().Get(innerFD)}
	}
	return protoValue{fd: fd, v: v}
}

func (c *compiled) encodeScalar(tr ir.TypeRef, pv protoValue) (any, error) {
	if isBuiltinScalar(tr.Name) {
		return encodeBuiltinScalar(tr.Name, pv.fd, pv.v)
	}
	codec := c.scalars[tr.Name]
	if codec == nil {
		return nil, fmt.Errorf("no codec is registered for scalar %q", tr.Name)
	}
	out, err := codec.Encode(pv.fd, pv.v)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("codec for scalar %q returned a value that cannot be encoded as JSON: %w", tr.Name, err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var canonical any
	if err := dec.Decode(&canonical); err != nil {
		return nil, fmt.Errorf("codec for scalar %q returned an invalid JSON value: %w", tr.Name, err)
	}
	return canonical, nil
}

func wrapWrapperValue(fd protoreflect.FieldDescriptor, inner protoreflect.Value) (protoreflect.Value, error) {
	if fd == nil || (fd.Kind() != protoreflect.MessageKind && fd.Kind() != protoreflect.GroupKind) || !isWrapperMessage(fd.Message()) {
		return inner, nil
	}
	md := fd.Message()
	innerFD := md.Fields().ByName("value")
	if innerFD == nil {
		return protoreflect.Value{}, errors.New("wrapper message has no value field")
	}
	msg := dynamicpb.NewMessage(md)
	msg.Set(innerFD, inner)
	return protoreflect.ValueOfMessage(msg), nil
}

func (c *compiled) convertNonListInput(tr ir.TypeRef, fd protoreflect.FieldDescriptor, v any) (protoreflect.Value, error) {
	if v == nil {
		return protoreflect.Value{}, errors.New("null is not a valid non-null input value")
	}
	switch tr.Kind {
	case ir.KindScalar:
		if isBuiltinScalar(tr.Name) {
			baseFD := scalarTargetField(fd)
			val, err := decodeBuiltinScalar(tr.Name, baseFD, v)
			if err != nil {
				return protoreflect.Value{}, err
			}
			return wrapWrapperValue(fd, val)
		}
		codec := c.scalars[tr.Name]
		if codec == nil {
			return protoreflect.Value{}, fmt.Errorf("no codec is registered for scalar %q", tr.Name)
		}
		codecFD := fd
		if (fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind) && isWrapperMessage(fd.Message()) {
			codecFD = fd.Message().Fields().ByName("value")
		}
		if codecFD == nil {
			return protoreflect.Value{}, fmt.Errorf("wrapper message for scalar %q has no value field", tr.Name)
		}
		val, err := codec.Decode(codecFD, normalizeInputValue(v))
		if err != nil {
			return protoreflect.Value{}, err
		}
		if err := validateDecodedValue(codecFD, val); err != nil {
			return protoreflect.Value{}, fmt.Errorf("codec for scalar %q returned an invalid value: %w", tr.Name, err)
		}
		return wrapWrapperValue(fd, val)
	case ir.KindEnum:
		s, ok := v.(string)
		if !ok {
			return protoreflect.Value{}, fmt.Errorf("expected an enum name string, got %T", v)
		}
		e := c.enums[tr.Name]
		if e == nil {
			return protoreflect.Value{}, fmt.Errorf("enum type %q is not defined", tr.Name)
		}
		for _, ev := range e.Values {
			if ev.Name == s {
				return protoreflect.ValueOfEnum(protoreflect.EnumNumber(ev.Number)), nil
			}
		}
		return protoreflect.Value{}, fmt.Errorf("%q is not a valid value for enum %s", s, tr.Name)
	case ir.KindInput:
		m, ok := v.(map[string]any)
		if !ok {
			return protoreflect.Value{}, fmt.Errorf("expected an input object, got %T", v)
		}
		in := c.inputs[tr.Name]
		if in == nil {
			return protoreflect.Value{}, fmt.Errorf("input type %q is not defined", tr.Name)
		}
		if fd.Kind() != protoreflect.MessageKind && fd.Kind() != protoreflect.GroupKind {
			return protoreflect.Value{}, fmt.Errorf("proto type %s is not a message for input %s", fd.Kind(), tr.Name)
		}
		msg := dynamicpb.NewMessage(fd.Message())
		if err := c.fillInputMessage(msg, in, m); err != nil {
			return protoreflect.Value{}, err
		}
		return protoreflect.ValueOfMessage(msg), nil
	default:
		return protoreflect.Value{}, fmt.Errorf("type kind %s cannot be used as an input value", tr.Kind)
	}
}

func (c *compiled) setInputField(msg protoreflect.Message, fd protoreflect.FieldDescriptor, tr ir.TypeRef, v any) error {
	if v == nil {
		return nil
	}
	if tr.List {
		items, ok := v.([]any)
		if !ok {
			items = []any{v}
		}
		list := msg.Mutable(fd).List()
		elemType := tr
		elemType.List = false
		elemType.Nullable = false
		for i, item := range items {
			if item == nil {
				return fmt.Errorf("list element %d is null", i)
			}
			val, err := c.convertNonListInput(elemType, fd, item)
			if err != nil {
				return fmt.Errorf("[%d]: %w", i, err)
			}
			list.Append(val)
		}
		return nil
	}
	val, err := c.convertNonListInput(tr, fd, v)
	if err != nil {
		return err
	}
	msg.Set(fd, val)
	return nil
}

func (c *compiled) fillInputMessage(msg protoreflect.Message, in *ir.Input, values map[string]any) error {
	if in.OneOf {
		return c.fillOneOfMessage(msg, in, values)
	}
	for _, f := range in.Fields {
		if f.Oneof != "" {
			v, ok := values[f.Name]
			if !ok || v == nil {
				if !f.Type.Nullable {
					return fmt.Errorf("input field %q: non-null field is missing or null", f.Name)
				}
				continue
			}
			child := c.inputs[f.Type.Name]
			if child == nil || !child.OneOf {
				return fmt.Errorf("input field %q: input type %q is not a OneOf Input Object", f.Name, f.Type.Name)
			}
			m, ok := v.(map[string]any)
			if !ok {
				return fmt.Errorf("input field %q: expected an input object, got %T", f.Name, v)
			}
			if err := c.fillOneOfMessage(msg, child, m); err != nil {
				return fmt.Errorf("input field %q: %w", f.Name, err)
			}
			continue
		}
		if f.Number == 0 {
			continue
		}
		v, ok := values[f.Name]
		if !ok || v == nil {
			if !f.Type.Nullable {
				return fmt.Errorf("input field %q: non-null field is missing or null", f.Name)
			}
			continue
		}
		fd := msg.Descriptor().Fields().ByNumber(protoreflect.FieldNumber(f.Number))
		if fd == nil {
			return fmt.Errorf("input field %q: proto field number %d is not found on %s", f.Name, f.Number, msg.Descriptor().FullName())
		}
		if err := c.setInputField(msg, fd, f.Type, v); err != nil {
			return fmt.Errorf("input field %q: %w", f.Name, err)
		}
	}
	return nil
}

func (c *compiled) fillOneOfMessage(msg protoreflect.Message, in *ir.Input, values map[string]any) error {
	if len(values) != 1 {
		return fmt.Errorf("oneof input %q must specify exactly one field, got %d", in.Name, len(values))
	}
	var name string
	var val any
	for k, v := range values {
		name, val = k, v
	}
	if val == nil {
		return fmt.Errorf("oneof input %q field %q must not be null", in.Name, name)
	}
	var field *ir.InputField
	for _, f := range in.Fields {
		if f.Name == name {
			field = f
			break
		}
	}
	if field == nil {
		return fmt.Errorf("oneof input %q has no field %q", in.Name, name)
	}
	fd := msg.Descriptor().Fields().ByNumber(protoreflect.FieldNumber(field.Number))
	if fd == nil {
		return fmt.Errorf("oneof input %q field %q: proto field number %d is not found on %s", in.Name, name, field.Number, msg.Descriptor().FullName())
	}
	if err := c.setInputField(msg, fd, field.Type, val); err != nil {
		return fmt.Errorf("oneof input %q field %q: %w", in.Name, name, err)
	}
	return nil
}

// argInput is a resolved GraphQL argument value. present is false when the
// argument was omitted (and had no default); value may be nil for an explicit
// null.
