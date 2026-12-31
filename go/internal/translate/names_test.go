package translate

import "testing"

func TestScalarReservedTypeNamesCoverReservedTypesExceptBuiltins(t *testing.T) {
	builtins := map[string]bool{"Int": true, "Float": true, "String": true, "Boolean": true, "ID": true}
	for name := range reservedTypeNames {
		_, inScalar := scalarReservedTypeNames[name]
		if builtins[name] {
			if inScalar {
				t.Errorf("built-in scalar %q is in scalarReservedTypeNames", name)
			}
			continue
		}
		if !inScalar {
			t.Errorf("reserved type name %q is not in scalarReservedTypeNames", name)
		}
	}
	for name, category := range scalarReservedTypeNames {
		reservedCategory, ok := reservedTypeNames[name]
		if !ok {
			t.Errorf("scalar reserved type name %q is not in reservedTypeNames", name)
			continue
		}
		if builtins[name] {
			t.Errorf("built-in scalar %q is in scalarReservedTypeNames", name)
		}
		if category != reservedCategory {
			t.Errorf("scalar reserved category for %q = %q, want %q", name, category, reservedCategory)
		}
	}
	if got := len(scalarReservedTypeNames) + len(builtins); got != len(reservedTypeNames) {
		t.Errorf("scalar reserved names + built-ins = %d, reserved type names = %d", got, len(reservedTypeNames))
	}
}
