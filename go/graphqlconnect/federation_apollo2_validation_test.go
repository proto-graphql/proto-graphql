package graphqlconnect_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

func mountApollo2FederationIR(t *testing.T, doc *ir.Subgraph, opts ...graphqlconnect.Option) error {
	t.Helper()
	if len(opts) == 0 {
		opts = defaultOptions()
	}
	_, err := graphqlconnect.NewHandler(validFederationServer(t), subgraphFromIR(t, doc), opts...)
	return err
}

func TestMountApollo2ProcedureChecks(t *testing.T) {
	t.Run("Get entity resolver procedure", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "Review").EntityResolver.Procedure = "/federation.v1.FederationService/MissingReview"
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "not registered", "MissingReview")
	})
	t.Run("batch entity resolver procedure", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "Product").EntityResolver.Procedure = "/federation.v1.FederationService/MissingProducts"
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "not registered", "MissingProducts")
	})
	t.Run("batch field procedure", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "User"), "reviews").Source.RPC.Procedure = "/federation.v1.FederationService/MissingUserReviews"
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "not registered", "MissingUserReviews")
	})
	t.Run("non-batch field procedure", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "Review"), "relatedReviews").Source.RPC.Procedure = "/federation.v1.FederationService/MissingRelated"
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "not registered", "MissingRelated")
	})
}

func TestMountApollo2EntityResolverValidation(t *testing.T) {
	t.Run("batch key field missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "Product").EntityResolver.Batch.KeyField = 99
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "batch key field number 99")
	})
	t.Run("batch entity field missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "Product").EntityResolver.Batch.EntityField = 99
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "batch entity field number 99")
	})
	t.Run("batch entity key missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "Product").EntityResolver.Batch.EntityKey = 99
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "batch entity key field number 99")
	})
	t.Run("Get key field missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "Review").EntityResolver.KeyField = 99
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "entity resolver key field number 99 is not found")
	})
	t.Run("Get key field unset", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "Review").EntityResolver.KeyField = 0
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "entity resolver key field number is missing")
	})
	t.Run("Get response field missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "Review").EntityResolver.ResponseField = 99
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "response field number 99")
	})
	t.Run("key category mismatch", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "Product").EntityResolver.Batch.EntityKey = 2
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "must both be strings or both be integers")
	})
	t.Run("entity key field mismatch with batch entity key", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "Product").EntityResolver.Batch.EntityKey = 2
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "must both be strings or both be integers")
	})
	t.Run("batch entity key field does not match object key", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "NumericBatchRecord").EntityResolver.Batch.EntityKey = 3
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "does not match batch entity key field")
	})
	t.Run("entity message mismatch", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "Product").Message = "federation.v1.Review"
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "does not match object message")
	})
	t.Run("key category mismatch with entity key field", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "Product"), "id").Source.ProtoField.Number = 2
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "does not match batch key field")
	})
	t.Run("resolvable keyed object without resolver", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "Product").EntityResolver = nil
		findObject(doc, "Product").Resolvable = true
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "must have an entity resolver")
	})
	t.Run("referenced keyed object without resolver", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "Product").EntityResolver = nil
		findObject(doc, "Product").Resolvable = false
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "must have an entity resolver")
	})
	t.Run("Get key proto kind mismatch", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "NumericRecord"), "id").Source.ProtoField.Number = 3
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "use matching proto kinds")
	})
	t.Run("BatchGet key proto kind mismatch", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "NumericBatchRecord"), "id").Source.ProtoField.Number = 3
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "use matching proto kinds")
	})
}

func TestMountApollo2EntityKeyValidation(t *testing.T) {
	t.Run("key empty", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "Product").Key = nil
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "must have exactly one key")
	})
	t.Run("key field missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "Product").Key = []string{"missing"}
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), `entity key field "missing" is not defined`)
	})
	t.Run("key field wrong source", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "Product"), "id").Source = ir.FieldSource{Key: &ir.KeySource{}}
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), `entity key field "id" must use a proto field source`)
	})
}

func TestMountApollo2OtherSubgraphTypeValidation(t *testing.T) {
	t.Run("key count zero", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "User").Key = nil
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "must have exactly one key")
	})
	t.Run("key count two", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "User").Key = []string{"id", "extra"}
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "must have exactly one key")
	})
	t.Run("key field missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "User").Key = []string{"missing"}
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), `key field "missing" is not defined`)
	})
	t.Run("key field wrong source", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "User"), "id").Source = ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}}
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), `key field "id" must use a key source`)
	})
	t.Run("other subgraph type with proto field", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "User"), "id").Source = ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}}
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "cannot use a proto field, oneof, or reference source")
	})
	t.Run("other subgraph type with reference field", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "User"), "reviews").Source = ir.FieldSource{Reference: &ir.ReferenceSource{Number: 1, Key: "id"}}
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "cannot use a proto field, oneof, or reference source")
	})
	t.Run("message object with key source", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "Review"), "body").Source = ir.FieldSource{Key: &ir.KeySource{}}
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "key source is only valid")
	})
	t.Run("other subgraph extra key source field", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "User"), "reviews").Source = ir.FieldSource{Key: &ir.KeySource{}}
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "key source field must be the declared key field")
	})
	t.Run("other subgraph key field is list", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "User"), "id").Type.List = true
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "scalar, non-list type")
	})
	t.Run("entity resolver on other subgraph type", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "User").EntityResolver = &ir.EntityResolver{Procedure: "/federation.v1.FederationService/GetReview", KeyField: 1}
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "entity resolver is only valid on an object type with a message")
	})
}

func TestMountApollo2KeyScalarConversionChecks(t *testing.T) {
	t.Run("custom scalar key requires codec", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "User"), "id").Type = ir.TypeRef{Name: "CustomKey", Kind: ir.KindScalar}
		doc.Scalars = append(doc.Scalars, "CustomKey")
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "CustomKey", "has no codec")
	})
	t.Run("other subgraph key type incompatible with request field", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "User"), "id").Type = ir.TypeRef{Name: "Boolean", Kind: ir.KindScalar}
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), `cannot be mapped to built-in GraphQL scalar "Boolean"`)
	})
	t.Run("entity key type incompatible with request field", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "Product"), "id").Type = ir.TypeRef{Name: "Boolean", Kind: ir.KindScalar}
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), `cannot be mapped to built-in GraphQL scalar "Boolean"`)
	})
}

func TestMountApollo2BindingAndReferenceChecks(t *testing.T) {
	t.Run("binding request field missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "User"), "reviews").Source.RPC.Bindings[0].RequestField = 99
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "request field number 99")
	})
	t.Run("reference number missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "Review"), "product").Source.Reference.Number = 99
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "reference field number 99")
	})
	t.Run("reference target key mismatch", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "Review"), "author").Source.Reference.Key = "wrong"
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), `reference key "wrong" does not match`)
	})
}

func TestMountApollo2HandBuiltIR(t *testing.T) {
	idField := func(number int32) *ir.Field {
		return &ir.Field{
			Name:   "id",
			Type:   ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
			Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: number}},
		}
	}
	t.Run("Get entity resolver without Query field", func(t *testing.T) {
		doc := &ir.Subgraph{
			Version:    ir.Version,
			Federation: ir.FederationApollo2,
			Objects: []*ir.Object{{
				Name:           "Review",
				Message:        "federation.v1.Review",
				Fields:         []*ir.Field{idField(1)},
				Key:            []string{"id"},
				Resolvable:     true,
				EntityResolver: &ir.EntityResolver{Procedure: "/federation.v1.FederationService/GetReview", KeyField: 1, ResponseField: 1},
			}},
		}
		if err := mountApollo2FederationIR(t, doc); err != nil {
			t.Fatalf("mount hand-built apollo2 Get entity IR: %v", err)
		}
	})
	t.Run("Batch entity resolver without Query field", func(t *testing.T) {
		doc := &ir.Subgraph{
			Version:    ir.Version,
			Federation: ir.FederationApollo2,
			Objects: []*ir.Object{{
				Name:       "Product",
				Message:    "federation.v1.Product",
				Fields:     []*ir.Field{{Name: "id", Type: ir.TypeRef{Name: "Int", Kind: ir.KindScalar}, Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}}}},
				Key:        []string{"id"},
				Resolvable: true,
				EntityResolver: &ir.EntityResolver{
					Procedure: "/federation.v1.FederationService/BatchGetProducts",
					Batch:     &ir.Batch{KeyField: 1, EntityField: 1, EntityKey: 1, MaxBatchSize: 2},
				},
			}},
		}
		if err := mountApollo2FederationIR(t, doc); err != nil {
			t.Fatalf("mount hand-built apollo2 batch entity IR: %v", err)
		}
	})
	t.Run("extended type without Query field", func(t *testing.T) {
		doc := &ir.Subgraph{
			Version:    ir.Version,
			Federation: ir.FederationApollo2,
			Objects: []*ir.Object{
				{
					Name: "User",
					Fields: []*ir.Field{
						{
							Name:   "id",
							Type:   ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
							Source: ir.FieldSource{Key: &ir.KeySource{Message: "federation.v1.RecentReviewsByUserRequest", Number: 1}},
						},
						{
							Name: "recentReviews",
							Type: ir.TypeRef{Name: "Review", Kind: ir.KindObject, List: true, Nullable: true},
							Source: ir.FieldSource{RPC: &ir.RPCSource{
								Procedure:     "/federation.v1.FederationService/RecentReviewsByUser",
								Bindings:      []*ir.Binding{{RequestField: 1, ParentField: "id"}},
								ResponseField: 1,
							}},
						},
					},
					Key:        []string{"id"},
					Resolvable: true,
				},
				{
					Name:    "Review",
					Message: "federation.v1.Review",
					Fields: []*ir.Field{{
						Name:   "id",
						Type:   ir.TypeRef{Name: "ID", Kind: ir.KindScalar},
						Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}},
					}},
				},
			},
		}
		if err := mountApollo2FederationIR(t, doc); err != nil {
			t.Fatalf("mount hand-built apollo2 extended type IR: %v", err)
		}
	})
	t.Run("Get lookup Query field and entity resolver", func(t *testing.T) {
		doc := &ir.Subgraph{
			Version:    ir.Version,
			Federation: ir.FederationApollo2,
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
				Fields: []*ir.Field{
					idField(1),
					{Name: "body", Type: ir.TypeRef{Name: "String", Kind: ir.KindScalar}, Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 2}}},
				},
				Key:            []string{"id"},
				Lookup:         "review",
				Resolvable:     true,
				EntityResolver: &ir.EntityResolver{Procedure: "/federation.v1.FederationService/GetReview", KeyField: 1, ResponseField: 1},
			}},
		}
		svc := newTestFederationService()
		h := buildApollo2FederationHandlerFromIR(t, doc, svc)
		resp := doGraphQL(t, h, `{ review(id: "r1") { id body } }`, nil, nil)
		assertJSONData(t, resp, `{"review": {"id": "r1", "body": "b1"}}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if fmt.Sprint(svc.getReviewCalls) != "[r1]" {
			t.Fatalf("GetReview calls = %v, want [r1]", svc.getReviewCalls)
		}
	})
	t.Run("BatchGet lookup Query field and entity resolver", func(t *testing.T) {
		doc := &ir.Subgraph{
			Version:    ir.Version,
			Federation: ir.FederationApollo2,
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
				Fields: []*ir.Field{
					{Name: "id", Type: ir.TypeRef{Name: "Int", Kind: ir.KindScalar}, Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}}},
					{Name: "name", Type: ir.TypeRef{Name: "String", Kind: ir.KindScalar}, Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 2}}},
				},
				Key:        []string{"id"},
				Lookup:     "product",
				Resolvable: true,
				EntityResolver: &ir.EntityResolver{
					Procedure: "/federation.v1.FederationService/BatchGetProducts",
					Batch:     &ir.Batch{KeyField: 1, EntityField: 1, EntityKey: 1, MaxBatchSize: 2},
				},
			}},
		}
		svc := newTestFederationService()
		h := buildApollo2FederationHandlerFromIR(t, doc, svc)
		resp := doGraphQL(t, h, `{ a: product(id: 1) { id name } b: product(id: 2) { id name } }`, nil, nil)
		assertJSONData(t, resp, `{"a": {"id": 1, "name": "p-one"}, "b": {"id": 2, "name": "p-two"}}`)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		if len(svc.batchProductsCalls) != 1 || fmt.Sprint(svc.batchProductsCalls[0]) != "[1 2]" {
			t.Fatalf("BatchGetProducts calls = %v, want [[1 2]]", svc.batchProductsCalls)
		}
	})
	t.Run("reference-only type without Query field", func(t *testing.T) {
		doc := &ir.Subgraph{
			Version:    ir.Version,
			Federation: ir.FederationApollo2,
			Objects: []*ir.Object{{
				Name:   "User",
				Fields: []*ir.Field{{Name: "id", Type: ir.TypeRef{Name: "ID", Kind: ir.KindScalar}, Source: ir.FieldSource{Key: &ir.KeySource{Message: "federation.v1.BatchGetUserReviewsRequest", Number: 1}}}},
				Key:    []string{"id"},
			}},
		}
		if err := mountApollo2FederationIR(t, doc); err != nil {
			t.Fatalf("mount hand-built apollo2 reference-only type IR: %v", err)
		}
	})
}

func TestMountApollo2EntityResolverConsistency(t *testing.T) {
	t.Run("resolvable false with entity resolver", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "Product").Resolvable = false
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "entity resolver requires resolvable = true")
	})
	t.Run("lookup RPC and entity resolver procedure differ", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findFieldIn(doc, "query", "product").Source.RPC.Procedure = "/federation.v1.FederationService/BatchGetBigItems"
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "does not match the entity resolver", "procedure")
	})
	t.Run("lookup RPC and entity resolver form differ", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "Product").EntityResolver.Batch = nil
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "does not match the entity resolver", "lookup form")
	})
	t.Run("lookup RPC and entity resolver key field differ", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "Review").EntityResolver.KeyField = 2
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "does not match the entity resolver", "key request field")
	})
	t.Run("lookup batch options differ", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findFieldIn(doc, "query", "product").Source.RPC.Batch.MaxBatchSize = 5
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "does not match the entity resolver", "max batch size")
	})
	t.Run("batch entity resolver uses group", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "Product").EntityResolver.Batch.Group = true
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "cannot use group")
	})
}

func TestMountApollo2KeyTransportChecks(t *testing.T) {
	t.Run("empty key transport", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "User"), "id").Source = ir.FieldSource{Key: &ir.KeySource{}}
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "must name the proto field carrying the key")
	})
	t.Run("key transport message unreachable", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "User"), "id").Source.Key.Message = "federation.v1.UnknownMessage"
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "is not reachable from the RPC descriptors on the server")
	})
	t.Run("key transport field number missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findField(findObject(doc, "User"), "id").Source.Key.Number = 99
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "key transport field number 99 is not found")
	})
	t.Run("key transport field wrong kind", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		key := findField(findObject(doc, "User"), "id").Source.Key
		key.Message = "federation.v1.GetReviewResponse"
		key.Number = 1
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "must be a string or integer field")
	})
}

func TestMountReservedRuntimeNames(t *testing.T) {
	for _, name := range []string{"_Any", "_Entity", "_Service"} {
		t.Run("type "+name, func(t *testing.T) {
			doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
			findObject(doc, "Account").Name = name
			requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "type name "+`"`+name+`"`+" is reserved for the runtime")
		})
	}
	for _, name := range []string{"_service", "_entities"} {
		t.Run("query field "+name, func(t *testing.T) {
			doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
			findFieldIn(doc, "query", "product").Name = name
			requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "query field "+`"`+name+`"`+" is reserved for the runtime")
		})
	}
}

func TestMountUnknownFederationDialect(t *testing.T) {
	cases := []struct {
		name       string
		federation string
	}{
		{name: "missing", federation: ""},
		{name: "unknown", federation: "apollo1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := generatedSubgraphIR(t, federationGeneratedIRPath)
			doc.Federation = tc.federation
			err := mountApollo2FederationIR(t, doc)
			if err == nil {
				t.Fatal("expected mount error")
			}
			if !strings.Contains(err.Error(), "unsupported federation dialect") {
				t.Fatalf("error = %v, want unsupported federation dialect", err)
			}
		})
	}
}

func TestMountApollo2ResolvableConsistency(t *testing.T) {
	t.Run("message without key with resolvable and entity resolver", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		team := findObject(doc, "Team")
		team.Resolvable = true
		team.EntityResolver = &ir.EntityResolver{Procedure: "/federation.v1.FederationService/GetTeam", KeyField: 1}
		err := mountApollo2FederationIR(t, doc)
		requireMountErrorContains(t, err, "resolvable requires a key", "entity resolver requires a key")
	})
	t.Run("message without key with resolvable only", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "Team").Resolvable = true
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "resolvable requires a key")
	})
	t.Run("other subgraph type with RPC fields must be resolvable", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		findObject(doc, "User").Resolvable = false
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "must be resolvable = true")
	})
}
