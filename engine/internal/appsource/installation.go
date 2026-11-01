package appsource

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"errors"
	"os"
	"reflect"
)

func (r *recorder) InstallationOwner() providers.AppInstallationOwner {
	s := r.journal.Binding.Spec
	return providers.AppInstallationOwner{SourceID: s.SourceID, OperationID: s.OperationID, WorkspaceID: s.WorkspaceID, RequestHash: s.RequestHash, Deadline: s.Deadline}
}
func validInstallation(s Spec, c providers.AppInstallationCheckpoint) bool {
	source, operation, requestHash, deadline := s.SourceID, s.OperationID, s.RequestHash, s.Deadline
	if s.Retire != nil {
		original := s.Retire.Installation
		if s.Retire.Kind != "harmony-install-source" || original == nil || original.SourceID != s.Retire.SourceID || !bytes.Equal(original.Binding, c.Binding) {
			return false
		}
		source, operation, requestHash, deadline = original.SourceID, original.OperationID, original.RequestHash, original.Deadline
	}
	if s.Device.Platform != "harmony" || s.Request.Action != "install" || c.Kind != "harmony-install-source" || c.SourceID != source || c.OperationID != operation || c.RequestHash != requestHash || c.Deadline != deadline || len(c.Binding) == 0 || len(c.Binding) > 64<<10 || !json.Valid(c.Binding) {
		return false
	}
	allowed := map[string]bool{"job": true, "prepared": true, "ready": true, "claim/owner": true, "claim/decision": true, "claim/retired": true, "producer.closed": true, "phase0.intent": true, "phase0.not-dispatched": true, "phase0.result": true, "phase0.stdout": true, "phase0.stderr": true, "phase1.intent": true, "phase1.not-dispatched": true, "phase1.result": true, "phase1.stdout": true, "phase1.stderr": true, "done": true}
	allowed["host.failure"] = true
	for _, phase := range []string{"host.phase0", "host.phase1"} {
		for _, member := range []string{"command", "stdout", "stderr", "reservation"} {
			allowed[phase+"."+member] = true
		}
	}
	if len(c.TerminalReceipt) > 512<<10 {
		return false
	}
	total := 0
	for name, raw := range c.Evidence {
		if !allowed[name] || len(raw) > 256<<10 {
			return false
		}
		total += len(raw)
		if total > 512<<10 {
			return false
		}
	}
	return true
}
func (r *recorder) CheckpointInstallation(c providers.AppInstallationCheckpoint) error {
	if !validInstallation(r.journal.Binding.Spec, c) || len(r.journal.Transactions) != 0 {
		return errors.New("APP_INSTALLATION_CHECKPOINT_INVALID")
	}
	if old := r.journal.Installation; old != nil && (old.Kind != c.Kind || old.SourceID != c.SourceID || old.RequestHash != c.RequestHash || old.Proof != "" && old.Proof != c.Proof) {
		return errors.New("APP_INSTALLATION_CHECKPOINT_CHANGED")
	}
	c.Binding = append([]byte(nil), c.Binding...)
	c.TerminalReceipt = append([]byte(nil), c.TerminalReceipt...)
	evidence := map[string][]byte{}
	for name, raw := range c.Evidence {
		evidence[name] = append([]byte{}, raw...)
	}
	c.Evidence = evidence
	r.journal.Installation = &c
	return r.save()
}
func installationResult(c *providers.AppInstallationCheckpoint) (Result, bool) {
	if c == nil || !c.MaterialClosed || !c.HasTerminalEvidence() {
		return Result{}, false
	}
	outcome := c.Outcome
	if outcome == "retired_before_effect" {
		outcome = "rejected_before_effect"
	}
	return Result{Outcome: outcome, Proof: c.Proof, ErrorCode: c.ErrorCode, At: now()}, true
}

type InstallationResolution struct {
	Binding    Binding                             `json:"binding"`
	Original   providers.AppInstallationCheckpoint `json:"original"`
	Inspection providers.AppInstallationCheckpoint `json:"inspection"`
	Result     Result                              `json:"result"`
}

func validateInstallationResolution(s Snapshot, r InstallationResolution) error {
	if !s.Closed || s.Alive || s.Journal.Installation == nil || !reflect.DeepEqual(r.Binding, s.Journal.Binding) || !reflect.DeepEqual(r.Original, *s.Journal.Installation) || !validInstallation(r.Binding.Spec, r.Inspection) || !reflect.DeepEqual(r.Original.Binding, r.Inspection.Binding) {
		return errors.New("APP_INSTALLATION_RESOLUTION_UNBOUND")
	}
	for _, command := range s.Journal.Commands {
		if !command.ChildrenClosed && !s.InstallationProducersClosed {
			return errors.New("APP_INSTALLATION_HOST_CHILD_UNCONFIRMED")
		}
	}
	expected, ok := installationResult(&r.Inspection)
	if !ok || r.Result.Outcome != expected.Outcome || r.Result.Proof != expected.Proof || r.Result.ErrorCode != expected.ErrorCode || r.Result.At == "" {
		return errors.New("APP_INSTALLATION_RESOLUTION_INVALID")
	}
	return nil
}
func (m *Manager) ResolveInstallation(ctx context.Context, b Binding, original, inspection providers.AppInstallationCheckpoint) (Snapshot, error) {
	dir, err := m.directory(b.Spec)
	if err != nil {
		return Snapshot{}, err
	}
	err = withGate(ctx, dir, func(gate string) (string, error) {
		s, err := m.Inspect(ctx, b)
		if err != nil {
			return gate, err
		}
		result, ok := installationResult(&inspection)
		if !ok {
			return gate, errors.New("APP_INSTALLATION_TERMINAL_UNCONFIRMED")
		}
		r := InstallationResolution{Binding: s.Journal.Binding, Original: original, Inspection: inspection, Result: result}
		if s.InstallationResolution != nil {
			r.Result.At = s.InstallationResolution.Result.At
		}
		if err = validateInstallationResolution(s, r); err != nil {
			return gate, err
		}
		if s.InstallationResolution != nil {
			if !reflect.DeepEqual(*s.InstallationResolution, r) {
				return gate, errors.New("APP_INSTALLATION_RESOLUTION_CONFLICT")
			}
		} else if err = writeJSON(dir, "installation-resolution.json", r); err != nil {
			return gate, err
		}
		return "closed", nil
	})
	if err != nil {
		return Snapshot{}, err
	}
	return m.Inspect(ctx, b)
}
func readInstallationResolution(dir string, s *Snapshot) error {
	var r InstallationResolution
	if err := readJSON(dir, "installation-resolution.json", &r); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := validateInstallationResolution(*s, r); err != nil {
		return err
	}
	s.InstallationResolution = &r
	return nil
}

// Terminal evidence and local waiter closure are appended separately. Neither
// rewrites the original unknown journal or authorizes another dispatch.
type InstallationTerminalCheckpoint struct {
	Binding    Binding                             `json:"binding"`
	Original   providers.AppInstallationCheckpoint `json:"original"`
	Inspection providers.AppInstallationCheckpoint `json:"inspection"`
}

func validInstallationTerminal(s Snapshot, c InstallationTerminalCheckpoint) error {
	if !s.Closed || s.Alive || s.Journal.Installation == nil || !reflect.DeepEqual(c.Binding, s.Journal.Binding) || !reflect.DeepEqual(c.Original, *s.Journal.Installation) || !validInstallation(c.Binding.Spec, c.Inspection) || !bytes.Equal(c.Original.Binding, c.Inspection.Binding) || !c.Inspection.HasTerminalEvidence() || len(c.Inspection.Evidence["job"]) == 0 || len(c.Inspection.Evidence["ready"]) == 0 {
		return errors.New("APP_INSTALLATION_TERMINAL_UNBOUND")
	}
	switch c.Inspection.Outcome {
	case "settled_ok", "settled_error", "retired_before_effect":
	default:
		return errors.New("APP_INSTALLATION_TERMINAL_UNCONFIRMED")
	}
	return nil
}
func (m *Manager) CheckpointInstallationTerminal(ctx context.Context, b Binding, original, inspection providers.AppInstallationCheckpoint) (Snapshot, error) {
	dir, err := m.directory(b.Spec)
	if err != nil {
		return Snapshot{}, err
	}
	err = withGate(ctx, dir, func(gate string) (string, error) {
		s, err := m.Inspect(ctx, b)
		if err != nil {
			return gate, err
		}
		c := InstallationTerminalCheckpoint{Binding: s.Journal.Binding, Original: original, Inspection: inspection}
		if err = validInstallationTerminal(s, c); err != nil {
			return gate, err
		}
		if s.InstallationTerminal != nil {
			if !reflect.DeepEqual(*s.InstallationTerminal, c) {
				return gate, errors.New("APP_INSTALLATION_TERMINAL_CHANGED")
			}
			return gate, nil
		}
		return gate, writeJSON(dir, "installation-terminal.json", c)
	})
	if err != nil {
		return Snapshot{}, err
	}
	return m.Inspect(ctx, b)
}
func (m *Manager) RetireInstallationChildren(ctx context.Context, b Binding) (Snapshot, error) {
	dir, err := m.directory(b.Spec)
	if err != nil {
		return Snapshot{}, err
	}
	err = withGate(ctx, dir, func(gate string) (string, error) {
		s, err := m.Inspect(ctx, b)
		if err != nil {
			return gate, err
		}
		if s.InstallationTerminal == nil {
			return gate, errors.New("APP_INSTALLATION_TERMINAL_NOT_CHECKPOINTED")
		}
		if s.InstallationProducersClosed {
			return gate, nil
		}
		if err = closeRetiredChildren(ctx, s); err != nil {
			return gate, err
		}
		return gate, writeJSON(dir, "installation-producers-closed.json", s.InstallationTerminal)
	})
	if err != nil {
		return Snapshot{}, err
	}
	return m.Inspect(ctx, b)
}
func readInstallationProducerState(dir string, s *Snapshot) error {
	var terminal InstallationTerminalCheckpoint
	if err := readJSON(dir, "installation-terminal.json", &terminal); err != nil {
		if !os.IsNotExist(err) {
			return err
		}
	} else {
		if err = validInstallationTerminal(*s, terminal); err != nil {
			return err
		}
		s.InstallationTerminal = &terminal
	}
	var closed InstallationTerminalCheckpoint
	if err := readJSON(dir, "installation-producers-closed.json", &closed); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if s.InstallationTerminal == nil || !reflect.DeepEqual(*s.InstallationTerminal, closed) {
		return errors.New("APP_INSTALLATION_PRODUCER_CLOSURE_UNBOUND")
	}
	s.InstallationProducersClosed = true
	return nil
}
