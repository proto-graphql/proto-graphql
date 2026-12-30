package graphqlconnect_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	reviewsv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/reviews/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/reviews/v1/reviewsconnect"
	reviewsgqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gengraphql/reviews/v1/reviewsgraphqlconnect"
)

func buildGraphqlReviewHandler(t *testing.T, svc *testReviewService) http.Handler {
	t.Helper()
	server := connect.NewServer()
	reviewsconnect.RegisterReviewServiceHandler(server, svc)
	h, err := graphqlconnect.NewHandler(server, reviewsgqlconnect.ReviewServiceSubgraph, defaultOptions()...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	return h
}

func TestAppendixAQueriesGraphqlDialect(t *testing.T) {
	t.Run("query root fields and references", func(t *testing.T) {
		svc := newTestReviewService()
		h := buildGraphqlReviewHandler(t, svc)

		resp := doGraphQL(t, h, `{
			review(id: "r1") { id body author { __typename id reviews { id body } } }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"review": {
				"id": "r1",
				"body": "body-one",
				"author": {
					"__typename": "User",
					"id": "u1",
					"reviews": [
						{"id": "r1", "body": "body-one"},
						{"id": "r2", "body": "body-two"}
					]
				}
			}
		}`)
		batchCalls, listCalls := svc.snapshot()
		if len(batchCalls) != 0 {
			t.Fatalf("BatchGetReviews calls = %v, want none for a root-returned entity", batchCalls)
		}
		if len(listCalls) != 1 || listCalls[0].userID != "u1" {
			t.Fatalf("ListReviewsByUser calls = %+v, want one for u1", listCalls)
		}

		resp = doGraphQL(t, h, `{ reviewsByUser(userId: "u1", pageSize: 5) { id author { id } } }`, nil, nil)
		assertJSONData(t, resp, `{"reviewsByUser": [
			{"id": "r1", "author": {"id": "u1"}},
			{"id": "r2", "author": {"id": "u1"}}
		]}`)
		_, listCalls = svc.snapshot()
		if len(listCalls) != 2 || listCalls[1].userID != "u1" || listCalls[1].pageSize == nil || *listCalls[1].pageSize != 5 {
			t.Fatalf("ListReviewsByUser calls = %+v, want query call with pageSize 5", listCalls)
		}
	})

	t.Run("internal lookup is an ordinary Query field", func(t *testing.T) {
		svc := newTestReviewService()
		h := buildGraphqlReviewHandler(t, svc)
		resp := doGraphQL(t, h, `{ userById(id: "u2") { __typename id reviews { id } } }`, nil, nil)
		assertJSONData(t, resp, `{
			"userById": {
				"__typename": "User",
				"id": "u2",
				"reviews": [{"id": "r3"}]
			}
		}`)
		_, listCalls := svc.snapshot()
		if len(listCalls) != 1 || listCalls[0].userID != "u2" {
			t.Fatalf("ListReviewsByUser calls = %+v, want one for u2", listCalls)
		}
	})

	t.Run("lookup fields resolve local and other subgraph types", func(t *testing.T) {
		svc := newTestReviewService()
		h := buildGraphqlReviewHandler(t, svc)
		resp := doGraphQL(t, h, `{
			review(id: "r1") { __typename id body author { __typename id reviews { id } } }
			user: userById(id: "u2") { __typename id reviews { id } }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"review": {
				"__typename": "Review",
				"id": "r1",
				"body": "body-one",
				"author": {"__typename": "User", "id": "u1", "reviews": [{"id": "r1"}, {"id": "r2"}]}
			},
			"user": {
				"__typename": "User",
				"id": "u2",
				"reviews": [{"id": "r3"}]
			}
		}`)
		batchCalls, _ := svc.snapshot()
		if len(batchCalls) != 0 {
			t.Fatalf("BatchGetReviews calls = %v, want none", batchCalls)
		}
	})

	t.Run("lookup variable and alias", func(t *testing.T) {
		svc := newTestReviewService()
		h := buildGraphqlReviewHandler(t, svc)
		resp := doGraphQL(t, h, `query($id: ID!) {
			found: review(id: $id) { id body }
			user: userById(id: "u2") { id }
		}`, map[string]any{"id": "r2"}, nil)
		assertJSONData(t, resp, `{
			"found": {"id": "r2", "body": "body-two"},
			"user": {"id": "u2"}
		}`)
	})

	t.Run("lookup missing entity returns null", func(t *testing.T) {
		svc := newTestReviewService()
		h := buildGraphqlReviewHandler(t, svc)
		resp := doGraphQL(t, h, `{
			missing: review(id: "missing") { id body }
			present: review(id: "r1") { id body }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"missing": null,
			"present": {"id": "r1", "body": "body-one"}
		}`)
	})

	t.Run("Get lookup NOT_FOUND returns null without errors", func(t *testing.T) {
		svc := newTestReviewService()
		svc.getReview = func(context.Context, *reviewsv1.GetReviewRequest) (*reviewsv1.GetReviewResponse, error) {
			return nil, connect.NewError(connect.CodeNotFound, "review not found")
		}
		h := buildGraphqlReviewHandler(t, svc)
		resp := doGraphQL(t, h, `{ review(id: "missing") { id body } }`, nil, nil)
		assertJSONData(t, resp, `{"review": null}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %+v, want none", resp.Errors)
		}
	})

	t.Run("Get lookup other RPC error propagates", func(t *testing.T) {
		svc := newTestReviewService()
		svc.getReview = func(context.Context, *reviewsv1.GetReviewRequest) (*reviewsv1.GetReviewResponse, error) {
			return nil, connect.NewError(connect.CodeUnavailable, "lookup unavailable")
		}
		h := buildGraphqlReviewHandler(t, svc)
		resp := doGraphQL(t, h, `{ review(id: "r1") { id } }`, nil, nil)
		assertJSONDataOnly(t, resp, `{"review": null}`)
		if len(resp.Errors) != 1 || resp.Errors[0].Message != "lookup unavailable" || resp.Errors[0].Extensions["code"] != "UNAVAILABLE" {
			t.Fatalf("errors = %+v", resp.Errors)
		}
	})

	t.Run("lookup error marks each included position", func(t *testing.T) {
		svc := newTestReviewService()
		svc.getReview = func(context.Context, *reviewsv1.GetReviewRequest) (*reviewsv1.GetReviewResponse, error) {
			return nil, connect.NewError(connect.CodeUnavailable, "lookup unavailable")
		}
		h := buildGraphqlReviewHandler(t, svc)
		resp := doGraphQL(t, h, `{
			a: review(id: "r1") { __typename }
			user: userById(id: "u1") { __typename }
			b: review(id: "r2") { __typename }
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"a": null, "user": {"__typename": "User"}, "b": null}`)
		if len(resp.Errors) != 2 {
			t.Fatalf("errors = %+v, want 2", resp.Errors)
		}
		for i, wantPath := range [][]string{{"a"}, {"b"}} {
			got := pathStrings(resp.Errors[i].Path)
			if strings.Join(got, ".") != strings.Join(wantPath, ".") {
				t.Fatalf("error[%d] path = %v, want %v", i, got, wantPath)
			}
			if resp.Errors[i].Message != "lookup unavailable" || resp.Errors[i].Extensions["code"] != "UNAVAILABLE" {
				t.Fatalf("error[%d] = %+v", i, resp.Errors[i])
			}
		}
	})
}
