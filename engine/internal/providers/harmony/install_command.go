package harmony

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dev.vilox/engine/internal/providers"
)

// The source reserves one phase before the official HDC command is submitted.
// Its original stdout/stderr are then published under that same phase intent.
// A transport loss or incomplete result never creates a replacement command.
func (p *Provider) executeInstallationCommand(ctx context.Context, b installSourceBinding, number int, kind string, run installationMutator) error {
	phase := strconv.Itoa(number)
	var intent string
	for {
		raw, err := p.sourceCommand(ctx, b, "command-ready", phase)
		if err != nil {
			return err
		}
		if string(raw) != "waiting\n" {
			fields, ok := linesRecord(raw, 3)
			if !ok || fields[0] != "command-v1" || fields[1] != sourceNonce(b) || !sourceHex(fields[2]) {
				return errors.New("HARMONY_INSTALL_COMMAND_RESERVATION_INVALID")
			}
			intent = fields[2]
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
	// Validate before taking the one-command gate. A rejected preflight must
	// never leave an installation reserved when no command could have run.
	if err := p.verifyDeviceIdentity(ctx, b.Plan.Device); err != nil {
		// Do not send even a skip mutation to a carrier whose hardware changed.
		// The original worker may seal its own unreserved phase on expiry.
		return err
	}
	if kind == "install" {
		if hash, err := providers.ArtifactHash(b.Plan.Artifact); err != nil || hash != b.Plan.ArtifactHash {
			_, skipErr := p.sourceCommandVia(ctx, b, "skip-command", run, phase, "source_preflight_failed")
			return errors.Join(errors.New("HARMONY_INSTALL_SOURCE_ARTIFACT_CHANGED"), skipErr)
		}
	}
	deadline, err := time.Parse(time.RFC3339Nano, b.Plan.Deadline)
	if err != nil || time.Until(deadline) <= 0 {
		_, skipErr := p.sourceCommandVia(ctx, b, "skip-command", run, phase, "deadline_elapsed_before_dispatch")
		return errors.Join(errors.New("HARMONY_INSTALL_SOURCE_DEADLINE_INVALID"), skipErr)
	}
	directory := installationCaptureDirectory(b, number)
	if err := os.MkdirAll(filepath.Dir(directory), 0700); err != nil {
		_, skipErr := p.sourceCommandVia(ctx, b, "skip-command", run, phase, "source_preflight_failed")
		return errors.Join(err, skipErr)
	}
	if err := os.Mkdir(directory, 0700); err != nil {
		_, skipErr := p.sourceCommandVia(ctx, b, "skip-command", run, phase, "source_preflight_failed")
		return errors.Join(err, skipErr)
	}
	reserved, err := p.sourceCommandVia(ctx, b, "reserve-command", run, phase)
	if err != nil {
		return err
	}
	if string(reserved) != "command-v1\n"+sourceNonce(b)+"\n"+intent+"\n" {
		return errors.New("HARMONY_INSTALL_COMMAND_RESERVATION_CHANGED")
	}
	args := []string{"-t", b.Plan.Device.DebugTarget, "uninstall", b.Plan.AppID}
	if kind == "install" {
		args = harmonyInstallArgsFor(b.Plan.Device.DebugTarget, b.Plan.Artifact, b.Plan.OwnerKind != "preparation")
	}
	commandCtx, cancel := context.WithDeadline(ctx, deadline)
	stdout, commandErr := run(commandCtx, providers.Command{Tool: p.Tool, Args: args, Timeout: time.Until(deadline), OutputLimit: 256 << 10, RequireEmptyStderr: true})
	cancel()
	stderr := []byte{}
	code := 0
	complete := commandErr == nil
	if commandErr != nil {
		var failure *providers.CommandError
		if errors.As(commandErr, &failure) {
			stdout, stderr, code = failure.Stdout, failure.Stderr, failure.ExitCode
			complete = failure.ContextErr == nil && failure.Signal == nil && failure.OutputComplete && code >= 0 && code <= 255
		}
	}
	// Preserve original bytes before another device read or transfer can fail.
	// The directory is under the owner's frozen artifact, not a temporary file
	// deleted by this call. Interrupted commands retain diagnostics but never
	// publish a terminal capture.
	diagnostics := installDiagnostics("phase"+phase, stdout, commandErr)
	diagnostics["nonce"], diagnostics["intentHash"] = sourceNonce(b), intent
	raw, err := json.Marshal(diagnostics)
	if err != nil {
		return err
	}
	for _, item := range []struct {
		name string
		data []byte
	}{
		{"stdout", stdout}, {"stderr", stderr}, {"command.json", raw},
	} {
		if err := writeInstallationCapture(filepath.Join(directory, item.name), item.data); err != nil {
			return errors.Join(commandErr, err)
		}
	}
	if !complete {
		return commandErr
	}
	if err := p.verifyDeviceIdentity(ctx, b.Plan.Device); err != nil {
		return err
	}
	if len(stdout) > 256<<10 || len(stderr) > 256<<10 {
		return errors.New("HARMONY_INSTALL_SOURCE_EVIDENCE_BUDGET")
	}
	prefix := "phase" + phase
	files := map[string][]byte{prefix + ".stdout.tmp": stdout, prefix + ".stderr.tmp": stderr}
	files[prefix+".capture.tmp"] = []byte(fmt.Sprintf("capture-v1\n%s\n%s\n%d\n%s\n%s\n", sourceNonce(b), intent, code, sourceHash(stdout), sourceHash(stderr)))
	// Reinstall proceeds only after this original uninstall transcript passed
	// the same strict decoder used during later source inspection.
	if kind == "uninstall" {
		if outcome, _ := installationCommandOutcome(b.Plan, kind, code, stdout, stderr); outcome == "settled_ok" {
			files[prefix+".accepted"] = []byte(sourceHash(stdout) + "\n")
		}
	}
	for _, name := range []string{prefix + ".stdout.tmp", prefix + ".stderr.tmp", prefix + ".accepted", prefix + ".capture.tmp"} {
		raw, exists := files[name]
		if !exists {
			continue
		}
		local := filepath.Join(directory, name)
		if err = writeInstallationCapture(local, raw); err != nil {
			return err
		}
		if _, err = run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", b.Plan.Device.DebugTarget, "file", "send", local, b.Root + "/" + name}, Timeout: time.Minute}); err != nil {
			return err
		}
	}
	_, err = p.sourceCommandVia(ctx, b, "complete-command", run, phase)
	return err
}

func installationCommandOutcome(plan installSourcePlan, kind string, code int, stdout, stderr []byte) (string, string) {
	if kind == "install" {
		message, complete, valid := installMessage(stdout, plan.Artifact)
		valid = valid && installInfoPrefix.Match(stdout)
		if len(stderr) == 0 && code == 0 && valid && complete && message == "install bundle successfully." {
			return "settled_ok", ""
		}
		if failure := installFailure(stdout, stderr, plan.AppID, plan.Artifact); valid && complete && failure != nil {
			return "settled_error", failure.Code
		}
	}
	if kind == "uninstall" && len(stderr) == 0 && code == 0 {
		text := strings.ReplaceAll(string(stdout), "\r\n", "\n")
		if text == "[Info]App uninstall path: msg:uninstall bundle successfully. \nAppMod finish\n" {
			return "settled_ok", ""
		}
	}
	return "settled_error", "HARMONY_INSTALL_SOURCE_OUTPUT_UNCONFIRMED"
}

// This deterministic path makes original host captures available even when a
// transport or subsequent identity read prevents publication to the device.
func installationCaptureDirectory(b installSourceBinding, phase int) string {
	return filepath.Join(filepath.Dir(b.Plan.Artifact), ".vilox-install-captures", sourceNonce(b), "phase"+strconv.Itoa(phase))
}

func writeInstallationCapture(path string, raw []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
