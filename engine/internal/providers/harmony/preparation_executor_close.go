package harmony

import (
	"context"
	"errors"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
)

func (p *Provider) closeOwnedNativeProcess(ctx context.Context, r contracts.PreparationRecord) (string, error) {
	return p.closeOwnedNativeProcessOn(ctx, r, r.BaseDevice)
}

// Closing the execution source is a live operation: close its UiTest bridge,
// stop the package, close the local launcher, and read the resulting process
// table once. A process that already exited is already closed.
func (p *Provider) closeOwnedNativeProcessOn(ctx context.Context, r contracts.PreparationRecord, carrier contracts.Device) (string, error) {
	if err := p.validateOwnedNativeSource(ctx, r, carrier); err != nil {
		return "", err
	}
	proofs := []string{r.PreparationID}
	if providers.BindingString(r, "harmonyUiTestBackend") == "extension" {
		if resource, ok := preparationResource(r, "harmony_uitest_process"); ok && resource.Status != "closed" {
			proof, err := p.closeUiTestBridgeResourceOn(ctx, r, resource, carrier)
			if err != nil {
				return "", err
			}
			proofs = append(proofs, proof)
		}
	}
	out, err := p.shell(ctx, carrier, []string{"aa", "force-stop", "dev.vilox.mobile"})
	if err != nil && !terminateReceiptComplete(out) {
		return "", err
	}
	proofs = append(proofs, digest.Hash(out))
	if launched(r) {
		proof, err := p.closeNativeSourceLauncher(ctx, r)
		if err != nil {
			return "", err
		}
		proofs = append(proofs, proof)
	}
	rows, err := p.nativeSourceProcessTable(ctx, carrier)
	if err != nil {
		return "", err
	}
	if nativeSourceAppPresent(rows) {
		return "", errors.New("HARMONY_OWNED_RUNNER_PROCESS_STILL_PRESENT")
	}
	if providers.BindingString(r, "harmonyUiTestBackend") == "public-api26" {
		if err := p.confirmPublicUiTestClosed(ctx, r, carrier); err != nil {
			return "", err
		}
	}
	if err := p.verifyDeviceIdentity(ctx, carrier); err != nil {
		return "", err
	}
	return "owned-harmony-executor-bundle-closed:" + strings.Join(proofs, ":"), nil
}

func launched(r contracts.PreparationRecord) bool {
	for _, step := range r.Steps {
		if step.Kind == "launch" && step.State != "planned" {
			return true
		}
	}
	return false
}

func preparationResource(r contracts.PreparationRecord, kind string) (contracts.ResourceClosure, bool) {
	for _, resource := range r.Resources {
		if resource.Kind == kind && resource.OwnerID == r.PreparationID && resource.DeviceID == r.DeviceID {
			return resource, true
		}
	}
	return contracts.ResourceClosure{}, false
}
