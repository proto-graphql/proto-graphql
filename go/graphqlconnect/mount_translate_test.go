package graphqlconnect_test

import (
	"context"
	"path/filepath"
	"sort"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	"github.com/proto-graphql/proto-graphql/go/internal/translate"
)

type noopScalarCodec struct{}

func (noopScalarCodec) Encode(protoreflect.FieldDescriptor, protoreflect.Value) (any, error) {
	return nil, nil
}

func (noopScalarCodec) Decode(protoreflect.FieldDescriptor, any) (protoreflect.Value, error) {
	return protoreflect.Value{}, nil
}

func TestMountTranslatedTestdataServices(t *testing.T) {
	paths, err := filepath.Glob("../internal/translate/testdata/*.proto")
	if err != nil {
		t.Fatalf("glob testdata: %v", err)
	}
	files := make([]string, len(paths))
	for i, path := range paths {
		files[i] = filepath.Base(path)
	}
	sort.Strings(files)
	compiler := protocompile.Compiler{
		Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{
			ImportPaths: []string{"../internal/translate/testdata", "../../proto"},
		}),
		SourceInfoMode: protocompile.SourceInfoStandard,
	}
	compiled, err := compiler.Compile(context.Background(), files...)
	if err != nil {
		t.Fatalf("compile testdata: %v", err)
	}
	services := []protoreflect.ServiceDescriptor{}
	seenFiles := map[string]bool{}
	var visit func(protoreflect.FileDescriptor)
	visit = func(file protoreflect.FileDescriptor) {
		if file == nil || seenFiles[file.Path()] {
			return
		}
		seenFiles[file.Path()] = true
		for i := 0; i < file.Services().Len(); i++ {
			services = append(services, file.Services().Get(i))
		}
		imports := file.Imports()
		for i := 0; i < imports.Len(); i++ {
			if imp := imports.Get(i).FileDescriptor; imp != nil {
				visit(imp)
			}
		}
	}
	for _, file := range compiled {
		visit(file)
	}
	sort.Slice(services, func(i, j int) bool {
		return services[i].FullName() < services[j].FullName()
	})
	dialects := []string{ir.FederationApollo2, ir.FederationGraphQL}
	convertedNames := map[string]map[string]bool{}
	for _, dialect := range dialects {
		convertedNames[dialect] = map[string]bool{}
	}
	for _, svc := range services {
		for _, dialect := range dialects {
			doc, err := translate.Service(svc, translate.Options{Federation: dialect})
			if err != nil {
				continue
			}
			convertedNames[dialect][string(svc.FullName())] = true
			if len(doc.Query) == 0 && len(doc.Mutation) == 0 && len(doc.Objects) == 0 {
				continue
			}
			encoded, err := ir.Encode(doc)
			if err != nil {
				t.Fatalf("%s: encode IR: %v", svc.FullName(), err)
			}
			server := connect.NewServer()
			for i := 0; i < svc.Methods().Len(); i++ {
				md := svc.Methods().Get(i)
				server.Register(connect.Method{
					Spec: connect.Spec{
						Procedure:  "/" + string(svc.FullName()) + "/" + string(md.Name()),
						Schema:     md,
						StreamType: connect.StreamTypeUnary,
					},
					Handler: func(context.Context, connect.Spec, connect.ServerStream) error { return nil },
				})
			}
			var opts []graphqlconnect.Option
			for _, name := range customScalarNames(doc) {
				opts = append(opts, graphqlconnect.WithScalar(name, noopScalarCodec{}))
			}
			if _, err := graphqlconnect.NewHandler(server, graphqlconnect.NewSubgraph(encoded), opts...); err != nil {
				t.Errorf("%s (%s): NewHandler: %v", svc.FullName(), dialect, err)
			}
		}
	}
	wantNames := []string{
		"reviews.v1.ReviewService",
		"translate.testdata.federation.ArticleService",
		"translate.testdata.federation.BatchParentReviewService",
		"translate.testdata.federation.BothReviewService",
		"translate.testdata.federation.ExternalReviewService",
		"translate.testdata.federation.GroupParentReviewService",
		"translate.testdata.federation.InputOnlyKeyEntityService",
		"translate.testdata.federation.ItemService",
		"translate.testdata.federation.LocalCommentService",
		"translate.testdata.federation.NoteService",
		"translate.testdata.federation.ParentReviewService",
		"translate.testdata.federation.ShareableService",
		"translate.testdata.federation.SimpleFederationQueryService",
		"translate.testdata.federation.TagService",
		"translate.testdata.federation.TeamService",
		"translate.testdata.services.BatchGroupService",
		"translate.testdata.services.BatchOnQueryService",
		"translate.testdata.services.BatchService",
		"translate.testdata.schemakeepreqresp.NormalService",
		"translate.testdata.serviceerrors.IgnoredInputService",
		"translate.testdata.schemaignorereqresp.NormalService",
		"translate.testdata.batchfields.BatchKeyIgnoredService",
		"translate.testdata.batchfields.BatchKeyIgnoredObjectService",
		"translate.testdata.batchfields.BatchKeyOutputOnlyService",
		"translate.testdata.ignoredfielderrors.BindingIgnoredService",
		"translate.testdata.scalarignored.ScalarIgnoredService",
		"translate.testdata.services.DescriptionService",
		"translate.testdata.services.EmptyMessageService",
		"translate.testdata.services.EmptyService",
		"translate.testdata.services.IgnoreService",
		"translate.testdata.services.OneofScalarService",
		"translate.testdata.services.QueryService",
		"translate.testdata.services.ReachableService",
		"translate.testdata.services.UserService",
		"translate.testdata.oneofinputcycles.OneofInputCycleService",
		"translate.testdata.oneofinputservices.OneofInputService",
		"translate.testdata.lookuprules.ArchivedItemService",
		"translate.testdata.lookuprules.EntryService",
		"translate.testdata.lookuprules.MatchingKeyService",
		"translate.testdata.lookuprules.MultiParentService",
		"translate.testdata.lookuprules.NoGraphQLOptionsService",
		"translate.testdata.lookuprules.WidgetGetService",
		"translate.testdata.lookupfixes.FixedAutoLookupService",
		"translate.testdata.lookupfixes.FixedBatchLookupService",
		"translate.testdata.lookupfixes.FixedGetLookupService",
		"translate.testdata.lookupfixes.FixedLookupArgumentNameService",
		"translate.testdata.lookupfixes.FixedLookupArgumentTypeService",
		"translate.testdata.lookupfixes.FixedInternalLookupService",
		"translate.testdata.lookupmultifix.FixedLookupListAndSingleFieldResponseService",
		"translate.testdata.lookupmultifix.FixedLookupListFieldOnlyResponseService",
		"translate.testdata.lookupmultifix.FixedLookupListOnlyResponseService",
		"translate.testdata.lookupdeprecationfixes.FixedLookupMessageDeprecatedService",
		"translate.testdata.lookupmultifix.FixedLookupMultipleResponseFieldsService",
		"translate.testdata.lookupdeprecationfixes.FixedLookupOptionalDeprecatedService",
		"translate.testdata.lookupfixes.FixedLookupInputNullabilityService",
		"translate.testdata.lookupfixes.FixedPlainQueryService",
		"translate.testdata.lookupfixes.FixedStreamingService",
		"translate.testdata.lookupfixes.LookupRenamedResponseFieldService",
		"translate.testdata.lookupfixes.LookupResponseMessageNotEntityService",
		"translate.testdata.lookupfixesfiledeprecated.FileDeprecatedLookupService",
		"translate.testdata.services.IDBindingService",
		"translate.testdata.services.MutationService",
		"translate.testdata.services.MutualService",
		"translate.testdata.services.OneofBindingService",
		"translate.testdata.oneofinputservices.SquashRequestBindingService",
		"translate.testdata.fieldsettype.FieldSetService",
		"translate.testdata.reservedfields.FieldsService",
		"translate.testdata.inputreservedbase.InputNamesService",
	}
	wantSet := map[string]bool{}
	for _, name := range wantNames {
		wantSet[name] = true
	}
	for _, dialect := range dialects {
		var missing, unexpected []string
		for _, name := range wantNames {
			if !convertedNames[dialect][name] {
				missing = append(missing, name)
			}
		}
		for name := range convertedNames[dialect] {
			if !wantSet[name] {
				unexpected = append(unexpected, name)
			}
		}
		sort.Strings(unexpected)
		if len(missing) > 0 || len(unexpected) > 0 {
			t.Fatalf("%s converted testdata services mismatch: missing=%v unexpected=%v", dialect, missing, unexpected)
		}
	}
}

func customScalarNames(doc *ir.Subgraph) []string {
	names := map[string]bool{}
	add := func(tr ir.TypeRef) {
		if tr.Kind == ir.KindScalar && !isBuiltinScalarName(tr.Name) {
			names[tr.Name] = true
		}
	}
	for _, name := range doc.Scalars {
		if !isBuiltinScalarName(name) {
			names[name] = true
		}
	}
	for _, f := range doc.Query {
		add(f.Type)
		for _, a := range f.Args {
			add(a.Type)
		}
	}
	for _, f := range doc.Mutation {
		add(f.Type)
		for _, a := range f.Args {
			add(a.Type)
		}
	}
	for _, o := range doc.Objects {
		for _, f := range o.Fields {
			add(f.Type)
			for _, a := range f.Args {
				add(a.Type)
			}
		}
	}
	for _, in := range doc.Inputs {
		for _, f := range in.Fields {
			add(f.Type)
		}
	}
	out := make([]string, 0, len(names))
	for name := range names {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func isBuiltinScalarName(name string) bool {
	switch name {
	case "String", "Boolean", "Int", "Float", "ID":
		return true
	default:
		return false
	}
}
