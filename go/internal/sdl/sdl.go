// Package sdl renders a subgraph IR as GraphQL SDL.
package sdl

import (
	"fmt"
	"strings"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

// Print returns the GraphQL SDL for the subgraph schema described by s.
// Federation definitions added by the runtime (_Any, _Service, _Entity,
// _service, and _entities) are not part of the printed schema.
func Print(s *ir.Subgraph) string {
	var defs []string
	if link := federationLink(s); link != "" {
		defs = append(defs, link)
	}
	if len(s.Query) > 0 {
		defs = append(defs, printRootType("Query", s.Query))
	}
	if len(s.Mutation) > 0 {
		defs = append(defs, printRootType("Mutation", s.Mutation))
	}
	for _, o := range s.Objects {
		defs = append(defs, printObject(o))
	}
	for _, in := range s.Inputs {
		defs = append(defs, printInput(in))
	}
	for _, e := range s.Enums {
		defs = append(defs, printEnum(e))
	}
	for _, u := range s.Unions {
		defs = append(defs, printUnion(u))
	}
	for _, scalar := range s.Scalars {
		defs = append(defs, "scalar "+scalar)
	}
	if len(defs) == 0 {
		return ""
	}
	return strings.Join(defs, "\n\n") + "\n"
}

func federationLink(s *ir.Subgraph) string {
	var imports []string
	usesKey := false
	usesShareable := false
	for _, o := range s.Objects {
		if len(o.Key) > 0 {
			usesKey = true
		}
		if o.Shareable {
			usesShareable = true
		}
	}
	if usesKey {
		imports = append(imports, `"@key"`)
	}
	if usesShareable {
		imports = append(imports, `"@shareable"`)
	}
	if len(imports) == 0 {
		return ""
	}
	return "extend schema\n" +
		`  @link(url: "https://specs.apollo.dev/federation/v2.0", import: [` +
		strings.Join(imports, ", ") + "])"
}

func printRootType(name string, fields []*ir.Field) string {
	var b strings.Builder
	b.WriteString("type ")
	b.WriteString(name)
	writeBlock(&b, fields, "  ")
	return b.String()
}

func printObject(o *ir.Object) string {
	var b strings.Builder
	writeDescription(&b, o.Description, "")
	b.WriteString("type ")
	b.WriteString(o.Name)
	if len(o.Key) > 0 {
		b.WriteString(" @key(fields: ")
		b.WriteString(quote(strings.Join(o.Key, " ")))
		if !o.Resolvable {
			b.WriteString(", resolvable: false")
		}
		b.WriteByte(')')
	}
	if o.Shareable {
		b.WriteString(" @shareable")
	}
	writeBlock(&b, o.Fields, "  ")
	return b.String()
}

func printInput(in *ir.Input) string {
	var b strings.Builder
	writeDescription(&b, in.Description, "")
	b.WriteString("input ")
	b.WriteString(in.Name)
	if len(in.Fields) == 0 {
		b.WriteString(" {\n}")
		return b.String()
	}
	b.WriteString(" {\n")
	for _, f := range in.Fields {
		writeDescription(&b, f.Description, "  ")
		b.WriteString("  ")
		b.WriteString(f.Name)
		b.WriteString(": ")
		b.WriteString(typeRef(f.Type))
		b.WriteByte('\n')
	}
	b.WriteByte('}')
	return b.String()
}

func printEnum(e *ir.Enum) string {
	var b strings.Builder
	writeDescription(&b, e.Description, "")
	b.WriteString("enum ")
	b.WriteString(e.Name)
	b.WriteString(" {\n")
	for _, v := range e.Values {
		if isHiddenEnumValue(e, v) {
			continue
		}
		writeDescription(&b, v.Description, "  ")
		b.WriteString("  ")
		b.WriteString(v.Name)
		if v.DeprecationReason != "" {
			b.WriteString(" @deprecated(reason: ")
			b.WriteString(quote(v.DeprecationReason))
			b.WriteByte(')')
		}
		b.WriteByte('\n')
	}
	b.WriteByte('}')
	return b.String()
}

func isHiddenEnumValue(e *ir.Enum, v *ir.EnumValue) bool {
	if e.Unspecified != nil && v.Number == *e.Unspecified {
		return true
	}
	for _, n := range e.Ignored {
		if v.Number == n {
			return true
		}
	}
	return false
}

func printUnion(u *ir.Union) string {
	var b strings.Builder
	writeDescription(&b, u.Description, "")
	b.WriteString("union ")
	b.WriteString(u.Name)
	if len(u.Members) > 0 {
		b.WriteString(" = ")
		for i, m := range u.Members {
			if i > 0 {
				b.WriteString(" | ")
			}
			b.WriteString(m.Type)
		}
	}
	return b.String()
}

func writeBlock(b *strings.Builder, fields []*ir.Field, indent string) {
	if len(fields) == 0 {
		b.WriteString(" {\n}")
		return
	}
	b.WriteString(" {\n")
	for _, f := range fields {
		writeDescription(b, f.Description, indent)
		b.WriteString(indent)
		b.WriteString(printField(f))
		b.WriteByte('\n')
	}
	b.WriteByte('}')
}

func printField(f *ir.Field) string {
	var b strings.Builder
	b.WriteString(f.Name)
	if len(f.Args) > 0 {
		b.WriteByte('(')
		for i, a := range f.Args {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(a.Name)
			b.WriteString(": ")
			b.WriteString(typeRef(a.Type))
		}
		b.WriteByte(')')
	}
	b.WriteString(": ")
	b.WriteString(typeRef(f.Type))
	if f.DeprecationReason != "" {
		b.WriteString(" @deprecated(reason: ")
		b.WriteString(quote(f.DeprecationReason))
		b.WriteByte(')')
	}
	return b.String()
}

func typeRef(t ir.TypeRef) string {
	name := t.Name
	if t.List {
		name = "[" + name + "!]"
	}
	if !t.Nullable {
		name += "!"
	}
	return name
}

func writeDescription(b *strings.Builder, desc, indent string) {
	if desc == "" {
		return
	}
	for _, line := range strings.Split(blockString(desc), "\n") {
		b.WriteString(indent)
		b.WriteString(line)
		b.WriteByte('\n')
	}
}

func blockString(s string) string {
	escaped := strings.ReplaceAll(s, `"""`, `\"""`)
	trailing := strings.HasSuffix(s, `"`) || strings.HasSuffix(s, `\`)
	if !strings.Contains(escaped, "\n") && !trailing {
		return `"""` + escaped + `"""`
	}
	// A newline before the closing delimiter keeps a trailing quote or
	// backslash from running into the delimiter.
	return "\"\"\"\n" + escaped + "\n\"\"\""
}

func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
