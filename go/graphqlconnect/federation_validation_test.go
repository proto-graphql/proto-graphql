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
	t.Run("entity resolver procedure", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findObject(doc, "Product").EntityResolver.Procedure = "/federation.v1.FederationService/MissingProducts"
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

func TestMountBatchValidation(t *testing.T) {
	t.Run("entity resolver key field missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findObject(doc, "Product").EntityResolver.Batch.KeyField = 99
		requireMountErrorContains(t, mountFederationIR(t, doc), "batch key field number 99")
	})
	t.Run("entity resolver entity field missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findObject(doc, "Product").EntityResolver.Batch.EntityField = 99
		requireMountErrorContains(t, mountFederationIR(t, doc), "batch entity field number 99")
	})
	t.Run("entity resolver entity key missing", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findObject(doc, "Product").EntityResolver.Batch.EntityKey = 99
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

func TestMountEntityResolverKeyValidation(t *testing.T) {
	t.Run("key empty", func(t *testing.T) {
		doc := generatedSubgraphIR(t, federationGeneratedIRPath)
		findObject(doc, "Product").Key = nil
		requireMountErrorContains(t, mountFederationIR(t, doc), "entity resolver requires exactly one key")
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

func TestSubgraphWithoutEntitiesHasNoEntitiesField(t *testing.T) {
	svc := &testService{}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `{ _entities(representations: []) { __typename } }`, nil, nil)
	if resp.Status != 200 {
		t.Fatalf("status = %d", resp.Status)
	}
	if len(resp.Errors) == 0 {
		t.Fatal("expected query validation error for _entities")
	}
	if resp.HasData {
		t.Fatalf("unexpected data: %s", resp.Body)
	}
	if !strings.Contains(resp.Errors[0].Message, "_entities") {
		t.Fatalf("error = %q, want mention of _entities", resp.Errors[0].Message)
	}
}
