package graphqlconnect

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"unicode/utf8"
)

const maxPooledResponseJSONBuffer = 64 << 10

// invalidUTF8Replacement is written unescaped for each invalid UTF-8 byte.
const invalidUTF8Replacement = "\ufffd"

var responseJSONBufferPool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, 512)
		return &b
	},
}

func acquireResponseJSONBuffer() *[]byte {
	return responseJSONBufferPool.Get().(*[]byte)
}

func releaseResponseJSONBuffer(buf *[]byte, b []byte) {
	if cap(b) > maxPooledResponseJSONBuffer {
		return
	}
	*buf = b[:0]
	responseJSONBufferPool.Put(buf)
}

func appendExecutionResponse(dst []byte, r executionResponse) ([]byte, error) {
	dst = append(dst, `{"data":`...)
	var err error
	dst, err = appendJSONValue(dst, r.data)
	if err != nil {
		return dst, err
	}
	if len(r.errors) > 0 {
		dst = append(dst, `,"errors":`...)
		dst, err = appendJSONErrors(dst, r.errors)
		if err != nil {
			return dst, err
		}
	}
	dst = append(dst, '}')
	return dst, nil
}

func appendJSONValue(dst []byte, v any) ([]byte, error) {
	switch v := v.(type) {
	case nil:
		return append(dst, "null"...), nil
	case orderedObject:
		return appendJSONOrderedObject(dst, v)
	case []any:
		if v == nil {
			return append(dst, "null"...), nil
		}
		dst = append(dst, '[')
		for i, elem := range v {
			if i > 0 {
				dst = append(dst, ',')
			}
			var err error
			dst, err = appendJSONValue(dst, elem)
			if err != nil {
				return dst, err
			}
		}
		return append(dst, ']'), nil
	case string:
		return appendJSONString(dst, v), nil
	case bool:
		if v {
			return append(dst, "true"...), nil
		}
		return append(dst, "false"...), nil
	case json.Number:
		return appendJSONNumber(dst, v)
	case int64:
		return strconv.AppendInt(dst, v, 10), nil
	case float32:
		return appendJSONFloat(dst, float64(v), 32)
	case float64:
		return appendJSONFloat(dst, v, 64)
	case map[string]any:
		return appendJSONMap(dst, v)
	default:
		return appendJSONFallback(dst, v)
	}
}

func appendJSONFallback(dst []byte, v any) ([]byte, error) {
	t := reflect.TypeOf(v)
	if containsOrderedJSONType(t) {
		return dst, fmt.Errorf("cannot encode value of type %s", t)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return dst, err
	}
	return append(dst, b...), nil
}

func appendJSONOrderedObject(dst []byte, o orderedObject) ([]byte, error) {
	dst = append(dst, '{')
	for i, f := range o.fields {
		if i > 0 {
			dst = append(dst, ',')
		}
		dst = appendJSONString(dst, f.key)
		dst = append(dst, ':')
		var err error
		dst, err = appendJSONValue(dst, f.value)
		if err != nil {
			return dst, err
		}
	}
	return append(dst, '}'), nil
}

func appendJSONMap(dst []byte, m map[string]any) ([]byte, error) {
	if m == nil {
		return append(dst, "null"...), nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	dst = append(dst, '{')
	for i, k := range keys {
		if i > 0 {
			dst = append(dst, ',')
		}
		dst = appendJSONString(dst, k)
		dst = append(dst, ':')
		var err error
		dst, err = appendJSONValue(dst, m[k])
		if err != nil {
			return dst, err
		}
	}
	return append(dst, '}'), nil
}

func appendJSONNumber(dst []byte, n json.Number) ([]byte, error) {
	raw := string(n)
	s := raw
	if s == "" {
		s = "0"
	}
	if isValidJSONNumber(s) {
		return append(dst, s...), nil
	}
	return dst, fmt.Errorf("invalid number literal %q", raw)
}

func isValidJSONNumber(s string) bool {
	if s == "" {
		return false
	}
	if s[0] == '-' {
		s = s[1:]
		if s == "" {
			return false
		}
	}
	switch {
	default:
		return false
	case s[0] == '0':
		s = s[1:]
	case '1' <= s[0] && s[0] <= '9':
		s = s[1:]
		for len(s) > 0 && '0' <= s[0] && s[0] <= '9' {
			s = s[1:]
		}
	}
	if len(s) >= 2 && s[0] == '.' && '0' <= s[1] && s[1] <= '9' {
		s = s[2:]
		for len(s) > 0 && '0' <= s[0] && s[0] <= '9' {
			s = s[1:]
		}
	}
	if len(s) >= 2 && (s[0] == 'e' || s[0] == 'E') {
		s = s[1:]
		if s[0] == '+' || s[0] == '-' {
			s = s[1:]
			if s == "" {
				return false
			}
		}
		for len(s) > 0 && '0' <= s[0] && s[0] <= '9' {
			s = s[1:]
		}
	}
	return s == ""
}

func appendJSONFloat(dst []byte, f float64, bits int) ([]byte, error) {
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return dst, fmt.Errorf("unsupported float value: %s", strconv.FormatFloat(f, 'g', -1, bits))
	}
	abs := math.Abs(f)
	fmtByte := byte('f')
	if abs != 0 {
		if bits == 64 && (abs < 1e-6 || abs >= 1e21) || bits == 32 && (float32(abs) < 1e-6 || float32(abs) >= 1e21) {
			fmtByte = 'e'
		}
	}
	dst = strconv.AppendFloat(dst, f, fmtByte, -1, bits)
	if fmtByte == 'e' {
		n := len(dst)
		if n >= 4 && dst[n-4] == 'e' && dst[n-3] == '-' && dst[n-2] == '0' {
			dst[n-2] = dst[n-1]
			dst = dst[:n-1]
		}
	}
	return dst, nil
}

const jsonHex = "0123456789abcdef"

func appendJSONString(dst []byte, s string) []byte {
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); {
		if b := s[i]; b < utf8.RuneSelf {
			if jsonHTMLSafeASCII(b) {
				i++
				continue
			}
			dst = append(dst, s[start:i]...)
			switch b {
			case '\\', '"':
				dst = append(dst, '\\', b)
			case '\b':
				dst = append(dst, '\\', 'b')
			case '\f':
				dst = append(dst, '\\', 'f')
			case '\n':
				dst = append(dst, '\\', 'n')
			case '\r':
				dst = append(dst, '\\', 'r')
			case '\t':
				dst = append(dst, '\\', 't')
			default:
				dst = append(dst, '\\', 'u', '0', '0', jsonHex[b>>4], jsonHex[b&0xF])
			}
			i++
			start = i
			continue
		}
		c, size := utf8.DecodeRuneInString(s[i:])
		if c == utf8.RuneError && size == 1 {
			dst = append(dst, s[start:i]...)
			dst = append(dst, invalidUTF8Replacement...)
			i += size
			start = i
			continue
		}
		if c == '\u2028' || c == '\u2029' {
			dst = append(dst, s[start:i]...)
			dst = append(dst, '\\', 'u', '2', '0', '2', jsonHex[c&0xF])
			i += size
			start = i
			continue
		}
		i += size
	}
	dst = append(dst, s[start:]...)
	dst = append(dst, '"')
	return dst
}

func jsonHTMLSafeASCII(b byte) bool {
	if b < 0x20 {
		return false
	}
	switch b {
	case '"', '\\', '<', '>', '&':
		return false
	default:
		return true
	}
}

func appendErrorResponse(dst []byte, r errorResponse) ([]byte, error) {
	dst = append(dst, `{"errors":`...)
	var err error
	dst, err = appendJSONErrors(dst, r.Errors)
	if err != nil {
		return dst, err
	}
	return append(dst, '}'), nil
}

func appendJSONPath(dst []byte, path []any) ([]byte, error) {
	dst = append(dst, '[')
	for i, elem := range path {
		if i > 0 {
			dst = append(dst, ',')
		}
		var err error
		dst, err = appendJSONPathElement(dst, elem)
		if err != nil {
			return dst, err
		}
	}
	return append(dst, ']'), nil
}

func appendJSONPathElement(dst []byte, v any) ([]byte, error) {
	switch v := v.(type) {
	case string:
		return appendJSONString(dst, v), nil
	case int:
		return strconv.AppendInt(dst, int64(v), 10), nil
	default:
		return appendJSONFallback(dst, v)
	}
}

func appendJSONErrors(dst []byte, errs []*graphQLError) ([]byte, error) {
	if errs == nil {
		return append(dst, "null"...), nil
	}
	dst = append(dst, '[')
	for i, e := range errs {
		if i > 0 {
			dst = append(dst, ',')
		}
		var err error
		dst, err = appendJSONGraphQLError(dst, e)
		if err != nil {
			return dst, err
		}
	}
	return append(dst, ']'), nil
}

func appendJSONGraphQLError(dst []byte, e *graphQLError) ([]byte, error) {
	if e == nil {
		return append(dst, "null"...), nil
	}
	dst = append(dst, `{"message":`...)
	dst = appendJSONString(dst, e.Message)
	var err error
	if len(e.Path) > 0 {
		dst = append(dst, `,"path":`...)
		dst, err = appendJSONPath(dst, e.Path)
		if err != nil {
			return dst, err
		}
	}
	if len(e.Extensions) > 0 {
		dst = append(dst, `,"extensions":`...)
		dst, err = appendJSONValue(dst, e.Extensions)
		if err != nil {
			return dst, err
		}
	}
	return append(dst, '}'), nil
}

var (
	orderedObjectType = reflect.TypeOf(orderedObject{})
	orderedFieldType  = reflect.TypeOf(orderedField{})
	orderedTypeCache  sync.Map // reflect.Type -> bool
)

func containsOrderedJSONType(t reflect.Type) bool {
	if t == nil {
		return false
	}
	if cached, ok := orderedTypeCache.Load(t); ok {
		return cached.(bool)
	}
	result := typeContainsOrderedJSONType(t, map[reflect.Type]bool{})
	orderedTypeCache.Store(t, result)
	return result
}

func typeContainsOrderedJSONType(t reflect.Type, visiting map[reflect.Type]bool) bool {
	if t == nil {
		return false
	}
	if t == orderedObjectType || t == orderedFieldType {
		return true
	}
	if visiting[t] {
		return false
	}
	visiting[t] = true
	defer delete(visiting, t)
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array:
		return typeContainsOrderedJSONType(t.Elem(), visiting)
	case reflect.Map:
		return typeContainsOrderedJSONType(t.Key(), visiting) || typeContainsOrderedJSONType(t.Elem(), visiting)
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			if typeContainsOrderedJSONType(t.Field(i).Type, visiting) {
				return true
			}
		}
	}
	return false
}
