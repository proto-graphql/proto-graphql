package graphqlconnect_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	federationv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1/federationv1connect"
)

func TestSiblingBranchesUseIndependentNullMarks(t *testing.T) {
	t.Run("aliased non-null failure repeats deterministically", func(t *testing.T) {
		svc := newTestFederationService()
		svc.listTeamsFunc = func(context.Context, *federationv1.ListTeamsRequest) (*federationv1.ListTeamsResponse, error) {
			return &federationv1.ListTeamsResponse{Teams: []*federationv1.Team{
				{
					Id: "t1",
					Lead: &federationv1.Lead{
						Status:  federationv1.Color_COLOR_UNSPECIFIED,
						Product: &federationv1.Product{Id: 1},
					},
				},
				{
					Id: "t2",
					Lead: &federationv1.Lead{
						Status:  federationv1.Color_COLOR_UNSPECIFIED,
						Product: &federationv1.Product{Id: 2},
					},
				},
			}}, nil
		}
		h := buildFederationHandler(t, svc, nil)
		query := `{ teams { a: lead { status } b: lead { status } } }`
		first := doGraphQL(t, h, query, nil, nil)
		assertJSONDataOnly(t, first, `{"teams": null}`)
		if len(first.Errors) != 1 || strings.Join(pathStrings(first.Errors[0].Path), ".") != "teams.0.a.status" {
			t.Fatalf("errors = %+v, want teams.0.a.status", first.Errors)
		}
		wantBody := string(first.Body)
		for i := 0; i < 300; i++ {
			resp := doGraphQL(t, h, query, nil, nil)
			if string(resp.Body) != wantBody {
				t.Fatalf("iteration %d body = %s, want %s", i, resp.Body, wantBody)
			}
		}
	})

	// This test fixes only the order in which the two RPC handlers are called;
	// the full branch results are still joined deterministically.
	t.Run("RPC handlers called in both orders", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		statusField := findField(findObject(doc, "Lead"), "status")
		statusField.Source = ir.FieldSource{RPC: &ir.RPCSource{
			Procedure:     federationv1connect.FederationServiceCheckLeadProcedure,
			ResponseField: 1,
		}}

		for _, tc := range []struct {
			name   string
			aFirst bool
		}{
			{name: "a handler returns first", aFirst: true},
			{name: "b handler returns first", aFirst: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				svc := newTestFederationService()
				svc.listTeamsFunc = func(context.Context, *federationv1.ListTeamsRequest) (*federationv1.ListTeamsResponse, error) {
					return &federationv1.ListTeamsResponse{Teams: []*federationv1.Team{{
						Id: "t1",
						Lead: &federationv1.Lead{
							Product: &federationv1.Product{Id: 1, Name: "p-one"},
						},
					}}}, nil
				}
				aDone := make(chan struct{})
				bDone := make(chan struct{})
				svc.productReviewsFunc = func(_ context.Context, req *federationv1.ListReviewsByProductRequest) (*federationv1.ListReviewsByProductResponse, error) {
					if !tc.aFirst {
						<-bDone
					}
					if tc.aFirst {
						close(aDone)
					}
					return &federationv1.ListReviewsByProductResponse{Reviews: []*federationv1.Review{svc.reviews["r1"]}}, nil
				}
				svc.checkLeadFunc = func(context.Context, *federationv1.CheckLeadRequest) (*federationv1.CheckLeadResponse, error) {
					if tc.aFirst {
						<-aDone
					} else {
						close(bDone)
					}
					return &federationv1.CheckLeadResponse{Status: federationv1.Color_COLOR_UNSPECIFIED}, nil
				}
				h := buildFederationHandlerFromIR(t, doc, svc, defaultOptions()...)
				resp := doGraphQL(t, h, `{
					teams {
						a: lead { product { reviews { id } } }
						b: lead { status }
					}
				}`, nil, nil)
				assertJSONDataOnly(t, resp, `{"teams": null}`)
				if len(resp.Errors) != 1 {
					t.Fatalf("errors = %+v, want 1", resp.Errors)
				}
				if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "teams.0.b.status" {
					t.Fatalf("path = %s, want teams.0.b.status", got)
				}
				svc.mu.Lock()
				defer svc.mu.Unlock()
				if len(svc.productReviewsCalls) != 1 || svc.productReviewsCalls[0] != 1 {
					t.Fatalf("ListReviewsByProduct calls = %v, want [1]", svc.productReviewsCalls)
				}
				if len(svc.checkLeadCalls) != 1 {
					t.Fatalf("CheckLead calls = %v, want 1", svc.checkLeadCalls)
				}
			})
		}
	})

	const iterations = 400
	t.Run("proto failure repeats with identical RPCs", func(t *testing.T) {
		svc := newTestFederationService()
		svc.listTeamsFunc = func(context.Context, *federationv1.ListTeamsRequest) (*federationv1.ListTeamsResponse, error) {
			return &federationv1.ListTeamsResponse{Teams: []*federationv1.Team{{
				Id: "t1",
				Lead: &federationv1.Lead{
					Status:  federationv1.Color_COLOR_UNSPECIFIED,
					Product: &federationv1.Product{Id: 1, Name: "p-one"},
				},
			}}}, nil
		}
		h := buildFederationHandler(t, svc, nil)
		query := `{ teams { a: lead { product { reviews { id } } } b: lead { status } } }`
		first := doGraphQL(t, h, query, nil, nil)
		assertJSONDataOnly(t, first, `{"teams": null}`)
		if len(first.Errors) != 1 || strings.Join(pathStrings(first.Errors[0].Path), ".") != "teams.0.b.status" {
			t.Fatalf("errors = %+v, want teams.0.b.status", first.Errors)
		}
		wantBody := string(first.Body)
		svc.mu.Lock()
		wantCalls := append([]int32(nil), svc.productReviewsCalls...)
		svc.mu.Unlock()
		if fmt.Sprint(wantCalls) != "[1]" {
			t.Fatalf("ListReviewsByProduct calls = %v, want [1]", wantCalls)
		}
		seen := len(wantCalls)
		mismatches := 0
		var detail string
		for i := 0; i < iterations; i++ {
			resp := doGraphQL(t, h, query, nil, nil)
			svc.mu.Lock()
			newCalls := append([]int32(nil), svc.productReviewsCalls[seen:]...)
			svc.mu.Unlock()
			seen += len(newCalls)
			if string(resp.Body) != wantBody || fmt.Sprint(newCalls) != fmt.Sprint(wantCalls) {
				mismatches++
				if detail == "" {
					detail = fmt.Sprintf("iteration %d: body=%s calls=%v", i, resp.Body, newCalls)
				}
			}
		}
		if mismatches > 0 {
			t.Fatalf("%d/%d iterations differed: %s", mismatches, iterations, detail)
		}
	})

	t.Run("RPC failure repeats with identical RPCs", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		statusField := findField(findObject(doc, "Lead"), "status")
		statusField.Source = ir.FieldSource{RPC: &ir.RPCSource{
			Procedure:     federationv1connect.FederationServiceCheckLeadProcedure,
			ResponseField: 1,
		}}
		svc := newTestFederationService()
		svc.listTeamsFunc = func(context.Context, *federationv1.ListTeamsRequest) (*federationv1.ListTeamsResponse, error) {
			return &federationv1.ListTeamsResponse{Teams: []*federationv1.Team{{
				Id: "t1",
				Lead: &federationv1.Lead{
					Product: &federationv1.Product{Id: 1, Name: "p-one"},
				},
			}}}, nil
		}
		svc.checkLeadFunc = func(context.Context, *federationv1.CheckLeadRequest) (*federationv1.CheckLeadResponse, error) {
			return &federationv1.CheckLeadResponse{Status: federationv1.Color_COLOR_UNSPECIFIED}, nil
		}
		h := buildFederationHandlerFromIR(t, doc, svc, defaultOptions()...)
		query := `{ teams { a: lead { product { reviews { id } } } b: lead { status } } }`
		first := doGraphQL(t, h, query, nil, nil)
		assertJSONDataOnly(t, first, `{"teams": null}`)
		if len(first.Errors) != 1 || strings.Join(pathStrings(first.Errors[0].Path), ".") != "teams.0.b.status" {
			t.Fatalf("errors = %+v, want teams.0.b.status", first.Errors)
		}
		wantBody := string(first.Body)
		svc.mu.Lock()
		wantCalls := append([]int32(nil), svc.productReviewsCalls...)
		wantCheckLeads := len(svc.checkLeadCalls)
		svc.mu.Unlock()
		if fmt.Sprint(wantCalls) != "[1]" || wantCheckLeads != 1 {
			t.Fatalf("calls = %v, checkLead = %d, want [1], 1", wantCalls, wantCheckLeads)
		}
		seen := len(wantCalls)
		seenCheckLeads := wantCheckLeads
		mismatches := 0
		var detail string
		for i := 0; i < iterations; i++ {
			resp := doGraphQL(t, h, query, nil, nil)
			svc.mu.Lock()
			newCalls := append([]int32(nil), svc.productReviewsCalls[seen:]...)
			newCheckLeads := len(svc.checkLeadCalls) - seenCheckLeads
			svc.mu.Unlock()
			seen += len(newCalls)
			seenCheckLeads += newCheckLeads
			if string(resp.Body) != wantBody || fmt.Sprint(newCalls) != fmt.Sprint(wantCalls) || newCheckLeads != 1 {
				mismatches++
				if detail == "" {
					detail = fmt.Sprintf("iteration %d: body=%s calls=%v checkLead=%d", i, resp.Body, newCalls, newCheckLeads)
				}
			}
		}
		if mismatches > 0 {
			t.Fatalf("%d/%d iterations differed: %s", mismatches, iterations, detail)
		}
	})
}
