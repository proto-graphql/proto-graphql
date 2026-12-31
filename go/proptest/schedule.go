package proptest

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

// site is where the runtime resolves a field.
//
// The runtime resolves each root field independently, one level at a time. A
// level is a selection set together with every object that reaches it. The
// runtime first resolves the fields of a level that need no RPC, then calls the
// RPCs of the other fields concurrently. After all of them return, it continues
// with the selection sets below, independently of each other.
type site struct {
	path string // response path of the field
	// level is the path of the selection set, made of type names and response
	// keys but not of list indexes.
	level string
	below string // level of the selection set of the field
	rpc   bool   // whether the field may call an RPC
}

func newSite(o objectValue, s *selection, objectPath, level string) site {
	return site{
		path:  objectPath + "/" + s.key,
		level: level,
		below: level + "/" + o.typeName + "." + s.key,
	}
}

func (at site) element(index int) site {
	at.path = fmt.Sprintf("%s/%d", at.path, index)
	return at
}

func (at site) failure(err *fieldError) failure {
	return failure{path: at.path, code: err.code, message: err.message, at: at}
}

// call is a call for a single object or key.
type call struct {
	at        site
	procedure string
	request   string // callKey of the request
	// group identifies the calls that share requests: the runtime sends each
	// distinct request of a group once and may put its keys in one batch.
	group string
}

// object returns the response path of the object that needs c.
func (c call) object() string {
	return c.at.path[:strings.LastIndexByte(c.at.path, '/')]
}

// precedes reports whether the runtime knows about f before it makes c. A
// failure below a sibling field does not count even if it happens earlier,
// because the calls would then depend on how long other RPCs take.
func (f failure) precedes(c call) bool {
	if rootField(f.path) != rootField(c.at.path) {
		return false
	}
	return strings.HasPrefix(c.at.level, f.at.level+"/") || f.at.level == c.at.level && !f.at.rpc
}

func rootField(path string) string {
	key, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	return key
}

// covers reports whether the position at path is n or below it.
func (n nullPosition) covers(path string) bool {
	return n.path == "" || path == n.path || strings.HasPrefix(path, n.path+"/")
}

// schedule is what the runtime has to call for a query.
type schedule struct {
	requests map[string]int // by callKey, with one key for a batch call
	calls    map[string]int // by procedure, counting a batch as one call
	// rounds is the largest number of calls that have to wait for each other.
	rounds int
}

func (x *reference) schedule() schedule {
	out := schedule{requests: map[string]int{}, calls: map[string]int{}}
	groups := map[string]map[string]bool{}
	procedures := map[string]string{}
	called := calledLevels{}
	for _, c := range x.calls {
		if !x.required(c) {
			continue
		}
		called.add(c.at)
		if groups[c.group] == nil {
			groups[c.group] = map[string]bool{}
			procedures[c.group] = c.procedure
		}
		groups[c.group][c.request] = true
	}
	for group, requests := range groups {
		for request := range requests {
			out.requests[request]++
		}
		procedure := procedures[group]
		out.calls[procedure] += callCount(len(requests), x.backend.batches[procedure])
	}
	out.rounds = called.rounds()
	return out
}

// required reports whether no earlier failure nulled the object that needs c.
func (x *reference) required(c call) bool {
	beside := false
	for _, n := range x.nulled {
		if !n.covers(c.object()) {
			continue
		}
		for _, f := range n.causes {
			if f.precedes(c) {
				x.seen["skipped call"]++
				return false
			}
			beside = beside || f.at.level != c.at.level && rootField(f.path) == rootField(c.at.path)
		}
	}
	if beside {
		x.seen["call beside a failed branch"]++
	}
	return true
}

// calledLevels holds the levels that call RPCs, by root field.
type calledLevels map[string]map[string]bool

func (l calledLevels) add(at site) {
	root := rootField(at.path)
	if l[root] == nil {
		l[root] = map[string]bool{}
	}
	l[root][at.level] = true
}

// rounds returns the largest number of levels that wait for each other.
func (l calledLevels) rounds() int {
	longest := 0
	for _, called := range l {
		for level := range called {
			rounds := 1
			for above := range called {
				if strings.HasPrefix(level, above+"/") {
					rounds++
				}
			}
			longest = max(longest, rounds)
		}
	}
	return longest
}

func callCount(requests int, batch *ir.Batch) int {
	switch {
	case batch == nil:
		return requests
	case batch.MaxBatchSize == 0:
		return 1
	default:
		size := int(batch.MaxBatchSize)
		return (requests + size - 1) / size
	}
}

// compareCalls returns an error when the received calls differ from want.
func (b *backend) compareCalls(received []receivedCall, want schedule) error {
	requests, calls := map[string]int{}, map[string]int{}
	var errs []error
	for _, c := range received {
		calls[c.procedure]++
		for _, request := range c.requests {
			requests[request]++
		}
		if batch := b.batches[c.procedure]; batch != nil && batch.MaxBatchSize > 0 && len(c.requests) > int(batch.MaxBatchSize) {
			errs = append(errs, fmt.Errorf("a call to %s has %d keys, want at most %d", c.procedure, len(c.requests), batch.MaxBatchSize))
		}
	}
	errs = append(errs, compareCounts("request", requests, want.requests)...)
	errs = append(errs, compareCounts("procedure", calls, want.calls)...)
	return errors.Join(errs...)
}

func compareCounts(kind string, got, want map[string]int) []error {
	names := maps.Clone(got)
	maps.Copy(names, want)
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(names)) {
		if got[name] != want[name] {
			errs = append(errs, fmt.Errorf("the runtime called %s %s %d times, want %d", kind, name, got[name], want[name]))
		}
	}
	return errs
}
