package ios

import (
	"archive/zip"
	"context"
	"crypto/x509"
	"debug/macho"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const runnerBundleID = "dev.vilox.automation.xctrunner"
const runnerAppName = "ViloxAutomation-Runner.app"

type bundleInfo struct {
	ID         string   `json:"CFBundleIdentifier"`
	Executable string   `json:"CFBundleExecutable"`
	Platforms  []string `json:"CFBundleSupportedPlatforms"`
	Platform   string   `json:"DTPlatformName"`
}

func (p *Provider) bundleInfo(ctx context.Context, bundle string) (bundleInfo, error) {
	var info bundleInfo
	raw, err := providers.Run(ctx, providers.Command{Tool: p.plistTool, Args: []string{"-convert", "json", "-o", "-", filepath.Join(bundle, "Info.plist")}})
	if err != nil || contracts.DecodeJSON(raw, &info) != nil || info.ID == "" || info.Executable == "" || info.Executable == "." || info.Executable == ".." || filepath.Base(info.Executable) != info.Executable || strings.ContainsAny(info.Executable, "\\\x00\r\n") {
		return info, errors.New("IOS_BUNDLE_METADATA_UNCONFIRMED")
	}
	return info, nil
}

func machoPlatform(file *macho.File, kind string) (string, error) {
	expected := uint32(2)
	if kind == "simulator" {
		expected = 7
	} else if kind != "physical" {
		return "", errors.New("IOS_TARGET_KIND_REQUIRED")
	}
	platformFound := false
	for _, load := range file.Loads {
		raw := load.Raw()
		if len(raw) < 8 {
			return "", errors.New("IOS_MACHO_LOAD_INVALID")
		}
		if file.ByteOrder.Uint32(raw[:4]) == 0x32 {
			if len(raw) < 24 || platformFound || file.ByteOrder.Uint32(raw[8:12]) != expected {
				return "", errors.New("IOS_ARTIFACT_PLATFORM_MISMATCH")
			}
			platformFound = true
		}
	}
	if !platformFound {
		return "", errors.New("IOS_MACHO_PLATFORM_REQUIRED")
	}
	return machoArchitecture(file)
}

func machoArchitecture(file *macho.File) (string, error) {
	switch file.Cpu {
	case macho.CpuArm64:
		if file.SubCpu&0x00ffffff == 2 {
			return "arm64e", nil
		}
		if file.SubCpu&0x00ffffff <= 1 {
			return "arm64", nil
		}
		return "", errors.New("IOS_MACHO_ABI_UNSUPPORTED")
	case macho.CpuAmd64:
		return "x86_64", nil
	default:
		return "", errors.New("IOS_MACHO_ABI_UNSUPPORTED")
	}
}

type machoImage struct {
	file   *macho.File
	offset int64
}

func openMachOImages(path string) ([]machoImage, func(), error) {
	fat, err := macho.OpenFat(path)
	if err == nil {
		images := make([]machoImage, 0, len(fat.Arches))
		for _, arch := range fat.Arches {
			images = append(images, machoImage{file: arch.File, offset: int64(arch.Offset)})
		}
		return images, func() { _ = fat.Close() }, nil
	}
	if !errors.Is(err, macho.ErrNotFat) {
		return nil, nil, errors.New("IOS_MACHO_INVALID")
	}
	thin, err := macho.Open(path)
	if err != nil {
		return nil, nil, errors.New("IOS_MACHO_INVALID")
	}
	return []machoImage{{file: thin}}, func() { _ = thin.Close() }, nil
}

func validateMachO(path, kind string, architectures []string) error {
	if len(architectures) == 0 {
		return errors.New("IOS_TARGET_ABI_UNCONFIRMED")
	}
	images, closeImages, err := openMachOImages(path)
	if err != nil {
		return err
	}
	defer closeImages()
	matched := false
	for _, image := range images {
		abi, err := machoPlatform(image.file, kind)
		if err != nil {
			return err
		}
		for _, target := range architectures {
			if abi == target {
				matched = true
			}
		}
	}
	if !matched {
		return errors.New("IOS_ARTIFACT_ABI_MISMATCH")
	}
	return nil
}

func validateBundleMachORole(path, bundle string) error {
	var expected macho.Type
	switch filepath.Ext(bundle) {
	case ".app", ".appex":
		expected = macho.TypeExec
	case ".xctest":
		expected = macho.TypeBundle
	default:
		return nil // Other embedded frameworks and dylibs have their own code roles.
	}
	return validateMachORole(path, expected)
}

func validateMachORole(path string, expected macho.Type) error {
	images, closeImages, err := openMachOImages(path)
	if err != nil {
		return err
	}
	defer closeImages()
	for _, image := range images {
		if image.file.Type != expected {
			return errors.New("IOS_BUNDLE_MACHO_ROLE_MISMATCH")
		}
	}
	return nil
}

func (p *Provider) validateBundle(ctx context.Context, d contracts.Device, bundle, expectedID string) error {
	if d.Kind != "physical" && d.Kind != "simulator" {
		return errors.New("IOS_TARGET_KIND_REQUIRED")
	}
	info, err := p.bundleInfo(ctx, bundle)
	if err != nil {
		return err
	}
	if expectedID != "" && info.ID != expectedID {
		return errors.New("IPA_BUNDLE_ID_MISMATCH")
	}
	platform, sdk := "iPhoneOS", "iphoneos"
	if d.Kind == "simulator" {
		platform, sdk = "iPhoneSimulator", "iphonesimulator"
	}
	if len(info.Platforms) != 1 || info.Platforms[0] != platform || info.Platform != "" && info.Platform != sdk {
		return errors.New("IOS_ARTIFACT_PLATFORM_MISMATCH")
	}
	if err := validateMachO(filepath.Join(bundle, info.Executable), d.Kind, d.Architectures); err != nil {
		return err
	}
	if err := validateBundleMachORole(filepath.Join(bundle, info.Executable), bundle); err != nil {
		return err
	}
	if _, err := providers.Run(ctx, providers.Command{Tool: p.signTool, Args: []string{"--verify", "--deep", "--strict", bundle}}); err != nil {
		if d.Kind == "simulator" {
			return errors.New("IOS_SIMULATOR_SIGNATURE_UNVERIFIED")
		}
		return errors.New("IOS_DEVELOPMENT_SIGNATURE_UNVERIFIED")
	}
	if filepath.Ext(bundle) == ".xctest" {
		claims, _, err := p.deliveryEntitlementClaims(ctx, bundle)
		if err != nil {
			return err
		}
		if len(claims) != 0 {
			return errors.New("IOS_XCTEST_PROCESS_ENTITLEMENTS_FORBIDDEN")
		}
		if _, err := os.Lstat(filepath.Join(bundle, "embedded.mobileprovision")); !os.IsNotExist(err) {
			return errors.New("IOS_XCTEST_PROCESS_PROFILE_FORBIDDEN")
		}
	}
	if d.Kind == "physical" {
		certificateDir, err := os.MkdirTemp("", "vilox-signature-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(certificateDir)
		prefix := filepath.Join(certificateDir, "certificate")
		if _, err = providers.Run(ctx, providers.Command{Tool: p.signTool, Args: []string{"-d", "--extract-certificates=" + prefix, bundle}}); err != nil {
			return errors.New("IOS_DEVELOPMENT_SIGNATURE_REQUIRED")
		}
		der, err := os.ReadFile(prefix + "0")
		if err != nil {
			return errors.New("IOS_DEVELOPMENT_SIGNATURE_REQUIRED")
		}
		certificate, err := x509.ParseCertificate(der)
		if err != nil || len(certificate.Subject.OrganizationalUnit) == 0 || time.Now().Before(certificate.NotBefore) || time.Now().After(certificate.NotAfter) {
			return errors.New("IOS_DEVELOPMENT_SIGNATURE_UNVERIFIED")
		}
		codeSigning := false
		for _, usage := range certificate.ExtKeyUsage {
			if usage == x509.ExtKeyUsageCodeSigning {
				codeSigning = true
			}
		}
		if !codeSigning {
			return errors.New("IOS_DEVELOPMENT_SIGNATURE_REQUIRED")
		}
		if strings.HasSuffix(bundle, ".app") {
			if stat, err := os.Stat(filepath.Join(bundle, "embedded.mobileprovision")); err != nil || !stat.Mode().IsRegular() {
				return errors.New("IOS_DEVELOPMENT_PROFILE_REQUIRED")
			}
		}
	}
	return nil
}

func (p *Provider) validateTestProducts(ctx context.Context, d contracts.Device, descriptor string, entries []providers.ProductEntry) (string, error) {
	seen := map[string]bool{}
	runnerHash := ""
	runnerPath, testPath := "", ""
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Path, "/Info.plist") {
			continue
		}
		bundle := filepath.Join(filepath.Dir(descriptor), filepath.Dir(entry.Path))
		name := filepath.Base(bundle)
		expected := ""
		switch name {
		case "ViloxAutomation-Runner.app":
			expected = runnerBundleID
		case "ViloxAutomation.xctest":
			expected = "dev.vilox.automation"
		default:
			if strings.HasSuffix(name, ".app") || strings.HasSuffix(name, ".xctest") {
				return "", errors.New("IOS_RUNNER_ONLY_TEST_PRODUCT_REQUIRED")
			}
			continue
		}
		if seen[name] {
			return "", errors.New("IOS_TEST_PRODUCT_AMBIGUOUS")
		}
		seen[name] = true
		if err := p.validateBundle(ctx, d, bundle, expected); err != nil {
			return "", err
		}
		if name == "ViloxAutomation-Runner.app" {
			runnerPath = bundle
			info, _ := p.bundleInfo(ctx, bundle)
			var err error
			runnerHash, err = providers.ArtifactHash(filepath.Join(bundle, info.Executable))
			if err != nil {
				return "", err
			}
		} else {
			testPath = bundle
		}
	}
	if len(seen) != 2 || runnerHash == "" {
		return "", errors.New("IOS_TEST_PRODUCT_GRAPH_INCOMPLETE")
	}
	if testPath != filepath.Join(runnerPath, "PlugIns", "ViloxAutomation.xctest") {
		return "", errors.New("IOS_RUNNER_EMBEDDED_TEST_REQUIRED")
	}
	runnerSignature, err := p.deliverySignatureIdentity(ctx, runnerPath)
	if err != nil {
		return "", err
	}
	testSignature, err := p.deliverySignatureIdentity(ctx, testPath)
	if err != nil {
		return "", err
	}
	if runnerSignature != testSignature {
		return "", errors.New("IOS_XCTEST_RUNNER_SIGNER_MISMATCH")
	}
	return runnerHash, nil
}

func unpackIPA(artifact string) (string, func(), error) {
	if filepath.Ext(artifact) != ".ipa" {
		return "", func() {}, errors.New("FROZEN_IPA_REQUIRED")
	}
	dir, err := os.MkdirTemp("", "vilox-ipa-")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	archive, err := zip.OpenReader(artifact)
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	defer archive.Close()
	var total uint64
	bundle := ""
	for _, entry := range archive.File {
		clean := filepath.Clean(entry.Name)
		if filepath.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || entry.Mode()&os.ModeSymlink != 0 {
			cleanup()
			return "", func() {}, errors.New("IPA_ENTRY_OUT_OF_SCOPE")
		}
		if entry.UncompressedSize64 > 2<<30 || total > 2<<30-entry.UncompressedSize64 {
			cleanup()
			return "", func() {}, errors.New("IPA_UNPACK_BUDGET")
		}
		total += entry.UncompressedSize64
		destination := filepath.Join(dir, clean)
		if entry.FileInfo().IsDir() {
			err = os.MkdirAll(destination, 0700)
		} else {
			if err = os.MkdirAll(filepath.Dir(destination), 0700); err == nil {
				var reader io.ReadCloser
				reader, err = entry.Open()
				if err == nil {
					var output *os.File
					output, err = os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, entry.Mode().Perm()&0700)
					if err == nil {
						var copied int64
						copied, err = io.Copy(output, io.LimitReader(reader, int64(entry.UncompressedSize64)+1))
						if err == nil && copied != int64(entry.UncompressedSize64) {
							err = errors.New("IPA_ENTRY_SIZE_MISMATCH")
						}
						closeErr := output.Close()
						if err == nil {
							err = closeErr
						}
					}
					reader.Close()
				}
			}
		}
		if err != nil {
			cleanup()
			return "", func() {}, err
		}
		if strings.HasPrefix(clean, "Payload/") && strings.Count(clean, "/") == 2 && strings.HasSuffix(clean, ".app/Info.plist") {
			if bundle != "" {
				cleanup()
				return "", func() {}, errors.New("IPA_APP_BUNDLE_AMBIGUOUS")
			}
			bundle = filepath.Dir(destination)
		}
	}
	if bundle == "" {
		cleanup()
		return "", func() {}, errors.New("IPA_APP_BUNDLE_MISSING")
	}
	return bundle, cleanup, nil
}

// Artifact admission calls this before persisting an install/reset intent.
func (p *Provider) ValidateInstallArtifact(ctx context.Context, d contracts.Device, app, artifact string) error {
	if _, _, err := iosTarget(d); err != nil {
		return err
	}
	bundle, cleanup, err := unpackIPA(artifact)
	if err != nil {
		return err
	}
	defer cleanup()
	return p.validateBundle(ctx, d, bundle, app)
}

func (p *Provider) runnerProductExecutable(ctx context.Context, descriptor string, entries []providers.ProductEntry, digest string) (string, error) {
	executable := ""
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Path, "/"+runnerAppName+"/Info.plist") {
			continue
		}
		bundle := filepath.Join(filepath.Dir(descriptor), filepath.Dir(entry.Path))
		info, err := p.bundleInfo(ctx, bundle)
		if err != nil || info.ID != runnerBundleID || executable != "" {
			return "", errors.New("IOS_RUNNER_PRODUCT_UNCONFIRMED")
		}
		hash, err := providers.ArtifactHash(filepath.Join(bundle, info.Executable))
		if err != nil || hash != digest {
			return "", errors.New("IOS_RUNNER_PRODUCT_CHANGED")
		}
		executable = info.Executable
	}
	if executable == "" {
		return "", errors.New("IOS_RUNNER_PRODUCT_UNCONFIRMED")
	}
	return executable, nil
}
