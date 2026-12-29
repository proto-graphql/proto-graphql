# proto-graphql for Go

## What this is

This module turns a `connect.Server` service into a GraphQL federation subgraph
from proto annotations. You write the RPCs and a few options in proto, run
`buf generate`, and mount the generated subgraph on an HTTP mux. You do not
write any GraphQL schema, resolvers, or batch loaders by hand. GraphQL requests
call your RPCs through `connect.Server`, so interceptors and implementations run
exactly as they do for Connect requests.

The plugin argument `federation` is required and selects one of two dialects:

- `federation=apollo2` emits an Apollo Federation 2 subgraph that follows the
  Apollo Federation subgraph protocol (`_service` and `_entities`).
- `federation=graphql` emits a subgraph of the
  [GraphQL Federation specification (draft)](https://graphql.github.io/graphql-federation-spec/draft/).
  This dialect is experimental: the specification is a draft, so its output and
  behavior can change without notice as the specification changes.

One plugin run generates one dialect. Making the argument required keeps the
output format explicit in the build configuration: adding another format later
will not change the meaning of existing configurations.

## Prerequisites

- Go 1.26 or newer (see `go.mod` in this module).
- Connect for Go v2, `connectrpc.com/connect/v2`. This module does not work
  with connect-go v1.
- The `buf` CLI and the Go code generators listed in Getting started.

## Getting started

### 1. Annotate the proto

Declare the GraphQL fields an RPC resolves with `(graphql.rpc).resolvers`. Only
RPCs with at least one resolver are exposed.

```proto
syntax = "proto3";

package reviews.v1;

import "graphql/schema.proto";

option go_package = "example.com/reviews/gen/reviews/v1;reviewsv1";

message Review {
  string id = 1 [(graphql.field).id = true];
  string body = 2;
}

message GetReviewRequest {
  string id = 1 [(graphql.field).id = true];
}

message GetReviewResponse {
  Review review = 1;
}

service ReviewService {
  rpc GetReview(GetReviewRequest) returns (GetReviewResponse) {
    option (graphql.rpc) = {
      resolvers: [{ parent: "Query", field: "review", response_field: "review" }]
    };
  }
}
```

This produces:

```graphql
type Query {
  review(id: ID!): Review
}

type Review {
  id: ID!
  body: String!
}
```

### 2. Set up `graphql/schema.proto` and install the generators

The annotations in this guide are defined in `graphql/schema.proto`. It is
published as the Buf module `buf.build/proto-graphql/proto-graphql`. Add the
module to `deps` in your `buf.yaml` and run `buf dep update`:

```yaml
version: v2
modules:
  - path: proto
deps:
  - buf.build/proto-graphql/proto-graphql
```

```bash
buf dep update
```

If you use managed mode, disable it for this dependency module so its
`go_package` is not overwritten. In the `buf.gen.yaml` template:

```yaml
managed:
  enabled: true
  override:
    - file_option: go_package_prefix
      value: example.com/reviews/gen
  disable:
    - module: buf.build/proto-graphql/proto-graphql
```

Generated Go code imports `github.com/proto-graphql/proto-graphql/go/graphqlpb`
for the option extension types, so add this Go module to your project as well:

```bash
go get github.com/proto-graphql/proto-graphql/go
```

Install the three generators used by `buf generate`:

```bash
go install google.golang.org/protobuf/cmd/protoc-gen-go@latest
go install connectrpc.com/connect/v2/cmd/protoc-gen-connect-go@latest
go install github.com/proto-graphql/proto-graphql/go/cmd/protoc-gen-graphqlconnect@latest
```

Then use this `buf.gen.yaml` in your repository:

```yaml
version: v2
plugins:
  - local: protoc-gen-go
    out: gen
    opt: paths=source_relative
  - local: protoc-gen-connect-go
    out: gen
    opt: paths=source_relative
  - local: protoc-gen-graphqlconnect
    out: gen
    opt: paths=source_relative,federation=apollo2
```

The `federation` argument is required. Use `federation=apollo2` for the Apollo
Federation 2 subgraph protocol or `federation=graphql` (experimental) for the
GraphQL Federation specification (draft; its output and behavior can change
without notice). Omitting it, passing an unknown or empty value, or passing two
different values fails generation without writing any file.

The repository's example uses a version-pinned template that runs the plugins
with `go run` and writes under `go/examples/reviews/gen`; it is only a
reference for pinning versions:
[`examples/reviews/buf.gen.yaml`](examples/reviews/buf.gen.yaml).

For a proto at `reviews/v1/reviews.proto`, the plugin writes
`gen/reviews/v1/reviewsv1graphqlconnect/reviews.graphqlconnect.go` (under
whatever `out` you configure). It defines:

```go
var ReviewServiceSubgraph = graphqlconnect.NewSubgraph(`...`)
```

The generated package is the proto's Go package name plus `graphqlconnect`
(`reviewsv1` becomes `reviewsv1graphqlconnect`), and the variable is the
service's Go name plus `Subgraph` (`ReviewServiceSubgraph`). The file is placed
next to the generated Go code under a `...graphqlconnect` directory. The
`paths` and `module` options follow the usual `protoc-gen-go` rules; a proto
file must have a Go import path (`go_package` or an `M` mapping) or generation
fails.

The plugin writes one SDL file per service that gets an `XxxSubgraph` variable,
in the same directory as the Go file and named after the proto service's
fully-qualified name. For the example above it is
`gen/reviews/v1/reviewsv1graphqlconnect/reviews.v1.ReviewService.graphql`.
Services without any resolver get no Go variable and no SDL file. The file
starts with a generated-code comment naming the proto source, the service, and
the federation dialect, followed by the subgraph's source schema SDL. In the
`apollo2` dialect its contents are the same subgraph SDL that `_service { sdl }`
returns; the `graphql` dialect has no runtime SDL endpoint, so the file is the
SDL source schema. Pass this file as the source schema to the tool that composes
your subgraphs. This tool only writes the file: it does not upload the file to
a registry and does not compose schemas. Output paths are compared
case-insensitively in every environment, because case-insensitive filesystems
treat paths that differ only in case as the same file. Generation fails if two
outputs of the plugin (Go files and SDL files) have the same path or paths that
differ only in case.

### 3. Mount it on your server

Register the Connect service on the server as usual, mount Connect, then mount
the generated subgraph at an explicit path. The generated packages below come
from the `example.com/reviews` module path used in the proto above; replace it
with your own module path:

```go
import (
	"net/http"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	reviewsv1connect "example.com/reviews/gen/reviews/v1/reviewsv1connect"
	reviewsv1graphqlconnect "example.com/reviews/gen/reviews/v1/reviewsv1graphqlconnect"
	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
)

server := connect.NewServer(interceptor)
reviewsv1connect.RegisterReviewServiceHandler(server, impl)

mux := http.NewServeMux()
connecthttp.Mount(mux, server)
if err := graphqlconnect.Mount(mux, "/graphql/reviews", server,
	reviewsv1graphqlconnect.ReviewServiceSubgraph,
); err != nil {
	return err
}
```

Every custom scalar used by the generated schema must have a codec registered
with `WithScalar`. The `reviews` example uses only built-in scalars, so its
mount call omits `WithScalar`; for a schema with `google.protobuf.Timestamp`
(`DateTime`), for example, add:

```go
if err := graphqlconnect.Mount(mux, "/graphql/reviews", server,
	reviewsv1graphqlconnect.ReviewServiceSubgraph,
	graphqlconnect.WithScalar("DateTime", graphqlconnect.DateTimeISO8601),
); err != nil {
	return err
}
```

## Writing the proto

Options are defined in
[`proto/graphql/schema.proto`](../proto/graphql/schema.proto); its comments
document every option field. The sections below describe what each construct
produces.

### Federation

The `federation=apollo2` plugin argument emits an Apollo Federation 2 subgraph.
The source schema SDL starts with
`extend schema @link(url: "https://specs.apollo.dev/federation/v2.0", import: [...])`.
The import list contains `@key` and `@shareable` when they are used, and is
omitted when neither is used.

| Construct | Emitted schema |
| --- | --- |
| Entity | `type Review @key(fields: "id")` |
| Declared lookup (`internal` not set) | `review(id: ID!): Review` (an ordinary `Query` field) |
| `internal: true` lookup | Omitted from `Query` (in the SDL and the runtime schema); the entity is resolved only through `_entities` |
| Type from another subgraph, reference only | `type User @key(fields: "id", resolvable: false) { id: ID! }` |
| Type from another subgraph with added fields | `type User @key(fields: "id") { ... }` |
| Shareable type | `@shareable` |

The runtime adds `Query._service: _Service!`,
`Query._entities(representations: [_Any!]!): [_Entity]!`, `scalar _Any`,
`union _Entity`, and `type _Service` to the schema it serves. They are not part
of the source schema SDL.

#### Choosing a dialect

The `federation` argument is required and has no default. Choose
`federation=apollo2` when your gateway and composition tools implement the
Apollo Federation subgraph protocol. Choose `federation=graphql` when you want
to try the GraphQL Federation specification (draft) with tools that implement
it; remember that the `graphql` dialect is experimental and may change without
notice.

#### GraphQL Federation dialect (`federation=graphql`, experimental)

`federation=graphql` emits a subgraph of the
[GraphQL Federation specification (draft)](https://graphql.github.io/graphql-federation-spec/draft/).
The specification is a draft, so this dialect is experimental: its output and
behavior can change without notice as the specification changes. Checks and
errors are the same as in `federation=apollo2`; only the SDL and the runtime
surface differ.

| Construct | `federation=apollo2` | `federation=graphql` (experimental) |
| --- | --- | --- |
| SDL header | `extend schema @link(url: "https://specs.apollo.dev/federation/v2.0", import: [...])`; imports only the `@key` and `@shareable` it uses | Nothing |
| Declared lookup (`internal` not set) | `review(id: ID!): Review` (an ordinary `Query` field) | `review(id: ID!): Review @lookup` |
| `internal: true` lookup | Omitted from `Query` (in the SDL and the runtime schema); the entity is resolved only through `_entities` | `review(id: ID!): Review @lookup @internal`; remains a `Query` field in the runtime schema |
| Automatic lookup for a type from another subgraph with added fields | Not generated; `_entities` returns the type as a key-only object | `userById(id: ID!): User @lookup @internal`; returns an object holding only the key argument |
| Type from another subgraph, reference only | `type User @key(fields: "id", resolvable: false) { id: ID! }` | `type User @key(fields: "id") { id: ID! }` |
| Runtime-only fields | `Query._service: _Service!`, `Query._entities(representations: [_Any!]!): [_Entity]!`, `scalar _Any`, `union _Entity`, and `type _Service` are added by the runtime; they are not part of `sdl.Print` or the SDL file | None; `_service` and `_entities` are not defined and fail query validation |

The automatic lookup name is `<lowerCamelTypeName>By<UpperCamelKeyName>` (for
example `userById`): the lower-cased type name followed by `By` and the
upper-cased key field name. In the `graphql` dialect automatic lookups have
`@lookup @internal`, no description, and no RPC, are appended after declared
`Query` fields in type-name order, and conflict with a declared `Query` field
name or another automatic lookup name (generation error).

The SDL file uses the specification's directives (`@key`, `@lookup`,
`@internal`, `@shareable`) without definitions, in the same form as the
specification's examples. Tools that implement the specification carry these
definitions themselves. If the tool you use requires definitions in the
document, add the definitions that tool requires, including each directive and
the scalar types of its arguments (for example, the type of `@key`'s `fields`
argument), to a copy of the file before passing it to composition. Do not edit
the generated file itself, because regenerating it overwrites the file.

The `graphql` dialect does not support the specification's other directives
(`@is`, `@require`, `@provides`, `@external`, `@override`, `@inaccessible`,
`@interfaceObject`), and does not support variable batching.

### Query and Mutation fields

`resolvers` declares one GraphQL field per element. `parent` is `Query`,
`Mutation`, or an object type name. `field` defaults to the camelCase of the RPC
name. Every request field not filled by a binding becomes a GraphQL argument,
with the same name rules and nullability rules as input fields. `response_field`
picks one field of the response as the result; without it, the whole response
message becomes the return type and must become an object type.

```proto
message GetReviewRequest {
  string id = 1 [(graphql.field).id = true];
}

message GetReviewResponse {
  Review review = 1;
}

message ListReviewsByUserRequest {
  string user_id = 1 [(graphql.field).id = true];
  optional int32 page_size = 2;
}

message ListReviewsByUserResponse {
  repeated Review reviews = 1;
}

service ReviewService {
  rpc GetReview(GetReviewRequest) returns (GetReviewResponse) {
    option (graphql.rpc) = {
      resolvers: [{ parent: "Query", field: "review", response_field: "review" }]
    };
  }

  rpc ListReviewsByUser(ListReviewsByUserRequest) returns (ListReviewsByUserResponse) {
    option (graphql.rpc) = {
      resolvers: [{ parent: "Query", field: "reviewsByUser", response_field: "reviews" }]
    };
  }
}
```

```graphql
type Query {
  review(id: ID!): Review
  reviewsByUser(userId: ID!, pageSize: Int): [Review!]
}
```

A mutation receives its whole request as one non-null `input` argument of the
request's input type:

```proto
message CreateReviewRequest {
  string body = 1;
  string author_id = 2 [(graphql.field).id = true];
}

message CreateReviewResponse {
  Review review = 1;
}

service ReviewService {
  rpc CreateReview(CreateReviewRequest) returns (CreateReviewResponse) {
    option (graphql.rpc) = { resolvers: [{ parent: "Mutation" }] };
  }
}
```

```graphql
type Mutation {
  createReview(input: CreateReviewRequestInput!): CreateReviewResponse!
}

input CreateReviewRequestInput {
  body: String!
  authorId: ID!
}

type CreateReviewResponse {
  review: Review
}
```

`google.protobuf.Empty` is special. An empty request adds no arguments (and no
`input`); an empty response makes the field return a non-null `Boolean` that is
always `true`. `response_field` is not allowed with an empty response, and an
empty message you define yourself is not treated this way.

```proto
rpc Ping(google.protobuf.Empty) returns (google.protobuf.Empty) {
  option (graphql.rpc) = { resolvers: [{ parent: "Query" }] };
}
```

```graphql
type Query {
  ping: Boolean!
}
```

An RPC may have several resolvers and expose several fields. `bindings` is not
allowed when `parent` is `Query` or `Mutation`; `ignore: true` on
`(graphql.rpc)` keeps the RPC out of the schema; `(graphql.rpc).resolvers`
without a field name uses the camelCase RPC name.

A service with at least one resolver must produce at least one `Query` field;
otherwise generation fails with an error. The check is the same in both
dialects: an internal lookup and the automatic lookup of a type from another
subgraph with added fields count as `Query` fields for this check even in
`federation=apollo2`, where they are not emitted, because `federation=graphql`
emits them on `Query` (with `@lookup @internal`) and the accepted protos must
not depend on the chosen dialect. A service with no resolvers (no GraphQL
options, only `batch` declarations, or only ignored RPCs) generates nothing and
is not an error.

### Fields on object types

Bind request fields to fields of the parent value with `bindings`. Bound
request fields disappear from the GraphQL arguments; the remaining request
fields stay as arguments. The parent field must be backed by a proto field (or
the key field of a type defined by another subgraph), and its proto kind and
list shape must match the request field.

```proto
rpc ListReviewsByUser(ListReviewsByUserRequest) returns (ListReviewsByUserResponse) {
  option (graphql.rpc) = {
    resolvers: [
      { parent: "Query", field: "reviewsByUser", response_field: "reviews" },
      {
        parent: "User"
        field: "reviews"
        response_field: "reviews"
        bindings: [{ request_field: "user_id", parent_field: "id" }]
      }
    ]
  };
}
```

```graphql
type Query {
  reviewsByUser(userId: ID!, pageSize: Int): [Review!]
}

type User @key(fields: "id") {
  id: ID!
  reviews(pageSize: Int): [Review!]
}
```

Without a batch declaration, the runtime calls this RPC once per parent object
(concurrently for sibling parents). To group parents into one call, declare the
RPC as BatchGet-shaped with `batch`:

```proto
message BatchGetUserReviewsRequest {
  repeated string user_ids = 1 [(graphql.field).id = true];
}

message BatchGetUserReviewsResponse {
  repeated Review reviews = 1;
}

rpc BatchGetUserReviews(BatchGetUserReviewsRequest) returns (BatchGetUserReviewsResponse) {
  option (graphql.rpc) = {
    batch: { key_field: "user_ids" entity_field: "reviews" entity_key: "author_id" group: true }
    resolvers: [{
      parent: "User"
      field: "reviews"
      bindings: [{ request_field: "user_ids", parent_field: "id" }]
    }]
  };
}
```

```graphql
type User @key(fields: "id") {
  id: ID!
  reviews: [Review!]!
}
```

A batch field must declare exactly one binding, and its `request_field` must be
`batch.key_field`. `batch.key_field` must be a repeated string or 32/64-bit
integer request field; it is runtime wiring and does not need to be exposed in
GraphQL (an ignored or `Output only` field is allowed). `batch.entity_field`
must be a repeated message output field (not ignored and not `Input only`);
`batch.entity_key` must be a non-repeated string or integer field whose proto
type is exactly the same as the element type of `batch.key_field` (for example,
`int64` and `uint64` do not match). When the parent type belongs to this
service, the parent field must also be non-repeated and have that same proto
type. `response_field` is not allowed on a batch field.

Fields that carry the key of the same type must map to the same GraphQL type:
set `(graphql.field).id = true` consistently on them. In this example
`user_ids` maps to `ID`, matching the `User.id` key carried by the reference
`author_id` above; if one side lacks `id = true`, generation fails with a key
type conflict.

`group: true` makes the field a list: one key may match several entities, a
missing key or no matches returns an empty list, and the field type is
`[Entity!]!`. Without `group`, the field is a single nullable entity: no match
returns `null`, and more than one match for the same key is an error. The
runtime collects the parent keys at the same field position (including across
nested lists), deduplicates them, calls the RPC in chunks of at most
`batch.max_batch_size` keys (`0` means unlimited), and matches results by
`batch.entity_key` regardless of response order. `batch` applies to lookup
fields and object-type fields. A `Query` or `Mutation` field on the same RPC
without `federation.lookup` calls the RPC directly, with normal arguments and
return values, so it does not use `batch`.

For a batch field, a zero value of a proto3 field without presence (such as the
empty string or `0`) is a key and is sent to the RPC; it is not treated as a
missing key. A key is treated as missing only when a field with explicit
presence (such as an `optional` field) is unset.

### Entities

Mark an entity with one key field using `(graphql.object_type).federation.key`,
and declare a lookup for it with a resolver on `Query` that sets
`federation: { lookup: true }`. A lookup declares the entry point that extracts
the entity by its key. In `federation=apollo2` a declared lookup is an ordinary
`Query` field, and `_entities` also resolves the entity through the declared
lookup RPC. In `federation=graphql` (experimental) the lookup field is printed
with `@lookup` and the entity is resolved through that lookup field (see
Federation).

A Get-form lookup is an RPC without `batch`. Its request fields become the
arguments as usual, and `response_field` may select a non-repeated entity field
of the response (or the whole response message may be the entity):

```proto
message Review {
  option (graphql.object_type).federation = { key: ["id"] };

  string id = 1 [(graphql.field).id = true];
  string body = 2;
}

message GetReviewRequest {
  string id = 1 [(graphql.field).id = true];
}

message GetReviewResponse {
  Review review = 1;
}

service ReviewService {
  rpc GetReview(GetReviewRequest) returns (GetReviewResponse) {
    option (graphql.rpc) = {
      resolvers: [{
        parent: "Query"
        field: "review"
        response_field: "review"
        federation: { lookup: true }
      }]
    };
  }
}
```

```graphql
type Query {
  review(id: ID!): Review
}

type Review @key(fields: "id") {
  id: ID!
  body: String!
}
```

A BatchGet-form lookup declares `batch`; the resolver has no bindings,
`batch.group` and `response_field` are not allowed, and other request fields
are not arguments and must be nullable inputs (or deprecated):

```proto
message BatchGetReviewsRequest {
  repeated string ids = 1;
}

message BatchGetReviewsResponse {
  repeated Review reviews = 1;
}

service ReviewService {
  rpc BatchGetReviews(BatchGetReviewsRequest) returns (BatchGetReviewsResponse) {
    option (graphql.rpc) = {
      batch: { key_field: "ids" entity_field: "reviews" entity_key: "id" }
      resolvers: [{
        parent: "Query"
        field: "review"
        federation: { lookup: true }
      }]
    };
  }
}
```

In `federation=apollo2` a BatchGet-form lookup is a plain `Query` field and
`_entities` resolves the entity through the batch RPC. In `federation=graphql`
it is printed with `@lookup` the same way as the Get form, and the entity is
resolved through that lookup field.

Rules checked when generating and mounting:

- The key is exactly one exposed string or 32/64-bit integer field of the
  message; repeated fields, oneof members, and composite or multiple keys are
  rejected.
- A lookup field is on `Query`, returns a single nullable entity of this
  service (not a list, union, scalar, `google.protobuf.Empty`, or message
  without a key), and has exactly one non-null, non-list argument whose name,
  GraphQL type, and proto kind match the entity's key field.
  `output_nullability: NON_NULL` on the response field does not make the lookup
  field non-null.
- For the Get form, the arguments are built from the request fields; a
  mismatch is a generation error that names the expected key field and
  suggests `(graphql.field).name`, `(graphql.field).id`, and
  `(graphql.field).ignore = true` for other request fields.
- For the BatchGet form, `batch.entity_field` must be a repeated field of the
  entity message, `batch.entity_key` must be the entity's key field, and
  `batch.key_field` must be a repeated string or 32/64-bit integer field whose
  element type matches the key.
- An entity has at most one lookup field, and a message with a key that this
  service returns needs a lookup field.
- `federation.internal = true` requires `federation.lookup = true` on the same
  resolver. In `federation=apollo2` an internal lookup is omitted from `Query`
  and resolved only through `_entities`; in `federation=graphql` it remains a
  `Query` field and is printed with `@lookup @internal`.
- A streaming RPC cannot be a lookup field.

In `federation=apollo2` the source schema SDL starts with the `@link`
declaration and prints `@key` (with `resolvable: false` on reference-only types
from another subgraph) and `@shareable` on types. In `federation=graphql` it
starts without a header and prints `@lookup` and `@internal` on lookup fields.
`@deprecated(...)` is printed on deprecated fields, arguments, and enum values.
It does not print directive definitions; the composition tool provides the
federation directives.

### Types from another subgraph

Point a key-holding field at an entity from another subgraph with
`federation.reference`:

```proto
message Review {
  option (graphql.object_type).federation = { key: ["id"] };

  string id = 1 [(graphql.field).id = true];
  string body = 2;
  // Reference to the User type owned by the users service.
  string author_id = 3 [(graphql.field) = {
    id: true
    federation: { reference: { type: "User", key: "id", name: "author" } }
  }];
}
```

```graphql
type Review @key(fields: "id") {
  id: ID!
  body: String!
  """Reference to the User type owned by the users service."""
  author: User
}

type User @key(fields: "id") {
  id: ID!
}
```

`type`, `key`, and `name` are all required. The annotated field must be a
string or 32/64-bit integer field, or a repeated field of one; it cannot be an
entity key field or a oneof member. In the output type the annotated field is
replaced by `name` (input types keep the original field). The reference field
is nullable by default; set `output_nullability: NON_NULL` to make it non-null.
For a single reference, a zero-valued key resolves to `null` (or an error when
the reference field is non-null). For a repeated reference, a zero-valued
element is not returned as null: list elements are non-null, so it is an
element error and the list field becomes null (or bubbles up when the list
itself is non-null). A repeated field produces a list.

If the referenced type has a lookup field in this service, the reference is
resolved through that entity's lookup RPC. A BatchGet-form lookup batches
references at the same field position (the same parent type and response key)
into one call; a Get-form lookup calls the RPC once per unique key at each field
position. References at different field positions call the RPC separately even
when they point at the same entity type, and their results are not reused. A
`NOT_FOUND` error from a Get-form lookup is treated as a missing result. A
reference to a type with no lookup field, or to the automatic lookup of a type
defined by another subgraph, holds only the key.

You can also add fields to a type from another subgraph by using its GraphQL
name as `parent`. `bindings` is required in that case and must use a single
`parent_field` (the entity key):

```proto
rpc ListReviewsByUser(ListReviewsByUserRequest) returns (ListReviewsByUserResponse) {
  option (graphql.rpc) = {
    resolvers: [{
      parent: "User"
      field: "reviews"
      response_field: "reviews"
      bindings: [{ request_field: "user_id", parent_field: "id" }]
    }]
  };
}
```

```graphql
type User @key(fields: "id") {
  id: ID!
  reviews(pageSize: Int): [Review!]
}
```

For a type extended with fields, the automatic lookup name
(`<lowerCamelTypeName>By<UpperCamelKeyName>`, for example `userById`) is
reserved in both dialects. In `federation=apollo2` the automatic lookup is not
emitted as a `Query` field; `_entities` returns the extended type as a key-only
object whose added RPC fields resolve from the key. In `federation=graphql`
(experimental) it is emitted on `Query` as `userById(id: ID!): User @lookup
@internal` and returns an object holding only the key, on which the added RPC
fields resolve. Because the `graphql` dialect puts a field with that name on
`Query`, a declared `Query` field or another automatic lookup with that name is
a generation error in both dialects. An internal lookup field name is also
checked against declared `Query` field names, automatic lookup names, and other
internal lookup field names, because the `graphql` dialect emits internal
lookups on `Query` as well.

The generated type depends on what the service does with it:

| Service has | Emitted type | Resolution |
| --- | --- | --- |
| A lookup for it | Entity with all fields and `@key(fields: "id")` | The entity's lookup RPC (Get or BatchGet form) |
| Adds fields to a type from another subgraph | Key field plus added fields, `@key(fields: "id")`, and (in `graphql`) the automatic internal lookup on `Query` | The key-only value (from the automatic lookup in `graphql`, or `_entities` in `apollo2`); added fields call RPCs |
| Only a reference to it | Key field only, `@key(fields: "id")` (`resolvable: false` in `apollo2`), and no lookup | Reference field holds the key |

In `apollo2` an extended type from another subgraph is an `_Entity` member and is
returned as a key-only object by `_entities`; a reference-only type is excluded
from `_Entity`.

The key's GraphQL type comes from the proto field carrying it. All places that
point to the same external type must agree on the key field name and type, and
fields carrying the same key must agree on `(graphql.field).id`, other scalar
options, and the proto kind of the field (for example, string and int32 cannot
be mixed even when both map to `ID`), or generation fails.

### Shareable types

Mark a type shareable in proto with `federation.shareable`, or from the plugin
arguments with `shareable=<fully-qualified proto message name>` when you cannot
edit the proto:

```proto
message Money {
  option (graphql.object_type).federation = { shareable: true };

  string currency = 1;
  int32 amount = 2;
}
```

```graphql
type Money @shareable {
  currency: String!
  amount: Int!
}
```

Shareable is not inferred: types from other subgraphs created by references or
bindings are not shareable. `@shareable` appears in the schema only when a type
uses it. `federation.shareable` requires an output
object type: it is a generation error on a message that becomes a `squash_union`,
an interface, a mapped scalar, or is ignored. A message reached only as an input
type has no object type, so `shareable` (like `federation.key`) does not apply
there. A message with both `(graphql.object_type).ignore` and
`federation.shareable` is an error regardless of how it is reached (request,
response, output field, or input field); a message excluded by
`(graphql.schema).ignore` is outside the check, so its `shareable` does not
error.

### Type conversion highlights

The default scalar mapping is:

| Proto type | GraphQL type |
| --- | --- |
| `int32`, `uint32`, `sint32`, `fixed32`, `sfixed32` | `Int` |
| `int64`, `uint64`, `sint64`, `fixed64`, `sfixed64` | `Int64` |
| `float`, `double` | `Float` |
| `string` | `String` |
| `bool` | `Boolean` |
| `bytes` | `Byte` |
| `google.protobuf.*Value` wrappers | Same as the inner type, nullable (override by the wrapper's full message name) |
| `google.protobuf.Timestamp` | `DateTime` |
| Any field with `(graphql.field).id = true` | `ID` |

Other messages become object types (and input types named `<Type>Input`).
Only types reachable from the service's RPC declarations and resolved entities
are emitted. Fields whose message or enum type is ignored are omitted from the
affected generated types: input fields, query and object-field arguments, BatchGet
request fields, and the fields of a message used as an input type all use the
same rule for ignored input types, and output object types use it for ignored
output types. A scalar-mapped message is not dropped by
`(graphql.input_type).ignore` because it becomes a scalar.
`(graphql.input_type).ignore` affects only the input side; the message still
becomes an object type when used in output. Request wiring named by
`bindings.request_field` or `batch.key_field` does not need to be exposed in
GraphQL (ignore, `Output only`, or an ignored input type is allowed), because
the runtime fills those fields from proto values. Response values named by
`response_field` or `batch.entity_field` must be exposed as output; a field or
type that is ignored there is a generation error, as is an ignored field named
by `federation.key` for an entity. Field and message names default to the proto
JSON/camelCase names;
`(graphql.field).name` and `(graphql.object_type).name` override them (oneof
member fields that become union members have no field name, so
`(graphql.field).name` does not apply there; member fields of a OneOf Input
Object do have field names and follow the input field naming rules), and
`(graphql.schema).type_prefix` prefixes type names. Name collisions, invalid
GraphQL names, reserved type names (`Query`, `Mutation`, `Subscription`,
built-in scalars, `FieldSelectionSet`, `FieldSelectionMap`, and the runtime
names `_Any`, `_Entity`, `_Service`, `federation__FieldSet`, `link__Import`,
`link__Purpose`), reserved `Query` field names (`_service`, `_entities`), and
duplicate fields are generation errors. The runtime names (`_Any`, `_Entity`,
`_Service`, `_service`, `_entities`, `federation__FieldSet`, `link__Import`,
`link__Purpose`) are reserved in both `federation=apollo2` and
`federation=graphql` so the same proto produces the same result in either
dialect; in particular, the `graphql` dialect declares no runtime fields, but
reserves `_service` and `_entities` so a proto cannot use names that the
`apollo2` dialect adds to `Query`. Using `_service` or `_entities` as a
`Mutation` field or an object field is allowed.

Leading comments on messages, fields, RPCs, enums, enum values, and oneofs
become the GraphQL description of the generated type or field, including
behavior words such as `Required.`. Descriptions are preserved verbatim in the
source schema SDL, so do not put internal comments on proto declarations you
expose. `deprecated = true` on fields, enum values, and RPCs adds
`@deprecated(reason: "...")` to the generated field or enum value with a
generated reason; deprecation on an enclosing message, enum, or file is
inherited by its fields and values. For example:

```proto
// A review comment.
message Comment {
  // Required. Body text.
  string body = 1;
  // Old field.
  string old = 2 [deprecated = true];
}
```

```graphql
"""A review comment."""
type Comment {
  """Required. Body text."""
  body: String!
  """Old field."""
  old: String! @deprecated(reason: "reviews.v1.Comment.old is mark as deprecated in a *.proto file.")
}
```

Nullability is determined as follows:

- `output_nullability` or `input_nullability` in `(graphql.field)` sets the
  field nullable (`NULLABLE`) or non-null (`NON_NULL`) and overrides the
  defaults below. One exception: an input field that is deprecated is always
  nullable, even when `input_nullability: NON_NULL` is specified.
- Oneof member fields that become union members have no field name or
  nullability, so `(graphql.field).name` and `output_nullability` do not apply
  to them in output types. Fields of a OneOf Input Object are always nullable;
  `(graphql.field).name` and `input_nullability: NULLABLE` are accepted, while
  `input_nullability: NON_NULL` and a `Required` comment on a member are
  generation errors.
- Without an option, a proto3 `optional` field is nullable. A `Required`
  comment does not override `optional`; use an explicit nullability option to
  make it non-null.
- Without an option, message and enum fields are nullable by default, except
  that a proto2 `required` field or a `Required` behavior comment makes them
  non-null. Scalar fields are non-null by default.
- Lists are `[T!]` with non-null elements; the list itself is non-null only
  when the field is non-null by the rules above (for example a repeated scalar
  field, a proto2 `required` field, or a `Required` comment).
- `Required`, `Input only`, and `Output only` behavior comments are recognized
  in the first two dot-separated sentences of the leading comment. `Required`
  marks a field or oneof non-null (on a oneof, the input field or argument
  selecting it is non-null); `Input only` removes the field or oneof from output
  types; `Output only` removes it from input types.
- Deprecated input fields and members of OneOf Input Objects are nullable and
  keep `@deprecated(...)`.

Root fields returned via `response_field` take that field's nullability.
Whole-response fields and Mutation `input` arguments are non-null. References
are nullable unless `output_nullability: NON_NULL` is set. Fields of a message
with no exposed fields get a `_: Boolean` noop field.

Enums:

```proto
enum Status {
  STATUS_UNSPECIFIED = 0;
  STATUS_OPEN = 1;
  STATUS_CLOSED = 2 [(graphql.enum_value).ignore = true];
  STATUS_NEW = 3;
}
```

```graphql
enum Status {
  OPEN
  NEW
}
```

The `<ENUM_NAME>_UNSPECIFIED` zero value is omitted and maps to `null` in a
nullable output position (an error in a non-null position). Other values have
the `<ENUM_NAME>_` prefix removed. Ignored values and unknown numbers produce
output errors, and an enum with no remaining values is a generation error;
enum aliases with duplicate numbers are not supported.

Oneofs become unions in output types and OneOf Input Objects (`@oneOf`) in
input types:

```proto
message Parent {
  // Required. disallow not_set.
  oneof required_choice {
    A a = 1;
    B b = 2;
  }
  oneof optional_choice {
    A c = 3;
    B d = 4;
  }
}

message Use {
  Parent parent = 1;
}
```

```graphql
type Parent {
  """Required. disallow not_set."""
  requiredChoice: ParentRequiredChoice!
  optionalChoice: ParentOptionalChoice
}

"""Required. disallow not_set."""
union ParentRequiredChoice = A | B

union ParentOptionalChoice = A | B

input ParentInput {
  """Required. disallow not_set."""
  requiredChoice: ParentRequiredChoiceInput!
  optionalChoice: ParentOptionalChoiceInput
}

"""Required. disallow not_set."""
input ParentRequiredChoiceInput @oneOf {
  a: AInput
  b: BInput
}

input ParentOptionalChoiceInput @oneOf {
  c: AInput
  d: BInput
}
```

In an output type, oneof members must be messages that become object types;
scalar, enum, and `id` members are rejected.

In input types (message input types, `Mutation` `input`, and Query or
object-field arguments), each oneof becomes one field or argument. Its name
follows the output union field rule (camelCase of the oneof name), and its type
is the union type name with `Input` appended: `ParentRequiredChoiceInput` above.
The OneOf Input Object is marked `@oneOf`, a built-in GraphQL directive that is
not declared in the SDL. An argument is named and typed the same way, and a
BatchGet-shaped request expands its oneof into an argument the same way. OneOf Input Objects have the same type
name checks and collision errors as other types.

The fields of a OneOf Input Object are the oneof members exposed in input, named
and typed by the normal input field rules (`(graphql.field).name`, scalar
mapping, `id`, enums, message input types, and wrappers). They are always
nullable; `graphql` clients must supply exactly one field with a non-null value.
Every input type in the generated schema must allow at least one finite value: a
OneOf Input Object needs a member whose type can represent a value, and a
non-OneOf input type cannot require a non-null, non-list field whose type only
cycles back to it. Generation fails when an input type cannot represent any
finite value (for example a `squash_union` message whose only member is itself,
or a `Required.` oneof whose only member returns to the message). The error names
the required field and the uninhabitable type it points to, or the OneOf members
and their types; remove the non-null or `Required.` requirement or add a field
or member whose type can represent a value.
`input_nullability: NON_NULL` and a `Required` comment on a member are
generation errors because a OneOf Input Object field cannot be non-null;
`input_nullability: NULLABLE` is accepted. Member deprecation works like other
input fields. Members omitted from input (`(graphql.field).ignore = true`,
`Output only`, or an ignored input type) are not fields of the OneOf Input
Object. A oneof with no members exposed in input is omitted entirely: no field
or argument and no OneOf Input Object type, and no error. An `Output only` oneof
is omitted from input types; an `Input only` oneof is omitted from output
types. The oneof description becomes the description of both the field or
argument and the OneOf Input Object; the `Required` comment on the oneof makes
the input field or argument non-null.

Scalar and enum members are ordinary fields of the OneOf Input Object, so a
request with mixed member kinds works without options:

```proto
enum Status {
  STATUS_UNSPECIFIED = 0;
  STATUS_OPEN = 1;
}

message SearchRequest {
  oneof query {
    string text = 1;
    int32 count = 2;
    Status status = 3;
  }
}
```

```graphql
type Query {
  search(query: SearchRequestQueryInput): [Result!]
}

input SearchRequestQueryInput @oneOf {
  text: String
  count: Int
  status: Status
}

enum Status {
  OPEN
}
```

If a binding binds a oneof member, that oneof produces no argument or input
type. Binding two members of the same oneof is a generation error. A BatchGet-form
lookup request cannot take a non-null oneof either: a required oneof counts
as a non-null request field and is a generation error just like any other
non-null request field besides `batch.key_field`.

`(graphql.object_type).squash_union = true` turns a message whose fields are all
in exactly one oneof into a union at the message name in output, and into a
OneOf Input Object at the message's input type name in input:

```proto
message Content {
  option (graphql.object_type).squash_union = true;
  oneof content {
    Blog blog = 1;
    Video video = 2;
  }
}

message Post {
  string title = 1;
  Content content = 2;
}
```

```graphql
type Post {
  title: String!
  content: Content
}

union Content = Blog | Video

input PostInput {
  title: String!
  content: ContentInput
}

input ContentInput @oneOf {
  blog: BlogInput
  video: VideoInput
}
```

The input type is the message's own input type name (`ContentInput`, affected by
`name` overrides and `type_prefix`), not an intermediate type for the oneof. Its
fields follow the OneOf Input Object member rules above, and a field whose type
is the message keeps the normal message field nullability rule (single or
repeated). The squash conditions (exactly one non-synthetic oneof, no fields
outside it, the oneof not ignored) are checked when the message is used only as
input too, including a request used only by a BatchGet-form lookup field without
resolver fields, and an error is reported once even when the message is used in
both output and input. A BatchGet-form lookup request cannot be a squash_union
message because `batch.key_field` must be repeated outside the oneof. Because the oneof is the whole message, `Input only` on a
squash_union oneof is an error when the message is used as output, and
`Output only` is an error when it is used as input; member-level `Input only`
and `Output only` comments still omit just that member. A squash_union message
with no members exposed in input is a generation error, because a OneOf Input
Object needs at least one field. When an
RPC request message itself is a `squash_union`, a Mutation `input` argument has
the message's OneOf Input Object type, and a Query or object-field argument is
a single oneof argument whose type is that message input type. A BatchGet-shaped
request cannot be a squash_union message: `batch.key_field` must be repeated,
oneof members cannot be repeated, and so a field outside the oneof is
required. See
[`proto/graphql/schema.proto`](../proto/graphql/schema.proto) for all options
and their comments.

## Plugin arguments

Pass arguments in the plugin's `opt:` field, comma-separated.

- `federation=apollo2` or `federation=graphql` selects the federation dialect:
  `apollo2` emits an Apollo Federation 2 subgraph and `graphql` (experimental,
  following the GraphQL Federation specification draft, so its output and
  behavior can change without notice) emits the GraphQL Federation
  specification subgraph. The argument is required and applies to every service
  in the run. Omitting it, an empty value, an unknown value, or two different
  values is an error; repeating the same value is allowed.
- `scalar=<proto type>=<GraphQL scalar>` overrides the scalar mapping for a
  proto scalar name (`int64`, `bytes`, ...) or a message full name containing a
  dot (`google.type.Date`, `example.v1.Money`). The GraphQL scalar name must be
  a valid GraphQL name, must not start with `__`, and must be usable as a
  GraphQL type name; the only exception is the built-in scalars (`Int`,
  `Float`, `String`, `Boolean`, `ID`), which are allowed mapping targets. In
  particular, the root operation type names (`Query`, `Mutation`,
  `Subscription`), names used by federation specifications (`FieldSelectionSet`,
  `FieldSelectionMap`, `federation__FieldSet`, `link__Import`, `link__Purpose`,
  `_Any`, `_Entity`, `_Service`), and other runtime names cannot be mapping
  targets. Mapping the same proto type to two different scalars is an error;
  unknown proto scalar names are errors. Overriding a proto scalar does not
  change wrapper message fields: `scalar=int64=Long` leaves
  `google.protobuf.Int64Value` as `Int64`, because wrappers have their own
  message mappings. Override each wrapper type by its full message name as
  well, for example `scalar=google.protobuf.Int64Value=Long`.
- `shareable=<fully-qualified proto message name>` marks an object type
  `@shareable` without editing the proto. The name must be a valid fully
  qualified proto name. Messages not used by the translated service are
  ignored.
- Standard `protogen` arguments that this plugin supports are `paths`
  (`source_relative` or `import`), `module=<import path prefix>`, and
  `M<proto file>=<go import path>`. Any other argument (`annotate_code`,
  `default_api_level`, etc.) is rejected with
  `unsupported plugin argument "<name>"`. A missing Go import path and an
  invalid `paths` value are reported by `protogen`.
- The plugin always writes one SDL file per service that gets an `XxxSubgraph`
  variable, in the same directory as the Go file and named
  `<fully-qualified service name>.graphql`. There are no plugin arguments to
  disable the SDL files or change their location. See Getting started for the
  file's contents.

## Runtime

### Public API

```go
func NewHandler(server *connect.Server, sg *Subgraph, opts ...Option) (http.Handler, error)
func Mount(mux ServeMux, pattern string, server *connect.Server, sg *Subgraph, opts ...Option) error
func WithScalar(name string, codec ScalarCodec) Option

type ScalarCodec interface {
	Encode(fd protoreflect.FieldDescriptor, v protoreflect.Value) (any, error)
	Decode(fd protoreflect.FieldDescriptor, v any) (protoreflect.Value, error)
}

type Subgraph struct{ /* ... */ }
func NewSubgraph(definition string) *Subgraph
```

`Mount` calls `NewHandler` and registers the handler on `mux` with
`Handle(pattern, handler)`. An empty pattern is an error. `ServeMux` is the
`Handle(pattern string, handler http.Handler)` subset of `*http.ServeMux`.
`NewSubgraph` wraps the generated definition; normally you only use the
generated `XxxSubgraph` variable.

The module bundles three codecs:

| Codec | Used by | Behavior |
| --- | --- | --- |
| `Int64String` | `Int64` | Decimal strings (signed and unsigned 64-bit); input accepts a decimal string or JSON integer |
| `ByteBase64` | `Byte` | Standard padded base64; input must be a canonical standard-base64 string |
| `DateTimeISO8601` | `DateTime` | Output is RFC 3339 in UTC (`Z`) with nanoseconds trimmed; input requires RFC 3339 with `Z` or an offset, 1-9 fractional digits, year 0001-9999 |

Codecs must be safe for concurrent use. For wrapper message fields, `fd` and
the value are those of the wrapper's inner `value` field. `Decode` must return
a `protoreflect.Value` whose proto kind and message type match `fd`; an empty
or mismatched value is reported as a field error. A codec panic propagates to
the HTTP handler goroutine like a panic in an RPC handler.

### Errors detected at mount

`NewHandler` and `Mount` validate the generated definition against the server
and the options before serving. Errors are returned joined; nothing is served
when any check fails. Checks include:

- `server` or `sg` is nil; the generated definition cannot be decoded or has an
  unsupported version; IR contains malformed entries.
- The subgraph has no `Query` fields, or a procedure referenced by a field or
  batch field is not registered on the connect server, its `Spec.Schema` is not a
  `protoreflect.MethodDescriptor`, it is not unary, or its descriptors do not
  match the generated definition (messages, enums, unions, input types, field
  numbers, list shapes, kinds, oneofs, OneOf Input Object membership and
  nullability, oneof/type/message correspondence, flat oneof members on inputs
  or arguments that are not OneOf Input Objects, duplicate oneof fields or
  arguments, batch/entity shapes, reference targets and keys, bindings, and a
  bound oneof not remaining as an argument).
- `WithScalar`: empty name, a built-in scalar name (`String`, `Boolean`, `Int`,
  `Float`, `ID`), duplicate registration, or nil codec.
- A custom scalar used by the schema has no codec. A built-in scalar is mapped
  to a proto field whose type cannot produce it (for example `String` on an
  `int64`, judged by the inner type for wrappers).
- `returnsTrue`/`google.protobuf.Empty`, `input` argument shape, batch field
  requirements, lookup field shape and entity/key correspondence, or a
  reference field shape is invalid.

### Handling requests

The handler accepts `POST` only, with `Content-Type: application/json`
(parameters such as `charset=utf-8` are allowed). Other methods get
`405 Method Not Allowed` with `Allow: POST`; other media types get
`415 Unsupported Media Type`; unreadable or invalid JSON bodies get
`400 Bad Request`. These error bodies are JSON `{"errors":[...]}` without
`data`. The request body size is not limited by the handler; wrap it with
`http.MaxBytesHandler` if you need a limit.

The JSON body supports `query` (required string), `variables` (object or null),
and `operationName` (string or null); `extensions` is ignored. A document with
one operation runs without `operationName`; multiple operations require it.

Supported GraphQL features include queries and mutations, aliases, named and
inline fragments, type conditions, `__typename`, `@skip`/`@include`, variables
with defaults, literals, and duplicate field merging. In the `apollo2` dialect
declared lookup fields are ordinary `Query` fields, and the runtime loads the
Apollo Federation 2 directive definitions (`@link`, `@key`, `@shareable`, and
`federation__FieldSet`) internally when parsing the source schema, but does not
expose them (queries for unknown fields fail validation). In the `graphql`
dialect (experimental) lookup fields are ordinary `Query` fields and `@internal`
does not change execution; the runtime loads the GraphQL Federation directive
definitions (`@key`, `@shareable`, `@lookup`, `@internal`, and
`FieldSelectionSet`) internally without exposing them, and `_service` and
`_entities` are not defined, so querying them is a validation error.

#### Apollo Federation 2 runtime (`apollo2` dialect)

In the `apollo2` dialect the runtime adds these fields and types to the schema
it serves, without including them in `sdl.Print` or the SDL file:

- `Query._service: _Service!`; `_Service.sdl` returns the same string as
  `sdl.Print` for the IR (the source schema, starting with `extend schema @link`).
- `Query._entities(representations: [_Any!]!): [_Entity]!`, `scalar _Any`, and
  `union _Entity`. `_Entity` contains the entities of this service (those with a
  declared lookup) and the types from another subgraph that this service
  extends. Reference-only types (`resolvable: false`) are not members. When there
  are no members, `_entities` and `_Entity` are not added; `_service` is always
  added.
- A representation is an object with `__typename` and the entity key field. An
  entity of this service resolves through its declared lookup RPC: a
  BatchGet-form lookup groups keys per type, deduplicates them, splits by
  `batch.max_batch_size`, runs chunks concurrently, matches results by key, and
  returns `null` for missing keys; a Get-form lookup calls the RPC once per
  unique key concurrently, returns `null` without an error on `NOT_FOUND`, and
  returns `null` when the selected response field is unset. A type extended from
  another subgraph resolves without an RPC to a key-only object whose key goes
  through the scalar codec of the proto field that carries the key. Different
  entity types and split calls run concurrently; the response keeps the order of
  `representations`. Error `path` values start with `["_entities", index, ...]`.
  Missing `__typename`, an unknown type, a missing key, or an invalid key value
  is an error at `["_entities", index]` and only that position becomes `null`.

Not supported: introspection (`__schema`, `__type` return an error),
subscriptions, GET requests, and batched arrays of operations. Validation and
execution errors are returned as JSON with HTTP 200 and an `errors` array,
omitting `data` when validation fails before execution.

### How RPCs are called

Every GraphQL field backed by an RPC calls it through `server.Call`, not
through an HTTP loopback. The server's interceptors run in registration order,
and `connect.CallInfoForServerContext` reports the call with:

- `Spec` of the procedure; `Protocol` `"graphql"`; `Codec` `"json"`;
  `RequestEncoding` and `ResponseEncoding` `"identity"`; `PeerAddr` from the
  HTTP request's `RemoteAddr`.
- Request headers copied from the GraphQL HTTP request (including `Host`).
  Each RPC call gets its own copy, so an interceptor mutating headers affects
  only that call.
- Response headers and trailers written by RPC handlers are not copied to the
  GraphQL response, because one GraphQL request can call several RPCs.

Execution and grouping:

- Root `Query` fields and sibling fields at the same level are resolved
  concurrently: separate RPC fields call their RPCs in parallel.
- Root `Mutation` fields run serially in document order, including completing
  descendants of one field before starting the next. If an earlier field makes
  `data` null, later root fields still run.
- For a regular RPC field on an object type, the runtime calls the RPC once per
  parent object (concurrently across parents).
- A batch RPC field groups all parents at the same field position (the same
  parent type and response key, including across nested lists) into one call
  per chunk, deduplicating keys; results are matched by key. Non-batch fields
  never group.
- References resolved by a BatchGet-form lookup group by field position the
  same way: references at the same parent type and response key are batched into
  one call per chunk, while references at different field positions call the RPC
  separately even when they point at the same entity type, and results are not
  reused across positions. References resolved by a Get-form lookup call the
  RPC once per unique key at each field position. A missing result becomes
  `null` (a field error when that position is non-null, for example an element
  of a repeated reference); grouped batch fields return an empty list for a
  missing key. More than one result for a single key is a field error.
- A Get-form lookup field calls its RPC once per field selection. A `NOT_FOUND`
  error from Connect returns `null` for the field without adding an error; other
  RPC errors follow the error mapping below. A BatchGet-form lookup groups
  sibling root selections of the same lookup field in one operation, including
  aliases and fragments and after `@skip`/`@include`, deduplicates keys, splits by
  `max_batch_size`, runs chunks concurrently, and matches results by key. A
  missing key returns `null`; more than one result for a key is a field error;
  an RPC error marks every lookup in that call. In the `graphql` dialect the
  automatic internal lookup of a type from another subgraph calls no RPC and
  returns an object holding the key; `apollo2` does not generate that lookup
  field and resolves the type through `_entities` instead.

### Error mapping

When an RPC returns an error:

- A local `*connect.Error` (not marked remote) keeps its message. The GraphQL
  error has `extensions.code` set to the upper-case Connect code name (for
  example `NOT_FOUND`, `UNAVAILABLE`, `INVALID_ARGUMENT`). `NOT_FOUND` from a
  Get-form lookup (including a Get-form lookup reference and an `apollo2`
  `_entities` Get-form resolution) returns `null` without an error instead.
- A non-Connect error becomes `UNKNOWN` with message `unknown`; the original
  text is not exposed. Context cancellation and deadline errors map to
  `CANCELED` and `DEADLINE_EXCEEDED` with messages `canceled` and
  `deadline_exceeded`.
- An error marked remote (`WithRemote()`) hides its message and becomes
  `INTERNAL` with message `internal`, unless the request context itself was
  canceled or timed out, which yields `CANCELED` or `DEADLINE_EXCEEDED`.
- Connect error details and metadata are not included; only `message`,
  `path`, and `extensions.code` are emitted for RPC errors. Panics in RPC
  handlers propagate to the HTTP handler goroutine instead of becoming GraphQL
  errors.

### Input validation and value conversion errors

GraphQL validation (syntax, schema, literal types) and variable validation
happen before execution. Errors there fail the whole request: the response has
`errors` without `data` or `path`, no fields run (even earlier Mutation
fields), and no RPC is called. GraphQL validation rejects OneOf Input Object
literals that do not specify exactly one non-null field. Variable validation
rejects wrong JSON types, non-integer or out-of-range `Int` values, invalid
enum names, unknown or missing required input-object fields, OneOf Input Object
values that do not contain exactly one non-null field, wrong list types or null
list elements, and missing or null non-null variables.

Input conversion during execution becomes a field error with `path` and no
`extensions`; no RPC is called for that field. Examples are a custom scalar
codec `Decode` failure (for a literal or a variable), a literal conversion
error (such as a negative value for an unsigned proto field, an invalid
`Int64`/`Byte`/`DateTime` literal, or a non-numeric `ID` for an integer field),
and a null passed through a nullable variable (including a variable default)
into a non-null argument, input field, or list element. These errors follow the null propagation and
error ordering rules below, so the field becomes `null` or the failure bubbles
to a nullable parent.

Output conversion happens per field and follows GraphQL null propagation: a
failed non-null field nulls its nearest nullable parent, up to the whole
`data` becoming `null` for a non-null root field. When a position becomes null
because of a non-null failure below it, only the first error in response order
among the failures that propagated to that position is reported for it, and
errors under the nulled position are dropped. If `data` becomes `null`, only
the first error in response order that propagated to the root is reported;
other errors, including errors at nullable root fields that became null on
their own, are not reported. Unless `data` becomes null, errors from separate
failing positions are reported in response order, with each nulled position
contributing only its first causal error. Errors are ordered by walking the
response in selection order (fields in selection order, list elements by
index).

Fields under a position that became null are not resolved and make no RPCs.
RPCs already in flight for other fields are not stopped, and in a `Mutation`
the remaining root fields still run in order even after an earlier field makes
`data` null. The response, errors (count, order, and `path`), and the RPC
calls (procedures, keys, and chunks) are deterministic: they depend on the
query and data, not on concurrent completion order. Runtime conversion errors
have no `extensions`.

- `Int`: input must be an integer in the 32-bit signed range (`-2147483648` to
  `2147483647`); a negative value cannot be stored in an unsigned proto field.
  On output, `uint32`/`fixed32`/`UInt32Value` values above `2147483647` are
  field errors.
- `Float`: non-finite values (`NaN`, `±Inf`) are errors on output; input must
  be a finite number and fit `float` when the target is 32-bit.
- Enums: the unspecified zero value is `null` in a nullable position and an
  error in a non-null position; ignored or unknown numbers are errors. Errors
  inside a list point at the element index in `path`.
- `ID` accepts a string or integer on input; for integer proto fields a string
  must parse as a decimal integer. On output it is rendered as a string.
- Custom scalar codec errors (and `Decode` returning a value of the wrong kind
  or message type) become field errors.

## Limitations

- Federation composite keys and multiple `@key` directives are not supported
  (generation error).
- Interfaces are not supported: `(graphql.object_type).interface = true` is a
  generation error, including on request and response messages of a declared
  RPC. Oneof unions and OneOf input objects work, but `interface` does not.
- `map` fields are not supported (generation error).
- Introspection (`__schema`, `__type`) is not supported at runtime.
- Only HTTP `POST` with `application/json` is supported; there is no GET
  support, and batched operation arrays are rejected.
- Subscriptions are not supported, and streaming RPCs cannot be exposed as
  GraphQL fields or lookup fields (generation error).
- Proto `editions` files are not supported; generation fails.
- Response headers and trailers from RPC handlers are not propagated to the
  GraphQL response.
- Connect error details and metadata are not propagated; remote error messages
  are scrubbed (see Error mapping).
- Federation directives beyond `@key` and `@shareable` (and, in the `graphql`
  dialect, `@lookup` and `@internal`) are not emitted or supported. The `apollo2`
  dialect emits only `@link`, `@key`, and `@shareable`; it does not support
  `@external`, `@requires`, `@provides`, `@override`, `@inaccessible`, `@tag`,
  Federation 1, or the GraphQL Federation `@lookup`/`@internal` directives. The
  `graphql` dialect emits `@key`, `@shareable`, `@lookup`, and `@internal` and
  does not support `@is`, `@require`, `@provides`, `@external`, `@override`,
  `@inaccessible`, `@interfaceObject`, or variable batching.
- In the `graphql` dialect the runtime does not expose an HTTP endpoint for SDL.
  The plugin writes each service's source schema to an SDL file next to the
  generated Go code; use that file with your composition tool. In `apollo2`
  `Query._service.sdl` also returns the same SDL at runtime.
- `(graphql.schema).requests_as_inputs` and
  `(graphql.schema).responses_as_payloads` are generation errors, including on
  files holding request or response messages of declared RPCs.
- A declared RPC's request or response message that is ignored by
  `(graphql.object_type).ignore`, `(graphql.schema).ignore`, or (for request
  messages) `(graphql.input_type).ignore` is a generation error, regardless of
  the resolver parent and response form.
- Fields whose type is ignored are omitted on the affected side; arguments,
  input fields, and request-message fields share the same rule for ignored
  input types. Request wiring named by `bindings.request_field` or
  `batch.key_field` need not be exposed in GraphQL and may be ignored or
  `Output only`. Response fields named by `response_field` or
  `batch.entity_field` must be exposed as output and are generation errors when
  ignored, `Input only`, or of an ignored message or enum type.
- Combining `(graphql.object_type).ignore` with `federation.key` or
  `federation.shareable` is a generation error; a message excluded by
  `(graphql.schema).ignore` is outside the check.
- `(graphql.field).skip_resolver = true` is a generation error when the field is
  exposed in the output schema as an object field, union member, `response_field`
  target, federation key or reference field, or `batch.entity_field`. This
  plugin does not support hand-written resolvers. Remove the option; for a
  regular object field or union member, `(graphql.field).ignore = true` can omit
  the field instead, but it does not fix `response_field`, federation key, or
  `batch.entity_field`.
- `(graphql.schema).ignore_requests`, `(graphql.schema).ignore_responses`,
  `(graphql.field).partial_input_nullability`, and
  `(graphql.input_type).no_partial` have no effect in this plugin:
  request/response messages are not implicitly ignored (only types reachable
  from the service are emitted), and partial input types are not generated.
- The HTTP handler does not limit request body size; wrap it with
  `http.MaxBytesHandler` when needed.

## Example

A complete runnable server with GraphQL and Connect on the same HTTP mux is in
[`examples/reviews`](examples/reviews). It generates with `federation=apollo2`
and includes the generated code, tests for Query/Mutation/lookups and
`_entities`, and `curl` queries. Its README describes what changes when you
generate the same proto with `federation=graphql` (experimental).
