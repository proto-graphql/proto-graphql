.DEFAULT_GOAL := build

.PHONY: build
build:
	buf generate

.PHONY: generate-go
generate-go:
	rm -rf go/internal/testproto/gen go/internal/testproto/genapollo2 go/examples/reviews/gen
	paths=""; \
	for dir in go/internal/testproto/proto/*/; do \
		paths="$$paths --path $${dir%/}"; \
	done; \
	buf generate --config go/internal/testproto/buf.yaml --template go/internal/testproto/buf.gen.yaml $$paths
	paths=""; \
	for dir in go/examples/reviews/proto/*/; do \
		paths="$$paths --path $${dir%/}"; \
	done; \
	buf generate --config go/examples/reviews/buf.yaml --template go/examples/reviews/buf.gen.yaml $$paths
