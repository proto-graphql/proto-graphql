.DEFAULT_GOAL := build

.PHONY: build
build:
	buf generate

.PHONY: generate-go
generate-go:
	buf generate --config go/internal/testproto/buf.yaml \
		--template go/internal/testproto/buf.gen.yaml \
		--path go/internal/testproto/proto/federation/v1 \
		--path go/internal/testproto/proto/items/v1 \
		--path go/internal/testproto/proto/legacy/v1 \
		--path go/internal/testproto/proto/reviews/v1
	buf generate --config go/examples/reviews/buf.yaml --template go/examples/reviews/buf.gen.yaml --path go/examples/reviews/proto/reviews/v1
