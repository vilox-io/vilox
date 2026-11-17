package ios

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"debug/macho"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"reflect"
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
		if provenance.SigningIntent != "unsigned" && provenance.SigningIntent != "simulator-ad-hoc" && provenance.SigningIntent != "physical-certificate" ||
			provenance.SigningIntent == "unsigned" && value.SigningState != "unsigned" ||
			provenance.SigningIntent == "physical-certificate" && value.SigningState != "signed" ||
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
	team, signer := "", ""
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
		expectedType := macho.TypeExec
		if component.Role == "automation-test" {
			expectedType = macho.TypeBundle
		}
		if err := validateMachORole(filepath.Join(bundle, info.Executable), expectedType); err != nil {
			return err
		}
		hash, err := providers.ArtifactHash(filepath.Join(bundle, info.Executable))
		if err != nil || hash != component.ExecutableSHA256 {
			return errors.New("IOS_DELIVERY_EXECUTABLE_CHANGED")
		}
		actual, err := p.validateDeliverySignature(ctx, d, bundle, component)
		if err != nil {
			return err
		}
		if delivery.SigningState == "signed" {
			if team != "" && actual.team != team {
				return errors.New("IOS_DELIVERY_SIGNING_TEAM_MISMATCH")
			}
			if signer != "" && actual.signer != signer {
				return errors.New("IOS_DELIVERY_SIGNER_MISMATCH")
			}
			team, signer = actual.team, actual.signer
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

// Empty output after successful extraction means the code makes no entitlement
// claims. Libraries must not acquire the Runner process's capabilities.
func (p *Provider) deliveryEntitlementClaims(ctx context.Context, bundle string) (map[string]any, deliveryEntitlements, error) {
	var entitlements deliveryEntitlements
	info, err := p.bundleInfo(ctx, bundle)
	if err != nil {
		return nil, entitlements, err
	}
	images, closeImages, err := openMachOImages(filepath.Join(bundle, info.Executable))
	if err != nil {
		return nil, entitlements, err
	}
	defer closeImages()
	var claims map[string]any
	for _, image := range images {
		architecture, err := machoArchitecture(image.file)
		if err != nil {
			return nil, entitlements, err
		}
		raw, err := providers.Run(ctx, providers.Command{Tool: p.signTool, Args: []string{"-d", "--architecture", architecture, "--entitlements", ":-", bundle}})
		if err != nil {
			return nil, entitlements, errors.New("IOS_DELIVERY_ENTITLEMENTS_UNCONFIRMED")
		}
		actual := map[string]any{}
		if len(strings.TrimSpace(string(raw))) != 0 {
			converted, err := providers.Run(ctx, providers.Command{Tool: p.plistTool, Args: []string{"-convert", "json", "-o", "-", "-"}, Stdin: raw})
			if err != nil || contracts.DecodeJSON(converted, &actual) != nil || actual == nil || contracts.DecodeJSON(converted, &entitlements) != nil {
				return nil, entitlements, errors.New("IOS_DELIVERY_ENTITLEMENTS_UNCONFIRMED")
			}
		}
		if claims != nil && !reflect.DeepEqual(claims, actual) {
			return nil, entitlements, errors.New("IOS_MACHO_SLICE_ENTITLEMENTS_MISMATCH")
		}
		claims = actual
	}
	return claims, entitlements, nil
}

func (p *Provider) validateDeliverySignature(ctx context.Context, d contracts.Device, bundle string, component deliveryComponent) (deliverySignatureIdentity, error) {
	identity, err := p.deliverySignatureIdentity(ctx, bundle)
	if err != nil {
		return identity, err
	}
	if identity.adHoc != (component.SignatureMode == "ad-hoc") || identity.signer != component.SignerSHA256 {
		return identity, errors.New("IOS_DELIVERY_SIGNER_CHANGED")
	}
	claims, entitlements, err := p.deliveryEntitlementClaims(ctx, bundle)
	if err != nil {
		return identity, err
	}
	if component.Role == "automation-test" {
		if len(claims) != 0 || component.ProfileSHA256 != "" {
			return identity, errors.New("IOS_XCTEST_PROCESS_ENTITLEMENTS_FORBIDDEN")
		}
		if _, err := os.Lstat(filepath.Join(bundle, "embedded.mobileprovision")); !os.IsNotExist(err) {
			return identity, errors.New("IOS_XCTEST_PROCESS_PROFILE_FORBIDDEN")
		}
		return identity, nil
	}
	if len(entitlements.Groups) != 1 || entitlements.Groups[0] != agentAppGroup {
		return identity, errors.New("IOS_AGENT_APP_GROUP_PROFILE_REQUIRED")
	}
	if component.Role == "agent" || component.Role == "packet-tunnel" {
		if len(entitlements.Extensions) != 1 || entitlements.Extensions[0] != "packet-tunnel-provider" {
			return identity, errors.New("IOS_AGENT_NETWORK_EXTENSION_PROFILE_REQUIRED")
		}
	} else if len(entitlements.Extensions) != 0 {
		return identity, errors.New("IOS_RUNNER_NETWORK_EXTENSION_ENTITLEMENT_FORBIDDEN")
	}
	if d.Kind == "simulator" {
		if component.ProfileSHA256 != "" {
			return identity, errors.New("IOS_SIMULATOR_PHONE_PROFILE_FORBIDDEN")
		}
		if _, err := os.Lstat(filepath.Join(bundle, "embedded.mobileprovision")); !os.IsNotExist(err) {
			return identity, errors.New("IOS_SIMULATOR_PHONE_PROFILE_FORBIDDEN")
		}
		return identity, nil
	}
	if identity.adHoc || entitlements.Team != identity.team || entitlements.AppID != identity.team+"."+component.BundleID || !entitlements.GetTaskAllow {
		return identity, errors.New("IOS_DELIVERY_ENTITLEMENTS_UNCONFIRMED")
	}
	profile := filepath.Join(bundle, "embedded.mobileprovision")
	profileHash, profileErr := providers.ArtifactHash(profile)
	if profileErr != nil || !deliveryHash.MatchString(component.ProfileSHA256) || profileHash != component.ProfileSHA256 {
		return identity, errors.New("IOS_DELIVERY_PROFILE_CHANGED")
	}
	profileRaw, err := providers.Run(ctx, providers.Command{Tool: "security", Args: []string{"cms", "-D", "-i", profile}})
	if err != nil {
		return identity, errors.New("IOS_DELIVERY_PROFILE_UNCONFIRMED")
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
		return identity, errors.New("IOS_DELIVERY_PROFILE_UNCONFIRMED")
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
			return identity, errors.New("IOS_DELIVERY_PROFILE_UNCONFIRMED")
		}
	}
	certificateXML, err := extract("DeveloperCertificates", "xml1")
	var certificates struct {
		Array struct {
			Data []string `xml:"data"`
		} `xml:"array"`
	}
	if err != nil || xml.Unmarshal(certificateXML, &certificates) != nil {
		return identity, errors.New("IOS_DELIVERY_PROFILE_SIGNER_UNCONFIRMED")
	}
	signerAllowed := false
	for _, encoded := range certificates.Array.Data {
		der, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(encoded), ""))
		hash := sha256.Sum256(der)
		signerAllowed = signerAllowed || err == nil && hex.EncodeToString(hash[:]) == component.SignerSHA256
	}
	if !signerAllowed {
		return identity, errors.New("IOS_DELIVERY_PROFILE_SIGNER_MISMATCH")
	}
	id, _, targetErr := iosTarget(d)
	if expiryErr != nil || !time.Now().Before(expiry) || targetErr != nil || !slices.Contains(value.Devices, id) ||
		!slices.Contains(value.Team, entitlements.Team) || value.Entitlements.AppID != entitlements.AppID || !value.Entitlements.GetTaskAllow ||
		!slices.Contains(value.Entitlements.Groups, agentAppGroup) ||
		(component.Role == "agent" || component.Role == "packet-tunnel") && !slices.Contains(value.Entitlements.Extensions, "packet-tunnel-provider") {
		return identity, errors.New("IOS_DELIVERY_PROFILE_CAPABILITIES_UNCONFIRMED")
	}
	return identity, nil
}

func (p *Provider) deliverySigner(ctx context.Context, bundle, architecture string) (string, string, error) {
	temp, err := os.MkdirTemp("", "vilox-delivery-signer-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(temp)
	prefix := filepath.Join(temp, "certificate")
	if _, err = providers.Run(ctx, providers.Command{Tool: p.signTool, Args: []string{"-d", "--architecture", architecture, "--extract-certificates=" + prefix, bundle}}); err != nil {
		return "", "", err
	}
	certificate, err := os.ReadFile(prefix + "0")
	if err != nil {
		return "", "", errors.New("IOS_DELIVERY_SIGNER_CHANGED")
	}
	leaf, err := x509.ParseCertificate(certificate)
	if err != nil || len(leaf.Subject.OrganizationalUnit) != 1 || leaf.Subject.OrganizationalUnit[0] == "" {
		return "", "", errors.New("IOS_DELIVERY_SIGNING_TEAM_MISMATCH")
	}
	hash := sha256.Sum256(certificate)
	return hex.EncodeToString(hash[:]), leaf.Subject.OrganizationalUnit[0], nil
}

// CodeDirectory is part of the actual signed Mach-O, not manifest metadata.
// Verify every primary/alternate directory in every architecture against the
// certificate extracted by codesign after its normal integrity verification.
type deliverySignatureIdentity struct {
	signer string
	team   string
	adHoc  bool
}

func (p *Provider) deliverySignatureIdentity(ctx context.Context, bundle string) (deliverySignatureIdentity, error) {
	var identity deliverySignatureIdentity
	info, err := p.bundleInfo(ctx, bundle)
	if err != nil {
		return identity, err
	}
	path := filepath.Join(bundle, info.Executable)
	images, closeImages, err := openMachOImages(path)
	if err != nil {
		return identity, err
	}
	defer closeImages()
	input, err := os.Open(path)
	if err != nil {
		return identity, err
	}
	defer input.Close()
	stat, err := input.Stat()
	if err != nil {
		return identity, err
	}
	invalid := errors.New("IOS_CODE_DIRECTORY_IDENTITY_UNCONFIRMED")
	read := func(offset int64, size int) ([]byte, error) {
		if offset < 0 || offset > stat.Size() || int64(size) > stat.Size()-offset {
			return nil, invalid
		}
		data := make([]byte, size)
		_, err := input.ReadAt(data, offset)
		return data, err
	}
	initialized := false
	for _, image := range images {
		var imageIdentity deliverySignatureIdentity
		imageInitialized := false
		var signatureOffset int64
		var signatureSize uint32
		for _, load := range image.file.Loads {
			raw := load.Raw()
			if len(raw) < 8 {
				return identity, invalid
			}
			if image.file.ByteOrder.Uint32(raw[:4]) != 0x1d {
				continue
			}
			if len(raw) != 16 || signatureSize != 0 {
				return identity, invalid
			}
			signatureOffset = image.offset + int64(image.file.ByteOrder.Uint32(raw[8:12]))
			signatureSize = image.file.ByteOrder.Uint32(raw[12:16])
		}
		if signatureSize < 12 {
			return identity, invalid
		}
		header, err := read(signatureOffset, 12)
		if err != nil || binary.BigEndian.Uint32(header[:4]) != 0xfade0cc0 {
			return identity, invalid
		}
		length, count := binary.BigEndian.Uint32(header[4:8]), binary.BigEndian.Uint32(header[8:12])
		if length > signatureSize || length < 12 || count > (length-12)/8 || signatureOffset > stat.Size()-int64(length) {
			return identity, invalid
		}
		primary := false
		for index := uint32(0); index < count; index++ {
			entry, err := read(signatureOffset+12+int64(index)*8, 8)
			if err != nil {
				return identity, invalid
			}
			slot, offset := binary.BigEndian.Uint32(entry[:4]), binary.BigEndian.Uint32(entry[4:8])
			if slot != 0 && (slot < 0x1000 || slot >= 0x1005) {
				continue
			}
			if slot == 0 {
				if primary {
					return identity, invalid
				}
				primary = true
			}
			if offset < 12+count*8 || offset > length || length-offset < 52 {
				return identity, invalid
			}
			directory, err := read(signatureOffset+int64(offset), 52)
			if err != nil || binary.BigEndian.Uint32(directory[:4]) != 0xfade0c02 {
				return identity, invalid
			}
			directoryLength := binary.BigEndian.Uint32(directory[4:8])
			if directoryLength < 52 || directoryLength > length-offset || binary.BigEndian.Uint32(directory[8:12]) < 0x20200 {
				return identity, invalid
			}
			adHoc := binary.BigEndian.Uint32(directory[12:16])&2 != 0
			if !imageInitialized {
				imageIdentity.adHoc = adHoc
				if !adHoc {
					architecture, err := machoArchitecture(image.file)
					if err != nil {
						return identity, err
					}
					imageIdentity.signer, imageIdentity.team, err = p.deliverySigner(ctx, bundle, architecture)
					if err != nil {
						return identity, err
					}
				}
				if initialized && imageIdentity != identity {
					return identity, errors.New("IOS_MACHO_SLICE_SIGNER_MISMATCH")
				}
				identity, initialized, imageInitialized = imageIdentity, true, true
			}
			if adHoc != identity.adHoc {
				return identity, invalid
			}
			teamOffset := binary.BigEndian.Uint32(directory[48:52])
			if adHoc {
				if teamOffset != 0 {
					return identity, invalid
				}
			} else {
				if teamOffset < 52 || teamOffset > directoryLength || uint64(len(identity.team))+1 > uint64(directoryLength-teamOffset) {
					return identity, invalid
				}
				team, err := read(signatureOffset+int64(offset)+int64(teamOffset), len(identity.team)+1)
				if err != nil || string(team) != identity.team+"\x00" {
					return identity, invalid
				}
			}
		}
		if !primary {
			return identity, invalid
		}
	}
	if !initialized {
		return identity, invalid
	}
	return identity, nil
}
