module github.com/proto-graphql/proto-graphql/go/proptest

go 1.26.0

replace github.com/proto-graphql/proto-graphql/go => ../

require (
	connectrpc.com/connect/v2 v2.2.0
	github.com/bufbuild/protocompile v0.14.1
	github.com/proto-graphql/proto-graphql/go v0.0.0-00010101000000-000000000000
	google.golang.org/protobuf v1.36.12
	pgregory.net/rapid v1.3.0
)

require (
	github.com/agnivade/levenshtein v1.2.2 // indirect
	github.com/vektah/gqlparser/v2 v2.5.67 // indirect
	golang.org/x/sync v0.8.0 // indirect
)
