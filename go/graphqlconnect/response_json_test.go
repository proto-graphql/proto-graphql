package graphqlconnect

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// referenceEscapesInvalidUTF8 records how this Go version's encoding/json
// writes an invalid UTF-8 byte: as the JSON escape \ufffd or as a literal
// U+FFFD. The reference output is normalized to the literal form before
// comparison with the direct writer.
var referenceEscapesInvalidUTF8 = func() bool {
	b, err := json.Marshal("\xff")
	if err != nil {
		panic(err)
	}
	switch string(b) {
	case `"\ufffd"`:
		return true
	case "\"\ufffd\"":
		return false
	default:
		panic("unexpected encoding of invalid UTF-8 by encoding/json: " + string(b))
	}
}()

func normalizeReferenceJSON(src []byte, escapesInvalidUTF8 bool) []byte {
	if !escapesInvalidUTF8 {
		return src
	}
	out := make([]byte, 0, len(src))
	inString := false
	for i := 0; i < len(src); {
		b := src[i]
		if !inString {
			out = append(out, b)
			if b == '"' {
				inString = true
			}
			i++
			continue
		}
		if b == '"' {
			out = append(out, b)
			inString = false
			i++
			continue
		}
		if b != '\\' {
			out = append(out, b)
			i++
			continue
		}
		if i+5 < len(src) && src[i+1] == 'u' && src[i+2] == 'f' && src[i+3] == 'f' && src[i+4] == 'f' && src[i+5] == 'd' {
			out = append(out, "\ufffd"...)
			i += 6
			continue
		}
		if i+1 < len(src) {
			out = append(out, src[i], src[i+1])
			i += 2
		} else {
			out = append(out, b)
			i++
		}
	}
	return out
}

func normalizeForComparison(src []byte) []byte {
	return normalizeReferenceJSON(src, referenceEscapesInvalidUTF8)
}

type refField struct {
	key   string
	value any
}

type refObject struct {
	fields []refField
}

func (o refObject) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, f := range o.fields {
		if i > 0 {
			b.WriteByte(',')
		}
		key, err := json.Marshal(f.key)
		if err != nil {
			return nil, err
		}
		b.Write(key)
		b.WriteByte(':')
		val, err := json.Marshal(f.value)
		if err != nil {
			return nil, err
		}
		b.Write(val)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

type refResponse struct {
	data   any
	errors []*graphQLError
}

func (r refResponse) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(`{"data":`)
	data, err := json.Marshal(r.data)
	if err != nil {
		return nil, err
	}
	b.Write(data)
	if len(r.errors) > 0 {
		errs, err := json.Marshal(r.errors)
		if err != nil {
			return nil, err
		}
		b.WriteString(`,"errors":`)
		b.Write(errs)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func toReferenceTree(v any) any {
	switch v := v.(type) {
	case orderedObject:
		fields := make([]refField, len(v.fields))
		for i, f := range v.fields {
			fields[i] = refField{key: f.key, value: toReferenceTree(f.value)}
		}
		return refObject{fields: fields}
	case []any:
		if v == nil {
			return []any(nil)
		}
		out := make([]any, len(v))
		for i, elem := range v {
			out[i] = toReferenceTree(elem)
		}
		return out
	case map[string]any:
		if v == nil {
			return map[string]any(nil)
		}
		out := make(map[string]any, len(v))
		for k, elem := range v {
			out[k] = toReferenceTree(elem)
		}
		return out
	default:
		return v
	}
}

func toReferenceResponse(r executionResponse) refResponse {
	return refResponse{data: toReferenceTree(r.data), errors: r.errors}
}

func referenceWriteJSONResponse(w http.ResponseWriter, status int, payload any) {
	b, err := json.Marshal(payload)
	if err != nil {
		fallback, _ := json.Marshal(errorResponse{Errors: []*graphQLError{{Message: "failed to encode response: " + err.Error()}}})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write(fallback)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

func field(key string, value any) orderedField {
	return orderedField{key: key, value: value}
}

func object(fields ...orderedField) orderedObject {
	return orderedObject{fields: fields}
}

type testJSONMarshaler struct {
	Value string
}

func (m testJSONMarshaler) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string{"wrapped": m.Value})
}

type testFailingMarshaler struct{}

func (testFailingMarshaler) MarshalJSON() ([]byte, error) {
	return nil, errors.New("marshaler failed")
}

type testFuzzOther struct {
	S string
	N int
}

func nestedObject(depth int, leaf any) any {
	v := leaf
	for i := 0; i < depth; i++ {
		v = object(field("a", v))
	}
	return v
}

func nestedList(depth int, leaf any) any {
	v := leaf
	for i := 0; i < depth; i++ {
		v = []any{v}
	}
	return v
}

func controlBytesString() string {
	b := make([]byte, 0x20)
	for i := range b {
		b[i] = byte(i)
	}
	return string(b)
}

type dataCase struct {
	name string
	data any
}

func handcraftedDataCases() []dataCase {
	var invalidUTF8 []dataCase
	invalidUTF8 = append(invalidUTF8,
		dataCase{"utf8 truncated 2-byte", "\xc2"},
		dataCase{"utf8 truncated 3-byte", "\xe2\x82"},
		dataCase{"utf8 truncated 4-byte", "\xf0\x9f\x98"},
		dataCase{"utf8 lone continuation", "\x80\xbf"},
		dataCase{"utf8 surrogate", "\xed\xa0\x80"},
		dataCase{"utf8 above max", "\xf4\x90\x80\x80"},
		dataCase{"utf8 overlong", "\xc0\xaf"},
		dataCase{"utf8 mixed valid invalid", "ok\xff\xfeok"},
		dataCase{"utf8 literal replacement", "ok\ufffdok"},
		dataCase{"utf8 invalid key", object(field("k\xff", "v\x80"))},
	)
	invalidUTF8 = append(invalidUTF8,
		dataCase{"utf8 invalid map key", map[string]any{"k\xff": "v\x80", "\xed\xa0\x80": 1}},
	)

	numberForms := []string{
		"0", "-0", "1", "-1", "123456789012345678901234567890",
		"1.0", "-1.25", "1e2", "1E+2", "1e-2", "0.0", "123.456e-7",
		"", "01", "00", ".1", "1.", "1e", "1e+", "1e-", "+1", " 1", "1 ",
		"abc", "1,2", "NaN", "Inf", "0x1", "1e1e1", "1.e2", "1e+1.2", "1..2",
	}
	var numberCases []dataCase
	for _, n := range numberForms {
		numberCases = append(numberCases, dataCase{"number " + strings.ReplaceAll(n, " ", "_"), json.Number(n)})
	}

	cases := []dataCase{
		{"nil", nil},
		{"bool true", true},
		{"bool false", false},
		{"empty string", ""},
		{"escapes", "\"\\\b\f\n\r\t<>&"},
		{"control bytes", controlBytesString()},
		{"DEL", "\u007f"},
		{"html chars", "<script>&</script>"},
		{"line separators", "a\u2028b\u2029c"},
		{"long string", strings.Repeat("a\"<>\\\n\u2028é", 8000)},
		{"empty ordered object", orderedObject{}},
		{"ordered keys escaped", object(
			field("", 1),
			field("\"", 2),
			field("\\", 3),
			field("\n", 4),
			field("\x00", 5),
			field("<>&", 6),
			field("\u2028\u2029", 7),
			field("\xff", 8),
			field("é", 9),
		)},
		{"nil list", []any(nil)},
		{"empty list", []any{}},
		{"nested list", []any{[]any{}, []any{nil, []any{1, "x"}}, "tail"}},
		{"nil map", map[string]any(nil)},
		{"empty map", map[string]any{}},
		{"map key order", map[string]any{
			"b": 1, "a": 2, "A": 3, "": 4, "é": 5, "\u2028": 6, "<": 7, "\xff": 8,
		}},
		{"map nested", map[string]any{
			"z": map[string]any{"b": true, "a": nil},
			"a": []any{json.Number("1.5"), "s", map[string]any{"k": "v"}},
		}},
		{"custom scalar map", object(
			field("scalar", map[string]any{"b": []any{1, 2}, "a": map[string]any{"z": "é", "y": "<>&"}}),
			field("scalar list", []any{"x", json.Number("-2e3"), false, nil}),
		)},
		{"all tree types", object(
			field("s", "str"),
			field("b", true),
			field("n", json.Number("42")),
			field("i", int64(math.MinInt64)),
			field("i2", int64(math.MaxInt64)),
			field("f32", float32(1.5)),
			field("f64", float64(-2.25)),
			field("nil", nil),
			field("list", []any{1, 2, 3}),
			field("map", map[string]any{"k": "v"}),
			field("obj", object(field("x", "y"))),
		)},
		{"ordered object slice container", []orderedObject{object(field("a", 1), field("s", "x<y")), object(field("b", true))}},
		{"nested any slices container", [][]any{{object(field("a", 1)), "x"}, {}}},
		{"default branch invalid utf8", []orderedObject{object(field("s", "a\xff<b"))}},
		{"deep ordered object", nestedObject(1000, "leaf")},
		{"deep list", nestedList(1000, "leaf")},
		{"float boundaries", []any{
			float64(0), math.Copysign(0, -1), float64(1e-6), math.Nextafter(1e-6, 0),
			float64(1e-7), float64(1e20), float64(1e21), math.Nextafter(1e21, 0),
			float64(1.2345678901234567), math.MaxFloat64, math.SmallestNonzeroFloat64,
			float32(1e-6), float32(1e-7), float32(1e20), float32(1e21),
			float32(1.234567), float32(0), float32(math.Copysign(0, -1)),
			float32(math.MaxFloat32), float32(math.SmallestNonzeroFloat32),
		}},
		{"float64 NaN", math.NaN()},
		{"float64 +Inf", math.Inf(1)},
		{"float64 -Inf", math.Inf(-1)},
		{"float32 NaN", float32(math.NaN())},
		{"float32 +Inf", float32(math.Inf(1))},
		{"float32 -Inf", float32(math.Inf(-1))},
		{"other int", int(42)},
		{"other uint", uint(7)},
		{"other struct", testFuzzOther{S: "x\xff<", N: 3}},
		{"other marshaler", testJSONMarshaler{Value: "v"}},
		{"other time", time.Date(2026, 12, 30, 1, 2, 3, 4, time.UTC)},
		{"failing marshaler", testFailingMarshaler{}},
		{"unsupported type", make(chan int)},
	}
	cases = append(cases, invalidUTF8...)
	cases = append(cases, numberCases...)
	return cases
}

func assertFallbackEnvelope(t *testing.T, name string, body []byte) {
	t.Helper()
	var resp errorResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("%s: fallback body is not JSON: %v (%s)", name, err, body)
	}
	if len(resp.Errors) != 1 || !strings.HasPrefix(resp.Errors[0].Message, "failed to encode response: ") {
		t.Fatalf("%s: unexpected fallback body: %s", name, body)
	}
}

func compareEncoding(t *testing.T, name string, resp executionResponse) {
	t.Helper()
	got, gotErr := appendExecutionResponse(nil, resp)
	ref := toReferenceResponse(resp)
	want, wantErr := json.Marshal(ref)
	if (gotErr == nil) != (wantErr == nil) {
		t.Fatalf("%s: error presence mismatch: new=%v reference=%v", name, gotErr, wantErr)
	}
	if gotErr == nil && !bytes.Equal(normalizeForComparison(got), normalizeForComparison(want)) {
		t.Fatalf("%s: JSON mismatch:\nnew: %s\nref: %s", name, got, want)
	}

	recNew := httptest.NewRecorder()
	writeJSONResponse(recNew, http.StatusOK, resp)
	recRef := httptest.NewRecorder()
	referenceWriteJSONResponse(recRef, http.StatusOK, ref)
	if recNew.Code != recRef.Code {
		t.Fatalf("%s: status mismatch: new=%d ref=%d", name, recNew.Code, recRef.Code)
	}
	if !reflect.DeepEqual(recNew.Header(), recRef.Header()) {
		t.Fatalf("%s: header mismatch: new=%v ref=%v", name, recNew.Header(), recRef.Header())
	}
	if gotErr == nil {
		if !bytes.Equal(normalizeForComparison(recNew.Body.Bytes()), normalizeForComparison(recRef.Body.Bytes())) {
			t.Fatalf("%s: HTTP body mismatch:\nnew: %s\nref: %s", name, recNew.Body.Bytes(), recRef.Body.Bytes())
		}
		return
	}
	if recNew.Code != http.StatusInternalServerError {
		t.Fatalf("%s: encode failure status = %d, want 500", name, recNew.Code)
	}
	assertFallbackEnvelope(t, name, recNew.Body.Bytes())
}

func TestResponseJSONMatchesReference(t *testing.T) {
	for _, tc := range handcraftedDataCases() {
		t.Run(tc.name, func(t *testing.T) {
			compareEncoding(t, tc.name, executionResponse{data: tc.data})
		})
	}

	errorCases := []struct {
		name string
		resp executionResponse
	}{
		{
			name: "errors only null data",
			resp: executionResponse{
				data: nil,
				errors: []*graphQLError{
					{Message: "boom <&\u2028\xff"},
					{Message: "second", Path: []any{"field", 0, "child"}, Extensions: map[string]any{"code": "BAD", "n": json.Number("3")}},
				},
			},
		},
		{
			name: "data with errors",
			resp: executionResponse{
				data:   object(field("user", object(field("name", "alice")))),
				errors: []*graphQLError{{Message: "partial", Path: []any{"user", "name"}}},
			},
		},
		{
			name: "errors with invalid number extension",
			resp: executionResponse{
				data:   object(field("ok", true)),
				errors: []*graphQLError{{Message: "bad", Extensions: map[string]any{"n": json.Number("bad")}}},
			},
		},
		{
			name: "nested invalid number error chain",
			resp: executionResponse{
				data: object(field("outer", []any{object(field("inner", json.Number("bad")))})),
			},
		},
		{
			name: "error message escapes and invalid utf8",
			resp: executionResponse{
				data: nil,
				errors: []*graphQLError{{
					Message:    "quote\" backslash\\ ctrl\x00\x1f\b\f\n\r\t html<>& line\u2028\u2029 bad\xff\xed\xa0\x80",
					Path:       []any{"field", 0, "item", 42},
					Extensions: map[string]any{"z": "last", "code": "BAD", "a": []any{"x", json.Number("2"), true, nil}},
				}},
			},
		},
		{
			name: "error omits empty path and extensions",
			resp: executionResponse{
				data:   object(field("ok", true)),
				errors: []*graphQLError{{Message: "plain", Path: []any{}, Extensions: map[string]any{}}},
			},
		},
		{
			name: "multiple errors with mixed shapes",
			resp: executionResponse{
				data: nil,
				errors: []*graphQLError{
					{Message: "first"},
					{Message: "second", Path: []any{"a", 0}},
					{Message: "third", Extensions: map[string]any{"code": "X"}},
					{Message: "fourth", Path: []any{"b", 1, "c"}, Extensions: map[string]any{"code": "Y", "detail": "z"}},
				},
			},
		},
		{
			name: "error path fallback element",
			resp: executionResponse{
				errors: []*graphQLError{{
					Message:    "fallback path",
					Path:       []any{"a", 1, testFuzzOther{S: "v\xff", N: 2}},
					Extensions: map[string]any{"code": "C"},
				}},
			},
		},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			compareEncoding(t, tc.name, tc.resp)
		})
	}
}

func TestNormalizeReferenceJSON(t *testing.T) {
	src := []byte(`{"key":"\\ufffd","bad":"\ufffd","ok":"` + "\ufffd" + `"}`)
	got := normalizeReferenceJSON(src, true)
	want := []byte(`{"key":"\\ufffd","bad":"` + "\ufffd" + `","ok":"` + "\ufffd" + `"}`)
	if !bytes.Equal(got, want) {
		t.Fatalf("normalized mismatch:\n got: %s\nwant: %s", got, want)
	}
	if got := normalizeReferenceJSON(src, false); !bytes.Equal(got, src) {
		t.Fatalf("disabled normalization changed output:\n got: %s\nwant: %s", got, src)
	}
}

func TestResponseJSONInvalidUTF8ExpectedBytes(t *testing.T) {
	const r = "\ufffd"
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"truncated 2-byte", "\xc2", r},
		{"truncated 3-byte", "\xe2\x82", r + r},
		{"truncated 4-byte", "\xf0\x9f\x98", r + r + r},
		{"lone continuation", "\x80\xbf", r + r},
		{"surrogate", "\xed\xa0\x80", r + r + r},
		{"above max", "\xf4\x90\x80\x80", r + r + r + r},
		{"overlong", "\xc0\xaf", r + r},
		{"repeated ff", "\xff\xff", r + r},
		{"mixed", "ok\xff\xfeok", "ok" + r + r + "ok"},
		{"literal replacement rune", "\ufffd", r},
		{"literal backslash ufffd", `\ufffd`, `\\ufffd`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := appendExecutionResponse(nil, executionResponse{data: tc.in})
			if err != nil {
				t.Fatalf("appendExecutionResponse error: %v", err)
			}
			want := []byte(`{"data":"` + tc.want + `"}`)
			if !bytes.Equal(got, want) {
				t.Fatalf("output mismatch:\n got: %s\nwant: %s", got, want)
			}
		})
	}
	got, err := appendExecutionResponse(nil, executionResponse{data: object(field("\xff", "ok"))})
	if err != nil {
		t.Fatal(err)
	}
	wantKey := []byte(`{"data":{"` + r + `":"ok"}}`)
	if !bytes.Equal(got, wantKey) {
		t.Fatalf("key output mismatch:\n got: %s\nwant: %s", got, wantKey)
	}
}

func TestResponseJSONInvalidNumberFallbackExpected(t *testing.T) {
	cases := []struct {
		name     string
		number   json.Number
		wantErr  string
		wantBody string
	}{
		{
			name:     "leading zero",
			number:   "01",
			wantErr:  `invalid number literal "01"`,
			wantBody: `{"errors":[{"message":"failed to encode response: invalid number literal \"01\""}]}`,
		},
		{
			name:     "bad text",
			number:   "not-a-number",
			wantErr:  `invalid number literal "not-a-number"`,
			wantBody: `{"errors":[{"message":"failed to encode response: invalid number literal \"not-a-number\""}]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := executionResponse{data: object(field("n", tc.number))}
			if _, err := appendExecutionResponse(nil, resp); err == nil || err.Error() != tc.wantErr {
				t.Fatalf("appendExecutionResponse error = %v, want %q", err, tc.wantErr)
			}
			rec := httptest.NewRecorder()
			writeJSONResponse(rec, http.StatusOK, resp)
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500", rec.Code)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Fatalf("Content-Type = %q, want application/json", ct)
			}
			if !bytes.Equal(rec.Body.Bytes(), []byte(tc.wantBody)) {
				t.Fatalf("fallback body mismatch:\n got: %s\nwant: %s", rec.Body.Bytes(), tc.wantBody)
			}
		})
	}
}

func TestResponseJSONNonFiniteFloatFallbackExpected(t *testing.T) {
	cases := []struct {
		name string
		val  any
		want string
	}{
		{"float64 NaN", math.NaN(), "unsupported float value: NaN"},
		{"float64 +Inf", math.Inf(1), "unsupported float value: +Inf"},
		{"float64 -Inf", math.Inf(-1), "unsupported float value: -Inf"},
		{"float32 NaN", float32(math.NaN()), "unsupported float value: NaN"},
		{"float32 +Inf", float32(math.Inf(1)), "unsupported float value: +Inf"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := executionResponse{data: object(field("n", tc.val))}
			if _, err := appendExecutionResponse(nil, resp); err == nil || err.Error() != tc.want {
				t.Fatalf("appendExecutionResponse error = %v, want %q", err, tc.want)
			}
			rec := httptest.NewRecorder()
			writeJSONResponse(rec, http.StatusOK, resp)
			wantBody := []byte(`{"errors":[{"message":"failed to encode response: ` + tc.want + `"}]}`)
			if rec.Code != http.StatusInternalServerError || !bytes.Equal(rec.Body.Bytes(), wantBody) {
				t.Fatalf("fallback mismatch: status=%d body=%s want=%s", rec.Code, rec.Body.Bytes(), wantBody)
			}
		})
	}
}

func TestResponseJSONFallbackIncludesMarshalError(t *testing.T) {
	_, marshalErr := json.Marshal(testFailingMarshaler{})
	if marshalErr == nil {
		t.Fatal("json.Marshal(testFailingMarshaler{}) succeeded")
	}
	resp := executionResponse{data: object(field("bad", testFailingMarshaler{}))}
	rec := httptest.NewRecorder()
	writeJSONResponse(rec, http.StatusOK, resp)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	var got errorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("fallback body is not JSON: %v (%s)", err, rec.Body.Bytes())
	}
	wantMessage := "failed to encode response: " + marshalErr.Error()
	if len(got.Errors) != 1 || got.Errors[0].Message != wantMessage {
		t.Fatalf("fallback message = %v, want %q", got.Errors, wantMessage)
	}
}

func TestResponseJSONErrorResponseMatchesReference(t *testing.T) {
	cases := []struct {
		name    string
		payload errorResponse
	}{
		{
			name:    "single escaped message",
			payload: errorResponse{Errors: []*graphQLError{{Message: "invalid <query> \u2028\xff"}}},
		},
		{
			name: "multiple mixed errors",
			payload: errorResponse{Errors: []*graphQLError{
				{Message: "first", Path: []any{"a", 0}, Extensions: map[string]any{"code": "BAD"}},
				{Message: "second\xff<"},
				{Message: "", Path: []any{}, Extensions: map[string]any{}},
			}},
		},
		{
			name:    "nil errors",
			payload: errorResponse{Errors: nil},
		},
		{
			name:    "empty errors",
			payload: errorResponse{Errors: []*graphQLError{}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recNew := httptest.NewRecorder()
			writeJSONResponse(recNew, http.StatusUnsupportedMediaType, tc.payload)
			recRef := httptest.NewRecorder()
			referenceWriteJSONResponse(recRef, http.StatusUnsupportedMediaType, tc.payload)
			if recNew.Code != recRef.Code || !reflect.DeepEqual(recNew.Header(), recRef.Header()) {
				t.Fatalf("error response mismatch: new=(%d %v) ref=(%d %v)", recNew.Code, recNew.Header(), recRef.Code, recRef.Header())
			}
			if !bytes.Equal(normalizeForComparison(recNew.Body.Bytes()), normalizeForComparison(recRef.Body.Bytes())) {
				t.Fatalf("error response body mismatch:\nnew: %s\nref: %s", recNew.Body.Bytes(), recRef.Body.Bytes())
			}
		})
	}
}

func TestResponseJSONErrorInvalidUTF8ExpectedBytes(t *testing.T) {
	const r = "\ufffd"
	resp := executionResponse{
		data: nil,
		errors: []*graphQLError{{
			Message:    "bad\xff<",
			Path:       []any{"p", 2},
			Extensions: map[string]any{"code": "X\xff"},
		}},
	}
	got, err := appendExecutionResponse(nil, resp)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte(`{"data":null,"errors":[{"message":"bad` + r + `\u003c","path":["p",2],"extensions":{"code":"X` + r + `"}}]}`)
	if !bytes.Equal(got, want) {
		t.Fatalf("execution response mismatch:\n got: %s\nwant: %s", got, want)
	}
	errResp := errorResponse{Errors: []*graphQLError{{
		Message:    "bad\xff<",
		Path:       []any{"p", 2},
		Extensions: map[string]any{"code": "X\xff"},
	}}}
	gotErrBody, err := appendErrorResponse(nil, errResp)
	if err != nil {
		t.Fatal(err)
	}
	wantErrBody := []byte(`{"errors":[{"message":"bad` + r + `\u003c","path":["p",2],"extensions":{"code":"X` + r + `"}}]}`)
	if !bytes.Equal(gotErrBody, wantErrBody) {
		t.Fatalf("error response mismatch:\n got: %s\nwant: %s", gotErrBody, wantErrBody)
	}
	rec := httptest.NewRecorder()
	writeJSONResponse(rec, http.StatusBadRequest, errResp)
	if rec.Code != http.StatusBadRequest || rec.Header().Get("Content-Type") != "application/json" || !bytes.Equal(rec.Body.Bytes(), wantErrBody) {
		t.Fatalf("HTTP error response mismatch: status=%d content-type=%q body=%s", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Bytes())
	}
}

func TestOrderedObjectImplementsJSONMarshaler(t *testing.T) {
	for _, v := range []any{orderedObject{}, &orderedObject{}} {
		if _, ok := v.(json.Marshaler); !ok {
			t.Fatalf("%T does not implement json.Marshaler", v)
		}
	}
	b, err := json.Marshal([]orderedObject{object(field("a", 1))})
	if err != nil || !bytes.Equal(b, []byte(`[{"a":1}]`)) {
		t.Fatalf("json.Marshal([]orderedObject) = %q, %v; want [{\"a\":1}]", b, err)
	}
	ref := toReferenceTree([][]any{{object(field("a", 1))}})
	b, err = json.Marshal(refResponse{data: ref})
	if err != nil || !bytes.Equal(b, []byte(`{"data":[[{"a":1}]]}`)) {
		t.Fatalf("reference json.Marshal([][]any with orderedObject) = %q, %v", b, err)
	}
}

func TestResponseJSONDefaultBranchOrderedObjects(t *testing.T) {
	obj := object(field("a", 1), field("s", "x<y"))
	cases := []struct {
		name string
		data any
		want string
	}{
		{"slice of objects", []orderedObject{obj, object(field("a", 2))}, `[{"a":1,"s":"x\u003cy"},{"a":2}]`},
		{"pointer to object", &obj, `{"a":1,"s":"x\u003cy"}`},
		{"nil pointer to object", (*orderedObject)(nil), `null`},
		{"map of objects", map[string]orderedObject{"b": obj, "a": object(field("a", 2))}, `{"a":{"a":2},"b":{"a":1,"s":"x\u003cy"}}`},
		{"slice of any slices", [][]any{{obj}}, `[[{"a":1,"s":"x\u003cy"}]]`},
		{"struct with object field", struct{ Obj orderedObject }{Obj: obj}, `{"Obj":{"a":1,"s":"x\u003cy"}}`},
		{"struct with any field", struct{ Value any }{Value: obj}, `{"Value":{"a":1,"s":"x\u003cy"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wantBody := []byte(`{"data":` + tc.want + `}`)
			got, err := appendExecutionResponse(nil, executionResponse{data: tc.data})
			if err != nil {
				t.Fatalf("appendExecutionResponse error: %v", err)
			}
			if !bytes.Equal(got, wantBody) {
				t.Fatalf("output mismatch:\n got: %s\nwant: %s", got, wantBody)
			}
			rec := httptest.NewRecorder()
			writeJSONResponse(rec, http.StatusOK, executionResponse{data: tc.data})
			if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), wantBody) {
				t.Fatalf("HTTP response mismatch: status=%d body=%s want=%s", rec.Code, rec.Body.Bytes(), wantBody)
			}
		})
	}
}

func TestResponseJSONAllowsOrderedTypesInDirectPositions(t *testing.T) {
	data := object(
		field("list", []any{object(field("a", 1)), "x"}),
		field("map", map[string]any{"b": object(field("b", 2))}),
	)
	got, err := appendExecutionResponse(nil, executionResponse{data: data})
	if err != nil {
		t.Fatal(err)
	}
	want := []byte(`{"data":{"list":[{"a":1},"x"],"map":{"b":{"b":2}}}}`)
	if !bytes.Equal(got, want) {
		t.Fatalf("output mismatch:\n got: %s\nwant: %s", got, want)
	}
}

func TestResponseJSONDeepNesting(t *testing.T) {
	const depth = 10001
	data := nestedObject(depth, 1)
	got, err := appendExecutionResponse(nil, executionResponse{data: data})
	if err != nil {
		t.Fatal(err)
	}
	want := []byte(`{"data":` + strings.Repeat(`{"a":`, depth) + `1` + strings.Repeat(`}`, depth) + `}`)
	if !bytes.Equal(got, want) {
		t.Fatalf("depth %d output mismatch: got %d bytes, want %d bytes", depth, len(got), len(want))
	}
	rec := httptest.NewRecorder()
	writeJSONResponse(rec, http.StatusOK, executionResponse{data: data})
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), want) {
		t.Fatalf("HTTP depth %d response mismatch: status=%d body=%d bytes", depth, rec.Code, rec.Body.Len())
	}
}

func largeResponse(size int) executionResponse {
	return executionResponse{data: object(field("items", []any{
		object(field("id", "id-0001"), field("body", strings.Repeat("x", size)), field("ok", true)),
	}))}
}

func TestResponseJSONBufferReuse(t *testing.T) {
	large := largeResponse(100_000)
	small := executionResponse{data: object(field("id", "small"), field("n", json.Number("1")))}
	wantLarge, err := json.Marshal(toReferenceResponse(large))
	if err != nil {
		t.Fatal(err)
	}
	wantSmall, err := json.Marshal(toReferenceResponse(small))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		rec := httptest.NewRecorder()
		writeJSONResponse(rec, http.StatusOK, large)
		if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), wantLarge) {
			t.Fatalf("iteration %d: large response mismatch", i)
		}
		rec = httptest.NewRecorder()
		writeJSONResponse(rec, http.StatusOK, small)
		if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), wantSmall) {
			t.Fatalf("iteration %d: small response after large mismatch: got %q", i, rec.Body.Bytes())
		}
	}
}

func TestResponseJSONBufferReuseAfterEncodeFailure(t *testing.T) {
	failing := executionResponse{data: object(
		field("padding", strings.Repeat("y", 100_000)),
		field("bad", json.Number("not-a-number")),
	)}
	small := executionResponse{data: object(field("id", "ok"), field("items", []any{"a", "b"}))}
	wantSmall, err := json.Marshal(toReferenceResponse(small))
	if err != nil {
		t.Fatal(err)
	}
	wantFail := []byte(`{"errors":[{"message":"failed to encode response: invalid number literal \"not-a-number\""}]}`)
	for i := 0; i < 5; i++ {
		recFail := httptest.NewRecorder()
		writeJSONResponse(recFail, http.StatusOK, failing)
		if recFail.Code != http.StatusInternalServerError || !bytes.Equal(recFail.Body.Bytes(), wantFail) {
			t.Fatalf("iteration %d: failure fallback mismatch: status=%d body=%s", i, recFail.Code, recFail.Body.Bytes())
		}
		rec := httptest.NewRecorder()
		writeJSONResponse(rec, http.StatusOK, small)
		if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), wantSmall) {
			t.Fatalf("iteration %d: response after failure mismatch: got %q", i, rec.Body.Bytes())
		}
	}
}

func TestResponseJSONBufferReuseConcurrent(t *testing.T) {
	payloads := []executionResponse{
		largeResponse(200),
		largeResponse(100_000),
		executionResponse{data: object(field("name", "é\u2028<x>"), field("n", json.Number("-1e2")))},
		executionResponse{data: []any{}},
	}
	wants := make([][]byte, len(payloads))
	for i, p := range payloads {
		b, err := json.Marshal(toReferenceResponse(p))
		if err != nil {
			t.Fatal(err)
		}
		wants[i] = b
	}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				idx := (g + i) % len(payloads)
				rec := httptest.NewRecorder()
				writeJSONResponse(rec, http.StatusOK, payloads[idx])
				if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), wants[idx]) {
					t.Errorf("goroutine %d iteration %d payload %d mismatch: status=%d body=%q", g, i, idx, rec.Code, rec.Body.Bytes())
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestReleaseResponseJSONBufferResetsLength(t *testing.T) {
	b := []byte("stale response bytes")
	buf := &b
	releaseResponseJSONBuffer(buf, b)
	if len(*buf) != 0 {
		t.Fatalf("released buffer length = %d, want 0", len(*buf))
	}
	large := make([]byte, 0, maxPooledResponseJSONBuffer+1)
	large = append(large, "stale"...)
	largeBuf := &large
	releaseResponseJSONBuffer(largeBuf, large)
}

const (
	fuzzTagNil byte = iota
	fuzzTagBool
	fuzzTagString
	fuzzTagNumber
	fuzzTagInt64
	fuzzTagFloat64
	fuzzTagFloat32
	fuzzTagOrderedObject
	fuzzTagList
	fuzzTagNilList
	fuzzTagMap
	fuzzTagNilMap
	fuzzTagInt
	fuzzTagUint
	fuzzTagOther
	fuzzTagObjectSlice
	fuzzTagNestedAnySlice
)

type seedEncoder struct {
	buf []byte
}

func (e *seedEncoder) writeByte(b byte) {
	e.buf = append(e.buf, b)
}

func (e *seedEncoder) writeUint64(v uint64) {
	for i := 7; i >= 0; i-- {
		e.writeByte(byte(v >> (8 * i)))
	}
}

func (e *seedEncoder) writeUint32(v uint32) {
	for i := 3; i >= 0; i-- {
		e.writeByte(byte(v >> (8 * i)))
	}
}

func (e *seedEncoder) writeString(s string) {
	if len(s) < 0xff {
		e.writeByte(byte(len(s)))
	} else {
		e.writeByte(0xff)
		e.writeUint32(uint32(len(s)))
	}
	e.buf = append(e.buf, s...)
}

func (e *seedEncoder) writeOrderedObject(o orderedObject) {
	e.writeByte(byte(len(o.fields)))
	for _, f := range o.fields {
		e.writeString(f.key)
		e.writeValue(f.value)
	}
}

func (e *seedEncoder) writeValue(v any) {
	switch v := v.(type) {
	case nil:
		e.writeByte(fuzzTagNil)
	case bool:
		e.writeByte(fuzzTagBool)
		if v {
			e.writeByte(1)
		} else {
			e.writeByte(0)
		}
	case string:
		e.writeByte(fuzzTagString)
		e.writeString(v)
	case json.Number:
		e.writeByte(fuzzTagNumber)
		e.writeString(string(v))
	case int64:
		e.writeByte(fuzzTagInt64)
		e.writeUint64(uint64(v))
	case float64:
		e.writeByte(fuzzTagFloat64)
		e.writeUint64(math.Float64bits(v))
	case float32:
		e.writeByte(fuzzTagFloat32)
		e.writeUint64(uint64(math.Float32bits(v)) << 32)
	case orderedObject:
		e.writeByte(fuzzTagOrderedObject)
		e.writeOrderedObject(v)
	case []orderedObject:
		e.writeByte(fuzzTagObjectSlice)
		e.writeByte(byte(len(v)))
		for _, o := range v {
			e.writeOrderedObject(o)
		}
	case [][]any:
		e.writeByte(fuzzTagNestedAnySlice)
		e.writeByte(byte(len(v)))
		for _, inner := range v {
			e.writeByte(byte(len(inner)))
			for _, elem := range inner {
				e.writeValue(elem)
			}
		}
	case []any:
		if v == nil {
			e.writeByte(fuzzTagNilList)
			return
		}
		e.writeByte(fuzzTagList)
		e.writeByte(byte(len(v)))
		for _, item := range v {
			e.writeValue(item)
		}
	case map[string]any:
		if v == nil {
			e.writeByte(fuzzTagNilMap)
			return
		}
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		e.writeByte(fuzzTagMap)
		e.writeByte(byte(len(keys)))
		for _, k := range keys {
			e.writeString(k)
			e.writeValue(v[k])
		}
	case int:
		e.writeByte(fuzzTagInt)
		e.writeUint64(uint64(int64(v)))
	case uint:
		e.writeByte(fuzzTagUint)
		e.writeUint64(uint64(v))
	case testFuzzOther:
		e.writeByte(fuzzTagOther)
		e.writeString(v.S)
		e.writeByte(byte(v.N))
	default:
		panic("seed encoder does not support " + reflect.TypeOf(v).String())
	}
}

func encodeFuzzSeed(v any) []byte {
	e := &seedEncoder{}
	e.writeValue(v)
	return e.buf
}

func safeEncodeFuzzSeed(v any) (seed []byte, ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	return encodeFuzzSeed(v), true
}

type fuzzTreeReader struct {
	data  []byte
	pos   int
	depth int
}

func (r *fuzzTreeReader) readByte() byte {
	if r.pos >= len(r.data) {
		return 0
	}
	b := r.data[r.pos]
	r.pos++
	return b
}

func (r *fuzzTreeReader) readUint64() uint64 {
	var v uint64
	for i := 0; i < 8; i++ {
		v = v<<8 | uint64(r.readByte())
	}
	return v
}

func (r *fuzzTreeReader) readUint32() uint32 {
	var v uint32
	for i := 0; i < 4; i++ {
		v = v<<8 | uint32(r.readByte())
	}
	return v
}

func (r *fuzzTreeReader) readString() string {
	n := int(r.readByte())
	if n == 0xff {
		n = int(r.readUint32())
	}
	rem := len(r.data) - r.pos
	if n > rem {
		n = rem
	}
	if n < 0 {
		n = 0
	}
	s := string(r.data[r.pos : r.pos+n])
	r.pos += n
	return s
}

func (r *fuzzTreeReader) readCount() int {
	return int(r.readByte()) % 32
}

func (r *fuzzTreeReader) readOrderedObject(depth int) orderedObject {
	n := r.readCount()
	fields := make([]orderedField, 0, n)
	for i := 0; i < n; i++ {
		key := r.readString()
		value := r.readValue(depth + 1)
		fields = append(fields, orderedField{key: key, value: value})
	}
	return orderedObject{fields: fields}
}

func (r *fuzzTreeReader) readValue(depth int) any {
	if depth > 2000 {
		return nil
	}
	tag := r.readByte() % 17
	switch tag {
	case fuzzTagNil:
		return nil
	case fuzzTagBool:
		return r.readByte() != 0
	case fuzzTagString:
		return r.readString()
	case fuzzTagNumber:
		return json.Number(r.readString())
	case fuzzTagInt64:
		return int64(r.readUint64())
	case fuzzTagFloat64:
		return math.Float64frombits(r.readUint64())
	case fuzzTagFloat32:
		return math.Float32frombits(uint32(r.readUint64() >> 32))
	case fuzzTagOrderedObject:
		return r.readOrderedObject(depth)
	case fuzzTagObjectSlice:
		n := r.readCount()
		out := make([]orderedObject, n)
		for i := range out {
			out[i] = r.readOrderedObject(depth + 1)
		}
		return out
	case fuzzTagNestedAnySlice:
		n := r.readCount()
		out := make([][]any, n)
		for i := range out {
			m := r.readCount()
			inner := make([]any, m)
			for j := range inner {
				inner[j] = r.readValue(depth + 1)
			}
			out[i] = inner
		}
		return out
	case fuzzTagList:
		n := r.readCount()
		items := make([]any, 0, n)
		for i := 0; i < n; i++ {
			items = append(items, r.readValue(depth+1))
		}
		return items
	case fuzzTagNilList:
		return []any(nil)
	case fuzzTagMap:
		n := r.readCount()
		m := make(map[string]any, n)
		for i := 0; i < n; i++ {
			key := r.readString()
			m[key] = r.readValue(depth + 1)
		}
		return m
	case fuzzTagNilMap:
		return map[string]any(nil)
	case fuzzTagInt:
		return int(int64(r.readUint64()))
	case fuzzTagUint:
		return uint(r.readUint64())
	case fuzzTagOther:
		s := r.readString()
		n := int(r.readByte())
		return testFuzzOther{S: s, N: n}
	}
	return nil
}

func equalSeedTree(a, b any) bool {
	switch a := a.(type) {
	case nil:
		return b == nil
	case bool:
		bb, ok := b.(bool)
		return ok && a == bb
	case string:
		bb, ok := b.(string)
		return ok && a == bb
	case json.Number:
		bb, ok := b.(json.Number)
		return ok && a == bb
	case int:
		bb, ok := b.(int)
		return ok && a == bb
	case int64:
		bb, ok := b.(int64)
		return ok && a == bb
	case uint:
		bb, ok := b.(uint)
		return ok && a == bb
	case float64:
		bb, ok := b.(float64)
		return ok && math.Float64bits(a) == math.Float64bits(bb)
	case float32:
		bb, ok := b.(float32)
		return ok && math.Float32bits(a) == math.Float32bits(bb)
	case testFuzzOther:
		bb, ok := b.(testFuzzOther)
		return ok && a == bb
	case orderedObject:
		bb, ok := b.(orderedObject)
		if !ok || len(a.fields) != len(bb.fields) {
			return false
		}
		for i := range a.fields {
			if a.fields[i].key != bb.fields[i].key || !equalSeedTree(a.fields[i].value, bb.fields[i].value) {
				return false
			}
		}
		return true
	case []any:
		bb, ok := b.([]any)
		if !ok || (a == nil) != (bb == nil) || len(a) != len(bb) {
			return false
		}
		for i := range a {
			if !equalSeedTree(a[i], bb[i]) {
				return false
			}
		}
		return true
	case []orderedObject:
		bb, ok := b.([]orderedObject)
		if !ok || (a == nil) != (bb == nil) || len(a) != len(bb) {
			return false
		}
		for i := range a {
			if !equalSeedTree(a[i], bb[i]) {
				return false
			}
		}
		return true
	case [][]any:
		bb, ok := b.([][]any)
		if !ok || (a == nil) != (bb == nil) || len(a) != len(bb) {
			return false
		}
		for i := range a {
			if (a[i] == nil) != (bb[i] == nil) || !equalSeedTree(any(a[i]), any(bb[i])) {
				return false
			}
		}
		return true
	case map[string]any:
		bb, ok := b.(map[string]any)
		if !ok || (a == nil) != (bb == nil) || len(a) != len(bb) {
			return false
		}
		for k, av := range a {
			bv, ok := bb[k]
			if !ok || !equalSeedTree(av, bv) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func TestFuzzSeedRoundTrip(t *testing.T) {
	encoded := 0
	for _, tc := range handcraftedDataCases() {
		seed, ok := safeEncodeFuzzSeed(tc.data)
		if !ok {
			continue
		}
		encoded++
		r := &fuzzTreeReader{data: seed}
		got := r.readValue(0)
		if r.pos != len(seed) {
			t.Fatalf("%s: seed reader consumed %d of %d bytes", tc.name, r.pos, len(seed))
		}
		if !equalSeedTree(tc.data, got) {
			t.Fatalf("%s: seed round trip mismatch:\n got: %#v\nwant: %#v", tc.name, got, tc.data)
		}
	}
	if encoded == 0 {
		t.Fatal("no encodable seed cases")
	}
}

func fuzzErrors(data []byte) []*graphQLError {
	if len(data) == 0 {
		return []*graphQLError{{Message: ""}}
	}
	first := &graphQLError{Message: string(data)}
	switch data[0] % 4 {
	case 0:
	case 1:
		first.Path = []any{"field", 0, "child", 2}
	case 2:
		first.Path = []any{string(data), int(data[0])}
		first.Extensions = map[string]any{"code": "BAD", "raw": string(data)}
	case 3:
		first.Path = []any{}
		first.Extensions = map[string]any{"code": string(data), "n": json.Number(string(data[1:]))}
	}
	errs := []*graphQLError{first}
	if len(data) > 1 {
		errs = append(errs, &graphQLError{
			Message:    string(data[1:]),
			Path:       []any{int(data[1]), "x"},
			Extensions: map[string]any{"z": string(data[:1]), "a": string(data)},
		})
	}
	if len(data) > 2 && data[2]%2 == 0 {
		errs = append(errs, &graphQLError{Message: "third", Extensions: map[string]any{}})
	}
	return errs
}

func FuzzExecutionResponseJSON(f *testing.F) {
	for _, tc := range handcraftedDataCases() {
		seed, ok := safeEncodeFuzzSeed(tc.data)
		if !ok {
			continue
		}
		f.Add(seed, false)
		f.Add(seed, true)
	}
	f.Fuzz(func(t *testing.T, data []byte, withErrors bool) {
		r := &fuzzTreeReader{data: data}
		tree := r.readValue(0)
		var errs []*graphQLError
		if withErrors {
			errs = fuzzErrors(data)
		}
		resp := executionResponse{data: tree, errors: errs}
		got, gotErr := appendExecutionResponse(nil, resp)
		want, wantErr := json.Marshal(toReferenceResponse(resp))
		if (gotErr == nil) != (wantErr == nil) {
			t.Fatalf("error presence mismatch: new=%v reference=%v (data=%x, withErrors=%v)", gotErr, wantErr, data, withErrors)
		}
		if gotErr == nil && !bytes.Equal(normalizeForComparison(got), normalizeForComparison(want)) {
			t.Fatalf("JSON mismatch:\nnew: %s\nref: %s\ndata=%x withErrors=%v", got, want, data, withErrors)
		}
		if withErrors {
			gotBody, gotErr := appendErrorResponse(nil, errorResponse{Errors: errs})
			wantBody, wantErr := json.Marshal(errorResponse{Errors: errs})
			if (gotErr == nil) != (wantErr == nil) {
				t.Fatalf("error response presence mismatch: new=%v reference=%v (data=%x)", gotErr, wantErr, data)
			}
			if gotErr == nil && !bytes.Equal(normalizeForComparison(gotBody), normalizeForComparison(wantBody)) {
				t.Fatalf("error response mismatch:\nnew: %s\nref: %s\ndata=%x", gotBody, wantBody, data)
			}
		}
	})
}
