package graphqlconnect

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	catalogv1connect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/catalog/v1/catalogv1connect"
	cyclev1connect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/cycle/v1/cyclev1connect"
	federationv1connect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/federation/v1/federationv1connect"
	itemsv1connect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1/itemsv1connect"
	legacyv1connect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/legacy/v1/legacyv1connect"
	reviewsgenv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/reviews/v1"
	reviewsconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/reviews/v1/reviewsconnect"
)

func planTestOptions() []Option {
	return []Option{
		WithScalar("Int64", Int64String),
		WithScalar("Byte", ByteBase64),
		WithScalar("DateTime", DateTimeISO8601),
	}
}

func decodeGeneratedIRVar(t *testing.T, path, varName string) *ir.Subgraph {
	t.Helper()
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	pattern := regexp.MustCompile("(?s)var " + regexp.QuoteMeta(varName) + " = graphqlconnect\\.NewSubgraph\\(`(\\{.*?\\})`\\)")
	m := pattern.FindSubmatch(source)
	if m == nil {
		t.Fatalf("%s not found in %s", varName, path)
	}
	doc, err := ir.Decode(string(m[1]))
	if err != nil {
		t.Fatalf("decode %s from %s: %v", varName, path, err)
	}
	return doc
}

func mountPlanForTest(t *testing.T, doc *ir.Subgraph, register func(*connect.Server)) *compiled {
	t.Helper()
	encoded, err := ir.Encode(doc)
	if err != nil {
		t.Fatalf("encode IR: %v", err)
	}
	server := connect.NewServer()
	register(server)
	h, err := NewHandler(server, NewSubgraph(encoded), planTestOptions()...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	hh, ok := h.(*handler)
	if !ok {
		t.Fatalf("handler type = %T", h)
	}
	if hh.c.plan == nil {
		t.Fatal("compiled plan is nil")
	}
	return hh.c
}

func specMap(server *connect.Server) map[string]connect.Spec {
	out := map[string]connect.Spec{}
	for spec := range server.Specs() {
		out[spec.Procedure] = spec
	}
	return out
}

func TestPlanCoversTestProtoServices(t *testing.T) {
	cases := []struct {
		name     string
		path     string
		varName  string
		register func(*connect.Server)
	}{
		{
			name:    "catalog ArchiveService",
			path:    "../internal/testproto/gen/catalog/v1/catalogv1graphqlconnect/catalog.graphqlconnect.go",
			varName: "ArchiveServiceSubgraph",
			register: func(s *connect.Server) {
				catalogv1connect.RegisterArchiveServiceHandler(s, &catalogv1connect.UnimplementedArchiveServiceHandler{})
			},
		},
		{
			name:    "catalog ReferenceService",
			path:    "../internal/testproto/gen/catalog/v1/catalogv1graphqlconnect/catalog.graphqlconnect.go",
			varName: "ReferenceServiceSubgraph",
			register: func(s *connect.Server) {
				catalogv1connect.RegisterReferenceServiceHandler(s, &catalogv1connect.UnimplementedReferenceServiceHandler{})
			},
		},
		{
			name:    "cycle",
			path:    "../internal/testproto/gen/cycle/v1/cyclev1graphqlconnect/cycle.graphqlconnect.go",
			varName: "CycleServiceSubgraph",
			register: func(s *connect.Server) {
				cyclev1connect.RegisterCycleServiceHandler(s, &cyclev1connect.UnimplementedCycleServiceHandler{})
			},
		},
		{
			name:    "federation",
			path:    "../internal/testproto/gen/federation/v1/federationv1graphqlconnect/federation.graphqlconnect.go",
			varName: "FederationServiceSubgraph",
			register: func(s *connect.Server) {
				federationv1connect.RegisterFederationServiceHandler(s, &federationv1connect.UnimplementedFederationServiceHandler{})
			},
		},
		{
			name:    "items",
			path:    "../internal/testproto/gen/items/v1/itemsv1graphqlconnect/items.graphqlconnect.go",
			varName: "ItemServiceSubgraph",
			register: func(s *connect.Server) {
				itemsv1connect.RegisterItemServiceHandler(s, &itemsv1connect.UnimplementedItemServiceHandler{})
			},
		},
		{
			name:    "legacy",
			path:    "../internal/testproto/gen/legacy/v1/legacyv1graphqlconnect/legacy.graphqlconnect.go",
			varName: "ItemServiceSubgraph",
			register: func(s *connect.Server) {
				legacyv1connect.RegisterItemServiceHandler(s, &legacyv1connect.UnimplementedItemServiceHandler{})
			},
		},
		{
			name:    "reviews",
			path:    "../internal/testproto/gen/reviews/v1/reviewsgraphqlconnect/reviews.graphqlconnect.go",
			varName: "ReviewServiceSubgraph",
			register: func(s *connect.Server) {
				reviewsconnect.RegisterReviewServiceHandler(s, &reviewsconnect.UnimplementedReviewServiceHandler{})
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := decodeGeneratedIRVar(t, tc.path, tc.varName)
			c := mountPlanForTest(t, doc, tc.register)
			checkPlanMatchesIR(t, c, doc)
		})
	}
}

func checkPlanMatchesIR(t *testing.T, c *compiled, _ *ir.Subgraph) {
	t.Helper()
	doc := c.ir
	p := c.plan
	specs := map[string]connect.Spec{}
	for proc, spec := range c.specs {
		specs[proc] = spec
	}

	// Scalar plans.
	for _, name := range doc.Scalars {
		sp := p.scalars[name]
		if sp == nil {
			t.Errorf("scalar %q has no plan", name)
			continue
		}
		if sp.builtin != isBuiltinScalar(name) {
			t.Errorf("scalar %q builtin = %t", name, sp.builtin)
		}
		if !sp.builtin && sp.codec != c.scalars[name] {
			t.Errorf("scalar %q codec does not match registration", name)
		}
	}

	// Enum plans.
	for _, e := range doc.Enums {
		ep := p.enums[e.Name]
		if ep == nil {
			t.Errorf("enum %q has no plan", e.Name)
			continue
		}
		wantValues := map[int32]string{}
		wantNumbers := map[string]int32{}
		for _, val := range e.Values {
			if _, ok := wantValues[val.Number]; !ok {
				wantValues[val.Number] = val.Name
			}
			if _, ok := wantNumbers[val.Name]; !ok {
				wantNumbers[val.Name] = val.Number
			}
		}
		if !mapsEqual(ep.values, wantValues) {
			t.Errorf("enum %q values = %v, want %v", e.Name, ep.values, wantValues)
		}
		if !mapsEqual(ep.numbers, wantNumbers) {
			t.Errorf("enum %q numbers = %v, want %v", e.Name, ep.numbers, wantNumbers)
		}
		if len(ep.ignored) != len(e.Ignored) {
			t.Errorf("enum %q ignored = %v, want %v", e.Name, ep.ignored, e.Ignored)
		}
		for _, n := range e.Ignored {
			if _, ok := ep.ignored[n]; !ok {
				t.Errorf("enum %q ignored missing %d", e.Name, n)
			}
		}
		if (e.Unspecified == nil) != !ep.hasUnspecified {
			t.Errorf("enum %q unspecified presence mismatch", e.Name)
		} else if e.Unspecified != nil && *e.Unspecified != ep.unspecified {
			t.Errorf("enum %q unspecified = %d, want %d", e.Name, ep.unspecified, *e.Unspecified)
		}
		tp := p.typePlans[typePlanKey{kind: ir.KindEnum, name: e.Name}]
		if tp == nil || tp.enum != ep || tp.kind != ir.KindEnum || tp.name != e.Name {
			t.Errorf("enum %q type plan mismatch", e.Name)
		}
	}

	// Union plans.
	for _, u := range doc.Unions {
		up := p.unions[u.Name]
		if up == nil {
			t.Errorf("union %q has no plan", u.Name)
			continue
		}
		if up.messageName != u.Message || up.oneofName != u.Oneof {
			t.Errorf("union %q summary = %q/%q, want %q/%q", u.Name, up.messageName, up.oneofName, u.Message, u.Oneof)
		}
		if md := c.messages[u.Message]; md != nil {
			od := md.Oneofs().ByName(protoreflect.Name(u.Oneof))
			if up.od != od {
				t.Errorf("union %q oneof descriptor mismatch", u.Name)
			}
		}
		for _, m := range u.Members {
			got := up.memberTypes[protoreflect.FieldNumber(m.Number)]
			if got != m.Type {
				t.Errorf("union %q member %d = %q, want %q", u.Name, m.Number, got, m.Type)
			}
		}
		tp := p.typePlans[typePlanKey{kind: ir.KindUnion, name: u.Name}]
		if tp == nil || tp.union != up || tp.kind != ir.KindUnion || tp.name != u.Name {
			t.Errorf("union %q type plan mismatch", u.Name)
		}
	}

	// Input plans.
	for _, in := range doc.Inputs {
		ip := p.inputs[in.Name]
		if ip == nil {
			t.Errorf("input %q has no plan", in.Name)
			continue
		}
		if ip.messageName != in.Message || ip.oneOf != in.OneOf || ip.oneofName != in.Oneof {
			t.Errorf("input %q summary mismatch", in.Name)
		}
		if md := c.messages[in.Message]; md != nil && ip.message != md {
			t.Errorf("input %q message descriptor mismatch", in.Name)
		}
		if len(ip.fieldList) != len(in.Fields) {
			t.Errorf("input %q field count = %d, want %d", in.Name, len(ip.fieldList), len(in.Fields))
		}
		for i, f := range in.Fields {
			if i >= len(ip.fieldList) {
				break
			}
			fp := ip.fieldList[i]
			if fp.ir != f || fp.name != f.Name || fp.tr != f.Type || fp.number != f.Number || fp.oneof != f.Oneof {
				t.Errorf("input %q field %q mismatch", in.Name, f.Name)
			}
			if ip.message != nil && (ip.oneOf || f.Oneof == "" && f.Number != 0) {
				fd := ip.message.Fields().ByNumber(protoreflect.FieldNumber(f.Number))
				if fp.fd != fd {
					t.Errorf("input %q field %q descriptor mismatch", in.Name, f.Name)
				}
				if fd != nil {
					if fp.conv == nil {
						t.Errorf("input %q field %q has no conversion plan", in.Name, f.Name)
					} else {
						checkConversionPlan(t, fp.conv, f.Type, fd, c)
					}
				}
			}
			if f.Oneof != "" && !ip.oneOf {
				if fp.oneofInput != p.inputs[f.Type.Name] {
					t.Errorf("input %q field %q oneof input plan mismatch", in.Name, f.Name)
				}
			}
		}
	}

	// Entity plans.
	for _, o := range entityObjects(doc) {
		op := p.objects[o.Name]
		if op == nil {
			t.Errorf("entity object %q has no object plan", o.Name)
			continue
		}
		ep := p.entities[o.Name]
		if ep == nil {
			t.Errorf("entity %q has no entity plan", o.Name)
			continue
		}
		if ep.object != op || ep.keyLen != len(o.Key) {
			t.Errorf("entity %q summary mismatch", o.Name)
		}
		if len(o.Key) == 1 {
			if ep.keyName != o.Key[0] {
				t.Errorf("entity %q key name = %q, want %q", o.Name, ep.keyName, o.Key[0])
			}
			if kf := op.fields[o.Key[0]]; kf == nil {
				t.Errorf("entity %q key field plan missing", o.Name)
			} else if ep.keyField != kf || ep.keyType != kf.tr || ep.keyTypePlan != kf.typePlan {
				t.Errorf("entity %q key field plan mismatch", o.Name)
			}
		}
		if o.EntityResolver == nil {
			if ep.resolver != nil {
				t.Errorf("entity %q unexpected resolver plan", o.Name)
			}
			if kf := op.fields[o.Key[0]]; kf != nil && kf.keyTransport != nil {
				ks := kf.ir.Source.Key
				if ks != nil {
					if md := c.messages[ks.Message]; md != nil {
						if fd := md.Fields().ByNumber(protoreflect.FieldNumber(ks.Number)); kf.keyTransport.fd != fd {
							t.Errorf("entity %q key transport descriptor mismatch", o.Name)
						}
					}
				}
			}
			continue
		}
		rp := ep.resolver
		if rp == nil || rp != op.entityResolver {
			t.Errorf("entity %q resolver plan missing", o.Name)
			continue
		}
		er := o.EntityResolver
		if rp.procedure != er.Procedure {
			t.Errorf("entity %q procedure = %q, want %q", o.Name, rp.procedure, er.Procedure)
		}
		spec, ok := specs[er.Procedure]
		if !ok {
			t.Errorf("entity %q procedure %q not in specs", o.Name, er.Procedure)
		} else {
			if !rp.specOK || rp.spec != spec {
				t.Errorf("entity %q spec mismatch", o.Name)
			}
			md, _ := spec.Schema.(protoreflect.MethodDescriptor)
			if rp.method != md || rp.methodOK != (md != nil) {
				t.Errorf("entity %q method descriptor mismatch", o.Name)
			}
			if md != nil {
				if rp.requestDesc != md.Input() || rp.responseDesc != md.Output() {
					t.Errorf("entity %q message descriptors mismatch", o.Name)
				}
				if er.Batch != nil {
					if !rp.isBatch || rp.batch == nil {
						t.Errorf("entity %q batch plan missing", o.Name)
					} else {
						keyFD := md.Input().Fields().ByNumber(protoreflect.FieldNumber(er.Batch.KeyField))
						if rp.batch.keyFD != keyFD || rp.batch.keyFieldNumber != er.Batch.KeyField || rp.batch.maxBatchSize != er.Batch.MaxBatchSize {
							t.Errorf("entity %q batch key plan mismatch", o.Name)
						}
						if keyFD != nil && rp.batch.keyConv != nil && ep.keyField != nil {
							checkConversionPlan(t, rp.batch.keyConv, stripList(ep.keyType), keyFD, c)
						}
						checkBatchResponsePlan(t, rp.batch.response, md.Output(), er.Batch.EntityField, er.Batch.EntityKey)
					}
				} else {
					if rp.isBatch || rp.get == nil {
						t.Errorf("entity %q get plan missing", o.Name)
					} else {
						keyFD := md.Input().Fields().ByNumber(protoreflect.FieldNumber(er.KeyField))
						if rp.get.keyFD != keyFD || rp.get.keyFieldNumber != er.KeyField || rp.get.responseField != er.ResponseField {
							t.Errorf("entity %q get key plan mismatch", o.Name)
						}
						if keyFD != nil && rp.get.keyConv != nil && ep.keyField != nil {
							checkConversionPlan(t, rp.get.keyConv, stripList(ep.keyType), keyFD, c)
						}
						checkResponsePlan(t, rp.get.response, er.ResponseField, md.Output(), ir.TypeRef{Name: o.Name, Kind: ir.KindObject, Nullable: true}, p.typePlans[typePlanKey{kind: ir.KindObject, name: o.Name}])
					}
				}
			}
		}
	}

	// Object and field plans.
	for _, o := range doc.Objects {
		op := p.objects[o.Name]
		if op == nil {
			t.Errorf("object %q has no plan", o.Name)
			continue
		}
		if op.name != o.Name || op.messageName != o.Message {
			t.Errorf("object %q summary mismatch", o.Name)
		}
		if md := c.messages[o.Message]; md != nil && op.message != md {
			t.Errorf("object %q message descriptor mismatch", o.Name)
		}
		if len(op.fieldList) != len(o.Fields) {
			t.Errorf("object %q field count = %d, want %d", o.Name, len(op.fieldList), len(o.Fields))
		}
		for i, f := range o.Fields {
			if i >= len(op.fieldList) {
				break
			}
			fp := op.fieldList[i]
			if fp.ir != f || fp.name != f.Name || fp.tr != f.Type {
				t.Errorf("object %q field %q basic mismatch", o.Name, f.Name)
				continue
			}
			if fp.typePlan == nil || fp.typePlan.kind != f.Type.Kind || fp.typePlan.name != f.Type.Name {
				t.Errorf("object %q field %q type plan mismatch", o.Name, f.Name)
			}
			if op.fields[f.Name] != fp {
				t.Errorf("object %q field %q map entry mismatch", o.Name, f.Name)
			}
			checkFieldPlan(t, c, o, op, f, fp, specs, p)
		}
		if len(o.Key) == 1 && op.keyField != op.fields[o.Key[0]] {
			t.Errorf("object %q key field plan mismatch", o.Name)
		}
	}

	// Root fields and lookups.
	checkRootPlans := func(kind string, fields []*ir.Field, plans map[string]*rootFieldPlan) {
		if len(plans) != len(fields) {
			t.Errorf("%s plan count = %d, want %d", kind, len(plans), len(fields))
		}
		for _, f := range fields {
			rfp := plans[f.Name]
			if rfp == nil {
				t.Errorf("%s field %q has no plan", kind, f.Name)
				continue
			}
			if rfp.field != f || rfp.name != f.Name || rfp.tr != f.Type || rfp.lookup != f.Lookup {
				t.Errorf("%s field %q basic mismatch", kind, f.Name)
			}
			if rfp.typePlan == nil || rfp.typePlan.kind != f.Type.Kind || rfp.typePlan.name != f.Type.Name {
				t.Errorf("%s field %q type plan mismatch", kind, f.Name)
			}
			checkRootFieldPlan(t, c, kind, f, rfp, specs, p)
		}
	}
	checkRootPlans("query", doc.Query, p.query)
	checkRootPlans("mutation", doc.Mutation, p.mutation)

	// Special runtime plans.
	if p.service == nil || p.service.name != "_Service" || p.objects["_Service"] != p.service {
		t.Errorf("_Service plan mismatch")
	} else if sdl := p.service.fields["sdl"]; sdl == nil || sdl.source != fieldSourceLiteral || sdl.literal != c.sdl {
		t.Errorf("_Service.sdl plan mismatch")
	}
	if p.typenameTypeRef != (ir.TypeRef{Name: "String", Kind: ir.KindScalar, Nullable: true}) {
		t.Errorf("typename type ref = %+v", p.typenameTypeRef)
	}
	if p.serviceTypeRef != (ir.TypeRef{Name: "_Service", Kind: ir.KindObject}) ||
		p.entitiesTypeRef != (ir.TypeRef{Name: "_Entity", Kind: ir.KindUnion, List: true}) {
		t.Errorf("runtime type refs mismatch")
	}
	if p.serviceTypePlan == nil || p.serviceTypePlan.object != p.service {
		t.Errorf("_Service type plan mismatch")
	}
	if p.typenameTypePlan == nil || p.typenameTypePlan.scalar != p.scalars["String"] {
		t.Errorf("typename type plan mismatch")
	}
	if p.entitiesTypePlan == nil || p.entitiesTypePlan.kind != ir.KindUnion {
		t.Errorf("_Entity type plan mismatch")
	}
}

func checkFieldPlan(t *testing.T, c *compiled, o *ir.Object, op *objectPlan, f *ir.Field, fp *fieldPlan, specs map[string]connect.Spec, p *plan) {
	t.Helper()
	ctx := fmt.Sprintf("object %s field %s", o.Name, f.Name)
	md := op.message
	switch {
	case f.Source.ProtoField != nil:
		if fp.source != fieldSourceProtoField || fp.protoNumber != f.Source.ProtoField.Number {
			t.Errorf("%s source mismatch", ctx)
		}
		if md != nil {
			fd := md.Fields().ByNumber(protoreflect.FieldNumber(f.Source.ProtoField.Number))
			if fp.protoFD != fd {
				t.Errorf("%s proto descriptor mismatch", ctx)
			}
			if fp.read == nil {
				t.Errorf("%s read plan missing", ctx)
			} else {
				if fp.read.fd != fd || fp.read.tr != f.Type || fp.read.typePlan != fp.typePlan {
					t.Errorf("%s read plan descriptors mismatch", ctx)
				}
				if fd != nil {
					if fp.read.fdIsList != fd.IsList() || fp.read.fdHasPresence != fd.HasPresence() ||
						fp.read.fdIsEnum != (fd.Kind() == protoreflect.EnumKind) ||
						fp.read.fdIsMessage != (fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind) {
						t.Errorf("%s read plan flags mismatch", ctx)
					}
					wrapper := fp.read.fdIsMessage && isWrapperMessage(fd.Message())
					if fp.read.wrapper != wrapper {
						t.Errorf("%s wrapper flag mismatch", ctx)
					}
					if wrapper {
						if inner := fd.Message().Fields().ByName("value"); fp.read.wrapperInnerFD != inner {
							t.Errorf("%s wrapper inner descriptor mismatch", ctx)
						}
					}
				}
			}
		}
		if fp.callsRPC {
			t.Errorf("%s proto field callsRPC = true", ctx)
		}
	case f.Source.Oneof != nil:
		if fp.source != fieldSourceOneof || fp.oneof == nil {
			t.Errorf("%s oneof plan missing", ctx)
		} else {
			if fp.oneof.name != f.Source.Oneof.Name || fp.oneof.objectName != o.Message {
				t.Errorf("%s oneof summary mismatch", ctx)
			}
			if md != nil {
				od := md.Oneofs().ByName(protoreflect.Name(f.Source.Oneof.Name))
				if fp.oneof.od != od {
					t.Errorf("%s oneof descriptor mismatch", ctx)
				}
			}
			up := p.unions[f.Type.Name]
			if fp.oneof.union != up {
				t.Errorf("%s oneof union pointer mismatch", ctx)
			}
			if up != nil {
				for k, v := range up.memberTypes {
					if fp.oneof.memberTypes[k] != v {
						t.Errorf("%s oneof member %d mismatch", ctx, k)
					}
				}
			}
		}
	case f.Source.Reference != nil:
		ref := f.Source.Reference
		rp := fp.reference
		if fp.source != fieldSourceReference || rp == nil {
			t.Errorf("%s reference plan missing", ctx)
			return
		}
		target := p.objects[f.Type.Name]
		if rp.targetName != f.Type.Name || rp.target != target {
			t.Errorf("%s reference target mismatch", ctx)
		}
		if rp.refKeyName != ref.Key || rp.sourceNumber != ref.Number {
			t.Errorf("%s reference summary mismatch", ctx)
		}
		if md != nil {
			fd := md.Fields().ByNumber(protoreflect.FieldNumber(ref.Number))
			if rp.sourceFD != fd {
				t.Errorf("%s reference source descriptor mismatch", ctx)
			}
			if fd != nil {
				if rp.sourceFDIsMap != fd.IsMap() || rp.sourceFDIsList != fd.IsList() || rp.sourceFDHasPres != fd.HasPresence() {
					t.Errorf("%s reference source flags mismatch", ctx)
				}
			}
		}
		if target != nil {
			if len(target.key) == 1 {
				if rp.targetKeyName != target.key[0] || rp.targetKeyField != target.keyField {
					t.Errorf("%s reference target key mismatch", ctx)
				}
				if target.keyField != nil {
					if rp.keyType != target.keyField.tr || rp.keyTypePlan != target.keyField.typePlan {
						t.Errorf("%s reference key type mismatch", ctx)
					}
				}
			}
			targetCallsRPC := target.entityResolver != nil
			if rp.targetCallsRPC != targetCallsRPC || rp.resolver != target.entityResolver {
				t.Errorf("%s reference resolver mismatch", ctx)
			}
			wantMode := refLookupNone
			if target.entityResolver != nil {
				if target.entityResolver.isBatch {
					wantMode = refLookupBatch
				} else {
					wantMode = refLookupGet
				}
			} else if target.messageName == "" {
				wantMode = refLookupKeyObject
			}
			if rp.mode != wantMode {
				t.Errorf("%s reference mode = %d, want %d", ctx, rp.mode, wantMode)
			}
		}
		if fp.callsRPC != rp.targetCallsRPC {
			t.Errorf("%s reference callsRPC mismatch", ctx)
		}
	case f.Source.RPC != nil:
		if fp.source != fieldSourceRPC || fp.rpc == nil {
			t.Errorf("%s RPC plan missing", ctx)
			return
		}
		if !fp.callsRPC {
			t.Errorf("%s RPC field callsRPC = false", ctx)
		}
		checkRPCCallPlan(t, c, ctx, f, fp.rpc, fp.tr, fp.typePlan, specs, p, o, op)
	case f.Source.Key != nil:
		if fp.source != fieldSourceKey || fp.keyTransport == nil {
			t.Errorf("%s key plan missing", ctx)
		} else {
			ks := f.Source.Key
			expectedFD := protoreflect.FieldDescriptor(nil)
			if md := c.messages[ks.Message]; md != nil {
				expectedFD = md.Fields().ByNumber(protoreflect.FieldNumber(ks.Number))
			}
			if fp.keyTransport.fd != expectedFD || fp.keyTransport.scalarPlan != fp.typePlan {
				t.Errorf("%s key transport plan mismatch", ctx)
			}
			if expectedFD != nil && fp.keyTransport.conv == nil {
				t.Errorf("%s key transport conversion missing", ctx)
			}
		}
		if fp.callsRPC {
			t.Errorf("%s key field callsRPC = true", ctx)
		}
	case f.Source.Noop != nil:
		if fp.source != fieldSourceNoop || fp.callsRPC {
			t.Errorf("%s noop plan mismatch", ctx)
		}
	}
}

func checkRootFieldPlan(t *testing.T, c *compiled, kind string, f *ir.Field, rfp *rootFieldPlan, specs map[string]connect.Spec, p *plan) {
	t.Helper()
	ctx := fmt.Sprintf("%s field %s", kind, f.Name)
	if f.Source.RPC == nil {
		t.Errorf("%s has no RPC source", ctx)
		return
	}
	if rfp.rpc == nil {
		t.Errorf("%s rpc plan missing", ctx)
		return
	}
	checkRPCCallPlan(t, c, ctx, f, rfp.rpc, f.Type, rfp.typePlan, specs, p, nil, nil)
	if f.Lookup && f.Source.RPC.Batch != nil {
		bl := rfp.batchLookup
		if bl == nil {
			t.Errorf("%s batch lookup plan missing", ctx)
			return
		}
		if bl.keyFieldNumber != f.Source.RPC.Batch.KeyField || bl.maxBatchSize != f.Source.RPC.Batch.MaxBatchSize {
			t.Errorf("%s batch lookup summary mismatch", ctx)
		}
		if md, _ := specs[f.Source.RPC.Procedure].Schema.(protoreflect.MethodDescriptor); md != nil {
			keyFD := md.Input().Fields().ByNumber(protoreflect.FieldNumber(f.Source.RPC.Batch.KeyField))
			if bl.keyFD != keyFD {
				t.Errorf("%s batch lookup key descriptor mismatch", ctx)
			}
			if keyFD != nil && len(f.Args) == 1 {
				if bl.argName != f.Args[0].Name {
					t.Errorf("%s batch lookup arg name = %q, want %q", ctx, bl.argName, f.Args[0].Name)
				}
				if bl.argConv == nil {
					t.Errorf("%s batch lookup arg conversion missing", ctx)
				} else {
					checkConversionPlan(t, bl.argConv, f.Args[0].Type, keyFD, c)
				}
			}
			checkBatchResponsePlan(t, bl.response, md.Output(), f.Source.RPC.Batch.EntityField, f.Source.RPC.Batch.EntityKey)
		}
		return
	}
	if rfp.batchLookup != nil {
		t.Errorf("%s unexpected batch lookup plan", ctx)
	}
	if rfp.rpc.response == nil {
		t.Errorf("%s response plan missing", ctx)
		return
	}
	checkResponsePlan(t, rfp.rpc.response, f.Source.RPC.ResponseField, responseOutputDesc(c, f.Source.RPC.Procedure, specs), f.Type, rfp.typePlan)
}

func responseOutputDesc(c *compiled, proc string, specs map[string]connect.Spec) protoreflect.MessageDescriptor {
	spec, ok := specs[proc]
	if !ok {
		return nil
	}
	md, _ := spec.Schema.(protoreflect.MethodDescriptor)
	if md == nil {
		return nil
	}
	return md.Output()
}

func checkRPCCallPlan(t *testing.T, c *compiled, ctx string, f *ir.Field, rp *rpcCallPlan, tr ir.TypeRef, tp *typePlan, specs map[string]connect.Spec, p *plan, parentObj *ir.Object, op *objectPlan) {
	t.Helper()
	rpc := f.Source.RPC
	if rp.procedure != rpc.Procedure {
		t.Errorf("%s procedure = %q, want %q", ctx, rp.procedure, rpc.Procedure)
	}
	spec, ok := specs[rpc.Procedure]
	if !ok {
		t.Errorf("%s procedure %q not in specs", ctx, rpc.Procedure)
		return
	}
	if !rp.specOK || rp.spec != spec {
		t.Errorf("%s connect spec mismatch", ctx)
	}
	md, _ := spec.Schema.(protoreflect.MethodDescriptor)
	if rp.method != md || rp.methodOK != (md != nil) {
		t.Errorf("%s method descriptor mismatch", ctx)
	}
	if md != nil {
		if rp.requestDesc != md.Input() || rp.responseDesc != md.Output() {
			t.Errorf("%s request/response descriptors mismatch", ctx)
		}
	}
	if len(rp.args) != len(f.Args) {
		t.Errorf("%s arg count = %d, want %d", ctx, len(rp.args), len(f.Args))
	}
	for i, arg := range f.Args {
		if i >= len(rp.args) {
			break
		}
		ap := rp.args[i]
		if ap.ir != arg || ap.name != arg.Name || ap.tr != arg.Type || ap.requestField != arg.RequestField || ap.oneof != arg.Oneof {
			t.Errorf("%s arg %q basic mismatch", ctx, arg.Name)
		}
		if arg.Oneof != "" {
			if ap.oneofInput != p.inputs[arg.Type.Name] {
				t.Errorf("%s oneof arg %q input plan mismatch", ctx, arg.Name)
			}
		} else if arg.RequestField != 0 && rp.requestDesc != nil {
			fd := rp.requestDesc.Fields().ByNumber(protoreflect.FieldNumber(arg.RequestField))
			if ap.requestFD != fd {
				t.Errorf("%s arg %q request descriptor mismatch", ctx, arg.Name)
			}
			if fd != nil {
				if ap.conversion == nil {
					t.Errorf("%s arg %q conversion missing", ctx, arg.Name)
				} else {
					checkConversionPlan(t, ap.conversion, arg.Type, fd, c)
				}
			}
		}
		if arg.Type.Kind == ir.KindInput && ap.input != p.inputs[arg.Type.Name] {
			t.Errorf("%s arg %q input plan mismatch", ctx, arg.Name)
		}
	}
	if rpc.InputArg {
		var want *argumentPlan
		for _, ap := range rp.args {
			if ap.name == "input" {
				want = ap
				break
			}
		}
		if rp.inputArg != want {
			t.Errorf("%s inputArg plan mismatch", ctx)
		}
	}
	if len(rp.bindings) != len(rpc.Bindings) {
		t.Errorf("%s binding count = %d, want %d", ctx, len(rp.bindings), len(rpc.Bindings))
	}
	for i, bin := range rpc.Bindings {
		if i >= len(rp.bindings) {
			break
		}
		bp := rp.bindings[i]
		if bp.requestField != bin.RequestField || bp.parentName != bin.ParentField {
			t.Errorf("%s binding %d summary mismatch", ctx, i)
		}
		if parentObj != nil && op != nil {
			pf := op.fields[bin.ParentField]
			if bp.parentField != pf {
				t.Errorf("%s binding %d parent field plan mismatch", ctx, i)
			}
		}
		if rp.requestDesc != nil {
			reqFD := rp.requestDesc.Fields().ByNumber(protoreflect.FieldNumber(bin.RequestField))
			if bp.requestFD != reqFD {
				t.Errorf("%s binding %d request descriptor mismatch", ctx, i)
			}
			if bp.parentField != nil && bp.parentField.source == fieldSourceKey && reqFD != nil {
				if bp.keyConv == nil {
					t.Errorf("%s binding %d key conversion missing", ctx, i)
				} else {
					checkConversionPlan(t, bp.keyConv, bp.parentField.tr, reqFD, c)
				}
			}
		}
		if bp.parentField != nil && bp.parentField.source == fieldSourceProtoField && bp.parentProtoFD != bp.parentField.protoFD {
			t.Errorf("%s binding %d parent proto descriptor mismatch", ctx, i)
		}
	}
	if rpc.Batch != nil {
		if rp.batch == nil && parentObj == nil {
			return
		}
		if rp.batch == nil {
			t.Errorf("%s batch plan missing", ctx)
			return
		}
		bp := rp.batch
		if bp.keyFieldNumber != rpc.Batch.KeyField || bp.maxBatchSize != rpc.Batch.MaxBatchSize || bp.group != rpc.Batch.Group {
			t.Errorf("%s batch summary mismatch", ctx)
		}
		if rp.requestDesc != nil {
			keyFD := rp.requestDesc.Fields().ByNumber(protoreflect.FieldNumber(rpc.Batch.KeyField))
			if bp.keyFD != keyFD {
				t.Errorf("%s batch key descriptor mismatch", ctx)
			}
			if bp.keyBinding != nil {
				if bp.keyBinding.requestField != rpc.Batch.KeyField {
					t.Errorf("%s batch key binding request field mismatch", ctx)
				}
				if len(rpc.Bindings) == 1 && bp.keyBinding.parentName != rpc.Bindings[0].ParentField {
					t.Errorf("%s batch key binding parent mismatch", ctx)
				}
			}
			if keyFD != nil && bp.keyParentField != nil && bp.keyParentField.source == fieldSourceKey {
				if bp.keyParentConv == nil {
					t.Errorf("%s batch key parent conversion missing", ctx)
				} else {
					checkConversionPlan(t, bp.keyParentConv, bp.keyParentField.tr, keyFD, c)
				}
			}
			checkBatchResponsePlan(t, bp.response, rp.responseDesc, rpc.Batch.EntityField, rpc.Batch.EntityKey)
		}
		if len(rpc.Bindings) > 0 && bp.keyBinding == nil {
			t.Errorf("%s batch key binding missing", ctx)
		}
		return
	}
	if rpc.ReturnsTrue {
		if !rp.returnsTrue || rp.response == nil || !rp.response.returnsTrue {
			t.Errorf("%s returnsTrue plan mismatch", ctx)
		}
	} else if rp.response != nil {
		checkResponsePlan(t, rp.response, rpc.ResponseField, rp.responseDesc, tr, tp)
	}
}

func checkResponsePlan(t *testing.T, rp *responsePlan, responseField int32, responseDesc protoreflect.MessageDescriptor, tr ir.TypeRef, tp *typePlan) {
	t.Helper()
	if rp == nil {
		t.Errorf("response plan is nil")
		return
	}
	if rp.tr != tr || rp.responseField != responseField || rp.typePlan != tp {
		t.Errorf("response plan basic mismatch")
	}
	if responseField == 0 {
		if rp.fd != nil || rp.value != nil {
			t.Errorf("whole response plan has response field")
		}
		return
	}
	if responseDesc == nil {
		return
	}
	fd := responseDesc.Fields().ByNumber(protoreflect.FieldNumber(responseField))
	if rp.fd != fd {
		t.Errorf("response plan fd mismatch")
	}
	if fd != nil {
		if rp.value == nil || rp.value.fd != fd || rp.value.tr != tr || rp.value.typePlan != tp {
			t.Errorf("response value plan mismatch")
		}
	}
}

func checkBatchResponsePlan(t *testing.T, br *batchResponsePlan, responseDesc protoreflect.MessageDescriptor, entityField, entityKey int32) {
	t.Helper()
	if br == nil {
		t.Errorf("batch response plan is nil")
		return
	}
	if br.entityFieldNumber != entityField || br.entityKeyNumber != entityKey {
		t.Errorf("batch response numbers mismatch")
	}
	if responseDesc == nil {
		return
	}
	efd := responseDesc.Fields().ByNumber(protoreflect.FieldNumber(entityField))
	if br.entityFD != efd {
		t.Errorf("batch response entity descriptor mismatch")
	}
	if efd == nil {
		return
	}
	if efd.Message() == nil {
		return
	}
	kfd := efd.Message().Fields().ByNumber(protoreflect.FieldNumber(entityKey))
	if br.entityKeyFD != kfd {
		t.Errorf("batch response entity key descriptor mismatch")
	}
	if !br.entityFDIsMessage {
		t.Errorf("batch response entity message flag = false")
	}
}

func checkConversionPlan(t *testing.T, cp *inputConversionPlan, tr ir.TypeRef, fd protoreflect.FieldDescriptor, c *compiled) {
	t.Helper()
	if cp.tr != tr || cp.kind != tr.Kind || cp.name != tr.Name || cp.fd != fd {
		t.Errorf("conversion plan basic mismatch for %s", tr.Name)
		return
	}
	switch tr.Kind {
	case ir.KindScalar:
		if cp.scalar == nil {
			t.Errorf("scalar conversion plan missing for %s", tr.Name)
			return
		}
		sp := cp.scalar
		if sp.builtin != isBuiltinScalar(tr.Name) {
			t.Errorf("scalar conversion builtin mismatch for %s", tr.Name)
		}
		if sp.builtin {
			if sp.builtinName != tr.Name || sp.builtinBaseFD != scalarTargetField(fd) {
				t.Errorf("builtin scalar conversion descriptors mismatch for %s", tr.Name)
			}
		} else {
			if sp.name != tr.Name || sp.codec != c.scalars[tr.Name] {
				t.Errorf("custom scalar conversion codec mismatch for %s", tr.Name)
			}
		}
		wrapper := fd != nil && (fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind) && isWrapperMessage(fd.Message())
		if sp.hasWrapper != wrapper {
			t.Errorf("scalar conversion wrapper flag mismatch for %s", tr.Name)
		}
		if wrapper {
			if sp.wrapperMD != fd.Message() || sp.wrapperInnerFD != fd.Message().Fields().ByName("value") {
				t.Errorf("scalar conversion wrapper descriptors mismatch for %s", tr.Name)
			}
		}
	case ir.KindEnum:
		if cp.enum != c.plan.enums[tr.Name] {
			t.Errorf("enum conversion plan mismatch for %s", tr.Name)
		}
	case ir.KindInput:
		if cp.input != c.plan.inputs[tr.Name] {
			t.Errorf("input conversion plan mismatch for %s", tr.Name)
		}
		isMsg := fd != nil && (fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind)
		if cp.fdIsMessage != isMsg {
			t.Errorf("input conversion message flag mismatch for %s", tr.Name)
		}
		if isMsg && cp.targetMessage != fd.Message() {
			t.Errorf("input conversion target message mismatch for %s", tr.Name)
		}
	}
}

func mapsEqual[K comparable, V comparable](a, b map[K]V) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

func TestPlanCycleSharesTypePlans(t *testing.T) {
	doc := decodeGeneratedIRVar(t, "../internal/testproto/gen/cycle/v1/cyclev1graphqlconnect/cycle.graphqlconnect.go", "CycleServiceSubgraph")
	c := mountPlanForTest(t, doc, func(s *connect.Server) {
		cyclev1connect.RegisterCycleServiceHandler(s, &cyclev1connect.UnimplementedCycleServiceHandler{})
	})
	p := c.plan
	nodeA := p.objects["NodeA"]
	nodeB := p.objects["NodeB"]
	if nodeA == nil || nodeB == nil {
		t.Fatal("missing NodeA/NodeB plans")
	}
	bField := nodeA.fields["b"]
	aField := nodeB.fields["a"]
	if bField == nil || aField == nil || bField.typePlan == nil || aField.typePlan == nil {
		t.Fatal("missing cycle field plans")
	}
	if bField.typePlan.object != nodeB {
		t.Fatal("NodeA.b does not point to NodeB plan")
	}
	if aField.typePlan.object != nodeA {
		t.Fatal("NodeB.a does not point to NodeA plan")
	}
	if bField.typePlan != p.typePlans[typePlanKey{kind: ir.KindObject, name: "NodeB"}] {
		t.Fatal("NodeB type plan mismatch")
	}
	if aField.typePlan != p.typePlans[typePlanKey{kind: ir.KindObject, name: "NodeA"}] {
		t.Fatal("NodeA type plan mismatch")
	}
	holder := p.objects["Holder"]
	if holder == nil {
		t.Fatal("missing Holder plan")
	}
	first := holder.fields["first"]
	second := holder.fields["second"]
	if first == nil || second == nil || first.typePlan != second.typePlan {
		t.Fatal("shared NodeA type plan was not reused")
	}
	if first.typePlan != aField.typePlan {
		t.Fatal("NodeA type plan differs between fields")
	}
	// Every named output type must have exactly one type plan built from one placeholder.
	for _, o := range doc.Objects {
		tp := p.typePlans[typePlanKey{kind: ir.KindObject, name: o.Name}]
		if tp == nil || tp.object != p.objects[o.Name] {
			t.Fatalf("object type plan mismatch for %s", o.Name)
		}
	}
	for _, u := range doc.Unions {
		tp := p.typePlans[typePlanKey{kind: ir.KindUnion, name: u.Name}]
		if tp == nil || tp.union != p.unions[u.Name] {
			t.Fatalf("union type plan mismatch for %s", u.Name)
		}
	}
}

func TestPlanMountLargeIRDeadline(t *testing.T) {
	const (
		typeCount  = 200
		fieldCount = 50
	)
	doc, methods := buildLargeSubgraph(t, typeCount, fieldCount)
	encoded, err := ir.Encode(doc)
	if err != nil {
		t.Fatalf("encode IR: %v", err)
	}
	server := connect.NewServer()
	for proc, md := range methods {
		md := md
		server.Register(connect.Method{
			Spec: connect.Spec{
				Procedure:  proc,
				Schema:     md,
				StreamType: connect.StreamTypeUnary,
			},
			Handler: func(context.Context, connect.Spec, connect.ServerStream) error { return nil },
		})
	}
	start := time.Now()
	h, err := NewHandler(server, NewSubgraph(encoded), planTestOptions()...)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	if h == nil {
		t.Fatal("NewHandler returned nil handler")
	}
	if elapsed > 5*time.Second {
		t.Fatalf("mount took %s, want under 5s", elapsed)
	}
}

func buildLargeSubgraph(t *testing.T, typeCount, fieldCount int) (*ir.Subgraph, map[string]protoreflect.MethodDescriptor) {
	t.Helper()
	if fieldCount < 4 {
		t.Fatal("fieldCount must be at least 4")
	}
	var proto strings.Builder
	proto.WriteString("syntax = \"proto3\";\npackage test.v1;\n\n")
	for i := 0; i < typeCount; i++ {
		fmt.Fprintf(&proto, "message M%d {\n", i)
		proto.WriteString("  string id = 1;\n")
		fmt.Fprintf(&proto, "  M%d next = 2;\n", (i+1)%typeCount)
		fmt.Fprintf(&proto, "  M%d deep = 3;\n", (i+typeCount/2)%typeCount)
		for j := 4; j <= fieldCount; j++ {
			fmt.Fprintf(&proto, "  string f%d = %d;\n", j, j)
		}
		proto.WriteString("}\n")
	}
	proto.WriteString("message GetNodeRequest {}\n")
	proto.WriteString("message GetNodeResponse {\n  M0 node = 1;\n}\n")
	proto.WriteString("service BigService {\n  rpc GetNode(GetNodeRequest) returns (GetNodeResponse);\n}\n")

	dir := t.TempDir()
	path := dir + "/big.proto"
	if err := os.WriteFile(path, []byte(proto.String()), 0o644); err != nil {
		t.Fatalf("write proto: %v", err)
	}
	compiler := protocompile.Compiler{
		Resolver: &protocompile.SourceResolver{ImportPaths: []string{dir}},
	}
	files, err := compiler.Compile(context.Background(), "big.proto")
	if err != nil {
		t.Fatalf("compile proto: %v", err)
	}
	file := files[0]
	svc := file.Services().ByName("BigService")
	if svc == nil {
		t.Fatal("BigService not found")
	}
	method := svc.Methods().ByName("GetNode")
	if method == nil {
		t.Fatal("GetNode method not found")
	}
	methods := map[string]protoreflect.MethodDescriptor{
		"/test.v1.BigService/GetNode": method,
	}

	doc := &ir.Subgraph{
		Version:    ir.Version,
		Service:    "test.v1.BigService",
		Federation: ir.FederationApollo2,
		Query: []*ir.Field{{
			Name: "node",
			Type: ir.TypeRef{Name: "M0", Kind: ir.KindObject},
			Source: ir.FieldSource{RPC: &ir.RPCSource{
				Procedure:     "/test.v1.BigService/GetNode",
				ResponseField: 1,
			}},
		}},
	}
	for i := 0; i < typeCount; i++ {
		obj := &ir.Object{
			Name:    fmt.Sprintf("M%d", i),
			Message: fmt.Sprintf("test.v1.M%d", i),
		}
		obj.Fields = append(obj.Fields,
			&ir.Field{
				Name:   "id",
				Type:   ir.TypeRef{Name: "String", Kind: ir.KindScalar},
				Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 1}},
			},
			&ir.Field{
				Name:   "next",
				Type:   ir.TypeRef{Name: fmt.Sprintf("M%d", (i+1)%typeCount), Kind: ir.KindObject, Nullable: true},
				Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 2}},
			},
			&ir.Field{
				Name:   "deep",
				Type:   ir.TypeRef{Name: fmt.Sprintf("M%d", (i+typeCount/2)%typeCount), Kind: ir.KindObject, Nullable: true},
				Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: 3}},
			},
		)
		for j := 4; j <= fieldCount; j++ {
			obj.Fields = append(obj.Fields, &ir.Field{
				Name:   fmt.Sprintf("f%d", j),
				Type:   ir.TypeRef{Name: "String", Kind: ir.KindScalar, Nullable: true},
				Source: ir.FieldSource{ProtoField: &ir.ProtoFieldSource{Number: int32(j)}},
			})
		}
		doc.Objects = append(doc.Objects, obj)
	}
	return doc, methods
}

type planConcurrentReviewService struct {
	reviewsconnect.UnimplementedReviewServiceHandler
}

func (planConcurrentReviewService) GetReview(_ context.Context, req *reviewsgenv1.GetReviewRequest) (*reviewsgenv1.GetReviewResponse, error) {
	return &reviewsgenv1.GetReviewResponse{Review: &reviewsgenv1.Review{Id: req.GetId(), Body: "body-" + req.GetId(), AuthorId: "u1"}}, nil
}

func (planConcurrentReviewService) ListReviewsByUser(_ context.Context, req *reviewsgenv1.ListReviewsByUserRequest) (*reviewsgenv1.ListReviewsByUserResponse, error) {
	return &reviewsgenv1.ListReviewsByUserResponse{Reviews: []*reviewsgenv1.Review{
		{Id: "r1", Body: "one", AuthorId: req.GetUserId()},
		{Id: "r2", Body: "two", AuthorId: req.GetUserId()},
	}}, nil
}

func TestPlanConcurrentRequests(t *testing.T) {
	doc := decodeGeneratedIRVar(t, "../internal/testproto/gen/reviews/v1/reviewsgraphqlconnect/reviews.graphqlconnect.go", "ReviewServiceSubgraph")
	encoded, err := ir.Encode(doc)
	if err != nil {
		t.Fatalf("encode IR: %v", err)
	}
	server := connect.NewServer()
	reviewsconnect.RegisterReviewServiceHandler(server, planConcurrentReviewService{})
	h, err := NewHandler(server, NewSubgraph(encoded), planTestOptions()...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	const workers = 32
	const iterations = 40
	errCh := make(chan error, workers)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		w := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				var body map[string]any
				switch (w + i) % 3 {
				case 0:
					body = map[string]any{
						"query":     `query($id: ID!) { review(id: $id) { id body author { id } } }`,
						"variables": map[string]any{"id": fmt.Sprintf("r%d-%d", w, i)},
					}
				case 1:
					body = map[string]any{
						"query":     `{ reviewsByUser(userId: "u1") { id author { id } } }`,
						"variables": map[string]any{},
					}
				default:
					body = map[string]any{
						"query": `query($reps: [_Any!]!) { _entities(representations: $reps) { ... on Review { id author { id } } } }`,
						"variables": map[string]any{
							"reps": []any{map[string]any{"__typename": "Review", "id": fmt.Sprintf("r%d-%d", w, i)}},
						},
					}
				}
				raw, err := json.Marshal(body)
				if err != nil {
					errCh <- err
					return
				}
				req := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(raw))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					errCh <- fmt.Errorf("status %d: %s", rec.Code, rec.Body.String())
					return
				}
				var parsed struct {
					Errors []any `json:"errors"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
					errCh <- err
					return
				}
				if len(parsed.Errors) > 0 {
					errCh <- fmt.Errorf("errors: %s", rec.Body.String())
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}
