package ios

import (
	"archive/zip"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const runnerBundleID = "dev.vilox.automation.xctrunner"
const runnerAppName = "ViloxAutomation-Runner.app"

type bundleInfo struct {
	ID         string `json:"CFBundleIdentifier"`
	Executable string `json:"CFBundleExecutable"`
}

func (p *Provider) bundleInfo(ctx context.Context, bundle string) (bundleInfo, error) {
	var info bundleInfo
	raw, err := providers.Run(ctx, providers.Command{Tool: p.plistTool, Args: []string{"-convert", "json", "-o", "-", filepath.Join(bundle, "Info.plist")}})
	if err != nil || contracts.DecodeJSON(raw, &info) != nil || info.ID == "" || info.Executable == "" || info.Executable == "." || info.Executable == ".." || filepath.Base(info.Executable) != info.Executable || strings.ContainsAny(info.Executable, "\\\x00\r\n") {
		return info, errors.New("invalid iOS bundle metadata")
	}
	return info, nil
}

// The platform installer owns ordinary application admission. Its development
// installer and simctl already reject bad signatures, ABIs and platform slices,
// so preflighting them here duplicates the same decision with a worse error.
// Keep only the checks Vilox itself needs before handing bytes to the tool.
func (p *Provider) validateInstallBundle(ctx context.Context, d contracts.Device, bundle, expectedID string) error {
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
	return nil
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
	return p.validateInstallBundle(ctx, d, bundle, app)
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
			return "", errors.New("invalid iOS Runner product")
		}
		hash, err := providers.ArtifactHash(filepath.Join(bundle, info.Executable))
		if err != nil || hash != digest {
			return "", errors.New("iOS Runner product does not match the delivery")
		}
		executable = info.Executable
	}
	if executable == "" {
		return "", errors.New("invalid iOS Runner product")
	}
	return executable, nil
}
