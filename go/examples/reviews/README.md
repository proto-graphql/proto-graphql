# Reviews example

A runnable Connect service that is also a GraphQL Federation subgraph. It
serves `Query`, `Mutation`, a `Review` entity, and a `User` type owned by
another subgraph.

The generated source schema for this subgraph is in
`gen/reviews/v1/reviewsv1graphqlconnect/reviews.v1.ReviewService.graphql`,
next to the generated Go code. It is the SDL file the plugin writes for the
`reviews.v1.ReviewService` service; pass it to your composition tool.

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
