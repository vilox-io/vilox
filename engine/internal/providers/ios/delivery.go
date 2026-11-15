package ios

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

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
	SignatureMode    string `json:"signatureMode"`
	SignerSHA256     string `json:"signerSHA256"`
	ProfileSHA256    string `json:"profileSHA256"`
}

type agentDelivery struct {
	Format          string              `json:"format"`
	Descriptor      string              `json:"descriptor"`
	SigningState    string              `json:"signingState"`
	SourceSHA256    map[string]string   `json:"sourceSHA256"`
	Components      []deliveryComponent `json:"components"`
	BuildProvenance struct {
		Mode                string `json:"mode"`
		SourceBuildVerified bool   `json:"sourceBuildVerified"`
		SigningIntent       string `json:"signingIntent"`
	} `json:"buildProvenance"`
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
		value.SigningState != "signed" && value.SigningState != "ad-hoc" && value.SigningState != "unsigned" || len(value.SourceSHA256) == 0 {
		return value, errors.New("IOS_AGENT_DELIVERY_REQUIRED")
	}
	for path, hash := range value.SourceSHA256 {
		if _, err := deliveryPath(".", path); err != nil || !deliveryHash.MatchString(hash) {
			return value, errors.New("IOS_DELIVERY_SOURCE_IDENTITY_INVALID")
		}
	}
	provenance := value.BuildProvenance
	if provenance.Mode != "current-source-build" && provenance.Mode != "external-products-source-unverified" ||
		provenance.SourceBuildVerified != (provenance.Mode == "current-source-build") {
		return value, errors.New("IOS_DELIVERY_BUILD_PROVENANCE_INVALID")
	}
	if provenance.SourceBuildVerified {
		if provenance.SigningIntent != "unsigned" && provenance.SigningIntent != "simulator-ad-hoc" ||
			provenance.SigningIntent == "unsigned" && value.SigningState != "unsigned" ||
			provenance.SigningIntent == "simulator-ad-hoc" && value.SigningState != "ad-hoc" {
			return value, errors.New("IOS_DELIVERY_BUILD_PROVENANCE_INVALID")
		}
	} else if provenance.SigningIntent != "external-products" {
		return value, errors.New("IOS_DELIVERY_BUILD_PROVENANCE_INVALID")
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

func (p *Provider) validateDelivery(ctx context.Context, d contracts.Device, artifact string, delivery agentDelivery) error {
	if delivery.SigningState != "signed" && !(d.Kind == "simulator" && delivery.SigningState == "ad-hoc") {
		return errors.New("IOS_AGENT_DELIVERY_SIGNING_PENDING")
	}
	team := ""
	for _, component := range delivery.Components {
		if delivery.SigningState == "signed" && component.SignatureMode != "certificate" ||
			delivery.SigningState == "ad-hoc" && (component.SignatureMode != "ad-hoc" || component.SignerSHA256 != "" || component.ProfileSHA256 != "") {
			return errors.New("IOS_DELIVERY_SIGNATURE_MODE_INVALID")
		}
		bundle, err := deliveryPath(filepath.Dir(artifact), component.Path)
		if err != nil {
			return err
		}
		if err = p.validateBundle(ctx, d, bundle, component.BundleID); err != nil {
			return err
		}
		info, err := p.bundleInfo(ctx, bundle)
		if err != nil {
			return err
		}
		hash, err := providers.ArtifactHash(filepath.Join(bundle, info.Executable))
		if err != nil || hash != component.ExecutableSHA256 {
			return errors.New("IOS_DELIVERY_EXECUTABLE_CHANGED")
		}
		if d.Kind == "physical" {
			actualTeam, err := p.validateDeliverySignature(ctx, d, bundle, component)
			if err != nil {
				return err
			}
			if team != "" && actualTeam != team {
				return errors.New("IOS_DELIVERY_SIGNING_TEAM_MISMATCH")
			}
			team = actualTeam
		} else if component.SignatureMode == "certificate" {
			signer, err := p.deliverySigner(ctx, bundle, "")
			if err != nil || signer != component.SignerSHA256 {
				return errors.New("IOS_DELIVERY_SIGNER_CHANGED")
			}
		}
	}
	return nil
}

type deliveryEntitlements struct {
	AppID        string   `json:"application-identifier"`
	Team         string   `json:"com.apple.developer.team-identifier"`
	Groups       []string `json:"com.apple.security.application-groups"`
	Extensions   []string `json:"com.apple.developer.networking.networkextension"`
	GetTaskAllow bool     `json:"get-task-allow"`
}

func (p *Provider) validateDeliverySignature(ctx context.Context, d contracts.Device, bundle string, component deliveryComponent) (string, error) {
	raw, err := providers.Run(ctx, providers.Command{Tool: p.signTool, Args: []string{"-d", "--entitlements", ":-", bundle}})
	if err != nil {
		return "", errors.New("IOS_DELIVERY_ENTITLEMENTS_UNCONFIRMED")
	}
	converted, err := providers.Run(ctx, providers.Command{Tool: p.plistTool, Args: []string{"-convert", "json", "-o", "-", "-"}, Stdin: raw})
	var entitlements deliveryEntitlements
	if err != nil || contracts.DecodeJSON(converted, &entitlements) != nil || entitlements.Team == "" || entitlements.AppID != entitlements.Team+"."+component.BundleID || !entitlements.GetTaskAllow {
		return "", errors.New("IOS_DELIVERY_ENTITLEMENTS_UNCONFIRMED")
	}
	if component.Role != "automation-test" && !slices.Contains(entitlements.Groups, agentAppGroup) {
		return "", errors.New("IOS_AGENT_APP_GROUP_PROFILE_REQUIRED")
	}
	if (component.Role == "agent" || component.Role == "packet-tunnel") && !slices.Contains(entitlements.Extensions, "packet-tunnel-provider") {
		return "", errors.New("IOS_AGENT_NETWORK_EXTENSION_PROFILE_REQUIRED")
	}
	profile := filepath.Join(bundle, "embedded.mobileprovision")
	profileHash, profileErr := providers.ArtifactHash(profile)
	// An independently signed test bundle may have no embedded profile; its
	// executable signature and signer still participate in the delivery.
	if component.Role != "automation-test" || component.ProfileSHA256 != "" {
		if profileErr != nil || !deliveryHash.MatchString(component.ProfileSHA256) || profileHash != component.ProfileSHA256 {
			return "", errors.New("IOS_DELIVERY_PROFILE_CHANGED")
		}
		profileRaw, err := providers.Run(ctx, providers.Command{Tool: "security", Args: []string{"cms", "-D", "-i", profile}})
		if err != nil {
			return "", errors.New("IOS_DELIVERY_PROFILE_UNCONFIRMED")
		}
		var value struct {
			Devices      []string
			Team         []string
			Entitlements deliveryEntitlements
		}
		// A complete provisioning plist contains Date/Data values that plutil
		// cannot convert to JSON. Extract only the exact typed evidence fields.
		extract := func(field, format string) ([]byte, error) {
			return providers.Run(ctx, providers.Command{Tool: p.plistTool, Args: []string{"-extract", field, format, "-o", "-", "-"}, Stdin: profileRaw})
		}
		expiration, err := extract("ExpirationDate", "raw")
		if err != nil {
			return "", errors.New("IOS_DELIVERY_PROFILE_UNCONFIRMED")
		}
		expiry, expiryErr := time.Parse(time.RFC3339, strings.TrimSpace(string(expiration)))
		for _, item := range []struct {
			field  string
			target any
		}{
			{"ProvisionedDevices", &value.Devices}, {"TeamIdentifier", &value.Team}, {"Entitlements", &value.Entitlements},
		} {
			raw, err := extract(item.field, "json")
			if err != nil || contracts.DecodeJSON(raw, item.target) != nil {
				return "", errors.New("IOS_DELIVERY_PROFILE_UNCONFIRMED")
			}
		}
		certificateXML, err := extract("DeveloperCertificates", "xml1")
		var certificates struct {
			Array struct {
				Data []string `xml:"data"`
			} `xml:"array"`
		}
		if err != nil || xml.Unmarshal(certificateXML, &certificates) != nil {
			return "", errors.New("IOS_DELIVERY_PROFILE_SIGNER_UNCONFIRMED")
		}
		signerAllowed := false
		for _, encoded := range certificates.Array.Data {
			der, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(encoded), ""))
			hash := sha256.Sum256(der)
			signerAllowed = signerAllowed || err == nil && hex.EncodeToString(hash[:]) == component.SignerSHA256
		}
		if !signerAllowed {
			return "", errors.New("IOS_DELIVERY_PROFILE_SIGNER_MISMATCH")
		}
		id, _, targetErr := iosTarget(d)
		if expiryErr != nil || !time.Now().Before(expiry) || targetErr != nil || !slices.Contains(value.Devices, id) ||
			!slices.Contains(value.Team, entitlements.Team) || value.Entitlements.AppID != entitlements.AppID || !value.Entitlements.GetTaskAllow ||
			component.Role != "automation-test" && !slices.Contains(value.Entitlements.Groups, agentAppGroup) ||
			(component.Role == "agent" || component.Role == "packet-tunnel") && !slices.Contains(value.Entitlements.Extensions, "packet-tunnel-provider") {
			return "", errors.New("IOS_DELIVERY_PROFILE_CAPABILITIES_UNCONFIRMED")
		}
	}
	signer, err := p.deliverySigner(ctx, bundle, entitlements.Team)
	if err != nil || signer != component.SignerSHA256 {
		return "", errors.New("IOS_DELIVERY_SIGNER_CHANGED")
	}
	return entitlements.Team, nil
}

func (p *Provider) deliverySigner(ctx context.Context, bundle, expectedTeam string) (string, error) {
	temp, err := os.MkdirTemp("", "vilox-delivery-signer-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(temp)
	prefix := filepath.Join(temp, "certificate")
	if _, err = providers.Run(ctx, providers.Command{Tool: p.signTool, Args: []string{"-d", "--extract-certificates=" + prefix, bundle}}); err != nil {
		return "", err
	}
	certificate, err := os.ReadFile(prefix + "0")
	if err != nil {
		return "", errors.New("IOS_DELIVERY_SIGNER_CHANGED")
	}
	leaf, err := x509.ParseCertificate(certificate)
	if err != nil || expectedTeam != "" && !slices.Contains(leaf.Subject.OrganizationalUnit, expectedTeam) {
		return "", errors.New("IOS_DELIVERY_SIGNING_TEAM_MISMATCH")
	}
	hash := sha256.Sum256(certificate)
	return hex.EncodeToString(hash[:]), nil
}
