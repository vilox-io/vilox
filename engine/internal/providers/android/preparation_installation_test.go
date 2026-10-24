package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (f preparationFixture) replan(t *testing.T) (contracts.PreparationRecord, error) {
	t.Helper()
	r := f.record
	r.Parameters, r.BindingProof, r.Steps, r.Resources = map[string]any{}, map[string]any{}, nil, nil
	return f.provider.PlanPreparation(context.Background(), r, providers.Preparation{Artifact: f.artifact, WorkspaceID: r.WorkspaceID})
}

func TestPreparationInstallsOnlyWhenFrozenAPKIsMissingOrDifferent(t *testing.T) {
	for _, state := range []string{"missing", "same", "different", "unreadable", "split APK", "invalid path", "invalid hash"} {
		t.Run(state, func(t *testing.T) {
			f := newPreparationFixture(t)
			if state != "missing" {
				f.mark(t, "installed")
			}
			switch state {
			case "different":
				if err := os.WriteFile(filepath.Join(f.root, "hash"), []byte(strings.Repeat("d", 64)), 0600); err != nil {
					t.Fatal(err)
				}
			case "unreadable":
				f.mark(t, "path-error")
			case "split APK", "invalid path":
				path := "package:" + testAPKPath + "\npackage:/data/app/split.apk\n"
				if state == "invalid path" {
					path = "package:/data/app/../other/base.apk\n"
				}
				if err := os.WriteFile(filepath.Join(f.root, "path-output"), []byte(path), 0600); err != nil {
					t.Fatal(err)
				}
			case "invalid hash":
				if err := os.WriteFile(filepath.Join(f.root, "hash"), []byte("incomplete"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			plan, err := f.replan(t)
			if state == "unreadable" || state == "split APK" || state == "invalid path" || state == "invalid hash" {
				if err == nil || len(plan.Steps) != 0 {
					t.Fatal("failed installed-package read became an installation", err, plan.Steps)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			kinds := map[string]bool{}
			for _, step := range plan.Steps {
				kinds[step.Kind] = true
			}
			for _, kind := range []string{"install_create", "install_write", "install_commit"} {
				if kinds[kind] != (state != "same") {
					t.Fatal("incorrect installation plan", state, plan.Steps)
				}
			}
			if kinds["verify_installation"] != (state == "same") {
				t.Fatal("existing package verification missing or mixed with installation", plan.Steps)
			}
			for _, resource := range plan.Resources {
				if resource.Kind == "package_install_session" && state == "same" {
					t.Fatal("existing package acquired an installer resource")
				}
			}
			if effects := f.read(t, "effects"); effects != "" {
				t.Fatal("planning mutated the device", effects)
			}
		})
	}
}

func TestPreparationUsesAndClosesExistingAPKWithoutInstallerReceipt(t *testing.T) {
	f := newPreparationFixture(t)
	f.mark(t, "installed")
	plan, err := f.replan(t)
	if err != nil {
		t.Fatal(err)
	}
	f.record = plan
	for i, step := range f.record.Steps {
		if step.Kind == "native_connect" {
			server := nativePreparationEndpoint(t, f.record, true)
			f.provider.DialAgent = func(context.Context, contracts.Device, string) (*providers.Agent, error) {
				return providers.NewAgent(server.URL)
			}
		}
		f.execute(t, i)
	}
	if providers.BindingString(f.record, "installSessionId") != "" || providers.BindingString(f.record, "installCommitReceipt") != "" || providers.BindingString(f.record, "installedArtifactHash") != providers.Parameter(f.record, "artifactHash") {
		t.Fatal("existing artifact was not verified independently of installation", f.record.BindingProof)
	}
	resource := contracts.ResourceClosure{OwnerID: f.record.PreparationID, DeviceID: f.record.DeviceID, Kind: "android_native_process"}
	if proof, err := f.provider.ClosePreparationResource(context.Background(), f.record, resource); err != nil || proof == "" {
		t.Fatal("owned process could not close without reinstalling", proof, err)
	}
	effects := f.read(t, "effects")
	for _, effect := range []string{"create\n", "write\n", "commit\n", "abandon\n"} {
		if strings.Contains(effects, effect) {
			t.Fatal("reusing the APK dispatched an installer mutation", effects)
		}
	}
	if strings.Count(effects, "bootstrap\n") != 1 || strings.Count(effects, "stop\n") != 1 {
		t.Fatal("connection or process cleanup was skipped", effects)
	}
}

func TestExistingAPKMustStillMatchWhenPreparationExecutes(t *testing.T) {
	f := newPreparationFixture(t)
	f.mark(t, "installed")
	plan, err := f.replan(t)
	if err != nil {
		t.Fatal(err)
	}
	f.record = plan
	f.execute(t, 0)
	if err := os.WriteFile(filepath.Join(f.root, "hash"), []byte(strings.Repeat("d", 64)), 0600); err != nil {
		t.Fatal(err)
	}
	if f.record.Steps[1].Kind != "verify_installation" {
		t.Fatal(f.record.Steps)
	}
	if _, err := f.provider.ExecutePreparation(context.Background(), f.record, 1); err == nil {
		t.Fatal("package replacement between planning and dispatch was accepted")
	}
	if effects := f.read(t, "effects"); effects != "" {
		t.Fatal("changed package triggered installation or bootstrap", effects)
	}
	resource := contracts.ResourceClosure{OwnerID: f.record.PreparationID, DeviceID: f.record.DeviceID, Kind: "android_native_process"}
	if proof, err := f.provider.ClosePreparationResource(context.Background(), f.record, resource); err == nil || proof != "" {
		t.Fatal("failed artifact verification granted process ownership", proof, err)
	}
}

func TestPreparationRechecksFrozenPackageAndSignerBeforeBootstrap(t *testing.T) {
	for _, changed := range []string{"package", "signer", "unsigned"} {
		t.Run(changed, func(t *testing.T) {
			f := newPreparationFixture(t)
			tool, output := "apksigner", "#!/bin/sh\nprintf 'Signer #1 certificate SHA-256 digest: "+strings.Repeat("d", 64)+"\\n'\n"
			switch changed {
			case "package":
				tool, output = "aapt2", "#!/bin/sh\nprintf \"package: name='dev.other.app'\\n\"\n"
			case "unsigned":
				output = "#!/bin/sh\nexit 1\n"
			}
			if err := os.WriteFile(filepath.Join(os.Getenv("ANDROID_HOME"), "build-tools", "35.0.0", tool), []byte(output), 0700); err != nil {
				t.Fatal(err)
			}
			if _, err := f.provider.ExecutePreparation(context.Background(), f.record, 0); err == nil {
				t.Fatal("frozen bytes were accepted using a different preflight identity", changed)
			}
			if effects := f.read(t, "effects"); effects != "" {
				t.Fatal("changed package dispatched a device effect", effects)
			}
			if _, err := os.Stat(filepath.Join(providers.PreparationDir(f.provider.Registry, f.record), "connection.json")); !os.IsNotExist(err) {
				t.Fatal("connection configuration created before frozen package verification", err)
			}
		})
	}
}
