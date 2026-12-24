# Reviews example

A runnable Connect service that is also a GraphQL Federation subgraph. The
proto is the `reviews` service from the design appendix: it serves `Query`,
`Mutation`, a `Review` entity, and a `User` type owned by another subgraph.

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

### Service SDL

```bash
curl -sS http://localhost:8080/graphql/reviews \
  -H 'Content-Type: application/json' \
  --data '{"query":"{ _service { sdl } }"}'
```

```json
{"data":{"_service":{"sdl":"extend schema\n  @link(url: \"https://specs.apollo.dev/federation/v2.0\", import: [\"@key\"])\n\ntype Query {\n  \"\"\"Query.review\"\"\"\n  review(id: ID!): Review\n  \"\"\"Query.reviewsByUser and User.reviews.\"\"\"\n  reviewsByUser(userId: ID!, pageSize: Int): [Review!]\n}\n\ntype Mutation {\n  \"\"\"Mutation.createReview\"\"\"\n  createReview(input: CreateReviewRequestInput!): CreateReviewResponse!\n}\n\ntype CreateReviewResponse {\n  review: Review\n}\n\ntype Review @key(fields: \"id\") {\n  id: ID!\n  body: String!\n  \"\"\"Reference to the User type owned by the users service.\"\"\"\n  author: User\n}\n\ntype User @key(fields: \"id\") {\n  id: ID!\n  \"\"\"Query.reviewsByUser and User.reviews.\"\"\"\n  reviews(pageSize: Int): [Review!]\n}\n\ninput CreateReviewRequestInput {\n  body: String!\n  authorId: ID!\n}\n"}}}
```

### Entities

```bash
curl -sS http://localhost:8080/graphql/reviews \
  -H 'Content-Type: application/json' \
  --data '{"query":"{ _entities(representations: [{__typename: \"Review\", id: \"r1\"}, {__typename: \"User\", id: \"u2\"}]) { __typename ... on Review { id body author { id } } ... on User { id reviews { id } } } }"}'
```

```json
{"data":{"_entities":[{"__typename":"Review","id":"r1","body":"Great introduction","author":{"id":"u1"}},{"__typename":"User","id":"u2","reviews":[{"id":"r3"}]}]}}
```

`Review` is resolved through `BatchGetReviews`. `User` belongs to another
subgraph, so this service returns the key only and resolves `User.reviews`
through `ListReviewsByUser`.
