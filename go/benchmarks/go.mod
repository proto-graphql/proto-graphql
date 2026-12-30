module github.com/proto-graphql/proto-graphql/go/benchmarks

go 1.27.5

require (
	connectrpc.com/connect/v2 v2.2.0
	github.com/99designs/gqlgen v0.17.98
	github.com/proto-graphql/proto-graphql/go v0.0.0-00010101000000-000000000000
	github.com/vektah/gqlparser/v2 v2.5.67
	google.golang.org/protobuf v1.36.12
)

require (
	github.com/agnivade/levenshtein v1.2.2 // indirect
	github.com/coder/websocket v1.8.15 // indirect
	github.com/go-viper/mapstructure/v2 v2.5.0 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/hashicorp/golang-lru/v2 v2.0.7 // indirect
	github.com/sosodev/duration v1.4.0 // indirect
	golang.org/x/sync v0.24.0 // indirect
)

replace github.com/proto-graphql/proto-graphql/go => ../
