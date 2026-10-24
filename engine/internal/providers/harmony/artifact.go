package harmony

import (
	"archive/zip"
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
	"strconv"
	"strings"
)

// HAP bytecode is shared across physical and simulated runtimes. Packaged
// native libraries and the manifest's minimum OS/API still constrain targets.
func (p *Provider) ValidateInstallArtifact(ctx context.Context, d contracts.Device, app, artifact string) error {
	m, err := hapMetadata(artifact)
	if err != nil || m.App.BundleName != app {
		return errors.New("FROZEN_HAP_BUNDLE_ID_MISMATCH")
	}
	if err = p.verifyDeviceIdentity(ctx, d); err != nil {
		return err
	}
	if m.App.MinAPIVersion < 1 {
		return errors.New("HAP_MIN_API_UNCONFIRMED")
	}
	api, err := p.targetAPI(ctx, d)
	if err != nil {
		return err
	}
	var raw []byte
	minimum := m.App.MinAPIVersion
	// Harmony distribution SDK encodes X.Y.Z * 1000 + OpenHarmony API.
	if minimum >= 1000000 {
		if m.App.CompileSDKType != "HarmonyOS" {
			return errors.New("HAP_SDK_TYPE_UNCONFIRMED")
		}
		raw, err = p.shell(ctx, d, []string{"param", "get", "const.product.os.dist.apiversion"})
		dist, e := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil || e != nil || dist < 1 {
			return errors.New("HARMONY_TARGET_DISTRIBUTION_UNCONFIRMED")
		}
		if dist < minimum/1000 {
			return errors.New("HAP_MIN_DISTRIBUTION_NOT_SUPPORTED")
		}
		minimum %= 1000
		if minimum < 1 {
			return errors.New("HAP_MIN_API_UNCONFIRMED")
		}
	}
	if api < minimum {
		return errors.New("HAP_MIN_API_NOT_SUPPORTED")
	}
	z, err := zip.OpenReader(artifact)
	if err != nil {
		return err
	}
	defer z.Close()
	abis := map[string]bool{}
	for _, entry := range z.File {
		parts := strings.Split(entry.Name, "/")
		if len(parts) >= 3 && parts[0] == "libs" && strings.HasSuffix(entry.Name, ".so") {
			abis[parts[1]] = true
		}
	}
	if len(abis) > 0 {
		raw, err = p.shell(ctx, d, []string{"param", "get", "const.product.cpu.abilist"})
		if err != nil {
			return errors.New("HARMONY_TARGET_ABI_UNCONFIRMED")
		}
		matched := false
		for _, abi := range strings.FieldsFunc(strings.TrimSpace(string(raw)), func(r rune) bool { return r == ',' || r == ' ' }) {
			if abis[abi] {
				matched = true
			}
		}
		if !matched {
			return errors.New("HAP_TARGET_ABI_MISMATCH")
		}
	}
	return nil
}

func (p *Provider) targetAPI(ctx context.Context, d contracts.Device) (int, error) {
	raw, err := p.shell(ctx, d, []string{"param", "get", "const.ohos.apiversion"})
	api, parseErr := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || parseErr != nil || api < 1 {
		return 0, errors.New("HARMONY_TARGET_API_UNCONFIRMED")
	}
	return api, nil
}
