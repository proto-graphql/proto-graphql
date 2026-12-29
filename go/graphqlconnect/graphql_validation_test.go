package graphqlconnect_test

import (
	"fmt"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

func TestMountHandBuiltLookupIR(t *testing.T) {
	t.Run("Get lookup", func(t *testing.T) {
		doc := &ir.Subgraph{
			Version:    ir.Version,
			Federation: ir.FederationGraphQL,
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
			Version:    ir.Version,
			Federation: ir.FederationGraphQL,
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
			Version:    ir.Version,
			Federation: ir.FederationGraphQL,
			Query: []*ir.Field{{
				Name:     "ownerById",
				Type:     ir.TypeRef{Name: "Owner", Kind: ir.KindObject, Nullable: true},
				Args:     []*ir.Argument{{Name: "id", Type: ir.TypeRef{Name: "Int64", Kind: ir.KindScalar}}},
				Lookup:   true,
				Internal: true,
				Source:   ir.FieldSource{KeyObject: &ir.KeyObjectSource{Key: "id"}},
			}},
			Scalars: []string{"Int64"},
			Objects: []*ir.Object{{
				Name:   "Owner",
				Key:    []string{"id"},
				Lookup: "ownerById",
				Fields: []*ir.Field{
					{
						Name: "id",
						Type: ir.TypeRef{Name: "Int64", Kind: ir.KindScalar},
						Source: ir.FieldSource{Key: &ir.KeySource{
							Message: "federation.v1.ListOwnerLabelRequest",
							Number:  1,
						}},
					},
					{
						Name: "label",
						Type: ir.TypeRef{Name: "String", Kind: ir.KindScalar},
						Source: ir.FieldSource{RPC: &ir.RPCSource{
							Procedure:     "/federation.v1.FederationService/ListOwnerLabel",
							Bindings:      []*ir.Binding{{RequestField: 1, ParentField: "id"}},
							ResponseField: 1,
						}},
					},
				},
			}},
		}
		if err := mountFederationIR(t, doc); err != nil {
			t.Fatalf("mount hand-built key object lookup IR: %v", err)
		}
	})

	t.Run("lookup target is not an entity", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGraphqlGeneratedIRPath)
		findFieldIn(doc, "query", "review").Type.Name = "Team"
		requireMountErrorContains(t, mountFederationIR(t, doc), "must have exactly one key")
	})
}

func TestMountApollo2InternalLookupFieldRejected(t *testing.T) {
	doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
	field := findFieldIn(doc, "query", "product")
	field.Internal = true
	requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "internal lookup fields are not supported in the apollo2 dialect")
}

func TestMountGraphqlRejectsApollo2ObjectFields(t *testing.T) {
	t.Run("resolvable", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGraphqlGeneratedIRPath)
		findObject(doc, "Review").Resolvable = true
		requireMountErrorContains(t, mountFederationIR(t, doc), "resolvable is only valid in the apollo2 dialect")
	})
	t.Run("entity resolver", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGraphqlGeneratedIRPath)
		findObject(doc, "Review").EntityResolver = &ir.EntityResolver{Procedure: "/federation.v1.FederationService/GetReview", KeyField: 1, ResponseField: 1}
		requireMountErrorContains(t, mountFederationIR(t, doc), "entity resolver is only valid in the apollo2 dialect")
	})
}

func TestUndefinedFederationFieldsAreRejected(t *testing.T) {
	svc := &testService{}
	h := buildGraphqlItemsHandler(t, svc, nil, nil)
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

func TestMountRejectsSubgraphWithoutQuery(t *testing.T) {
	server := connect.NewServer()
	sg := graphqlconnect.NewSubgraph(fmt.Sprintf(`{"version": %d, "federation": "graphql"}`, ir.Version))
	_, err := graphqlconnect.NewHandler(server, sg)
	if err == nil || !strings.Contains(err.Error(), "no Query fields") {
		t.Fatalf("NewHandler() error = %v, want missing Query error", err)
	}
}

func TestMountGraphqlLookupValidation(t *testing.T) {
	t.Run("keyObject source key mismatch", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGraphqlGeneratedIRPath)
		findFieldIn(doc, "query", "userById").Source.KeyObject.Key = "other"
		requireMountErrorContains(t, mountFederationIR(t, doc), `keyObject source key "other" does not match`)
	})
	t.Run("keyObject source on local entity", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGraphqlGeneratedIRPath)
		findFieldIn(doc, "query", "product").Source = ir.FieldSource{KeyObject: &ir.KeyObjectSource{Key: "id"}}
		requireMountErrorContains(t, mountFederationIR(t, doc), "keyObject source is only valid for a type defined by another subgraph")
	})
	t.Run("keyObject source missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGraphqlGeneratedIRPath)
		findFieldIn(doc, "query", "userById").Source = ir.FieldSource{}
		requireMountErrorContains(t, mountFederationIR(t, doc), "must use a keyObject source")
	})
	t.Run("keyObject transport message unreachable", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGraphqlGeneratedIRPath)
		key := findField(findObject(doc, "User"), "id").Source.Key
		key.Message = "federation.v1.UnknownMessage"
		requireMountErrorContains(t, mountFederationIR(t, doc), "is not reachable from the RPC descriptors on the server")
	})
	t.Run("keyObject transport field number missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGraphqlGeneratedIRPath)
		key := findField(findObject(doc, "User"), "id").Source.Key
		key.Number = 99
		requireMountErrorContains(t, mountFederationIR(t, doc), "key transport field number 99 is not found")
	})
	t.Run("keyObject transport field not string or integer", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGraphqlGeneratedIRPath)
		key := findField(findObject(doc, "User"), "id").Source.Key
		key.Message = "federation.v1.GetReviewResponse"
		key.Number = 1
		requireMountErrorContains(t, mountFederationIR(t, doc), "must be a string or integer field")
	})
	t.Run("keyObject transport field missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGraphqlGeneratedIRPath)
		key := findField(findObject(doc, "User"), "id").Source.Key
		key.Message = ""
		key.Number = 0
		requireMountErrorContains(t, mountFederationIR(t, doc), "must name the proto field carrying the key")
	})
	t.Run("internal without lookup", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGraphqlGeneratedIRPath)
		findField(findObject(doc, "Review"), "body").Internal = true
		requireMountErrorContains(t, mountFederationIR(t, doc), "internal requires lookup")
	})
	t.Run("internal without lookup on Query", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGraphqlGeneratedIRPath)
		field := findFieldIn(doc, "query", "review")
		field.Lookup = false
		field.Internal = true
		requireMountErrorContains(t, mountFederationIR(t, doc), "internal requires lookup")
	})
}

func TestMountGraphqlKeyMessageCombinationChecks(t *testing.T) {
	t.Run("keyed object without lookup field", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGraphqlGeneratedIRPath)
		findObject(doc, "Product").Lookup = ""
		requireMountErrorContains(t, mountFederationIR(t, doc), "must declare a lookup field on Query")
	})
	t.Run("other subgraph key field is list", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGraphqlGeneratedIRPath)
		findField(findObject(doc, "User"), "id").Type.List = true
		requireMountErrorContains(t, mountFederationIR(t, doc), `lookup field target key field "id" must have a scalar, non-list type`)
	})
}

func TestMountGraphqlReservedRuntimeNames(t *testing.T) {
	t.Run("graphql dialect rejects reserved type too", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGraphqlGeneratedIRPath)
		findObject(doc, "Review").Name = "_Service"
		requireMountErrorContains(t, mountFederationIR(t, doc), "type name "+`"_Service"`+" is reserved for the runtime")
	})
	t.Run("graphql dialect rejects reserved query field", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGraphqlGeneratedIRPath)
		findFieldIn(doc, "query", "review").Name = "_service"
		requireMountErrorContains(t, mountFederationIR(t, doc), "query field "+`"_service"`+" is reserved for the runtime")
	})
}

func TestMountApollo2KeyObjectSourceNotSupported(t *testing.T) {
	t.Run("keyObject source not supported", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationApollo2GeneratedIRPath)
		field := findFieldIn(doc, "query", "product")
		field.Source = ir.FieldSource{KeyObject: &ir.KeyObjectSource{Key: "id"}}
		requireMountErrorContains(t, mountApollo2FederationIR(t, doc), "keyObject source is not supported in the apollo2 dialect")
	})
}
