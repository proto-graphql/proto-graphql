package graphqlconnect_test

import (
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1/federationv1connect"
)

const federationGeneratedIRPath = "../internal/testproto/gen/federation/v1/federationv1graphqlconnect/federation.graphqlconnect.go"

func validFederationServer(t *testing.T) *connect.Server {
	t.Helper()
	server := connect.NewServer()
	federationv1connect.RegisterFederationServiceHandler(server, newTestFederationService())
	return server
}

func mountFederationIR(t *testing.T, doc *ir.Subgraph, opts ...graphqlconnect.Option) error {
	t.Helper()
	if opts == nil {
		opts = defaultOptions()
	}
	_, err := graphqlconnect.NewHandler(validFederationServer(t), subgraphFromIR(t, doc), opts...)
	return err
}

func requireMountErrorContains(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected mount error")
	}
	msg := err.Error()
	for _, part := range parts {
		if !strings.Contains(msg, part) {
			t.Fatalf("mount error %q missing %q", msg, part)
		}
	}
}

func TestMountFederationProcedureChecks(t *testing.T) {
	t.Run("lookup procedure", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findFieldIn(doc, "query", "product").Source.RPC.Procedure = "/federation.v1.FederationService/MissingProducts"
		requireMountErrorContains(t, mountFederationIR(t, doc), "not registered", "MissingProducts")
	})
	t.Run("batch field procedure", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "User"), "reviews").Source.RPC.Procedure = "/federation.v1.FederationService/MissingUserReviews"
		requireMountErrorContains(t, mountFederationIR(t, doc), "not registered", "MissingUserReviews")
	})
	t.Run("non-batch field procedure", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "Review"), "relatedReviews").Source.RPC.Procedure = "/federation.v1.FederationService/MissingRelated"
		requireMountErrorContains(t, mountFederationIR(t, doc), "not registered", "MissingRelated")
	})
}

func TestMountHandBuiltLookupIR(t *testing.T) {
	t.Run("Get lookup", func(t *testing.T) {
		doc := &ir.Subgraph{
			Version: ir.Version,
			Query: []*ir.Field{{
				Name:   "review",
				Type:   ir.TypeRef{Name: "Review", Kind: ir.KindObject, Nullable: true},
				Args:   []*ir.Argument{{Name: "id", Type: ir.TypeRef{Name: "ID", Kind: ir.KindScalar}, RequestField: 1}},
				Lookup: true,
				Source: ir.FieldSource{RPC: &ir.RPCSource{
					Procedure:     "/federation.v1.FederationService/GetReview",
					ResponseField: 1,
				}},
			}},
			Objects: []*ir.Object{{
				Name:    "Review",
				Message: "federation.v1.Review",
				Key:     []string{"id"},
				Lookup:  "review",
				Fields: []*ir.Field{{
					Name:   "id",
					Type:   ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
					Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}},
				}},
			}},
		}
		if err := mountFederationIR(t, doc); err != nil {
			t.Fatalf("mount hand-built Get lookup IR: %v", err)
		}
	})

	t.Run("BatchGet lookup", func(t *testing.T) {
		doc := &ir.Subgraph{
			Version: ir.Version,
			Query: []*ir.Field{{
				Name:   "product",
				Type:   ir.TypeRef{Name: "Product", Kind: ir.KindObject, Nullable: true},
				Args:   []*ir.Argument{{Name: "id", Type: ir.TypeRef{Name: "Int", Kind: ir.KindScalar}}},
				Lookup: true,
				Source: ir.FieldSource{RPC: &ir.RPCSource{
					Procedure: "/federation.v1.FederationService/BatchGetProducts",
					Batch:     &ir.Batch{KeyField: 1, EntityField: 1, EntityKey: 1, MaxBatchSize: 2},
				}},
			}},
			Objects: []*ir.Object{{
				Name:    "Product",
				Message: "federation.v1.Product",
				Key:     []string{"id"},
				Lookup:  "product",
				Fields: []*ir.Field{{
					Name:   "id",
					Type:   ir.TypeRef{Name: "Int", Kind: ir.KindScalar},
					Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}},
				}},
			}},
		}
		if err := mountFederationIR(t, doc); err != nil {
			t.Fatalf("mount hand-built BatchGet lookup IR: %v", err)
		}
	})

	t.Run("automatic key object lookup", func(t *testing.T) {
		doc := &ir.Subgraph{
			Version: ir.Version,
			Query: []*ir.Field{{
				Name:     "userById",
				Type:     ir.TypeRef{Name: "User", Kind: ir.KindObject, Nullable: true},
				Args:     []*ir.Argument{{Name: "id", Type: ir.TypeRef{Name: "ID", Kind: ir.KindScalar}}},
				Lookup:   true,
				Internal: true,
				Source:   ir.FieldSource{KeyObject: &ir.KeyObjectSource{Key: "id"}},
			}},
			Objects: []*ir.Object{{
				Name:   "User",
				Key:    []string{"id"},
				Lookup: "userById",
				Fields: []*ir.Field{{
					Name:   "id",
					Type:   ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
					Source: ir.FieldSource{Key: &ir.KeySource{}},
				}},
			}},
		}
		if err := mountFederationIR(t, doc); err != nil {
			t.Fatalf("mount hand-built key object lookup IR: %v", err)
		}
	})

	t.Run("lookup target is not an entity", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findFieldIn(doc, "query", "review").Type.Name = "Team"
		requireMountErrorContains(t, mountFederationIR(t, doc), "must have exactly one key")
	})
}

func TestMountBatchValidation(t *testing.T) {
	t.Run("lookup key field missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findFieldIn(doc, "query", "product").Source.RPC.Batch.KeyField = 99
		requireMountErrorContains(t, mountFederationIR(t, doc), "batch key field number 99")
	})
	t.Run("lookup entity field missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findFieldIn(doc, "query", "product").Source.RPC.Batch.EntityField = 99
		requireMountErrorContains(t, mountFederationIR(t, doc), "batch entity field number 99")
	})
	t.Run("lookup entity key missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findFieldIn(doc, "query", "product").Source.RPC.Batch.EntityKey = 99
		requireMountErrorContains(t, mountFederationIR(t, doc), "batch entity key field number 99")
	})
	t.Run("object field batch key field missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "User"), "reviews").Source.RPC.Batch.KeyField = 99
		requireMountErrorContains(t, mountFederationIR(t, doc), "batch key field number 99")
	})
	t.Run("batch key field not repeated", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "User"), "recentReviews").Source.RPC.Batch = &ir.Batch{KeyField: 1, EntityField: 1, EntityKey: 1}
		requireMountErrorContains(t, mountFederationIR(t, doc), "must be a repeated string or integer field")
	})
}

func TestMountBindingValidation(t *testing.T) {
	t.Run("request field missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "User"), "reviews").Source.RPC.Bindings[0].RequestField = 99
		requireMountErrorContains(t, mountFederationIR(t, doc), "request field number 99")
	})
	t.Run("parent field missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "User"), "reviews").Source.RPC.Bindings[0].ParentField = "missing"
		requireMountErrorContains(t, mountFederationIR(t, doc), `parent field "missing" is not defined`)
	})
	t.Run("parent field wrong source", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "User"), "reviews").Source.RPC.Bindings[0].ParentField = "featuredReview"
		requireMountErrorContains(t, mountFederationIR(t, doc), "must use a proto field or key source")
	})
}

func TestMountReferenceValidation(t *testing.T) {
	t.Run("number missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "Review"), "product").Source.Reference.Number = 99
		requireMountErrorContains(t, mountFederationIR(t, doc), "reference field number 99")
	})
	t.Run("number wrong kind", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "Team"), "products").Source.Reference.Number = 2
		requireMountErrorContains(t, mountFederationIR(t, doc), "must be a string or integer field")
	})
	t.Run("target type missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "Review"), "author").Type.Name = "Missing"
		requireMountErrorContains(t, mountFederationIR(t, doc), "reference target type")
	})
	t.Run("target key mismatch", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "Review"), "author").Source.Reference.Key = "wrong"
		requireMountErrorContains(t, mountFederationIR(t, doc), `reference key "wrong" does not match`)
	})
}

func TestMountEntityKeyValidation(t *testing.T) {
	t.Run("key empty", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findObject(doc, "Product").Key = nil
		requireMountErrorContains(t, mountFederationIR(t, doc), "must have exactly one key")
	})
	t.Run("key field missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findObject(doc, "Product").Key = []string{"missing"}
		requireMountErrorContains(t, mountFederationIR(t, doc), `entity key field "missing" is not defined`)
	})
	t.Run("key field wrong source", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "Product"), "id").Source = ir.FieldSource{Key: &ir.KeySource{}}
		requireMountErrorContains(t, mountFederationIR(t, doc), `entity key field "id" must use a proto field source`)
	})
}

func TestMountOtherSubgraphTypeValidation(t *testing.T) {
	t.Run("key count zero", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findObject(doc, "User").Key = nil
		requireMountErrorContains(t, mountFederationIR(t, doc), "must have exactly one key")
	})
	t.Run("key count two", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findObject(doc, "User").Key = []string{"id", "extra"}
		requireMountErrorContains(t, mountFederationIR(t, doc), "must have exactly one key")
	})
	t.Run("key field missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findObject(doc, "User").Key = []string{"missing"}
		requireMountErrorContains(t, mountFederationIR(t, doc), `key field "missing" is not defined`)
	})
	t.Run("key field wrong source", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "User"), "id").Source = ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}}
		requireMountErrorContains(t, mountFederationIR(t, doc), `key field "id" must use a key source`)
	})
}

func TestMountKeyScalarConversionChecks(t *testing.T) {
	t.Run("custom scalar key requires codec", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "User"), "id").Type = ir.TypeRef{Name: "CustomKey", Kind: ir.KindScalar}
		doc.Scalars = append(doc.Scalars, "CustomKey")
		requireMountErrorContains(t, mountFederationIR(t, doc), "CustomKey", "has no codec")
	})
	t.Run("other subgraph key type incompatible with request field", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "User"), "id").Type = ir.TypeRef{Name: "Boolean", Kind: ir.KindScalar}
		requireMountErrorContains(t, mountFederationIR(t, doc), `cannot be mapped to built-in GraphQL scalar "Boolean"`)
	})
	t.Run("entity key type incompatible with request field", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "Product"), "id").Type = ir.TypeRef{Name: "Boolean", Kind: ir.KindScalar}
		requireMountErrorContains(t, mountFederationIR(t, doc), `cannot be mapped to built-in GraphQL scalar "Boolean"`)
	})
}

func TestLegacyFederationFieldsAreRejected(t *testing.T) {
	svc := &testService{}
	h := buildHandler(t, svc, nil, nil)
	for _, query := range []string{
		`{ _entities(representations: []) { __typename } }`,
		`{ _service { sdl } }`,
	} {
		resp := doGraphQL(t, h, query, nil, nil)
		if resp.Status != 200 {
			t.Fatalf("%s: status = %d", query, resp.Status)
		}
		if len(resp.Errors) == 0 {
			t.Fatalf("%s: expected query validation error", query)
		}
		if resp.HasData {
			t.Fatalf("%s: unexpected data: %s", query, resp.Body)
		}
	}
}

func TestMountBindingShapeChecks(t *testing.T) {
	t.Run("non-batch proto kind mismatch", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "Review"), "byColors").Source.RPC.Bindings[1].ParentField = "body"
		requireMountErrorContains(t, mountFederationIR(t, doc), "does not match request field")
	})
	t.Run("non-batch repeated mismatch", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "Review"), "byColors").Source.RPC.Bindings[2].ParentField = "color"
		requireMountErrorContains(t, mountFederationIR(t, doc), "repeated=false does not match repeated=true")
	})
	t.Run("duplicate binding request field", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		rpc := findField(findObject(doc, "Review"), "byColors").Source.RPC
		rpc.Bindings = append(rpc.Bindings, &ir.Binding{RequestField: 1, ParentField: "id"})
		requireMountErrorContains(t, mountFederationIR(t, doc), "already bound")
	})
	t.Run("binding conflicts with argument", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		field := findField(findObject(doc, "Review"), "relatedReviews")
		field.Args[0].RequestField = 1
		requireMountErrorContains(t, mountFederationIR(t, doc), "conflicts with argument")
	})
	t.Run("batch requires exactly one binding", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "User"), "reviews").Source.RPC.Bindings = nil
		requireMountErrorContains(t, mountFederationIR(t, doc), "requires exactly one binding")
	})
	t.Run("batch binding request field must be key field", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "User"), "reviews").Source.RPC.Bindings[0].RequestField = 99
		requireMountErrorContains(t, mountFederationIR(t, doc), "must equal batch key field")
	})
	t.Run("batch parent field must not be a list", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "Review"), "reviewsByRegion").Source.RPC.Bindings[0].ParentField = "colors"
		requireMountErrorContains(t, mountFederationIR(t, doc), "must not be a list")
	})
	t.Run("batch binding conflicts with argument", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		field := findField(findObject(doc, "User"), "featuredReview")
		field.Args = append(field.Args, &ir.Argument{Name: "limit", Type: ir.TypeRef{Name: "Int", Kind: ir.KindScalar, Nullable: true}, RequestField: 1})
		requireMountErrorContains(t, mountFederationIR(t, doc), "conflicts with")
	})
}

func TestMountBatchConsistencyChecks(t *testing.T) {
	t.Run("key and entity key categories mismatch", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findFieldIn(doc, "query", "product").Source.RPC.Batch.EntityKey = 2
		requireMountErrorContains(t, mountFederationIR(t, doc), "must both be strings or both be integers")
	})
	t.Run("lookup entity key field mismatch", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findFieldIn(doc, "query", "product").Source.RPC.Batch.EntityKey = 2
		requireMountErrorContains(t, mountFederationIR(t, doc), "does not match batch entity key field")
	})
	t.Run("object field entity message mismatch", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "User"), "reviews").Type.Name = "Member"
		requireMountErrorContains(t, mountFederationIR(t, doc), "batch entity field message")
	})
	t.Run("lookup entity message mismatch", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findObject(doc, "Product").Message = "federation.v1.Review"
		requireMountErrorContains(t, mountFederationIR(t, doc), "does not match object type")
	})
	t.Run("group and list mismatch", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "User"), "reviews").Source.RPC.Batch.Group = false
		requireMountErrorContains(t, mountFederationIR(t, doc), "batch group=false does not match GraphQL list=true")
	})
	t.Run("batch response field", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "User"), "reviews").Source.RPC.ResponseField = 1
		requireMountErrorContains(t, mountFederationIR(t, doc), "batch field cannot set responseField")
	})
	t.Run("batch returns true", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "User"), "reviews").Source.RPC.ReturnsTrue = true
		requireMountErrorContains(t, mountFederationIR(t, doc), "batch field cannot set returnsTrue")
	})
	t.Run("lookup key category mismatch", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "Product"), "id").Source.ProtoField.Number = 2
		requireMountErrorContains(t, mountFederationIR(t, doc), "does not match batch key field")
	})
	t.Run("batch parent key category mismatch", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "Review"), "reviewsByRegion").Source.RPC.Bindings[0].ParentField = "color"
		requireMountErrorContains(t, mountFederationIR(t, doc), "parent key field")
	})
}

func TestMountKeyMessageCombinationChecks(t *testing.T) {
	t.Run("keyed object without lookup field", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findObject(doc, "Product").Lookup = ""
		requireMountErrorContains(t, mountFederationIR(t, doc), "must declare a lookup field on Query")
	})
	t.Run("lookup field missing on Query", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		doc.Query = removeField(doc.Query, "product")
		requireMountErrorContains(t, mountFederationIR(t, doc), `lookup field "product" named by the object type is not defined on Query`)
	})
	t.Run("other subgraph type with proto field", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "User"), "id").Source = ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}}
		requireMountErrorContains(t, mountFederationIR(t, doc), "cannot use a proto field, oneof, or reference source")
	})
	t.Run("other subgraph type with reference field", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "User"), "reviews").Source = ir.FieldSource{Reference: &ir.ReferenceSource{Number: 1, Key: "id"}}
		requireMountErrorContains(t, mountFederationIR(t, doc), "cannot use a proto field, oneof, or reference source")
	})
	t.Run("message object with key source", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "Review"), "body").Source = ir.FieldSource{Key: &ir.KeySource{}}
		requireMountErrorContains(t, mountFederationIR(t, doc), "key source is only valid")
	})
	t.Run("reference list mismatch", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "Review"), "product").Type.List = true
		requireMountErrorContains(t, mountFederationIR(t, doc), "does not match GraphQL list")
	})
	t.Run("other subgraph extra key source field", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "User"), "reviews").Source = ir.FieldSource{Key: &ir.KeySource{}}
		requireMountErrorContains(t, mountFederationIR(t, doc), "key source field must be the declared key field")
	})
	t.Run("other subgraph key field is list", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findField(findObject(doc, "User"), "id").Type.List = true
		requireMountErrorContains(t, mountFederationIR(t, doc), "scalar, non-list type")
	})
}

func TestMountOneofBindingConflicts(t *testing.T) {
	t.Run("binding and argument share oneof", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		rpc := findField(findObject(doc, "Review"), "byPick").Source.RPC
		rpc.Bindings = append(rpc.Bindings, &ir.Binding{RequestField: 2, ParentField: "body"})
		requireMountErrorContains(t, mountFederationIR(t, doc), "is still exposed as argument")
	})
	t.Run("two bindings share oneof", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		field := findField(findObject(doc, "Review"), "byPick")
		field.Args = nil
		field.Source.RPC.Bindings = []*ir.Binding{
			{RequestField: 1, ParentField: "id"},
			{RequestField: 2, ParentField: "body"},
			{RequestField: 3, ParentField: "body"},
		}
		requireMountErrorContains(t, mountFederationIR(t, doc), "conflicts with another member of oneof")
	})
	t.Run("object argument flat oneof member", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		field := findField(findObject(doc, "Review"), "byPick")
		field.Args = []*ir.Argument{{
			Name:         "text",
			Type:         ir.TypeRef{Name: "String", Kind: ir.KindScalar, Nullable: true},
			RequestField: 2,
		}}
		requireMountErrorContains(t, mountFederationIR(t, doc), "must be passed through a OneOf Input Object")
	})
}
