package graphqlconnect

import (
	"sync"

	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"
)

const defaultQueryCacheSize = 1 << 20

// queryCache keeps validated query documents keyed by the raw query string.
// The limit counts query string bytes because request bodies are unbounded.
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
	query string
	doc   *ast.QueryDocument
	prev  *queryCacheEntry
	next  *queryCacheEntry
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

func (c *queryCache) put(query string, doc *ast.QueryDocument) {
	// A single large query must not occupy most of the cache.
	if doc == nil || len(query) > c.limit/16 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry, ok := c.entries[query]; ok {
		entry.doc = doc
		c.moveToTail(entry)
		return
	}
	entry := &queryCacheEntry{query: query, doc: doc}
	c.entries[query] = entry
	c.size += len(query)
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
	c.size -= len(entry.query)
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
		c.queryCache.put(query, doc)
	}
	return doc, nil
}
