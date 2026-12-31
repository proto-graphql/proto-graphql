package proptest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
)

type response struct {
	hasData bool
	data    any
	errors  []failure
}

// decodeResponse parses a response body, keeping the order of object fields.
func decodeResponse(body []byte) (*response, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	decoded, err := decodeOrdered(dec)
	if err != nil {
		return nil, err
	}
	object, ok := decoded.(orderedObject)
	if !ok {
		return nil, errors.New("response is not an object")
	}
	out := &response{}
	for _, m := range object {
		switch m.key {
		case "data":
			out.hasData, out.data = true, m.value
		case "errors":
			items, _ := m.value.([]any)
			for _, item := range items {
				out.errors = append(out.errors, decodeError(item))
			}
		}
	}
	return out, nil
}

func decodeOrdered(dec *json.Decoder) (any, error) {
	token, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		out := orderedObject{}
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return nil, err
			}
			value, err := decodeOrdered(dec)
			if err != nil {
				return nil, err
			}
			out = append(out, objectMember{key: key.(string), value: value})
		}
		_, err := dec.Token()
		return out, err
	case json.Delim('['):
		out := []any{}
		for dec.More() {
			value, err := decodeOrdered(dec)
			if err != nil {
				return nil, err
			}
			out = append(out, value)
		}
		_, err := dec.Token()
		return out, err
	default:
		return token, nil
	}
}

func decodeError(v any) failure {
	var out failure
	var message string
	object, _ := v.(orderedObject)
	for _, m := range object {
		switch m.key {
		case "message":
			message, _ = m.value.(string)
		case "path":
			elements, _ := m.value.([]any)
			for _, element := range elements {
				out.path += "/" + fmt.Sprint(element)
			}
		case "extensions":
			extensions, _ := m.value.(orderedObject)
			for _, extension := range extensions {
				if extension.key == "code" {
					out.code, _ = extension.value.(string)
				}
			}
		}
	}
	if out.code != "" {
		out.message = message
	}
	return out
}

// compareResponse returns an error when got does not match the expected data
// and null positions.
func compareResponse(got *response, data any, nulls []nullPosition) error {
	if !got.hasData {
		return errors.New("the runtime rejected a valid query")
	}
	if err := compareValue(got.data, data, ""); err != nil {
		return err
	}
	if len(got.errors) != len(nulls) {
		return fmt.Errorf("got %d errors %v, want %d for %v", len(got.errors), got.errors, len(nulls), nulls)
	}
	for i, err := range got.errors {
		// Any failure that nulled the position is accepted: the runtime does
		// not call the RPCs below a position that a shallower failure already
		// nulled, so it cannot always report the first one in response order.
		if !slices.ContainsFunc(nulls[i].causes, err.same) {
			return fmt.Errorf("errors[%d] is %v, want one of %v, which null %q", i, err, nulls[i].causes, nulls[i].path)
		}
	}
	return nil
}

func compareValue(got, want any, path string) error {
	mismatch := func() error { return fmt.Errorf("data%s is %v, want %v", path, got, want) }
	switch want := want.(type) {
	case orderedObject:
		object, ok := got.(orderedObject)
		if !ok || len(object) != len(want) {
			return mismatch()
		}
		for i, m := range want {
			if object[i].key != m.key {
				return mismatch()
			}
			if err := compareValue(object[i].value, m.value, path+"/"+m.key); err != nil {
				return err
			}
		}
	case []any:
		list, ok := got.([]any)
		if !ok || len(list) != len(want) {
			return mismatch()
		}
		for i := range want {
			if err := compareValue(list[i], want[i], path+"/"+strconv.Itoa(i)); err != nil {
				return err
			}
		}
	case json.Number:
		number, ok := got.(json.Number)
		if !ok || !sameNumber(number, want) {
			return mismatch()
		}
	default:
		if got != want {
			return mismatch()
		}
	}
	return nil
}

func sameNumber(a, b json.Number) bool {
	x, ok1 := new(big.Rat).SetString(a.String())
	y, ok2 := new(big.Rat).SetString(b.String())
	return ok1 && ok2 && x.Cmp(y) == 0
}

func (o orderedObject) String() string {
	parts := make([]string, len(o))
	for i, m := range o {
		parts[i] = fmt.Sprintf("%s:%v", m.key, m.value)
	}
	return "{" + strings.Join(parts, " ") + "}"
}
