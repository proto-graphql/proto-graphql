package graphqlconnect

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"

	"github.com/vektah/gqlparser/v2/ast"
)

// coerceVariables checks the request variables against the operation's variable
// definitions and returns canonical values for execution.
func coerceVariables(schema *ast.Schema, op *ast.OperationDefinition, provided map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(op.VariableDefinitions))
	for _, vd := range op.VariableDefinitions {
		name := vd.Variable
		raw, ok := provided[name]
		if !ok {
			if vd.DefaultValue != nil {
				val, err := evalLiteralValue(vd.DefaultValue)
				if err != nil {
					return nil, fmt.Errorf("variable $%s: %w", name, err)
				}
				coerced, err := coerceVariableValue(schema, vd.Type, val, "variable $"+name)
				if err != nil {
					return nil, err
				}
				out[name] = coerced
				continue
			}
			if vd.Type.NonNull {
				return nil, fmt.Errorf("variable $%s: must be defined", name)
			}
			continue
		}
		coerced, err := coerceVariableValue(schema, vd.Type, raw, "variable $"+name)
		if err != nil {
			return nil, err
		}
		out[name] = coerced
	}
	return out, nil
}

func coerceVariableValue(schema *ast.Schema, typ *ast.Type, raw any, path string) (any, error) {
	if raw == nil {
		if typ.NonNull {
			return nil, fmt.Errorf("%s: must not be null", path)
		}
		return nil, nil
	}
	if typ.Elem != nil {
		items, ok := raw.([]any)
		if !ok {
			val, err := coerceVariableValue(schema, typ.Elem, raw, path)
			if err != nil {
				return nil, err
			}
			return []any{val}, nil
		}
		out := make([]any, len(items))
		for i, item := range items {
			val, err := coerceVariableValue(schema, typ.Elem, item, fmt.Sprintf("%s[%d]", path, i))
			if err != nil {
				return nil, err
			}
			out[i] = val
		}
		return out, nil
	}
	def := schema.Types[typ.NamedType]
	if def == nil {
		return nil, fmt.Errorf("%s: unknown type %q", path, typ.NamedType)
	}
	switch def.Kind {
	case ast.Scalar:
		return coerceScalarVariable(typ.NamedType, raw, path)
	case ast.Enum:
		s, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("%s: expected a %s enum value, got %T", path, def.Name, raw)
		}
		if def.EnumValues.ForName(s) == nil {
			return nil, fmt.Errorf("%s: %q is not a valid value for enum %s", path, s, def.Name)
		}
		return s, nil
	case ast.InputObject:
		m, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: expected an input object %s, got %T", path, def.Name, raw)
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if def.Fields.ForName(k) == nil {
				return nil, fmt.Errorf("%s: unknown field %q on input %s", path, k, def.Name)
			}
		}
		if def.Directives.ForName("oneOf") != nil {
			if len(m) != 1 {
				return nil, fmt.Errorf("%s: OneOf Input Object %s must specify exactly one field, got %d", path, def.Name, len(m))
			}
			for k, v := range m {
				if v == nil {
					return nil, fmt.Errorf("%s.%s: field of OneOf Input Object %s must not be null", path, k, def.Name)
				}
			}
		}
		out := make(map[string]any, len(def.Fields))
		for _, fd := range def.Fields {
			val, ok := m[fd.Name]
			if !ok {
				if fd.DefaultValue != nil {
					defVal, err := evalLiteralValue(fd.DefaultValue)
					if err != nil {
						return nil, fmt.Errorf("%s.%s: %w", path, fd.Name, err)
					}
					coerced, err := coerceVariableValue(schema, fd.Type, defVal, path+"."+fd.Name)
					if err != nil {
						return nil, err
					}
					out[fd.Name] = coerced
					continue
				}
				if fd.Type.NonNull {
					return nil, fmt.Errorf("%s: missing required field %q", path, fd.Name)
				}
				continue
			}
			coerced, err := coerceVariableValue(schema, fd.Type, val, path+"."+fd.Name)
			if err != nil {
				return nil, err
			}
			out[fd.Name] = coerced
		}
		return out, nil
	default:
		return nil, fmt.Errorf("%s: %q is not an input type", path, typ.NamedType)
	}
}

func coerceScalarVariable(name string, raw any, path string) (any, error) {
	switch name {
	case "Int":
		num, ok := raw.(json.Number)
		if !ok {
			return nil, fmt.Errorf("%s: Int must be a JSON number, got %T", path, raw)
		}
		s, err := jsonIntegerString(string(num))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < math.MinInt32 || n > math.MaxInt32 {
			return nil, fmt.Errorf("%s: integer %s is outside the 32-bit signed range", path, s)
		}
		return json.Number(s), nil
	case "Float":
		num, ok := raw.(json.Number)
		if !ok {
			return nil, fmt.Errorf("%s: Float must be a JSON number, got %T", path, raw)
		}
		f, err := strconv.ParseFloat(string(num), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, fmt.Errorf("%s: invalid Float value %q", path, string(num))
		}
		return json.Number(string(num)), nil
	case "String":
		s, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("%s: String must be a JSON string, got %T", path, raw)
		}
		return s, nil
	case "Boolean":
		b, ok := raw.(bool)
		if !ok {
			return nil, fmt.Errorf("%s: Boolean must be a JSON boolean, got %T", path, raw)
		}
		return b, nil
	case "ID":
		switch v := raw.(type) {
		case string:
			return v, nil
		case json.Number:
			s, err := jsonIntegerString(string(v))
			if err != nil {
				return nil, fmt.Errorf("%s: ID must be a string or an integer: %w", path, err)
			}
			n, ok := new(big.Int).SetString(s, 10)
			if !ok {
				return nil, fmt.Errorf("%s: ID integer %q is invalid", path, s)
			}
			return n.String(), nil
		default:
			return nil, fmt.Errorf("%s: ID must be a JSON string or integer, got %T", path, raw)
		}
	default:
		return normalizeInputValue(raw), nil
	}
}

// jsonIntegerString parses a JSON number and returns its canonical decimal
// integer representation when its mathematical value is an integer.
func jsonIntegerString(s string) (string, error) {
	if s == "" {
		return "", errors.New("empty number")
	}
	negative := false
	if s[0] == '-' {
		negative = true
		s = s[1:]
	}
	if s == "" || s[0] == '+' {
		return "", fmt.Errorf("invalid number %q", s)
	}
	mantissa := s
	exp := 0
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		mantissa = s[:i]
		expStr := s[i+1:]
		if expStr == "" {
			return "", fmt.Errorf("invalid exponent in %q", s)
		}
		e, err := strconv.Atoi(expStr)
		if err != nil || e > 10000 || e < -10000 {
			return "", fmt.Errorf("exponent out of range in %q", s)
		}
		exp = e
	}
	intPart := mantissa
	fracPart := ""
	if i := strings.IndexByte(mantissa, '.'); i >= 0 {
		intPart = mantissa[:i]
		fracPart = mantissa[i+1:]
		if fracPart == "" || strings.ContainsRune(fracPart, '.') {
			return "", fmt.Errorf("invalid number %q", s)
		}
	}
	if intPart == "" {
		return "", fmt.Errorf("invalid number %q", s)
	}
	for _, part := range []string{intPart, fracPart} {
		for _, r := range part {
			if r < '0' || r > '9' {
				return "", fmt.Errorf("invalid number %q", s)
			}
		}
	}
	digits := intPart + fracPart
	scale := exp - len(fracPart)
	if scale < 0 {
		drop := -scale
		if drop > len(digits) {
			if strings.Trim(digits, "0") == "" {
				return "0", nil
			}
			return "", fmt.Errorf("%q is not an integer", s)
		}
		dropped := digits[len(digits)-drop:]
		if strings.Trim(dropped, "0") != "" {
			return "", fmt.Errorf("%q is not an integer", s)
		}
		digits = digits[:len(digits)-drop]
		if digits == "" {
			digits = "0"
		}
	} else if scale > 0 {
		if len(digits)+scale > 1000 {
			return "", fmt.Errorf("integer %q is too large", s)
		}
		digits += strings.Repeat("0", scale)
	}
	digits = strings.TrimLeft(digits, "0")
	if digits == "" {
		return "0", nil
	}
	if negative {
		return "-" + digits, nil
	}
	return digits, nil
}

// evalLiteralValue evaluates an AST literal without variables, preserving the
// raw spelling of numbers so custom scalar codecs see the same value as in the
// query text.
func evalLiteralValue(v *ast.Value) (any, error) {
	if v == nil {
		return nil, nil
	}
	switch v.Kind {
	case ast.IntValue, ast.FloatValue:
		return json.Number(v.Raw), nil
	case ast.StringValue, ast.BlockValue, ast.EnumValue:
		return v.Raw, nil
	case ast.BooleanValue:
		b, err := strconv.ParseBool(v.Raw)
		if err != nil {
			return nil, fmt.Errorf("invalid boolean %q", v.Raw)
		}
		return b, nil
	case ast.NullValue:
		return nil, nil
	case ast.ListValue:
		out := make([]any, 0, len(v.Children))
		for _, child := range v.Children {
			val, err := evalLiteralValue(child.Value)
			if err != nil {
				return nil, err
			}
			out = append(out, val)
		}
		return out, nil
	case ast.ObjectValue:
		out := make(map[string]any, len(v.Children))
		for _, child := range v.Children {
			val, err := evalLiteralValue(child.Value)
			if err != nil {
				return nil, err
			}
			out[child.Name] = val
		}
		return out, nil
	case ast.Variable:
		return nil, fmt.Errorf("variable $%s is not allowed in a default value", v.Raw)
	default:
		return nil, fmt.Errorf("unsupported input value kind %d", v.Kind)
	}
}
