package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	reviewsv1 "github.com/proto-graphql/proto-graphql/go/examples/reviews/gen/reviews/v1"
	"github.com/proto-graphql/proto-graphql/go/examples/reviews/gen/reviews/v1/reviewsv1connect"
)

const appendixSDL = `extend schema
  @link(url: "https://specs.apollo.dev/federation/v2.x", import: ["@key"])

type Query {
  review(id: ID!): Review
  reviewsByUser(userId: ID!, pageSize: Int): [Review!]
}

type Mutation {
  createReview(input: CreateReviewRequestInput!): CreateReviewResponse!
}

type Review @key(fields: "id") {
  id: ID!
  body: String!
  author: User
}

type User @key(fields: "id") {
  id: ID!
  reviews(pageSize: Int): [Review!]
}

input CreateReviewRequestInput {
  body: String!
  authorId: ID!
}

type CreateReviewResponse {
  review: Review
}
`

type graphQLResponse struct {
	Data   map[string]any `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

func doGraphQL(t *testing.T, url string, query string, variables map[string]any) graphQLResponse {
	t.Helper()
	body := map[string]any{"query": query}
	if variables != nil {
		body["variables"] = variables
	}
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	resp, err := http.Post(url+"/graphql/reviews", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatalf("POST /graphql/reviews: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var out graphQLResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(out.Errors) > 0 {
		t.Fatalf("GraphQL errors = %+v", out.Errors)
	}
	return out
}

func assertJSON(t *testing.T, got any, wantJSON string) {
	t.Helper()
	var want any
	if err := json.Unmarshal([]byte(wantJSON), &want); err != nil {
		t.Fatalf("unmarshal want JSON: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("result mismatch\ngot:  %#v\nwant: %#v", got, want)
	}
}

func normalizeSDL(sdl string) string {
	var lines []string
	for _, line := range strings.Split(sdl, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, `"""`) {
			continue
		}
		line = strings.ReplaceAll(line, "federation/v2.0", "federation/v2")
		line = strings.ReplaceAll(line, "federation/v2.x", "federation/v2")
		lines = append(lines, strings.TrimRight(line, " \t"))
	}
	text := strings.TrimSpace(strings.Join(lines, "\n"))
	var defs []string
	for _, def := range strings.Split(text, "\n\n") {
		def = strings.TrimSpace(def)
		if def != "" {
			defs = append(defs, def)
		}
	}
	sort.Strings(defs)
	return strings.Join(defs, "\n\n") + "\n"
}

func TestServiceSDLMatchesAppendix(t *testing.T) {
	mux, err := newMux()
	if err != nil {
		t.Fatalf("newMux: %v", err)
	}
	ts := httptest.NewServer(mux)
	defer ts.Close()

	resp := doGraphQL(t, ts.URL, `{ _service { sdl } }`, nil)
	sdl := resp.Data["_service"].(map[string]any)["sdl"].(string)

	// The design appendix uses @link federation/v2.x and omits descriptions.
	// The runtime prints v2.0 and turns the proto comments into descriptions,
	// so normalization ignores those differences. Definitions are compared as
	// a set because the schema printer orders them differently from the appendix.
	if got, want := normalizeSDL(sdl), normalizeSDL(appendixSDL); got != want {
		t.Fatalf("SDL mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestReviewQueries(t *testing.T) {
	mux, err := newMux()
	if err != nil {
		t.Fatalf("newMux: %v", err)
	}
	ts := httptest.NewServer(mux)
	defer ts.Close()

	t.Run("query field and reference", func(t *testing.T) {
		resp := doGraphQL(t, ts.URL, `{
			review(id: "r1") {
				id
				body
				author {
					__typename
					id
					reviews { id body }
				}
			}
		}`, nil)
		assertJSON(t, resp.Data, `{
			"review": {
				"id": "r1",
				"body": "Great introduction",
				"author": {
					"__typename": "User",
					"id": "u1",
					"reviews": [
						{"id": "r1", "body": "Great introduction"},
						{"id": "r2", "body": "Useful details"}
					]
				}
			}
		}`)
	})

	t.Run("query list field with page size", func(t *testing.T) {
		resp := doGraphQL(t, ts.URL, `{
			reviewsByUser(userId: "u1", pageSize: 1) { id body }
		}`, nil)
		assertJSON(t, resp.Data, `{
			"reviewsByUser": [{"id": "r1", "body": "Great introduction"}]
		}`)
	})

	t.Run("entities for local and external types", func(t *testing.T) {
		resp := doGraphQL(t, ts.URL, `query($reps: [_Any!]!) {
			_entities(representations: $reps) {
				__typename
				... on Review { id body author { id } }
				... on User { id reviews { id } }
			}
		}`, map[string]any{
			"reps": []any{
				map[string]any{"__typename": "Review", "id": "r1"},
				map[string]any{"__typename": "User", "id": "u2"},
			},
		})
		assertJSON(t, resp.Data, `{
			"_entities": [
				{
					"__typename": "Review",
					"id": "r1",
					"body": "Great introduction",
					"author": {"id": "u1"}
				},
				{
					"__typename": "User",
					"id": "u2",
					"reviews": [{"id": "r3"}]
				}
			]
		}`)
	})

	t.Run("mutation", func(t *testing.T) {
		resp := doGraphQL(t, ts.URL, `mutation {
			createReview(input: { body: "New review", authorId: "u3" }) {
				review { id body author { id } }
			}
		}`, nil)
		assertJSON(t, resp.Data, `{
			"createReview": {
				"review": {
					"id": "r4",
					"body": "New review",
					"author": {"id": "u3"}
				}
			}
		}`)
	})
}

func TestConnectClientOnSameServer(t *testing.T) {
	mux, err := newMux()
	if err != nil {
		t.Fatalf("newMux: %v", err)
	}
	ts := httptest.NewServer(mux)
	defer ts.Close()

	client := reviewsv1connect.NewReviewServiceClient(
		connect.NewClient(connecthttp.NewTransport(ts.Client(), ts.URL)),
	)
	resp, err := client.GetReview(context.Background(), &reviewsv1.GetReviewRequest{Id: "r2"})
	if err != nil {
		t.Fatalf("GetReview: %v", err)
	}
	if got := resp.GetReview(); got.GetId() != "r2" || got.GetBody() != "Useful details" || got.GetAuthorId() != "u1" {
		t.Fatalf("GetReview response = %+v", got)
	}
}
