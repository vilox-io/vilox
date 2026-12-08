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
	if bindings.Plugins == nil || bindings.Resources == nil || bindings.Cases == nil {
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
	if bindings.Plugins == nil || bindings.Resources == nil || bindings.Cases == nil {
		return contracts.RunBindings{}, errors.New("RUN_BINDINGS_INVALID")
	}
	return bindings, nil
}
