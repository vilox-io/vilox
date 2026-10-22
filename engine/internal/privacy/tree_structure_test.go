package privacy

import (
	"dev.vilox/engine/internal/contracts"
	"testing"
)

func TestDeclaredTreeStructureIsProtocolIdentityOnlyOnTypedObservation(t *testing.T) {
	keys := NewMemoryKeys()
	if err := keys.Set("secret/structure", []byte("hierarchical")); err != nil {
		t.Fatal(err)
	}
	w := workspacePolicy("w")
	w.Policy["secretRefs"] = []string{"keychain:vilox/structure"}
	pc, err := New(keys).ForWorkspace(w)
	if err != nil {
		t.Fatal(err)
	}
	for _, structure := range []string{"hierarchical", "flat"} {
		value := pc.RedactValue(contracts.Observation{TreeStructure: structure}).(map[string]any)
		if value["treeStructure"] != structure {
			t.Fatal("typed capture structure changed", value)
		}
	}
	data := pc.RedactValue(map[string]any{"treeStructure": "hierarchical"}).(map[string]any)
	if data["treeStructure"] != "[redacted]" {
		t.Fatal("business data gained a protocol exemption", data)
	}
}
