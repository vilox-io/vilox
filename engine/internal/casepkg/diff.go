package casepkg

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

func Diff(baselineDir, localWorkspaceRoot, upstreamDir string) (DiffResult, error) {
	baseline, err := LoadManifest(baselineDir)
	if err != nil {
		return DiffResult{}, err
	}
	local, err := LoadManifest(filepath.Join(localWorkspaceRoot, filepath.FromSlash(path.Join("cases", baseline.ID))))
	if err != nil {
		return DiffResult{}, err
	}
	upstream, err := LoadManifest(upstreamDir)
	if err != nil {
		return DiffResult{}, err
	}
	if local.ID != baseline.ID || upstream.ID != baseline.ID {
		return DiffResult{}, invalid("CASE_DIFF_ID_CHANGED", baseline.ID)
	}
	paths := map[string]bool{ManifestName: true}
	for _, manifest := range []Manifest{baseline, local, upstream} {
		for _, item := range manifest.Files {
			paths[item.Path] = true
		}
	}
	result := DiffResult{Local: []FileDiff{}, Upstream: []FileDiff{}, Conflicts: []FileDiff{}}
	for name := range paths {
		baselineDigest, baselinePresent, err := digestIfPresent(baselineDir, baseline, name)
		if err != nil {
			return DiffResult{}, err
		}
		localDigest, localPresent, err := digestWorkspace(localWorkspaceRoot, local, name)
		if err != nil {
			return DiffResult{}, err
		}
		upstreamDigest, upstreamPresent, err := digestIfPresent(upstreamDir, upstream, name)
		if err != nil {
			return DiffResult{}, err
		}
		localChanged := localPresent != baselinePresent || localDigest != baselineDigest
		upstreamChanged := upstreamPresent != baselinePresent || upstreamDigest != baselineDigest
		if !localChanged && !upstreamChanged {
			continue
		}
		item := FileDiff{
			Path: name, BaselineDigest: baselineDigest, LocalDigest: localDigest,
			UpstreamDigest: upstreamDigest,
		}
		if localChanged {
			item.LocalChange = changeKind(baselinePresent, localPresent, baselineDigest, localDigest)
		}
		if upstreamChanged {
			item.UpstreamChange = changeKind(baselinePresent, upstreamPresent, baselineDigest, upstreamDigest)
		}
		switch {
		case localChanged && upstreamChanged:
			item.SameResult = localPresent == upstreamPresent && localDigest == upstreamDigest
			result.Conflicts = append(result.Conflicts, item)
		case localChanged:
			result.Local = append(result.Local, item)
		case upstreamChanged:
			result.Upstream = append(result.Upstream, item)
		}
	}
	for _, values := range []*[]FileDiff{&result.Local, &result.Upstream, &result.Conflicts} {
		slices.SortFunc(*values, func(a, b FileDiff) int {
			return strings.Compare(a.Path, b.Path)
		})
	}
	return result, nil
}

func digestWorkspace(root string, manifest Manifest, filePath string) (string, bool, error) {
	target := ""
	if filePath == ManifestName {
		target = path.Join("cases", manifest.ID, ManifestName)
	} else {
		for _, item := range manifest.Files {
			if item.Path == filePath {
				target = item.Target
				break
			}
		}
	}
	if target == "" {
		return "", false, nil
	}
	destination, err := safeDestination(root, target)
	if err != nil {
		return "", false, err
	}
	raw, err := os.ReadFile(destination)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return fileDigest(raw), true, nil
}

func changeKind(baselinePresent, nextPresent bool, baselineDigest, nextDigest string) string {
	switch {
	case !baselinePresent && nextPresent:
		return "added"
	case baselinePresent && !nextPresent:
		return "deleted"
	case baselineDigest != nextDigest:
		return "modified"
	default:
		return ""
	}
}
