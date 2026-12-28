package translate_test

import "testing"

func TestLookupFixesGolden(t *testing.T) {
	runGoldenServiceCases(t, []goldenServiceCase{
		{name: "lookup_fix_get", service: "translate.testdata.lookupfixes.FixedGetLookupService"},
		{name: "lookup_fix_wrapper", service: "translate.testdata.lookupfixes.LookupRenamedResponseFieldService"},
		{name: "lookup_fix_book", service: "translate.testdata.lookupfixes.LookupResponseMessageNotEntityService"},
		{name: "lookup_fix_internal", service: "translate.testdata.lookupfixes.FixedInternalLookupService"},
		{name: "lookup_fix_batch", service: "translate.testdata.lookupfixes.FixedBatchLookupService"},
		{name: "lookup_fix_auto", service: "translate.testdata.lookupfixes.FixedAutoLookupService"},
		{name: "lookup_fix_streaming", service: "translate.testdata.lookupfixes.FixedStreamingService"},
		{name: "lookup_fix_plain", service: "translate.testdata.lookupfixes.FixedPlainQueryService"},
		{name: "lookup_fix_arg_name", service: "translate.testdata.lookupfixes.FixedLookupArgumentNameService"},
		{name: "lookup_fix_arg_type", service: "translate.testdata.lookupfixes.FixedLookupArgumentTypeService"},
		{name: "lookup_fix_input_nullability", service: "translate.testdata.lookupfixes.FixedLookupInputNullabilityService"},
	})
}
