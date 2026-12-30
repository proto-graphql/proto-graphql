package benchmarks

import (
	"context"
	"net/http"

	"connectrpc.com/connect/v2"
	"github.com/vektah/gqlparser/v2/ast"

	"github.com/99designs/gqlgen/graphql"
	"github.com/99designs/gqlgen/graphql/handler"
	"github.com/99designs/gqlgen/graphql/handler/extension"
	"github.com/99designs/gqlgen/graphql/handler/lru"
	"github.com/99designs/gqlgen/graphql/handler/transport"

	benchv1 "github.com/proto-graphql/proto-graphql/go/benchmarks/gen/bench/v1"
	batchconnect "github.com/proto-graphql/proto-graphql/go/benchmarks/gen/bench/v1/benchv1connect"
	batchgraphqlconnect "github.com/proto-graphql/proto-graphql/go/benchmarks/gen/bench/v1/benchv1graphqlconnect"
	batchgraph "github.com/proto-graphql/proto-graphql/go/benchmarks/gql/batch"
	reviewsgraph "github.com/proto-graphql/proto-graphql/go/benchmarks/gql/reviews"
	"github.com/proto-graphql/proto-graphql/go/benchmarks/internal/rpccall"
	reviewsv1 "github.com/proto-graphql/proto-graphql/go/examples/reviews/gen/reviews/v1"
	"github.com/proto-graphql/proto-graphql/go/examples/reviews/gen/reviews/v1/reviewsv1connect"
	reviewsv1graphqlconnect "github.com/proto-graphql/proto-graphql/go/examples/reviews/gen/reviews/v1/reviewsv1graphqlconnect"
	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
)

func passThroughInterceptor(next connect.ServerFunc) connect.ServerFunc {
	return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
		return next(ctx, spec, stream)
	}
}

func newConnectServer() *connect.Server {
	return connect.NewServer(passThroughInterceptor)
}

func handlerWithCache(es graphql.ExecutableSchema, cache bool) http.Handler {
	srv := handler.New(es)
	srv.AddTransport(transport.Options{})
	srv.AddTransport(transport.GET{})
	srv.AddTransport(transport.POST{})
	srv.Use(extension.Introspection{})
	if cache {
		srv.SetQueryCache(lru.New[*ast.QueryDocument](1000))
	}
	return srv
}

type reviewsFixture struct {
	service        *reviewService
	server         *connect.Server
	graphqlconnect http.Handler
	gqlgenCached   http.Handler
	gqlgenUncached http.Handler
	gqlgenConnect  http.Handler
	connectRPC     *reviewsConnectRPC
	connectSpecs   map[string]connect.Spec
}

func newReviewsFixture() *reviewsFixture {
	svc := newReviewService()
	server := newConnectServer()
	reviewsv1connect.RegisterReviewServiceHandler(server, svc)
	gc, err := graphqlconnect.NewHandler(server, reviewsv1graphqlconnect.ReviewServiceSubgraph)
	if err != nil {
		panic(err)
	}
	direct := reviewsgraph.NewResolver(svc)
	esDirect := reviewsgraph.NewExecutableSchema(reviewsgraph.Config{Resolvers: direct})
	crpc := newReviewsConnectRPC(server)
	esConnect := reviewsgraph.NewExecutableSchema(reviewsgraph.Config{Resolvers: reviewsgraph.NewResolver(crpc)})
	return &reviewsFixture{
		service:        svc,
		server:         server,
		graphqlconnect: gc,
		gqlgenCached:   handlerWithCache(esDirect, true),
		gqlgenUncached: handlerWithCache(esDirect, false),
		gqlgenConnect:  handlerWithCache(esConnect, true),
		connectRPC:     crpc,
		connectSpecs:   crpc.specs,
	}
}

type reviewsConnectRPC struct {
	server *connect.Server
	specs  map[string]connect.Spec
}

func newReviewsConnectRPC(server *connect.Server) *reviewsConnectRPC {
	specs := map[string]connect.Spec{}
	for spec := range server.Specs() {
		specs[spec.Procedure] = spec
	}
	return &reviewsConnectRPC{server: server, specs: specs}
}

func operationHeaders(ctx context.Context) http.Header {
	return graphql.GetOperationContext(ctx).Headers
}

func (c *reviewsConnectRPC) GetReview(ctx context.Context, req *reviewsv1.GetReviewRequest) (*reviewsv1.GetReviewResponse, error) {
	return rpccall.Call[*reviewsv1.GetReviewResponse](ctx, c.server,
		c.specs[reviewsv1connect.ReviewServiceGetReviewProcedure], req, operationHeaders(ctx))
}

func (c *reviewsConnectRPC) ListReviewsByUser(ctx context.Context, req *reviewsv1.ListReviewsByUserRequest) (*reviewsv1.ListReviewsByUserResponse, error) {
	return rpccall.Call[*reviewsv1.ListReviewsByUserResponse](ctx, c.server,
		c.specs[reviewsv1connect.ReviewServiceListReviewsByUserProcedure], req, operationHeaders(ctx))
}

func (c *reviewsConnectRPC) CreateReview(ctx context.Context, req *reviewsv1.CreateReviewRequest) (*reviewsv1.CreateReviewResponse, error) {
	return rpccall.Call[*reviewsv1.CreateReviewResponse](ctx, c.server,
		c.specs[reviewsv1connect.ReviewServiceCreateReviewProcedure], req, operationHeaders(ctx))
}

type batchFixture struct {
	service        *batchReviewService
	server         *connect.Server
	graphqlconnect http.Handler
	gqlgenCached   http.Handler
	gqlgenUncached http.Handler
	gqlgenConnect  http.Handler
	connectRPC     *batchConnectRPC
	connectSpecs   map[string]connect.Spec
}

func newBatchFixture() *batchFixture {
	svc := newBatchReviewService()
	server := newConnectServer()
	batchconnect.RegisterReviewServiceHandler(server, svc)
	gc, err := graphqlconnect.NewHandler(server, batchgraphqlconnect.ReviewServiceSubgraph)
	if err != nil {
		panic(err)
	}
	direct := batchgraph.NewResolver(svc)
	esDirect := batchgraph.NewExecutableSchema(batchgraph.Config{Resolvers: direct})
	crpc := newBatchConnectRPC(server)
	esConnect := batchgraph.NewExecutableSchema(batchgraph.Config{Resolvers: batchgraph.NewResolver(crpc)})
	return &batchFixture{
		service:        svc,
		server:         server,
		graphqlconnect: gc,
		gqlgenCached:   handlerWithCache(esDirect, true),
		gqlgenUncached: handlerWithCache(esDirect, false),
		gqlgenConnect:  handlerWithCache(esConnect, true),
		connectRPC:     crpc,
		connectSpecs:   crpc.specs,
	}
}

type batchConnectRPC struct {
	server *connect.Server
	specs  map[string]connect.Spec
}

func newBatchConnectRPC(server *connect.Server) *batchConnectRPC {
	specs := map[string]connect.Spec{}
	for spec := range server.Specs() {
		specs[spec.Procedure] = spec
	}
	return &batchConnectRPC{server: server, specs: specs}
}

func (c *batchConnectRPC) BatchGetReviews(ctx context.Context, req *benchv1.BatchGetReviewsRequest) (*benchv1.BatchGetReviewsResponse, error) {
	return rpccall.Call[*benchv1.BatchGetReviewsResponse](ctx, c.server,
		c.specs[batchconnect.ReviewServiceBatchGetReviewsProcedure], req, operationHeaders(ctx))
}
