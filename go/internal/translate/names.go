package translate

import (
	"strings"
	"unicode"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// splitWords splits an identifier into words the way change-case does:
// non-alphanumeric characters separate words, and case transitions split
// lower-to-upper and acronym-to-word sequences.
func splitWords(s string) []string {
	runes := []rune(s)
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, string(cur))
			cur = nil
		}
	}
	for i, r := range runes {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if len(cur) > 0 {
			prev := cur[len(cur)-1]
			var next rune
			hasNext := i+1 < len(runes)
			if hasNext {
				next = runes[i+1]
			}
			if (unicode.IsLower(prev) || unicode.IsDigit(prev)) && unicode.IsUpper(r) {
				flush()
			} else if unicode.IsUpper(prev) && unicode.IsUpper(r) && hasNext && unicode.IsLower(next) {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return words
}

func capitalizeWord(w string) string {
	runes := []rune(strings.ToLower(w))
	if len(runes) == 0 {
		return ""
	}
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}

func camelCase(s string) string {
	words := splitWords(s)
	if len(words) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(strings.ToLower(words[0]))
	for _, w := range words[1:] {
		b.WriteString(capitalizeWord(w))
	}
	return b.String()
}

func pascalCase(s string) string {
	words := splitWords(s)
	var b strings.Builder
	for _, w := range words {
		b.WriteString(capitalizeWord(w))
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
func gqlTypeName(desc protoreflect.Descriptor) string {
	var name string
	var file protoreflect.FileDescriptor
	for cur := desc; cur != nil; {
		switch d := cur.(type) {
		case protoreflect.MessageDescriptor:
			component := string(d.Name())
			if override := objectTypeOptionsOf(d).GetName(); override != "" {
				component = override
			}
			name = component + name
			file = d.ParentFile()
			cur = parentMessage(d)
		case protoreflect.EnumDescriptor:
			component := string(d.Name())
			if override := enumTypeOptionsOf(d).GetName(); override != "" {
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
	if prefix := schemaOptionsOf(file).GetTypePrefix(); prefix != "" {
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

func inputTypeName(m protoreflect.MessageDescriptor) string {
	return gqlTypeName(m) + "Input"
}

func unionTypeName(o protoreflect.OneofDescriptor) string {
	return gqlTypeName(o)
}

func squashUnionTypeName(m protoreflect.MessageDescriptor) string {
	return gqlTypeName(m)
}
