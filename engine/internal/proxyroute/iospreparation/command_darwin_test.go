//go:build darwin

package iospreparation

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var realComponent string

func TestMain(m *testing.M) {
	code := func() int {
		dir, e := os.MkdirTemp("", "vilox-ios-preferences-build-")
		if e != nil {
			fmt.Fprintln(os.Stderr, e)
			return 1
		}
		defer os.RemoveAll(dir)
		realComponent = filepath.Join(dir, "ProxyPreferences")
		cmd := exec.Command("/usr/bin/swiftc", "ProxyPreferences.swift", "-o", realComponent)
		if out, e := cmd.CombinedOutput(); e != nil {
			fmt.Fprintf(os.Stderr, "component compile: %s %v\n", out, e)
			return 1
		}
		return m.Run()
	}()
	os.Exit(code)
}

func invokeComponent(t *testing.T, op, path string, in, out any) {
	t.Helper()
	args := []string{op}
	if path != "" {
		args = append(args, path)
	}
	b, _ := json.Marshal(in)
	cmd := exec.Command(realComponent, args...)
	if in != nil {
		cmd.Stdin = bytes.NewReader(b)
	}
	result, e := cmd.CombinedOutput()
	if e != nil {
		t.Fatalf("component %s: %v %s", op, e, result)
	}
	if out != nil {
		if e = json.Unmarshal(result, out); e != nil {
			t.Fatalf("decode %s: %v %s", op, e, result)
		}
	}
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }

func requirePrivateFixtureReopens(t *testing.T, path string, want Snapshot) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		t.Fatal("fixture must publish a regular 0600 file", info, err)
	}
	var reopened Snapshot
	invokeComponent(t, "fixture-read", path, nil, &reopened)
	if !frozenEqual(reopened, want) {
		t.Fatal("new component process could not reopen the complete persisted fixture", reopened, want)
	}
	t.Log("private fixture persisted with mode 0600 and reopened by a new component process")
}

// Only this test adapter dispatches to the private temporary plist route.
type fixtureCommand struct{ Command }

func (fixtureCommand) SystemAuthorizationRequired() bool { return false }

func realFixture(t *testing.T) (fixtureCommand, string, string) {
	t.Helper()
	dir := t.TempDir()
	prefs := filepath.Join(dir, "preferences.plist")
	var initReceipt SwapReceipt
	invokeComponent(t, "fixture-init", prefs, snapshotFixture(), &initReceipt)
	if initReceipt.Outcome != "applied" {
		t.Fatal(initReceipt)
	}
	requirePrivateFixtureReopens(t, prefs, snapshotFixture())
	log := filepath.Join(dir, "calls.log")
	wrapper := filepath.Join(dir, "fixture-adapter")
	script := "#!/bin/sh\nset -eu\nprintf '%s\\n' \"$1\" >> " + shQuote(log) + "\ncase \"$1\" in\nread|swap) exec " + shQuote(realComponent) + " \"fixture-$1\" " + shQuote(prefs) + ";;\nqr) exec " + shQuote(realComponent) + " qr;;\n*) exit 71;;\nesac\n"
	if e := os.WriteFile(wrapper, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	return fixtureCommand{Command{Executable: wrapper}}, prefs, log
}

func TestRealSystemConfigurationReadOnlyAndQR(t *testing.T) {
	c := Command{Executable: realComponent}
	before, e := c.Read(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if before.HostID == "" || before.SetID == "" || len(before.Services) == 0 {
		t.Fatal(before)
	}
	for _, s := range before.Services {
		if s.ID == "" || !json.Valid(s.Proxies) || !json.Valid(s.AppliedProxies) {
			t.Fatal(s)
		}
	}
	url := "https://prepare.example.invalid/exact-plan?token=fixture"
	png, e := c.QRCode(ctx, url)
	if e != nil {
		t.Fatal(e)
	}
	decode := exec.Command("/usr/bin/swift", "testdata/CheckQR.swift")
	decode.Stdin = bytes.NewReader(png)
	decoded, e := decode.CombinedOutput()
	if e != nil || strings.TrimSpace(string(decoded)) != url {
		t.Fatalf("QR decode: %s %v", decoded, e)
	}
	after, e := c.Read(ctx)
	if e != nil || !frozenEqual(before, after) {
		t.Fatal("read/QR changed real proxy configuration", e)
	}
	if dir := os.Getenv("IOS_PREPARATION_EVIDENCE"); dir != "" {
		for name, v := range map[string]any{"system-before.json": before, "system-after.json": after} {
			b, _ := json.MarshalIndent(v, "", "  ")
			if e = os.WriteFile(filepath.Join(dir, name), b, 0600); e != nil {
				t.Fatal(e)
			}
		}
		if e = os.WriteFile(filepath.Join(dir, "preparation-qr.png"), png, 0600); e != nil {
			t.Fatal(e)
		}
	}
}

func TestRealPrivatePreferencesTransactionCASAndRestore(t *testing.T) {
	c, prefs, log := realFixture(t)
	m, e := New(filepath.Join(t.TempDir(), "lease"), c, hooks())
	if e != nil {
		t.Fatal(e)
	}
	req := testRequest(t)
	r := plan(t, m, req)
	configured, e := m.Apply(ctx, r.Plan.ID, auth(r))
	if e != nil || !configured.ProxyVerified {
		t.Fatal(configured, e)
	}
	if configured.Readback == nil {
		t.Fatal("configured readback missing")
	}
	requirePrivateFixtureReopens(t, prefs, *configured.Readback)
	// Exercise the same Swift transaction against the old snapshot. The CAS
	// rejection runs under a POSIX lock on a PRIVATE temp file. The authorized
	// SystemConfiguration write path is not executed by this fixture.
	var rejected SwapReceipt
	invokeComponent(t, "fixture-swap", prefs, Swap{Expected: r.Plan.Original, Changes: r.Plan.Changes}, &rejected)
	if rejected.Outcome != "rejected" || rejected.Code != "SC_PREFERENCES_CAS_CONFLICT" {
		t.Fatal(rejected)
	}
	closed, e := m.Close(ctx, r.Plan.ID)
	if e != nil || !closed.RestoreVerified {
		t.Fatal(closed, e)
	}
	requirePrivateFixtureReopens(t, prefs, r.Plan.Original)
	data, e := os.ReadFile(log)
	if e != nil || strings.Count(string(data), "swap\n") != 2 {
		t.Fatal("unexpected writes", string(data), e)
	}
	if dir := os.Getenv("IOS_PREPARATION_EVIDENCE"); dir != "" {
		b, _ := json.MarshalIndent(map[string]any{"planned": r, "configured": configured, "closed": closed, "staleCAS": rejected}, "", "  ")
		if e = os.WriteFile(filepath.Join(dir, "private-file-lifecycle.json"), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
}

func TestRealCommandExternalRewriteAndLostReceipt(t *testing.T) {
	c, prefs, log := realFixture(t)
	m, _ := New(filepath.Join(t.TempDir(), "lease"), c, hooks())
	r := plan(t, m, testRequest(t))
	if _, e := m.Apply(ctx, r.Plan.ID, auth(r)); e != nil {
		t.Fatal(e)
	}
	s, e := c.Read(ctx)
	if e != nil {
		t.Fatal(e)
	}
	s.Services[0].Proxies = json.RawMessage(`{"HTTPProxy":"external","HTTPEnable":1,"HTTPPort":4444}`)
	invokeComponent(t, "fixture-init", prefs, s, nil)
	requirePrivateFixtureReopens(t, prefs, s)
	if _, e = m.Close(ctx, r.Plan.ID); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	b, _ := os.ReadFile(log)
	if strings.Count(string(b), "swap\n") != 1 {
		t.Fatal("external rewrite overwritten", string(b))
	}
	// A real process commits its private preferences then loses its stdout.
	c2, prefs2, log2 := realFixture(t)
	script, _ := os.ReadFile(c2.Executable)
	script = []byte(strings.Replace(string(script), "read|swap)", "read)", 1))
	script = []byte(strings.Replace(string(script), "qr)", "swap) "+shQuote(realComponent)+" fixture-swap "+shQuote(prefs2)+" > "+shQuote(prefs2+".receipt")+"; exit 70;;\nqr)", 1))
	if e = os.WriteFile(c2.Executable, script, 0700); e != nil {
		t.Fatal(e)
	}
	m2, _ := New(filepath.Join(t.TempDir(), "lease"), c2, hooks())
	r2 := plan(t, m2, testRequest(t))
	if _, e = m2.Apply(ctx, r2.Plan.ID, auth(r2)); !errors.Is(e, ErrUnknown) {
		t.Fatal(e)
	}
	if _, e = m2.Apply(ctx, r2.Plan.ID, auth(r2)); e != nil {
		t.Fatal(e)
	}
	verified, e := m2.Verify(ctx, r2.Plan.ID)
	if e != nil || !verified.ProxyVerified {
		t.Fatal(verified, e)
	}
	if verified.Readback == nil {
		t.Fatal("lost-receipt readback missing")
	}
	requirePrivateFixtureReopens(t, prefs2, *verified.Readback)
	b, _ = os.ReadFile(log2)
	if strings.Count(string(b), "swap\n") != 1 {
		t.Fatal("lost receipt replayed", string(b))
	}
}

func TestRealPhysicalProfileMaterials(t *testing.T) {
	c := Command{Executable: realComponent}
	m, _ := New(filepath.Join(t.TempDir(), "lease"), c, hooks())
	req := testRequest(t)
	req.Binding.RuntimeKind = "physical"
	req.Binding.ProxyAddress = "192.0.2.10:54321"
	req.ServiceIDs = nil
	req.DeliveryURL = "https://prepare.example.invalid/approved/physical-plan"
	r := plan(t, m, req)
	materials, e := m.Materials(ctx, r.Plan.ID)
	if e != nil {
		t.Fatal(e)
	}
	if len(materials.QRPNG) == 0 || materials.Installed || materials.TrustVerified {
		t.Fatal(materials)
	}
	if dir := os.Getenv("IOS_PREPARATION_EVIDENCE"); dir != "" {
		b, _ := json.MarshalIndent(r, "", "  ")
		if e = os.WriteFile(filepath.Join(dir, "physical-plan.json"), b, 0600); e != nil {
			t.Fatal(e)
		}
		for name, b := range map[string][]byte{"capture.mobileconfig": materials.Profile, "guide.html": []byte(materials.GuideHTML), "ca.cer": materials.CADER, "physical-qr.png": materials.QRPNG} {
			if e = os.WriteFile(filepath.Join(dir, name), b, 0600); e != nil {
				t.Fatal(e)
			}
		}
	}
}

// This only reads the actual Mac. Matching policy transitions are covered by
// isolated state fixtures, never by changing this machine's existing proxy.
func TestRealPrimaryRouteAndScopedInterfaceReadOnly(t *testing.T) {
	c := Command{Executable: realComponent}
	before, e := c.Read(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if !primaryRoutesValid(before) {
		t.Fatal("real per-family route/index facts unavailable", before.PrimaryRoutes, before.PrimaryServices)
	}
	var effective map[string]json.RawMessage
	if e = json.Unmarshal(before.EffectiveProxies, &effective); e != nil {
		t.Fatal(e)
	}
	var scoped map[string]json.RawMessage
	if e = json.Unmarshal(effective["__SCOPED__"], &scoped); e != nil {
		t.Skip("actual host has no scoped proxy sample", e)
	}
	for _, route := range before.PrimaryRoutes {
		if len(scoped[route.Interface]) == 0 {
			t.Fatal("actual primary interface lacks its scoped policy", route)
		}
	}
	after, e := c.Read(ctx)
	if e != nil || !frozenEqual(before, after) {
		t.Fatal("read-only route inspection changed system configuration", e)
	}
	if dir := os.Getenv("IOS_PREPARATION_EVIDENCE"); dir != "" {
		b, _ := json.MarshalIndent(before, "", "  ")
		if e = os.WriteFile(filepath.Join(dir, "system-primary-routes.json"), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
}
