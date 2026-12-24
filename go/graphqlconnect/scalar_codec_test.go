package graphqlconnect_test

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	itemsv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1/itemsv1connect"
)

func itemField(name string) protoreflect.FieldDescriptor {
	return itemsv1.File_items_v1_items_proto.Messages().ByName("Item").Fields().ByName(protoreflect.Name(name))
}

func TestInt64StringCodec(t *testing.T) {
	fdI64 := itemField("i64")
	fdU64 := itemField("u64")
	fdS64 := itemField("s64")
	fdFx64 := itemField("fx64")
	fdSfx64 := itemField("sfx64")

	encodeCases := []struct {
		name string
		fd   protoreflect.FieldDescriptor
		val  protoreflect.Value
		want string
	}{
		{"int64 min", fdI64, protoreflect.ValueOfInt64(math.MinInt64), "-9223372036854775808"},
		{"int64 max", fdI64, protoreflect.ValueOfInt64(math.MaxInt64), "9223372036854775807"},
		{"uint64 max", fdU64, protoreflect.ValueOfUint64(math.MaxUint64), "18446744073709551615"},
		{"sint64", fdS64, protoreflect.ValueOfInt64(-42), "-42"},
		{"fixed64", fdFx64, protoreflect.ValueOfUint64(42), "42"},
		{"sfixed64", fdSfx64, protoreflect.ValueOfInt64(-7), "-7"},
	}
	for _, tc := range encodeCases {
		t.Run("encode "+tc.name, func(t *testing.T) {
			got, err := graphqlconnect.Int64String.Encode(tc.fd, tc.val)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			if got != tc.want {
				t.Fatalf("Encode = %v, want %s", got, tc.want)
			}
			back, err := graphqlconnect.Int64String.Decode(tc.fd, tc.want)
			if err != nil {
				t.Fatalf("Decode(%q): %v", tc.want, err)
			}
			switch tc.fd.Kind() {
			case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
				if back.Uint() != tc.val.Uint() {
					t.Fatalf("roundtrip = %d, want %d", back.Uint(), tc.val.Uint())
				}
			default:
				if back.Int() != tc.val.Int() {
					t.Fatalf("roundtrip = %d, want %d", back.Int(), tc.val.Int())
				}
			}
		})
	}

	if v, err := graphqlconnect.Int64String.Decode(fdI64, json.Number("-5")); err != nil || v.Int() != -5 {
		t.Fatalf("Decode(json.Number) = %v, %v", v, err)
	}
	if v, err := graphqlconnect.Int64String.Decode(fdU64, json.Number("18446744073709551615")); err != nil || v.Uint() != math.MaxUint64 {
		t.Fatalf("Decode(json.Number uint) = %v, %v", v, err)
	}

	invalidDecode := []struct {
		name string
		fd   protoreflect.FieldDescriptor
		val  any
	}{
		{"empty string", fdI64, ""},
		{"not integer", fdI64, "1.5"},
		{"not decimal", fdI64, "abc"},
		{"signed overflow high", fdI64, "9223372036854775808"},
		{"signed overflow low", fdI64, "-9223372036854775809"},
		{"negative unsigned", fdU64, "-1"},
		{"unsigned overflow", fdU64, "18446744073709551616"},
		{"json number fraction", fdI64, json.Number("1.5")},
		{"bool", fdI64, true},
		{"array", fdI64, []any{"1"}},
	}
	for _, tc := range invalidDecode {
		t.Run("invalid decode "+tc.name, func(t *testing.T) {
			if _, err := graphqlconnect.Int64String.Decode(tc.fd, tc.val); err == nil {
				t.Fatalf("Decode(%v) succeeded", tc.val)
			}
		})
	}

	for _, fd := range []protoreflect.FieldDescriptor{itemField("i32"), itemField("by"), itemField("ts"), itemField("s")} {
		if _, err := graphqlconnect.Int64String.Encode(fd, protoreflect.ValueOfInt64(1)); err == nil {
			t.Fatalf("Encode on %s succeeded", fd.FullName())
		}
		if _, err := graphqlconnect.Int64String.Decode(fd, "1"); err == nil {
			t.Fatalf("Decode on %s succeeded", fd.FullName())
		}
	}
}

func TestByteBase64Codec(t *testing.T) {
	fd := itemField("by")
	for _, tc := range []struct {
		name string
		in   []byte
		want string
	}{
		{"empty", []byte{}, ""},
		{"binary", []byte{0, 1, 2, 255}, "AAEC/w=="},
		{"hello", []byte("hello"), "aGVsbG8="},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := graphqlconnect.ByteBase64.Encode(fd, protoreflect.ValueOfBytes(tc.in))
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			if got != tc.want {
				t.Fatalf("Encode = %v, want %s", got, tc.want)
			}
			back, err := graphqlconnect.ByteBase64.Decode(fd, tc.want)
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if string(back.Bytes()) != string(tc.in) {
				t.Fatalf("roundtrip = %x, want %x", back.Bytes(), tc.in)
			}
		})
	}

	for _, bad := range []any{"AAEC/w", "AAEC_w==", "!!!!", "AAEC/w== ", json.Number("1"), true, []any{"AAEC/w=="}} {
		if _, err := graphqlconnect.ByteBase64.Decode(fd, bad); err == nil {
			t.Fatalf("Decode(%v) succeeded", bad)
		}
	}
	for _, other := range []protoreflect.FieldDescriptor{itemField("i64"), itemField("s"), itemField("ts")} {
		if _, err := graphqlconnect.ByteBase64.Encode(other, protoreflect.ValueOfBytes([]byte{1})); err == nil {
			t.Fatalf("Encode on %s succeeded", other.FullName())
		}
		if _, err := graphqlconnect.ByteBase64.Decode(other, "AQ=="); err == nil {
			t.Fatalf("Decode on %s succeeded", other.FullName())
		}
	}
}

func TestDateTimeISO8601Codec(t *testing.T) {
	fd := itemField("ts")

	encodeCases := []struct {
		name    string
		seconds int64
		nanos   int32
		want    string
	}{
		{"epoch", 0, 0, "1970-01-01T00:00:00Z"},
		{"zero nanos", 1700000000, 0, "2023-11-14T22:13:20Z"},
		{"one nano", 1700000000, 1, "2023-11-14T22:13:20.000000001Z"},
		{"trailing zeros trimmed", 1700000000, 120000000, "2023-11-14T22:13:20.12Z"},
		{"full nanos", 1700000000, 123456789, "2023-11-14T22:13:20.123456789Z"},
		{"minimum", -62135596800, 0, "0001-01-01T00:00:00Z"},
		{"maximum", 253402300799, 999999999, "9999-12-31T23:59:59.999999999Z"},
	}
	for _, tc := range encodeCases {
		t.Run("encode "+tc.name, func(t *testing.T) {
			msg := &timestamppb.Timestamp{Seconds: tc.seconds, Nanos: tc.nanos}
			got, err := graphqlconnect.DateTimeISO8601.Encode(fd, protoreflect.ValueOfMessage(msg.ProtoReflect()))
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			if got != tc.want {
				t.Fatalf("Encode = %v, want %s", got, tc.want)
			}
			back, err := graphqlconnect.DateTimeISO8601.Decode(fd, tc.want)
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			seconds, nanos := timestampParts(t, back)
			if seconds != tc.seconds || nanos != int64(tc.nanos) {
				t.Fatalf("roundtrip = (%d, %d), want (%d, %d)", seconds, nanos, tc.seconds, tc.nanos)
			}
		})
	}

	t.Run("decode with offset", func(t *testing.T) {
		val, err := graphqlconnect.DateTimeISO8601.Decode(fd, "2023-11-14T23:13:20.5+01:00")
		if err != nil {
			t.Fatalf("Decode: %v", err)
		}
		seconds, nanos := timestampParts(t, val)
		if seconds != 1700000000 || nanos != 500000000 {
			t.Fatalf("decoded = (%d, %d)", seconds, nanos)
		}
	})

	invalidEncode := []struct {
		name    string
		seconds int64
		nanos   int32
	}{
		{"seconds low", -62135596801, 0},
		{"seconds high", 253402300800, 0},
		{"nanos high", 0, 1000000000},
		{"nanos negative", 0, -1},
	}
	for _, tc := range invalidEncode {
		t.Run("invalid encode "+tc.name, func(t *testing.T) {
			msg := &timestamppb.Timestamp{Seconds: tc.seconds, Nanos: tc.nanos}
			if _, err := graphqlconnect.DateTimeISO8601.Encode(fd, protoreflect.ValueOfMessage(msg.ProtoReflect())); err == nil {
				t.Fatalf("Encode(%d, %d) succeeded", tc.seconds, tc.nanos)
			}
		})
	}

	for _, bad := range []any{
		"not-a-time",
		"2023-11-14T22:13:20",
		"2023-11-14T2:13:20Z",
		"2023-11-14T22:13:20,5Z",
		"2023-11-14T22:13:20.1234567890Z",
		"2023-13-01T00:00:00Z",
		"0000-01-01T00:00:00Z",
		"9999-12-31T23:59:59-01:00",
		"0001-01-01T00:00:00+01:00",
		true,
		json.Number("1"),
		[]any{"2023-11-14T22:13:20Z"},
	} {
		if _, err := graphqlconnect.DateTimeISO8601.Decode(fd, bad); err == nil {
			t.Fatalf("Decode(%v) succeeded", bad)
		}
	}
	for _, other := range []protoreflect.FieldDescriptor{itemField("i64"), itemField("by"), itemField("s")} {
		msg := &timestamppb.Timestamp{Seconds: 1}
		if _, err := graphqlconnect.DateTimeISO8601.Encode(other, protoreflect.ValueOfMessage(msg.ProtoReflect())); err == nil {
			t.Fatalf("Encode on %s succeeded", other.FullName())
		}
		if _, err := graphqlconnect.DateTimeISO8601.Decode(other, "2023-11-14T22:13:20Z"); err == nil {
			t.Fatalf("Decode on %s succeeded", other.FullName())
		}
	}
}

func timestampParts(t *testing.T, v protoreflect.Value) (int64, int64) {
	t.Helper()
	msg := v.Message()
	secondsFD := msg.Descriptor().Fields().ByName("seconds")
	nanosFD := msg.Descriptor().Fields().ByName("nanos")
	if secondsFD == nil || nanosFD == nil {
		t.Fatal("timestamp message missing seconds/nanos")
	}
	return msg.Get(secondsFD).Int(), msg.Get(nanosFD).Int()
}

func TestCodecReturnValidation(t *testing.T) {
	t.Run("decode wrong int width", func(t *testing.T) {
		codec := funcCodec{
			encode: func(protoreflect.FieldDescriptor, protoreflect.Value) (any, error) { return "0", nil },
			decode: func(protoreflect.FieldDescriptor, any) (protoreflect.Value, error) {
				return protoreflect.ValueOfInt32(1), nil
			},
		}
		svc := &testService{}
		h := buildHandler(t, svc, nil, optionsWithInt64(codec))
		resp := doGraphQL(t, h, `{ previewItem(id: "x", i64: "1") { item { id } } }`, nil, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(svc.previewRequests) != 0 {
			t.Fatalf("RPC called despite invalid codec value")
		}
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil || !strings.Contains(resp.Errors[0].Message, "invalid value") {
			t.Fatalf("errors = %+v", resp.Errors)
		}
	})

	t.Run("decode empty value", func(t *testing.T) {
		codec := funcCodec{
			encode: func(protoreflect.FieldDescriptor, protoreflect.Value) (any, error) { return "0", nil },
			decode: func(protoreflect.FieldDescriptor, any) (protoreflect.Value, error) {
				return protoreflect.Value{}, nil
			},
		}
		svc := &testService{}
		h := buildHandler(t, svc, nil, optionsWithInt64(codec))
		resp := doGraphQL(t, h, `{ previewItem(id: "x", i64: "1") { item { id } } }`, nil, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(svc.previewRequests) != 0 || len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil {
			t.Fatalf("requests=%d errors=%+v", len(svc.previewRequests), resp.Errors)
		}
	})

	t.Run("decode wrapper inner wrong width", func(t *testing.T) {
		codec := funcCodec{
			encode: func(protoreflect.FieldDescriptor, protoreflect.Value) (any, error) { return "0", nil },
			decode: func(protoreflect.FieldDescriptor, any) (protoreflect.Value, error) {
				return protoreflect.ValueOfInt32(1), nil
			},
		}
		svc := &testService{}
		h := buildHandler(t, svc, nil, optionsWithInt64(codec))
		resp := doGraphQL(t, h, `{ previewItem(id: "x", wI64: "1") { item { id } } }`, nil, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(svc.previewRequests) != 0 || len(resp.Errors) != 1 {
			t.Fatalf("requests=%d errors=%+v", len(svc.previewRequests), resp.Errors)
		}
	})

	t.Run("decode wrong message type", func(t *testing.T) {
		codec := funcCodec{
			encode: func(protoreflect.FieldDescriptor, protoreflect.Value) (any, error) { return "", nil },
			decode: func(protoreflect.FieldDescriptor, any) (protoreflect.Value, error) {
				return protoreflect.ValueOfMessage((&itemsv1.Item{}).ProtoReflect()), nil
			},
		}
		svc := &testService{}
		h := buildHandler(t, svc, nil, optionsWithDateTime(codec))
		resp := doGraphQL(t, h, `{ previewItem(id: "x", ts: "2023-11-14T22:13:20Z") { item { id } } }`, nil, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(svc.previewRequests) != 0 || len(resp.Errors) != 1 {
			t.Fatalf("requests=%d errors=%+v", len(svc.previewRequests), resp.Errors)
		}
	})

	t.Run("encode unencodable value is a field error in mutation", func(t *testing.T) {
		codec := funcCodec{
			encode: func(protoreflect.FieldDescriptor, protoreflect.Value) (any, error) {
				return make(chan int), nil
			},
			decode: func(fd protoreflect.FieldDescriptor, v any) (protoreflect.Value, error) {
				return graphqlconnect.Int64String.Decode(fd, v)
			},
		}
		svc := &testService{
			createItem: func(_ context.Context, req *itemsv1.CreateItemRequest) (*itemsv1.CreateItemResponse, error) {
				return &itemsv1.CreateItemResponse{Item: &itemsv1.Item{
					Id:   req.GetId(),
					WI64: wrapperspb.Int64(1),
				}}, nil
			},
		}
		server := connect.NewServer()
		itemsv1connect.RegisterItemServiceHandler(server, svc)
		h, err := graphqlconnect.NewHandler(server, itemsv1graphqlconnectItemSubgraph(), optionsWithInt64(codec)...)
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}
		resp := doGraphQL(t, h, `mutation {
			a: createItem(input: { id: "a" }) { item { id wI64 } }
			b: createItem(input: { id: "b" }) { item { id } }
		}`, nil, nil)
		if resp.Status != http.StatusOK {
			t.Fatalf("status = %d, body=%s", resp.Status, resp.Body)
		}
		assertJSONDataOnly(t, resp, `{"a": {"item": {"id": "a", "wI64": null}}, "b": {"item": {"id": "b"}}}`)
		if len(svc.createRequests) != 2 {
			t.Fatalf("create requests = %d, want 2", len(svc.createRequests))
		}
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil {
			t.Fatalf("errors = %+v", resp.Errors)
		}
		if got := pathStrings(resp.Errors[0].Path); len(got) != 3 || got[0] != "a" || got[1] != "item" || got[2] != "wI64" {
			t.Fatalf("path = %v", got)
		}
	})

	t.Run("encode panic propagates", func(t *testing.T) {
		codec := funcCodec{
			encode: func(protoreflect.FieldDescriptor, protoreflect.Value) (any, error) {
				panic("encode panic")
			},
			decode: func(protoreflect.FieldDescriptor, any) (protoreflect.Value, error) {
				return protoreflect.ValueOfInt64(0), nil
			},
		}
		svc := &testService{
			getItem: func(context.Context, *itemsv1.GetItemRequest) (*itemsv1.GetItemResponse, error) {
				return &itemsv1.GetItemResponse{Item: &itemsv1.Item{Id: "x", WI64: wrapperspb.Int64(1)}}, nil
			},
		}
		server := connect.NewServer()
		itemsv1connect.RegisterItemServiceHandler(server, svc)
		h, err := graphqlconnect.NewHandler(server, itemsv1graphqlconnectItemSubgraph(), optionsWithInt64(codec)...)
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}
		recovered := callHandlerRecover(t, h, `{ item(id: "x") { id wI64 } }`)
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "encode panic") || !strings.Contains(err.Error(), "goroutine") {
			t.Fatalf("recovered = %v, want encode panic with stack", recovered)
		}
	})

	t.Run("decode panic propagates before RPC", func(t *testing.T) {
		codec := funcCodec{
			encode: func(protoreflect.FieldDescriptor, protoreflect.Value) (any, error) { return "0", nil },
			decode: func(protoreflect.FieldDescriptor, any) (protoreflect.Value, error) {
				panic("decode panic")
			},
		}
		svc := &testService{}
		server := connect.NewServer()
		itemsv1connect.RegisterItemServiceHandler(server, svc)
		h, err := graphqlconnect.NewHandler(server, itemsv1graphqlconnectItemSubgraph(), optionsWithInt64(codec)...)
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}
		recovered := callHandlerRecover(t, h, `{ previewItem(id: "x", i64: "1") { item { id } } }`)
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "decode panic") {
			t.Fatalf("recovered = %v, want decode panic", recovered)
		}
		if len(svc.previewRequests) != 0 {
			t.Fatalf("RPC called despite decode panic")
		}
	})
}
