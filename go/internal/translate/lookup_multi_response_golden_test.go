package translate_test

import "testing"

func TestLookupMultiResponseGolden(t *testing.T) {
	runGoldenServiceCases(t, []goldenServiceCase{
		{name: "lookup_err_multiple_entity_fields", service: "translate.testdata.lookuperrors.LookupMultipleResponseFieldsService", wantErr: true},
		{name: "lookup_err_entity_list_only", service: "translate.testdata.lookuperrors.LookupListOnlyResponseService", wantErr: true},
		{name: "lookup_fix_multiple_response_fields", service: "translate.testdata.lookupmultifix.FixedLookupMultipleResponseFieldsService"},
		{name: "lookup_fix_list_only_response", service: "translate.testdata.lookupmultifix.FixedLookupListOnlyResponseService"},
	})
}
