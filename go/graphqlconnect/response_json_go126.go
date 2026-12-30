//go:build !go1.27

package graphqlconnect

import "reflect"

// Go 1.26 encoding/json wraps errors from MarshalJSON with value types.
var (
	orderedObjectMarshalerType     = reflect.TypeOf(orderedObject{})
	executionResponseMarshalerType = reflect.TypeOf(executionResponse{})
)

// Go 1.26 encoding/json escapes each invalid UTF-8 byte as \ufffd.
const invalidUTF8Replacement = `\ufffd`
