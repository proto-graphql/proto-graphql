package translate_test

import "testing"

func TestLookupDeprecationGolden(t *testing.T) {
	runGoldenServiceCases(t, []goldenServiceCase{
		{name: "lookup_err_optional_deprecated_arg", service: "translate.testdata.lookuperrors.LookupOptionalDeprecatedArgService", wantErr: true},
		{name: "lookup_err_message_deprecated_arg", service: "translate.testdata.lookuperrors.LookupMessageDeprecatedArgService", wantErr: true},
		{name: "lookup_err_file_deprecated_arg", service: "translate.testdata.lookuperrorsfiledeprecated.FileDeprecatedLookupService", wantErr: true},
		{name: "lookup_fix_optional_deprecated", service: "translate.testdata.lookupdeprecationfixes.FixedLookupOptionalDeprecatedService"},
		{name: "lookup_fix_message_deprecated", service: "translate.testdata.lookupdeprecationfixes.FixedLookupMessageDeprecatedService"},
		{name: "lookup_fix_file_deprecated", service: "translate.testdata.lookupfixesfiledeprecated.FileDeprecatedLookupService"},
	})
}
