# Go property tests

This module checks the Go implementation against generated input. It is a
separate Go module (`github.com/proto-graphql/proto-graphql/go/proptest`) so
that the property-based testing library does not become a dependency of the
parent `go` module.

The tests draw cases with [rapid](https://pkg.go.dev/pgregory.net/rapid). A case
consists of:

- an annotated proto service (`declaration.go`): messages, unions, entities with
  a Get-form or BatchGet-form lookup, references, fields added to other types,
  and nullability options;
- the responses of its RPCs (`backend.go`), including failures, missing and
  duplicate entities, and values that GraphQL cannot represent;
- GraphQL queries (`query.go`) that write the same selections in different ways:
  aliases, fragments, `@include` and `@skip`, repeated fields, literals, and
  variables.

## What is checked

`TestRuntimeMatchesReference` runs each query once, with RPCs that all take the
same time:

1. A generated service passes the translation, and the translated service passes
   the mount checks.
2. The runtime accepts the query, and `data` equals the result of the reference
   executor (`reference.go`), including the order of the fields. The reference
   resolves one object at a time, without batching, concurrency, or pruning.
3. `errors` has one entry for each position that became null because of a
   failure, in response order. The reported path, `code`, and message belong to a
   failure that nulled the position. Which one is reported when there are several
   is not checked.
4. The runtime makes exactly the calls that `schedule.go` derives from the
   reference: one request for each distinct key of a field position, batches
   that respect `max_batch_size`, and no call for an object that an earlier
   failure nulled.
5. The query takes no longer than its longest chain of calls that wait for each
   other. Calls that could run concurrently but do not make it longer.
6. The generated queries exercise every feature often enough (`minimumShares`).

`TestCompletionOrderDoesNotMatter` repeats each query while its RPCs return in
other orders. The response body and the calls must stay the same.

Both tests run the query in a [`testing/synctest`](https://pkg.go.dev/testing/synctest)
bubble, so no real time passes while an RPC waits. They fail when goroutines wait
for each other or stay blocked after the response.

The reference reads field sources and nullability from the translated service.
A wrong translation that is consistent with itself is therefore not detected
here; the golden tests of the translation cover that.

Not covered: mutations and input object types.

## Running

From this directory:

```bash
go test ./...                                              # 100 random cases
go test ./... -rapid.checks=100000                         # more random cases
go test ./... -rapid.checks=3000 -rapid.seed=1             # the cases that CI runs
go test -race ./... -rapid.checks=1000                     # about ten times slower
```

A failure prints a shrunk case: the proto source, the query, the RPC answers, and
both results. It also prints a seed or a file under `testdata/rapid` that
reproduces the case. That reproduction stops working when the generators change,
so add the shrunk case as an ordinary test of the package that needs the fix.
