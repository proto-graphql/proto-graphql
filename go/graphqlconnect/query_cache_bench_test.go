package graphqlconnect

import (
	"runtime"
	"testing"

	"github.com/vektah/gqlparser/v2"
)

func queryCacheBenchmarkCases() []struct{ name, query string } {
	return []struct{ name, query string }{
		{name: "small", query: `{ item(id: "a") { id } }`},
		{name: "normal", query: normalQuery()},
	}
}

func BenchmarkQueryDocumentWeight(b *testing.B) {
	h := newQueryCacheTestHandler(b)
	for _, tc := range queryCacheBenchmarkCases() {
		doc, errs := gqlparser.LoadQuery(h.c.schema, tc.query)
		if len(errs) > 0 {
			b.Fatalf("LoadQuery(%s): %v", tc.name, errs)
		}
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			total := 0
			for i := 0; i < b.N; i++ {
				total += queryDocumentWeight(tc.query, doc)
			}
			if total == 0 {
				b.Fatal("zero weight")
			}
		})
	}
}

func BenchmarkLoadQueryForCacheMiss(b *testing.B) {
	h := newQueryCacheTestHandler(b)
	for _, tc := range queryCacheBenchmarkCases() {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				doc, errs := gqlparser.LoadQuery(h.c.schema, tc.query)
				if len(errs) > 0 {
					b.Fatalf("LoadQuery(%s): %v", tc.name, errs)
				}
				runtime.KeepAlive(doc)
			}
		})
	}
}
