package graphqlconnect

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

// Int64String converts 64-bit integer fields to and from decimal strings.
//
// Integer literals beyond the int64 range are rejected by the GraphQL parser,
// so pass large values as strings or variables instead.
var Int64String ScalarCodec = int64StringCodec{}

// ByteBase64 converts bytes fields to and from standard padded base64 strings.
var ByteBase64 ScalarCodec = byteBase64Codec{}

// DateTimeISO8601 converts google.protobuf.Timestamp fields to and from
// RFC 3339 strings. Inputs must be RFC 3339 with an offset; fractional seconds
// with more than nine digits are rejected.
var DateTimeISO8601 ScalarCodec = dateTimeISO8601Codec{}

type int64StringCodec struct{}

func int64Kind(fd protoreflect.FieldDescriptor) (signed bool, ok bool) {
	if fd == nil {
		return false, false
	}
	switch fd.Kind() {
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return true, true
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return false, true
	default:
		return false, false
	}
}

func (int64StringCodec) Encode(fd protoreflect.FieldDescriptor, v protoreflect.Value) (any, error) {
	signed, ok := int64Kind(fd)
	if !ok {
		return nil, fmt.Errorf("Int64String: unsupported proto type %s", describeScalarTarget(fd))
	}
	if signed {
		return strconv.FormatInt(v.Int(), 10), nil
	}
	return strconv.FormatUint(v.Uint(), 10), nil
}

func (int64StringCodec) Decode(fd protoreflect.FieldDescriptor, v any) (protoreflect.Value, error) {
	signed, ok := int64Kind(fd)
	if !ok {
		return protoreflect.Value{}, fmt.Errorf("Int64String: unsupported proto type %s", describeScalarTarget(fd))
	}
	var s string
	switch val := v.(type) {
	case string:
		s = val
	case json.Number:
		s = string(val)
	default:
		return protoreflect.Value{}, fmt.Errorf("Int64String: expected a decimal string or integer, got %T", v)
	}
	if s == "" {
		return protoreflect.Value{}, errors.New("Int64String: empty integer")
	}
	if signed {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return protoreflect.Value{}, fmt.Errorf("Int64String: %q is not a valid 64-bit signed integer", s)
		}
		return protoreflect.ValueOfInt64(n), nil
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return protoreflect.Value{}, fmt.Errorf("Int64String: %q is not a valid 64-bit unsigned integer", s)
	}
	return protoreflect.ValueOfUint64(n), nil
}

type byteBase64Codec struct{}

func checkBytesField(fd protoreflect.FieldDescriptor) error {
	if fd == nil || fd.Kind() != protoreflect.BytesKind {
		return fmt.Errorf("ByteBase64: unsupported proto type %s", describeScalarTarget(fd))
	}
	return nil
}

func (byteBase64Codec) Encode(fd protoreflect.FieldDescriptor, v protoreflect.Value) (any, error) {
	if err := checkBytesField(fd); err != nil {
		return nil, err
	}
	return base64.StdEncoding.EncodeToString(v.Bytes()), nil
}

func (byteBase64Codec) Decode(fd protoreflect.FieldDescriptor, v any) (protoreflect.Value, error) {
	if err := checkBytesField(fd); err != nil {
		return protoreflect.Value{}, err
	}
	s, ok := v.(string)
	if !ok {
		return protoreflect.Value{}, fmt.Errorf("ByteBase64: expected a base64 string, got %T", v)
	}
	b, err := base64.StdEncoding.Strict().DecodeString(s)
	if err != nil {
		return protoreflect.Value{}, fmt.Errorf("ByteBase64: invalid base64 %q: %w", s, err)
	}
	if base64.StdEncoding.EncodeToString(b) != s {
		return protoreflect.Value{}, fmt.Errorf("ByteBase64: %q is not standard padded base64", s)
	}
	return protoreflect.ValueOfBytes(b), nil
}

type dateTimeISO8601Codec struct{}

const (
	timestampMinSeconds = -62135596800 // 0001-01-01T00:00:00Z
	timestampMaxSeconds = 253402300799 // 9999-12-31T23:59:59Z
)

func checkTimestampField(fd protoreflect.FieldDescriptor) (protoreflect.MessageDescriptor, error) {
	if fd == nil || (fd.Kind() != protoreflect.MessageKind && fd.Kind() != protoreflect.GroupKind) {
		return nil, fmt.Errorf("DateTimeISO8601: unsupported proto type %s", describeScalarTarget(fd))
	}
	md := fd.Message()
	if md.FullName() != "google.protobuf.Timestamp" {
		return nil, fmt.Errorf("DateTimeISO8601: unsupported proto type %s", describeScalarTarget(fd))
	}
	return md, nil
}

func validTimestamp(seconds, nanos int64) bool {
	return seconds >= timestampMinSeconds && seconds <= timestampMaxSeconds && nanos >= 0 && nanos <= 999999999
}

func (dateTimeISO8601Codec) Encode(fd protoreflect.FieldDescriptor, v protoreflect.Value) (any, error) {
	if _, err := checkTimestampField(fd); err != nil {
		return nil, err
	}
	msg := v.Message()
	secondsFD := msg.Descriptor().Fields().ByName("seconds")
	nanosFD := msg.Descriptor().Fields().ByName("nanos")
	if secondsFD == nil || nanosFD == nil {
		return nil, errors.New("DateTimeISO8601: timestamp descriptor is missing seconds or nanos")
	}
	seconds := msg.Get(secondsFD).Int()
	nanos := msg.Get(nanosFD).Int()
	if !validTimestamp(seconds, nanos) {
		return nil, fmt.Errorf("DateTimeISO8601: timestamp out of range (seconds=%d, nanos=%d)", seconds, nanos)
	}
	t := time.Unix(seconds, nanos).UTC()
	base := t.Format("2006-01-02T15:04:05")
	if nanos == 0 {
		return base + "Z", nil
	}
	frac := fmt.Sprintf("%09d", nanos)
	frac = strings.TrimRight(frac, "0")
	return base + "." + frac + "Z", nil
}

var rfc3339TimePattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-][0-9]{2}:[0-9]{2})$`)

func (dateTimeISO8601Codec) Decode(fd protoreflect.FieldDescriptor, v any) (protoreflect.Value, error) {
	md, err := checkTimestampField(fd)
	if err != nil {
		return protoreflect.Value{}, err
	}
	s, ok := v.(string)
	if !ok {
		return protoreflect.Value{}, fmt.Errorf("DateTimeISO8601: expected an RFC 3339 string, got %T", v)
	}
	if !rfc3339TimePattern.MatchString(s) {
		return protoreflect.Value{}, fmt.Errorf("DateTimeISO8601: %q is not an RFC 3339 timestamp", s)
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return protoreflect.Value{}, fmt.Errorf("DateTimeISO8601: invalid RFC 3339 timestamp %q: %w", s, err)
	}
	seconds := t.Unix()
	nanos := int64(t.Nanosecond())
	if !validTimestamp(seconds, nanos) {
		return protoreflect.Value{}, fmt.Errorf("DateTimeISO8601: timestamp %q is out of range", s)
	}
	secondsFD := md.Fields().ByName("seconds")
	nanosFD := md.Fields().ByName("nanos")
	if secondsFD == nil || nanosFD == nil {
		return protoreflect.Value{}, errors.New("DateTimeISO8601: timestamp descriptor is missing seconds or nanos")
	}
	msg := dynamicpb.NewMessage(md)
	msg.Set(secondsFD, protoreflect.ValueOfInt64(seconds))
	msg.Set(nanosFD, protoreflect.ValueOfInt32(int32(nanos)))
	return protoreflect.ValueOfMessage(msg), nil
}

func isBuiltinScalar(name string) bool {
	switch name {
	case "String", "Boolean", "Int", "Float", "ID":
		return true
	default:
		return false
	}
}

func isWrapperMessage(md protoreflect.MessageDescriptor) bool {
	if md == nil {
		return false
	}
	switch md.FullName() {
	case "google.protobuf.DoubleValue",
		"google.protobuf.FloatValue",
		"google.protobuf.Int64Value",
		"google.protobuf.UInt64Value",
		"google.protobuf.Int32Value",
		"google.protobuf.UInt32Value",
		"google.protobuf.BoolValue",
		"google.protobuf.StringValue",
		"google.protobuf.BytesValue":
		return true
	default:
		return false
	}
}

func isTimestampMessage(md protoreflect.MessageDescriptor) bool {
	return md != nil && md.FullName() == "google.protobuf.Timestamp"
}

// scalarTargetField returns the field whose type decides scalar conversion.
// Wrapper message fields are judged by their inner value field.
func scalarTargetField(fd protoreflect.FieldDescriptor) protoreflect.FieldDescriptor {
	if fd == nil {
		return nil
	}
	if (fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind) && isWrapperMessage(fd.Message()) {
		return fd.Message().Fields().ByName("value")
	}
	return fd
}

func isIntegerKind(k protoreflect.Kind) bool {
	switch k {
	case protoreflect.Int32Kind, protoreflect.Int64Kind,
		protoreflect.Uint32Kind, protoreflect.Uint64Kind,
		protoreflect.Sint32Kind, protoreflect.Sint64Kind,
		protoreflect.Fixed32Kind, protoreflect.Fixed64Kind,
		protoreflect.Sfixed32Kind, protoreflect.Sfixed64Kind:
		return true
	default:
		return false
	}
}

func builtinScalarAccepts(name string, fd protoreflect.FieldDescriptor) bool {
	if fd == nil {
		return false
	}
	k := fd.Kind()
	switch name {
	case "String":
		return k == protoreflect.StringKind
	case "Boolean":
		return k == protoreflect.BoolKind
	case "Int":
		switch k {
		case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
			protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
			return true
		}
		return false
	case "Float":
		return k == protoreflect.FloatKind || k == protoreflect.DoubleKind
	case "ID":
		return k == protoreflect.StringKind || isIntegerKind(k)
	default:
		return false
	}
}

func floatIsFinite(f float64) bool {
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

func describeScalarTarget(fd protoreflect.FieldDescriptor) string {
	if fd == nil {
		return "unknown"
	}
	switch fd.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return "message " + string(fd.Message().FullName())
	case protoreflect.EnumKind:
		return "enum " + string(fd.Enum().FullName())
	default:
		return fd.Kind().String()
	}
}
