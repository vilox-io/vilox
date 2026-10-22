package authority

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestFreshWorkspacePrivacyMasksLiteralInputAuditBeforeAnySecretInjection(t *testing.T) {
	a, _, h := setup(t)
	ctx := context.Background()
	secret := "literal-declared-before-host-2749"
	keys := a.Privacy.Keys
	if err := keys.Set("secret/token", []byte(secret)); err != nil {
		t.Fatal(err)
	}
	var w contracts.Workspace
	_, _ = a.Store.Get(ctx, "workspace", "w", &w)
	w.Policy["secretRefs"] = []string{"keychain:vilox/token"}
	if err := a.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	a.Privacy = privacy.New(keys)
	a.Evidence.Privacy = a.Privacy
	observation, err := a.Observe(ctx, "w", h.HoldID)
	if err != nil {
		t.Fatal(err)
	}
	input, err := a.Input(ctx, "w", h.HoldID, "", "literal-input", "type", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "username"}, "text": secret}, observation.ObsID)
	if err != nil || input.Settlement != "settled_ok" {
		t.Fatal("literal fixture input failed", err)
	}
	raw, _ := json.Marshal(input)
	if bytes.Contains(raw, []byte(secret)) {
		t.Fatal("literal secret persisted in returned input audit")
	}
	var persisted contracts.NativeInput
	_, _ = a.Store.Get(ctx, "input", input.InputID, &persisted)
	raw, _ = json.Marshal(persisted)
	if bytes.Contains(raw, []byte(secret)) {
		t.Fatal("literal secret persisted before scoped dictionary was warmed")
	}
	// The wire value was not changed: the device now displays it, and a fresh
	// observation classifies the non-secure username widget as sensitive.
	after, err := a.Observe(ctx, "w", h.HoldID)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := ResolveSelector(after, map[string]any{"id": "username"})
	if err != nil || !resolved.Complete || len(resolved.Nodes) != 1 || !resolved.Nodes[0].Sensitive || resolved.Nodes[0].Text != "[masked]" {
		t.Fatal("native wire value changed or visible secret was not masked")
	}
}

type revokingKeys struct {
	privacy.KeyStore
	once   sync.Once
	revoke func()
}

func (k *revokingKeys) Get(name string) ([]byte, error) {
	value, err := k.KeyStore.Get(name)
	if name == "secret/token" {
		k.once.Do(k.revoke)
	}
	return value, err
}

func TestInputPolicyRevocationBeforePlannedCommitIsNotAdmittedAndDoesNotPoison(t *testing.T) {
	a, p, h := setup(t)
	ctx := context.Background()
	_ = a.Privacy.Keys.Set("secret/token", []byte("policy-revocation-token-1749"))
	var w contracts.Workspace
	_, _ = a.Store.Get(ctx, "workspace", "w", &w)
	w.Policy["secretRefs"] = []string{"keychain:vilox/token"}
	_ = a.Store.Put(ctx, "workspace", "w", "w", w)
	keys := &revokingKeys{KeyStore: a.Privacy.Keys, revoke: func() {
		w.Policy["secretRefs"] = []string{}
		if err := a.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
			t.Error(err)
		}
	}}
	a.Privacy = privacy.New(keys)
	a.Evidence.Privacy = a.Privacy
	input, err := a.Input(ctx, "w", h.HoldID, "", "revoked-plan", "launch", map[string]any{"app": "dev.vilox.fixture"}, "")
	var denied *Error
	if !errors.As(err, &denied) || denied.Code != "INPUT_POLICY_CHANGED" || !denied.NotAdmitted || input.Settlement != "not_sent" {
		t.Fatal("policy conflict became uncertainty", input.Settlement, err)
	}
	proof, err := p.Journal(ctx, contracts.Device{})
	if err != nil || len(proof.Entries) != 0 {
		t.Fatal("native I/O occurred after permission revocation", err)
	}
	if a.poisoned.Load() || a.Store.DispatchError() != nil {
		t.Fatal("safe policy conflict poisoned host")
	}
	if _, err = a.Input(ctx, "w", h.HoldID, "", "new-policy-plan", "launch", map[string]any{"app": "dev.vilox.fixture"}, ""); err != nil {
		t.Fatal("new valid request blocked after safe conflict", err)
	}
}

func TestInputPolicyRevocationBetweenPlannedAndDispatchingKeepsNotSent(t *testing.T) {
	a, p, h := setup(t)
	ctx := context.Background()
	// This DB trigger makes the inter-commit policy change deterministic without
	// adding a production test hook or performing any native operation.
	_, err := a.Store.DB.Exec(`CREATE TRIGGER revoke_between_input_commits AFTER INSERT ON docs WHEN NEW.kind='input' BEGIN UPDATE docs SET body=json_set(body,'$.policy.secretRefs',json('[]')),revision=revision+1 WHERE kind='workspace' AND id='w'; END;`)
	if err != nil {
		t.Fatal(err)
	}
	input, err := a.Input(ctx, "w", h.HoldID, "", "revoked-dispatch", "launch", map[string]any{"app": "dev.vilox.fixture"}, "")
	var denied *Error
	if !errors.As(err, &denied) || !denied.NotAdmitted || input.Settlement != "not_sent" {
		t.Fatal("failed dispatch guard claimed possible effect", err, input.Settlement)
	}
	var saved contracts.NativeInput
	_, _ = a.Store.Get(ctx, "input", input.InputID, &saved)
	if saved.StudioState != "planned" || saved.Settlement != "not_sent" {
		t.Fatal("original not-sent fact was overwritten")
	}
	d, err := a.Device(ctx, h.DeviceID)
	if err != nil || d.Fenced || d.ActiveInputID != "" {
		t.Fatal("safe policy conflict fenced or claimed input", err)
	}
	proof, err := p.Journal(ctx, contracts.Device{})
	if err != nil || len(proof.Entries) != 0 {
		t.Fatal("native operation escaped second revision guard", err)
	}
	if a.poisoned.Load() || a.Store.DispatchError() != nil {
		t.Fatal("safe second guard conflict poisoned host")
	}
	queried, err := a.Input(ctx, "w", h.HoldID, "", input.InputID, "launch", map[string]any{"app": "dev.vilox.fixture"}, "")
	if err != nil || queried.Settlement != "not_sent" {
		t.Fatal("original ID query retried or lost not_sent state", err)
	}
	observation, err := a.Observe(ctx, "w", h.HoldID)
	if err != nil || !observation.AfterSettled {
		t.Fatal("provably unsent input permanently prevented a stable observation", err)
	}
}

func TestNewSensitivePolicyRejectsOldObservationBeforeInputAudit(t *testing.T) {
	a, provider, hold := setup(t)
	ctx := context.Background()
	old, err := a.Observe(ctx, "w", hold.HoldID)
	if err != nil {
		t.Fatal(err)
	}
	var workspace contracts.Workspace
	_, _ = a.Store.Get(ctx, "workspace", "w", &workspace)
	workspace.Privacy["sensitiveSelectors"] = []any{map[string]any{"id": "username"}}
	if err := a.Store.Put(ctx, "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "username"}, "text": "new-sensitive-value"}
	if _, err := a.Input(ctx, "w", hold.HoldID, "", "old-policy", "type", params, old.ObsID); err == nil || err.Error() != "OBSERVATION_PRIVACY_CHANGED" {
		t.Fatal("old observation admitted under a different privacy policy", err)
	}
	var input contracts.NativeInput
	if _, err := a.Store.Get(ctx, "input", "old-policy", &input); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("rejected input persisted an audit", err)
	}
	proof, err := provider.Journal(ctx, contracts.Device{})
	if err != nil || len(proof.Entries) != 0 {
		t.Fatal("rejected input reached native execution", err)
	}
	current, err := a.Observe(ctx, "w", hold.HoldID)
	if err != nil {
		t.Fatal(err)
	}
	input, err = a.Input(ctx, "w", hold.HoldID, "", "new-policy", "type", params, current.ObsID)
	if err != nil || input.Settlement != "settled_ok" {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(input)
	if bytes.Contains(raw, []byte("new-sensitive-value")) {
		t.Fatal("sensitive input persisted as ordinary audit text")
	}
}

func TestFrozenFunctionalSecretIntersectionDoesNotShrinkCurrentPrivacyDictionary(t *testing.T) {
	a, _, h := setup(t)
	ctx := context.Background()
	refA := "keychain:vilox/allowed"
	refB := "keychain:vilox/new-private"
	_ = a.Privacy.Keys.Set("secret/allowed", []byte("frozen-allowed-7619"))
	_ = a.Privacy.Keys.Set("secret/new-private", []byte("current-private-not-in-frozen-9184"))
	var w contracts.Workspace
	_, _ = a.Store.Get(ctx, "workspace", "w", &w)
	w.Policy["secretRefs"] = []string{refA, refB}
	_ = a.Store.Put(ctx, "workspace", "w", "w", w)
	runID := "run_scope"
	definition := "definition_scope"
	_ = a.Store.Put(ctx, "run", runID, "w", contracts.Run{RunID: runID, WorkspaceID: "w", DefinitionHash: definition, Kind: "regression"})
	_ = a.Store.Put(ctx, "definition", definition, "w", map[string]any{"workspaceId": "w", "config": map[string]any{"workspaceSnapshot": map[string]any{"apps": map[string]string{"android": "dev.vilox.fixture"}, "allowedApps": map[string][]string{}, "secretRefs": []string{refA}}}})
	h.OwnerKind = "run"
	h.OwnerID = runID
	scope, err := a.inputPolicy(ctx, "w", "", h)
	if err != nil {
		t.Fatal(err)
	}
	if !allowsSecret(scope.workspace, refA) || allowsSecret(scope.workspace, refB) {
		t.Fatal("frozen functional intersection was relaxed")
	}
	if bytes.Contains(scope.privacy.Redact([]byte("current-private-not-in-frozen-9184")), []byte("current-private-not-in-frozen-9184")) {
		t.Fatal("privacy context was narrowed to functional frozen refs")
	}
	w.Apps["android"] = "dev.vilox.other"
	_ = a.Store.Put(ctx, "workspace", "w", "w", w)
	scoped, err := a.inputPolicy(ctx, "w", "", h)
	if err != nil {
		t.Fatal(err)
	}
	if scoped.workspace.Apps["android"] == "dev.vilox.fixture" || containsString(scoped.workspace.AllowedApps["android"], "dev.vilox.fixture") {
		t.Fatal("frozen definition revived revoked current App permission")
	}
}

type blockingPrivacyKeys struct {
	privacy.KeyStore
	once             sync.Once
	started, release chan struct{}
}

func (k *blockingPrivacyKeys) Get(name string) ([]byte, error) {
	if name == "secret/token" {
		k.once.Do(func() { close(k.started) })
		<-k.release
	}
	return k.KeyStore.Get(name)
}
func TestKeychainPrivacyLoadingNeverOwnsDeviceLane(t *testing.T) {
	a, p, h := setup(t)
	ctx := context.Background()
	_ = a.Privacy.Keys.Set("secret/token", []byte("blocking-fake-secret-2918"))
	var w contracts.Workspace
	_, _ = a.Store.Get(ctx, "workspace", "w", &w)
	w.Policy["secretRefs"] = []string{"keychain:vilox/token"}
	_ = a.Store.Put(ctx, "workspace", "w", "w", w)
	keys := &blockingPrivacyKeys{KeyStore: a.Privacy.Keys, started: make(chan struct{}), release: make(chan struct{})}
	a.Privacy = privacy.New(keys)
	a.Evidence.Privacy = a.Privacy
	result := make(chan error, 1)
	go func() {
		_, err := a.Input(ctx, "w", h.HoldID, "", "keychain-blocked", "launch", map[string]any{"app": "dev.vilox.fixture"}, "")
		result <- err
	}()
	select {
	case <-keys.started:
	case <-time.After(2 * time.Second):
		t.Fatal("privacy Keychain read not reached")
	}
	bounded, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	_, err := a.Stop(bounded, "w", capturedRecoveryDevice(t, a, bounded, h.DeviceID))
	cancel()
	close(keys.release)
	if err != nil {
		t.Fatal("Stop waited on a Keychain read holding the device lane", err)
	}
	select {
	case err := <-result:
		var denied *Error
		if !errors.As(err, &denied) || !denied.NotAdmitted {
			t.Fatal("input survived the independent stop fence", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked input did not return after Keychain resumed")
	}
	proof, err := p.Journal(ctx, contracts.Device{})
	if err != nil || len(proof.Entries) != 0 {
		t.Fatal("native effect ran after independent Stop", err)
	}
}

func TestAttestationUsesColdWorkspacePrivacyWithoutChangingIdentityOrInput(t *testing.T) {
	a, _, h := setup(t)
	ctx := context.Background()
	if _, err := a.Stop(ctx, "w", capturedRecoveryDevice(t, a, ctx, h.DeviceID)); err != nil {
		t.Fatal(err)
	}
	secret := "cold-attestation-secret-3926"
	_ = a.Privacy.Keys.Set("secret/token", []byte(secret))
	var w contracts.Workspace
	_, _ = a.Store.Get(ctx, "workspace", "w", &w)
	w.Policy["secretRefs"] = []string{"keychain:vilox/token"}
	_ = a.Store.Put(ctx, "workspace", "w", "w", w)
	a.Privacy = privacy.New(a.Privacy.Keys)
	a.Evidence.Privacy = a.Privacy
	before, _ := a.Device(ctx, h.DeviceID)
	result, err := a.Attest(ctx, "w", h.DeviceID, "principal-real-identity", "note "+secret, []string{"saw " + secret})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(result)
	if bytes.Contains(raw, []byte(secret)) || result.Who != "principal-real-identity" || result.DeviceID != h.DeviceID {
		t.Fatal("attestation privacy changed identity or retained plaintext")
	}
	var persisted contracts.Attestation
	_, _ = a.Store.Get(ctx, "attestation", result.AttestationID, &persisted)
	raw, _ = json.Marshal(persisted)
	if bytes.Contains(raw, []byte(secret)) {
		t.Fatal("cold secret persisted in attestation")
	}
	after, _ := a.Device(ctx, h.DeviceID)
	aJSON, _ := json.Marshal(before)
	bJSON, _ := json.Marshal(after)
	if string(aJSON) != string(bJSON) {
		t.Fatal("human metadata changed native ownership/receipt state")
	}
}

func TestAttestationPolicyRaceRollsBackWithoutPoisoning(t *testing.T) {
	a, _, h := setup(t)
	ctx := context.Background()
	if _, err := a.Stop(ctx, "w", capturedRecoveryDevice(t, a, ctx, h.DeviceID)); err != nil {
		t.Fatal(err)
	}
	_ = a.Privacy.Keys.Set("secret/token", []byte("attestation-revocation-6319"))
	var w contracts.Workspace
	_, _ = a.Store.Get(ctx, "workspace", "w", &w)
	w.Policy["secretRefs"] = []string{"keychain:vilox/token"}
	_ = a.Store.Put(ctx, "workspace", "w", "w", w)
	keys := &revokingKeys{KeyStore: a.Privacy.Keys, revoke: func() {
		w.Policy["secretRefs"] = []string{}
		if err := a.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
			t.Error(err)
		}
	}}
	a.Privacy = privacy.New(keys)
	a.Evidence.Privacy = a.Privacy
	if _, err := a.Attest(ctx, "w", h.DeviceID, "principal", "safe note", []string{"observed"}); !errors.Is(err, store.ErrConflict) {
		t.Fatal("policy race was not rejected", err)
	}
	rows, err := a.Store.List(ctx, "attestation", "w")
	if err != nil || len(rows) != 0 {
		t.Fatal("unapproved attestation survived revision conflict", err)
	}
	if a.poisoned.Load() || a.Store.DispatchError() != nil {
		t.Fatal("safe attestation conflict poisoned host")
	}
}
