package translate_test

import "testing"

func TestLookupResponseGolden(t *testing.T) {
	runGoldenServiceCases(t, []goldenServiceCase{
		{name: "lookup_err_renamed_response_field", service: "translate.testdata.lookuperrors.LookupRenamedResponseFieldService", wantErr: true},
		{name: "lookup_err_response_message_not_entity", service: "translate.testdata.lookuperrors.LookupResponseMessageNotEntityService", wantErr: true},
	})
}
