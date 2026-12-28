package graphqlconnect_test

import (
	"context"
	"strings"
	"testing"

	federationv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1"
)

func TestNullPropagationPrunesNestedRPCs(t *testing.T) {
	t.Run("single object chain into list", func(t *testing.T) {
		svc := newTestFederationService()
		svc.listTeamsFunc = func(context.Context, *federationv1.ListTeamsRequest) (*federationv1.ListTeamsResponse, error) {
			return &federationv1.ListTeamsResponse{Teams: []*federationv1.Team{
				{
					Id: "t1",
					Lead: &federationv1.Lead{
						Status:  federationv1.Color_COLOR_UNSPECIFIED,
						Product: &federationv1.Product{Id: 1, Name: "p-one"},
					},
				},
				{
					Id: "t2",
					Lead: &federationv1.Lead{
						Status:  federationv1.Color_COLOR_RED,
						Product: &federationv1.Product{Id: 2, Name: "p-two"},
					},
				},
			}}, nil
		}
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			teams {
				lead {
					status
					product { reviews { id } }
				}
			}
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"teams": null}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "teams.0.lead.status" {
			t.Fatalf("path = %s, want teams.0.lead.status", got)
		}
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.productReviewsCalls) != 0 {
			t.Fatalf("ListReviewsByProduct calls = %v, want none", svc.productReviewsCalls)
		}
	})

	t.Run("nullable lead still resolves sibling team", func(t *testing.T) {
		svc := newTestFederationService()
		svc.listTeamsFunc = func(context.Context, *federationv1.ListTeamsRequest) (*federationv1.ListTeamsResponse, error) {
			return &federationv1.ListTeamsResponse{Teams: []*federationv1.Team{
				{
					Id: "t1",
					Lead: &federationv1.Lead{
						Status:  federationv1.Color_COLOR_UNSPECIFIED,
						Product: &federationv1.Product{Id: 1, Name: "p-one"},
					},
				},
				{
					Id: "t2",
					Lead: &federationv1.Lead{
						Status:  federationv1.Color_COLOR_RED,
						Product: &federationv1.Product{Id: 2, Name: "p-two"},
					},
				},
			}}, nil
		}
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "Team"), "lead").Type.Nullable = true
		h := buildFederationHandlerFromIR(t, doc, svc, defaultOptions()...)
		resp := doGraphQL(t, h, `{
			teams {
				id
				lead {
					status
					product { reviews { id } }
				}
			}
		}`, nil, nil)
		assertJSONDataOnly(t, resp, `{"teams": [
			{"id": "t1", "lead": null},
			{"id": "t2", "lead": {"status": "RED", "product": {"reviews": [{"id": "r2"}]}}}
		]}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "teams.0.lead.status" {
			t.Fatalf("path = %s, want teams.0.lead.status", got)
		}
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.productReviewsCalls) != 1 || svc.productReviewsCalls[0] != 2 {
			t.Fatalf("ListReviewsByProduct calls = %v, want [2]", svc.productReviewsCalls)
		}
	})
}
