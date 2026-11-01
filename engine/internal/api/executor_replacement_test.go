package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	testdevice "dev.vilox/engine/internal/testsupport/device"
)

type replacementAPIProvider struct {
	*testdevice.Provider
	retired, prepared int
	lost              bool
}

func (p *replacementAPIProvider) PlanPreparation(_ context.Context, r contracts.PreparationRecord, prep providers.Preparation) (contracts.PreparationRecord, error) {
	hash, err := providers.ArtifactHash(prep.Artifact)
	r.Parameters["artifactHash"] = hash
	providers.AddStep(&r, "launch", "android_native_process", "native_launcher")
	return r, err
}
func (p *replacementAPIProvider) ExecutePreparation(ctx context.Context, r contracts.PreparationRecord, i int) (providers.PreparationResult, error) {
	p.prepared++
	result, err := p.Provider.ExecutePreparation(ctx, r, i)
	result.Resources = providers.FinishedResources(r, i, "api-fixture-receipt", true)
	return result, err
}
func (p *replacementAPIProvider) PlanExecutorReplacement(_ context.Context, r contracts.PreparationRecord, id string) (providers.ExecutorReplacementScope, error) {
	return providers.ExecutorReplacementScope{Device: r.BaseDevice, Hardware: r.BaseDevice.PlatformIdentityRef, PreparationID: r.PreparationID, ReplacementID: id, PackageID: "dev.vilox.mobile", UserID: "0"}, nil
}
func (p *replacementAPIProvider) RetireExecutor(context.Context, providers.ExecutorReplacementScope) (providers.ExecutorRetirement, error) {
	p.retired++
	if p.lost {
		return providers.ExecutorRetirement{}, errors.New("lost official reply")
	}
	return providers.ExecutorRetirement{Terminal: true, Proof: "api-fixture-package-retired"}, nil
}
func (p *replacementAPIProvider) InspectExecutorRetirement(context.Context, providers.ExecutorReplacementScope) (providers.ExecutorRetirement, error) {
	if p.lost {
		return providers.ExecutorRetirement{}, errors.New("original job pending")
	}
	return providers.ExecutorRetirement{Terminal: true, Proof: "api-fixture-package-retired"}, nil
}
func TestExecutorReplacementRPCUsesOfficialDesktopIdentityAndOriginalRequestLedger(t *testing.T) {
	s, token := testAPI(t)
	ctx := context.Background()
	ws := contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{}}
	if err := s.Store.Put(ctx, "workspace", "w", "w", ws); err != nil {
		t.Fatal(err)
	}
	base, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = base.Close() })
	p := &replacementAPIProvider{Provider: base}
	s.Authority = authority.New(s.Store, s.Evidence, []providers.Provider{p})
	if _, err = s.Authority.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = s.Authority.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(t.TempDir(), "mobile.apk")
	os.WriteFile(artifact, []byte("fixture-signed-APK"), 0600)
	old, err := s.Authority.Prepare(ctx, "fake-device", providers.Preparation{WorkspaceID: "w", Artifact: artifact})
	if err != nil {
		t.Fatal(err)
	}
	p.prepared = 0
	params := map[string]any{"replacementId": "replacement-http", "deviceId": old.Device.DeviceID, "preparationId": old.Device.PreparationID, "artifact": artifact}
	status, response := request(t, s, token, "device.executorReplacement.plan", "w", client.RequestID(), params)
	if status != 200 || response.Error.Code != "" {
		t.Fatal(status, response.Error)
	}
	principal, err := s.Auth.Authenticate(ctx, "Bearer "+token)
	if err != nil {
		t.Fatal(err)
	}
	result, ok := response.Result.(map[string]any)
	if !ok || result["principalId"] != principal.ID {
		t.Fatal(response.Result, principal.ID)
	}
	program, err := s.Auth.Client(ctx, "program", "program", []string{"view", "policy.admin"})
	if err != nil {
		t.Fatal(err)
	}
	status, response = request(t, s, program, "device.executorReplacement.execute", "w", client.RequestID(), map[string]any{"replacementId": "replacement-http"})
	if status != 403 || response.Error.Code == "" || p.retired != 0 {
		t.Fatal(status, response.Error, p.retired)
	}
	p.lost = true
	originalID := client.RequestID()
	params = map[string]any{"replacementId": "replacement-http"}
	status, response = request(t, s, token, "device.executorReplacement.execute", "w", originalID, params)
	if status != 200 || response.Error.Code != "" {
		t.Fatal(status, response.Error)
	}
	if response.Result.(map[string]any)["state"] != "unknown" {
		t.Fatal(response.Result)
	}
	request(t, s, token, "device.executorReplacement.execute", "w", originalID, params)
	if p.retired != 1 || p.prepared != 0 {
		t.Fatal("original request replayed", p.retired, p.prepared)
	}
	p.lost = false
	status, response = request(t, s, token, "device.executorReplacement.get", "w", client.RequestID(), params)
	if status != 200 || response.Error.Code != "" || response.Result.(map[string]any)["state"] != "retired" || p.prepared != 0 {
		t.Fatal(status, response)
	}
	status, response = request(t, s, token, "device.executorReplacement.execute", "w", client.RequestID(), params)
	if status != 200 || response.Error.Code != "" || response.Result.(map[string]any)["state"] != "completed" || p.retired != 1 || p.prepared != 1 {
		t.Fatal(status, response, p.retired, p.prepared)
	}
}
