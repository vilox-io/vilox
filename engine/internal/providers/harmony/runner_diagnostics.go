package harmony

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

type runnerDiagnosticOwner struct {
	PreparationID       string `json:"preparationId"`
	DeviceID            string `json:"deviceId"`
	PlatformIdentityRef string `json:"platformIdentityRef"`
	StudioInstance      string `json:"studioInstance"`
	ProcessKey          string `json:"processKey"`
}

func diagnosticOwner(r contracts.PreparationRecord) runnerDiagnosticOwner {
	return runnerDiagnosticOwner{r.PreparationID, r.DeviceID, r.BaseDevice.PlatformIdentityRef, r.StudioInstance, providers.ProcessKey(r)}
}

type runnerTerminal struct {
	Version          string                `json:"version"`
	Owner            runnerDiagnosticOwner `json:"owner"`
	State            string                `json:"state"`
	ProducerClosed   bool                  `json:"producerClosed"`
	At               string                `json:"at"`
	Error            string                `json:"error,omitempty"`
	StdoutCloseError string                `json:"stdoutCloseError,omitempty"`
	StderrCloseError string                `json:"stderrCloseError,omitempty"`
}

type runnerProducerClosure struct {
	ResourceID string `json:"resourceId"`
	Kind       string `json:"kind"`
	ProofRef   string `json:"proofRef"`
}

// Runner stdout/stderr can grow without bound when a test emits verbose device
// output. Evidence publication budgets a single pinned write at roughly three
// times its length, so an unbounded stream can exceed the workspace capacity and
// leave the owning preparation impossible to close. Diagnostics only need the
// leading and trailing context to reconstruct what happened, so cap each stream
// to a bounded head+tail window and record the exact truncation facts alongside
// it. The original bytes are never claimed to be complete; the recorded hash and
// byte count preserve integrity evidence for whatever was cut away.
const runnerStreamArchiveBytes = 4 << 20

func boundRunnerStream(raw []byte) ([]byte, bool) {
	if len(raw) <= runnerStreamArchiveBytes {
		return raw, false
	}
	half := runnerStreamArchiveBytes / 2
	out := make([]byte, 0, runnerStreamArchiveBytes)
	out = append(out, raw[:half]...)
	out = append(out, raw[len(raw)-half:]...)
	return out, true
}

func (p *Provider) runnerDiagnosticDir(r contracts.PreparationRecord) string {
	return filepath.Join(providers.PreparationDir(p.Registry, r), "runner-diagnostics")
}

// Match the preparation diagnostic receipt/checkpoint used by the iOS runner.
// Exclusive creation keeps each observed preflight independent. It is never
// a mutable stop intent or a replacement for an earlier diagnostic.
func createRunnerReceipt(path string, value any) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(f).Encode(value)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func writeRunnerReceipt(path string, value any) error {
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

func (p *Provider) startRunner(r contracts.PreparationRecord, args []string) error {
	dir := p.runnerDiagnosticDir(r)
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	out, err := os.OpenFile(filepath.Join(dir, "stdout.log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	diagnostic, err := os.OpenFile(filepath.Join(dir, "stderr.log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errors.Join(err, out.Close())
	}
	owner := diagnosticOwner(r)
	if err = writeRunnerReceipt(filepath.Join(dir, "intent.json"), owner); err != nil {
		return errors.Join(err, out.Close(), diagnostic.Close())
	}
	save := func(waitErr error, started bool) error {
		// StartObserved invokes this only after Wait has drained both streams.
		// Return persistence/close errors so the owned child cannot retire silently.
		outErr := errors.Join(out.Sync(), out.Close())
		diagnosticErr := errors.Join(diagnostic.Sync(), diagnostic.Close())
		receipt := runnerTerminal{Version: "1", Owner: owner, State: "exited",
			ProducerClosed: outErr == nil && diagnosticErr == nil, At: time.Now().UTC().Format(time.RFC3339Nano)}
		if !started {
			receipt.State = "not_started"
		}
		if waitErr != nil {
			receipt.Error = waitErr.Error()
		}
		if outErr != nil {
			receipt.StdoutCloseError = outErr.Error()
		}
		if diagnosticErr != nil {
			receipt.StderrCloseError = diagnosticErr.Error()
		}
		return errors.Join(outErr, diagnosticErr, writeRunnerReceipt(filepath.Join(dir, "terminal.json"), receipt))
	}
	if err = p.Registry.Processes.StartObserved(providers.ProcessKey(r), p.Tool, args, out, diagnostic,
		func(waitErr error) error { return save(waitErr, true) }); err != nil {
		return errors.Join(err, save(err, false))
	}
	return nil
}

func (p *Provider) InspectPreparationDiagnostics(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure) (providers.PreparationDiagnostics, error) {
	var result providers.PreparationDiagnostics
	if resource.Kind != "private_material" || resource.ResourceID != r.PreparationID+":private_material" || resource.OwnerID != r.PreparationID || resource.OwnerScope != "studio" || resource.DeviceID != r.DeviceID {
		return result, errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	producerClosure := []runnerProducerClosure{}
	for _, res := range r.Resources {
		if res.Kind == "private_material" {
			continue
		}
		if res.OwnerID != r.PreparationID || res.OwnerScope != "studio" || res.DeviceID != r.DeviceID {
			return result, errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
		}
		if res.Status != "closed" || res.ProofRef == "" {
			return result, errors.New("HARMONY_RUNNER_PRODUCER_NOT_RETIRED")
		}
		producerClosure = append(producerClosure, runnerProducerClosure{res.ResourceID, res.Kind, res.ProofRef})
	}
	owner := diagnosticOwner(r)
	dir := p.runnerDiagnosticDir(r)
	diagnostic := map[string]any{"version": "1", "owner": owner, "producerClosure": producerClosure}
	metadata := map[string]string{"preparationId": r.PreparationID, "deviceId": r.DeviceID,
		"platformIdentityRef": r.BaseDevice.PlatformIdentityRef, "processKey": owner.ProcessKey}
	raw, err := os.ReadFile(filepath.Join(dir, "intent.json"))
	if errors.Is(err, os.ErrNotExist) {
		// Preparations that failed before launch or predate capture have no
		// recoverable output. Preserve that gap instead of inventing an empty log.
		diagnostic["gap"] = "HARMONY_RUNNER_DIAGNOSTIC_SOURCE_MISSING"
	} else {
		if err != nil {
			return result, err
		}
		var intent runnerDiagnosticOwner
		if err = contracts.DecodeJSON(raw, &intent); err != nil {
			return result, err
		}
		if intent != owner {
			return result, errors.New("HARMONY_RUNNER_DIAGNOSTIC_OWNER_MISMATCH")
		}
		raw, err = os.ReadFile(filepath.Join(dir, "terminal.json"))
		if errors.Is(err, os.ErrNotExist) {
			// The independent resource proofs above establish retirement after
			// host loss. They cannot reconstruct the missing exit/drain receipt;
			// archive the surviving bytes without claiming complete output.
			diagnostic["gap"] = "HARMONY_RUNNER_DIAGNOSTIC_TERMINAL_MISSING"
			diagnostic["outputCompleteness"] = "unknown"
		} else {
			if err != nil {
				return result, err
			}
			var terminal runnerTerminal
			if err = contracts.DecodeJSON(raw, &terminal); err != nil {
				return result, err
			}
			if terminal.Version != "1" || terminal.Owner != owner || !terminal.ProducerClosed || terminal.StdoutCloseError != "" || terminal.StderrCloseError != "" || (terminal.State != "exited" && terminal.State != "not_started") {
				return result, errors.New("HARMONY_RUNNER_DIAGNOSTIC_TERMINAL_INVALID")
			}
			diagnostic["terminal"] = terminal
		}
		for _, stream := range []string{"stdout", "stderr"} {
			if err = ctx.Err(); err != nil {
				return result, err
			}
			raw, err = os.ReadFile(filepath.Join(dir, stream+".log"))
			if err != nil {
				return result, err
			}
			diagnostic[stream+"Bytes"] = len(raw)
			if len(raw) > 0 {
				archived, truncated := boundRunnerStream(raw)
				if truncated {
					digest := sha256.Sum256(raw)
					diagnostic[stream+"Truncated"] = true
					diagnostic[stream+"OriginalBytes"] = len(raw)
					diagnostic[stream+"OriginalSha256"] = hex.EncodeToString(digest[:])
				}
				result.Items = append(result.Items, providers.PreparationDiagnostic{Kind: "harmony-runner-" + stream, Bytes: archived, Metadata: metadata})
			}
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "os_preflight_") || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		body, readErr := os.ReadFile(filepath.Join(dir, entry.Name()))
		if readErr != nil {
			return result, readErr
		}
		var preflight preparationOSClosePreflight
		if err = contracts.DecodeJSON(body, &preflight); err != nil {
			return result, err
		}
		if preflight.Owner != owner || entry.Name() != preflight.DiagnosticID+".json" {
			return result, errors.New("HARMONY_OS_CLOSE_OWNER_CHANGED")
		}
		result.Items = append(result.Items, providers.PreparationDiagnostic{Kind: "harmony-os-close-preflight", Bytes: body, Metadata: metadata})
	}
	// Archive the actual OS retirement records through the existing evidence
	// checkpoint before private_material removes their original directory.
	osIntent, intentErr := os.ReadFile(filepath.Join(dir, "os-close-intent.json"))
	if intentErr == nil {
		var intent preparationOSCloseIntent
		if err = contracts.DecodeJSON(osIntent, &intent); err != nil {
			return result, err
		}
		if intent.Owner != owner {
			return result, errors.New("HARMONY_OS_CLOSE_OWNER_CHANGED")
		}
		files, missing := []string{}, []string{}
		for _, name := range []string{"intent", "dispatch", "stop", "observation"} {
			filename := "os-close-" + name + ".json"
			body, readErr := os.ReadFile(filepath.Join(dir, filename))
			if errors.Is(readErr, os.ErrNotExist) && name != "intent" && name != "observation" {
				// No ack is an evidence gap, not a fabricated successful command.
				missing = append(missing, filename)
				continue
			}
			if readErr != nil {
				return result, readErr
			}
			result.Items = append(result.Items, providers.PreparationDiagnostic{Kind: "harmony-os-close-" + name, Bytes: body, Metadata: metadata})
			files = append(files, filename)
		}
		diagnostic["osCloseOperationId"] = intent.OperationID
		diagnostic["osCloseFiles"], diagnostic["osCloseMissingFiles"] = files, missing
		if intent.ScopeBasis == osCloseExtensionRestart {
			bridgeIntent, readErr := os.ReadFile(filepath.Join(dir, "os-close-bridge-intent.json"))
			if readErr == nil {
				var bridge extensionBridgeCloseIntent
				if err := contracts.DecodeJSON(bridgeIntent, &bridge); err != nil || intent.Extension == nil ||
					bridge.Owner != owner || bridge.OperationID != intent.OperationID || bridge.Bridge != intent.Extension.Bridge {
					return result, errors.New("HARMONY_OS_CLOSE_OWNER_CHANGED")
				}
				result.Items = append(result.Items, providers.PreparationDiagnostic{Kind: "harmony-os-close-bridge-intent", Bytes: bridgeIntent, Metadata: metadata})
			} else if !errors.Is(readErr, os.ErrNotExist) {
				return result, readErr
			}
		}
	} else if !errors.Is(intentErr, os.ErrNotExist) {
		return result, intentErr
	}
	if providers.BindingString(r, "harmonyUiTestBackend") == "extension" {
		// Keep the original graceful attempt's facts even when the OS chain
		// independently closes. A missing receipt is never reconstructed.
		for _, name := range []string{"dispose-intent", "dispose-response"} {
			body, readErr := os.ReadFile(filepath.Join(dir, name+".json"))
			if errors.Is(readErr, os.ErrNotExist) {
				continue
			}
			if readErr != nil {
				return result, readErr
			}
			result.Items = append(result.Items, providers.PreparationDiagnostic{Kind: "harmony-" + name, Bytes: body, Metadata: metadata})
		}
	}
	editorItems, err := p.editorRetirementDiagnostics(r, metadata)
	if err != nil {
		return result, err
	}
	result.Items = append(result.Items, editorItems...)
	raw, err = json.Marshal(diagnostic)
	if err != nil {
		return result, err
	}
	result.Items = append(result.Items, providers.PreparationDiagnostic{Kind: "harmony-runner-diagnostic", Bytes: raw, Metadata: metadata})
	result.ProducerClosed = true
	return result, nil
}

func requireRunnerDiagnosticCheckpoint(r contracts.PreparationRecord, resource contracts.ResourceClosure) error {
	raw, err := json.Marshal(resource.Metadata["diagnosticEvidence"])
	var refs []providers.PreparationDiagnosticReference
	if err != nil || contracts.DecodeJSON(raw, &refs) != nil {
		return errors.New("HARMONY_RUNNER_DIAGNOSTICS_NOT_PERSISTED")
	}
	for _, ref := range refs {
		if ref.Kind == "harmony-runner-diagnostic" && ref.EvidenceID != "" && len(ref.SHA256) == 64 && ref.Metadata["preparationId"] == r.PreparationID && ref.Metadata["deviceId"] == r.DeviceID && ref.Metadata["processKey"] == providers.ProcessKey(r) {
			return nil
		}
	}
	return errors.New("HARMONY_RUNNER_DIAGNOSTICS_NOT_PERSISTED")
}
