# proto-graphql for Go

## What this is

This module turns a `connect.Server` service into an Apollo Federation
subgraph from proto annotations. You write the RPCs and a few options in proto,
run `buf generate`, and mount the generated subgraph on an HTTP mux. You do not
write any GraphQL schema, resolvers, or batch loaders by hand. GraphQL requests
call your RPCs through `connect.Server`, so interceptors and implementations run
exactly as they do for Connect requests.

## Getting started

### 1. Annotate the proto

Declare the GraphQL fields an RPC resolves with `(graphql.rpc).resolvers`. Only
RPCs with at least one resolver (or an entity resolver) are exposed.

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

### 2. Install the plugin and run it from `buf.gen.yaml`

```bash
go install github.com/proto-graphql/proto-graphql/go/cmd/protoc-gen-graphqlconnect@latest
```

Add the plugin to `buf.gen.yaml` next to `protoc-gen-go` and
`protoc-gen-connect-go`. The following is the template used by the
`examples/reviews` example in this repository:

```yaml
# Generate from the repository root:
#
#   make generate-go
#
# To regenerate only this example:
#
#   buf generate --config go/examples/reviews/buf.yaml --template go/examples/reviews/buf.gen.yaml --path go/examples/reviews/proto/reviews/v1
version: v2
plugins:
  - local: ["go", "run", "-C", "go", "google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.12"]
    out: go/examples/reviews/gen
    opt: paths=source_relative
  - local: ["go", "run", "-C", "go", "connectrpc.com/connect/v2/cmd/protoc-gen-connect-go@v2.2.0"]
    out: go/examples/reviews/gen
    opt: paths=source_relative
  - local: ["go", "run", "-C", "go", "./cmd/protoc-gen-graphqlconnect"]
    out: go/examples/reviews/gen
    opt: paths=source_relative
```

For the example proto, the plugin writes
`go/examples/reviews/gen/reviews/v1/reviewsv1graphqlconnect/reviews.graphqlconnect.go`.
It defines:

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

### 3. Mount it on your server

Register the Connect service on the server as usual, mount Connect, then mount
the generated subgraph at an explicit path:

```go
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

### Fields on object types

Bind request fields to fields of the parent value with `bindings`. Bound
request fields disappear from the GraphQL arguments; the remaining request
fields stay as arguments. The parent field must be backed by a proto field (or
a federation key on a type from another subgraph), and its proto kind and list
shape must match the request field.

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
  repeated string user_ids = 1;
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
integer field; `batch.entity_field` must be a repeated message field;
`batch.entity_key` must be a non-repeated string or integer field of the same
category as the key field. `response_field` is not allowed on a batch field.

`group: true` makes the field a list: one key may match several entities, a
missing key or no matches returns an empty list, and the field type is
`[Entity!]!`. Without `group`, the field is a single nullable entity: no match
returns `null`, and more than one match for the same key is an error. The
runtime collects the parent keys at the same field position (including across
nested lists), deduplicates them, calls the RPC in chunks of at most
`batch.max_batch_size` keys (`0` means unlimited), and matches results by
`batch.entity_key` regardless of response order. `batch` applies to
object-type resolvers; a `batch` option on a `Query` or `Mutation` resolver is
ignored.

### Entities

Mark an entity with one key field, and make one BatchGet-shaped, non-group RPC
its resolver with `federation.entity_resolver`:

```proto
message Review {
  option (graphql.object_type).federation = { key: ["id"] };

  string id = 1 [(graphql.field).id = true];
  string body = 2;
}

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
      federation: { entity_resolver: true }
    };
  }
}
```

```graphql
type Review @key(fields: "id") {
  id: ID!
  body: String!
}
```

The runtime adds `_entities` and `_Entity` to the schema. Rules checked when
generating and mounting:

- The key is exactly one exposed string or 32/64-bit integer field of the
  message; repeated fields, oneof members, and composite keys are rejected.
- An entity resolver must declare `batch`, must not use `group`, must return a
  message with the entity's key as `batch.entity_key`, and must match the
  entity's key field. Other request fields must be nullable inputs (or
  deprecated), because entity resolution only fills `batch.key_field`.
- Only one RPC per entity may be its entity resolver. A message with a key that
  this service returns needs an entity resolver.
- A streaming RPC cannot be an entity resolver.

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
  author: User
}
```

`type`, `key`, and `name` are all required. The annotated field must be a
string or 32/64-bit integer field, or a repeated field of one; it cannot be an
entity key field or a oneof member. In the output type the annotated field is
replaced by `name` (input types keep the original field). The reference field
is nullable by default; set `output_nullability: NON_NULL` to make it non-null.
A zero-valued key resolves to `null` (or an error for a non-null reference), and
a repeated field produces a list.

If the referenced type has an entity resolver in this service, the reference is
resolved through that BatchGet RPC. Otherwise the reference value holds only the
key, and the router obtains the remaining fields from the subgraph that owns
the type.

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

The generated type depends on what the service does with it:

| Service has | Emitted type | Resolution |
| --- | --- | --- |
| An entity resolver for the type | Entity with all fields and `@key(fields: "id")` | BatchGet entity resolver RPC |
| No resolver, but adds fields to it | Key field plus added fields, `@key(fields: "id")` | The key supplied by the router; `_entities` returns the key only |
| Only a reference to it | Key field only, `@key(fields: "id", resolvable: false)` | Reference field holds the key |

The key's GraphQL type comes from the proto field carrying it. All places that
point to the same external type must agree on the key field name and type, or
generation fails.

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
bindings are not shareable. `@shareable` appears in the schema and `@link`
imports it only when a type uses it.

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
| `google.protobuf.*Value` wrappers | Same as the inner type, nullable |
| `google.protobuf.Timestamp` | `DateTime` |
| Any field with `(graphql.field).id = true` | `ID` |

Other messages become object types (and input types named `<Type>Input`).
Only types reachable from the service's RPC declarations and resolved entities
are emitted. Field and message names default to the proto JSON/camelCase names;
`(graphql.field).name` and `(graphql.object_type).name` override them, and
`(graphql.schema).type_prefix` prefixes type names. Name collisions, invalid
GraphQL names, reserved names (`Query`, `_Service`, built-in scalars, ...), and
duplicate fields are generation errors.

Nullability is decided by the following rules, in order:

1. `output_nullability` or `input_nullability` in `(graphql.field)` overrides
   everything (`NON_NULL` or `NULLABLE`).
2. A proto3 `optional` field is nullable.
3. Message and enum fields are nullable; scalar fields are non-null. In proto2,
   a `required` field is non-null even for message and enum types.
4. A `Required` behavior comment marks a field non-null. Behavior comments are
   recognized in the first two dot-separated sentences of the leading comment
   (`Required`, `Input only`, `Output only`). `Input only` removes the field
   from output types; `Output only` removes it from input types. Deprecated
   input fields become nullable.
5. Lists are `[T!]` with non-null elements; the list itself is non-null only
   when the field is required. A required repeated message field becomes
   `[T!]!`.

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

Oneofs become unions in output types and individual fields in input types:

```proto
message Parent {
  oneof choice {
    A a = 1;
    B b = 2;
  }
}
```

```graphql
type Parent {
  choice: ParentChoice
}

union ParentChoice = A | B

input ParentInput {
  a: AInput
  b: BInput
}
```

Oneof members must be messages that become object types; scalar, enum, and
`id` members are rejected. Setting more than one member of the same oneof in an
input is an error. `(graphql.object_type).squash_union = true` turns a message
whose fields are all in exactly one oneof into a union at the message name.
See [`proto/graphql/schema.proto`](../proto/graphql/schema.proto) for all
options and their comments.

## Plugin arguments

Pass arguments in the plugin's `opt:` field, comma-separated.

- `scalar=<proto type>=<GraphQL scalar>` overrides the scalar mapping for a
  proto scalar name (`int64`, `bytes`, ...) or a message full name containing a
  dot (`google.type.Date`, `example.v1.Money`). The GraphQL scalar name must be
  a valid GraphQL name and must not start with `__`. Mapping the same proto
  type to two different scalars is an error; unknown proto scalar names are
  errors.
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
- A procedure referenced by a field, batch field, or entity resolver is not
  registered on the connect server, its `Spec.Schema` is not a
  `protoreflect.MethodDescriptor`, it is not unary, or its descriptors do not
  match the generated definition (messages, enums, unions, input types, field
  numbers, list shapes, kinds, oneofs, batch/entity shapes, reference targets
  and keys, bindings).
- `WithScalar`: empty name, a built-in scalar name (`String`, `Boolean`, `Int`,
  `Float`, `ID`), duplicate registration, or nil codec.
- A custom scalar used by the schema has no codec. A built-in scalar is mapped
  to a proto field whose type cannot produce it (for example `String` on an
  `int64`, judged by the inner type for wrappers).
- `returnsTrue`/`google.protobuf.Empty`, `input` argument shape, batch field
  requirements, entity resolver requirements, or a reference field shape is
  invalid.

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
with defaults, literals, duplicate field merging, and `_service { sdl }`.
`_entities` exists only when the subgraph has entities; `_service.sdl` returns
the printed subgraph SDL without the federation runtime definitions (`_Any`,
`_Entity`, `_service`, `_entities`).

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

- Root `Query` fields run concurrently. Sibling fields on the same object run
  concurrently as well.
- Root `Mutation` fields run serially in document order, including completing
  descendants of one field before starting the next.
- For a regular RPC field on an object type, the runtime calls the RPC once per
  parent object (concurrently across parents).
- A batch RPC field groups all parents at the same field position (including
  across nested lists) into one call per chunk, deduplicating keys; results are
  matched by key. Non-batch fields never group.
- References and `_entities` batch keys per target entity type, deduplicate
  them, split by `max_batch_size`, run types/chunks concurrently, and match
  results by key. A missing entity becomes `null` (a field error when that
  position is non-null, for example an element of a repeated reference);
  grouped batch fields return an empty list for a missing key. More than one
  result for a single key is a field error.

### Error mapping

When an RPC returns an error:

- A local `*connect.Error` (not marked remote) keeps its message. The GraphQL
  error has `extensions.code` set to the upper-case Connect code name (for
  example `NOT_FOUND`, `UNAVAILABLE`, `INVALID_ARGUMENT`).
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

### Value conversion errors at runtime

Input conversion happens before the RPC is called; if it fails, the field
error is returned and no RPC is made. Output conversion happens per field and
follows GraphQL null propagation: a failed non-null field nulls its nearest
nullable parent, up to the whole `data` becoming `null` for a non-null root
field. Runtime conversion errors have no `extensions`.

- `Int`: input must be an integer in the 32-bit signed range (`-2147483648` to
  `2147483647`); a negative value cannot be stored in an unsigned proto field.
  On output, `uint32`/`fixed32`/`UInt32Value` values above `2147483647` are
  field errors.
- `Float`: non-finite values (`NaN`, `±Inf`) are errors on output; input must
  be a finite number and fit `float` when the target is 32-bit.
- Enums: the unspecified zero value is `null` in a nullable position and an
  error in a non-null position; ignored or unknown numbers are errors. Errors
  inside a list point at the element index in `path`.
- Non-null input fields that are missing or null, null list elements, and
  input objects setting more than one member of the same oneof are errors.
- `ID` accepts a string or integer on input; for integer proto fields a string
  must parse as a decimal integer. On output it is rendered as a string.
- Custom scalar codec errors (and `Decode` returning a value of the wrong kind
  or message type) become field errors.

## Limitations

- Federation composite keys are not supported (generation error).
- Interfaces are not supported: `(graphql.object_type).interface = true` is a
  generation error. Oneof unions work, but `interface` does not.
- `map` fields are not supported (generation error).
- Introspection (`__schema`, `__type`) is not supported at runtime.
- Only HTTP `POST` with `application/json` is supported; there is no GET
  support, and batched operation arrays are rejected.
- Subscriptions are not supported, and streaming RPCs cannot be exposed as
  GraphQL fields or entity resolvers (generation error).
- Proto `editions` files are not supported: the plugin does not declare
  editions support, so `buf`/`protoc` rejects them with
  `does not support feature "supports editions"`.
- Response headers and trailers from RPC handlers are not propagated to the
  GraphQL response.
- Connect error details and metadata are not propagated; remote error messages
  are scrubbed (see Error mapping).
- Federation directives beyond `@key` and `@shareable` (`@requires`,
  `@provides`, `@external`, `@override`, etc.) are not emitted or supported.
- `(graphql.schema).requests_as_inputs` and
  `(graphql.schema).responses_as_payloads` are generation errors.
- A `batch` option on a `Query` or `Mutation` resolver is ignored rather than
  rejected.
- `(graphql.schema).ignore_requests`, `(graphql.schema).ignore_responses`,
  `(graphql.field).skip_resolver`, and `(graphql.input_type).no_partial` have
  no effect in this plugin: request/response messages are not implicitly
  ignored, no resolvers are generated, and partial input types are not
  generated.
- The HTTP handler does not limit request body size; wrap it with
  `http.MaxBytesHandler` when needed.

## Example

A complete runnable server with GraphQL and Connect on the same HTTP mux is in
[`examples/reviews`](examples/reviews). It includes the generated code, tests
for Query/Mutation/entities/SDL, and `curl` queries.
