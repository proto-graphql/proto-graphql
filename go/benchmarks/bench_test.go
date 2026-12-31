package benchmarks

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	benchv1 "github.com/proto-graphql/proto-graphql/go/benchmarks/gen/bench/v1"
	batchconnect "github.com/proto-graphql/proto-graphql/go/benchmarks/gen/bench/v1/benchv1connect"
	"github.com/proto-graphql/proto-graphql/go/benchmarks/internal/rpccall"
	reviewsv1 "github.com/proto-graphql/proto-graphql/go/examples/reviews/gen/reviews/v1"
	"github.com/proto-graphql/proto-graphql/go/examples/reviews/gen/reviews/v1/reviewsv1connect"
)

var (
	graphqlURL    = &url.URL{Path: "/graphql"}
	graphqlHeader = http.Header{"Content-Type": []string{"application/json"}}
)

type requestBody struct {
	data []byte
	off  int
}

func (r *requestBody) Read(p []byte) (int, error) {
	if r.off >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.off:])
	r.off += n
	return n, nil
}

func (r *requestBody) Close() error { return nil }

func newGraphQLRequest(body []byte) *http.Request {
	return &http.Request{
		Method:        http.MethodPost,
		URL:           graphqlURL,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        graphqlHeader,
		Body:          &requestBody{data: body},
		ContentLength: int64(len(body)),
		Host:          "example.com",
		RequestURI:    "/graphql",
		RemoteAddr:    "192.0.2.1:1234",
	}
}

func warmHandler(b *testing.B, h http.Handler, body []byte) {
	b.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, newGraphQLRequest(body))
	if rec.Code != http.StatusOK {
		b.Fatalf("warmup status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func runSequential(b *testing.B, h http.Handler, body []byte) {
	b.Helper()
	warmHandler(b, h, body)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, newGraphQLRequest(body))
	}
}

func runParallel(b *testing.B, h http.Handler, body []byte) {
	b.Helper()
	warmHandler(b, h, body)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, newGraphQLRequest(body))
		}
	})
}

type handlerImpl struct {
	name string
	h    http.Handler
}

func reviewsImpls(fx *reviewsFixture) []handlerImpl {
	return []handlerImpl{
		{"graphqlconnect", fx.graphqlconnect},
		{"gqlgen-cached", fx.gqlgenCached},
		{"gqlgen-uncached", fx.gqlgenUncached},
		{"gqlgen-connect", fx.gqlgenConnect},
	}
}

func batchImpls(fx *batchFixture) []handlerImpl {
	return []handlerImpl{
		{"graphqlconnect", fx.graphqlconnect},
		{"gqlgen-cached", fx.gqlgenCached},
		{"gqlgen-uncached", fx.gqlgenUncached},
		{"gqlgen-connect", fx.gqlgenConnect},
	}
}

func benchHandlers(b *testing.B, impls []handlerImpl, body []byte, parallel bool) {
	for _, impl := range impls {
		b.Run(impl.name, func(b *testing.B) {
			if parallel {
				runParallel(b, impl.h, body)
			} else {
				runSequential(b, impl.h, body)
			}
		})
	}
}

func runCalls(b *testing.B, parallel bool, calls int, call func(context.Context)) {
	b.Helper()
	b.ReportAllocs()
	b.ResetTimer()
	if parallel {
		b.RunParallel(func(pb *testing.PB) {
			ctx := context.Background()
			for pb.Next() {
				for j := 0; j < calls; j++ {
					call(ctx)
				}
			}
		})
		return
	}
	ctx := context.Background()
	for i := 0; i < b.N; i++ {
		for j := 0; j < calls; j++ {
			call(ctx)
		}
	}
}

func benchRPCCalls(b *testing.B, parallel bool, calls int, fn func(context.Context)) {
	b.Run("rpc-only", func(b *testing.B) {
		runCalls(b, parallel, calls, fn)
	})
}

func getReviewRPC(fx *reviewsFixture, reqs []*reviewsv1.GetReviewRequest) func(context.Context) {
	spec := fx.connectSpecs[reviewsv1connect.ReviewServiceGetReviewProcedure]
	return func(ctx context.Context) {
		for _, req := range reqs {
			if _, err := rpccall.Call[*reviewsv1.GetReviewResponse](ctx, fx.server, spec, req, nil); err != nil {
				panic(err)
			}
		}
	}
}

func listReviewsByUserRPC(fx *reviewsFixture, reqs []*reviewsv1.ListReviewsByUserRequest) func(context.Context) {
	spec := fx.connectSpecs[reviewsv1connect.ReviewServiceListReviewsByUserProcedure]
	return func(ctx context.Context) {
		for _, req := range reqs {
			if _, err := rpccall.Call[*reviewsv1.ListReviewsByUserResponse](ctx, fx.server, spec, req, nil); err != nil {
				panic(err)
			}
		}
	}
}

func createReviewRPC(fx *reviewsFixture) func(context.Context) {
	spec := fx.connectSpecs[reviewsv1connect.ReviewServiceCreateReviewProcedure]
	req := &reviewsv1.CreateReviewRequest{Body: "New review", AuthorId: "u1"}
	return func(ctx context.Context) {
		if _, err := rpccall.Call[*reviewsv1.CreateReviewResponse](ctx, fx.server, spec, req, nil); err != nil {
			panic(err)
		}
	}
}

func batchGetReviewsRPC(fx *batchFixture, n int) func(context.Context) {
	spec := fx.connectSpecs[batchconnect.ReviewServiceBatchGetReviewsProcedure]
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("r%d", i)
	}
	req := &benchv1.BatchGetReviewsRequest{Ids: ids}
	return func(ctx context.Context) {
		if _, err := rpccall.Call[*benchv1.BatchGetReviewsResponse](ctx, fx.server, spec, req, nil); err != nil {
			panic(err)
		}
	}
}

func BenchmarkSingleObject(b *testing.B) {
	fx := newReviewsFixture()
	body := singleObjectBody()
	benchHandlers(b, reviewsImpls(fx), body, false)
	benchRPCCalls(b, false, 1, getReviewRPC(fx, []*reviewsv1.GetReviewRequest{{Id: "r1"}}))
}

func BenchmarkSingleObjectParallel(b *testing.B) {
	fx := newReviewsFixture()
	body := singleObjectBody()
	benchHandlers(b, reviewsImpls(fx), body, true)
	benchRPCCalls(b, true, 1, getReviewRPC(fx, []*reviewsv1.GetReviewRequest{{Id: "r1"}}))
}

func BenchmarkList(b *testing.B) {
	for _, n := range []int{10, 100, 1000} {
		b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
			fx := newReviewsFixture()
			body := listBody(n)
			benchHandlers(b, reviewsImpls(fx), body, false)
			benchRPCCalls(b, false, 1, listReviewsByUserRPC(fx, []*reviewsv1.ListReviewsByUserRequest{{UserId: "u1", PageSize: int32Ptr(int32(n))}}))
		})
	}
}

func BenchmarkListParallel(b *testing.B) {
	for _, n := range []int{10, 100, 1000} {
		b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
			fx := newReviewsFixture()
			body := listBody(n)
			benchHandlers(b, reviewsImpls(fx), body, true)
			benchRPCCalls(b, true, 1, listReviewsByUserRPC(fx, []*reviewsv1.ListReviewsByUserRequest{{UserId: "u1", PageSize: int32Ptr(int32(n))}}))
		})
	}
}

func BenchmarkEntitiesGet(b *testing.B) {
	for _, n := range []int{1, 10, 100} {
		b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
			fx := newReviewsFixture()
			body := entitiesReviewBody(n)
			benchHandlers(b, reviewsImpls(fx), body, false)
			reqs := make([]*reviewsv1.GetReviewRequest, n)
			for i := range reqs {
				reqs[i] = &reviewsv1.GetReviewRequest{Id: fmt.Sprintf("r%d", i)}
			}
			benchRPCCalls(b, false, 1, getReviewRPC(fx, reqs))
		})
	}
}

func BenchmarkEntitiesGetParallel(b *testing.B) {
	for _, n := range []int{1, 10, 100} {
		b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
			fx := newReviewsFixture()
			body := entitiesReviewBody(n)
			benchHandlers(b, reviewsImpls(fx), body, true)
			reqs := make([]*reviewsv1.GetReviewRequest, n)
			for i := range reqs {
				reqs[i] = &reviewsv1.GetReviewRequest{Id: fmt.Sprintf("r%d", i)}
			}
			benchRPCCalls(b, true, 1, getReviewRPC(fx, reqs))
		})
	}
}

func BenchmarkEntitiesBatchGet(b *testing.B) {
	for _, n := range []int{1, 10, 100} {
		b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
			fx := newBatchFixture()
			body := entitiesReviewBody(n)
			benchHandlers(b, batchImpls(fx), body, false)
			benchRPCCalls(b, false, 1, batchGetReviewsRPC(fx, n))
		})
	}
}

func BenchmarkUserReviews(b *testing.B) {
	for _, n := range []int{1, 10, 100} {
		b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
			fx := newReviewsFixture()
			body := entitiesUserBody(n)
			benchHandlers(b, reviewsImpls(fx), body, false)
			reqs := make([]*reviewsv1.ListReviewsByUserRequest, n)
			for i := range reqs {
				reqs[i] = &reviewsv1.ListReviewsByUserRequest{UserId: fmt.Sprintf("u%d", i)}
			}
			benchRPCCalls(b, false, 1, listReviewsByUserRPC(fx, reqs))
		})
	}
}

func BenchmarkMutation(b *testing.B) {
	fx := newReviewsFixture()
	body := mutationBody()
	benchHandlers(b, reviewsImpls(fx), body, false)
	benchRPCCalls(b, false, 1, createReviewRPC(fx))
}

func BenchmarkVariables(b *testing.B) {
	fx := newReviewsFixture()
	body := variablesBody()
	benchHandlers(b, reviewsImpls(fx), body, false)
	benchRPCCalls(b, false, 1, getReviewRPC(fx, []*reviewsv1.GetReviewRequest{{Id: "r1"}}))
}

func BenchmarkServiceSDL(b *testing.B) {
	fx := newReviewsFixture()
	benchHandlers(b, reviewsImpls(fx), serviceSDLBody(), false)
}

func int32Ptr(v int32) *int32 { return &v }
