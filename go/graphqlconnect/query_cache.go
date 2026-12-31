package graphqlconnect

import (
	"sync"
	"unsafe"

	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"
	"github.com/vektah/gqlparser/v2/lexer"
)

const defaultQueryCacheSize = 16 << 20

// queryCache keeps validated query documents keyed by the raw query string.
// The limit counts the estimated memory of cached documents, including their
// query strings.
type queryCache struct {
	mu      sync.Mutex
	limit   int
	size    int
	hits    int
	entries map[string]*queryCacheEntry
	head    *queryCacheEntry
	tail    *queryCacheEntry
}

type queryCacheEntry struct {
	query  string
	doc    *ast.QueryDocument
	weight int
	prev   *queryCacheEntry
	next   *queryCacheEntry
}

func newQueryCache(limit int) *queryCache {
	if limit <= 0 {
		return nil
	}
	return &queryCache{
		limit:   limit,
		entries: map[string]*queryCacheEntry{},
	}
}

func (c *queryCache) get(query string) (*ast.QueryDocument, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[query]
	if !ok {
		return nil, false
	}
	c.hits++
	c.moveToTail(entry)
	return entry.doc, true
}

func (c *queryCache) put(query string, doc *ast.QueryDocument, weight int) {
	// A single large document must not occupy most of the cache.
	if doc == nil || weight > c.limit/16 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry, ok := c.entries[query]; ok {
		c.size += weight - entry.weight
		entry.doc = doc
		entry.weight = weight
		c.moveToTail(entry)
		for c.size > c.limit && c.head != nil {
			c.removeHead()
		}
		return
	}
	entry := &queryCacheEntry{query: query, doc: doc, weight: weight}
	c.entries[query] = entry
	c.size += weight
	c.pushTail(entry)
	for c.size > c.limit && c.head != nil {
		c.removeHead()
	}
}

func (c *queryCache) moveToTail(entry *queryCacheEntry) {
	if c.tail == entry {
		return
	}
	c.unlink(entry)
	c.pushTail(entry)
}

func (c *queryCache) unlink(entry *queryCacheEntry) {
	if entry.prev != nil {
		entry.prev.next = entry.next
	} else {
		c.head = entry.next
	}
	if entry.next != nil {
		entry.next.prev = entry.prev
	} else {
		c.tail = entry.prev
	}
	entry.prev = nil
	entry.next = nil
}

func (c *queryCache) pushTail(entry *queryCacheEntry) {
	entry.prev = c.tail
	entry.next = nil
	if c.tail != nil {
		c.tail.next = entry
	} else {
		c.head = entry
	}
	c.tail = entry
}

func (c *queryCache) removeHead() {
	entry := c.head
	if entry == nil {
		return
	}
	c.unlink(entry)
	delete(c.entries, entry.query)
	c.size -= entry.weight
}

func (c *compiled) loadQuery(query string) (*ast.QueryDocument, gqlerror.List) {
	if c.queryCache != nil {
		if doc, ok := c.queryCache.get(query); ok {
			return doc, nil
		}
	}
	doc, errs := gqlparser.LoadQuery(c.schema, query)
	if len(errs) > 0 {
		return nil, errs
	}
	if c.queryCache != nil {
		c.queryCache.put(query, doc, queryDocumentWeight(query, doc))
	}
	return doc, nil
}

// queryDocumentWeight estimates the memory held by a cached query string and
// its validated document. It deliberately rounds up for allocator overhead and
// for slice capacity, while leaving schema-owned pointers out.
func queryDocumentWeight(query string, doc *ast.QueryDocument) int {
	weight := uint64(len(query))
	if doc == nil {
		return int(weight)
	}
	var astBytes uint64
	astBytes += uint64(unsafe.Sizeof(ast.QueryDocument{}))
	astBytes += uint64(unsafe.Sizeof(ast.Source{}))
	astBytes += sliceWeight(doc.Operations, unsafe.Sizeof((*ast.OperationDefinition)(nil)))
	astBytes += sliceWeight(doc.Fragments, unsafe.Sizeof((*ast.FragmentDefinition)(nil)))
	astBytes += positionWeight(doc.Position)
	astBytes += commentGroupWeight(doc.Comment)
	descCopy := false
	for _, op := range doc.Operations {
		astBytes += operationDefinitionWeight(op, &descCopy)
	}
	for _, frag := range doc.Fragments {
		astBytes += fragmentDefinitionWeight(frag, &descCopy)
	}
	// Allocator size classes and slice growth leave spare bytes around nodes
	// and backing arrays; account for them with a conservative overhead.
	astBytes = (astBytes*5 + 3) / 4
	weight += astBytes
	if descCopy {
		// Every block string copy is a slice of a disjoint part of the query,
		// so all copies together stay below the query length.
		weight += uint64(len(query))
	}
	if weight > uint64(^uint(0)>>1) {
		return int(^uint(0) >> 1)
	}
	return int(weight)
}

func sliceWeight[S ~[]E, E any](s S, elemSize uintptr) uint64 {
	if cap(s) == 0 {
		return 0
	}
	return uint64(cap(s)) * uint64(elemSize)
}

func positionWeight(pos *ast.Position) uint64 {
	if pos == nil {
		return 0
	}
	// Parser positions point into a copied lexer.Token, so the token stays
	// alive with the node rather than just its ast.Position field.
	return uint64(unsafe.Sizeof(lexer.Token{}))
}

func commentGroupWeight(group *ast.CommentGroup) uint64 {
	if group == nil {
		return 0
	}
	w := uint64(unsafe.Sizeof(ast.CommentGroup{}))
	w += sliceWeight(group.List, unsafe.Sizeof((*ast.Comment)(nil)))
	for _, comment := range group.List {
		if comment == nil {
			continue
		}
		w += uint64(unsafe.Sizeof(ast.Comment{}))
		w += uint64(len(comment.Value))
		w += positionWeight(comment.Position)
	}
	return w
}

func operationDefinitionWeight(op *ast.OperationDefinition, descCopy *bool) uint64 {
	if op == nil {
		return 0
	}
	w := uint64(unsafe.Sizeof(ast.OperationDefinition{}))
	if op.Description != "" {
		*descCopy = true
	}
	w += uint64(len(op.Description) + len(op.Name))
	w += variableDefinitionsWeight(op.VariableDefinitions, descCopy)
	w += directivesWeight(op.Directives)
	w += selectionSetWeight(op.SelectionSet)
	w += positionWeight(op.Position)
	w += commentGroupWeight(op.Comment)
	return w
}

func fragmentDefinitionWeight(frag *ast.FragmentDefinition, descCopy *bool) uint64 {
	if frag == nil {
		return 0
	}
	w := uint64(unsafe.Sizeof(ast.FragmentDefinition{}))
	if frag.Description != "" {
		*descCopy = true
	}
	w += uint64(len(frag.Description) + len(frag.Name) + len(frag.TypeCondition))
	w += variableDefinitionsWeight(frag.VariableDefinition, descCopy)
	w += directivesWeight(frag.Directives)
	w += selectionSetWeight(frag.SelectionSet)
	w += positionWeight(frag.Position)
	w += commentGroupWeight(frag.Comment)
	return w
}

func variableDefinitionsWeight(defs ast.VariableDefinitionList, descCopy *bool) uint64 {
	w := sliceWeight(defs, unsafe.Sizeof((*ast.VariableDefinition)(nil)))
	for _, def := range defs {
		if def == nil {
			continue
		}
		w += uint64(unsafe.Sizeof(ast.VariableDefinition{}))
		if def.Description != "" {
			*descCopy = true
		}
		w += uint64(len(def.Description) + len(def.Variable))
		w += typeWeight(def.Type)
		w += valueWeight(def.DefaultValue)
		w += directivesWeight(def.Directives)
		w += positionWeight(def.Position)
		w += commentGroupWeight(def.Comment)
	}
	return w
}

func selectionSetWeight(selection ast.SelectionSet) uint64 {
	w := sliceWeight(selection, unsafe.Sizeof(ast.Selection(nil)))
	for _, sel := range selection {
		switch s := sel.(type) {
		case *ast.Field:
			w += fieldWeight(s)
		case *ast.FragmentSpread:
			w += fragmentSpreadWeight(s)
		case *ast.InlineFragment:
			w += inlineFragmentWeight(s)
		}
	}
	return w
}

func fieldWeight(field *ast.Field) uint64 {
	if field == nil {
		return 0
	}
	w := uint64(unsafe.Sizeof(ast.Field{}))
	w += uint64(len(field.Alias) + len(field.Name))
	w += argumentsWeight(field.Arguments)
	w += directivesWeight(field.Directives)
	w += selectionSetWeight(field.SelectionSet)
	w += positionWeight(field.Position)
	w += commentGroupWeight(field.Comment)
	if field.Name == "__typename" && field.Definition != nil {
		// The validator allocates a FieldDefinition and Type per __typename.
		w += uint64(unsafe.Sizeof(ast.FieldDefinition{}))
		w += typeWeight(field.Definition.Type)
	}
	return w
}

func fragmentSpreadWeight(spread *ast.FragmentSpread) uint64 {
	if spread == nil {
		return 0
	}
	w := uint64(unsafe.Sizeof(ast.FragmentSpread{}))
	w += uint64(len(spread.Name))
	w += directivesWeight(spread.Directives)
	w += positionWeight(spread.Position)
	w += commentGroupWeight(spread.Comment)
	return w
}

func inlineFragmentWeight(fragment *ast.InlineFragment) uint64 {
	if fragment == nil {
		return 0
	}
	w := uint64(unsafe.Sizeof(ast.InlineFragment{}))
	w += uint64(len(fragment.TypeCondition))
	w += directivesWeight(fragment.Directives)
	w += selectionSetWeight(fragment.SelectionSet)
	w += positionWeight(fragment.Position)
	w += commentGroupWeight(fragment.Comment)
	return w
}

func argumentsWeight(args ast.ArgumentList) uint64 {
	w := sliceWeight(args, unsafe.Sizeof((*ast.Argument)(nil)))
	for _, arg := range args {
		if arg == nil {
			continue
		}
		w += uint64(unsafe.Sizeof(ast.Argument{}))
		w += uint64(len(arg.Name))
		w += valueWeight(arg.Value)
		w += positionWeight(arg.Position)
		w += commentGroupWeight(arg.Comment)
	}
	return w
}

func directivesWeight(directives ast.DirectiveList) uint64 {
	w := sliceWeight(directives, unsafe.Sizeof((*ast.Directive)(nil)))
	for _, directive := range directives {
		if directive == nil {
			continue
		}
		w += uint64(unsafe.Sizeof(ast.Directive{}))
		w += uint64(len(directive.Name))
		w += argumentsWeight(directive.Arguments)
		w += positionWeight(directive.Position)
	}
	return w
}

func valueWeight(value *ast.Value) uint64 {
	if value == nil {
		return 0
	}
	w := uint64(unsafe.Sizeof(ast.Value{}))
	rawLen := uint64(len(value.Raw))
	if value.Kind == ast.BlockValue && value.Position != nil {
		if span := value.Position.End - value.Position.Start; span > 0 && uint64(span) > rawLen {
			rawLen = uint64(span)
		}
	}
	w += rawLen
	w += sliceWeight(value.Children, unsafe.Sizeof((*ast.ChildValue)(nil)))
	for _, child := range value.Children {
		if child == nil {
			continue
		}
		w += uint64(unsafe.Sizeof(ast.ChildValue{}))
		w += uint64(len(child.Name))
		w += valueWeight(child.Value)
		w += positionWeight(child.Position)
		w += commentGroupWeight(child.Comment)
	}
	w += positionWeight(value.Position)
	w += commentGroupWeight(value.Comment)
	return w
}

func typeWeight(typ *ast.Type) uint64 {
	if typ == nil {
		return 0
	}
	w := uint64(unsafe.Sizeof(ast.Type{}))
	w += uint64(len(typ.NamedType))
	w += typeWeight(typ.Elem)
	w += positionWeight(typ.Position)
	return w
}
