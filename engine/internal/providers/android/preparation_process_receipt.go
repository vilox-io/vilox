package android

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// These private receipts belong to the existing preparation/private_material
// resource. An exited ADB client alone never proves device-side termination.
type nativeProcessOwner struct {
	PreparationID, DeviceID, PlatformIdentityRef, StudioInstance, ProcessKey string
	BootIdentity, UserID                                                     string
}

func nativeOwner(r contracts.PreparationRecord) nativeProcessOwner {
	return nativeProcessOwner{r.PreparationID, r.DeviceID, r.BaseDevice.PlatformIdentityRef,
		r.StudioInstance, providers.ProcessKey(r), providers.BindingString(r, "androidNativeBootIdentity"),
		providers.BindingString(r, "androidUserId")}
}

type nativeProcessTerminal struct {
	Owner                   nativeProcessOwner
	At                      string
	HostExited              bool
	ExitCode                int
	InstrumentationFinished bool
	ResultCode              int
	OutputBytes             int64
	UID                     string
}

func (p *Provider) nativeReceiptPath(r contracts.PreparationRecord, name string) string {
	return filepath.Join(providers.PreparationDir(p.Registry, r), "android-producer", name+".json")
}

func writeNativeReceipt(path string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".receipt-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func readNativeReceipt(path string, value any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, (16<<10)+1))
	if err != nil {
		return err
	}
	if len(raw) > 16<<10 {
		return errors.New("ANDROID_NATIVE_RECEIPT_INVALID")
	}
	return contracts.DecodeJSON(raw, value)
}

// -r prevents stream-result pretty printing. AOSP Instrument prints this final
// marker only from IInstrumentationWatcher.instrumentationFinished, not when
// its host connection disappears. Keep bounded parser state, never App output.
// https://android.googlesource.com/platform/frameworks/base/+/refs/heads/main/cmds/am/src/com/android/commands/am/Instrument.java
type instrumentationTerminalWriter struct {
	mu                sync.Mutex
	line              []byte
	overlong, invalid bool
	markers, result   int
	total             int64
	uid               string
	uidLines          int
}

func (w *instrumentationTerminalWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, b := range data {
		w.total++
		if b != '\n' {
			if len(w.line) < 1024 {
				w.line = append(w.line, b)
			} else {
				w.overlong = true
			}
			continue
		}
		line := strings.TrimSuffix(string(w.line), "\r")
		if w.markers != 0 && (line != "" || w.overlong) {
			w.invalid = true
		}
		if !w.overlong && strings.HasPrefix(line, "package:dev.vilox.mobile uid:") {
			w.uidLines++
			uid := strings.TrimPrefix(line, "package:dev.vilox.mobile uid:")
			if canonicalDecimal(uid, 32, true) {
				w.uid = uid
			}
		}
		if !w.overlong && strings.HasPrefix(line, "INSTRUMENTATION_CODE: ") {
			n, err := strconv.ParseInt(strings.TrimPrefix(line, "INSTRUMENTATION_CODE: "), 10, 32)
			if err != nil {
				w.invalid = true
			} else {
				w.markers++
				w.result = int(n)
			}
		}
		w.line, w.overlong = w.line[:0], false
	}
	return len(data), nil
}

func (p *Provider) startNativeProducer(ctx context.Context, r contracts.PreparationRecord, transport *lifecycleTransport) error {
	owner := nativeOwner(r)
	if !bootUUID.MatchString(owner.BootIdentity) {
		return errors.New("ANDROID_NATIVE_LAUNCH_BOOT_REQUIRED")
	}
	transport.boot = owner.BootIdentity
	if err := transport.verify(ctx); err != nil {
		return err
	}
	dir := filepath.Dir(p.nativeReceiptPath(r, "intent"))
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	if err := writeNativeReceipt(p.nativeReceiptPath(r, "intent"), owner); err != nil {
		return err
	}
	w := &instrumentationTerminalWriter{}
	// The boot check executes in the same device shell as exec. A waiting host
	// launcher cannot dispatch this intent into a later boot after reconnecting.
	command := "[ \"$(cat /proc/sys/kernel/random/boot_id)\" = " + shellWord(owner.BootIdentity) + " ] || exit 71; " +
		// This optional read shares the original producer stream. A failed UID
		// read does not prevent launch or weaken the existing owned stop path.
		"pm list packages -U --user " + shellWord(owner.UserID) + " dev.vilox.mobile; exec am instrument --user " + shellWord(owner.UserID) +
		" -e androidUserId " + shellWord(owner.UserID) + " -e viloxPreparationId " + shellWord(owner.PreparationID) +
		// The existing prior-launcher OS inventory identifies the retained
		// carrier by this literal target, even though dispatch uses only -t.
		" -e viloxDebugTarget " + shellWord(providers.BindingString(r, "debugTarget")) + " -w -r dev.vilox.mobile/.ViloxInstrumentation"
	return p.Registry.Processes.StartObserved(providers.ProcessKey(r), p.Tool, []string{"-t", transport.id, "shell", command}, w, io.Discard, func(waitErr error) error {
		w.mu.Lock()
		defer w.mu.Unlock()
		receipt := nativeProcessTerminal{Owner: owner, At: time.Now().UTC().Format(time.RFC3339Nano), HostExited: true,
			ExitCode: -1, ResultCode: w.result, OutputBytes: w.total}
		if waitErr == nil {
			receipt.ExitCode = 0
		} else {
			var exit *exec.ExitError
			if errors.As(waitErr, &exit) {
				receipt.ExitCode = exit.ExitCode()
			}
		}
		receipt.InstrumentationFinished = waitErr == nil && w.markers == 1 && !w.invalid && len(w.line) == 0 && !w.overlong
		uid, uidErr := strconv.ParseUint(w.uid, 10, 32)
		user, userErr := strconv.ParseUint(owner.UserID, 10, 32)
		if w.uidLines == 1 && uidErr == nil && userErr == nil && uid/100000 == user {
			receipt.UID = w.uid
		}
		return writeNativeReceipt(p.nativeReceiptPath(r, "terminal"), receipt)
	})
}

func nativeLauncherClosed(r contracts.PreparationRecord) bool {
	for _, resource := range r.Resources {
		if resource.Kind == "native_launcher" && resource.ResourceID == r.PreparationID+":native_launcher" &&
			resource.OwnerID == r.PreparationID && resource.DeviceID == r.DeviceID && resource.OwnerScope == "studio" &&
			resource.Status == "closed" && (resource.ProofRef == "owned-launcher-closed:"+r.PreparationID || resource.ProofRef == "host-launcher-inventory-closed:"+r.PreparationID) {
			return true
		}
	}
	return false
}

func (p *Provider) retiredNativeProducer(ctx context.Context, r contracts.PreparationRecord, transport *lifecycleTransport) (string, error) {
	boot := providers.BindingString(r, "androidNativeBootIdentity")
	if boot == "" {
		// No launch generation was recorded; this path supplies no retirement proof.
		return "", nil
	}
	if !bootUUID.MatchString(boot) {
		return "", nil
	}
	var intent nativeProcessOwner
	if p.Registry == nil || readNativeReceipt(p.nativeReceiptPath(r, "intent"), &intent) != nil || intent != nativeOwner(r) {
		return "", nil
	}
	observedBoot, err := transportBoot(ctx, transport)
	if err != nil {
		return "", nil
	}
	scoped := *transport
	scoped.boot = observedBoot
	transport = &scoped
	if observedBoot != boot {
		if !nativeLauncherClosed(r) {
			return "", nil
		}
		if err := p.verifyNativeReadScope(ctx, r, transport); err != nil {
			return "", err
		}
		return "owned-android-native-boot-retired:" + r.PreparationID + ":" + boot + ":" + observedBoot, nil
	}
	var terminal nativeProcessTerminal
	err = readNativeReceipt(p.nativeReceiptPath(r, "terminal"), &terminal)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil || terminal.Owner != intent || !terminal.HostExited {
		return "", nil
	}
	if !terminal.InstrumentationFinished || terminal.ExitCode != 0 {
		return "", nil
	}
	if !nativeLauncherClosed(r) {
		return "", nil
	}
	if !canonicalDecimal(terminal.UID, 32, true) {
		return "", nil
	}
	uid, _ := strconv.ParseUint(terminal.UID, 10, 32)
	user, userErr := strconv.ParseUint(intent.UserID, 10, 32)
	if userErr != nil || uid/100000 != user {
		return "", nil
	}
	processes, err := nativeProcessInventory(ctx, transport)
	if err != nil {
		return "", nil
	}
	for _, process := range processes {
		if process.uid == terminal.UID {
			return "", nil
		}
	}
	if err := p.verifyNativeReadScope(ctx, r, transport); err != nil {
		return "", err
	}
	return "owned-android-instrumentation-retired:" + r.PreparationID + ":uid:" + terminal.UID, nil
}

func (p *Provider) verifyNativeReadScope(ctx context.Context, r contracts.PreparationRecord, transport *lifecycleTransport) error {
	if err := transport.verify(ctx); err != nil {
		return err
	}
	if user, err := p.currentUser(ctx, transport); err != nil || user != providers.BindingString(r, "androidUserId") {
		return errors.New("ANDROID_PREPARATION_USER_CHANGED_OR_UNCONFIRMED")
	}
	return nil
}
