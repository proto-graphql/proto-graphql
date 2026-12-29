// Package sdl renders a subgraph IR as GraphQL SDL.
package sdl

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

// Print returns the GraphQL SDL for the subgraph schema described by s.
// The federation directive definitions and the FieldSelectionSet scalar are
// not printed; the composition tool provides them. In the apollo2 dialect the
// SDL starts with the federation @link declaration.
func Print(s *ir.Subgraph) string {
	apollo2 := s.Federation == ir.FederationApollo2
	var defs []string
	if apollo2 {
		defs = append(defs, federationLink(s))
	}
	if len(s.Query) > 0 {
		defs = append(defs, printRootType("Query", s.Query, apollo2))
	}
	if len(s.Mutation) > 0 {
		defs = append(defs, printRootType("Mutation", s.Mutation, apollo2))
	}
	for _, o := range s.Objects {
		defs = append(defs, printObject(o, apollo2))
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
	link := `extend schema` + "\n" +
		`  @link(url: "https://specs.apollo.dev/federation/v2.0"`
	if len(imports) > 0 {
		link += ", import: [" + strings.Join(imports, ", ") + "]"
	}
	return link + ")"
}

func printRootType(name string, fields []*ir.Field, apollo2 bool) string {
	var b strings.Builder
	b.WriteString("type ")
	b.WriteString(name)
	writeBlock(&b, fields, "  ", apollo2)
	return b.String()
}

func printObject(o *ir.Object, apollo2 bool) string {
	var b strings.Builder
	writeDescription(&b, o.Description, "")
	b.WriteString("type ")
	b.WriteString(o.Name)
	if len(o.Key) > 0 {
		b.WriteString(" @key(fields: ")
		b.WriteString(quote(strings.Join(o.Key, " ")))
		if apollo2 && !o.Resolvable {
			b.WriteString(", resolvable: false")
		}
		b.WriteByte(')')
	}
	if o.Shareable {
		b.WriteString(" @shareable")
	}
	writeBlock(&b, o.Fields, "  ", apollo2)
	return b.String()
}

func printInput(in *ir.Input) string {
	var b strings.Builder
	writeDescription(&b, in.Description, "")
	b.WriteString("input ")
	b.WriteString(in.Name)
	if in.OneOf {
		b.WriteString(" @oneOf")
	}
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
		writeDeprecated(&b, f.DeprecationReason)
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
		writeDescription(&b, v.Description, "  ")
		b.WriteString("  ")
		b.WriteString(v.Name)
		writeDeprecated(&b, v.DeprecationReason)
		b.WriteByte('\n')
	}
	b.WriteByte('}')
	return b.String()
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

func writeBlock(b *strings.Builder, fields []*ir.Field, indent string, apollo2 bool) {
	if len(fields) == 0 {
		b.WriteString(" {\n}")
		return
	}
	b.WriteString(" {\n")
	for _, f := range fields {
		writeDescription(b, f.Description, indent)
		writeField(b, f, apollo2, indent)
		b.WriteByte('\n')
	}
	b.WriteByte('}')
}

func writeField(b *strings.Builder, f *ir.Field, apollo2 bool, indent string) {
	b.WriteString(indent)
	b.WriteString(f.Name)
	if len(f.Args) > 0 {
		if argsHaveDescriptions(f.Args) {
			argIndent := indent + "  "
			b.WriteString("(\n")
			for _, a := range f.Args {
				writeDescription(b, a.Description, argIndent)
				b.WriteString(argIndent)
				writeArgument(b, a)
				b.WriteByte('\n')
			}
			b.WriteString(indent)
			b.WriteByte(')')
		} else {
			b.WriteByte('(')
			for i, a := range f.Args {
				if i > 0 {
					b.WriteString(", ")
				}
				writeArgument(b, a)
			}
			b.WriteByte(')')
		}
	}
	b.WriteString(": ")
	b.WriteString(typeRef(f.Type))
	if !apollo2 {
		if f.Lookup {
			b.WriteString(" @lookup")
		}
		if f.Internal {
			b.WriteString(" @internal")
		}
	}
	writeDeprecated(b, f.DeprecationReason)
}

func argsHaveDescriptions(args []*ir.Argument) bool {
	for _, a := range args {
		if a.Description != "" {
			return true
		}
	}
	return false
}

func writeArgument(b *strings.Builder, a *ir.Argument) {
	b.WriteString(a.Name)
	b.WriteString(": ")
	b.WriteString(typeRef(a.Type))
	writeDeprecated(b, a.DeprecationReason)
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

func writeDeprecated(b *strings.Builder, reason string) {
	if reason == "" {
		return
	}
	b.WriteString(" @deprecated(reason: ")
	b.WriteString(quote(reason))
	b.WriteByte(')')
}

func writeDescription(b *strings.Builder, desc, indent string) {
	if desc == "" {
		return
	}
	if hasControlChar(desc) {
		b.WriteString(indent)
		b.WriteString(quote(desc))
		b.WriteByte('\n')
		return
	}
	for _, line := range strings.Split(blockString(desc), "\n") {
		b.WriteString(indent)
		b.WriteString(line)
		b.WriteByte('\n')
	}
}

// hasControlChar reports whether s contains a control character other than
// tab, LF, or CR. Block strings cannot escape those characters, so the printer
// emits such descriptions as regular strings with escapes instead.
func hasControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r' {
			return true
		}
	}
	return false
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
			if unicode.IsControl(r) {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
