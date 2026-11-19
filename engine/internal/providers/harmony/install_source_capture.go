package harmony

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// This is the original command recorder's on-disk frame. A missing field must
// not acquire the zero value of a successful command during recovery.
type installationHostCapture struct {
	Diagnostics struct {
		StepID         string  `json:"stepId"`
		Stdout         *[]byte `json:"stdout"`
		Stderr         *[]byte `json:"stderr"`
		ExitCode       *int    `json:"exitCode"`
		OutputComplete *bool   `json:"outputComplete"`
		CommandError   string  `json:"commandError,omitempty"`
		ContextError   string  `json:"contextError,omitempty"`
		Signal         string  `json:"signal,omitempty"`
	} `json:"harmonyInstallDiagnostics"`
	Nonce      string `json:"nonce"`
	IntentHash string `json:"intentHash"`
	rawHash    string
	raw        []byte
}

func readInstallationCaptureFile(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("HARMONY_INSTALL_HOST_CAPTURE_INVALID")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, errors.Join(err, errors.New("HARMONY_INSTALL_HOST_CAPTURE_BUDGET"))
	}
	return raw, nil
}

func readInstallationHostCaptures(b installSourceBinding) (map[int]installationHostCapture, error) {
	captures := map[int]installationHostCapture{}
	count := 1
	if b.Plan.Operation == "reinstall" {
		count = 2
	}
	for number := 0; number < count; number++ {
		directory := installationCaptureDirectory(b, number)
		raw, err := readInstallationCaptureFile(filepath.Join(directory, "command.json"), installSourceRecordLimit)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return captures, err
		}
		var capture installationHostCapture
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err = decoder.Decode(&capture); err != nil {
			return captures, errors.New("HARMONY_INSTALL_HOST_CAPTURE_INVALID")
		}
		var extra any
		d := capture.Diagnostics
		if decoder.Decode(&extra) != io.EOF || capture.Nonce != sourceNonce(b) || !sourceHex(capture.IntentHash) ||
			d.StepID != "phase"+strconv.Itoa(number) || d.Stdout == nil || d.Stderr == nil || d.ExitCode == nil || d.OutputComplete == nil {
			return captures, errors.New("HARMONY_INSTALL_HOST_CAPTURE_INVALID")
		}
		for name, expected := range map[string][]byte{"stdout": *d.Stdout, "stderr": *d.Stderr} {
			actual, err := readInstallationCaptureFile(filepath.Join(directory, name), 256<<10)
			if err != nil {
				return captures, err
			}
			if !bytes.Equal(actual, expected) {
				return captures, errors.New("HARMONY_INSTALL_HOST_CAPTURE_BYTES_CHANGED")
			}
		}
		capture.rawHash = sourceHash(raw)
		capture.raw = raw
		captures[number] = capture
	}
	return captures, nil
}

func (c installationHostCapture) phase(kind string) installSourcePhase {
	d := c.Diagnostics
	complete := *d.OutputComplete && d.ContextError == "" && d.Signal == "" && *d.ExitCode >= 0 && *d.ExitCode <= 255
	return installSourcePhase{Kind: kind, IntentHash: c.IntentHash, Stdout: *d.Stdout, Stderr: *d.Stderr,
		ExitCode: *d.ExitCode, ReceiptHash: c.rawHash, Outcome: "unknown", OutputComplete: complete}
}

// Store each original payload once, retaining the exact metadata frame's hash.
// The base64 copies in command.json do not consume the source evidence budget a
// second time. They have already been checked against both original files.
func addInstallationHostEvidence(evidence map[string][]byte, number int, c installationHostCapture) {
	prefix := "host.phase" + strconv.Itoa(number)
	d := c.Diagnostics
	metadata, _ := json.Marshal(struct {
		Nonce, IntentHash, CommandHash, StdoutHash, StderrHash string
		ExitCode                                               int
		OutputComplete                                         bool
		CommandError, ContextError, Signal                     string
	}{c.Nonce, c.IntentHash, c.rawHash, sourceHash(*d.Stdout), sourceHash(*d.Stderr), *d.ExitCode, *d.OutputComplete, d.CommandError, d.ContextError, d.Signal})
	evidence[prefix+".command"] = metadata
	evidence[prefix+".stdout"], evidence[prefix+".stderr"] = *d.Stdout, *d.Stderr
}

// A command return and source publication are separate facts. In particular,
// losing the post-command identity read must not erase the original dispatch.
func installationFailureSnapshot(b installSourceBinding, cause error) installSourceSnapshot {
	s := installSourceSnapshot{Binding: b, Outcome: "unknown", FailureStage: "source_dispatch", FailureCauses: providers.FailureCauses(cause)}
	captures, err := readInstallationHostCaptures(b)
	evidence := map[string][]byte{}
	for number, capture := range captures {
		addInstallationHostEvidence(evidence, number, capture)
	}
	if len(captures) > 0 {
		s.FailureStage = "command_returned_publication_unconfirmed"
		var coded *providers.CodedCause
		if errors.As(cause, &coded) && coded.Code == "HARMONY_DEBUG_CARRIER_IDENTITY_UNCONFIRMED" {
			s.FailureStage = "post_command_identity"
		}
	}
	if err != nil {
		s.FailureCauses = append(s.FailureCauses, err.Error())
	}
	failure, _ := json.Marshal(struct {
		Stage  string   `json:"stage"`
		Causes []string `json:"causes"`
	}{s.FailureStage, s.FailureCauses})
	evidence["host.failure"] = failure
	s.Evidence, err = installationEvidence(evidence)
	if err != nil {
		s.FailureCauses = append(s.FailureCauses, err.Error())
	}
	return s
}

// Inspection never re-reserves, uploads, completes, or repeats a command. It
// joins the original host capture to the original immutable device intent and
// single-command gate, then requires the actual producer birth to have ended.
func (p *Provider) reconcileInstallationCapturesOn(ctx context.Context, s installSourceSnapshot, records map[string][]byte, carrier contracts.Device) (installSourceSnapshot, error) {
	captures, err := readInstallationHostCaptures(s.Binding)
	if err != nil || len(captures) == 0 {
		return s, err
	}
	b := s.Binding
	evidence, err := installationEvidence(records)
	if err != nil {
		return s, err
	}
	phases := append([]installSourcePhase{}, s.Phases...)
	used := 0
	var terminalReceipt []byte
	for number := 0; number < 2; number++ {
		capture, exists := captures[number]
		if !exists {
			continue
		}
		prefix := "phase" + strconv.Itoa(number)
		if records[prefix+".not-dispatched"] != nil {
			return s, sourceRecordMismatch("host_capture_not_dispatched")
		}
		if records[prefix+".result"] != nil {
			continue // The original source receipt already owns this phase.
		}
		kind := "install"
		if b.Plan.Operation == "reinstall" && number == 0 {
			kind = "uninstall"
		}
		if number != len(phases) || number == 1 && (b.Plan.Operation != "reinstall" || phases[0].Outcome != "settled_ok") ||
			!sourceLinesMatch(records[prefix+".intent"], "intent-v1", sourceNonce(b), b.ReadyHash, s.DecisionHash, strconv.Itoa(number), kind) ||
			capture.IntentHash != sourceHash(records[prefix+".intent"]) {
			return s, sourceRecordMismatch("host_capture_intent")
		}
		phase := capture.phase(kind)
		for name, raw := range map[string][]byte{"stdout": phase.Stdout, "stderr": phase.Stderr} {
			if original := records[prefix+"."+name]; original != nil && !bytes.Equal(original, raw) {
				return s, sourceRecordMismatch("host_capture_output")
			}
		}
		reservation, err := p.inspectInstallationReservationOn(ctx, s, records, number, capture.IntentHash, carrier)
		if err != nil {
			return s, err
		}
		if phase.OutputComplete {
			phase.Outcome, phase.ErrorCode = installationCommandOutcome(b.Plan, kind, phase.ExitCode, phase.Stdout, phase.Stderr)
		}
		phases = append(phases, phase)
		addInstallationHostEvidence(evidence, number, capture)
		evidence["host."+prefix+".reservation"] = reservation
		terminalReceipt = capture.raw
		used++
	}
	if used == 0 {
		return s, nil
	}
	if hash, size, err := frozenInstallationArtifact(b.Plan.Artifact); err != nil || hash != b.Plan.ArtifactHash || size != b.Plan.ArtifactSize {
		return s, errors.New("HARMONY_INSTALL_SOURCE_ARTIFACT_CHANGED")
	}
	s.Evidence, err = installationEvidence(evidence)
	if err != nil {
		return s, err
	}
	s.Phases = phases
	raw, closed, err := p.inspectInstallationProducerOn(ctx, b, carrier)
	if err != nil || !closed {
		return s, err
	}
	if err := p.verifyDeviceIdentity(ctx, carrier); err != nil {
		s.FailureStage, s.FailureCauses = "reconcile_identity", providers.FailureCauses(err)
		return s, err
	}
	s.ProducerClosed = true
	s.Evidence["producer.closed"] = raw
	bounded, err := installationEvidence(s.Evidence)
	if err != nil {
		return s, err
	}
	s.Evidence = bounded
	outcome := installationPhasesOutcome(b.Plan.Operation, phases)
	if outcome != "unknown" && len(terminalReceipt) > 512<<10 {
		return s, errors.New("HARMONY_INSTALL_SOURCE_EVIDENCE_BUDGET")
	}
	s.Outcome = outcome
	if s.Outcome != "unknown" {
		s.Proof = installationHostProof(s)
		s.TerminalReceipt = append([]byte{}, terminalReceipt...)
		// This is when the complete bound evidence was observed, not a fabricated
		// device-side done timestamp. DoneHash and Evidence["done"] stay absent.
		s.DoneAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	return s, nil
}

func installationHostProof(s installSourceSnapshot) string {
	if len(s.Evidence["host.phase0.command"]) == 0 && len(s.Evidence["host.phase1.command"]) == 0 {
		return ""
	}
	immutable := map[string][]byte{}
	for name, raw := range s.Evidence {
		if name != "producer.closed" && !installationSupplementalRecord(name) {
			immutable[name] = raw
		}
	}
	hash, _ := sourceJSONHash(immutable)
	return "harmony-install-source:" + sourceNonce(s.Binding) + ":" + hash
}

func (p *Provider) inspectInstallationReservation(ctx context.Context, s installSourceSnapshot, records map[string][]byte, number int, intent string) ([]byte, error) {
	return p.inspectInstallationReservationOn(ctx, s, records, number, intent, s.Binding.Plan.Device)
}

func (p *Provider) inspectInstallationReservationOn(ctx context.Context, s installSourceSnapshot, records map[string][]byte, number int, intent string, carrier contracts.Device) ([]byte, error) {
	b := s.Binding
	prefix := "phase" + strconv.Itoa(number)
	claim, ok := linesRecord(records["claim/owner"], 8)
	if !ok || !sourceDirectoryIdentity(claim[7]) {
		return nil, sourceRecordMismatch("claim")
	}
	body := `set -eu
root=` + word(b.Root) + `
[ ! -L "$root" ]
[ "$(/bin/toybox stat -c '%d:%i:%u:%g:%a' "$root")" = ` + word(b.RootIdentity) + ` ]
[ -d "$root/claim" ]
[ ! -L "$root/claim" ]
[ "$(/bin/toybox stat -c '%d:%i:%u:%g:%a' "$root/claim")" = ` + word(claim[7]) + ` ]
for item in ` + word("job:"+b.JobHash) + ` ` + word("ready:"+b.ReadyHash) + ` ` + word("claim/owner:"+sourceHash(records["claim/owner"])) + ` ` + word("claim/decision:"+s.DecisionHash) + ` ` + word(prefix+".intent:"+intent) + `; do
  name=${item%:*}; expected=${item##*:}
  [ -f "$root/$name" ]
  [ ! -L "$root/$name" ]
  [ "$(/bin/toybox sha256sum "$root/$name" | /bin/toybox cut -d ' ' -f 1)" = "$expected" ]
done
[ -d "$root/` + prefix + `.command-owner" ]
[ ! -L "$root/` + prefix + `.command-owner" ]
owner=$(/bin/toybox stat -c '%d:%i:%u:%g:%a' "$root/` + prefix + `.command-owner")
[ "$(/bin/toybox stat -c '%d:%u:%a' "$root/` + prefix + `.command-owner")" = ` + word(strings.Split(b.RootIdentity, ":")[0]+":"+b.UID+":700") + ` ]
[ ! -e "$root/` + prefix + `.not-dispatched" ]
[ ! -L "$root/` + prefix + `.not-dispatched" ]
[ "$(/bin/toybox stat -c '%d:%i:%u:%g:%a' "$root")" = ` + word(b.RootIdentity) + ` ]
printf 'command-owner-v1\n%s\n%s\n%s\n' ` + word(sourceNonce(b)) + ` ` + word(intent) + ` "$owner"`
	raw, err := p.installationShell(ctx, carrier, body)
	if err != nil {
		return nil, err
	}
	fields, ok := linesRecord(raw, 4)
	if !ok || fields[0] != "command-owner-v1" || fields[1] != sourceNonce(b) || fields[2] != intent || !sourceDirectoryIdentity(fields[3]) {
		return nil, sourceRecordMismatch("command_owner")
	}
	owner := strings.Split(fields[3], ":")
	if owner[0] != strings.Split(b.RootIdentity, ":")[0] || owner[2] != b.UID {
		return nil, sourceRecordMismatch("command_owner")
	}
	return raw, nil
}
