package translate

import (
	"regexp"
	"sort"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
)

var (
	graphQLNamePattern = regexp.MustCompile(`^[_A-Za-z][_0-9A-Za-z]*$`)

	// runtimeReservedTypeNames lists the type names the runtime defines
	// internally for the GraphQL Federation and Apollo Federation 2 schemas,
	// with the category used in collision errors. They cannot be used for
	// generated types or scalar mappings.
	runtimeReservedTypeNames = map[string]string{
		"FieldSelectionSet":    "federation reserved name",
		"_Any":                 "name used by the runtime",
		"_Entity":              "name used by the runtime",
		"_Service":             "name used by the runtime",
		"federation__FieldSet": "name used by the runtime",
		"link__Import":         "name used by the runtime",
		"link__Purpose":        "name used by the runtime",
	}

	// reservedTypeNames lists GraphQL type names that a generated type cannot
	// use. The category is included in the error message. The runtime names are
	// included from runtimeReservedTypeNames so the two lists cannot drift.
	reservedTypeNames = func() map[string]string {
		names := map[string]string{
			"Int":               "built-in scalar",
			"Float":             "built-in scalar",
			"String":            "built-in scalar",
			"Boolean":           "built-in scalar",
			"ID":                "built-in scalar",
			"Query":             "root operation type",
			"Mutation":          "root operation type",
			"Subscription":      "root operation type",
			"FieldSelectionMap": "federation reserved name",
		}
		for name, category := range runtimeReservedTypeNames {
			names[name] = category
		}
		return names
	}()

	// scalarReservedTypeNames lists type names that cannot be mapping targets
	// of the scalar plugin argument. It is reservedTypeNames without the
	// built-in scalars, which are allowed targets.
	scalarReservedTypeNames = func() map[string]string {
		names := map[string]string{}
		for name, category := range reservedTypeNames {
			switch name {
			case "Int", "Float", "String", "Boolean", "ID":
				continue
			}
			names[name] = category
		}
		return names
	}()

	// reservedQueryFields lists Query field names defined by the runtime. They
	// are reserved in both dialects so translation results stay identical
	// across dialects.
	reservedQueryFields = map[string]bool{
		"_service":  true,
		"_entities": true,
	}
)

// RuntimeReservedTypeNames returns the sorted type names defined by the
// runtime schema for either federation dialect.
func RuntimeReservedTypeNames() []string {
	names := make([]string, 0, len(runtimeReservedTypeNames))
	for name := range runtimeReservedTypeNames {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func invalidGraphQLNameReason(name string) string {
	if !graphQLNamePattern.MatchString(name) {
		return "is not a valid GraphQL name; it must match [_A-Za-z][_0-9A-Za-z]*"
	}
	if strings.HasPrefix(name, "__") {
		return `starts with "__", which is reserved in GraphQL`
	}
	return ""
}

// splitWords splits an ASCII identifier into the tokens used by change-case
// 4.1.2 (no-case 3.0.4): non-alphanumeric characters separate tokens, and
// case transitions split lower-or-digit-to-upper and acronym-to-word
// sequences.
func splitWords(s string) []string {
	var words []string
	start := -1
	flush := func(end int) {
		if start >= 0 && end > start {
			words = append(words, s[start:end])
		}
		start = -1
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !isASCIILetter(c) && !isASCIIDigit(c) {
			flush(i)
			continue
		}
		if start >= 0 {
			prev := s[i-1]
			nextLower := i+1 < len(s) && isASCIILower(s[i+1])
			if (isASCIILower(prev) || isASCIIDigit(prev)) && isASCIIUpper(c) {
				flush(i)
			} else if isASCIIUpper(prev) && isASCIIUpper(c) && nextLower {
				flush(i)
			}
		}
		if start < 0 {
			start = i
		}
	}
	flush(len(s))
	return words
}

func isASCIILower(c byte) bool { return c >= 'a' && c <= 'z' }
func isASCIIUpper(c byte) bool { return c >= 'A' && c <= 'Z' }
func isASCIIDigit(c byte) bool { return c >= '0' && c <= '9' }
func isASCIILetter(c byte) bool {
	return isASCIILower(c) || isASCIIUpper(c)
}

// pascalWord reproduces change-case 4.1.2's pascal-case transform. When a
// word after the first starts with a digit, the digit keeps a separating
// underscore ("option_2" -> "Option_2").
func pascalWord(word string, index int) string {
	first := word[0]
	rest := strings.ToLower(word[1:])
	if index > 0 && first >= '0' && first <= '9' {
		return "_" + string(first) + rest
	}
	return strings.ToUpper(string(first)) + rest
}

func camelCase(s string) string {
	words := splitWords(s)
	if len(words) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(strings.ToLower(words[0]))
	for i := 1; i < len(words); i++ {
		b.WriteString(pascalWord(words[i], i))
	}
	return b.String()
}

func pascalCase(s string) string {
	words := splitWords(s)
	var b strings.Builder
	for i, w := range words {
		b.WriteString(pascalWord(w, i))
	}
	return b.String()
}

func constantCase(s string) string {
	words := splitWords(s)
	for i, w := range words {
		words[i] = strings.ToUpper(w)
	}
	return strings.Join(words, "_")
}

// gqlTypeName returns the GraphQL type name of a message, enum, or oneof
// before adding the Input suffix. Nested names concatenate their ancestors'
// names, type options can override message and enum components, and the file's
// type_prefix is prepended.
func (t *Translator) gqlTypeName(desc protoreflect.Descriptor) string {
	var name string
	var file protoreflect.FileDescriptor
	for cur := desc; cur != nil; {
		switch d := cur.(type) {
		case protoreflect.MessageDescriptor:
			component := string(d.Name())
			if override := t.objectTypeOptions(d).GetName(); override != "" {
				component = override
			}
			name = component + name
			file = d.ParentFile()
			cur = parentMessage(d)
		case protoreflect.EnumDescriptor:
			component := string(d.Name())
			if override := t.enumTypeOptions(d).GetName(); override != "" {
				component = override
			}
			name = component + name
			file = d.ParentFile()
			cur = parentMessage(d)
		case protoreflect.OneofDescriptor:
			name = pascalCase(string(d.Name())) + name
			file = d.ParentFile()
			cur = d.Parent()
		default:
			cur = nil
		}
	}
	if prefix := t.schemaOptions(file).GetTypePrefix(); prefix != "" {
		name = prefix + name
	}
	return name
}

func parentMessage(desc protoreflect.Descriptor) protoreflect.Descriptor {
	if parent, ok := desc.Parent().(protoreflect.MessageDescriptor); ok {
		return parent
	}
	return nil
}

func (t *Translator) inputTypeName(m protoreflect.MessageDescriptor) string {
	return t.gqlTypeName(m) + "Input"
}

func (t *Translator) unionTypeName(o protoreflect.OneofDescriptor) string {
	return t.gqlTypeName(o)
}

func (t *Translator) squashUnionTypeName(m protoreflect.MessageDescriptor) string {
	return t.gqlTypeName(m)
}
