package ios

import (
	"archive/zip"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (p *Provider) install(ctx context.Context, d contracts.Device, app, artifact string) (string, error) {
	if !strings.HasSuffix(artifact, ".ipa") {
		return "", errors.New("FROZEN_IPA_REQUIRED")
	}
	dir, e := os.MkdirTemp(p.Registry.Root, "ios-app-")
	if e != nil {
		return "", e
	}
	defer os.RemoveAll(dir)
	archive, e := zip.OpenReader(artifact)
	if e != nil {
		return "", e
	}
	defer archive.Close()
	total := uint64(0)
	bundle := ""
	for _, entry := range archive.File {
		clean := filepath.Clean(entry.Name)
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || entry.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("IPA_ENTRY_OUT_OF_SCOPE")
		}
		total += entry.UncompressedSize64
		if total > 2<<30 {
			return "", errors.New("IPA_UNPACK_BUDGET")
		}
		destination := filepath.Join(dir, clean)
		if entry.FileInfo().IsDir() {
			if e = os.MkdirAll(destination, 0700); e != nil {
				return "", e
			}
			continue
		}
		if e = os.MkdirAll(filepath.Dir(destination), 0700); e != nil {
			return "", e
		}
		reader, e := entry.Open()
		if e != nil {
			return "", e
		}
		file, e := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, entry.Mode().Perm()&0700)
		if e != nil {
			reader.Close()
			return "", e
		}
		_, copyErr := io.Copy(file, io.LimitReader(reader, int64(entry.UncompressedSize64)+1))
		reader.Close()
		closeErr := file.Close()
		if copyErr != nil {
			return "", copyErr
		}
		if closeErr != nil {
			return "", closeErr
		}
		if strings.HasPrefix(clean, "Payload/") && strings.Count(clean, "/") == 2 && strings.HasSuffix(clean, ".app/Info.plist") {
			bundle = filepath.Dir(destination)
		}
	}
	if bundle == "" {
		return "", errors.New("IPA_APP_BUNDLE_MISSING")
	}
	info, e := providers.Run(ctx, providers.Command{Tool: "plutil", Args: []string{"-convert", "json", "-o", "-", filepath.Join(bundle, "Info.plist")}})
	if e != nil {
		return "", e
	}
	var metadata struct {
		ID string `json:"CFBundleIdentifier"`
	}
	if json.Unmarshal(info, &metadata) != nil || metadata.ID != app {
		return "", errors.New("IPA_BUNDLE_ID_MISMATCH")
	}
	identity := strings.TrimPrefix(d.PlatformIdentityRef, "ios:")
	output, e := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devicectl", "device", "install", "app", "--device", identity, bundle, "--json-output", "/dev/stdout"}, Timeout: 2 * time.Minute})
	if e != nil || !strings.Contains(string(output), app) {
		return "", errors.New("IOS_INSTALL_RECEIPT_UNCONFIRMED")
	}
	return "devicectl-install:" + app, nil
}
func (p *Provider) Input(ctx context.Context, d contracts.Device, c contracts.NativeCommand) (contracts.Receipt, error) {
	if c.Operation != "install" && c.Operation != "reset" {
		return p.PlatformProvider.Input(ctx, d, c)
	}
	app, _ := c.Params["app"].(string)
	artifact, _ := c.Params["artifact"].(string)
	r := contracts.Receipt{InputID: c.InputID, PayloadHash: c.PayloadHash, Epoch: c.Epoch, ProviderInstance: c.ProviderInstance, Source: "verified_tool_receipt", At: time.Now().UTC().Format(time.RFC3339Nano)}
	var proof string
	var e error
	if c.Operation == "install" {
		proof, e = p.install(ctx, d, app, artifact)
	} else {
		mode, _ := c.Params["mode"].(string)
		proof, e = p.Reset(ctx, d, providers.ResetRequest{Mode: mode, App: app, Artifact: artifact})
	}
	if e != nil {
		return r, e
	}
	r.Outcome = "native_settled_ok"
	r.TerminalBasis = proof
	return r, nil
}
func (p *Provider) Reset(ctx context.Context, d contracts.Device, r providers.ResetRequest) (string, error) {
	if r.Mode != "reinstall" || r.App == "" || r.Artifact == "" {
		return "", errors.New("IOS_RESET_REINSTALL_REQUIRES_FROZEN_IPA")
	}
	identity := strings.TrimPrefix(d.PlatformIdentityRef, "ios:")
	output, e := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devicectl", "device", "uninstall", "app", "--device", identity, r.App, "--json-output", "/dev/stdout"}, Timeout: time.Minute})
	if e != nil || !strings.Contains(string(output), r.App) {
		return "", errors.New("IOS_UNINSTALL_RECEIPT_UNCONFIRMED")
	}
	proof, e := p.install(ctx, d, r.App, r.Artifact)
	if e != nil {
		return "", e
	}
	return proof + ":keychain-not-cleared", nil
}
