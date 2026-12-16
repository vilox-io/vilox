package rundir

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// InputsDir is the run directory subtree holding the frozen execution input:
// the collected worker snapshot plus one original file per collected case
// source, helper, data, baseline and mock file. It answers "what exactly did
// this run execute" without consulting the live workspace.
const InputsDir = "inputs"

const inputsManifestFile = "inputs/manifest.json"

// InputsFile is one frozen input file. Path is the workspace-relative slash
// path the worker resolves at runtime; Source is where the bytes came from
// when the run was created.
type InputsFile struct {
	Path   string `json:"path"`
	Source string `json:"source"`
	Kind   string `json:"kind"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// InputsManifest describes the frozen inputs of one run.
type InputsManifest struct {
	Files []InputsFile `json:"files"`
}

func inputsDir(runDir string) string {
	return filepath.Join(runDir, InputsDir)
}

func inputsFilesDir(runDir string) string {
	return filepath.Join(runDir, InputsDir, "files")
}

// InputsSnapshotPath is where the collected worker snapshot is frozen. The
// snapshot carries the exact bundled bytecode the run executed; it is frozen
// alongside the source files because the collection job directory is
// released when the run settles.
func InputsSnapshotPath(runDir string) string {
	return filepath.Join(runDir, InputsDir, "snapshot.json")
}

// WriteInputsSnapshot copies the collected snapshot into the run directory.
func WriteInputsSnapshot(runDir, snapshotPath string) error {
	raw, err := os.ReadFile(snapshotPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(inputsDir(runDir), 0755); err != nil {
		return err
	}
	return writeFileAtomic(InputsSnapshotPath(runDir), raw)
}

// InputsSnapshotExists reports whether this run archived its worker snapshot.
func InputsSnapshotExists(runDir string) bool {
	_, err := os.Stat(InputsSnapshotPath(runDir))
	return err == nil
}

// HashBytes digests one frozen input for the manifest.
func HashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func cleanInputsPath(name string) (string, error) {
	clean := path.Clean(filepath.ToSlash(filepath.FromSlash(name)))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || path.IsAbs(clean) {
		return "", errors.New("RUN_INPUTS_PATH_INVALID: " + name)
	}
	return clean, nil
}

// WriteInputsFile freezes one collected file under inputs/files/<path>. The
// path layout mirrors the workspace so readers can map files back to their
// runtime locations; the run directory itself never serves as a worker root,
// so the mirror is addressing, not execution.
func WriteInputsFile(runDir, name string, data []byte) error {
	clean, err := cleanInputsPath(name)
	if err != nil {
		return err
	}
	target := filepath.Join(inputsFilesDir(runDir), filepath.FromSlash(clean))
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return err
	}
	return writeFileAtomic(target, data)
}

// WriteInputsManifest records which files were frozen, in deterministic order.
func WriteInputsManifest(runDir string, files []InputsFile) error {
	sorted := append([]InputsFile{}, files...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	raw, err := json.MarshalIndent(InputsManifest{Files: sorted}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(inputsDir(runDir), 0755); err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(runDir, filepath.FromSlash(inputsManifestFile)), append(raw, '\n'))
}

// ReadInputsManifest reads the frozen input list. Missing means the run
// predates archiving.
func ReadInputsManifest(runDir string) (InputsManifest, error) {
	raw, err := os.ReadFile(filepath.Join(runDir, filepath.FromSlash(inputsManifestFile)))
	if errors.Is(err, os.ErrNotExist) {
		return InputsManifest{}, nil
	}
	if err != nil {
		return InputsManifest{}, err
	}
	var manifest InputsManifest
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil {
		return InputsManifest{}, errors.New("RUN_INPUTS_INVALID")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return InputsManifest{}, errors.New("RUN_INPUTS_INVALID")
	}
	return manifest, nil
}

// InputsFilePath returns the frozen file location for one workspace path.
func InputsFilePath(runDir, name string) string {
	return filepath.Join(inputsFilesDir(runDir), filepath.FromSlash(name))
}

// InputsWorkspaceRoot is the staging root a reproducing run executes against.
// It is a per-run directory populated from the frozen inputs, never the live
// workspace: the worker resolves data, asset, baseline and replay paths
// relative to its root, so reproduction needs a root holding the original
// bytes at the original paths.
func InputsWorkspaceRoot(runDir string) string {
	return filepath.Join(inputsDir(runDir), "workspace")
}

// StageInputsWorkspace materializes the frozen inputs into the run's private
// workspace root. Existing content is replaced wholesale: the inputs manifest
// is immutable after creation, so restaging is deterministic.
func StageInputsWorkspace(runDir string) error {
	manifest, err := ReadInputsManifest(runDir)
	if err != nil {
		return err
	}
	if len(manifest.Files) == 0 {
		return errors.New("RUN_INPUTS_NOT_ARCHIVED")
	}
	root := InputsWorkspaceRoot(runDir)
	if err := os.RemoveAll(root); err != nil {
		return err
	}
	for _, item := range manifest.Files {
		clean, err := cleanInputsPath(item.Path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(InputsFilePath(runDir, clean))
		if err != nil {
			return err
		}
		if int64(len(data)) != item.Size || HashBytes(data) != item.SHA256 {
			return errors.New("RUN_INPUT_DIGEST_MISMATCH: " + clean)
		}
		target := filepath.Join(root, filepath.FromSlash(clean))
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0644); err != nil {
			return err
		}
	}
	return nil
}
