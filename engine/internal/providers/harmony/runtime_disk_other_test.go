//go:build !darwin

package harmony

import "testing"

func TestDurableRuntimeDiskIdentityIsExplicitlyUnsupported(t *testing.T) {
	if identity, err := runtimeDiskIdentity(nil); err == nil || identity.Valid() || err.Error() != "HARMONY_VM_DURABLE_SOURCE_UNSUPPORTED" {
		t.Fatal(identity, err)
	}
}
