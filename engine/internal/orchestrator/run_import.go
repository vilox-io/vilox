package orchestrator

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/resources"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

type runBundle struct {
	rundir.Record
	Inline map[string]resources.PortableInline `json:"inlineResources,omitempty"`
}

// ImportFileRun restores a finished run with a new ID. Never publish an
// incomplete run, execute imported code or write into the live case tree.
func (o *Orchestrator) ImportFileRun(ctx context.Context, workspace, archive string) (map[string]any, error) {
	w, root, err := o.caseRoot(ctx, workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if !filepath.IsAbs(archive) {
		archive = filepath.Join(w.Root, filepath.FromSlash(archive))
	}
	reader, err := zip.OpenReader(archive)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	if err := root.MkdirAll("runs", 0755); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(w.Root, ".import-run-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	if err := extractRunArchive(ctx, stage, reader.File); err != nil {
		return nil, err
	}

	raw, err := os.ReadFile(filepath.Join(stage, "bundle.json"))
	if err != nil {
		return nil, err
	}
	var bundle runBundle
	if err = json.Unmarshal(raw, &bundle); err != nil {
		return nil, err
	}
	raw, err = os.ReadFile(filepath.Join(stage, "result.json"))
	if err != nil {
		return nil, err
	}
	var result rundir.Result
	if err = json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	raw, err = os.ReadFile(filepath.Join(stage, rundir.BindingsFile))
	if err != nil {
		return nil, err
	}
	bindings, err := rundir.DecodeBindings(raw)
	if err != nil {
		return nil, err
	}
	if err = validateRunBindings(bindings); err != nil {
		return nil, err
	}
	if err = rundir.StageInputsWorkspace(stage); err != nil {
		return nil, err
	}
	raw, err = os.ReadFile(rundir.InputsSnapshotPath(stage))
	if err != nil || !json.Valid(raw) {
		return nil, errors.New("RUN_IMPORT_SNAPSHOT_INVALID")
	}
	bundle.App.Path = ""
	record, err := rundir.Restore(stage, bundle.Record, result)
	if err != nil {
		return nil, err
	}
	manifest, err := rundir.ReadInputsManifest(stage)
	if err != nil {
		return nil, err
	}
	dest := path.Join("runs", record.RunID)
	cases, mocks, ids := []string{}, []string{}, []string{}
	for _, item := range manifest.Files {
		name := path.Join(dest, rundir.InputsDir, "files", item.Path)
		if strings.HasSuffix(item.Path, ".vilox.ts") {
			cases = append(cases, name)
		}
		if strings.HasPrefix(item.Path, "mocks/") {
			mocks = append(mocks, name)
		}
	}
	for _, c := range record.Cases {
		if !fs.ValidPath(c.Path) || !filepath.IsLocal(c.Path) {
			return nil, errors.New("RUN_IMPORT_PATH_INVALID")
		}
		if _, err := os.Stat(rundir.InputsFilePath(stage, c.Path)); err != nil {
			return nil, err
		}
		ids = append(ids, c.CaseID)
	}
	sort.Strings(cases)
	sort.Strings(mocks)
	for _, binding := range bindings.Resources {
		if !strings.HasPrefix(binding.ResolvedRevision, "sha256:") {
			continue
		}
		value, found := bundle.Inline[binding.Input]
		if !found {
			return nil, errors.New("RUN_IMPORT_INLINE_MISSING")
		}
		if o.Protocol == nil || o.Protocol.Resources == nil {
			return nil, errors.New("RESOURCE_MANAGER_UNAVAILABLE")
		}
		if err := o.Protocol.Resources.RestoreInline(ctx, binding, value); err != nil {
			return nil, err
		}
	}
	if err := os.Remove(filepath.Join(stage, "bundle.json")); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := root.Rename(filepath.Base(stage), dest); err != nil {
		return nil, err
	}
	o.publishRunRecord(workspace, record)
	return map[string]any{"cases": cases, "mocks": mocks, "caseIds": ids, "sceneId": "", "runId": record.RunID, "sourceRunId": record.SourceRunID}, nil
}

func extractRunArchive(ctx context.Context, stage string, files []*zip.File) error {
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := file.Name
		if file.FileInfo().IsDir() {
			continue
		}
		if !fs.ValidPath(name) || !filepath.IsLocal(name) || strings.Contains(name, `\`) || !file.Mode().IsRegular() {
			return errors.New("RUN_IMPORT_PATH_INVALID")
		}
		switch name {
		case "bundle.json", rundir.BindingsFile, "inputs/manifest.json", "inputs/snapshot.json":
		case "result/timings.json":
			// The export contains an aggregate report, not raw timing rows.
			continue
		case "result/result.json":
			name = "result.json"
		default:
			if strings.HasPrefix(name, "result/") {
				name = strings.TrimPrefix(name, "result/")
				if !strings.Contains(name, "/attempts/") {
					return errors.New("RUN_IMPORT_PATH_INVALID")
				}
			} else {
				name = path.Join(rundir.InputsDir, "files", name)
			}
		}
		target := filepath.Join(stage, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		src, err := file.Open()
		if err != nil {
			return err
		}
		dst, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			src.Close()
			return err
		}
		_, err = io.Copy(dst, src)
		if err = errors.Join(err, src.Close(), dst.Close()); err != nil {
			return err
		}
	}
	return nil
}
