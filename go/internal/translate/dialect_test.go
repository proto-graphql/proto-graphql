package translate_test

import (
	"strings"
	"testing"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	"github.com/proto-graphql/proto-graphql/go/internal/translate"
)

func TestValidateOptionsFederation(t *testing.T) {
	cases := []struct {
		name       string
		federation string
		wantSubstr []string
	}{
		{
			name:       "missing",
			federation: "",
			wantSubstr: []string{"federation is required", "federation=apollo2", "Apollo Federation 2 subgraph protocol"},
		},
		{
			name:       "unknown",
			federation: "apollo1",
			wantSubstr: []string{`unknown federation dialect "apollo1"`, "federation=apollo2"},
		},
		{
			name:       "graphql",
			federation: "graphql",
			wantSubstr: []string{`unknown federation dialect "graphql"`, "federation=apollo2"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			problems := translate.ValidateOptions(translate.Options{Federation: tc.federation})
			if len(problems) != 1 {
				t.Fatalf("ValidateOptions() = %+v, want 1 problem", problems)
			}
			if problems[0].Option != "federation" {
				t.Fatalf("Option = %q, want federation", problems[0].Option)
			}
			got := problems[0].Reason
			for _, want := range tc.wantSubstr {
				if !strings.Contains(got, want) {
					t.Errorf("problem %q missing %q", got, want)
				}
			}
			if strings.Contains(got, "federation=graphql") {
				t.Errorf("problem %q must not advertise federation=graphql", got)
			}
		})
	}
	if problems := translate.ValidateOptions(translate.Options{Federation: ir.FederationApollo2}); len(problems) != 0 {
		t.Errorf("ValidateOptions(apollo2) = %+v, want none", problems)
	}
}
