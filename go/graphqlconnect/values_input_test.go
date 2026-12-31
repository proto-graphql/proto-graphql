package graphqlconnect_test

import (
	"math"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	itemsv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1/itemsv1connect"
)

func TestInputQueryArgumentsAllTypes(t *testing.T) {
	svc := &testService{}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `{
		previewItem(
			id: "item-1"
			i32: -1
			i64: "-9223372036854775808"
			u32: 42
			u64: "18446744073709551615"
			s32: -32
			s64: "9223372036854775807"
			fx32: 7
			fx64: "18446744073709551615"
			sfx32: -8
			sfx64: "-9"
			f: 1.5
			d: 2.25
			b: true
			s: "hello"
			by: "AAEC/w=="
			ts: "2023-11-14T23:13:20+01:00"
			wI32: 7
			wI64: "-5"
			wU32: 9
			wU64: "18446744073709551615"
			wF: 1.5
			wD: 2.5
			wB: false
			wS: "wrapped"
			wBy: "AQI="
			status: OPEN
			details: { note: "nested" }
			detailList: [{ note: "a" }, { note: "b" }]
			tags: ["t1", "t2"]
			scores: [-1, "2"]
			opt: "o"
			contact: { email: { address: "a@example.com" } }
			numericId: "18446744073709551615"
			ids: [1, "id2"]
			statuses: [OPEN, ARCHIVED]
		) { item { id } }
	}`, nil, nil)
	assertNoErrors(t, resp)
	if len(svc.previewRequests) != 1 {
		t.Fatalf("preview requests = %d, want 1", len(svc.previewRequests))
	}
	req := svc.previewRequests[0]
	if req.GetId() != "item-1" || req.GetI32() != -1 || req.GetI64() != math.MinInt64 ||
		req.GetU32() != 42 || req.GetU64() != math.MaxUint64 ||
		req.GetS32() != -32 || req.GetS64() != math.MaxInt64 ||
		req.GetFx32() != 7 || req.GetFx64() != math.MaxUint64 ||
		req.GetSfx32() != -8 || req.GetSfx64() != -9 ||
		req.GetF() != 1.5 || req.GetD() != 2.25 || !req.GetB() ||
		req.GetS() != "hello" || string(req.GetBy()) != string([]byte{0, 1, 2, 255}) {
		t.Fatalf("scalar fields mismatch: %+v", req)
	}
	if req.GetTs() == nil || req.GetTs().GetSeconds() != 1700000000 || req.GetTs().GetNanos() != 0 {
		t.Fatalf("ts = %v", req.GetTs())
	}
	if req.GetWI32().GetValue() != 7 || req.GetWI64().GetValue() != -5 ||
		req.GetWU32().GetValue() != 9 || req.GetWU64().GetValue() != math.MaxUint64 ||
		req.GetWF().GetValue() != 1.5 || req.GetWD().GetValue() != 2.5 ||
		req.GetWB().GetValue() != false || req.GetWS().GetValue() != "wrapped" ||
		string(req.GetWBy().GetValue()) != string([]byte{1, 2}) {
		t.Fatalf("wrapper fields mismatch: %+v", req)
	}
	if req.GetStatus() != itemsv1.Status_STATUS_OPEN {
		t.Fatalf("status = %v", req.GetStatus())
	}
	if req.GetDetails().GetNote() != "nested" || len(req.GetDetailList()) != 2 ||
		req.GetDetailList()[0].GetNote() != "a" || req.GetDetailList()[1].GetNote() != "b" {
		t.Fatalf("nested inputs mismatch: %+v", req)
	}
	if len(req.GetTags()) != 2 || req.GetTags()[0] != "t1" || req.GetTags()[1] != "t2" {
		t.Fatalf("tags = %v", req.GetTags())
	}
	if len(req.GetScores()) != 2 || req.GetScores()[0] != -1 || req.GetScores()[1] != 2 {
		t.Fatalf("scores = %v", req.GetScores())
	}
	if req.GetOpt() != "o" {
		t.Fatalf("opt = %q", req.GetOpt())
	}
	if req.GetEmail().GetAddress() != "a@example.com" {
		t.Fatalf("email = %v", req.GetEmail())
	}
	if req.GetNumericId() != math.MaxUint64 {
		t.Fatalf("numericId = %d", req.GetNumericId())
	}
	if len(req.GetIds()) != 2 || req.GetIds()[0] != "1" || req.GetIds()[1] != "id2" {
		t.Fatalf("ids = %v", req.GetIds())
	}
	if len(req.GetStatuses()) != 2 || req.GetStatuses()[0] != itemsv1.Status_STATUS_OPEN || req.GetStatuses()[1] != itemsv1.Status_STATUS_ARCHIVED {
		t.Fatalf("statuses = %v", req.GetStatuses())
	}
}

func TestInputMutationInputObject(t *testing.T) {
	svc := &testService{}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `mutation{
		createItem(input: {
			id: "m-1"
			i64: "-9223372036854775808"
			u32: 5
			wI64: "-7"
			by: "AAEC/w=="
			ts: "2023-11-14T22:13:20Z"
			status: ARCHIVED
			details: { note: "nested" }
			detailList: [{ note: "one" }]
			tags: ["single"]
			scores: [1, 2]
			opt: null
			contact: { phone: { number: "555" } }
			numericId: 1234567890123456789
			ids: ["a", 2]
			statuses: [OPEN]
		}) { item { id } }
	}`, nil, nil)
	assertNoErrors(t, resp)
	if len(svc.createRequests) != 1 {
		t.Fatalf("create requests = %d, want 1", len(svc.createRequests))
	}
	req := svc.createRequests[0]
	if req.GetId() != "m-1" || req.GetI64() != math.MinInt64 || req.GetU32() != 5 ||
		req.GetWI64().GetValue() != -7 || string(req.GetBy()) != string([]byte{0, 1, 2, 255}) {
		t.Fatalf("scalar fields mismatch: %+v", req)
	}
	if req.GetTs().GetSeconds() != 1700000000 {
		t.Fatalf("ts = %v", req.GetTs())
	}
	if req.GetStatus() != itemsv1.Status_STATUS_ARCHIVED {
		t.Fatalf("status = %v", req.GetStatus())
	}
	if req.GetDetails().GetNote() != "nested" || len(req.GetDetailList()) != 1 || req.GetDetailList()[0].GetNote() != "one" {
		t.Fatalf("nested inputs mismatch: %+v", req)
	}
	if len(req.GetTags()) != 1 || req.GetTags()[0] != "single" {
		t.Fatalf("tags = %v", req.GetTags())
	}
	if len(req.GetScores()) != 2 || req.GetScores()[0] != 1 || req.GetScores()[1] != 2 {
		t.Fatalf("scores = %v", req.GetScores())
	}
	if req.Opt != nil {
		t.Fatalf("opt = %v, want nil", req.GetOpt())
	}
	if req.GetPhone().GetNumber() != "555" {
		t.Fatalf("phone = %v", req.GetPhone())
	}
	if req.GetNumericId() != 1234567890123456789 {
		t.Fatalf("numericId = %d", req.GetNumericId())
	}
	if len(req.GetIds()) != 2 || req.GetIds()[0] != "a" || req.GetIds()[1] != "2" {
		t.Fatalf("ids = %v", req.GetIds())
	}
	if len(req.GetStatuses()) != 1 || req.GetStatuses()[0] != itemsv1.Status_STATUS_OPEN {
		t.Fatalf("statuses = %v", req.GetStatuses())
	}
}

func TestInputCustomScalarsFromVariablesAndLiterals(t *testing.T) {
	svc := &testService{}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `query Q($ts: DateTime, $i64: Int64, $by: Byte) {
		previewItem(id: "v", ts: $ts, i64: $i64, by: $by) { item { id } }
	}`, map[string]any{
		"ts":  "2023-11-14T22:13:20.000000001Z",
		"i64": math.MinInt64,
		"by":  "AAEC/w==",
	}, nil)
	assertNoErrors(t, resp)
	if len(svc.previewRequests) != 1 {
		t.Fatalf("preview requests = %d, want 1", len(svc.previewRequests))
	}
	req := svc.previewRequests[0]
	if req.GetTs().GetSeconds() != 1700000000 || req.GetTs().GetNanos() != 1 {
		t.Fatalf("ts = %v", req.GetTs())
	}
	if req.GetI64() != math.MinInt64 {
		t.Fatalf("i64 = %d", req.GetI64())
	}
	if string(req.GetBy()) != string([]byte{0, 1, 2, 255}) {
		t.Fatalf("by = %v", req.GetBy())
	}

	svc.previewRequests = nil
	resp = doGraphQL(t, h, `{
		previewItem(id: "l", ts: "2023-11-14T22:13:20Z", i64: 123456789012345, by: "AQI=") { item { id } }
	}`, nil, nil)
	assertNoErrors(t, resp)
	req = svc.previewRequests[0]
	if req.GetTs().GetSeconds() != 1700000000 || req.GetI64() != 123456789012345 || string(req.GetBy()) != string([]byte{1, 2}) {
		t.Fatalf("literal conversion mismatch: %+v", req)
	}
}

func TestInputInputObjectWithVariables(t *testing.T) {
	svc := &testService{}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `mutation M($input: CreateItemRequestInput!) {
		createItem(input: $input) { item { id } }
	}`, map[string]any{
		"input": map[string]any{
			"id":        "v",
			"i64":       math.MinInt64,
			"wU32":      12,
			"ts":        "2023-11-14T22:13:20Z",
			"by":        "AQI=",
			"status":    "OPEN",
			"details":   map[string]any{"note": "from-vars"},
			"tags":      "one",
			"scores":    []any{"-1", 2},
			"numericId": "42",
			"statuses":  []any{"OPEN"},
		},
	}, nil)
	assertNoErrors(t, resp)
	if len(svc.createRequests) != 1 {
		t.Fatalf("create requests = %d, want 1", len(svc.createRequests))
	}
	req := svc.createRequests[0]
	if req.GetI64() != math.MinInt64 || req.GetWU32().GetValue() != 12 ||
		req.GetTs().GetSeconds() != 1700000000 || string(req.GetBy()) != string([]byte{1, 2}) ||
		req.GetStatus() != itemsv1.Status_STATUS_OPEN || req.GetDetails().GetNote() != "from-vars" ||
		len(req.GetTags()) != 1 || req.GetTags()[0] != "one" ||
		len(req.GetScores()) != 2 || req.GetScores()[0] != -1 || req.GetScores()[1] != 2 ||
		req.GetNumericId() != 42 || len(req.GetStatuses()) != 1 {
		t.Fatalf("variable input mismatch: %+v", req)
	}
}

func TestInputNullAndOmittedLeaveFieldsUnset(t *testing.T) {
	svc := &testService{}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `{
		previewItem(id: "n", i32: null, details: null, wI32: null, contact: null) { item { id } }
	}`, nil, nil)
	assertNoErrors(t, resp)
	req := svc.previewRequests[0]
	if req.GetDetails() != nil || req.GetWI32() != nil || req.GetEmail() != nil {
		t.Fatalf("null inputs set fields: %+v", req)
	}
	if req.GetStatus() != itemsv1.Status_STATUS_UNSPECIFIED {
		t.Fatalf("status = %v", req.GetStatus())
	}
}

func TestInputOneofLiteralValidationErrors(t *testing.T) {
	cases := []struct {
		name    string
		query   string
		wantMsg string
	}{
		{
			name:    "mutation two keys",
			query:   `mutation { createItem(input: { id: "x", contact: { email: { address: "a" }, phone: { number: "b" } } }) { item { id } } }`,
			wantMsg: "exactly one key",
		},
		{
			name:    "mutation zero keys",
			query:   `mutation { createItem(input: { id: "x", contact: {} }) { item { id } } }`,
			wantMsg: "exactly one key",
		},
		{
			name:    "mutation null value",
			query:   `mutation { createItem(input: { id: "x", contact: { email: null } }) { item { id } } }`,
			wantMsg: "must be non-null",
		},
		{
			name:    "query argument two keys",
			query:   `{ previewItem(id: "x", contact: { email: { address: "a" }, phone: { number: "b" } }) { item { id } } }`,
			wantMsg: "exactly one key",
		},
		{
			name:    "query argument zero keys",
			query:   `{ previewItem(id: "x", contact: {}) { item { id } } }`,
			wantMsg: "exactly one key",
		},
		{
			name:    "query argument null value",
			query:   `{ previewItem(id: "x", contact: { email: null }) { item { id } } }`,
			wantMsg: "must be non-null",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &testService{}
			h := buildHandler(t, svc, nil, nil)
			resp := doGraphQL(t, h, tc.query, nil, nil)
			if len(svc.previewRequests) != 0 || len(svc.createRequests) != 0 {
				t.Fatalf("RPC was called despite input error")
			}
			if resp.HasData || len(resp.Errors) == 0 {
				t.Fatalf("response = %s, want validation errors without data", resp.Body)
			}
			if !strings.Contains(resp.Errors[0].Message, tc.wantMsg) {
				t.Fatalf("message = %q, want %q", resp.Errors[0].Message, tc.wantMsg)
			}
		})
	}
}

func TestInputConversionErrorsSkipRPC(t *testing.T) {
	cases := []struct {
		name  string
		query string
		vars  map[string]any
	}{
		{
			name:  "negative unsigned int",
			query: `{ previewItem(id: "x", u32: -1) { item { id } } }`,
		},
		{
			name:  "negative unsigned int in input object",
			query: `mutation { createItem(input: { id: "x", u32: -1 }) { item { id } } }`,
		},
		{
			name:  "ID string not decimal for integer field",
			query: `{ previewItem(id: "x", numericId: "not-a-number") { item { id } } }`,
		},
		{
			name:  "invalid base64",
			query: `{ previewItem(id: "x", by: "not base64!") { item { id } } }`,
		},
		{
			name:  "invalid timestamp",
			query: `{ previewItem(id: "x", ts: "not-a-time") { item { id } } }`,
		},
		{
			name:  "invalid int64",
			query: `{ previewItem(id: "x", i64: "abc") { item { id } } }`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &testService{}
			h := buildHandler(t, svc, nil, nil)
			resp := doGraphQL(t, h, tc.query, tc.vars, nil)
			if len(svc.previewRequests) != 0 || len(svc.createRequests) != 0 {
				t.Fatalf("RPC was called despite conversion error")
			}
			if len(resp.Errors) != 1 {
				t.Fatalf("errors = %+v, want 1", resp.Errors)
			}
			if resp.Errors[0].Extensions != nil {
				t.Fatalf("extensions = %v, want nil", resp.Errors[0].Extensions)
			}
		})
	}
}

func TestInputNoopFieldIsIgnored(t *testing.T) {
	doc := generatedItemsIR(t)
	var input *ir.Input
	for _, in := range doc.Inputs {
		if in.Name == "CreateItemRequestInput" {
			input = in
			break
		}
	}
	if input == nil {
		t.Fatalf("CreateItemRequestInput is not defined in the IR")
	}
	input.Fields = append(input.Fields, &ir.InputField{
		Name:   "_",
		Type:   ir.TypeRef{Name: "Boolean", Kind: ir.KindScalar, Nullable: true},
		Number: 0,
	})
	svc := &testService{}
	server := connect.NewServer()
	itemsv1connect.RegisterItemServiceHandler(server, svc)
	h, err := graphqlconnect.NewHandler(server, subgraphFromIR(t, doc), defaultOptions()...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	resp := doGraphQL(t, h, `mutation { createItem(input: { id: "x", _: true }) { item { id } } }`, nil, nil)
	assertNoErrors(t, resp)
	if len(svc.createRequests) != 1 || svc.createRequests[0].GetId() != "x" {
		t.Fatalf("create requests = %+v", svc.createRequests)
	}
}

func TestRuntimeNonNullInputErrors(t *testing.T) {
	t.Run("argument null", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `query($id: ID = "x") { item(id: $id) { id } }`, map[string]any{"id": nil}, nil)
		assertJSONDataOnly(t, resp, `{"item": null}`)
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil {
			t.Fatalf("errors = %+v", resp.Errors)
		}
		if got := pathStrings(resp.Errors[0].Path); len(got) != 1 || got[0] != "item" {
			t.Fatalf("path = %v", got)
		}
		if svc.getItemCallCount != 0 {
			t.Fatalf("RPC called despite null non-null argument")
		}
	})

	t.Run("input object field null", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `mutation M($id: ID = "x") {
			createItem(input: { id: $id }) { item { id } }
		}`, map[string]any{"id": nil}, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(svc.createRequests) != 0 {
			t.Fatalf("RPC called despite null input field")
		}
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil {
			t.Fatalf("errors = %+v", resp.Errors)
		}
	})

	t.Run("input argument null", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `mutation M($input: CreateItemRequestInput = { id: "x" }) {
			createItem(input: $input) { item { id } }
		}`, map[string]any{"input": nil}, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(svc.createRequests) != 0 {
			t.Fatalf("RPC called despite null input argument")
		}
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil {
			t.Fatalf("errors = %+v", resp.Errors)
		}
	})

	t.Run("nested input field null", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `mutation M($note: String = "x") {
			createItem(input: { id: "x", details: { note: $note } }) { item { id } }
		}`, map[string]any{"note": nil}, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(svc.createRequests) != 0 {
			t.Fatalf("RPC called despite null nested input field")
		}
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil {
			t.Fatalf("errors = %+v", resp.Errors)
		}
	})

	t.Run("nested input field in list null", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `mutation M($note: String = "x") {
			createItem(input: { id: "x", detailList: [{ note: $note }] }) { item { id } }
		}`, map[string]any{"note": nil}, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(svc.createRequests) != 0 {
			t.Fatalf("RPC called despite null nested list field")
		}
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil {
			t.Fatalf("errors = %+v", resp.Errors)
		}
	})

	t.Run("list element null", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `mutation M($tag: String = "x") {
			createItem(input: { id: "x", tags: [$tag] }) { item { id } }
		}`, map[string]any{"tag": nil}, nil)
		assertJSONDataOnly(t, resp, `null`)
		if len(svc.createRequests) != 0 {
			t.Fatalf("RPC called despite null list element")
		}
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions != nil {
			t.Fatalf("errors = %+v", resp.Errors)
		}
	})
}
