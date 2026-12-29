# Reviews example

A runnable Connect service that is also a GraphQL Federation subgraph. It
serves `Query`, `Mutation`, a `Review` entity, and a `User` type owned by
another subgraph.

The generated source schema for this subgraph is in
`gen/reviews/v1/reviewsv1graphqlconnect/reviews.v1.ReviewService.graphql`,
next to the generated Go code. It is the SDL file the plugin writes for the
`reviews.v1.ReviewService` service; pass it to your composition tool. The
example's `buf.gen.yaml` passes `federation=graphql` to
`protoc-gen-graphqlconnect`.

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

### Lookups

```bash
curl -sS http://localhost:8080/graphql/reviews \
  -H 'Content-Type: application/json' \
  --data '{"query":"{ review(id: \"r1\") { __typename id body author { id } } userById(id: \"u2\") { __typename id reviews { id } } }"}'
```

```json
{"data":{"review":{"__typename":"Review","id":"r1","body":"Great introduction","author":{"id":"u1"}},"userById":{"__typename":"User","id":"u2","reviews":[{"id":"r3"}]}}}
```

`review` is the `@lookup` field of the `Review` entity, backed by `GetReview`.
`userById` is the automatic internal lookup generated because this service adds
`User.reviews`; it returns the key and resolves `User.reviews` through
`ListReviewsByUser`. A missing review returns `null` without an error.

## Using Apollo Federation 2 with `federation=apollo2`

`federation` is required. To emit the same proto as an Apollo Federation 2
subgraph instead, change the plugin `opt:` in this directory's `buf.gen.yaml`
from `federation=graphql` to `federation=apollo2` and regenerate (`make
generate-go` from the repository root, or `buf generate` for this example).
The generated Go code keeps the same `ReviewServiceSubgraph` variable and the
SDL file keeps the same path, but its header says `# Federation: apollo2` and
its contents change:

- The SDL starts with
  `extend schema @link(url: "https://specs.apollo.dev/federation/v2.0", import: ["@key"])`.
- The declared lookup `review` is a plain `Query` field without `@lookup`.
- The automatic `userById` lookup is no longer generated. `User` is an extended
  type resolved by `_entities` as a key-only object.
- The runtime adds `Query._service: _Service!` and
  `Query._entities(representations: [_Any!]!): [_Entity]!` (with `scalar _Any`,
  `union _Entity`, and `type _Service`). They are not part of the SDL file.
  `_service { sdl }` returns the same SDL as the generated file, and `_entities`
  resolves `Review` through `GetReview` and `User` as a key-only object. The
  GraphQL queries above that use `review`, `author`, and `User.reviews` keep
  working; replace the `userById` query with `_entities`:

```bash
curl -sS http://localhost:8080/graphql/reviews \
  -H 'Content-Type: application/json' \
  --data '{"query":"{ _entities(representations: [{__typename: \"User\", id: \"u2\"}]) { ... on User { __typename id reviews { id } } } }"}'
```
