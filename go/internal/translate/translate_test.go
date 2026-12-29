package translate_test

import (
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/bufbuild/protocompile"
	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	"github.com/proto-graphql/proto-graphql/go/internal/sdl"
	"github.com/proto-graphql/proto-graphql/go/internal/translate"
)

var update = flag.Bool("update", false, "update golden files")

const schemaValidationBase = `
directive @key(fields: FieldSelectionSet!) repeatable on OBJECT | INTERFACE
directive @shareable repeatable on OBJECT | FIELD_DEFINITION
directive @lookup on FIELD_DEFINITION
directive @internal on OBJECT | FIELD_DEFINITION
scalar FieldSelectionSet
`

const apollo2SchemaValidationBase = `
directive @link(url: String!, as: String, for: link__Purpose, import: [link__Import]) repeatable on SCHEMA
directive @key(fields: federation__FieldSet!, resolvable: Boolean = true) repeatable on OBJECT | INTERFACE
directive @shareable repeatable on OBJECT | FIELD_DEFINITION
scalar federation__FieldSet
scalar link__Import
enum link__Purpose { SECURITY EXECUTION }
`

type compiled struct {
	messages map[protoreflect.FullName]protoreflect.MessageDescriptor
	services map[protoreflect.FullName]protoreflect.ServiceDescriptor
}

func compileTestdata(t *testing.T) *compiled {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("testdata", "*.proto"))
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
			ImportPaths: []string{"testdata", "../../../proto"},
		}),
		SourceInfoMode: protocompile.SourceInfoStandard,
	}
	compiledFiles, err := compiler.Compile(context.Background(), files...)
	if err != nil {
		t.Fatalf("compile testdata: %v", err)
	}
	c := &compiled{
		messages: map[protoreflect.FullName]protoreflect.MessageDescriptor{},
		services: map[protoreflect.FullName]protoreflect.ServiceDescriptor{},
	}
	seen := map[string]bool{}
	var visit func(protoreflect.FileDescriptor)
	visit = func(file protoreflect.FileDescriptor) {
		if file == nil || seen[file.Path()] {
			return
		}
		seen[file.Path()] = true
		collectMessages(file.Messages(), c.messages)
		for i := 0; i < file.Services().Len(); i++ {
			svc := file.Services().Get(i)
			c.services[svc.FullName()] = svc
		}
		imports := file.Imports()
		for i := 0; i < imports.Len(); i++ {
			imp := imports.Get(i)
			if imp.FileDescriptor != nil {
				visit(imp.FileDescriptor)
			}
		}
	}
	for _, file := range compiledFiles {
		visit(file)
	}
	addOptionFailureMessage(t, c)
	return c
}

func collectMessages(messages protoreflect.MessageDescriptors, out map[protoreflect.FullName]protoreflect.MessageDescriptor) {
	for i := 0; i < messages.Len(); i++ {
		m := messages.Get(i)
		out[m.FullName()] = m
		collectMessages(m.Messages(), out)
	}
}

func addOptionFailureMessage(t *testing.T, c *compiled) {
	t.Helper()
	raw := protowire.AppendTag(nil, 2056, protowire.BytesType)
	raw = protowire.AppendBytes(raw, []byte{0xff})
	options := &descriptorpb.MessageOptions{}
	options.ProtoReflect().SetUnknown(raw)
	fdp := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("option_failure.proto"),
		Package: proto.String("translate.testdata.optionfailure"),
		Syntax:  proto.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{{
			Name:    proto.String("Bad"),
			Options: options,
		}},
	}
	file, err := protodesc.NewFile(fdp, nil)
	if err != nil {
		t.Fatalf("build option failure descriptor: %v", err)
	}
	message := file.Messages().ByName("Bad")
	c.messages[message.FullName()] = message
}

func (c *compiled) message(t *testing.T, name string) protoreflect.MessageDescriptor {
	t.Helper()
	m, ok := c.messages[protoreflect.FullName(name)]
	if !ok {
		t.Fatalf("message %s not found in testdata", name)
	}
	return m
}

func (c *compiled) service(t *testing.T, name string) protoreflect.ServiceDescriptor {
	t.Helper()
	svc, ok := c.services[protoreflect.FullName(name)]
	if !ok {
		t.Fatalf("service %s not found in testdata", name)
	}
	return svc
}

func (c *compiled) messagesFor(t *testing.T, names []string) []protoreflect.MessageDescriptor {
	t.Helper()
	out := make([]protoreflect.MessageDescriptor, len(names))
	for i, name := range names {
		out[i] = c.message(t, name)
	}
	return out
}

func TestTypesGolden(t *testing.T) {
	data := compileTestdata(t)
	const p = "translate.testdata."
	cases := []struct {
		name    string
		outputs []string
		inputs  []string
		opts    translate.Options
		wantErr bool
	}{
		{
			name:    "type_names",
			outputs: []string{p + "typenames.Root"},
			inputs:  []string{p + "typenames.Root"},
		},
		{
			name:    "field_names",
			outputs: []string{p + "fieldnames.Fields"},
			inputs:  []string{p + "fieldnames.Fields"},
		},
		{
			name:    "nullability",
			outputs: []string{p + "nullability.Null"},
			inputs:  []string{p + "nullability.Null"},
		},
		{
			name:    "nullability_proto2",
			outputs: []string{p + "proto2.M"},
			inputs:  []string{p + "proto2.M"},
		},
		{
			name:    "comments",
			outputs: []string{p + "comments.Commented"},
			inputs:  []string{p + "comments.Commented"},
		},
		{
			name:    "deprecation",
			outputs: []string{p + "deprecation.DeprecatedMessage", p + "deprecation.NotDeprecatedMessage"},
			inputs:  []string{p + "deprecation.NotDeprecatedMessage"},
		},
		{
			name:    "ignore",
			outputs: []string{p + "ignore.Root"},
			inputs:  []string{p + "ignore.Root"},
		},
		{
			name:    "enums",
			outputs: []string{p + "enums.Holder"},
			inputs:  []string{p + "enums.Holder"},
		},
		{
			name:    "oneof",
			outputs: []string{p + "oneof.Parent"},
			inputs:  []string{p + "oneof.Parent"},
		},
		{
			name:    "oneof_non_message",
			outputs: []string{p + "oneofnonmessage.Bad"},
			wantErr: true,
		},
		{
			name:    "squash_union",
			outputs: []string{p + "squash.Wrapper"},
			inputs:  []string{p + "squash.Wrapper"},
		},
		{
			name:    "scalars",
			outputs: []string{p + "scalars.Scalars"},
			inputs:  []string{p + "scalars.Scalars"},
		},
		{
			name:    "scalar_overrides",
			outputs: []string{p + "scalaroverrides.Overridden"},
			inputs:  []string{p + "scalaroverrides.Overridden"},
			opts: translate.Options{Federation: ir.FederationGraphQL, Scalars: map[string]string{
				"int64":                      "BigInt",
				"int32":                      "SmallInt",
				p + "scalaroverrides.Custom": "Date",
				"google.protobuf.Timestamp":  "Instant",
			}},
		},
		{
			name:    "ids",
			outputs: []string{p + "ids.User"},
			inputs:  []string{p + "ids.User"},
		},
		{
			name:    "nested",
			outputs: []string{p + "nested.Parent"},
			inputs:  []string{p + "nested.Parent"},
		},
		{
			name: "empty",
			outputs: []string{
				p + "empty.Empty",
				p + "empty.AllRemoved",
				p + "empty.ObjectEmpty",
				p + "empty.InputEmpty",
			},
			inputs: []string{
				p + "empty.Empty",
				p + "empty.AllRemoved",
				p + "empty.ObjectEmpty",
				p + "empty.InputEmpty",
			},
		},
		{
			name:    "reachable",
			outputs: []string{p + "reachable.OutputRoot"},
			inputs:  []string{p + "reachable.InputRoot"},
		},
		{
			name:    "cycle",
			outputs: []string{p + "cycle.A"},
			inputs:  []string{p + "cycle.A"},
		},
		{
			name:    "collision",
			outputs: []string{p + "collision.CollisionRoot", p + "collision.OneofCollisionRoot"},
			wantErr: true,
		},
		{
			name:    "reserved_names",
			outputs: []string{p + "reserved.Root"},
			wantErr: true,
		},
		{
			name:    "union_empty",
			outputs: []string{p + "unionempty.Root", p + "unionempty.RootSquash"},
			wantErr: true,
		},
		{
			name:    "union_duplicate",
			outputs: []string{p + "unionduplicate.Root"},
			wantErr: true,
		},
		{
			name:    "duplicate_field_names",
			outputs: []string{p + "dupfields.Root"},
			inputs:  []string{p + "dupfields.Root"},
			wantErr: true,
		},
		{
			name:    "duplicate_enum_values",
			outputs: []string{p + "dupenums.Root"},
			wantErr: true,
		},
		{
			name:    "invalid_names",
			outputs: []string{p + "invalidnames.Root"},
			wantErr: true,
		},
		{
			name:    "squash_invalid",
			outputs: []string{p + "squashinvalid.Root"},
			wantErr: true,
		},
		{
			name:    "enum_alias",
			outputs: []string{p + "enumalias.Root"},
			wantErr: true,
		},
		{
			name: "scalar_options_invalid",
			opts: translate.Options{Federation: ir.FederationGraphQL, Scalars: map[string]string{
				"int64":        "",
				"string":       "bad-name",
				"not_a_scalar": "Custom",
			}},
			wantErr: true,
		},
		{
			name:    "option_read_failure",
			outputs: []string{p + "optionfailure.Bad"},
			wantErr: true,
		},
		{
			name:    "root_scalar",
			outputs: []string{"google.protobuf.Timestamp"},
			inputs:  []string{p + "scalaroverrides.Custom"},
			opts: translate.Options{Federation: ir.FederationGraphQL, Scalars: map[string]string{
				p + "scalaroverrides.Custom": "Date",
			}},
		},
		{
			name:    "root_squash_union",
			outputs: []string{p + "squash.Content"},
			inputs:  []string{p + "squash.Content"},
		},
		{
			name:    "root_ignored",
			outputs: []string{p + "ignore.IgnoredMessage", p + "ignorefile.IgnoredByFile"},
			inputs:  []string{p + "ignore.InputIgnored"},
			wantErr: true,
		},
		{
			name:    "unsupported_interface",
			outputs: []string{p + "interface.Root"},
			inputs:  []string{p + "interface.Root"},
			wantErr: true,
		},
		{
			name:    "unsupported_map",
			outputs: []string{p + "map.Root"},
			inputs:  []string{p + "map.Root"},
			wantErr: true,
		},
		{
			name:    "unsupported_schema_options",
			outputs: []string{p + "schemarequests.Req"},
			inputs:  []string{p + "schemaresponses.Resp"},
			wantErr: true,
		},
		{
			name:    "schema_ignore_reqresp",
			outputs: []string{p + "schemaignorereqresp.Normal"},
			inputs:  []string{p + "schemaignorereqresp.Normal"},
		},
		{
			name:    "partial_input_ignored",
			outputs: []string{p + "partial.Root"},
			inputs:  []string{p + "partial.Root"},
		},
		{
			name:    "skip_resolver_error",
			outputs: []string{p + "skipresolver.OutputRoot"},
			wantErr: true,
		},
		{
			name:    "skip_resolver_non_object_output",
			outputs: []string{p + "skipresolver.NonErrorRoot"},
		},
		{
			name:   "skip_resolver_input_only_message",
			inputs: []string{p + "skipresolver.InputOnlyMessage"},
		},
		{
			name:    "skip_resolver_unreachable",
			outputs: []string{p + "skipresolver.PlainRoot"},
		},
		{
			name:    "skip_resolver_oneof_member",
			outputs: []string{p + "skipresolver.OneofMemberRoot"},
			wantErr: true,
		},
		{
			name:    "skip_resolver_squash_union_member",
			outputs: []string{p + "skipresolver.SquashUnionRoot"},
			wantErr: true,
		},
		{
			name:    "skip_resolver_reference",
			outputs: []string{p + "skipresolver.ReferenceRoot"},
			wantErr: true,
		},
		{
			name:    "skip_resolver_single_oneof_member",
			outputs: []string{p + "skipresolver.SingleOneofRoot"},
			wantErr: true,
		},
		{
			name:    "skip_resolver_entity_key_field",
			outputs: []string{p + "skipresolver.EntityKeyRoot"},
			wantErr: true,
		},
		{
			name:    "union_member_options",
			outputs: []string{p + "unionmemberoptions.UnionMemberRoot"},
		},
		{
			name:   "shareable_input_only",
			inputs: []string{p + "shareableoptions.InputOnlyShareable"},
		},
		{
			name:    "shareable_squash_union",
			outputs: []string{p + "shareableoptions.SquashShareableRoot"},
			wantErr: true,
		},
		{
			name:    "shareable_ignored",
			outputs: []string{p + "shareableoptions.ShareableRoot"},
			wantErr: true,
		},
		{
			name:    "shareable_scalar_mapped",
			outputs: []string{p + "shareableoptions.ScalarShareable"},
			opts: translate.Options{Federation: ir.FederationGraphQL, Scalars: map[string]string{
				p + "shareableoptions.ScalarShareable": "Money",
			}},
			wantErr: true,
		},
		{
			name:    "shareable_interface",
			outputs: []string{p + "shareableoptions.InterfaceShareable"},
			wantErr: true,
		},
		{
			name:    "scalar_ignored_fields",
			outputs: []string{p + "scalarignored.Root"},
			inputs:  []string{p + "scalarignored.Root"},
			opts: translate.Options{Federation: ir.FederationGraphQL, Scalars: map[string]string{
				p + "scalarignored.ScalarInputIgnored":  "Money",
				p + "scalarignored.ScalarObjectIgnored": "Money",
			}},
		},
		{
			name:    "enum_empty",
			outputs: []string{p + "enumempty.Root"},
			inputs:  []string{p + "enumempty.Root"},
			wantErr: true,
		},
		{
			name:    "multiple_errors",
			outputs: []string{p + "multipleerrors.Root"},
			wantErr: true,
		},
		{
			name:    "oneof_input",
			outputs: []string{p + "oneofinput.Nested"},
			inputs:  []string{p + "oneofinput.Nested", p + "oneofinput.Messages"},
		},
		{
			name:   "oneof_input_scalars",
			inputs: []string{p + "oneofinput.ScalarMembers"},
		},
		{
			name:    "oneof_input_member_non_null",
			inputs:  []string{p + "oneofinput.BadMemberOption"},
			wantErr: true,
		},
		{
			name:    "oneof_input_member_required",
			inputs:  []string{p + "oneofinput.BadMemberRequired"},
			wantErr: true,
		},
		{
			name:    "oneof_input_collision",
			inputs:  []string{p + "oneofinput.CollisionParent", p + "oneofinput.CollisionParentChoice"},
			wantErr: true,
		},
		{
			name:    "squash_input",
			outputs: []string{p + "oneofinput.SquashWrapper"},
			inputs:  []string{p + "oneofinput.SquashWrapper"},
		},
		{
			name:    "squash_input_no_members",
			inputs:  []string{p + "oneofinput.SquashNoMembersHolder"},
			wantErr: true,
		},
		{
			name:    "squash_input_invalid_only",
			inputs:  []string{p + "oneofinput.SquashInvalid"},
			wantErr: true,
		},
		{
			name:    "squash_input_and_output_error_once",
			outputs: []string{p + "oneofinput.SquashInvalid"},
			inputs:  []string{p + "oneofinput.SquashInvalid"},
			wantErr: true,
		},
		{
			name:    "squash_input_output_only_oneof",
			inputs:  []string{p + "oneofinput.SquashOutputOnly"},
			wantErr: true,
		},
		{
			name:    "squash_output_output_only_oneof",
			outputs: []string{p + "oneofinput.SquashOutputOnly"},
		},
		{
			name:    "squash_output_input_only_oneof",
			outputs: []string{p + "oneofinput.SquashInputOnly"},
			wantErr: true,
		},
		{
			name:   "squash_input_input_only_oneof",
			inputs: []string{p + "oneofinput.SquashInputOnly"},
		},
		{
			name:   "oneof_input_squash_member",
			inputs: []string{p + "oneofinput.SquashMemberOuter"},
		},
		{
			name:   "squash_input_self_reference",
			inputs: []string{p + "oneofinput.SquashSelf"},
		},
		{
			name:    "oneof_input_interface_only",
			inputs:  []string{p + "oneofinput.OneofInterfaceOnly"},
			wantErr: true,
		},
		{
			name:    "squash_input_interface_only",
			inputs:  []string{p + "oneofinput.SquashInterfaceOnly"},
			wantErr: true,
		},
		{
			name:    "inhabitable_squash_self",
			inputs:  []string{p + "inhabitable.SquashSelfOnly"},
			wantErr: true,
		},
		{
			name:    "inhabitable_required_oneof_self",
			inputs:  []string{p + "inhabitable.RequiredSelfOneof"},
			wantErr: true,
		},
		{
			name:    "inhabitable_required_cycle",
			inputs:  []string{p + "inhabitable.RequiredCycleA"},
			wantErr: true,
		},
		{
			name:   "inhabitable_three_message_cycle",
			inputs: []string{p + "inhabitable.ChainA"},
		},
		{
			name:    "self_reference_output_and_input",
			outputs: []string{p + "inhabitable.SelfObject"},
			inputs:  []string{p + "inhabitable.SelfObject"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outputs := data.messagesFor(t, tc.outputs)
			inputs := data.messagesFor(t, tc.inputs)
			opts := tc.opts
			if opts.Federation == "" {
				opts.Federation = ir.FederationGraphQL
			}
			subgraph, err := translate.Types(outputs, inputs, opts)
			dir := filepath.Join("testdata", "golden", tc.name)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Types() error = nil, want error")
				}
				if subgraph != nil {
					t.Fatalf("Types() subgraph = %v, want nil on error", subgraph)
				}
				compareGolden(t, filepath.Join(dir, "error.txt"), err.Error()+"\n")
				return
			}
			if err != nil {
				t.Fatalf("Types() error = %v", err)
			}
			irJSON, err := ir.Encode(subgraph)
			if err != nil {
				t.Fatalf("ir.Encode() error = %v", err)
			}
			compareGolden(t, filepath.Join(dir, "ir.json"), irJSON+"\n")
			schema := sdl.Print(subgraph)
			compareGolden(t, filepath.Join(dir, "schema.graphql"), schema)
			validateGoldenSDL(t, tc.name, schema)
			if _, err := ir.Decode(irJSON); err != nil {
				t.Fatalf("ir.Decode() error = %v", err)
			}
		})
	}
}

func validateGoldenSDL(t *testing.T, name, schema string) {
	t.Helper()
	if err := checkGoldenSDL(name, schema); err != nil {
		t.Fatalf("schema validation error = %v\n%s", err, schema)
	}
}

func checkGoldenSDL(name, schema string) error {
	doc, err := parser.ParseSchema(&ast.Source{Name: name + ".graphql", Input: schema})
	if err != nil {
		return err
	}
	hasQuery := false
	for _, def := range doc.Definitions {
		if def.Name == "Query" {
			hasQuery = true
		}
	}
	base := schemaValidationBase
	if strings.Contains(schema, "@link(") {
		base = apollo2SchemaValidationBase
	}
	if !hasQuery {
		base += "\ntype Query { _placeholder: Boolean }\n"
	}
	_, err = gqlparser.LoadSchema(
		&ast.Source{Name: "base.graphql", Input: base},
		&ast.Source{Name: name + ".graphql", Input: schema},
	)
	return err
}

func TestServiceGolden(t *testing.T) {
	data := compileTestdata(t)
	svcPkg := "translate.testdata.services."
	errPkg := "translate.testdata.serviceerrors."
	fedPkg := "translate.testdata.federation."
	fedErrPkg := "translate.testdata.federationerrors."
	cases := []struct {
		name    string
		service string
		opts    translate.Options
		wantErr bool
	}{
		{name: "service_query_args", service: svcPkg + "QueryService"},
		{name: "service_mutation_input", service: svcPkg + "MutationService"},
		{name: "service_empty", service: svcPkg + "EmptyService"},
		{name: "service_empty_messages", service: svcPkg + "EmptyMessageService"},
		{name: "service_ignore", service: svcPkg + "IgnoreService"},
		{name: "service_object_fields", service: svcPkg + "UserService"},
		{name: "service_reachable_parent", service: svcPkg + "ReachableService"},
		{name: "service_batch_single", service: svcPkg + "BatchService"},
		{name: "service_batch_group", service: svcPkg + "BatchGroupService"},
		{name: "service_batch_on_query", service: svcPkg + "BatchOnQueryService"},
		{name: "service_oneof_scalar", service: svcPkg + "OneofScalarService"},
		{name: "service_oneof_binding", service: svcPkg + "OneofBindingService"},
		{name: "service_oneof_input_args", service: "translate.testdata.oneofinputservices.OneofInputService"},
		{name: "service_oneof_input_cycles", service: "translate.testdata.oneofinputcycles.OneofInputCycleService"},
		{name: "service_squash_request_binding", service: "translate.testdata.oneofinputservices.SquashRequestBindingService"},
		{name: "inhabitable_outer_cycle", service: "translate.testdata.inhabitable.OuterCycleService", wantErr: true},
		{name: "service_err_lookup_oneof_required", service: "translate.testdata.oneofinputerrors.LookupOneofRequiredService", wantErr: true},
		{name: "service_err_lookup_squash", service: "translate.testdata.oneofinputerrors.LookupSquashService", wantErr: true},
		{name: "service_err_batch_squash", service: "translate.testdata.oneofinputerrors.BatchSquashService", wantErr: true},
		{name: "service_err_squash_outside_binding", service: "translate.testdata.oneofinputerrors.SquashOutsideBindingService", wantErr: true},
		{name: "service_err_squash_two_oneofs_binding", service: "translate.testdata.oneofinputerrors.SquashTwoOneofsBindingService", wantErr: true},
		{name: "service_mutual_fields", service: svcPkg + "MutualService"},
		{name: "service_id_binding", service: svcPkg + "IDBindingService"},
		{name: "service_err_no_query", service: svcPkg + "MutationOnlyService", wantErr: true},
		{name: "service_descriptions", service: svcPkg + "DescriptionService"},
		{name: "service_appendix", service: "reviews.v1.ReviewService"},
		{name: "federation_entity_basic", service: fedPkg + "ItemService"},
		{name: "federation_entity_root_only", service: fedPkg + "TagService"},
		{name: "federation_entity_query_resolver", service: fedPkg + "ArticleService"},
		{
			name:    "federation_shareable",
			service: fedPkg + "ShareableService",
			opts: translate.Options{Federation: ir.FederationGraphQL, Shareable: []string{
				fedPkg + "ShareableByArgument",
				fedPkg + "NotInService",
			}},
		},
		{
			name:    "federation_shareable_option_invalid",
			service: fedPkg + "SimpleFederationQueryService",
			opts: translate.Options{Federation: ir.FederationGraphQL, Shareable: []string{
				"",
				"bad-name",
				".Leading",
				"Trailing.",
				"a..b",
			}},
			wantErr: true,
		},
		{name: "federation_reference_local", service: fedPkg + "LocalCommentService"},
		{name: "federation_reference_other", service: fedPkg + "ExternalReviewService"},
		{name: "federation_reference_repeated", service: fedPkg + "TeamService"},
		{name: "federation_reference_non_null", service: fedPkg + "NoteService"},
		{name: "federation_other_parent_non_batch", service: fedPkg + "ParentReviewService"},
		{name: "federation_other_parent_batch_single", service: fedPkg + "BatchParentReviewService"},
		{name: "federation_other_parent_batch_group", service: fedPkg + "GroupParentReviewService"},
		{name: "federation_other_reference_and_fields", service: fedPkg + "BothReviewService"},
		{name: "federation_err_entity_key_composite", service: fedErrPkg + "EntityKeyCompositeService", wantErr: true},
		{name: "federation_err_entity_key_missing", service: fedErrPkg + "MissingKeyService", wantErr: true},
		{name: "federation_err_entity_key_repeated", service: fedErrPkg + "RepeatedKeyService", wantErr: true},
		{name: "federation_err_entity_key_type", service: fedErrPkg + "BoolKeyService", wantErr: true},
		{name: "federation_err_entity_key_unexposed", service: fedErrPkg + "EntityKeyUnexposedService", wantErr: true},
		{name: "federation_err_entity_key_oneof", service: fedErrPkg + "EntityKeyOneofService", wantErr: true},
		{name: "federation_err_entity_key_union", service: fedErrPkg + "EntityKeyUnionService", wantErr: true},
		{name: "federation_err_lookup_response_not_entity", service: fedErrPkg + "LookupGetResponseNotEntityService", wantErr: true},
		{name: "federation_err_lookup_batch_group", service: fedErrPkg + "LookupBatchGroupService", wantErr: true},
		{name: "federation_err_lookup_batch_no_key", service: fedErrPkg + "LookupBatchNoKeyService", wantErr: true},
		{name: "federation_err_lookup_batch_key_mismatch", service: fedErrPkg + "LookupBatchKeyMismatchService", wantErr: true},
		{name: "federation_err_lookup_batch_required_field", service: fedErrPkg + "LookupBatchRequiredFieldService", wantErr: true},
		{name: "federation_err_lookup_streaming", service: fedErrPkg + "LookupStreamingService", wantErr: true},
		{name: "federation_err_entity_no_lookup", service: fedErrPkg + "OrphanEntityService", wantErr: true},
		{name: "federation_err_entity_duplicate_lookup", service: fedErrPkg + "LookupDuplicateService", wantErr: true},
		{name: "federation_err_reference_missing_fields", service: fedErrPkg + "MissingReferenceFieldsService", wantErr: true},
		{name: "federation_err_reference_invalid_names", service: fedErrPkg + "InvalidReferenceNamesService", wantErr: true},
		{name: "federation_err_reference_type", service: fedErrPkg + "WrongReferenceTypeService", wantErr: true},
		{name: "federation_err_reference_oneof", service: fedErrPkg + "OneofReferenceService", wantErr: true},
		{name: "federation_err_reference_own_key", service: fedErrPkg + "OwnKeyReferenceService", wantErr: true},
		{name: "federation_err_reference_non_entity", service: fedErrPkg + "ReferenceNonEntityService", wantErr: true},
		{name: "federation_err_reference_key_mismatch", service: fedErrPkg + "ReferenceKeyMismatchService", wantErr: true},
		{name: "federation_err_reference_kind_mismatch", service: fedErrPkg + "ReferenceKindMismatchService", wantErr: true},
		{name: "federation_err_reference_unresolved", service: fedErrPkg + "ReferenceUnresolvedService", wantErr: true},
		{name: "federation_err_other_parent_no_bindings", service: fedErrPkg + "NoBindingParentService", wantErr: true},
		{name: "federation_err_other_parent_composite_bindings", service: fedErrPkg + "CompositeBindingsService", wantErr: true},
		{name: "federation_err_other_key_name_conflict", service: fedErrPkg + "ConflictKeyNameService", wantErr: true},
		{name: "federation_err_other_key_type_conflict", service: fedErrPkg + "ConflictKeyTypeService", wantErr: true},
		{name: "federation_err_reference_collisions", service: fedErrPkg + "CollisionReferenceService", wantErr: true},
		{name: "federation_err_other_duplicate_field", service: fedErrPkg + "DuplicateOtherFieldService", wantErr: true},
		{name: "federation_err_other_parent_invalid_name", service: fedErrPkg + "InvalidOtherParentNameService", wantErr: true},
		{name: "federation_err_reference_duplicate_name", service: fedErrPkg + "DuplicateReferenceNameService", wantErr: true},
		{name: "federation_input_only_entity_key", service: fedPkg + "InputOnlyKeyEntityService"},
		{name: "lookup_get_whole_response", service: "translate.testdata.lookuprules.WidgetGetService"},
		{name: "lookup_internal_deprecated", service: "translate.testdata.lookuprules.ArchivedItemService"},
		{name: "lookup_batch_options", service: "translate.testdata.lookuprules.EntryService"},
		{name: "lookup_auto_order", service: "translate.testdata.lookuprules.MultiParentService"},
		{name: "lookup_err_parent_not_query", service: "translate.testdata.lookuperrors.LookupParentNotQueryService", wantErr: true},
		{name: "lookup_err_no_args", service: "translate.testdata.lookuperrors.LookupNoArgsService", wantErr: true},
		{name: "lookup_err_wrong_name", service: "translate.testdata.lookuperrors.LookupWrongNameService", wantErr: true},
		{name: "lookup_err_wrong_type", service: "translate.testdata.lookuperrors.LookupWrongTypeService", wantErr: true},
		{name: "lookup_err_nullable_arg", service: "translate.testdata.lookuperrors.LookupNullableArgService", wantErr: true},
		{name: "lookup_err_list_response", service: "translate.testdata.lookuperrors.LookupListResponseService", wantErr: true},
		{name: "lookup_err_scalar_response", service: "translate.testdata.lookuperrors.LookupScalarResponseService", wantErr: true},
		{name: "lookup_err_empty_response", service: "translate.testdata.lookuperrors.LookupEmptyResponseService", wantErr: true},
		{name: "lookup_err_internal_without_lookup", service: "translate.testdata.lookuperrors.LookupInternalWithoutLookupService", wantErr: true},
		{name: "lookup_err_batch_response_field", service: "translate.testdata.lookuperrors.LookupBatchResponseFieldService", wantErr: true},
		{name: "lookup_err_auto_conflict", service: "translate.testdata.lookuperrors.LookupAutoConflictService", wantErr: true},
		{name: "lookup_err_deprecated_arg", service: "translate.testdata.lookuperrors.LookupDeprecatedArgService", wantErr: true},
		{name: "lookup_err_internal_mutation", service: "translate.testdata.lookuperrors.LookupInternalMutationService", wantErr: true},
		{name: "lookup_err_mutation_parent_lookup", service: "translate.testdata.lookuperrors.LookupMutationParentService", wantErr: true},
		{name: "lookup_err_internal_local_object", service: "translate.testdata.lookuperrors.LookupInternalLocalObjectService", wantErr: true},
		{name: "lookup_err_local_object_parent_lookup", service: "translate.testdata.lookuperrors.LookupLocalObjectParentService", wantErr: true},
		{name: "lookup_err_internal_other_parent", service: "translate.testdata.lookuperrors.LookupInternalOtherParentService", wantErr: true},
		{name: "lookup_err_other_parent_lookup", service: "translate.testdata.lookuperrors.LookupOtherParentService", wantErr: true},
		{name: "lookup_err_auto_collision", service: "translate.testdata.lookuperrors.LookupAutoCollisionService", wantErr: true},
		{name: "lookup_err_missing_response_field", service: "translate.testdata.lookuperrors.LookupMissingResponseFieldService", wantErr: true},
		{name: "federation_err_entity_ignored", service: fedErrPkg + "IgnoredEntityService", wantErr: true},
		{name: "federation_err_response_field_reference", service: fedErrPkg + "ResponseFieldReferenceService", wantErr: true},
		{name: "federation_err_other_key_field_type", service: fedErrPkg + "OtherKeyFieldTypeService", wantErr: true},
		{name: "federation_err_reference_invalid_target_key", service: fedErrPkg + "ReferenceInvalidTargetKeyService", wantErr: true},
		{name: "federation_err_reference_invalid_lookup", service: fedErrPkg + "ReferenceInvalidLookupService", wantErr: true},
		{name: "federation_err_other_key_reference_batch_conflict", service: fedErrPkg + "MixedKeyService", wantErr: true},
		{name: "federation_err_entity_oneof_member", service: fedErrPkg + "OneofEntityMemberService", wantErr: true},
		{name: "federation_err_entity_batch_result", service: fedErrPkg + "BatchResultEntityService", wantErr: true},
		{name: "service_err_streaming", service: errPkg + "StreamingService", wantErr: true},
		{name: "service_err_parent_empty", service: errPkg + "ParentEmptyService", wantErr: true},
		{name: "service_err_bindings_on_roots", service: errPkg + "BindingsOnRootsService", wantErr: true},
		{name: "service_err_invalid_names", service: errPkg + "InvalidNamesService", wantErr: true},
		{name: "service_err_duplicate_query", service: errPkg + "DuplicateQueryService", wantErr: true},
		{name: "service_err_duplicate_mutation", service: errPkg + "DuplicateMutationService", wantErr: true},
		{name: "service_err_duplicate_object_message", service: errPkg + "DuplicateObjectMessageService", wantErr: true},
		{name: "service_err_duplicate_object_rpc", service: errPkg + "DuplicateObjectRPCService", wantErr: true},
		{name: "service_err_parent_kinds", service: errPkg + "ParentKindsService", wantErr: true},
		{name: "service_err_bindings", service: errPkg + "BindingErrorsService", wantErr: true},
		{name: "service_err_response_field", service: errPkg + "ResponseFieldErrorsService", wantErr: true},
		{name: "service_err_batch", service: errPkg + "BatchErrorsService", wantErr: true},
		{name: "service_ignored_input", service: errPkg + "IgnoredInputService"},
		{name: "service_err_response_kind", service: errPkg + "ResponseKindErrorsService", wantErr: true},
		{name: "service_err_oneof_binding_duplicate", service: errPkg + "DuplicateOneofBindingService", wantErr: true},
		{name: "service_err_overlap", service: errPkg + "OverlapService", wantErr: true},
		{name: "skip_resolver_response_field", service: "translate.testdata.skipresolver.ResponseFieldSkipService", wantErr: true},
		{name: "skip_resolver_batch_entity_field", service: "translate.testdata.skipresolver.BatchEntitySkipService", wantErr: true},
		{name: "skip_resolver_bound_field", service: "translate.testdata.skipresolver.BoundFieldSkipService", wantErr: true},
		{name: "unsupported_interface_request", service: "translate.testdata.interface.InterfaceRequestService", wantErr: true},
		{name: "unsupported_interface_response", service: "translate.testdata.interface.InterfaceResponseService", wantErr: true},
		{name: "unsupported_schema_requests_message", service: "translate.testdata.schemarequests.RequestService", wantErr: true},
		{name: "unsupported_schema_responses_message", service: "translate.testdata.schemaresponses.ResponseService", wantErr: true},
		{name: "ignored_object_query_request", service: "translate.testdata.ignoredrequests.ObjectIgnoredQueryService", wantErr: true},
		{name: "ignored_object_mutation_request", service: "translate.testdata.ignoredrequests.ObjectIgnoredMutationService", wantErr: true},
		{name: "ignored_object_parent_field_request", service: "translate.testdata.ignoredrequests.ObjectIgnoredParentFieldService", wantErr: true},
		{name: "ignored_schema_request", service: "translate.testdata.ignorefile.IgnoredFileService", wantErr: true},
		{name: "ignored_input_query_request", service: "translate.testdata.ignoredrequests.InputIgnoredQueryService", wantErr: true},
		{name: "ignored_response_field", service: "translate.testdata.ignoredrequests.IgnoredResponseFieldService", wantErr: true},
		{name: "ignored_response_whole", service: "translate.testdata.ignoredrequests.IgnoredResponseWholeService", wantErr: true},
		{name: "batch_key_ignored", service: "translate.testdata.batchfields.BatchKeyIgnoredService"},
		{name: "batch_key_output_only", service: "translate.testdata.batchfields.BatchKeyOutputOnlyService"},
		{name: "batch_key_ignored_object", service: "translate.testdata.batchfields.BatchKeyIgnoredObjectService"},
		{name: "batch_entity_ignored", service: "translate.testdata.batchfields.BatchEntityIgnoredService", wantErr: true},
		{name: "batch_entity_input_only", service: "translate.testdata.batchfields.BatchEntityInputOnlyService", wantErr: true},
		{name: "service_schema_ignore_reqresp", service: "translate.testdata.schemaignorereqresp.NormalService"},
		{name: "skip_resolver_named_duplicate", service: "translate.testdata.skipresolver.DuplicateSkipResolverService", wantErr: true},
		{name: "binding_ignored_fields", service: "translate.testdata.ignoredfielderrors.BindingIgnoredService"},
		{name: "batch_key_unsupported_enum", service: "translate.testdata.ignoredfielderrors.BatchKeyUnsupportedEnumService", wantErr: true},
		{name: "batch_key_unsupported_message", service: "translate.testdata.ignoredfielderrors.BatchKeyUnsupportedMessageService", wantErr: true},
		{name: "response_field_ignored_type", service: "translate.testdata.ignoredfielderrors.ResponseFieldIgnoredService", wantErr: true},
		{name: "batch_entity_ignored_type", service: "translate.testdata.ignoredfielderrors.BatchEntityIgnoredTypeService", wantErr: true},
		{name: "object_batch_entity_ignored", service: "translate.testdata.ignoredfielderrors.ObjectBatchEntityIgnoredService", wantErr: true},
		{name: "lookup_ignored_request", service: "translate.testdata.ignoredfielderrors.LookupIgnoredRequestService", wantErr: true},
		{name: "lookup_ignored_response", service: "translate.testdata.ignoredfielderrors.LookupIgnoredResponseService", wantErr: true},
		{name: "lookup_ignored_field", service: "translate.testdata.ignoredfielderrors.LookupIgnoredFieldService", wantErr: true},
		{name: "runtime_reserved_positions_graphql", service: "translate.testdata.reservedpositions.PositionsService", opts: translate.Options{Federation: ir.FederationGraphQL}, wantErr: true},
		{name: "runtime_reserved_positions_apollo2", service: "translate.testdata.reservedpositions.PositionsService", opts: translate.Options{Federation: ir.FederationApollo2}, wantErr: true},
		{name: "runtime_reserved_prefix_graphql", service: "translate.testdata.reservedprefix.PrefixService", opts: translate.Options{Federation: ir.FederationGraphQL}, wantErr: true},
		{name: "runtime_reserved_prefix_apollo2", service: "translate.testdata.reservedprefix.PrefixService", opts: translate.Options{Federation: ir.FederationApollo2}, wantErr: true},
		{name: "input_only_reserved_base_graphql", service: "translate.testdata.inputreservedbase.InputNamesService", opts: translate.Options{Federation: ir.FederationGraphQL}},
		{name: "input_only_reserved_base_apollo2", service: "translate.testdata.inputreservedbase.InputNamesService", opts: translate.Options{Federation: ir.FederationApollo2}},
		{name: "output_reserved_base_graphql", service: "translate.testdata.inputreservedbase.OutputReservedService", opts: translate.Options{Federation: ir.FederationGraphQL}, wantErr: true},
		{name: "output_reserved_base_apollo2", service: "translate.testdata.inputreservedbase.OutputReservedService", opts: translate.Options{Federation: ir.FederationApollo2}, wantErr: true},
		{name: "runtime_reserved_field_names_graphql", service: "translate.testdata.reservedfields.FieldsService", opts: translate.Options{Federation: ir.FederationGraphQL}},
		{name: "runtime_reserved_field_names_apollo2", service: "translate.testdata.reservedfields.FieldsService", opts: translate.Options{Federation: ir.FederationApollo2}},
		{name: "field_set_type_graphql", service: "translate.testdata.fieldsettype.FieldSetService", opts: translate.Options{Federation: ir.FederationGraphQL}},
		{name: "field_set_type_apollo2", service: "translate.testdata.fieldsettype.FieldSetService", opts: translate.Options{Federation: ir.FederationApollo2}},
		{name: "runtime_reserved_names_graphql", service: "translate.testdata.runtimereserved.ReservedService", opts: translate.Options{Federation: ir.FederationGraphQL}, wantErr: true},
		{name: "runtime_reserved_names_apollo2", service: "translate.testdata.runtimereserved.ReservedService", opts: translate.Options{Federation: ir.FederationApollo2}, wantErr: true},
		{name: "apollo2_query_service", service: svcPkg + "QueryService", opts: translate.Options{Federation: ir.FederationApollo2}},
		{name: "apollo2_lookup_get", service: "translate.testdata.lookuprules.WidgetGetService", opts: translate.Options{Federation: ir.FederationApollo2}},
		{name: "apollo2_lookup_batch", service: "translate.testdata.lookuprules.EntryService", opts: translate.Options{Federation: ir.FederationApollo2}},
		{name: "apollo2_lookup_internal", service: "translate.testdata.lookuprules.ArchivedItemService", opts: translate.Options{Federation: ir.FederationApollo2}},
		{name: "apollo2_reference_other", service: fedPkg + "ExternalReviewService", opts: translate.Options{Federation: ir.FederationApollo2}},
		{name: "apollo2_other_parent", service: fedPkg + "ParentReviewService", opts: translate.Options{Federation: ir.FederationApollo2}},
		{name: "apollo2_shareable", service: fedPkg + "ShareableService", opts: translate.Options{Federation: ir.FederationApollo2, Shareable: []string{
			fedPkg + "ShareableByArgument",
			fedPkg + "NotInService",
		}}},
		{name: "service_scalar_ignored_fields", service: "translate.testdata.scalarignored.ScalarIgnoredService", opts: translate.Options{Federation: ir.FederationGraphQL, Scalars: map[string]string{
			"translate.testdata.scalarignored.ScalarInputIgnored":  "Money",
			"translate.testdata.scalarignored.ScalarObjectIgnored": "Money",
		}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := tc.opts
			if opts.Federation == "" {
				opts.Federation = ir.FederationGraphQL
			}
			subgraph, err := translate.Service(data.service(t, tc.service), opts)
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
			compareGolden(t, filepath.Join(dir, "ir.json"), irJSON+"\n")
			schema := sdl.Print(subgraph)
			compareGolden(t, filepath.Join(dir, "schema.graphql"), schema)
			validateGoldenSDL(t, tc.name, schema)
			if _, err := ir.Decode(irJSON); err != nil {
				t.Fatalf("ir.Decode() error = %v", err)
			}
		})
	}
}

func TestServiceWithoutGraphQLOptionsIsSkipped(t *testing.T) {
	data := compileTestdata(t)
	subgraph, err := translate.Service(data.service(t, "translate.testdata.lookuprules.NoGraphQLOptionsService"), translate.Options{Federation: ir.FederationGraphQL})
	if err != nil {
		t.Fatalf("Service() error = %v, want nil", err)
	}
	if len(subgraph.Query) != 0 || len(subgraph.Mutation) != 0 || len(subgraph.Objects) != 0 || len(subgraph.Inputs) != 0 {
		t.Fatalf("Service() emitted content for a service without GraphQL options: %+v", subgraph)
	}
}

func TestIgnoreRequestsResponsesDoesNotChangeOutput(t *testing.T) {
	data := compileTestdata(t)
	withOption, err := translate.Service(data.service(t, "translate.testdata.schemaignorereqresp.NormalService"), translate.Options{Federation: ir.FederationGraphQL})
	if err != nil {
		t.Fatalf("Service(ignore_requests/responses) error = %v", err)
	}
	withoutOption, err := translate.Service(data.service(t, "translate.testdata.schemakeepreqresp.NormalService"), translate.Options{Federation: ir.FederationGraphQL})
	if err != nil {
		t.Fatalf("Service(no ignore_requests/responses) error = %v", err)
	}
	if got, want := sdl.Print(withOption), sdl.Print(withoutOption); got != want {
		t.Fatalf("SDL with ignore_requests/responses differs:\ngot:\n%s\nwant:\n%s", got, want)
	}
	gotIR, err := ir.Encode(withOption)
	if err != nil {
		t.Fatalf("ir.Encode(with option) error = %v", err)
	}
	wantIR, err := ir.Encode(withoutOption)
	if err != nil {
		t.Fatalf("ir.Encode(without option) error = %v", err)
	}
	gotNorm := strings.ReplaceAll(string(gotIR), "translate.testdata.schemaignorereqresp", "translate.testdata.normalized")
	wantNorm := strings.ReplaceAll(string(wantIR), "translate.testdata.schemakeepreqresp", "translate.testdata.normalized")
	if gotNorm != wantNorm {
		t.Fatalf("IR with ignore_requests/responses differs:\ngot:\n%s\nwant:\n%s", gotNorm, wantNorm)
	}
}

func TestServiceAppendixMatchesDesignSchema(t *testing.T) {
	data := compileTestdata(t)
	subgraph, err := translate.Service(data.service(t, "reviews.v1.ReviewService"), translate.Options{Federation: ir.FederationGraphQL})
	if err != nil {
		t.Fatalf("Service() error = %v", err)
	}
	got := sdl.Print(subgraph)
	wantBytes, err := os.ReadFile(filepath.Join("..", "sdl", "testdata", "appendix_a_design.graphql"))
	if err != nil {
		t.Fatalf("read design appendix schema: %v", err)
	}
	if gotNorm, wantNorm := normalizeAppendixSDL(got), normalizeAppendixSDL(string(wantBytes)); gotNorm != wantNorm {
		t.Fatalf("appendix schema mismatch:\ngot:\n%s\nwant:\n%s", gotNorm, wantNorm)
	}
}

func normalizeAppendixSDL(schema string) string {
	var lines []string
	for _, line := range strings.Split(schema, "\n") {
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

func TestSchemaValidationCatchesInvalidSDL(t *testing.T) {
	cases := []struct {
		name   string
		schema string
	}{
		{
			name:   "undefined_type",
			schema: "type Thing { missing: Missing }",
		},
		{
			name:   "duplicate_field",
			schema: "type Thing { a: String a: Int }",
		},
		{
			name:   "duplicate_union_member",
			schema: "type A { id: ID }\nunion U = A | A",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkGoldenSDL(tc.name, tc.schema); err == nil {
				t.Fatalf("checkGoldenSDL() error = nil for invalid schema:\n%s", tc.schema)
			}
		})
	}
}

func TestGoldenSchemasValidate(t *testing.T) {
	dirs, err := os.ReadDir(filepath.Join("testdata", "golden"))
	if err != nil {
		t.Fatalf("read golden dir: %v", err)
	}
	count := 0
	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}
		path := filepath.Join("testdata", "golden", dir.Name(), "schema.graphql")
		data, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			t.Fatalf("read golden schema %s: %v", path, err)
		}
		count++
		t.Run(dir.Name(), func(t *testing.T) {
			validateGoldenSDL(t, dir.Name(), string(data))
		})
	}
	if count == 0 {
		t.Fatal("no golden schemas found")
	}
}

func compareGolden(t *testing.T, path, got string) {
	t.Helper()
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir golden dir: %v", err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden %s: %v", path, err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v", path, err)
	}
	if got != string(want) {
		t.Errorf("golden %s mismatch:\ngot:\n%s\nwant:\n%s", path, got, want)
	}
}

func TestTranslatorAPI(t *testing.T) {
	data := compileTestdata(t)
	const p = "translate.testdata."

	tr := translate.New(translate.Options{Federation: ir.FederationGraphQL})
	fields := data.message(t, p+"fieldnames.Fields")
	ref, ok := tr.AddOutputMessage(fields)
	if !ok || ref.Name != "Fields" || ref.Kind != ir.KindObject {
		t.Fatalf("AddOutputMessage() = %+v, %v; want Fields object", ref, ok)
	}
	inputRef, ok := tr.AddInputMessage(fields)
	if !ok || inputRef.Name != "FieldsInput" || inputRef.Kind != ir.KindInput {
		t.Fatalf("AddInputMessage() = %+v, %v; want FieldsInput input", inputRef, ok)
	}
	field := fields.Fields().ByName("plain_name")
	outField, ok := tr.AddOutputField(field)
	if !ok || outField.Name != "plainName" || outField.Type.Name != "String" {
		t.Fatalf("AddOutputField() = %+v, %v; want plainName String", outField, ok)
	}
	inField, ok := tr.AddInputField(field)
	if !ok || inField.Name != "plainName" || inField.Type.Name != "String" {
		t.Fatalf("AddInputField() = %+v, %v; want plainName String", inField, ok)
	}
	ignoredField := data.message(t, p+"ignore.Root").Fields().ByName("ignored_field")
	if _, ok := translate.New(translate.Options{Federation: ir.FederationGraphQL}).AddOutputField(ignoredField); ok {
		t.Fatal("AddOutputField() produced ignored field")
	}
	sub, err := tr.Build()
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}
	if len(sub.Objects) == 0 || sub.Objects[0].Name != "Choice" {
		t.Fatalf("Build() objects = %v", sub.Objects)
	}

	scalarRef, ok := translate.New(translate.Options{Federation: ir.FederationGraphQL}).AddOutputMessage(data.message(t, "google.protobuf.Timestamp"))
	if !ok || scalarRef.Name != "DateTime" || scalarRef.Kind != ir.KindScalar {
		t.Fatalf("scalar root = %+v, %v; want DateTime scalar", scalarRef, ok)
	}
	squashRef, ok := translate.New(translate.Options{Federation: ir.FederationGraphQL}).AddOutputMessage(data.message(t, p+"squash.Content"))
	if !ok || squashRef.Name != "Content" || squashRef.Kind != ir.KindUnion {
		t.Fatalf("squash root = %+v, %v; want Content union", squashRef, ok)
	}
}

func TestTypesErrorsAreDeterministic(t *testing.T) {
	data := compileTestdata(t)
	root := data.message(t, "translate.testdata.multipleerrors.Root")
	var first string
	for i := 0; i < 5; i++ {
		_, err := translate.Types([]protoreflect.MessageDescriptor{root}, nil, translate.Options{Federation: ir.FederationGraphQL})
		if err == nil {
			t.Fatal("Types() error = nil, want error")
		}
		if i == 0 {
			first = err.Error()
			continue
		}
		if err.Error() != first {
			t.Fatalf("error changed between runs:\n%s\nvs\n%s", first, err.Error())
		}
	}
	wantOrder := []string{
		"translate.testdata.multipleerrors.BadEnum:",
		"translate.testdata.multipleerrors.BadInterface:",
		"translate.testdata.multipleerrors.BadMap.labels:",
		"translate.testdata.multipleerrors.BadOneof.choice:",
		"translate.testdata.multipleerrors.BadOneof.count:",
	}
	lines := strings.Split(first, "\n")
	if len(lines) != len(wantOrder) {
		t.Fatalf("got %d errors, want %d:\n%s", len(lines), len(wantOrder), first)
	}
	for i, prefix := range wantOrder {
		if !strings.HasPrefix(lines[i], prefix) {
			t.Errorf("error line %d = %q, want prefix %q", i, lines[i], prefix)
		}
	}
}

func TestServiceErrorsAreDeterministic(t *testing.T) {
	data := compileTestdata(t)
	cases := []struct {
		service string
		lines   int
	}{
		{service: "translate.testdata.serviceerrors.BatchErrorsService"},
		{service: "translate.testdata.federationerrors.DeterminismService", lines: 3},
	}
	for _, tc := range cases {
		t.Run(tc.service, func(t *testing.T) {
			svc := data.service(t, tc.service)
			var first string
			for i := 0; i < 5; i++ {
				_, err := translate.Service(svc, translate.Options{Federation: ir.FederationGraphQL})
				if err == nil {
					t.Fatal("Service() error = nil, want error")
				}
				if i == 0 {
					first = err.Error()
					continue
				}
				if err.Error() != first {
					t.Fatalf("error changed between runs:\n%s\nvs\n%s", first, err.Error())
				}
			}
			if tc.lines > 0 {
				lines := strings.Split(first, "\n")
				if len(lines) != tc.lines {
					t.Fatalf("got %d error lines, want %d:\n%s", len(lines), tc.lines, first)
				}
			}
		})
	}
}

func TestErrorsJoined(t *testing.T) {
	data := compileTestdata(t)
	root := data.message(t, "translate.testdata.multipleerrors.Root")
	_, err := translate.Types([]protoreflect.MessageDescriptor{root}, nil, translate.Options{Federation: ir.FederationGraphQL})
	if err == nil {
		t.Fatal("Types() error = nil, want error")
	}
	var unwrap interface{ Unwrap() []error }
	if !errors.As(err, &unwrap) {
		t.Fatalf("error does not wrap multiple errors: %T", err)
	}
	if got := len(unwrap.Unwrap()); got != 5 {
		t.Fatalf("joined error count = %d, want 5: %v", got, err)
	}
}

func TestOneofInputDeclarationOrderIndependent(t *testing.T) {
	const source = `syntax = "proto3";

package translate.testdata.order;

import "graphql/schema.proto";

message Filter {
  string name = 1;
  oneof cond {
    Filter not = 2;
    string text = 3;
  }
}

message Result {
  string body = 1;
}

service OrderService {
  rpc QueryFilter(Filter) returns (Result) {
    option (graphql.rpc) = { resolvers: [{ parent: "Query", field: "queryFilter" }] };
  }

  rpc CreateFilter(Filter) returns (Result) {
    option (graphql.rpc) = { resolvers: [{ parent: "Mutation", field: "createFilter" }] };
  }
}
`
	const swapped = `syntax = "proto3";

package translate.testdata.order;

import "graphql/schema.proto";

message Filter {
  string name = 1;
  oneof cond {
    Filter not = 2;
    string text = 3;
  }
}

message Result {
  string body = 1;
}

service OrderService {
  rpc CreateFilter(Filter) returns (Result) {
    option (graphql.rpc) = { resolvers: [{ parent: "Mutation", field: "createFilter" }] };
  }

  rpc QueryFilter(Filter) returns (Result) {
    option (graphql.rpc) = { resolvers: [{ parent: "Query", field: "queryFilter" }] };
  }
}
`
	compile := func(src string) protoreflect.ServiceDescriptor {
		t.Helper()
		dir := t.TempDir()
		const path = "order.proto"
		if err := os.WriteFile(filepath.Join(dir, path), []byte(src), 0o600); err != nil {
			t.Fatalf("write proto: %v", err)
		}
		compiler := protocompile.Compiler{
			Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{
				ImportPaths: []string{dir, "../../../proto"},
			}),
			SourceInfoMode: protocompile.SourceInfoStandard,
		}
		files, err := compiler.Compile(context.Background(), path)
		if err != nil {
			t.Fatalf("compile proto: %v", err)
		}
		svc := files[0].Services().ByName("OrderService")
		if svc == nil {
			t.Fatal("OrderService not found")
		}
		return svc
	}
	translateAndEncode := func(svc protoreflect.ServiceDescriptor) (string, string) {
		t.Helper()
		doc, err := translate.Service(svc, translate.Options{Federation: ir.FederationGraphQL})
		if err != nil {
			t.Fatalf("Service() error = %v", err)
		}
		encoded, err := ir.Encode(doc)
		if err != nil {
			t.Fatalf("Encode() error = %v", err)
		}
		return sdl.Print(doc), encoded
	}
	firstSDL, firstIR := translateAndEncode(compile(source))
	secondSDL, secondIR := translateAndEncode(compile(swapped))
	if firstSDL != secondSDL {
		t.Fatalf("SDL depends on RPC declaration order:\nfirst:\n%s\nsecond:\n%s", firstSDL, secondSDL)
	}
	if firstIR != secondIR {
		t.Fatalf("IR depends on RPC declaration order:\nfirst:\n%s\nsecond:\n%s", firstIR, secondIR)
	}
}

func TestSquashRequestDeclarationOrderIndependent(t *testing.T) {
	const source = `syntax = "proto3";

package translate.testdata.squashorder;

import "graphql/schema.proto";

message SquashFilter {
  option (graphql.object_type).squash_union = true;
  oneof cond {
    SquashFilter not = 1;
    string text = 2;
  }
}

message Result {
  string body = 1;
}

service OrderService {
  rpc QuerySquash(SquashFilter) returns (Result) {
    option (graphql.rpc) = { resolvers: [{ parent: "Query", field: "querySquash" }] };
  }

  rpc CreateSquash(SquashFilter) returns (Result) {
    option (graphql.rpc) = { resolvers: [{ parent: "Mutation", field: "createSquash" }] };
  }
}
`
	const swapped = `syntax = "proto3";

package translate.testdata.squashorder;

import "graphql/schema.proto";

message SquashFilter {
  option (graphql.object_type).squash_union = true;
  oneof cond {
    SquashFilter not = 1;
    string text = 2;
  }
}

message Result {
  string body = 1;
}

service OrderService {
  rpc CreateSquash(SquashFilter) returns (Result) {
    option (graphql.rpc) = { resolvers: [{ parent: "Mutation", field: "createSquash" }] };
  }

  rpc QuerySquash(SquashFilter) returns (Result) {
    option (graphql.rpc) = { resolvers: [{ parent: "Query", field: "querySquash" }] };
  }
}
`
	translateAndEncode := func(src string) (string, string) {
		t.Helper()
		dir := t.TempDir()
		const path = "squash_order.proto"
		if err := os.WriteFile(filepath.Join(dir, path), []byte(src), 0o600); err != nil {
			t.Fatalf("write proto: %v", err)
		}
		compiler := protocompile.Compiler{
			Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{
				ImportPaths: []string{dir, "../../../proto"},
			}),
			SourceInfoMode: protocompile.SourceInfoStandard,
		}
		files, err := compiler.Compile(context.Background(), path)
		if err != nil {
			t.Fatalf("compile proto: %v", err)
		}
		svc := files[0].Services().ByName("OrderService")
		if svc == nil {
			t.Fatal("OrderService not found")
		}
		doc, err := translate.Service(svc, translate.Options{Federation: ir.FederationGraphQL})
		if err != nil {
			t.Fatalf("Service() error = %v", err)
		}
		encoded, err := ir.Encode(doc)
		if err != nil {
			t.Fatalf("Encode() error = %v", err)
		}
		return sdl.Print(doc), encoded
	}
	firstSDL, firstIR := translateAndEncode(source)
	secondSDL, secondIR := translateAndEncode(swapped)
	if firstSDL != secondSDL {
		t.Fatalf("SDL depends on RPC declaration order:\nfirst:\n%s\nsecond:\n%s", firstSDL, secondSDL)
	}
	if firstIR != secondIR {
		t.Fatalf("IR depends on RPC declaration order:\nfirst:\n%s\nsecond:\n%s", firstIR, secondIR)
	}
}
