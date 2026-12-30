//go:build go1.27

package graphqlconnect

import "reflect"

// Go 1.27 encoding/json wraps errors from MarshalJSON with pointer types.
var (
	orderedObjectMarshalerType     = reflect.TypeOf(&orderedObject{})
	executionResponseMarshalerType = reflect.TypeOf(&executionResponse{})
)

// Go 1.27 encoding/json replaces each invalid UTF-8 byte with a literal U+FFFD.
const invalidUTF8Replacement = "\ufffd"
