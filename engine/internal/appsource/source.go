// Package appsource retains one Authority-admitted App operation across the
// lifetimes of its RPC and Engine. It never opens the Engine Store or chooses
// another operation. A source is prepared once, dispatched once, and exits.
package appsource

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/errs"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"syscall"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

type Spec struct {
	SourceID    string               `json:"sourceId"`
	OperationID string               `json:"operationId"`
	WorkspaceID string               `json:"workspaceId"`
	PrincipalID string               `json:"principalId"`
	HoldID      string               `json:"holdId"`
	RequestHash string               `json:"requestHash"`
	Deadline    string               `json:"deadline"`
	Device      contracts.Device     `json:"device"`
	Request     providers.AppRequest `json:"request"`
	Retire      *RetirementTarget    `json:"retire,omitempty"`
}

type RetirementTarget struct {
	Installation *providers.AppInstallationCheckpoint `json:"installation,omitempty"`
	SourceID     string                               `json:"sourceId"`
	Kind         string                               `json:"kind"`
	Transaction  map[string]string                    `json:"transaction"`
}

type Identity struct {
	HostBoot string                           `json:"hostBoot"`
	Process  providers.RuntimeProcessIdentity `json:"process"`
}

type Binding struct {
	Spec     Spec     `json:"spec"`
	Identity Identity `json:"identity"`
}

type CommandResult struct {
	Number         int                               `json:"number"`
	Tool           string                            `json:"tool"`
	Args           []string                          `json:"args"`
	IntentAt       string                            `json:"intentAt"`
	Process        *providers.RuntimeProcessIdentity `json:"process,omitempty"`
	FinishedAt     string                            `json:"finishedAt,omitempty"`
	ExitCode       int                               `json:"exitCode"`
	Signal         string                            `json:"signal,omitempty"`
	ErrorCode      string                            `json:"errorCode,omitempty"`
	Stdout         []byte                            `json:"stdout,omitempty"`
	Stderr         []byte                            `json:"stderr,omitempty"`
	OutputComplete bool                              `json:"outputComplete"`
	ChildrenClosed bool                              `json:"childrenClosed"`
}

type Result struct {
	Outcome   string `json:"outcome"`
	Proof     string `json:"proof,omitempty"`
	ErrorCode string `json:"errorCode,omitempty"`
	At        string `json:"at"`
}

type Journal struct {
	Installation *providers.AppInstallationCheckpoint `json:"installation,omitempty"`
	Binding      Binding                              `json:"binding"`
	Commands     []CommandResult                      `json:"commands"`
	Transactions map[string]map[string]string         `json:"transactions"`
	Result       *Result                              `json:"result,omitempty"`
}

type Snapshot struct {
	InstallationTerminal        *InstallationTerminalCheckpoint `json:"installationTerminal,omitempty"`
	InstallationProducersClosed bool                            `json:"installationProducersClosed"`
	InstallationResolution      *InstallationResolution         `json:"installationResolution,omitempty"`
	Journal                     Journal                         `json:"journal"`
	Gate                        string                          `json:"gate"`
	Alive                       bool                            `json:"alive"`
	Closed                      bool                            `json:"closed"`
	Retirement                  *Retirement                     `json:"retirement,omitempty"`
	Resolution                  *FailureResolution              `json:"resolution,omitempty"`
}

// Retirement is independent of the original App outcome. Only Authority may
// supply the finality proof for the exact transaction already in this journal.
type Retirement struct {
	SourceID    string            `json:"sourceId"`
	Kind        string            `json:"kind"`
	Transaction map[string]string `json:"transaction"`
	Proof       string            `json:"proof"`
	At          string            `json:"at"`
}

type Manager struct {
	Root       string
	Executable string
	Args       []string
}

func New(root, executable string, args ...string) *Manager {
	return &Manager{Root: root, Executable: executable, Args: append([]string(nil), args...)}
}

var sourceID = regexp.MustCompile(`^app_source_[a-f0-9]{32}$`)

func (m *Manager) directory(s Spec) (string, error) {
	if !filepath.IsAbs(m.Root) || !sourceID.MatchString(s.SourceID) || s.OperationID == "" || s.HoldID == "" || s.PrincipalID == "" || s.RequestHash == "" || s.Device.DeviceID == "" {
		return "", errors.New("APP_SOURCE_IDENTITY_REQUIRED")
	}
	if _, err := time.Parse(time.RFC3339Nano, s.Deadline); err != nil {
		return "", errors.New("APP_SOURCE_DEADLINE_INVALID")
	}
	return filepath.Join(m.Root, s.SourceID), nil
}

// Prepare creates an immutable source before publishing any dispatch permit.
// Cancellation ends this wait only; the durable source remains inspectable.
func (m *Manager) Prepare(ctx context.Context, spec Spec) (Binding, error) {
	b := Binding{Spec: spec}
	dir, err := m.directory(spec)
	if err != nil {
		return b, err
	}
	if err = os.MkdirAll(m.Root, 0700); err != nil {
		return b, err
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		return b, errors.New("APP_SOURCE_ALREADY_PREPARED")
	}
	if err = writeJSON(dir, "job.json", spec); err != nil {
		return b, err
	}
	if err = writeJSON(dir, "gate.json", "prepared"); err != nil {
		return b, err
	}
	read, ready, err := os.Pipe()
	if err != nil {
		return b, err
	}
	defer read.Close()
	args := append(append([]string(nil), m.Args...), "--internal-app-source", dir, "3")
	cmd := exec.Command(m.Executable, args...)
	cmd.ExtraFiles = []*os.File{ready}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	log, err := os.OpenFile(filepath.Join(dir, "source.log"), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		ready.Close()
		return b, err
	}
	cmd.Stdout, cmd.Stderr = log, log
	err = cmd.Start()
	ready.Close()
	log.Close()
	if err != nil {
		return b, err
	}
	go func() { _ = cmd.Wait() }()
	done := make(chan error, 1)
	go func() { var one [1]byte; _, err := io.ReadFull(read, one[:]); done <- err }()
	select {
	case <-ctx.Done():
		return b, ctx.Err()
	case err = <-done:
		if err != nil {
			return b, errors.New("APP_SOURCE_READY_UNCONFIRMED")
		}
	}
	var j Journal
	if err = readJSON(dir, "journal.json", &j); err != nil {
		return b, err
	}
	if !reflect.DeepEqual(j.Binding.Spec, spec) || j.Binding.Identity.Process.PID != cmd.Process.Pid {
		return b, errors.New("APP_SOURCE_READY_IDENTITY_MISMATCH")
	}
	b = j.Binding
	if _, err = m.Inspect(ctx, b); err != nil {
		return b, err
	}
	return b, nil
}

func (m *Manager) Dispatch(ctx context.Context, b Binding) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := m.directory(b.Spec)
	if err != nil {
		return err
	}
	_, err = m.Inspect(ctx, b)
	if err != nil {
		return err
	}
	return withGate(ctx, dir, func(gate string) (string, error) {
		switch gate {
		case "prepared":
			return "permitted", nil
		case "permitted", "dispatched":
			return gate, nil
		default:
			return gate, errors.New("APP_SOURCE_DISPATCH_CLOSED")
		}
	})
}

func (m *Manager) Inspect(ctx context.Context, b Binding) (Snapshot, error) {
	var s Snapshot
	if err := ctx.Err(); err != nil {
		return s, err
	}
	dir, err := m.directory(b.Spec)
	if err != nil {
		return s, err
	}
	var job Spec
	if err = readJSON(dir, "job.json", &job); err != nil || !reflect.DeepEqual(job, b.Spec) {
		return s, errors.New("APP_SOURCE_JOB_MISMATCH_OR_UNREADABLE")
	}
	var closedSpec Spec
	if readJSON(dir, "not-dispatched.json", &closedSpec) == nil {
		if !reflect.DeepEqual(closedSpec, b.Spec) {
			return s, errors.New("APP_SOURCE_CLOSED_BINDING_MISMATCH")
		}
		if err = readJSON(dir, "gate.json", &s.Gate); err != nil || s.Gate != "closed" {
			return s, errors.New("APP_SOURCE_CLOSURE_GATE_UNCONFIRMED")
		}
		s.Journal = Journal{Binding: Binding{Spec: b.Spec}, Commands: []CommandResult{}, Transactions: map[string]map[string]string{}}
		identity := b.Identity
		var original Journal
		if readJSON(dir, "journal.json", &original) == nil {
			if !reflect.DeepEqual(original.Binding.Spec, b.Spec) || len(original.Commands) != 0 || original.Installation != nil || validateJournal(original) != nil {
				return s, errors.New("APP_SOURCE_CLOSED_JOURNAL_INVALID")
			}
			if identity != (Identity{}) && identity != original.Binding.Identity {
				return s, errors.New("APP_SOURCE_CLOSED_PROCESS_MISMATCH")
			}
			identity = original.Binding.Identity
			s.Journal = original
		}
		if identity != (Identity{}) {
			host, err := providers.ReadHostRuntimeBoot()
			if err != nil {
				return s, err
			}
			if host == identity.HostBoot {
				actual, exists, err := providers.ReadRuntimeProcess(identity.Process.PID)
				if err != nil {
					return s, err
				}
				if exists && actual != identity.Process {
					return s, errors.New("APP_SOURCE_PROCESS_IDENTITY_CHANGED")
				}
				s.Alive = exists
			}
		}
		owner, err := os.OpenFile(filepath.Join(dir, "owner.lock"), os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return s, err
		}
		defer owner.Close()
		if err = syscall.Flock(int(owner.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			s.Closed = !s.Alive
			_ = syscall.Flock(int(owner.Fd()), syscall.LOCK_UN)
		} else if !errors.Is(err, syscall.EWOULDBLOCK) {
			return s, err
		}
		return s, nil
	}
	if err = readJSON(dir, "journal.json", &s.Journal); err != nil {
		return s, errors.New("APP_SOURCE_JOURNAL_UNREADABLE")
	}
	if !reflect.DeepEqual(s.Journal.Binding.Spec, b.Spec) || b.Identity != (Identity{}) && s.Journal.Binding.Identity != b.Identity {
		return s, errors.New("APP_SOURCE_BINDING_MISMATCH")
	}
	if err = validateJournal(s.Journal); err != nil {
		return s, err
	}
	if err = readJSON(dir, "gate.json", &s.Gate); err != nil {
		return s, err
	}
	if s.Gate != "prepared" && s.Gate != "permitted" && s.Gate != "dispatched" && s.Gate != "closed" {
		return s, errors.New("APP_SOURCE_GATE_INVALID")
	}
	identity := s.Journal.Binding.Identity
	host, err := providers.ReadHostRuntimeBoot()
	if err != nil {
		return s, err
	}
	if identity.HostBoot == host {
		process, exists, err := providers.ReadRuntimeProcess(identity.Process.PID)
		if err != nil {
			return s, err
		}
		if exists && process != identity.Process {
			return s, errors.New("APP_SOURCE_PROCESS_IDENTITY_CHANGED")
		}
		s.Alive = exists
	}
	owner, err := os.OpenFile(filepath.Join(dir, "owner.lock"), os.O_RDWR, 0600)
	if err != nil {
		return s, errors.New("APP_SOURCE_OWNER_UNREADABLE")
	}
	defer owner.Close()
	err = syscall.Flock(int(owner.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		s.Closed = !s.Alive
		_ = syscall.Flock(int(owner.Fd()), syscall.LOCK_UN)
	} else if !errors.Is(err, syscall.EWOULDBLOCK) {
		return s, err
	}
	// Lock closure says only that this source exited. A dispatched command
	// without its own complete closure record remains unknown.
	var retirement Retirement
	if err = readJSON(dir, "retirement.json", &retirement); err == nil {
		if retirement.SourceID != b.Spec.SourceID || !validRetirement(retirement) || retirement.At == "" || !reflect.DeepEqual(retirement.Transaction, s.Journal.Transactions[retirement.Kind]) {
			return s, errors.New("APP_SOURCE_RETIREMENT_MISMATCH")
		}
		s.Retirement = &retirement
	} else if !os.IsNotExist(err) {
		return s, err
	}
	if err = readInstallationProducerState(dir, &s); err != nil {
		return s, err
	}
	if err = readInstallationResolution(dir, &s); err != nil {
		return s, err
	}
	if err = readFailureResolution(dir, &s); err != nil {
		return s, err
	}
	return s, nil
}

func (m *Manager) Close(ctx context.Context, b Binding, retirement *Retirement) (Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	// Closing the durable gate is also safe if the Engine died before the
	// ready journal existed: no source can cross that closed gate afterwards.
	dir, err := m.directory(b.Spec)
	if err != nil {
		return Snapshot{}, err
	}
	var job Spec
	if err = readJSON(dir, "job.json", &job); err != nil {
		return Snapshot{}, err
	}
	if !reflect.DeepEqual(job, b.Spec) {
		return Snapshot{}, errors.New("APP_SOURCE_JOB_MISMATCH_OR_UNREADABLE")
	}
	var before bool
	err = withGate(ctx, dir, func(gate string) (string, error) {
		if retirement == nil && (gate == "prepared" || gate == "permitted") {
			if err := writeJSON(dir, "not-dispatched.json", b.Spec); err != nil {
				return gate, err
			}
			before = true
			return "closed", nil
		}
		return gate, nil
	})
	if err != nil {
		return Snapshot{}, err
	}
	if before {
		for {
			s, err := m.Inspect(ctx, b)
			if err != nil || s.Closed {
				return s, err
			}
			select {
			case <-ctx.Done():
				return s, ctx.Err()
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	s, err := m.Inspect(ctx, b)
	if err != nil {
		return s, err
	}
	if retirement != nil {
		if !s.Closed || s.Alive || s.Resolution != nil || retirement.SourceID != b.Spec.SourceID || !validRetirement(*retirement) || len(retirement.Transaction) == 0 || !reflect.DeepEqual(retirement.Transaction, s.Journal.Transactions[retirement.Kind]) {
			return s, errors.New("APP_SOURCE_RETIREMENT_UNBOUND")
		}
		if err = closeRetiredChildren(ctx, s); err != nil {
			return s, err
		}
		retirement.At = now()
		if err = writeJSON(dir, "retirement.json", retirement); err != nil {
			return s, err
		}
		if err = withGate(ctx, dir, func(string) (string, error) { return "closed", nil }); err != nil {
			return s, err
		}
		return m.Inspect(ctx, b)
	}
	if s.Journal.Installation != nil && s.InstallationResolution == nil {
		if _, ok := installationResult(s.Journal.Installation); !ok {
			return s, errors.New("APP_INSTALLATION_EFFECTS_UNCONFIRMED")
		}
	}
	if len(s.Journal.Commands) != 0 && (s.Journal.Result == nil || (s.Journal.Result.Outcome == "unknown" && s.Resolution == nil) || !commandsClosed(s.Journal.Commands)) {
		return s, errors.New("APP_SOURCE_EFFECTS_UNCONFIRMED")
	}
	if err = withGate(ctx, dir, func(gate string) (string, error) {
		if gate == "dispatched" && s.Journal.Result == nil && !s.Closed {
			return gate, errors.New("APP_SOURCE_DISPATCH_IN_PROGRESS")
		}
		return "closed", nil
	}); err != nil {
		return s, err
	}
	for {
		s, err = m.Inspect(ctx, b)
		if err != nil || s.Closed {
			return s, err
		}
		select {
		case <-ctx.Done():
			return s, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// This source contract currently supports one officially inspectable remote
// transaction. Other platforms cannot turn a host process exit into finality.
func validRetirement(r Retirement) bool {
	if r.Kind != "android-package-installer" {
		return false
	}
	session := r.Transaction["sessionId"]
	if !regexp.MustCompile(`^[1-9][0-9]{0,9}$`).MatchString(session) {
		return false
	}
	prefix := "package-installer-final:" + session + ":"
	if !strings.HasPrefix(r.Proof, prefix) {
		return false
	}
	status := strings.TrimPrefix(r.Proof, prefix)
	return regexp.MustCompile(`^-?[1-9][0-9]*$`).MatchString(status)
}

type Execute func(context.Context, Spec, providers.AppCommands) (string, error)

// Run is the internal one-shot executable entrypoint. It never consumes a job
// twice, and all mutating commands cross recorder.Run after a synced intent.
func Run(dir string, readyFD int, execute Execute) error {
	owner, err := os.OpenFile(filepath.Join(dir, "owner.lock"), os.O_CREATE|os.O_RDWR|os.O_EXCL, 0600)
	if err != nil {
		return errors.New("APP_SOURCE_OWNER_EXISTS")
	}
	defer owner.Close()
	if err = syscall.Flock(int(owner.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	// A late process is permanently barred by a pre-dispatch closure, even if
	// its launch raced the old Engine's disappearance.
	var gate string
	if err = readJSON(dir, "gate.json", &gate); err != nil {
		return err
	}
	if gate == "closed" {
		return nil
	}
	var spec Spec
	if err = readJSON(dir, "job.json", &spec); err != nil {
		return err
	}
	deadline, err := time.Parse(time.RFC3339Nano, spec.Deadline)
	if err != nil {
		return err
	}
	host, err := providers.ReadHostRuntimeBoot()
	if err != nil {
		return err
	}
	process, exists, err := providers.ReadRuntimeProcess(os.Getpid())
	if err != nil || !exists {
		return errors.New("APP_SOURCE_PROCESS_UNCONFIRMED")
	}
	j := Journal{Binding: Binding{Spec: spec, Identity: Identity{HostBoot: host, Process: process}}, Commands: []CommandResult{}, Transactions: map[string]map[string]string{}}
	r := &recorder{dir: dir, journal: &j}
	if err = r.save(); err != nil {
		return err
	}
	ready := os.NewFile(uintptr(readyFD), "app-source-ready")
	if ready == nil {
		return errors.New("APP_SOURCE_READY_FD_REQUIRED")
	}
	_, err = ready.Write([]byte{1})
	ready.Close()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	dispatched := false
	for !dispatched {
		err = withGate(ctx, dir, func(gate string) (string, error) {
			if gate == "closed" {
				return gate, errors.New("APP_SOURCE_CLOSED_BEFORE_DISPATCH")
			}
			if ctx.Err() != nil {
				return "closed", ctx.Err()
			}
			if gate == "permitted" {
				dispatched = true
				return "dispatched", nil
			}
			if gate != "prepared" {
				return gate, errors.New("APP_SOURCE_GATE_INVALID")
			}
			return gate, nil
		})
		if err != nil {
			return err
		}
		if !dispatched {
			time.Sleep(10 * time.Millisecond)
		}
	}
	proof, effectErr := execute(ctx, spec, r)
	result := Result{Outcome: "unknown", ErrorCode: errorCode(effectErr), At: now()}
	var rejected *providers.AppRejected
	var terminal *providers.AppTerminalError
	installation, installationClosed := installationResult(j.Installation)
	switch {
	case installationClosed:
		result = installation
		if spec.Retire != nil && spec.Retire.Kind == "harmony-install-source" {
			result.Outcome, result.ErrorCode = "settled_ok", ""
		}
	case effectErr == nil && proof != "" && j.Installation == nil && commandsClosed(j.Commands):
		result.Outcome, result.Proof, result.ErrorCode = "settled_ok", proof, ""
	case errors.As(effectErr, &rejected) && len(j.Commands) == 0 && j.Installation == nil:
		result.Outcome, result.Proof = "rejected_before_effect", "no-mutating-command-dispatched"
	case errors.As(effectErr, &terminal) && terminal.Proof != "" && len(j.Commands) > 0 && commandsClosed(j.Commands) &&
		bytes.Equal(terminal.Stdout, j.Commands[len(j.Commands)-1].Stdout) &&
		bytes.Equal(terminal.Stderr, j.Commands[len(j.Commands)-1].Stderr):
		result.Outcome, result.Proof = "settled_error", terminal.Proof
	case terminal != nil:
		result.ErrorCode = "APP_TERMINAL_RECEIPT_UNCONFIRMED"
	}
	j.Result = &result
	return r.save()
}

func commandsClosed(commands []CommandResult) bool {
	for _, c := range commands {
		if c.FinishedAt == "" || !c.OutputComplete || !c.ChildrenClosed {
			return false
		}
	}
	return true
}

func validateJournal(j Journal) error {
	if j.Installation != nil && !validInstallation(j.Binding.Spec, *j.Installation) {
		return errors.New("APP_INSTALLATION_CHECKPOINT_INVALID")
	}
	if j.Binding.Identity.HostBoot == "" || j.Binding.Identity.Process.PID < 2 || j.Binding.Identity.Process.Seconds == 0 || !filepath.IsAbs(j.Binding.Identity.Process.Executable) || j.Commands == nil || j.Transactions == nil || len(j.Commands) > 16 {
		return errors.New("APP_SOURCE_JOURNAL_INVALID")
	}
	for n, c := range j.Commands {
		if c.Number != n+1 || c.IntentAt == "" || c.Tool == "" || c.Args == nil {
			return errors.New("APP_SOURCE_COMMAND_JOURNAL_INVALID")
		}
	}
	if j.Result != nil {
		if j.Result.At == "" {
			return errors.New("APP_SOURCE_RESULT_INVALID")
		}
		switch j.Result.Outcome {
		case "settled_ok", "settled_error":
			if j.Result.Proof == "" || !commandsClosed(j.Commands) {
				return errors.New("APP_SOURCE_RESULT_CLOSURE_UNCONFIRMED")
			}
		case "rejected_before_effect":
			if len(j.Commands) != 0 || j.Result.Proof == "" {
				return errors.New("APP_SOURCE_REJECTION_AFTER_DISPATCH")
			}
		case "unknown":
		default:
			return errors.New("APP_SOURCE_RESULT_INVALID")
		}
	}
	return nil
}

func errorCode(err error) string {
	if err == nil {
		return "APP_TOOL_RECEIPT_UNCONFIRMED"
	}
	if code := errs.CodeOf(err); code != "" {
		return code
	}
	return "APP_TOOL_RECEIPT_UNCONFIRMED"
}
func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func readJSON(dir, name string, value any) error {
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 8<<20+1))
	if err != nil || len(raw) > 8<<20 {
		return errors.New("APP_SOURCE_RECORD_BUDGET")
	}
	return contracts.DecodeJSON(raw, value)
}

func writeJSON(dir, name string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > 8<<20 {
		return errors.New("APP_SOURCE_RECORD_BUDGET")
	}
	f, err := os.CreateTemp(dir, ".record-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func withGate(ctx context.Context, dir string, change func(string) (string, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "gate.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	if err = ctx.Err(); err != nil {
		return err
	}
	var gate string
	if err = readJSON(dir, "gate.json", &gate); err != nil {
		return err
	}
	next, actionErr := change(gate)
	if next != gate {
		if err = writeJSON(dir, "gate.json", next); err != nil {
			return err
		}
	}
	return actionErr
}
