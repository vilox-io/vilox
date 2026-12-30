package rundir

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/vilox-io/vilox/engine/contracts"
)

const BindingsFile = "bindings.json"

func WriteBindings(run *Run, bindings contracts.RunBindings) error {
	if run == nil {
		return errors.New("RUN_REQUIRED")
	}
	if err := ValidateBindings(bindings); err != nil {
		return errors.New("RUN_BINDINGS_INVALID")
	}
	raw, err := json.MarshalIndent(bindings, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(run.dir, BindingsFile), append(raw, '\n'))
}

func ReadBindings(workspaceRoot, runID string) (contracts.RunBindings, error) {
	if err := validRunID(runID); err != nil {
		return contracts.RunBindings{}, err
	}
	raw, err := os.ReadFile(filepath.Join(workspaceRoot, "runs", runID, BindingsFile))
	if errors.Is(err, os.ErrNotExist) {
		return contracts.RunBindings{}, errors.New("RUN_BINDINGS_NOT_FOUND")
	}
	if err != nil {
		return contracts.RunBindings{}, err
	}
	return DecodeBindings(raw)
}

func DecodeBindings(raw []byte) (contracts.RunBindings, error) {
	var bindings contracts.RunBindings
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&bindings); err != nil {
		return contracts.RunBindings{}, errors.New("RUN_BINDINGS_INVALID")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return contracts.RunBindings{}, errors.New("RUN_BINDINGS_INVALID")
	}
	if err := ValidateBindings(bindings); err != nil {
		return contracts.RunBindings{}, errors.New("RUN_BINDINGS_INVALID")
	}
	return bindings, nil
}

// ValidateBindings checks the semantic shape JSON decoding cannot prove:
// the three binding lists exist and every entry carries the keys the schema
// requires. Plugin packageDigest stays optional because directory sources
// never produce one.
func ValidateBindings(bindings contracts.RunBindings) error {
	if bindings.Plugins == nil || bindings.Resources == nil || bindings.Cases == nil {
		return errors.New("RUN_BINDINGS_INVALID")
	}
	seen := map[string]bool{}
	for _, p := range bindings.Providers {
		if seen[p.ID] || (p.ID != "vision.template" && p.ID != "vision.ocr") || p.Version != 1 ||
			(p.Problem == "" && (p.PluginID == "" || p.Action == "" || p.Entry.Kind != "plugin" || p.Entry.Version == "" || p.Entry.PackageDigest == "")) {
			return errors.New("RUN_BINDINGS_INVALID")
		}
		seen[p.ID] = true
	}
	for _, entry := range bindings.Plugins {
		if entry.Kind != "plugin" || entry.SourceID == "" || entry.EntryID == "" || entry.Revision == "" || entry.Version == "" {
			return errors.New("RUN_BINDINGS_INVALID")
		}
	}
	for _, binding := range bindings.Resources {
		if binding.Input == "" || binding.EntryRef.Kind != "resource" || binding.EntryRef.SourceID == "" || binding.EntryRef.EntryID == "" || binding.EntryRef.Revision == "" || binding.VersionPolicy == "" || binding.ResolvedRevision == "" {
			return errors.New("RUN_BINDINGS_INVALID")
		}
	}
	for _, entry := range bindings.Cases {
		if entry.Kind != "case" || entry.SourceID == "" || entry.EntryID == "" || entry.Revision == "" {
			return errors.New("RUN_BINDINGS_INVALID")
		}
	}
	return nil
}
