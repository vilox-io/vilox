package harmony

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

type editorExitReadError struct {
	Code   string
	Output []byte
	Cause  error
}

func (e *editorExitReadError) Error() string { return e.Code }
func (e *editorExitReadError) Unwrap() error { return e.Cause }

// This is a new retirement observation, not a reconstructed CLI receipt.
type editorJobFailure struct {
	Code        string                 `json:"code"`
	Causes      []string               `json:"causes"`
	ReadOutputs [][]byte               `json:"readOutputs"`
	Commands    []editorCommandFailure `json:"commands"`
}
type editorCommandFailure struct {
	Tool           string   `json:"tool"`
	Args           []string `json:"args"`
	ExitCode       int      `json:"exitCode"`
	Signal         string   `json:"signal"`
	ContextError   string   `json:"contextError"`
	Stdout         []byte   `json:"stdout"`
	Stderr         []byte   `json:"stderr"`
	OutputComplete bool     `json:"outputComplete"`
}

func editorFailure(err error) *editorJobFailure {
	if err == nil {
		return nil
	}
	f := &editorJobFailure{Code: err.Error(), Causes: providers.FailureCauses(err)}
	var visit func(error)
	visit = func(current error) {
		if current == nil {
			return
		}
		if read, ok := current.(*editorExitReadError); ok {
			f.ReadOutputs = append(f.ReadOutputs, read.Output)
		}
		if command, ok := current.(*providers.CommandError); ok {
			value := editorCommandFailure{Tool: command.Tool, Args: command.Args, ExitCode: command.ExitCode, Stdout: command.Stdout, Stderr: command.Stderr, OutputComplete: command.OutputComplete}
			if command.Signal != nil {
				value.Signal = command.Signal.String()
			}
			if command.ContextErr != nil {
				value.ContextError = command.ContextErr.Error()
			}
			f.Commands = append(f.Commands, value)
		}
		if joined, ok := current.(interface{ Unwrap() []error }); ok {
			for _, child := range joined.Unwrap() {
				visit(child)
			}
		} else {
			visit(errors.Unwrap(current))
		}
	}
	visit(err)
	return f
}

type editorRootObservation struct {
	ShellUID string `json:"shellUid"`
	ShellGID string `json:"shellGid"`
	Identity string `json:"identity"` // Empty only after a completed absence observation.
	Fence    string `json:"fence"`
}

type editorRetirementIntent struct {
	Owner       runnerDiagnosticOwner `json:"owner"`
	Job         editorCaptureJob      `json:"originalJob"`
	Carrier     contracts.Device      `json:"carrier"`
	Root        editorRootObservation `json:"initialRoot"`
	ExitFailure *editorJobFailure     `json:"exitReadFailure"`
	ObservedAt  string                `json:"observedAt"`
}

type editorProcessObservation struct {
	PID    int      `json:"pid"`
	Name   string   `json:"name"`
	Raw    []byte   `json:"raw"`
	Args   []string `json:"args"`
	Exited bool     `json:"snapshotPidExited"`
}

type editorRetirementObservation struct {
	Owner               runnerDiagnosticOwner      `json:"owner"`
	Job                 editorCaptureJob           `json:"originalJob"`
	Stage               string                     `json:"stage"`
	InitialRoot         *editorRootObservation     `json:"initialRoot,omitempty"`
	InitialRootComplete bool                       `json:"initialRootComplete"`
	ExitFailure         *editorJobFailure          `json:"exitReadFailure,omitempty"`
	IntentHash          string                     `json:"intentHash"`
	Gate                *editorRootObservation     `json:"gate,omitempty"`
	Host                []byte                     `json:"hostInventory,omitempty"`
	HostComplete        bool                       `json:"hostComplete"`
	Remote              []byte                     `json:"remoteInventory,omitempty"`
	Shells              []editorProcessObservation `json:"shells,omitempty"`
	ShellsComplete      bool                       `json:"shellsComplete"`
	UiTest              []uiTestArguments          `json:"uitest,omitempty"`
	UiTestComplete      bool                       `json:"uitestComplete"`
	Failure             *editorJobFailure          `json:"failure,omitempty"`
	ObservedAt          string                     `json:"observedAt"`
}

type editorRetirementTerminal struct {
	IntentHash  string                      `json:"intentHash"`
	State       string                      `json:"state"`
	ExitState   string                      `json:"exitState"`
	Observation editorRetirementObservation `json:"observation"`
}

func (p *Provider) editorRetirementDir(r contracts.PreparationRecord, job editorCaptureJob) string {
	return filepath.Join(p.runnerDiagnosticDir(r), "editor-retirements", job.Nonce)
}

func (p *Provider) editorJobRetirementExists(r contracts.PreparationRecord, job editorCaptureJob) (bool, error) {
	_, err := os.Stat(filepath.Join(p.editorRetirementDir(r, job), "intent.json"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// root itself is the original script's exclusive mkdir gate. Never remove it,
// even if the original dump never started. The new child directory names only
// this retirement intent; it makes no claim about the root's historical owner.
func editorFence(intent editorRetirementIntent) string {
	hash, _ := sourceJSONHash(intent)
	return editorJobRoot(intent.Job) + "/retired-" + hash
}

func editorRootScript(root, fence string) string {
	q := word(root)
	script := "set -eu\nexec 2>&1\nprintf 'VILOX_EDITOR_ROOT\\n'\nid -u\nid -g\n[ ! -L " + q + " ]\nif [ -e " + q + " ]; then\n[ -d " + q + " ]\n/bin/toybox stat -c '%d:%i:%u:%g:%a' " + q + "\nelse\nprintf 'absent\\n'\nfi\n"
	if fence != "" {
		script += "[ ! -L " + word(fence) + " ] && [ -d " + word(fence) + " ]\n/bin/toybox fsync " + word(fence) + " " + q + " /data/local/tmp\n/bin/toybox stat -c '%d:%i:%u:%g:%a' " + word(fence) + "\n"
	}
	return script
}

func parseEditorRoot(raw []byte, fenced bool) (editorRootObservation, error) {
	var result editorRootObservation
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	want := 4
	if fenced {
		want++
	}
	if len(lines) != want || lines[0] != "VILOX_EDITOR_ROOT" || !sourceDecimal(lines[1], false) || !sourceDecimal(lines[2], false) {
		return result, errors.New("HARMONY_EDITOR_ROOT_UNCONFIRMED")
	}
	result.ShellUID, result.ShellGID = lines[1], lines[2]
	valid := func(identity string) bool {
		parts := strings.Split(identity, ":")
		return sourceDirectoryIdentity(identity) && parts[2] == result.ShellUID && parts[3] == result.ShellGID
	}
	if lines[3] != "absent" {
		if !valid(lines[3]) {
			return result, errors.New("HARMONY_EDITOR_ROOT_OWNER_CHANGED")
		}
		result.Identity = lines[3]
	}
	if fenced {
		if result.Identity == "" || !valid(lines[4]) {
			return result, errors.New("HARMONY_EDITOR_GATE_UNCONFIRMED")
		}
		result.Fence = lines[4]
	}
	return result, nil
}

func (p *Provider) observeEditorRoot(ctx context.Context, carrier contracts.Device, root, fence string) (editorRootObservation, error) {
	raw, err := p.installationShell(ctx, carrier, editorRootScript(root, fence))
	if err != nil {
		return editorRootObservation{}, &editorExitReadError{Code: "HARMONY_EDITOR_ROOT_UNCONFIRMED", Output: raw, Cause: err}
	}
	observation, err := parseEditorRoot(raw, fence != "")
	if err != nil {
		return observation, &editorExitReadError{Code: "HARMONY_EDITOR_ROOT_UNCONFIRMED", Output: raw, Cause: err}
	}
	return observation, nil
}

func (p *Provider) retireEditorJob(ctx context.Context, r contracts.PreparationRecord, job editorCaptureJob, exitErr error) (resultErr error) {
	dir := p.editorRetirementDir(r, job)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	observation := editorRetirementObservation{Owner: diagnosticOwner(r), Job: job, Stage: "root_preflight", ExitFailure: editorFailure(exitErr)}
	recordAttempt := true
	defer func() {
		if recordAttempt {
			observation.ObservedAt = store.Now()
			observation.Failure = editorFailure(resultErr)
			resultErr = errors.Join(resultErr, createRunnerReceipt(filepath.Join(dir, store.ID("observation")+".json"), observation))
		}
	}()
	path := filepath.Join(dir, "intent.json")
	var intent editorRetirementIntent
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if exitErr == nil {
			return errors.New("HARMONY_EDITOR_RETIREMENT_INTENT_REQUIRED")
		}
		root, err := p.observeEditorRoot(ctx, r.BaseDevice, editorJobRoot(job), "")
		observation.InitialRoot = &root
		observation.InitialRootComplete = err == nil
		if err != nil {
			return errors.Join(exitErr, err)
		}
		intent = editorRetirementIntent{Owner: diagnosticOwner(r), Job: job, Carrier: r.BaseDevice, Root: root, ExitFailure: editorFailure(exitErr), ObservedAt: store.Now()}
		if err = createRunnerReceipt(path, intent); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if err = contracts.DecodeJSON(raw, &intent); err != nil {
		return err
	}
	if intent.Owner != diagnosticOwner(r) || !reflect.DeepEqual(intent.Job, job) || intent.Job.ExitCode != nil || intent.Carrier.DeviceID != r.DeviceID || intent.Carrier.PlatformIdentityRef != r.BaseDevice.PlatformIdentityRef || intent.Carrier.DebugTarget != r.BaseDevice.DebugTarget || intent.Carrier.BootIdentity != r.BaseDevice.BootIdentity || intent.Carrier.SessionID != r.BaseDevice.SessionID || intent.Carrier.ConnectionGeneration != r.BaseDevice.ConnectionGeneration || intent.Carrier.PreparationID != r.BaseDevice.PreparationID || intent.Carrier.Platform != r.BaseDevice.Platform || intent.Carrier.Kind != r.BaseDevice.Kind || intent.ExitFailure == nil || intent.ObservedAt == "" {
		return errors.New("HARMONY_EDITOR_RETIREMENT_OWNER_CHANGED")
	}
	hash, err := sourceJSONHash(intent)
	if err != nil {
		return err
	}
	terminalPath := filepath.Join(dir, "terminal.json")
	raw, err = os.ReadFile(terminalPath)
	if err == nil {
		var terminal editorRetirementTerminal
		if err := contracts.DecodeJSON(raw, &terminal); err != nil {
			return err
		}
		if err := validateEditorTerminal(terminal, intent); err != nil {
			return err
		}
		recordAttempt = false
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	observation.IntentHash = hash
	observation.Stage = "gate"
	if err := p.verifyDeviceIdentity(ctx, r.BaseDevice); err != nil {
		return err
	}
	// The durable dispatch record precedes the only gate mutation. On loss of
	// its response subsequent closure only observes; it never repeats a dump.
	dispatch := filepath.Join(dir, "dispatch.json")
	if _, err = os.Stat(dispatch); errors.Is(err, os.ErrNotExist) {
		if err = createRunnerReceipt(dispatch, map[string]string{"intentHash": hash, "state": "admitted", "at": store.Now()}); err != nil {
			return err
		}
		root, fence := word(editorJobRoot(job)), word(editorFence(intent))
		script := "set -eu\nexec 2>&1\numask 077\n[ ! -L " + root + " ]\n"
		if intent.Root.Identity == "" {
			// One mkdir races the original sender. Only an actually existing,
			// qualified directory can explain this failed mkdir; never retry it.
			script += "if mkdir_error=$(mkdir " + root + " 2>&1); then :; else\n[ ! -L " + root + " ] && [ -d " + root + " ] || { printf '%s\\n' \"$mkdir_error\"; exit 73; }\nfi\n"
		}
		script += "[ ! -L " + root + " ] && [ -d " + root + " ]\n"
		if intent.Root.Identity != "" {
			script += "[ \"$(/bin/toybox stat -c '%d:%i:%u:%g:%a' " + root + ")\" = " + word(intent.Root.Identity) + " ]\n"
		}
		script += "[ \"$(id -u)\" = " + word(intent.Root.ShellUID) + " ] && [ \"$(id -g)\" = " + word(intent.Root.ShellGID) + " ]\n[ \"$(/bin/toybox stat -c '%u:%g:%a' " + root + ")\" = " + word(intent.Root.ShellUID+":"+intent.Root.ShellGID+":700") + " ]\nmkdir " + fence + "\n"
		if raw, err = p.installationShell(ctx, r.BaseDevice, script); err != nil {
			return &editorExitReadError{Code: "HARMONY_EDITOR_GATE_UNCONFIRMED", Output: raw, Cause: err}
		}
	} else if err != nil {
		return err
	} else {
		var admitted struct {
			IntentHash string `json:"intentHash"`
			State      string `json:"state"`
			At         string `json:"at"`
		}
		raw, err := os.ReadFile(dispatch)
		if err != nil {
			return err
		}
		if contracts.DecodeJSON(raw, &admitted) != nil || admitted.IntentHash != hash || admitted.State != "admitted" || admitted.At == "" {
			return errors.New("HARMONY_EDITOR_RETIREMENT_DISPATCH_CHANGED")
		}
	}
	gate, err := p.observeEditorRoot(ctx, r.BaseDevice, editorJobRoot(job), editorFence(intent))
	if err != nil {
		return err
	}
	observation.Gate = &gate
	if gate.ShellUID != intent.Root.ShellUID || gate.ShellGID != intent.Root.ShellGID || intent.Root.Identity != "" && gate.Identity != intent.Root.Identity {
		return errors.New("HARMONY_EDITOR_ROOT_OWNER_CHANGED")
	}
	observation.Stage = "producers"
	if err = p.observeEditorProducers(ctx, r.BaseDevice, editorJobRoot(job), &observation); err != nil {
		return err
	}
	after, err := p.observeEditorRoot(ctx, r.BaseDevice, editorJobRoot(job), editorFence(intent))
	if err != nil {
		return err
	}
	if after != gate {
		return errors.New("HARMONY_EDITOR_GATE_CHANGED")
	}
	if err = p.verifyDeviceIdentity(ctx, r.BaseDevice); err != nil {
		return err
	}
	observation.Stage = "producer_closed"
	observation.ObservedAt = store.Now()
	terminal := editorRetirementTerminal{IntentHash: hash, State: "producer_closed", ExitState: "exit_code_unknown", Observation: observation}
	return createRunnerReceipt(terminalPath, terminal)
}

func validateEditorTerminal(t editorRetirementTerminal, intent editorRetirementIntent) error {
	hash, err := sourceJSONHash(intent)
	if err != nil {
		return err
	}
	if t.IntentHash != hash || t.State != "producer_closed" || t.ExitState != "exit_code_unknown" || t.Observation.IntentHash != hash || t.Observation.Owner != intent.Owner || !reflect.DeepEqual(t.Observation.Job, intent.Job) || t.Observation.Stage != "producer_closed" || t.Observation.Gate == nil || !t.Observation.HostComplete || !t.Observation.ShellsComplete || !t.Observation.UiTestComplete || t.Observation.Failure != nil || t.Observation.ObservedAt == "" {
		return errors.New("HARMONY_EDITOR_RETIREMENT_TERMINAL_INVALID")
	}
	gate := t.Observation.Gate
	if !sourceDirectoryIdentity(gate.Identity) || !sourceDirectoryIdentity(gate.Fence) || gate.ShellUID != intent.Root.ShellUID || gate.ShellGID != intent.Root.ShellGID || intent.Root.Identity != "" && gate.Identity != intent.Root.Identity || len(t.Observation.Host) == 0 || len(t.Observation.Remote) == 0 || len(t.Observation.UiTest) != 0 {
		return errors.New("HARMONY_EDITOR_RETIREMENT_TERMINAL_INVALID")
	}
	return nil
}

func (p *Provider) observeEditorProducers(ctx context.Context, carrier contracts.Device, root string, o *editorRetirementObservation) error {
	raw, err := providers.Run(ctx, providers.Command{Tool: "/bin/ps", Args: []string{"-axww", "-o", "uid=,pid=,command="}, RequireEmptyStderr: true})
	o.Host = raw
	if err != nil {
		return err
	}
	if len(raw) == 0 || len(raw) >= 4<<20 || raw[len(raw)-1] != '\n' {
		return errors.New("HARMONY_EDITOR_HOST_INVENTORY_UNCONFIRMED")
	}
	hostPresent := false
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || !sourceDecimal(fields[1], true) {
			return errors.New("HARMONY_EDITOR_HOST_INVENTORY_UNCONFIRMED")
		}
		// macOS ps reports the nobody account as signed UID -2.
		uid, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil || strconv.FormatInt(uid, 10) != fields[0] {
			return errors.New("HARMONY_EDITOR_HOST_INVENTORY_UNCONFIRMED")
		}
		if strings.Contains(strings.Join(fields[2:], " "), root) {
			hostPresent = true
		}
	}
	o.HostComplete = true
	if hostPresent {
		return errors.New("HARMONY_EDITOR_HOST_SENDER_STILL_PRESENT")
	}
	raw, err = p.shell(ctx, carrier, []string{"ps", "-A", "-o", "PID,NAME"})
	o.Remote = raw
	if err != nil {
		return err
	}
	rows, err := completeProcessTable(raw)
	if err != nil {
		return err
	}
	remotePresent := false
	for pid, name := range rows {
		if name != "sh" && name != "aa" {
			continue
		}
		process := editorProcessObservation{PID: pid, Name: name}
		raw, err = p.shell(ctx, carrier, []string{"od", "-An", "-tx1", "-v", "/proc/" + strconv.Itoa(pid) + "/cmdline"})
		process.Raw = raw
		if err == nil {
			process.Args, err = uiTestProcessArguments(raw)
			if err != nil {
				process.Exited, err = p.nativeLauncherSnapshotPIDExited(ctx, carrier, pid)
				if err == nil && !process.Exited {
					err = errors.New("HARMONY_EDITOR_SHELL_IDENTITY_UNCONFIRMED")
				}
			}
		}
		o.Shells = append(o.Shells, process)
		if err != nil {
			return err
		}
		for _, arg := range process.Args {
			if strings.Contains(arg, root) {
				remotePresent = true
			}
		}
	}
	o.ShellsComplete = true
	if remotePresent {
		return errors.New("HARMONY_EDITOR_REMOTE_SENDER_STILL_PRESENT")
	}
	o.UiTest, err = p.uiTestProcesses(ctx, carrier)
	if err != nil {
		return err
	}
	o.UiTestComplete = true
	// A surviving daemon could service a CLI after its shell exits. Original
	// preparation teardown precedes any new controller, so require the complete
	// UiTest inventory empty, without stopping another owner's process.
	if len(o.UiTest) != 0 {
		return errors.New("HARMONY_EDITOR_UITEST_STILL_PRESENT")
	}
	return nil
}

// Called by the existing pinned preparation archive before RemoveAll. Unknown
// reads and every independent observation remain private, owned evidence.
func (p *Provider) editorRetirementDiagnostics(r contracts.PreparationRecord, metadata map[string]string) ([]providers.PreparationDiagnostic, error) {
	var result []providers.PreparationDiagnostic
	validJob := func(job editorCaptureJob, nonce string) bool {
		return job.PreparationID == r.PreparationID && job.DeviceID == r.DeviceID && job.SourceHash == providers.BindingString(r, "harmonyEditorSourceHash") && job.Nonce == nonce && len(nonce) == 32 && !strings.ContainsAny(nonce, "/\\")
	}
	jobs, err := os.ReadDir(editorJobsDir(p, r))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	for _, entry := range jobs {
		raw, err := os.ReadFile(filepath.Join(editorJobsDir(p, r), entry.Name()))
		if err != nil {
			return result, err
		}
		var job editorCaptureJob
		if contracts.DecodeJSON(raw, &job) != nil || !validJob(job, strings.TrimSuffix(entry.Name(), ".json")) || entry.Name() != job.Nonce+".json" {
			return result, errors.New("HARMONY_EDITOR_JOB_OWNER_CHANGED")
		}
		kind := "harmony-editor-job-exit"
		if job.ExitCode == nil {
			dir := p.editorRetirementDir(r, job)
			body, err := os.ReadFile(filepath.Join(dir, "intent.json"))
			if err != nil {
				return result, err
			}
			var intent editorRetirementIntent
			if contracts.DecodeJSON(body, &intent) != nil || intent.Owner != diagnosticOwner(r) || !reflect.DeepEqual(intent.Job, job) {
				return result, errors.New("HARMONY_EDITOR_RETIREMENT_OWNER_CHANGED")
			}
			body, err = os.ReadFile(filepath.Join(dir, "terminal.json"))
			if err != nil {
				return result, err
			}
			var terminal editorRetirementTerminal
			if err = contracts.DecodeJSON(body, &terminal); err != nil {
				return result, err
			}
			if err = validateEditorTerminal(terminal, intent); err != nil {
				return result, err
			}
			kind = "harmony-editor-job-unknown"
		} else if *job.ExitCode < 0 || *job.ExitCode > 255 {
			return result, errors.New("HARMONY_EDITOR_EXIT_INVALID")
		}
		result = append(result, providers.PreparationDiagnostic{Kind: kind, Bytes: raw, Metadata: metadata})
	}
	root := filepath.Join(p.runnerDiagnosticDir(r), "editor-retirements")
	dirs, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	for _, dir := range dirs {
		if !dir.IsDir() || len(dir.Name()) != 32 || strings.ContainsAny(dir.Name(), "/\\") {
			return result, errors.New("HARMONY_EDITOR_RETIREMENT_RECORD_INVALID")
		}
		files, err := os.ReadDir(filepath.Join(root, dir.Name()))
		if err != nil {
			return result, err
		}
		for _, file := range files {
			if file.IsDir() || !strings.HasSuffix(file.Name(), ".json") {
				return result, errors.New("HARMONY_EDITOR_RETIREMENT_RECORD_INVALID")
			}
			body, err := os.ReadFile(filepath.Join(root, dir.Name(), file.Name()))
			if err != nil {
				return result, err
			}
			switch {
			case file.Name() == "intent.json":
				var intent editorRetirementIntent
				if contracts.DecodeJSON(body, &intent) != nil || intent.Owner != diagnosticOwner(r) || !validJob(intent.Job, dir.Name()) {
					return result, errors.New("HARMONY_EDITOR_RETIREMENT_OWNER_CHANGED")
				}
			case strings.HasPrefix(file.Name(), "observation_"):
				var observed editorRetirementObservation
				if contracts.DecodeJSON(body, &observed) != nil || observed.Owner != diagnosticOwner(r) || !validJob(observed.Job, dir.Name()) || observed.ObservedAt == "" {
					return result, errors.New("HARMONY_EDITOR_RETIREMENT_OWNER_CHANGED")
				}
			case file.Name() == "terminal.json", file.Name() == "dispatch.json":
				// Their intent/terminal binding was validated above for the retained
				// unknown job. A preflight-only attempt cannot produce these records.
				raw, err := os.ReadFile(filepath.Join(editorJobsDir(p, r), dir.Name()+".json"))
				if err != nil {
					return result, err
				}
				var job editorCaptureJob
				if contracts.DecodeJSON(raw, &job) != nil || job.ExitCode != nil {
					return result, errors.New("HARMONY_EDITOR_RETIREMENT_OWNER_CHANGED")
				}
			default:
				return result, errors.New("HARMONY_EDITOR_RETIREMENT_RECORD_INVALID")
			}
			result = append(result, providers.PreparationDiagnostic{Kind: "harmony-editor-job-retirement", Bytes: body, Metadata: metadata})
		}
	}
	return result, nil
}
