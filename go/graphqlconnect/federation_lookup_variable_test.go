package graphqlconnect_test

import "testing"

func TestAutomaticLookupCustomScalarVariable(t *testing.T) {
	svc := newTestFederationService()
	h := buildFederationHandler(t, svc, nil)
	for _, value := range []any{"7", 7} {
		resp := doGraphQL(t, h, `query($id: Int64!) {
			ownerById(id: $id) { id label }
		}`, map[string]any{"id": value}, nil)
		assertJSONData(t, resp, `{"ownerById": {"id": "7", "label": "owner-7"}}`)
		if len(resp.Errors) != 0 {
			t.Fatalf("variable %v: errors = %+v, want none", value, resp.Errors)
		}
	}
}
