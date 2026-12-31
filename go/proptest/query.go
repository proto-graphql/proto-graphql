package proptest

import (
	"encoding/json"
	"fmt"
	"strings"

	"pgregory.net/rapid"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

// selection is a node of a selection set. A node is either a field or, when
// field is empty, a fragment that groups other nodes.
type selection struct {
	field     string
	aliased   bool
	key       string // response key, assigned by number
	args      []argument
	reps      []representation // for _entities
	repsStyle valueStyle
	sub       []*selection

	on       string // type condition of a fragment; empty when it has none
	fragment fragmentStyle

	// excluded nodes carry a directive that removes them from the result.
	excluded  bool
	directive directiveStyle
}

type (
	valueStyle     int
	fragmentStyle  int
	directiveStyle int
)

const (
	styleLiteral valueStyle = iota
	styleVariable
	styleListOfVariables
)

const (
	fragmentInline fragmentStyle = iota
	fragmentSpread
	fragmentSpreadTwice
)

const (
	directiveNone directiveStyle = iota
	directiveLiteral
	directiveVariable
	directiveOther
)

type argument struct {
	name  string
	typ   ir.TypeRef
	value any // nil for null
	style valueStyle
	// omitted arguments are passed as a variable that has no value.
	omitted bool
}

// representation is one element of the _entities argument. An empty typeName or
// a nil key leaves the entry out.
type representation struct {
	typeName string
	key      any
}

// query is a drawn operation with its GraphQL text.
type query struct {
	root      []*selection
	text      string
	variables map[string]any
}

// GoString keeps the draw log of a failing case readable.
func (q *query) GoString() string { return q.text }

type queryGenerator struct {
	doc     *ir.Subgraph
	objects map[string]*ir.Object
	unions  map[string]*ir.Union
}

func newQueryGenerator(doc *ir.Subgraph) *queryGenerator {
	g := &queryGenerator{doc: doc, objects: map[string]*ir.Object{}, unions: map[string]*ir.Union{}}
	for _, o := range doc.Objects {
		g.objects[o.Name] = o
	}
	for _, u := range doc.Unions {
		g.unions[u.Name] = u
	}
	return g
}

const maxQueryDepth = 4

func (g *queryGenerator) draw(t *rapid.T) *query {
	root := g.drawObjectSelections(t, "Query", maxQueryDepth, false)
	if entities := g.entities(); len(entities) > 0 && oneIn(t, 3, "entities") {
		root = append(root, g.drawEntities(t, entities))
	}
	next := 0
	number(root, &next)
	text, variables := renderQuery(root)
	return &query{root: root, text: text, variables: variables}
}

// number assigns response keys after drawing, so that they do not depend on
// how the selections were drawn.
func number(nodes []*selection, next *int) {
	for _, s := range nodes {
		s.key = s.field
		if s.aliased {
			*next++
			s.key = fmt.Sprintf("a%d", *next)
		}
		number(s.sub, next)
	}
}

func (g *queryGenerator) fieldsOf(typeName string) []*ir.Field {
	if typeName == "Query" {
		return g.doc.Query
	}
	return g.objects[typeName].Fields
}

// drawObjectSelections draws the selections of an object type. unaliased field
// names could conflict between the members of a union, so mustAlias forces an
// alias there.
func (g *queryGenerator) drawObjectSelections(t *rapid.T, typeName string, depth int, mustAlias bool) []*selection {
	node := rapid.Custom(func(t *rapid.T) *selection {
		if !oneIn(t, 5, "fragment") {
			return g.drawField(t, typeName, depth, mustAlias)
		}
		s := &selection{
			on:       rapid.SampledFrom([]string{typeName, ""}).Draw(t, "type condition"),
			fragment: rapid.SampledFrom([]fragmentStyle{fragmentInline, fragmentSpread, fragmentSpreadTwice}).Draw(t, "fragment style"),
			sub: rapid.SliceOfN(rapid.Custom(func(t *rapid.T) *selection {
				return g.drawField(t, typeName, depth, mustAlias)
			}), 1, 2).Draw(t, "fragment fields"),
		}
		if s.on == "" {
			s.fragment = fragmentInline
		}
		drawDirective(t, s)
		return s
	})
	return rapid.SliceOfN(node, 1, 3).Draw(t, "selections")
}

func drawDirective(t *rapid.T, s *selection) {
	s.directive = rapid.SampledFrom([]directiveStyle{
		directiveNone, directiveNone, directiveNone, directiveLiteral, directiveVariable, directiveOther,
	}).Draw(t, "directive")
	s.excluded = s.directive != directiveNone && rapid.Bool().Draw(t, "excluded")
}

func (g *queryGenerator) drawField(t *rapid.T, typeName string, depth int, mustAlias bool) *selection {
	var fields []*ir.Field
	for _, f := range g.fieldsOf(typeName) {
		if depth > 0 || !isComposite(f.Type) {
			fields = append(fields, f)
		}
	}
	if !oneIn(t, 3, "any field") {
		fields = preferNested(fields)
	}
	s := &selection{field: "__typename"}
	if len(fields) > 0 && !oneIn(t, 8, "typename") {
		f := rapid.SampledFrom(fields).Draw(t, "field")
		s.field = f.Name
		s.args = g.drawArguments(t, f)
		if isComposite(f.Type) {
			s.sub = g.drawSelections(t, f.Type, depth-1)
		}
	}
	s.aliased = mustAlias || len(s.args) > 0 || oneIn(t, 4, "alias")
	drawDirective(t, s)
	return s
}

// preferNested keeps the fields with a selection set, if there are any, and
// repeats those that call an RPC. Calls that depend on each other are rare
// otherwise.
func preferNested(fields []*ir.Field) []*ir.Field {
	var out []*ir.Field
	for _, f := range fields {
		if !isComposite(f.Type) {
			continue
		}
		out = append(out, f)
		if f.Source.RPC != nil {
			out = append(out, f, f)
		}
	}
	if len(out) == 0 {
		return fields
	}
	return out
}

func isComposite(typ ir.TypeRef) bool {
	return typ.Kind == ir.KindObject || typ.Kind == ir.KindUnion
}

func (g *queryGenerator) drawSelections(t *rapid.T, typ ir.TypeRef, depth int) []*selection {
	if typ.Kind == ir.KindObject {
		return g.drawObjectSelections(t, typ.Name, depth, false)
	}
	var names []string
	for _, m := range g.unions[typ.Name].Members {
		names = append(names, m.Type)
	}
	return g.drawMemberSelections(t, names, depth)
}

// drawMemberSelections draws the selections of an abstract type with the given
// member types.
func (g *queryGenerator) drawMemberSelections(t *rapid.T, members []string, depth int) []*selection {
	out := []*selection{{field: "__typename"}}
	for _, name := range members {
		if oneIn(t, 4, "skip member") {
			continue
		}
		s := &selection{
			on:       name,
			fragment: rapid.SampledFrom([]fragmentStyle{fragmentInline, fragmentSpread}).Draw(t, "fragment style"),
			sub:      g.drawObjectSelections(t, name, depth, true),
		}
		drawDirective(t, s)
		out = append(out, s)
	}
	return out
}

func (g *queryGenerator) drawArguments(t *rapid.T, f *ir.Field) []argument {
	var out []argument
	for _, a := range f.Args {
		arg := argument{name: a.Name, typ: a.Type}
		if a.Type.Nullable {
			switch rapid.SampledFrom([]string{"value", "absent", "null", "omitted"}).Draw(t, "argument") {
			case "absent":
				continue
			case "null":
				arg.style = drawValueStyle(t)
				out = append(out, arg)
				continue
			case "omitted":
				arg.style, arg.omitted = styleVariable, true
				out = append(out, arg)
				continue
			}
		}
		arg.value = drawArgumentValue(t, a.Type.Name)
		arg.style = drawValueStyle(t)
		out = append(out, arg)
	}
	return out
}

func drawValueStyle(t *rapid.T) valueStyle {
	return rapid.SampledFrom([]valueStyle{styleLiteral, styleVariable}).Draw(t, "value style")
}

func drawArgumentValue(t *rapid.T, scalar string) any {
	switch scalar {
	case "Int":
		return json.Number(rapid.SampledFrom([]string{"1", "2", "0"}).Draw(t, "int argument"))
	case "Boolean":
		return rapid.Bool().Draw(t, "bool argument")
	case "String":
		return rapid.SampledFrom([]string{"a", "b", ""}).Draw(t, "string argument")
	case "ID":
		return drawKey(t)
	default:
		panic("unsupported argument type " + scalar)
	}
}

// drawKey draws an ID. Some of the values are not valid for integer keys.
func drawKey(t *rapid.T) any {
	return rapid.SampledFrom([]any{"1", "2", json.Number("1"), "a", "b", "-1", ""}).Draw(t, "key")
}

func (g *queryGenerator) entities() []string {
	var out []string
	for _, o := range g.doc.Objects {
		if o.Resolvable {
			out = append(out, o.Name)
		}
	}
	return out
}

func (g *queryGenerator) drawEntities(t *rapid.T, entities []string) *selection {
	s := &selection{
		field:     "_entities",
		aliased:   rapid.Bool().Draw(t, "alias"),
		repsStyle: rapid.SampledFrom([]valueStyle{styleVariable, styleLiteral, styleListOfVariables}).Draw(t, "representations style"),
	}
	s.reps = rapid.SliceOfN(rapid.Custom(func(t *rapid.T) representation {
		r := representation{typeName: rapid.SampledFrom(entities).Draw(t, "entity"), key: drawKey(t)}
		switch rapid.IntRange(0, 15).Draw(t, "malformed") {
		case 15:
			r.typeName = "Unknown"
		case 14:
			r.typeName = ""
		case 13:
			r.key = nil
		}
		return r
	}), 0, 5).Draw(t, "representations")
	s.sub = g.drawMemberSelections(t, entities, maxQueryDepth-1)
	return s
}

func (r representation) value() map[string]any {
	out := map[string]any{}
	if r.typeName != "" {
		out["__typename"] = r.typeName
	}
	if r.key != nil {
		out["id"] = r.key
	}
	return out
}

// queryWriter renders selections as a GraphQL document with variables.
type queryWriter struct {
	definitions []string
	variables   map[string]any
	fragments   []string
	next        int
}

func renderQuery(root []*selection) (string, map[string]any) {
	w := &queryWriter{variables: map[string]any{}}
	body := w.selections(root, "Query")
	head := "query"
	if len(w.definitions) > 0 {
		head += "(" + strings.Join(w.definitions, ", ") + ")"
	}
	return strings.Join(append([]string{head + " " + body}, w.fragments...), "\n"), w.variables
}

func (w *queryWriter) name(prefix string) string {
	w.next++
	return fmt.Sprintf("%s%d", prefix, w.next)
}

func (w *queryWriter) variable(typ string, value any, omitted bool) string {
	name := w.name("v")
	w.definitions = append(w.definitions, "$"+name+": "+typ)
	if !omitted {
		w.variables[name] = value
	}
	return "$" + name
}

func (w *queryWriter) selections(nodes []*selection, typeName string) string {
	parts := make([]string, len(nodes))
	for i, s := range nodes {
		parts[i] = w.node(s, typeName)
	}
	return "{ " + strings.Join(parts, " ") + " }"
}

func (w *queryWriter) node(s *selection, typeName string) string {
	directive := w.directive(s)
	if s.field == "" {
		body := w.selections(s.sub, typeName)
		if s.fragment == fragmentInline {
			if s.on == "" {
				return "..." + directive + " " + body
			}
			return "... on " + s.on + directive + " " + body
		}
		name := w.name("F")
		w.fragments = append(w.fragments, "fragment "+name+" on "+s.on+" "+body)
		spread := "..." + name + directive
		if s.fragment == fragmentSpreadTwice {
			spread += " " + spread
		}
		return spread
	}
	text := s.field
	if s.aliased {
		text = s.key + ": " + s.field
	}
	var args []string
	for _, a := range s.args {
		args = append(args, a.name+": "+w.argument(a))
	}
	if s.field == "_entities" {
		args = append(args, "representations: "+w.representations(s))
	}
	if len(args) > 0 {
		text += "(" + strings.Join(args, ", ") + ")"
	}
	text += directive
	if len(s.sub) > 0 {
		text += " " + w.selections(s.sub, "")
	}
	return text
}

func (w *queryWriter) directive(s *selection) string {
	switch s.directive {
	case directiveLiteral:
		return fmt.Sprintf(" @include(if: %t)", !s.excluded)
	case directiveVariable:
		return fmt.Sprintf(" @include(if: %s)", w.variable("Boolean!", !s.excluded, false))
	case directiveOther:
		return fmt.Sprintf(" @skip(if: %t)", s.excluded)
	default:
		return ""
	}
}

func (w *queryWriter) argument(a argument) string {
	if a.style == styleLiteral {
		return literal(a.value)
	}
	typ := a.typ.Name
	if !a.typ.Nullable {
		typ += "!"
	}
	return w.variable(typ, a.value, a.omitted)
}

func (w *queryWriter) representations(s *selection) string {
	values := make([]any, len(s.reps))
	parts := make([]string, len(s.reps))
	for i, r := range s.reps {
		values[i] = r.value()
		if s.repsStyle == styleListOfVariables {
			parts[i] = w.variable("_Any!", values[i], false)
		} else {
			parts[i] = literal(values[i])
		}
	}
	if s.repsStyle == styleVariable {
		return w.variable("[_Any!]!", values, false)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func literal(v any) string {
	object, ok := v.(map[string]any)
	if !ok {
		text, err := json.Marshal(v)
		if err != nil {
			panic(err)
		}
		return string(text)
	}
	var fields []string
	for _, name := range []string{"__typename", "id"} {
		if value, ok := object[name]; ok {
			fields = append(fields, name+": "+literal(value))
		}
	}
	return "{" + strings.Join(fields, ", ") + "}"
}
