package ios

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

type agentInstallation struct {
	PreparationID string `json:"preparationId"`
	DeviceID      string `json:"deviceId"`
	ArtifactHash  string `json:"artifactHash"`
	BundleID      string `json:"bundleId"`
	ToolProof     string `json:"toolProof,omitempty"`
	InventoryRef  string `json:"inventoryRef,omitempty"`
	ObservedAt    string `json:"observedAt,omitempty"`
}

func deliveryFromRecord(r contracts.PreparationRecord) (agentDelivery, error) {
	var delivery agentDelivery
	raw, err := json.Marshal(r.Parameters["iosAgentDelivery"])
	if err != nil || contracts.DecodeJSON(raw, &delivery) != nil || delivery.Format != deliveryFormat {
		return delivery, errors.New("IOS_AGENT_DELIVERY_PLAN_REQUIRED")
	}
	return delivery, nil
}

func deliveryIdentityFromRecord(r contracts.PreparationRecord) map[string]string {
	delivery, _ := deliveryFromRecord(r)
	agent, provider := componentByRole(delivery, "agent"), componentByRole(delivery, "packet-tunnel")
	return map[string]string{
		"agentBundleId": agent.BundleID, "providerBundleId": provider.BundleID,
		"agentExecutableSHA256": agent.ExecutableSHA256, "providerExecutableSHA256": provider.ExecutableSHA256,
		"agentSignerSHA256": agent.SignerSHA256, "providerSignerSHA256": provider.SignerSHA256,
	}
}

func agentInstallPath(p *Provider, r contracts.PreparationRecord) string {
	return filepath.Join(providers.PreparationDir(p.Registry, r), "agent-install.json")
}

func installationOwner(r contracts.PreparationRecord) agentInstallation {
	return agentInstallation{PreparationID: r.PreparationID, DeviceID: r.DeviceID,
		ArtifactHash: providers.Parameter(r, "artifactHash"), BundleID: agentBundleID}
}

// The pairing preparation installs the Agent it was planned with. An older
// preparation's receipt is not evidence for the current bytes, so do not reuse
// it; the platform install reports its own result.
func (p *Provider) VerifyProvisionedIOSAgent(context.Context, contracts.PreparationRecord, contracts.PreparationRecord) (string, error) {
	return "", nil
}

func (p *Provider) installAgentDelivery(ctx context.Context, r contracts.PreparationRecord, _ int) (providers.PreparationResult, error) {
	result := providers.PreparationResult{}
	receipt := installationOwner(r)
	path := agentInstallPath(p, r)
	delivery, err := deliveryFromRecord(r)
	if err != nil {
		return result, &providers.PrepareError{Code: err.Error(), BeforeEffect: true, Cause: err}
	}
	root := filepath.Join(providers.PreparationDir(p.Registry, r), "products")
	artifact := filepath.Join(root, filepath.Base(providers.Parameter(r, "artifact")))
	if err = p.validateDelivery(ctx, artifact, delivery); err != nil {
		return result, &providers.PrepareError{Code: err.Error(), BeforeEffect: true, Cause: err}
	}
	bundle, err := deliveryPath(root, componentByRole(delivery, "agent").Path)
	if err != nil {
		return result, &providers.PrepareError{Code: err.Error(), BeforeEffect: true, Cause: err}
	}
	receipt.ToolProof, err = p.installBundle(ctx, r.BaseDevice, agentBundleID, bundle, providers.Run)
	if err != nil {
		return result, err
	}
	// Deployment is explicit and its inventory observation is independently
	// required before launching the existing control Runner.
	if r.BaseDevice.Kind == "physical" {
		id, _, err := iosTarget(r.BaseDevice)
		if err != nil {
			return result, err
		}
		core, err := p.physicalCoreDevice(ctx, id)
		if err != nil {
			return result, err
		}
		installed, err := p.physicalAppBundle(ctx, id, core, agentBundleID)
		if err != nil || installed == "" {
			return result, errors.New("IOS_AGENT_INSTALLED_INVENTORY_UNCONFIRMED")
		}
		if current, err := p.physicalCoreDevice(ctx, id); err != nil || current != core {
			return result, errors.New("IOS_AGENT_INSTALL_DEVICE_CHANGED")
		}
		receipt.InventoryRef = "devicectl-app-inventory:" + core + ":" + installed
	} else {
		installed, err := p.simulator(ctx, r.BaseDevice, "get_app_container", agentBundleID, "app")
		if err != nil {
			return result, err
		}
		receipt.InventoryRef = string(installed)
	}
	receipt.ObservedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err = writeRunnerReceipt(path, receipt); err != nil {
		return result, err
	}
	result.Binding = map[string]any{"iosAgentInstallation": receipt}
	return result, nil
}
