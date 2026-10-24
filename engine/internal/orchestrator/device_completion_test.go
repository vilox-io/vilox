package orchestrator

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	testdevice "dev.vilox/engine/internal/testsupport/device"
	testworker "dev.vilox/engine/internal/testsupport/worker"
)

func TestFinishedDeviceReleasesBeforeItsRunNeighbour(t *testing.T) {
	multi, err := testdevice.NewMulti(t.TempDir(), 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(multi.Close)
	o, _, definition, _, _ := shutdownProviderFixture(t, func(*testdevice.Provider) providers.Provider { return multi })
	dir := t.TempDir()
	claimed, release := filepath.Join(dir, "claimed"), filepath.Join(dir, "release")
	// Two actual worker processes share an atomic gate. One remains running
	// while its neighbour completes; no device acceptance is claimed here.
	script := fmt.Sprintf(`import fs from 'node:fs';
let held=false;try{const fd=fs.openSync(%q,'wx');fs.writeFileSync(fd,String(process.pid));fs.closeSync(fd);held=true}catch(e){if(e.code!=='EEXIST')throw e}
const done=()=>{console.log(JSON.stringify({testId:'shutdown',hash:'isolated-shutdown',status:'completed',error:'',fenced:false}));process.exit(0)};
if(!held)done();else{const timer=setInterval(()=>{if(fs.existsSync(%q)){clearInterval(timer);done()}},10)}
`, claimed, release)
	o.Workers.Bootstrap = testworker.Write(t, "export const independentDevices=true;\n", script)
	t.Cleanup(func() { _ = os.WriteFile(release, []byte("release"), 0600) })
	ctx := context.Background()
	run, err := o.Start(ctx, "w", definition, []string{"fake-device-1", "fake-device-2"}, "regression", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	shutdownFile(t, claimed)
	deadline := time.After(5 * time.Second)
	for {
		wake := o.Store.Wake()
		current, err := o.Status(ctx, "w", run.RunID)
		if err != nil {
			t.Fatal(err)
		}
		if current.Lifecycle == "finished" {
			t.Fatal("the held neighbour ended without its release")
		}
		released := false
		for _, id := range current.AttemptIDs {
			var attempt contracts.Attempt
			if _, err := o.Store.Get(ctx, "attempt", id, &attempt); err != nil {
				t.Fatal(err)
			}
			if attempt.SealedAt == "" {
				continue
			}
			device, err := o.Authority.Device(ctx, attempt.DeviceID)
			if err != nil {
				t.Fatal(err)
			}
			released = released || device.HoldID == "" && !device.Fenced
		}
		if released {
			break
		}
		select {
		case <-wake:
		case <-deadline:
			t.Fatal("completed device still waits for the run-wide barrier")
		}
	}
	if err := os.WriteFile(release, []byte("release"), 0600); err != nil {
		t.Fatal(err)
	}
}
