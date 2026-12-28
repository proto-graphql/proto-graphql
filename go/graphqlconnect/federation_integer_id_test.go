package graphqlconnect_test

import (
	"strings"
	"testing"
)

func TestIDKeyInIntegerProtoFields(t *testing.T) {
	t.Run("automatic lookup", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			a: accountById(id: "42") { id label }
			b: accountById(id: 43) { id label }
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"a": {"id": "42", "label": "account-42"},
			"b": {"id": "43", "label": "account-43"}
		}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %+v, want none", resp.Errors)
		}

		resp = doGraphQL(t, h, `{ accountById(id: "abc") { id label } }`, nil, nil)
		assertJSONDataOnly(t, resp, `{"accountById": null}`)
		if len(resp.Errors) != 1 {
			t.Fatalf("errors = %+v, want 1", resp.Errors)
		}
		if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != "accountById" {
			t.Fatalf("path = %s, want accountById", got)
		}
		if resp.Errors[0].Extensions != nil {
			t.Fatalf("extensions = %v, want none", resp.Errors[0].Extensions)
		}
		if !strings.Contains(resp.Errors[0].Message, "cannot be parsed as a decimal") {
			t.Fatalf("message = %q, want ID decode error", resp.Errors[0].Message)
		}
	})

	t.Run("entity lookups and references", func(t *testing.T) {
		svc := newTestFederationService()
		h := buildFederationHandler(t, svc, nil)
		resp := doGraphQL(t, h, `{
			get: numericRecord(id: 7) { id label }
			getString: numericRecord(id: "8") { id label }
			batch: numericBatchRecord(id: 1) { id label }
			batchString: numericBatchRecord(id: "2") { id label }
			numericRefs {
				singleRecord { id label }
				records { id label }
			}
		}`, nil, nil)
		assertJSONData(t, resp, `{
			"get": {"id": "7", "label": "record-7"},
			"getString": {"id": "8", "label": "record-8"},
			"batch": {"id": "1", "label": "record-1"},
			"batchString": {"id": "2", "label": "record-2"},
			"numericRefs": {
				"singleRecord": {"id": "1", "label": "record-1"},
				"records": [
					{"id": "1", "label": "record-1"},
					{"id": "2", "label": "record-2"},
					{"id": "1", "label": "record-1"}
				]
			}
		}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("errors = %+v, want none", resp.Errors)
		}

		for _, tc := range []struct {
			query string
			path  string
		}{
			{query: `{ numericRecord(id: "abc") { id } }`, path: "numericRecord"},
			{query: `{ numericBatchRecord(id: "abc") { id } }`, path: "numericBatchRecord"},
		} {
			resp := doGraphQL(t, h, tc.query, nil, nil)
			if len(resp.Errors) != 1 {
				t.Fatalf("%s: errors = %+v, want 1", tc.query, resp.Errors)
			}
			if got := strings.Join(pathStrings(resp.Errors[0].Path), "."); got != tc.path {
				t.Fatalf("%s: path = %s, want %s", tc.query, got, tc.path)
			}
			if resp.Errors[0].Extensions != nil {
				t.Fatalf("%s: extensions = %v, want none", tc.query, resp.Errors[0].Extensions)
			}
			if !strings.Contains(resp.Errors[0].Message, "cannot be parsed as a decimal") {
				t.Fatalf("%s: message = %q, want ID decode error", tc.query, resp.Errors[0].Message)
			}
		}
	})
}
