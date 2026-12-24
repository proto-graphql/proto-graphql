package graphqlconnect

import "testing"

func TestNewSubgraphStoresDefinitionWithoutValidation(t *testing.T) {
	const invalid = `{"version": 0,`
	got := NewSubgraph(invalid)
	if got == nil {
		t.Fatal("NewSubgraph() = nil")
	}
	if got.definition != invalid {
		t.Errorf("definition = %q, want %q", got.definition, invalid)
	}
}
