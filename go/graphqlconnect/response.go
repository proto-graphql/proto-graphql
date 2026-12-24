package graphqlconnect

import (
	"bytes"
	"encoding/json"
)

type graphQLError struct {
	Message    string         `json:"message"`
	Path       []any          `json:"path,omitempty"`
	Extensions map[string]any `json:"extensions,omitempty"`
}

type orderedField struct {
	key   string
	value any
}

type orderedObject struct {
	fields []orderedField
}

func (o orderedObject) MarshalJSON() ([]byte, error) {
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

type executionResponse struct {
	data   any
	errors []*graphQLError
}

func (r executionResponse) MarshalJSON() ([]byte, error) {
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

type errorResponse struct {
	Errors []*graphQLError `json:"errors"`
}
