package translate_test

import (
	"context"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	"github.com/proto-graphql/proto-graphql/go/internal/translate"
)

// TestDialectsReportSameErrors converts every service in every test proto with
// both dialects and checks that the accepted services and error messages match.
func TestDialectsReportSameErrors(t *testing.T) {
	roots := []string{
		"testdata",
		filepath.Join("..", "graphqlconnectgen", "testdata"),
		filepath.Join("..", "testproto", "proto"),
		filepath.Join("..", "..", "examples", "reviews", "proto"),
	}
	protoCount := 0
	serviceCount := 0
	failedCount := 0
	passingCount := 0
	for _, root := range roots {
		var names []string
		err := filepath.WalkDir(root, func(p string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() || filepath.Ext(p) != ".proto" {
				return nil
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			names = append(names, filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
		if len(names) == 0 {
			continue
		}
		sort.Strings(names)
		protoCount += len(names)
		compiler := protocompile.Compiler{
			Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{
				ImportPaths: []string{root, filepath.Join("..", "..", "..", "proto")},
			}),
			SourceInfoMode: protocompile.SourceInfoStandard,
		}
		compiled, err := compiler.Compile(context.Background(), names...)
		if err != nil {
			t.Fatalf("compile %s: %v", root, err)
		}
		var services []protoreflect.ServiceDescriptor
		seen := map[string]bool{}
		var visit func(protoreflect.FileDescriptor)
		visit = func(file protoreflect.FileDescriptor) {
			if file == nil || seen[file.Path()] {
				return
			}
			seen[file.Path()] = true
			for i := 0; i < file.Services().Len(); i++ {
				services = append(services, file.Services().Get(i))
			}
			imports := file.Imports()
			for i := 0; i < imports.Len(); i++ {
				if imp := imports.Get(i); imp.FileDescriptor != nil {
					visit(imp.FileDescriptor)
				}
			}
		}
		for _, file := range compiled {
			visit(file)
		}
		sort.Slice(services, func(i, j int) bool {
			return services[i].FullName() < services[j].FullName()
		})
		for _, svc := range services {
			serviceCount++
			_, graphqlErr := translate.Service(svc, translate.Options{Federation: ir.FederationGraphQL})
			_, apollo2Err := translate.Service(svc, translate.Options{Federation: ir.FederationApollo2})
			if graphqlErr != nil {
				failedCount++
			} else {
				passingCount++
			}
			switch {
			case graphqlErr == nil && apollo2Err == nil:
			case graphqlErr == nil || apollo2Err == nil:
				t.Errorf("%s: error mismatch: graphql=%v apollo2=%v", svc.FullName(), graphqlErr, apollo2Err)
			default:
				if graphqlErr.Error() != apollo2Err.Error() {
					t.Errorf("%s: error differs between dialects:\ngraphql:\n%s\napollo2:\n%s", svc.FullName(), graphqlErr, apollo2Err)
				}
			}
		}
	}
	if protoCount == 0 || serviceCount == 0 {
		t.Fatalf("checked %d protos and %d services, want more than zero", protoCount, serviceCount)
	}
	if failedCount == 0 {
		t.Fatal("no service failed in either dialect; check that error fixtures are still covered")
	}
	if passingCount == 0 {
		t.Fatal("no service passed in both dialects; check that valid fixtures are still covered")
	}
	t.Logf("checked %d protos and %d services (%d failing and %d passing in both dialects)", protoCount, serviceCount, failedCount, passingCount)
}

func TestValidateOptionsFederation(t *testing.T) {
	cases := []struct {
		name       string
		federation string
		wantSubstr []string
	}{
		{
			name:       "missing",
			federation: "",
			wantSubstr: []string{"federation is required", "federation=apollo2", "Apollo Federation 2 subgraph protocol", "federation=graphql", "GraphQL Federation specification", "experimental"},
		},
		{
			name:       "unknown",
			federation: "apollo1",
			wantSubstr: []string{`unknown federation dialect "apollo1"`, "federation=apollo2", "federation=graphql", "experimental"},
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
			if strings.Index(got, "federation=apollo2") > strings.Index(got, "federation=graphql") {
				t.Errorf("problem %q must mention federation=apollo2 before federation=graphql", got)
			}
		})
	}
	for _, dialect := range []string{ir.FederationApollo2, ir.FederationGraphQL} {
		if problems := translate.ValidateOptions(translate.Options{Federation: dialect}); len(problems) != 0 {
			t.Errorf("ValidateOptions(%s) = %+v, want none", dialect, problems)
		}
	}
}
