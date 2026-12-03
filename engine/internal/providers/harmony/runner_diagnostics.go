package harmony

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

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
	save := func() error {
		// StartObserved invokes this only after Wait has drained both streams.
		outErr := errors.Join(out.Sync(), out.Close())
		diagnosticErr := errors.Join(diagnostic.Sync(), diagnostic.Close())
		return errors.Join(outErr, diagnosticErr)
	}
	if err = p.Registry.Processes.StartObserved(providers.ProcessKey(r), p.Tool, args, out, diagnostic,
		func(error) error { return save() }); err != nil {
		return errors.Join(err, save())
	}
	return nil
}

func (p *Provider) InspectPreparationDiagnostics(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure) (providers.PreparationDiagnostics, error) {
	var result providers.PreparationDiagnostics
	if resource.Kind != "private_material" || resource.ResourceID != r.PreparationID+":private_material" {
		return result, errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	dir := p.runnerDiagnosticDir(r)
	diagnostic := map[string]any{"version": "1"}
	metadata := map[string]string{"preparationId": r.PreparationID, "deviceId": r.DeviceID,
		"platformIdentityRef": r.BaseDevice.PlatformIdentityRef, "processKey": providers.ProcessKey(r)}
	for _, stream := range []string{"stdout", "stderr"} {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		raw, err := os.ReadFile(filepath.Join(dir, stream+".log"))
		if errors.Is(err, os.ErrNotExist) {
			diagnostic["gap"] = "HARMONY_RUNNER_DIAGNOSTIC_SOURCE_MISSING"
			continue
		}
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
	raw, err := json.Marshal(diagnostic)
	if err != nil {
		return result, err
	}
	result.Items = append(result.Items, providers.PreparationDiagnostic{Kind: "harmony-runner-diagnostic", Bytes: raw, Metadata: metadata})
	result.ProducerClosed = true
	return result, nil
}
