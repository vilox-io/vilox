package ios

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

type agentInstallation struct {
	PreparationID string `json:"preparationId"`
	DeviceID      string `json:"deviceId"`
	RequestID     string `json:"requestId"`
	ArtifactHash  string `json:"artifactHash"`
	BundleID      string `json:"bundleId"`
	State         string `json:"state"`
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

func installationOwner(r contracts.PreparationRecord, index int) agentInstallation {
	return agentInstallation{PreparationID: r.PreparationID, DeviceID: r.DeviceID, RequestID: r.Steps[index].StepID,
		ArtifactHash: providers.Parameter(r, "artifactHash"), BundleID: agentBundleID, State: "dispatching"}
}

func (p *Provider) requireAgentInstallReceipt(r contracts.PreparationRecord) error {
	_, err := p.observeAgentInstallReceipt(r)
	return err
}

func (p *Provider) observeAgentInstallReceipt(r contracts.PreparationRecord) (agentInstallation, error) {
	for index, step := range r.Steps {
		if step.Kind != "install_agent" {
			continue
		}
		expected := installationOwner(r, index)
		var receipt agentInstallation
		if readRunnerReceipt(agentInstallPath(p, r), &receipt) != nil || receipt.PreparationID != expected.PreparationID ||
			receipt.DeviceID != expected.DeviceID || receipt.RequestID != expected.RequestID || receipt.ArtifactHash != expected.ArtifactHash ||
			receipt.BundleID != agentBundleID || receipt.State != "installed" || receipt.ToolProof == "" || receipt.InventoryRef == "" || receipt.ObservedAt == "" {
			return receipt, errors.New("IOS_AGENT_INSTALLATION_UNCONFIRMED")
		}
		return receipt, nil
	}
	return agentInstallation{}, errors.New("IOS_AGENT_INSTALLATION_UNCONFIRMED")
}

// Provisioning and the control mailbox have separate lifetimes. Reuse the
// the provisioning of this delivery when the paired device still has the
// Agent. A reinstall can change its container; the hello verifies the running
// Agent and embedded extension bytes before publishing control readiness.
func (p *Provider) VerifyProvisionedIOSAgent(ctx context.Context, control, original contracts.PreparationRecord) (string, error) {
	d := control.BaseDevice
	if original.Kind != "native" || original.State != "completed" || original.PreparationID != d.PreparationID ||
		original.DeviceID != d.DeviceID || original.BaseDevice.PlatformIdentityRef != d.PlatformIdentityRef ||
		providers.Parameter(original, "artifactHash") != providers.Parameter(control, "artifactHash") {
		return "", nil
	}
	receipt, err := p.observeAgentInstallReceipt(original)
	if err != nil {
		return "", err
	}
	udid, _, err := iosTarget(d)
	if err != nil {
		return "", err
	}
	core, err := p.physicalCoreDevice(ctx, udid)
	if err != nil {
		return "", err
	}
	bundle, err := p.physicalAppBundle(ctx, udid, core, agentBundleID)
	if err != nil {
		return "", err
	}
	if current, err := p.physicalCoreDevice(ctx, udid); err != nil || current != core {
		return "", errors.New("IOS_AGENT_INSTALL_DEVICE_CHANGED")
	}
	if bundle == "" || receipt.ToolProof != "devicectl-install:"+core+":"+agentBundleID {
		return "", nil
	}
	return "devicectl-app-inventory:" + core + ":" + bundle, nil
}

func (p *Provider) installAgentDelivery(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	result := providers.PreparationResult{}
	receipt := installationOwner(r, index)
	path := agentInstallPath(p, r)
	if _, err := os.Lstat(path); err == nil {
		return p.reconcileAgentInstallation(r)
	} else if !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	delivery, err := deliveryFromRecord(r)
	if err != nil {
		return result, &providers.PrepareError{Code: err.Error(), BeforeEffect: true, Cause: err}
	}
	root := filepath.Join(providers.PreparationDir(p.Registry, r), "products")
	artifact := filepath.Join(root, filepath.Base(providers.Parameter(r, "artifact")))
	if err = p.validateDelivery(ctx, r.BaseDevice, artifact, delivery); err != nil {
		return result, &providers.PrepareError{Code: err.Error(), BeforeEffect: true, Cause: err}
	}
	bundle, err := deliveryPath(root, componentByRole(delivery, "agent").Path)
	if err != nil {
		return result, &providers.PrepareError{Code: err.Error(), BeforeEffect: true, Cause: err}
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return result, err
	}
	intent, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		// An unknown original install stays unknown. Only a durable completed
		// receipt can reconcile a lost outer reply; never replay the tool.
		return p.reconcileAgentInstallation(r)
	}
	if err != nil {
		return result, err
	}
	_, err = intent.Write(raw)
	err = errors.Join(err, intent.Sync(), intent.Close())
	if err != nil {
		return result, err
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
	receipt.State = "installed"
	receipt.ObservedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err = writeRunnerReceipt(path, receipt); err != nil {
		return result, err
	}
	result.Binding = map[string]any{"iosAgentInstallation": receipt}
	return result, nil
}

func (p *Provider) reconcileAgentInstallation(r contracts.PreparationRecord) (providers.PreparationResult, error) {
	if err := p.requireAgentInstallReceipt(r); err != nil {
		return providers.PreparationResult{}, errors.New("IOS_AGENT_INSTALL_ORIGINAL_REQUEST_UNRESOLVED")
	}
	var receipt agentInstallation
	if err := readRunnerReceipt(agentInstallPath(p, r), &receipt); err != nil {
		return providers.PreparationResult{}, err
	}
	return providers.PreparationResult{Binding: map[string]any{"iosAgentInstallation": receipt}}, nil
}
