package ios

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

const agentBundleID = "dev.vilox.agent"
const packetTunnelBundleID = "dev.vilox.agent.packet-tunnel"
const agentAppGroup = "group.dev.vilox.agent"
const deliveryFormat = "vilox-ios-agent-delivery/v1"

var deliveryHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

type deliveryComponent struct {
	Role             string `json:"role"`
	BundleID         string `json:"bundleId"`
	Path             string `json:"path"`
	ExecutableSHA256 string `json:"executableSHA256"`
	SignerSHA256     string `json:"signerSHA256"`
}

type agentDelivery struct {
	Format       string              `json:"format"`
	Descriptor   string              `json:"descriptor"`
	SourceSHA256 map[string]string   `json:"sourceSHA256"`
	Components   []deliveryComponent `json:"components"`
}

func deliveryPath(root, relative string) (string, error) {
	clean := filepath.Clean(relative)
	if relative == "" || clean != relative || filepath.IsAbs(clean) || clean == "." || clean == ".." || len(clean) > 3 && clean[:3] == "../" {
		return "", errors.New("IOS_DELIVERY_PATH_OUT_OF_SCOPE")
	}
	return filepath.Join(root, clean), nil
}

func readDelivery(artifact string) (agentDelivery, error) {
	var value agentDelivery
	raw, err := os.ReadFile(artifact)
	if err != nil || len(raw) > 1<<20 || contracts.DecodeJSON(raw, &value) != nil ||
		value.Format != deliveryFormat || value.Descriptor == "" || len(value.Components) != 4 ||
		len(value.SourceSHA256) == 0 {
		return value, errors.New("IOS_AGENT_DELIVERY_REQUIRED")
	}
	for path, hash := range value.SourceSHA256 {
		if _, err := deliveryPath(".", path); err != nil || !deliveryHash.MatchString(hash) {
			return value, errors.New("IOS_DELIVERY_SOURCE_IDENTITY_INVALID")
		}
	}
	if _, err := deliveryPath(filepath.Dir(artifact), value.Descriptor); err != nil || filepath.Ext(value.Descriptor) != ".xctestrun" || filepath.Base(value.Descriptor) != value.Descriptor {
		return value, errors.New("IOS_DELIVERY_DESCRIPTOR_INVALID")
	}
	return value, nil
}

// The manifest is the artifact. Both authored Agent products and the hostless
// XCTest graph are frozen together before any device effect.
func (p *Provider) deliveryProducts(ctx context.Context, artifact string) (agentDelivery, string, []providers.ProductEntry, error) {
	delivery, err := readDelivery(artifact)
	if err != nil {
		return delivery, "", nil, err
	}
	root := filepath.Dir(artifact)
	descriptor, _ := deliveryPath(root, delivery.Descriptor)
	document, err := p.readTestRun(ctx, descriptor)
	if err != nil {
		return delivery, "", nil, err
	}
	if err = configureTestRun(document, descriptor, ""); err != nil {
		return delivery, "", nil, err
	}
	// TestProductPlan owns traversal, symlink, size and immutable byte checks.
	paths := []any{descriptor}
	expected := map[string]string{"agent": agentBundleID, "packet-tunnel": packetTunnelBundleID, "runner": runnerBundleID, "automation-test": "dev.vilox.automation"}
	seen := map[string]string{}
	for _, component := range delivery.Components {
		path, pathErr := deliveryPath(root, component.Path)
		if pathErr != nil || expected[component.Role] == "" || expected[component.Role] != component.BundleID || seen[component.Role] != "" || !deliveryHash.MatchString(component.ExecutableSHA256) {
			return delivery, "", nil, errors.New("IOS_DELIVERY_COMPONENT_INVALID")
		}
		seen[component.Role] = path
		paths = append(paths, path)
	}
	if seen["packet-tunnel"] != filepath.Join(seen["agent"], "PlugIns", "ViloxPacketTunnel.appex") ||
		seen["automation-test"] != filepath.Join(seen["runner"], "PlugIns", "ViloxAutomation.xctest") {
		return delivery, "", nil, errors.New("IOS_DELIVERY_EMBED_GRAPH_INVALID")
	}
	// Retain the actual test graph as well; arbitrary declared paths cannot
	// replace the Runner referenced by xcodebuild.
	testEntries, err := providers.TestProductPlan(descriptor, document)
	if err != nil {
		return delivery, "", nil, err
	}
	if _, err = p.runnerProductExecutable(ctx, descriptor, testEntries, componentByRole(delivery, "runner").ExecutableSHA256); err != nil {
		return delivery, "", nil, err
	}
	entries, err := providers.TestProductPlan(artifact, map[string]any{"DependentProductPaths": paths})
	return delivery, descriptor, entries, err
}

func componentByRole(delivery agentDelivery, role string) deliveryComponent {
	for _, component := range delivery.Components {
		if component.Role == role {
			return component
		}
	}
	return deliveryComponent{}
}

// The delivery manifest fixes which files the Runner and Agent bundle contain.
// Signature, entitlement, ABI and platform admission belong to the platform
// installer; its failure is returned as the install result.
func (p *Provider) validateDelivery(ctx context.Context, artifact string, delivery agentDelivery) error {
	for _, component := range delivery.Components {
		bundle, err := deliveryPath(filepath.Dir(artifact), component.Path)
		if err != nil {
			return err
		}
		info, err := p.bundleInfo(ctx, bundle)
		if err != nil {
			return err
		}
		if info.ID != component.BundleID {
			return errors.New("IOS_DELIVERY_COMPONENT_CHANGED")
		}
		hash, err := providers.ArtifactHash(filepath.Join(bundle, info.Executable))
		if err != nil || hash != component.ExecutableSHA256 {
			return errors.New("IOS_DELIVERY_EXECUTABLE_CHANGED")
		}
	}
	return nil
}
