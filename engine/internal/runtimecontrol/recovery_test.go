package runtimecontrol

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRecoverRequiresExactExitedInstanceAndPreservesItsRecord(t *testing.T) {
	for _, mode := range []string{"missing-id", "wrong-id", "wrong-state", "live-lock", "stopped", "no-runtime", "failed-launch", "implicit-start"} {
		t.Run(mode, func(t *testing.T) {
			base := t.TempDir()
			launch := Launch{Paths: Paths{Root: filepath.Join(base, "registry")}, State: filepath.Join(base, "state")}
			prior := Instance{RuntimeID: "original", StoreID: "original-store", StateRoot: launch.State, Phase: "interrupted", ProtocolVersion: "1.0.0", SchemaHash: "previous-schema"}
			if mode == "wrong-state" {
				prior.StateRoot = filepath.Join(base, "another-state")
			}
			if mode == "stopped" {
				prior.Phase = "stopped"
			}
			if err := launch.Paths.Write("instance", prior); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(launch.Paths.Root, "instance.json")
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "live-lock" {
				lock, err := launch.Paths.Lock(context.Background(), "engine", false)
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
			}
			if mode == "failed-launch" {
				launch.Binary = "/usr/bin/false"
			}
			expected := "original"
			want := map[string]string{
				"missing-id": "RUNTIME_RECOVERY_ID_REQUIRED", "wrong-id": "RUNTIME_ID_MISMATCH",
				"wrong-state": "RUNTIME_STATE_ROOT_CONFLICT", "live-lock": "RUNTIME_IN_USE",
				"stopped": "RUNTIME_RECOVERY_NOT_REQUIRED", "no-runtime": "RUNTIME_NOT_INSTALLED",
				"failed-launch": "RUNTIME_START_UNCONFIRMED", "implicit-start": "RUNTIME_VERSION_CONFLICT",
			}[mode]
			if mode == "missing-id" {
				expected = ""
			} else if mode == "wrong-id" {
				expected = "another-runtime"
			}
			if mode == "implicit-start" {
				_, err = launch.EnsureStarted(context.Background())
			} else {
				_, err = launch.Recover(context.Background(), expected, "")
			}
			if err == nil || err.Error() != want {
				t.Fatalf("got %v; want %s", err, want)
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("recovery changed the old receipt before a new Engine became ready", err)
			}
		})
	}
}

func TestRecoveryCandidateInstallationKeepsTheOldInstanceAndPayload(t *testing.T) {
	for _, mode := range []string{"wrong-id", "live-lock", "copy-failure", "launch-failure"} {
		t.Run(mode, func(t *testing.T) {
			base := t.TempDir()
			paths := Paths{Root: filepath.Join(base, "registry")}
			oldSource, candidate := filepath.Join(base, "old"), filepath.Join(base, "candidate")
			installFixture(t, oldSource, "old-build")
			old, err := paths.Install(context.Background(), oldSource)
			if err != nil {
				t.Fatal(err)
			}
			installFixture(t, candidate, "candidate-build")
			state := filepath.Join(base, "state")
			prior := Instance{RuntimeID: "interrupted", StoreID: "same-store", StateRoot: state,
				Phase: "interrupted", ProtocolVersion: "1.0.0", SchemaHash: "previous-schema"}
			if err := paths.Write("instance", prior); err != nil {
				t.Fatal(err)
			}
			receiptPath := filepath.Join(paths.Root, "instance.json")
			before, err := os.ReadFile(receiptPath)
			if err != nil {
				t.Fatal(err)
			}
			expected := prior.RuntimeID
			if mode == "wrong-id" {
				expected = "another-instance"
			} else if mode == "live-lock" {
				lock, err := paths.Lock(context.Background(), "engine", false)
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
			} else if mode == "copy-failure" {
				if err := os.WriteFile(filepath.Join(candidate, "optional/unused.txt"), []byte("changed length"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			_, err = (Launch{Paths: paths, State: state}).Recover(context.Background(), expected, candidate)
			if err == nil {
				t.Fatal("fixture cannot start a real Engine")
			}
			after, readErr := os.ReadFile(receiptPath)
			if readErr != nil || !bytes.Equal(before, after) {
				t.Fatal("candidate promotion rewrote unresolved instance facts", readErr)
			}
			var active Installed
			if err := paths.Read("active", &active); err != nil {
				t.Fatal(err)
			}
			if mode == "launch-failure" {
				if active.BuildID != "candidate-build" || active.Manifest == old.Manifest {
					t.Fatal("explicit exited-instance recovery did not install the complete candidate", active)
				}
			} else if active != old {
				t.Fatal("refused/incomplete recovery changed active payload", active, err)
			}
			data, err := os.ReadFile(filepath.Join(filepath.Dir(old.Manifest), "bin/vilox-engine"))
			if err != nil || string(data) != "bin/vilox-engineold-build" {
				t.Fatal("recovery replaced the original immutable payload", err)
			}
		})
	}
}
