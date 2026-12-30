# Reviews example

A runnable Connect service that is also an Apollo Federation 2 subgraph. It
serves `Query`, `Mutation`, a `Review` entity, and a `User` type owned by
another subgraph, plus the runtime `_service` and `_entities` fields.

The generated source schema for this subgraph is in
`gen/reviews/v1/reviewsv1graphqlconnect/reviews.v1.ReviewService.graphql`,
next to the generated Go code. It is the SDL file the plugin writes for the
`reviews.v1.ReviewService` service; pass it to your composition tool.

The example's `buf.gen.yaml` passes `federation=apollo2` to
`protoc-gen-graphqlconnect`. Regenerate the example with `make generate-go`
from the repository root or with `buf generate` using this directory's
configuration.

## Run the server

From the `go` directory:

```bash
go run ./examples/reviews
```

The server listens on `localhost:8080` by default; pass `-addr` to change it.
It serves Connect RPCs under `/reviews.v1.ReviewService/...` and GraphQL at
`/graphql/reviews`. Every RPC call, including calls made by GraphQL, passes
through the logging interceptor and is printed as `rpc /reviews.v1.ReviewService/...`.

## Try it with curl

### Query

```bash
curl -sS http://localhost:8080/graphql/reviews \
  -H 'Content-Type: application/json' \
  --data '{"query":"{ review(id: \"r1\") { id body author { id reviews { id body } } } }"}'
```

```json
{"data":{"review":{"id":"r1","body":"Great introduction","author":{"id":"u1","reviews":[{"id":"r1","body":"Great introduction"},{"id":"r2","body":"Useful details"}]}}}}
```

`author` is a reference to the `User` type from another subgraph, and
`User.reviews` is an RPC field added to that type.

### Lookups and entities

```bash
curl -sS http://localhost:8080/graphql/reviews \
  -H 'Content-Type: application/json' \
  --data '{"query":"{ review(id: \"r1\") { __typename id body author { id } } _entities(representations: [{__typename: \"User\", id: \"u2\"}]) { ... on User { __typename id reviews { id } } } }"}'
```

```json
{"data":{"review":{"__typename":"Review","id":"r1","body":"Great introduction","author":{"id":"u1"}},"_entities":[{"__typename":"User","id":"u2","reviews":[{"id":"r3"}]}]}}
```

`review` is the declared lookup field of the `Review` entity, backed by
`GetReview`, and is an ordinary `Query` field. `User` is an extended type from
another subgraph; `_entities` resolves it as a key-only object and resolves
`User.reviews` through `ListReviewsByUser`. A missing review returns `null`
without an error.

### Service SDL

```bash
curl -sS http://localhost:8080/graphql/reviews \
  -H 'Content-Type: application/json' \
  --data '{"query":"{ _service { sdl } }"}'
```

`_service.sdl` returns the subgraph SDL, which starts with
`extend schema @link(url: "https://specs.apollo.dev/federation/v2.0", import: ["@key"])`
and declares `Review` with `@key(fields: "id")`.

## Using the experimental GraphQL Federation dialect

`federation` also accepts `graphql`, which emits a subgraph of the GraphQL
Federation specification (draft). It is experimental: the specification is a
draft, so its output and behavior can change without notice. To try it, change
the plugin `opt:` in this directory's `buf.gen.yaml` from `federation=apollo2`
to `federation=graphql` and regenerate (`make generate-go` from the repository
root, or `buf generate` for this example). The generated Go code keeps the
same `ReviewServiceSubgraph` variable and the SDL file keeps the same path, but
its contents change:

- The SDL file header says `# Federation: graphql`, and the SDL starts without
  `extend schema @link(...)`.
- `review` is printed as `review(id: ID!): Review @lookup`.
- An automatic internal lookup `userById(id: ID!): User @lookup @internal` is
  added to `Query`. It returns the key and resolves `User.reviews` through
  `ListReviewsByUser`.
- The runtime adds no `_service` or `_entities` fields; querying them is a
  validation error. Replace the `_entities` query with `userById`:

```bash
curl -sS http://localhost:8080/graphql/reviews \
  -H 'Content-Type: application/json' \
  --data '{"query":"{ userById(id: \"u2\") { __typename id reviews { id } } }"}'
```
