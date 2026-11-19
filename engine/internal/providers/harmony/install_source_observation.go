package harmony

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/webview"
)

var installationObservationFiles = []string{
	"phase0.capture", "phase0.capture.tmp", "phase0.stdout.tmp", "phase0.stderr.tmp",
	"phase1.capture", "phase1.capture.tmp", "phase1.stdout.tmp", "phase1.stderr.tmp",
	"launcher.stdout", "launcher.stderr",
}
var installationObservationDirectories = []string{"launch-owner", "worker-owner", "phase0.command-owner", "phase1.command-owner"}

// These are observations of the original shell job, not a native session or
// an installation receipt. Complete separates an observed absence from a read
// that has not completed. Raw producer bytes remain in the same Evidence map.
type installationSourceObservation struct {
	SourceID        string                     `json:"sourceId"`
	RootIdentity    string                     `json:"rootIdentity"`
	ObservedAt      string                     `json:"observedAt"`
	RemoteTime      int64                      `json:"remoteTime"`
	Files           map[string]bool            `json:"files"`
	Directories     map[string]string          `json:"directories"`
	FilesComplete   bool                       `json:"filesComplete"`
	WorkerComplete  bool                       `json:"workerComplete"`
	WorkerClosed    bool                       `json:"workerClosed"`
	WorkerUID       string                     `json:"workerUid,omitempty"`
	WorkerArguments []string                   `json:"workerArguments,omitempty"`
	HostComplete    bool                       `json:"hostComplete"`
	HostClosed      bool                       `json:"hostClosed"`
	RemoteComplete  bool                       `json:"remoteComplete"`
	RemoteClosed    bool                       `json:"remoteClosed"`
	Processes       []editorProcessObservation `json:"processes,omitempty"`
	Complete        bool                       `json:"complete"`
	Failure         string                     `json:"failure,omitempty"`
}

// The old immutable script is only used for its existing inspect/skip modes.
// Supplemental reads never replace it or publish files into its source root.
func installationObservationScript(s installSourceSnapshot) (string, map[string]bool) {
	b := s.Binding
	guard := "[ -d \"$root\" ] && [ ! -L \"$root\" ]\n[ \"$(/bin/toybox stat -c '%d:%i:%u:%g:%a' \"$root\")\" = " + word(b.RootIdentity) + " ]\n"
	guard += "[ \"$(/bin/toybox id -u)\" = " + word(b.UID) + " ]\n"
	immutable := map[string]string{"source.sh": b.ScriptHash}
	for _, name := range []string{"job", "prepared", "ready", "claim/owner", "claim/decision", "claim/retired", "phase0.intent", "phase0.not-dispatched", "phase0.result", "phase1.intent", "phase1.not-dispatched", "phase1.result", "done"} {
		if raw := s.Evidence[name]; raw != nil {
			immutable[name] = sourceHash(raw)
		}
	}
	names := make([]string, 0, len(immutable))
	for name := range immutable {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		path := word(b.Root + "/" + name)
		guard += "[ -f " + path + " ] && [ ! -L " + path + " ]\n[ \"$(/bin/toybox sha256sum " + path + " | /bin/toybox cut -d ' ' -f 1)\" = " + word(immutable[name]) + " ]\n"
	}
	body := "set -eu\nroot=" + word(b.Root) + "\n" + guard + `emit_text() {
  en=$1; et=$2
  ez=$(printf '%s\n' "$et" | /bin/toybox wc -c)
  eh=$(printf '%s\n' "$et" | /bin/toybox sha256sum); eh=${eh%% *}
  printf 'record %s %s %s\n' "$en" "$ez" "$eh"
  printf '%s\n' "$et" | /bin/toybox od -An -tx1 -v
  printf 'end\n'
}
emit_file() {
  en=$1; ep="$root/$en"
  if [ ! -e "$ep" ] && [ ! -L "$ep" ]; then printf 'missing %s\n' "$en"; return; fi
  [ -f "$ep" ] && [ ! -L "$ep" ]
  [ "$(/bin/toybox stat -c '%u' "$ep")" = "$(/bin/toybox id -u)" ]
  ez=$(/bin/toybox wc -c < "$ep"); [ "$ez" -le 262144 ]
  eh=$(/bin/toybox sha256sum "$ep"); eh=${eh%% *}
  printf 'record %s %s %s\n' "$en" "$ez" "$eh"
  /bin/toybox od -An -tx1 -v "$ep"; printf 'end\n'
  [ "$(/bin/toybox sha256sum "$ep" | /bin/toybox cut -d ' ' -f 1)" = "$eh" ]
}
emit_text source.time "$(/bin/toybox date +%s)"
`
	allowed := map[string]bool{"source.time": true}
	for _, name := range installationObservationFiles {
		allowed[name] = true
		body += "emit_file " + word(name) + "\n"
	}
	for _, name := range installationObservationDirectories {
		allowed[name] = true
		path := word(b.Root + "/" + name)
		body += "if [ ! -e " + path + " ] && [ ! -L " + path + " ]; then printf 'missing %s\\n' " + word(name) + "; else\n[ -d " + path + " ] && [ ! -L " + path + " ]\n"
		body += "[ \"$(/bin/toybox stat -c '%d:%u:%a' " + path + ")\" = " + word(strings.Split(b.RootIdentity, ":")[0]+":"+b.UID+":700") + " ]\nemit_text " + word(name) + " \"$(/bin/toybox stat -c '%d:%i:%u:%g:%a' " + path + ")\"\nfi\n"
	}
	return body + guard, allowed
}

func (p *Provider) inspectPreparationInstallationSource(ctx context.Context, b installSourceBinding, carrier contracts.Device) (s installSourceSnapshot, err error) {
	s, err = p.inspectInstallationOn(ctx, b, carrier)
	// The original inspector owns complete terminal proofs and retirement of
	// unclaimed gates. Additional process inventories are needed only to recover
	// a dispatched source whose terminal proof is still missing.
	if err != nil || s.Binding.Stage != "ready" || s.Decision != "dispatch" || s.Proof != "" {
		return s, err
	}
	o := installationSourceObservation{SourceID: s.Binding.Plan.SourceID, RootIdentity: s.Binding.RootIdentity, ObservedAt: store.Now(), Files: map[string]bool{}, Directories: map[string]string{}}
	defer func() {
		if err != nil {
			o.Failure = err.Error()
		}
		raw, marshalErr := json.Marshal(o)
		if marshalErr == nil {
			s.Evidence["source.observation"] = raw
		}
		bounded, budgetErr := installationEvidence(s.Evidence)
		if budgetErr == nil {
			s.Evidence = bounded
		}
		err = errors.Join(err, marshalErr, budgetErr)
	}()
	body, allowed := installationObservationScript(s)
	raw, readErr := p.installationShell(ctx, carrier, body)
	if readErr != nil {
		s.Evidence["source.observation.raw"] = raw
		return s, readErr
	}
	records, err := parseInstallSourceRecordSet(raw, allowed)
	if err != nil || len(records) != len(allowed) {
		s.Evidence["source.observation.raw"] = raw
		return s, errors.Join(err, errors.New("HARMONY_INSTALL_SOURCE_OBSERVATION_INCOMPLETE"))
	}
	for name, bytes := range records {
		if bytes != nil {
			s.Evidence[name] = bytes
		}
	}
	remoteTime := strings.TrimSuffix(string(records["source.time"]), "\n")
	o.RemoteTime, err = strconv.ParseInt(remoteTime, 10, 64)
	if err != nil || o.RemoteTime <= 0 || strconv.FormatInt(o.RemoteTime, 10) != remoteTime {
		return s, errors.New("HARMONY_INSTALL_SOURCE_TIME_UNCONFIRMED")
	}
	for _, name := range installationObservationFiles {
		o.Files[name] = records[name] != nil
	}
	for _, name := range installationObservationDirectories {
		identity := strings.TrimSuffix(string(records[name]), "\n")
		if records[name] != nil && !sourceDirectoryIdentity(identity) {
			return s, sourceRecordMismatch("command_owner")
		}
		o.Directories[name] = identity
	}
	if o.Directories["worker-owner"] != s.Binding.WorkerIdentity || o.Directories["launch-owner"] == "" {
		return s, sourceRecordMismatch("worker_owner")
	}
	o.FilesComplete = true
	if err = p.observeInstallationWorker(ctx, s.Binding, carrier, &s, &o); err != nil {
		return s, err
	}
	if err = p.observeInstallationSenders(ctx, s.Binding, carrier, &s, &o); err != nil {
		return s, err
	}
	o.Complete = true
	s.ProducerClosed = o.WorkerClosed && o.HostClosed && o.RemoteClosed
	if s.ProducerClosed {
		s.Evidence["producer.closed"] = append([]byte{}, s.Evidence["source.worker.after"]...)
	}
	if s.DoneHash == "" && s.Decision == "dispatch" && s.Binding.Plan.Operation == "install" {
		err = recoverInstallationPhase(&s, o)
	}
	return s, err
}

func (p *Provider) observeInstallationWorker(ctx context.Context, b installSourceBinding, carrier contracts.Device, s *installSourceSnapshot, o *installationSourceObservation) error {
	raw, closed, err := p.inspectInstallationProducerOn(ctx, b, carrier)
	s.Evidence["source.worker.before"] = raw
	if err != nil {
		return err
	}
	if closed {
		s.Evidence["source.worker.after"] = raw
		o.WorkerComplete, o.WorkerClosed = true, true
		return nil
	}
	raw, err = p.installationShell(ctx, carrier, "/bin/toybox cat /proc/"+b.PID+"/status")
	s.Evidence["source.worker.status"] = raw
	if err != nil {
		return err
	}
	o.WorkerUID, err = webview.ProcessUID(raw)
	if err != nil {
		return err
	}
	raw, err = p.shell(ctx, carrier, []string{"od", "-An", "-tx1", "-v", "/proc/" + b.PID + "/cmdline"})
	s.Evidence["source.worker.cmdline"] = raw
	if err != nil {
		return err
	}
	o.WorkerArguments, err = uiTestProcessArguments(raw)
	if err != nil {
		return err
	}
	raw, closed, err = p.inspectInstallationProducerOn(ctx, b, carrier)
	s.Evidence["source.worker.after"] = raw
	if err != nil {
		return err
	}
	if !closed && (o.WorkerUID != b.UID || len(o.WorkerArguments) == 0 || filepath.Base(o.WorkerArguments[0]) != "sh" || !reflect.DeepEqual(o.WorkerArguments[1:], []string{b.Root + "/source.sh", "worker", b.Root, sourceNonce(b), b.ScriptHash, b.JobHash})) {
		return sourceRecordMismatch("worker_process")
	}
	o.WorkerComplete, o.WorkerClosed = true, closed
	return nil
}

func (p *Provider) observeInstallationSenders(ctx context.Context, b installSourceBinding, carrier contracts.Device, s *installSourceSnapshot, o *installationSourceObservation) error {
	raw, err := providers.Run(ctx, providers.Command{Tool: "/bin/ps", Args: []string{"-axww", "-o", "uid=,pid=,command="}, RequireEmptyStderr: true})
	s.Evidence["source.host-processes"] = raw
	if err != nil {
		return err
	}
	if len(raw) == 0 || len(raw) >= 4<<20 || raw[len(raw)-1] != '\n' {
		return errors.New("HARMONY_INSTALL_HOST_INVENTORY_UNCONFIRMED")
	}
	o.HostClosed = true
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || !sourceDecimal(fields[1], true) {
			return errors.New("HARMONY_INSTALL_HOST_INVENTORY_UNCONFIRMED")
		}
		uid, parseErr := strconv.ParseInt(fields[0], 10, 64)
		if parseErr != nil || strconv.FormatInt(uid, 10) != fields[0] {
			return errors.New("HARMONY_INSTALL_HOST_INVENTORY_UNCONFIRMED")
		}
		command := strings.Join(fields[2:], " ")
		if strings.Contains(command, b.Root) || strings.Contains(command, b.Plan.Artifact) {
			o.HostClosed = false
		}
	}
	o.HostComplete = true
	raw, err = p.shell(ctx, carrier, []string{"ps", "-A", "-o", "PID,NAME"})
	s.Evidence["source.remote-processes"] = raw
	if err != nil {
		return err
	}
	rows, err := completeProcessTable(raw)
	if err != nil {
		return err
	}
	o.RemoteClosed = true
	for pid, name := range rows {
		if name != "sh" && name != "timeout" && name != "toybox" && name != "setsid" && name != "nohup" {
			continue
		}
		process := editorProcessObservation{PID: pid, Name: name}
		process.Raw, err = p.shell(ctx, carrier, []string{"od", "-An", "-tx1", "-v", "/proc/" + strconv.Itoa(pid) + "/cmdline"})
		if err == nil {
			process.Args, err = uiTestProcessArguments(process.Raw)
			if err != nil {
				process.Exited, err = p.nativeLauncherSnapshotPIDExited(ctx, carrier, pid)
				if err == nil && !process.Exited {
					err = errors.New("HARMONY_INSTALL_REMOTE_PROCESS_UNCONFIRMED")
				}
			}
		}
		o.Processes = append(o.Processes, process)
		if err != nil {
			return err
		}
		for _, arg := range process.Args {
			if strings.Contains(arg, b.Root) {
				o.RemoteClosed = false
			}
		}
	}
	o.RemoteComplete = true
	return nil
}

func installationObservation(s installSourceSnapshot) (installationSourceObservation, error) {
	var o installationSourceObservation
	err := contracts.DecodeJSON(s.Evidence["source.observation"], &o)
	if err != nil || !o.Complete || !o.FilesComplete || !o.WorkerComplete || !o.HostComplete || !o.RemoteComplete || o.SourceID != s.Binding.Plan.SourceID || o.RootIdentity != s.Binding.RootIdentity || len(o.Files) != len(installationObservationFiles) || len(o.Directories) != len(installationObservationDirectories) {
		return o, errors.New("HARMONY_INSTALL_SOURCE_OBSERVATION_INCOMPLETE")
	}
	for _, name := range installationObservationFiles {
		if _, ok := o.Files[name]; !ok {
			return o, errors.New("HARMONY_INSTALL_SOURCE_OBSERVATION_INCOMPLETE")
		}
	}
	for _, name := range installationObservationDirectories {
		if _, ok := o.Directories[name]; !ok {
			return o, errors.New("HARMONY_INSTALL_SOURCE_OBSERVATION_INCOMPLETE")
		}
	}
	return o, nil
}

// Compete only for an observed, unreserved original phase. The old script owns
// the mkdir and real not-dispatched receipt. A lost race is never taken over.
func (p *Provider) retireUnreservedInstallationPhase(ctx context.Context, s installSourceSnapshot, carrier contracts.Device) ([]byte, error) {
	if s.Decision != "dispatch" || s.Proof != "" || s.DoneHash != "" || s.Binding.Plan.Operation != "install" || s.Evidence["phase0.intent"] == nil || s.Evidence["phase0.result"] != nil || s.Evidence["phase0.not-dispatched"] != nil {
		return nil, nil
	}
	o, err := installationObservation(s)
	if err != nil {
		return nil, err
	}
	if !o.WorkerClosed || !o.HostClosed || !o.RemoteClosed || o.Directories["phase0.command-owner"] != "" {
		return nil, nil
	}
	for _, name := range []string{"phase0.capture", "phase0.capture.tmp", "phase0.stdout.tmp", "phase0.stderr.tmp"} {
		if o.Files[name] {
			return nil, nil
		}
	}
	deadline, err := time.Parse(time.RFC3339Nano, s.Binding.Plan.Deadline)
	if err != nil || o.RemoteTime < deadline.Unix() {
		return nil, nil
	}
	if s.Binding.ScriptHash != sourceHash([]byte(installationScript)) {
		return nil, errors.New("HARMONY_INSTALL_PHASE_RETIREMENT_SCRIPT_UNCONFIRMED")
	}
	if err := p.verifyDeviceIdentity(ctx, carrier); err != nil {
		return nil, err
	}
	return p.sourceCommandViaOn(ctx, s.Binding, carrier, "skip-command", providers.Run, "0", "deadline_elapsed_before_dispatch")
}

// Only original receipt bytes can resolve a phase after its worker ended.
// No done, platform exit code or stdout is synthesized by recovery.
func recoverInstallationPhase(s *installSourceSnapshot, o installationSourceObservation) error {
	if s.Evidence["phase0.intent"] == nil {
		return nil
	}
	if !s.ProducerClosed || o.Directories["phase0.command-owner"] == "" || s.Proof != "" {
		return nil
	}
	terminal := "phase0.not-dispatched"
	if s.Evidence[terminal] == nil {
		terminal = "phase0.result"
	}
	if s.Evidence[terminal] == nil {
		terminal = "phase0.capture"
		if !o.Files[terminal] {
			terminal += ".tmp"
		}
		if !o.Files[terminal] {
			return nil
		}
		if published, pending := s.Evidence["phase0.capture"], s.Evidence["phase0.capture.tmp"]; published != nil && pending != nil && !bytes.Equal(published, pending) {
			return sourceRecordMismatch("phase_capture")
		}
		capture, ok := linesRecord(s.Evidence[terminal], 6)
		if !ok || capture[0] != "capture-v1" || capture[1] != sourceNonce(s.Binding) || capture[2] != sourceHash(s.Evidence["phase0.intent"]) || !sourceDecimal(capture[3], false) {
			return sourceRecordMismatch("phase_capture")
		}
		code, err := strconv.Atoi(capture[3])
		if err != nil || code > 255 {
			return sourceRecordMismatch("phase_capture")
		}
		outputs := map[string][]byte{}
		for i, name := range []string{"stdout", "stderr"} {
			value := s.Evidence["phase0."+name]
			if pending := s.Evidence["phase0."+name+".tmp"]; value != nil && pending != nil && !bytes.Equal(value, pending) {
				return sourceRecordMismatch("phase_capture_output")
			}
			if value == nil {
				value = s.Evidence["phase0."+name+".tmp"]
			}
			if value == nil || sourceHash(value) != capture[4+i] {
				return sourceRecordMismatch("phase_capture_output")
			}
			outputs[name] = value
		}
		outcome, errorCode := installationCommandOutcome(s.Binding.Plan, "install", code, outputs["stdout"], outputs["stderr"])
		s.Phases = []installSourcePhase{{Kind: "install", IntentHash: capture[2], ExitCode: code, ReceiptHash: sourceHash(s.Evidence[terminal]), Outcome: outcome, ErrorCode: errorCode, OutputComplete: true, Stdout: outputs["stdout"], Stderr: outputs["stderr"]}}
	}
	if len(s.Phases) != 1 || s.Phases[0].ReceiptHash != sourceHash(s.Evidence[terminal]) {
		return sourceRecordMismatch("phase_receipt")
	}
	s.Outcome = installationPhasesOutcome("install", s.Phases)
	if s.Outcome == "unknown" {
		return nil
	}
	s.TerminalReceipt = append([]byte{}, s.Evidence[terminal]...)
	s.Proof = installationPhaseProof(*s)
	return nil
}

func installationPhaseProof(s installSourceSnapshot) string {
	if !s.ProducerClosed || s.Decision != "dispatch" || s.DoneHash != "" || len(s.Phases) != 1 || len(s.TerminalReceipt) == 0 || (s.Outcome != "settled_ok" && s.Outcome != "settled_error") {
		return ""
	}
	hash, _ := sourceJSONHash([]string{sourceNonce(s.Binding), s.Binding.ReadyHash, s.DecisionHash, s.Phases[0].IntentHash, sourceHash(s.TerminalReceipt), s.Outcome})
	return "harmony-install-source-phase:" + sourceNonce(s.Binding) + ":" + hash
}

func installationPhaseTerminal(s installSourceSnapshot) (string, string) {
	if s.Proof == "" || s.Proof != installationPhaseProof(s) {
		return "", ""
	}
	for _, name := range []string{"phase0.not-dispatched", "phase0.result", "phase0.capture", "phase0.capture.tmp"} {
		if raw := s.Evidence[name]; raw != nil && bytes.Equal(raw, s.TerminalReceipt) {
			return name, sourceHash(raw)
		}
	}
	return "", ""
}

func installationSupplementalRecord(name string) bool {
	if strings.HasPrefix(name, "source.") {
		return true
	}
	for _, supplemental := range append(append([]string{}, installationObservationFiles...), installationObservationDirectories...) {
		if name == supplemental {
			return true
		}
	}
	return false
}
