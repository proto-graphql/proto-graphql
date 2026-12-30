package translate_test

import (
	"path/filepath"
	"testing"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	"github.com/proto-graphql/proto-graphql/go/internal/sdl"
	"github.com/proto-graphql/proto-graphql/go/internal/translate"
)

type goldenServiceCase struct {
	name    string
	service string
	wantErr bool
}

func runGoldenServiceCases(t *testing.T, cases []goldenServiceCase) {
	t.Helper()
	data := compileTestdata(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, dialect := range []string{ir.FederationApollo2, ir.FederationGraphQL} {
				t.Run(dialect, func(t *testing.T) {
					subgraph, err := translate.Service(data.service(t, tc.service), translate.Options{Federation: dialect})
					dir := filepath.Join("testdata", "golden", tc.name)
					if tc.wantErr {
						if err == nil {
							t.Fatalf("Service() error = nil, want error")
						}
						if subgraph != nil {
							t.Fatalf("Service() subgraph = %v, want nil on error", subgraph)
						}
						compareGolden(t, filepath.Join(dir, "error.txt"), err.Error()+"\n")
						return
					}
					if err != nil {
						t.Fatalf("Service() error = %v", err)
					}
					irJSON, err := ir.Encode(subgraph)
					if err != nil {
						t.Fatalf("ir.Encode() error = %v", err)
					}
					compareGolden(t, filepath.Join(dir, dialect+".ir.json"), irJSON+"\n")
					schema := sdl.Print(subgraph)
					compareGolden(t, filepath.Join(dir, dialect+".graphql"), schema)
					validateGoldenSDL(t, tc.name, schema)
					if _, err := ir.Decode(irJSON); err != nil {
						t.Fatalf("ir.Decode() error = %v", err)
					}
				})
			}
		})
	}
}
