package graphqlconnect

import (
	"net/http"
	"reflect"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// ServeMux is the subset of *http.ServeMux that Mount needs.
type ServeMux interface {
	Handle(pattern string, handler http.Handler)
}

// Option configures NewHandler and Mount.
type Option interface {
	apply(*options)
}

type options struct {
	scalars         []scalarOption
	queryCacheSizes []int
}

type scalarOption struct {
	name  string
	codec ScalarCodec
}

func (o *options) apply(opts []Option) {
	for _, opt := range opts {
		if opt != nil {
			opt.apply(o)
		}
	}
}

type optionFunc func(*options)

func (f optionFunc) apply(o *options) { f(o) }

// WithScalar registers the codec of a custom scalar.
func WithScalar(name string, codec ScalarCodec) Option {
	return optionFunc(func(o *options) {
		o.scalars = append(o.scalars, scalarOption{name: name, codec: codec})
	})
}

// WithQueryCacheSize sets the limit, in estimated bytes, on the memory held
// by the query documents cached by one handler. The estimate counts each query
// string and the memory of its parsed AST document, including slice backing
// arrays and allocator overhead. The default is 16 MiB (16 << 20).
//
// A document heavier than 1/16 of the limit is not cached; a small limit
// therefore leaves most queries uncached. A size of 0 disables the cache. A
// negative size is an error when the handler is built, and passing the option
// more than once is an error.
func WithQueryCacheSize(bytes int) Option {
	return optionFunc(func(o *options) {
		o.queryCacheSizes = append(o.queryCacheSizes, bytes)
	})
}

// ScalarCodec converts values of one custom scalar between protobuf and GraphQL.
//
// A codec is called concurrently from multiple goroutines, so implementations
// must be safe for concurrent use. For a field of a wrapper message type such
// as google.protobuf.Int64Value, fd and the value are those of the wrapper's
// inner value field.
//
// Encode must return a value that encoding/json can marshal. Decode must return
// a protoreflect.Value whose kind and message type match fd; an empty value or
// a value of another type is reported as an error on the field. A panic in a
// codec is propagated to the HTTP handler goroutine like a panic in an RPC
// handler.
type ScalarCodec interface {
	// Encode converts a protobuf field value to a value that encoding/json can marshal.
	Encode(fd protoreflect.FieldDescriptor, v protoreflect.Value) (any, error)
	// Decode converts a GraphQL input value to a protobuf value for fd.
	// v is one of: string, bool, json.Number, []any, map[string]any. It is never nil.
	// The returned value must match fd's proto kind and message type.
	Decode(fd protoreflect.FieldDescriptor, v any) (protoreflect.Value, error)
}

func isNilCodec(codec ScalarCodec) bool {
	if codec == nil {
		return true
	}
	rv := reflect.ValueOf(codec)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}
