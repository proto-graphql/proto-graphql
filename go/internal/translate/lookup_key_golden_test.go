package translate_test

import "testing"

func TestLookupKeyGolden(t *testing.T) {
	runGoldenServiceCases(t, []goldenServiceCase{
		{name: "lookup_matching_key_kinds", service: "translate.testdata.lookuprules.MatchingKeyService"},
		{name: "lookup_err_mixed_string_int32_key", service: "translate.testdata.lookuperrors.LookupMixedStringInt32KeyService", wantErr: true},
		{name: "lookup_err_mixed_int32_int64_key", service: "translate.testdata.lookuperrors.LookupMixedInt32Int64KeyService", wantErr: true},
		{name: "lookup_err_mixed_int64_uint64_key", service: "translate.testdata.lookuperrors.LookupMixedInt64Uint64KeyService", wantErr: true},
		{name: "lookup_err_mixed_reference_key", service: "translate.testdata.lookuperrors.LookupMixedReferenceKeyService", wantErr: true},
		{name: "lookup_err_mixed_repeated_reference_key", service: "translate.testdata.lookuperrors.LookupMixedRepeatedReferenceKeyService", wantErr: true},
		{name: "lookup_err_proto_kind_mismatch", service: "translate.testdata.lookuperrors.LookupGetProtoKindMismatchService", wantErr: true},
	})
}
