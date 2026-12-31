package translate_test

import "testing"

func TestLookupInternalCollisionGolden(t *testing.T) {
	runGoldenServiceCases(t, []goldenServiceCase{
		{name: "lookup_internal_declared_conflict", service: "translate.testdata.lookupinternalcollisions.InternalDeclaredConflictService", wantErr: true},
		{name: "lookup_internal_auto_conflict", service: "translate.testdata.lookupinternalcollisions.InternalAutoConflictService", wantErr: true},
		{name: "lookup_internal_internal_conflict", service: "translate.testdata.lookupinternalcollisions.InternalInternalConflictService", wantErr: true},
		{name: "lookup_internal_auto_declared_order", service: "translate.testdata.lookupinternalcollisions.InternalAutoDeclaredOrderService", wantErr: true},
	})
}
