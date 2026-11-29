package harmony

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/errs"
	"dev.vilox/engine/internal/providers"
)

//go:embed assets/install-source.sh
var installationScript string

func (p *Provider) uploadInstallationSourceFile(ctx context.Context, d contracts.Device, b installSourceBinding, name string, body []byte, run installationMutator) error {
	if name != "source.sh" && name != "job" {
		return errors.New("HARMONY_INSTALL_SOURCE_FILE_INVALID")
	}
	if len(body) == 0 || len(body) > installSourceRecordLimit {
		return errors.New("HARMONY_INSTALL_SOURCE_FILE_BUDGET")
	}
	local, err := os.CreateTemp("", "vilox-harmony-install-source-*")
	if err != nil {
		return err
	}
	defer os.Remove(local.Name())
	if _, err = local.Write(body); err != nil {
		local.Close()
		return err
	}
	if err = local.Close(); err != nil {
		return err
	}
	incoming := b.Root + "/" + name + ".incoming"
	final := b.Root + "/" + name
	if _, err = run(ctx, providers.Command{
		Tool:    p.Tool,
		Args:    []string{"-t", d.DebugTarget, "file", "send", local.Name(), incoming},
		Timeout: time.Minute,
	}); err != nil {
		return err
	}
	script := "set -euC; umask 077; " +
		"[ -d " + word(b.Root) + " ] && [ ! -L " + word(b.Root) + " ]; " +
		"[ \"$(/bin/toybox stat -c '%d:%i:%u:%g:%a' " + word(b.Root) + ")\" = " + word(b.RootIdentity) + " ]; " +
		"[ -f " + word(incoming) + " ] && [ ! -L " + word(incoming) + " ] && [ ! -e " + word(final) + " ]; " +
		"actual=$(/bin/toybox sha256sum " + word(incoming) + "); " +
		"[ \"${actual%% *}\" = " + word(digest.Hash(body)) + " ]; " +
		"/bin/toybox chmod 600 " + word(incoming) + "; " +
		"/bin/toybox mv " + word(incoming) + " " + word(final) + "; " +
		"/bin/toybox fsync " + word(final) + " " + word(b.Root) + "; " +
		"printf 'VILOX_INSTALL_SOURCE_FILE_INSTALLED\\n'"
	raw, err := p.installationShellVia(ctx, d, script, run)
	if err != nil || string(raw) != "VILOX_INSTALL_SOURCE_FILE_INSTALLED\n" {
		return errors.Join(errors.New("HARMONY_INSTALL_SOURCE_FILE_UNCONFIRMED"), err)
	}
	return nil
}

func sourceBaseHash(plan installSourcePlan) string {
	plan.ArtifactHash, plan.ArtifactSize = "", ""
	value, _ := sourceJSONHash(plan)
	return value
}
func sourceRoot(plan installSourcePlan) string {
	identity, _ := sourceJSONHash([]string{plan.OwnerKind, plan.OwnerID, plan.SourceID, plan.RequestHash})
	return "/data/local/tmp/vilox-install-source-" + identity
}
func sourceNonce(binding installSourceBinding) string {
	return strings.TrimPrefix(binding.Root, "/data/local/tmp/vilox-install-source-")
}
func sourceJob(binding installSourceBinding) []byte {
	deadline, _ := time.Parse(time.RFC3339Nano, binding.Plan.Deadline)
	return []byte(fmt.Sprintf("vilox-install-v1\n%s\n%s\n%s\n%s\n%s\n%s\n%d\n%s\n", sourceNonce(binding), sourceBaseHash(binding.Plan), binding.Plan.ArtifactHash, binding.Plan.ArtifactSize, binding.Plan.Operation, binding.Plan.AppID, deadline.Unix(), binding.ScriptHash))
}

// HDC may return host exit zero after remote shell failure. Every installation
// command has its own exact remote status delimiter; partial output stays unknown.
type installationMutator func(context.Context, providers.Command) ([]byte, error)

func (p *Provider) installationShell(ctx context.Context, d contracts.Device, body string) ([]byte, error) {
	return p.installationShellVia(ctx, d, body, providers.Run)
}
func (p *Provider) installationShellVia(ctx context.Context, d contracts.Device, body string, run installationMutator) ([]byte, error) {
	marker := "__VILOX_INSTALL_SOURCE_EXIT__"
	script := "/bin/sh -c " + word(body) + "; result=$?; printf '\n" + marker + "%s\n' \"$result\""
	raw, err := run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "shell", word("/bin/sh") + " " + word("-c") + " " + word(script)}, Timeout: time.Minute, OutputLimit: installSourceRecordLimit})
	if err != nil {
		return raw, err
	}
	raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	index := bytes.LastIndex(raw, []byte("\n"+marker))
	if index < 0 || !bytes.HasSuffix(raw, []byte("\n")) {
		return raw, errors.New("HARMONY_INSTALL_SOURCE_REMOTE_EXIT_UNCONFIRMED")
	}
	code := string(raw[index+1+len(marker) : len(raw)-1])
	if !sourceDecimal(code, false) {
		return raw, errors.New("HARMONY_INSTALL_SOURCE_REMOTE_EXIT_INVALID")
	}
	if code != "0" {
		return raw[:index], fmt.Errorf("HARMONY_INSTALL_SOURCE_REMOTE_EXIT_%s", code)
	}
	return raw[:index], nil
}
func (p *Provider) sourceCommand(ctx context.Context, b installSourceBinding, mode string, args ...string) ([]byte, error) {
	return p.sourceCommandVia(ctx, b, mode, providers.Run, args...)
}
func (p *Provider) sourceCommandVia(ctx context.Context, b installSourceBinding, mode string, run installationMutator, args ...string) ([]byte, error) {
	return p.sourceCommandViaOn(ctx, b, b.Plan.Device, mode, run, args...)
}

func (p *Provider) sourceCommandViaOn(ctx context.Context, b installSourceBinding, carrier contracts.Device, mode string, run installationMutator, args ...string) ([]byte, error) {
	if !sourceHex(b.ScriptHash) {
		return nil, errors.New("HARMONY_INSTALL_SOURCE_SCRIPT_UNCONFIRMED")
	}
	words := []string{"/bin/sh", b.Root + "/source.sh", mode, b.Root, sourceNonce(b), b.ScriptHash, b.JobHash}
	words = append(words, args...)
	for i := range words {
		words[i] = word(words[i])
	}
	body := strings.Join(words, " ")
	if b.RootIdentity != "" {
		body = "set -eu; [ ! -L " + word(b.Root) + " ]; [ \"$(/bin/toybox stat -c '%d:%i:%u:%g:%a' " + word(b.Root) + ")\" = " + word(b.RootIdentity) + " ]; " + body
	}
	return p.installationShellVia(ctx, carrier, body, run)
}

func (p *Provider) prepareInstallation(ctx context.Context, plan installSourcePlan, run installationMutator) (installSourceBinding, error) {
	b, err := plannedInstallSource(plan)
	if err != nil {
		return b, err
	}
	if err = p.verifyDeviceIdentity(ctx, plan.Device); err != nil {
		return b, err
	}
	deadline, _ := time.Parse(time.RFC3339Nano, plan.Deadline)
	if time.Until(deadline) <= 0 {
		return b, errors.New("HARMONY_INSTALL_SOURCE_DEADLINE_INVALID")
	}
	if hash, err := providers.ArtifactHash(plan.Artifact); err != nil || hash != plan.ArtifactHash {
		return b, errors.New("HARMONY_INSTALL_SOURCE_ARTIFACT_CHANGED")
	}
	info, err := os.Lstat(plan.Artifact)
	if err != nil || !info.Mode().IsRegular() || strconv.FormatInt(info.Size(), 10) != plan.ArtifactSize {
		return b, errors.New("HARMONY_INSTALL_SOURCE_ARTIFACT_CHANGED")
	}
	b.JobHash = sourceHash(sourceJob(b))
	raw, err := p.installationShellVia(ctx, plan.Device, "set -eu; umask 077; /bin/toybox mkdir -m 700 "+word(b.Root)+"; /bin/toybox fsync /data/local/tmp; /bin/toybox stat -c '%d:%i:%u:%g:%a' "+word(b.Root), run)
	if err != nil {
		return b, err
	}
	b.Stage = "directory_created"
	b.RootIdentity = strings.TrimSpace(string(raw))
	if !sourceDirectoryIdentity(b.RootIdentity) {
		return b, errors.New("HARMONY_INSTALL_SOURCE_ROOT_INVALID")
	}
	if err = p.uploadInstallationSourceFile(ctx, plan.Device, b, "source.sh", []byte(installationScript), run); err != nil {
		return b, err
	}
	if err = p.uploadInstallationSourceFile(ctx, plan.Device, b, "job", sourceJob(b), run); err != nil {
		return b, err
	}
	if _, err = run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", plan.Device.DebugTarget, "file", "send", plan.Artifact, b.Root + "/artifact.hap"}, Timeout: time.Minute}); err != nil {
		return b, err
	}
	b.Stage = "material_uploaded"
	if _, err = p.sourceCommandVia(ctx, b, "prepare", run); err != nil {
		return b, err
	}
	b.Stage = "prepared"
	// Persisting this returned binding is the caller's prerequisite for dispatch.
	b.Stage = "start_submitted"
	if _, err = p.sourceCommandVia(ctx, b, "start", run); err != nil {
		return b, err
	}
	for {
		snapshot, readErr := p.inspectInstallation(ctx, b)
		if readErr == nil && snapshot.Binding.Stage == "ready" {
			return snapshot.Binding, nil
		}
		if readErr != nil && !errs.HasCode(readErr, "HARMONY_INSTALL_SOURCE_NOT_READY") {
			return b, readErr
		}
		select {
		case <-ctx.Done():
			return b, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func linesRecord(raw []byte, count int) ([]string, bool) {
	if raw == nil || len(raw) == 0 || raw[len(raw)-1] != '\n' || bytes.ContainsAny(raw, "\r\x00") {
		return nil, false
	}
	fields := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	return fields, len(fields) == count
}
func sourceLinesMatch(raw []byte, fields ...string) bool {
	return bytes.Equal(raw, []byte(strings.Join(fields, "\n")+"\n"))
}
func validInstallationNotDispatchedReason(reason string) bool {
	switch reason {
	case "deadline_elapsed_before_dispatch", "source_preflight_failed":
		return true
	default:
		return false
	}
}
func parseInstallationSnapshot(b installSourceBinding, records map[string][]byte) (installSourceSnapshot, error) {
	s := installSourceSnapshot{Binding: b, Outcome: "unknown", Decision: "unclaimed"}
	job, ok := linesRecord(records["job"], 9)
	if !ok || job[0] != "vilox-install-v1" || job[1] != sourceNonce(b) || job[2] != sourceBaseHash(b.Plan) || !sourceHex(job[3]) || !sourceDecimal(job[4], true) || job[5] != b.Plan.Operation || job[6] != b.Plan.AppID || !sourceHex(job[8]) || b.ScriptHash != "" && b.ScriptHash != job[8] {
		return s, sourceRecordMismatch("job")
	}
	deadline, err := time.Parse(time.RFC3339Nano, b.Plan.Deadline)
	if err != nil || job[7] != strconv.FormatInt(deadline.Unix(), 10) || b.Plan.ArtifactHash != "" && b.Plan.ArtifactHash != job[3] || b.Plan.ArtifactSize != "" && b.Plan.ArtifactSize != job[4] {
		return s, sourceRecordMismatch("job")
	}
	b.Plan.ArtifactHash, b.Plan.ArtifactSize = job[3], job[4]
	actualJob := sourceHash(records["job"])
	if b.JobHash != "" && b.JobHash != actualJob {
		return s, sourceRecordMismatch("job")
	}
	b.JobHash = actualJob
	b.ScriptHash = job[8]
	if records["prepared"] == nil {
		if !sourceDirectoryIdentity(b.RootIdentity) {
			return s, sourceRecordMismatch("root")
		}
		b.Stage = "directory_created"
		s.Binding = b
		return s, &installationIncomplete{Code: "HARMONY_INSTALL_SOURCE_NOT_PREPARED"}
	}
	prepared, ok := linesRecord(records["prepared"], 4)
	if !ok || prepared[0] != "prepared-v1" || prepared[1] != sourceNonce(b) || prepared[2] != b.JobHash || !sourceDirectoryIdentity(prepared[3]) || b.RootIdentity != "" && b.RootIdentity != prepared[3] {
		return s, sourceRecordMismatch("prepared")
	}
	b.RootIdentity = prepared[3]
	b.Stage = "prepared"
	if records["ready"] != nil {
		ready, ok := linesRecord(records["ready"], 8)
		if !ok || ready[0] != "ready-v1" || ready[1] != sourceNonce(b) || ready[2] != b.JobHash || !sourceDecimal(ready[3], true) || ready[3] == "1" || !sourceDecimal(ready[4], true) || !sourceDecimal(ready[5], false) || ready[6] != b.RootIdentity || !sourceDirectoryIdentity(ready[7]) {
			return s, sourceRecordMismatch("ready")
		}
		readyHash := sourceHash(records["ready"])
		if b.ReadyHash != "" && b.ReadyHash != readyHash {
			return s, sourceRecordMismatch("ready")
		}
		b.PID, b.Birth, b.UID, b.WorkerIdentity, b.ReadyHash, b.Stage = ready[3], ready[4], ready[5], ready[7], readyHash, "ready"
		if err = validateInstallSourceBinding(b); err != nil {
			return s, err
		}
	} else if b.ReadyHash != "" || b.PID != "" || b.WorkerIdentity != "" {
		return s, sourceRecordMismatch("ready")
	}
	s.Binding = b
	owner, decision := records["claim/owner"], records["claim/decision"]
	if owner != nil || decision != nil {
		s.Decision = "unknown_claim"
		if owner != nil && decision != nil {
			o, good := linesRecord(owner, 8)
			d, goodD := linesRecord(decision, 6)
			if !good || !goodD || o[0] != "owner-v1" || o[1] != sourceNonce(b) || !sourceDecimal(o[4], true) || o[5] != b.JobHash || o[6] != b.RootIdentity || !sourceDirectoryIdentity(o[7]) {
				return s, sourceRecordMismatch("claim")
			}
			token := b.ReadyHash
			if o[2] == "retire" {
				token = b.JobHash
			} else if o[2] != "dispatch" || b.ReadyHash == "" {
				return s, sourceRecordMismatch("claim")
			}
			if o[3] != token || !sourceLinesMatch(decision, "decision-v1", sourceNonce(b), o[2], token, sourceHash(owner), o[7]) || d[2] != o[2] {
				return s, sourceRecordMismatch("decision")
			}
			s.Decision, s.DecisionHash = o[2], sourceHash(decision)
		}
	}
	if retired := records["claim/retired"]; retired != nil {
		fields, ok := linesRecord(retired, 5)
		if !ok || owner != nil || decision != nil || fields[0] != "retired-v1" || fields[1] != sourceNonce(b) || fields[2] != sourceBaseHash(b.Plan) || fields[3] != b.RootIdentity || !sourceDirectoryIdentity(fields[4]) {
			return s, sourceRecordMismatch("retired")
		}
		s.Decision, s.DecisionHash = "retire", sourceHash(retired)
	}
	for index := 0; index < 2; index++ {
		prefix := "phase" + strconv.Itoa(index)
		intent, result := records[prefix+".intent"], records[prefix+".result"]
		notDispatched := records[prefix+".not-dispatched"]
		stdout, stderr := records[prefix+".stdout"], records[prefix+".stderr"]
		if intent == nil {
			if result != nil || notDispatched != nil || stdout != nil || stderr != nil {
				return s, sourceRecordMismatch("phase_without_intent")
			}
			continue
		}
		if s.Decision != "dispatch" {
			return s, sourceRecordMismatch("phase")
		}
		kind := "install"
		if b.Plan.Operation == "reinstall" && index == 0 {
			kind = "uninstall"
		}
		if index == 1 && (b.Plan.Operation != "reinstall" || len(s.Phases) != 1 || s.Phases[0].Outcome != "settled_ok") {
			return s, sourceRecordMismatch("phase_order")
		}
		if !sourceLinesMatch(intent, "intent-v1", sourceNonce(b), b.ReadyHash, s.DecisionHash, strconv.Itoa(index), kind) {
			return s, sourceRecordMismatch("intent")
		}
		if notDispatched != nil {
			if result != nil || stdout != nil || stderr != nil {
				return s, sourceRecordMismatch("phase_receipt_conflict")
			}
			fields, ok := linesRecord(notDispatched, 7)
			if !ok || fields[0] != "not-dispatched-v1" || fields[1] != sourceNonce(b) || fields[2] != sourceHash(intent) || fields[3] != strconv.Itoa(index) || fields[4] != kind || !validInstallationNotDispatchedReason(fields[5]) || !sourceDecimal(fields[6], true) {
				return s, sourceRecordMismatch("not_dispatched")
			}
			s.Phases = append(s.Phases, installSourcePhase{
				Kind:                kind,
				IntentHash:          sourceHash(intent),
				ExitCode:            -1,
				ReceiptHash:         sourceHash(notDispatched),
				Outcome:             "settled_error",
				OutputComplete:      false,
				NotDispatchedReason: fields[5],
			})
			continue
		}
		if result == nil {
			return s, nil
		}
		fields, ok := linesRecord(result, 7)
		if !ok || fields[0] != "result-v1" || fields[1] != sourceNonce(b) || fields[2] != sourceHash(intent) || !sourceDecimal(fields[3], false) || fields[4] != sourceHash(stdout) || fields[5] != sourceHash(stderr) || fields[6] != kind || stdout == nil || stderr == nil {
			return s, sourceRecordMismatch("result")
		}
		code, err := strconv.Atoi(fields[3])
		if err != nil || code > 255 {
			return s, sourceRecordMismatch("exit")
		}
		outcome, errorCode := installationCommandOutcome(b.Plan, kind, code, stdout, stderr)
		s.Phases = append(s.Phases, installSourcePhase{Kind: kind, IntentHash: sourceHash(intent), Stdout: stdout, Stderr: stderr, ExitCode: code, ReceiptHash: sourceHash(result), Outcome: outcome, ErrorCode: errorCode, OutputComplete: true})
	}
	if records["done"] == nil {
		if b.Stage != "ready" && s.Decision != "retire" {
			return s, &installationIncomplete{Code: "HARMONY_INSTALL_SOURCE_NOT_READY"}
		}
		return s, nil
	}
	if b.Stage != "ready" {
		return s, sourceRecordMismatch("done_without_worker")
	}
	done, ok := linesRecord(records["done"], 7)
	if ok && done[3] == "unknown_claim" && s.Decision == "unclaimed" {
		s.Decision = "unknown_claim"
	}
	if !ok || done[0] != "done-v1" || done[1] != sourceNonce(b) || done[2] != b.ReadyHash || done[3] != s.Decision || done[5] != strconv.Itoa(len(s.Phases)) {
		return s, sourceRecordMismatch("done")
	}
	expectedDecision := s.DecisionHash
	if expectedDecision == "" {
		expectedDecision = "none"
	}
	if done[4] != expectedDecision {
		return s, sourceRecordMismatch("done")
	}
	at, parseErr := strconv.ParseInt(done[6], 10, 64)
	if parseErr != nil || at <= 0 {
		return s, sourceRecordMismatch("done_time")
	}
	s.DoneAt = time.Unix(at, 0).UTC().Format(time.RFC3339Nano)
	s.DoneHash = sourceHash(records["done"])
	s.Evidence, err = installationEvidence(records)
	if err != nil {
		return s, err
	}
	if s.Decision == "retire" && len(s.Phases) == 0 {
		s.Outcome = "retired_before_effect"
	}
	if s.Decision == "dispatch" {
		s.Outcome = installationPhasesOutcome(b.Plan.Operation, s.Phases)
	}
	if s.Outcome != "unknown" {
		s.Proof = "harmony-install-source:" + sourceNonce(b) + ":" + s.DoneHash
		if s.Outcome == "settled_ok" || s.Outcome == "settled_error" {
			s.TerminalReceipt = append([]byte{}, records["done"]...)
		}
	}
	return s, nil
}

func installationEvidence(records map[string][]byte) (map[string][]byte, error) {
	evidence := map[string][]byte{}
	total := 0
	for name, raw := range records {
		if raw == nil {
			continue
		}
		total += len(raw)
		if len(raw) > 256<<10 || total > 512<<10 {
			return nil, errors.New("HARMONY_INSTALL_SOURCE_EVIDENCE_BUDGET")
		}
		evidence[name] = append([]byte{}, raw...)
	}
	return evidence, nil
}

// Phase aggregation consumes only already interpreted original receipts. This
// does not broaden BMS's platform failure whitelist: an unrecognized uninstall
// output remains unknown and cannot authorize the following install.
func installationPhasesOutcome(operation string, phases []installSourcePhase) string {
	switch operation {
	case "reinstall":
		if len(phases) == 1 && phases[0].Kind == "uninstall" && phases[0].Outcome == "settled_error" {
			return "settled_error"
		}
		if len(phases) != 2 || phases[0].Kind != "uninstall" || phases[0].Outcome != "settled_ok" || phases[1].Kind != "install" {
			return "unknown"
		}
	case "install":
		if len(phases) != 1 || phases[0].Kind != "install" {
			return "unknown"
		}
	default:
		return "unknown"
	}
	for _, phase := range phases {
		if phase.Outcome == "settled_error" {
			return "settled_error"
		}
		if phase.Outcome != "settled_ok" {
			return "unknown"
		}
	}
	return "settled_ok"
}

type installationIncomplete struct{ Code string }

func (e *installationIncomplete) Error() string { return e.Code }
func incompleteInstallation(err error) bool {
	var incomplete *installationIncomplete
	return errors.As(err, &incomplete)
}

func (p *Provider) inspectInstallation(ctx context.Context, b installSourceBinding) (installSourceSnapshot, error) {
	return p.inspectInstallationOn(ctx, b, b.Plan.Device)
}

func (p *Provider) inspectInstallationOn(ctx context.Context, b installSourceBinding, carrier contracts.Device) (installSourceSnapshot, error) {
	s := installSourceSnapshot{Binding: b, Outcome: "unknown"}
	if b.Plan.Device.DeviceID != carrier.DeviceID || b.Plan.Device.Platform != carrier.Platform || b.Plan.Device.PlatformIdentityRef != carrier.PlatformIdentityRef {
		return s, errors.New("HARMONY_INSTALL_SOURCE_CARRIER_MISMATCH")
	}
	if b.Root != sourceRoot(b.Plan) {
		return s, sourceRecordMismatch("root")
	}
	if err := p.verifyDeviceIdentity(ctx, carrier); err != nil {
		return installationFailureSnapshot(b, err), err
	}
	// Read absence explicitly only under the original deterministic root. An
	// existing root must have exact recorded identity and shell ownership.
	if b.ScriptHash == "" || b.JobHash == "" || b.RootIdentity == "" || b.Stage == "planned" || b.Stage == "directory_created" || b.Stage == "material_uploaded" {
		body := `set -eu
root=` + word(b.Root) + `
if [ ! -e "$root" ] && [ ! -L "$root" ]; then printf 'root-not-created\n'; exit 0; fi
[ -d "$root" ] && [ ! -L "$root" ]
uid=$(/bin/toybox id -u)
[ "$(/bin/toybox stat -c '%u:%a' "$root")" = "$uid:700" ]
metadata=$(/bin/toybox stat -c '%d:%i:%u:%g:%a' "$root")
printf 'directory %s\n' "$metadata"
if [ ! -e "$root/prepared" ] && [ ! -L "$root/prepared" ] && [ -f "$root/claim/retired" ]; then
  [ -d "$root/claim" ] && [ ! -L "$root/claim" ]
  [ "$(/bin/toybox stat -c '%u:%a' "$root/claim")" = "$uid:700" ]
  claim=$(/bin/toybox stat -c '%d:%i:%u:%g:%a' "$root/claim")
  for name in claim/owner claim/decision ready worker done phase0.intent phase1.intent; do
    if [ -e "$root/$name" ] || [ -L "$root/$name" ]; then exit 1; fi
  done
  [ ! -L "$root/claim/retired" ]
  [ "$(/bin/toybox wc -c < "$root/claim/retired")" -le 4096 ]
  printf 'retired %s\n' "$claim"
  /bin/toybox cat "$root/claim/retired"
  if [ -e "$root/prepared" ] || [ -L "$root/prepared" ]; then exit 1; fi
  [ "$(/bin/toybox stat -c '%d:%i:%u:%g:%a' "$root")" = "$metadata" ]
  [ "$(/bin/toybox stat -c '%d:%i:%u:%g:%a' "$root/claim")" = "$claim" ]
  exit 0
fi
if [ ! -e "$root/job" ] && [ ! -L "$root/job" ]; then printf 'missing-job\n'; exit 0; fi
[ -f "$root/job" ] && [ ! -L "$root/job" ]
[ "$(/bin/toybox wc -c < "$root/job")" -le 4096 ]
/bin/toybox cat "$root/job"`
		raw, err := p.installationShell(ctx, carrier, body)
		if err != nil {
			return s, err
		}
		if string(raw) == "root-not-created\n" {
			if b.RootIdentity != "" {
				return s, sourceRecordMismatch("root")
			}
			return s, &installationIncomplete{Code: "HARMONY_INSTALL_SOURCE_ROOT_NOT_CREATED"}
		}
		header, job, found := strings.Cut(string(raw), "\n")
		identity := strings.TrimPrefix(header, "directory ")
		if !found || !strings.HasPrefix(header, "directory ") || !sourceDirectoryIdentity(identity) || b.RootIdentity != "" && b.RootIdentity != identity {
			return s, sourceRecordMismatch("root")
		}
		b.RootIdentity = identity
		s.Binding = b
		if claim, retired, ok := strings.Cut(job, "\n"); ok && strings.HasPrefix(claim, "retired ") {
			return partialInstallationSnapshot(b, strings.TrimPrefix(claim, "retired "), []byte(retired))
		}
		if job == "missing-job\n" {
			return s, &installationIncomplete{Code: "HARMONY_INSTALL_SOURCE_JOB_NOT_PUBLISHED"}
		}
		hash := sourceHash([]byte(job))
		if b.JobHash != "" && b.JobHash != hash {
			return s, sourceRecordMismatch("job")
		}
		b.JobHash = hash
		fields, valid := linesRecord([]byte(job), 9)
		if !valid || !sourceHex(fields[8]) || b.ScriptHash != "" && b.ScriptHash != fields[8] {
			return s, sourceRecordMismatch("job")
		}
		// Recovery follows this source's immutable job, even when the Engine's
		// embedded launcher has since changed. It never substitutes a new script.
		b.ScriptHash = fields[8]
		s.Binding = b
	}
	raw, err := p.sourceCommandViaOn(ctx, b, carrier, "inspect", providers.Run)
	if err != nil {
		s.Evidence = map[string][]byte{"source.inspect.raw": raw}
		return s, err
	}
	records, err := parseInstallSourceRecords(raw)
	if err != nil {
		return s, err
	}
	s, err = parseInstallationSnapshot(b, records)
	evidence, evidenceErr := installationEvidence(records)
	if evidenceErr != nil {
		return s, evidenceErr
	}
	// Unknown is an observed state too. Preserve its original records before
	// any decision gate can be retired or an effect-completion guard can fail.
	s.Evidence = evidence
	if err != nil {
		return s, err
	}
	if s.DoneHash == "" && s.Decision != "retire" {
		if s.Decision == "dispatch" && s.Binding.Stage == "ready" {
			return p.reconcileInstallationCapturesOn(ctx, s, records, carrier)
		}
		return s, nil
	}
	if s.Binding.Stage != "ready" {
		return p.inspectRetiredBeforeReadyOn(ctx, s, records, carrier)
	}
	// A closed retirement gate admits no package command. Its original worker
	// may have exited before writing done; actual process closure can finish
	// that source without inventing an installation result. A dispatched source
	// still requires its original terminal command evidence.
	raw, s.ProducerClosed, err = p.inspectInstallationProducerOn(ctx, s.Binding, carrier)
	if err != nil {
		return s, err
	}
	if s.DoneHash == "" && s.ProducerClosed {
		s.Evidence, err = installationEvidence(records)
		if err != nil {
			return s, err
		}
		s.Evidence["producer.closed"] = append([]byte{}, raw...)
		s.Outcome = "retired_before_effect"
		s.Proof = "harmony-install-source-retired:" + sourceNonce(s.Binding) + ":" + s.DecisionHash + ":" + s.Binding.ReadyHash
	}
	return s, nil
}

func (p *Provider) inspectInstallationProducerOn(ctx context.Context, b installSourceBinding, carrier contracts.Device) ([]byte, bool, error) {
	raw, err := p.installationShell(ctx, carrier, "set -eu; [ -d /proc ] && [ -r /proc ] && [ -x /proc ]; if [ -d /proc/"+b.PID+" ]; then /bin/toybox cat /proc/"+b.PID+"/stat; else printf 'absent\\n'; fi")
	if err != nil {
		var command *providers.CommandError
		if errors.As(err, &command) {
			// Run keeps failed-command output on its typed error, not its
			// successful-result return. Preserve those original bytes too.
			raw = command.Stdout
		}
		return raw, false, err
	}
	if string(raw) == "absent\n" {
		return raw, true, nil
	}
	text := strings.TrimSpace(string(raw))
	after := strings.LastIndex(text, ") ")
	if !strings.HasPrefix(text, b.PID+" (") || after < 0 {
		return raw, false, sourceRecordMismatch("process")
	}
	fields := strings.Fields(text[after+2:])
	if len(fields) < 20 || !sourceDecimal(fields[19], true) {
		return raw, false, sourceRecordMismatch("process")
	}
	// A reused PID cannot be signalled. It proves only that the old birth ended.
	return raw, fields[19] != b.Birth, nil
}
func (p *Provider) dispatchInstallation(ctx context.Context, b installSourceBinding, run installationMutator) error {
	if err := validateInstallSourceBinding(b); err != nil {
		return err
	}
	if b.Stage != "ready" {
		return errors.New("HARMONY_INSTALL_SOURCE_NOT_READY")
	}
	if err := p.verifyDeviceIdentity(ctx, b.Plan.Device); err != nil {
		return err
	}
	if _, err := p.sourceCommandVia(ctx, b, "claim", run, "dispatch", b.ReadyHash); err != nil {
		return err
	}
	if b.Plan.Operation == "reinstall" {
		if err := p.executeInstallationCommand(ctx, b, 0, "uninstall", run); err != nil {
			return err
		}
		// Inspect the actual first receipt before admitting a second effect.
		for {
			snapshot, err := p.inspectInstallation(ctx, b)
			if err != nil {
				return err
			}
			if len(snapshot.Phases) > 0 {
				if snapshot.Phases[0].Outcome != "settled_ok" {
					return nil
				}
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(25 * time.Millisecond):
			}
		}
		return p.executeInstallationCommand(ctx, b, 1, "install", run)
	}
	return p.executeInstallationCommand(ctx, b, 0, "install", run)
}
func (p *Provider) awaitInstallation(ctx context.Context, b installSourceBinding) (installSourceSnapshot, error) {
	for {
		s, err := p.inspectInstallation(ctx, b)
		if err != nil {
			return s, err
		}
		if s.ProducerClosed && (s.DoneHash != "" || s.Proof != "" && (s.Outcome == "retired_before_effect" || s.Outcome == "settled_ok" || s.Outcome == "settled_error")) {
			return s, nil
		}
		select {
		case <-ctx.Done():
			return s, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}
func (p *Provider) retireInstallation(ctx context.Context, b installSourceBinding, run installationMutator) (installSourceSnapshot, error) {
	return p.retireInstallationOn(ctx, b, b.Plan.Device, run)
}

func (p *Provider) retireInstallationOn(ctx context.Context, b installSourceBinding, carrier contracts.Device, run installationMutator) (installSourceSnapshot, error) {
	s, err := p.inspectInstallationOn(ctx, b, carrier)
	if err != nil && !incompleteInstallation(err) {
		return s, err
	}
	if incompleteInstallation(err) && s.Binding.Stage != "prepared" {
		// No terminal claim is made: this only closes the same mkdir decision
		// gate, including a crash before job/source files were published.
		if identityErr := p.verifyDeviceIdentity(ctx, carrier); identityErr != nil {
			return s, identityErr
		}
		if sealErr := p.sealPartialInstallationOn(ctx, s.Binding, carrier, run); sealErr != nil {
			return s, errors.Join(err, sealErr)
		}
		return p.inspectInstallationOn(ctx, s.Binding, carrier)
	}
	b = s.Binding
	if s.Decision == "unclaimed" {
		if _, err = p.sourceCommandViaOn(ctx, b, carrier, "claim", run, "retire"); err != nil {
			return s, err
		}
		// A newly closed gate is not yet an observed/persisted terminal result.
		// Return for the original owner to inspect and checkpoint before cleanup.
		return installSourceSnapshot{Binding: b, Decision: "retire", Outcome: "unknown"}, nil
	}
	return s, err
}
func (p *Provider) closeInstallationMaterial(ctx context.Context, s installSourceSnapshot, run installationMutator) (installSourceSnapshot, error) {
	return p.closeInstallationMaterialOn(ctx, s, s.Binding.Plan.Device, run)
}

func (p *Provider) closeInstallationMaterialOn(ctx context.Context, s installSourceSnapshot, carrier contracts.Device, run installationMutator) (installSourceSnapshot, error) {
	if !s.ProducerClosed || s.Proof == "" {
		return s, errors.New("HARMONY_INSTALL_SOURCE_CLOSURE_UNCONFIRMED")
	}
	b := s.Binding
	terminal, terminalHash := "done", s.DoneHash
	if terminalHash == "" {
		terminal, terminalHash = installationPhaseTerminal(s)
	}
	if terminalHash == "" && s.Decision == "dispatch" && (s.Outcome == "settled_ok" || s.Outcome == "settled_error") &&
		len(s.Evidence["producer.closed"]) > 0 && s.Proof == installationHostProof(s) {
		// The source worker ended before it could publish done. Its original
		// dispatch decision and the checkpointed host capture remain the owner;
		// never synthesize done or send another package command to retire it.
		terminal, terminalHash = "claim/decision", s.DecisionHash
	}
	if terminalHash == "" && s.Outcome == "retired_before_effect" && len(s.Evidence["producer.closed"]) > 0 {
		terminalHash = s.DecisionHash
		if s.Evidence["claim/decision"] != nil {
			terminal = "claim/decision"
		} else if s.Evidence["claim/retired"] != nil {
			terminal = "claim/retired"
		}
	}
	if terminalHash == "" {
		return s, errors.New("HARMONY_INSTALL_SOURCE_CLOSURE_UNCONFIRMED")
	}
	body := "set -eu; [ ! -L " + word(b.Root) + " ]; [ \"$(/bin/toybox stat -c '%d:%i:%u:%g:%a' " + word(b.Root) + ")\" = " + word(b.RootIdentity) + " ]; [ \"$(/bin/toybox sha256sum " + word(b.Root+"/"+terminal) + " | /bin/toybox cut -d ' ' -f 1)\" = " + word(terminalHash) + " ]; if [ -e " + word(b.Root+"/artifact.hap") + " ] || [ -L " + word(b.Root+"/artifact.hap") + " ]; then [ -f " + word(b.Root+"/artifact.hap") + " ]; [ ! -L " + word(b.Root+"/artifact.hap") + " ]; [ \"$(/bin/toybox sha256sum " + word(b.Root+"/artifact.hap") + " | /bin/toybox cut -d ' ' -f 1)\" = " + word(b.Plan.ArtifactHash) + " ]; /bin/toybox rm " + word(b.Root+"/artifact.hap") + "; fi; /bin/toybox fsync " + word(b.Root)
	_, err := p.installationShellVia(ctx, carrier, body, run)
	if err == nil {
		s.MaterialClosed = true
	}
	return s, err
}

func frozenInstallationArtifact(path string) (string, string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", "", errors.New("HARMONY_INSTALL_SOURCE_ARTIFACT_INVALID")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return "", "", errors.New("HARMONY_INSTALL_SOURCE_ARTIFACT_INVALID")
	}
	hash, err := providers.ArtifactHash(path)
	return hash, strconv.FormatInt(info.Size(), 10), err
}
func decodeInstallation(raw string) (installSourceBinding, error) {
	var b installSourceBinding
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&b); err != nil {
		return b, err
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return b, errors.New("HARMONY_INSTALL_SOURCE_BINDING_TRAILING_DATA")
	}
	return b, validateInstallSourceBinding(b)
}

// The same claim directory is the sole arbiter. A loser writes nothing, and a
// claim without its complete immutable record can never be adopted.
func (p *Provider) sealPartialInstallationOn(ctx context.Context, b installSourceBinding, carrier contracts.Device, run installationMutator) error {
	if b.Root != sourceRoot(b.Plan) || !sourceHex(sourceNonce(b)) {
		return sourceRecordMismatch("root")
	}
	body := `set -euC
umask 077
root=` + word(b.Root) + `
if [ ! -e "$root" ] && [ ! -L "$root" ]; then /bin/toybox mkdir -m 700 "$root"; /bin/toybox fsync /data/local/tmp; fi
[ -d "$root" ] && [ ! -L "$root" ]
uid=$(/bin/toybox id -u)
[ "$(/bin/toybox stat -c '%u:%a' "$root")" = "$uid:700" ]
metadata=$(/bin/toybox stat -c '%d:%i:%u:%g:%a' "$root")
` + func() string {
		if b.RootIdentity != "" {
			return `[ "$metadata" = ` + word(b.RootIdentity) + ` ]
`
		}
		return ""
	}() + `/bin/toybox mkdir -m 700 "$root/claim"
/bin/toybox fsync "$root"
claim=$(/bin/toybox stat -c '%d:%i:%u:%g:%a' "$root/claim")
printf 'retired-v1\n%s\n%s\n%s\n%s\n' ` + word(sourceNonce(b)) + ` ` + word(sourceBaseHash(b.Plan)) + ` "$metadata" "$claim" > "$root/claim/retired.tmp"
/bin/toybox fsync "$root/claim/retired.tmp"
/bin/toybox mv -n -T "$root/claim/retired.tmp" "$root/claim/retired"
[ ! -e "$root/claim/retired.tmp" ] && [ ! -L "$root/claim/retired" ]
[ "$(/bin/toybox stat -c '%d:%i:%u:%g:%a' "$root")" = "$metadata" ]
[ "$(/bin/toybox stat -c '%d:%i:%u:%g:%a' "$root/claim")" = "$claim" ]
/bin/toybox fsync "$root/claim/retired" "$root/claim" "$root"`
	_, err := p.installationShellVia(ctx, carrier, body, run)
	return err
}
