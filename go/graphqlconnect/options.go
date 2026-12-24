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
	scalars []scalarOption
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

// ScalarCodec converts values of one custom scalar between protobuf and GraphQL.
type ScalarCodec interface {
	// Encode converts a protobuf field value to a value that encoding/json can marshal.
	Encode(fd protoreflect.FieldDescriptor, v protoreflect.Value) (any, error)
	// Decode converts a GraphQL input value to a protobuf value for fd.
	// v is one of: string, bool, json.Number, []any, map[string]any. It is never nil.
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
