package ios

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestInstallHostCARejectsInvalidPEM(t *testing.T) {
	provider := New("xcrun", nil)
	err := provider.InstallHostCA(context.Background(), contracts.Device{}, []byte("not a certificate"))
	if err == nil || err.Error() != "HOST_CA_INVALID" {
		t.Fatalf("expected HOST_CA_INVALID, got %v", err)
	}
}
