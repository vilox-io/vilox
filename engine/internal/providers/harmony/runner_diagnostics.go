package harmony

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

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
