package providers

import (
	"github.com/vilox-io/vilox/engine/contracts"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// FreezeFile reads the selected object through one descriptor while creating an
// exclusive private snapshot. Device tools never read the draft.
func FreezeFile(r *AgentRegistry, record contracts.PreparationRecord) (string, error) {
	return FreezeNamedFile(r, record, "artifact", "artifact")
}
func FreezeNamedFile(r *AgentRegistry, record contracts.PreparationRecord, sourceKey, name string) (string, error) {
	source := Parameter(record, sourceKey)
	target := filepath.Join(PreparationDir(r, record), name+filepath.Ext(source))
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return "", err
	}
	if err := copyArtifactFile(source, target); err != nil {
		return "", err
	}
	return target, nil
}
func copyArtifactFile(source, target string) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("PREPARATION_ARTIFACT_NOT_REGULAR")
	}
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm()&0700)
	if err != nil {
		return err
	}
	_, err = io.Copy(output, io.LimitReader(input, 2<<30+1))
	if err == nil {
		err = output.Sync()
	}
	closeErr := output.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	stat, err := os.Stat(target)
	if err != nil {
		return err
	}
	if stat.Size() > 2<<30 {
		return errors.New("PREPARATION_ARTIFACT_BUDGET")
	}
	return nil
}

// ProductEntry freezes only products actually named by the xctestrun, not its whole directory.
type ProductEntry struct {
	Path      string `json:"path"`
	Link      string `json:"link,omitempty"`
	Mode      uint32 `json:"mode"`
	Directory bool   `json:"directory"`
}

// Expand only the leading Xcode path component. The resolved filesystem
// path is literal and may itself contain double underscores.
func productPath(path, root, host string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	token, suffix, _ := strings.Cut(path, "/")
	var base string
	switch token {
	case "__TESTROOT__":
		base = root
	case "__TESTHOST__":
		base = host
	}
	if !filepath.IsAbs(base) || strings.Contains(suffix, "__") {
		return "", errors.New("IOS_PRODUCT_PATH_UNRESOLVED")
	}
	return filepath.Join(base, suffix), nil
}

func TestProductPlan(descriptor string, document map[string]any) ([]ProductEntry, error) {
	root := filepath.Dir(descriptor)
	paths := []string{descriptor}
	var collect func(map[string]any, string) error
	collect = func(object map[string]any, host string) error {
		if v, ok := object["TestHostPath"].(string); ok {
			var err error
			host, err = productPath(v, root, "")
			if err != nil {
				return err
			}
		}
		for key, value := range object {
			add := func(path string) error {
				if strings.HasPrefix(path, "__PLATFORMS__/") {
					return nil
				}
				path, err := productPath(path, root, host)
				if err != nil {
					return err
				}
				relative, err := filepath.Rel(root, path)
				if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
					return errors.New("IOS_SIGNED_PRODUCT_OUT_OF_SCOPE")
				}
				paths = append(paths, path)
				return nil
			}
			switch v := value.(type) {
			case string:
				if key == "TestHostPath" || key == "TestBundlePath" || key == "UITargetAppPath" {
					if err := add(v); err != nil {
						return err
					}
				}
			case map[string]any:
				if err := collect(v, host); err != nil {
					return err
				}
			case []any:
				for _, item := range v {
					switch child := item.(type) {
					case map[string]any:
						if err := collect(child, host); err != nil {
							return err
						}
					case string:
						if key == "DependentProductPaths" {
							if err := add(child); err != nil {
								return err
							}
						}
					}
				}
			}
		}
		return nil
	}
	if err := collect(document, ""); err != nil {
		return nil, err
	}
	entries := map[string]ProductEntry{}
	var bytes int64
	for _, path := range paths {
		err := filepath.WalkDir(path, func(current string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			relative, err := filepath.Rel(root, current)
			if err != nil {
				return err
			}
			if _, ok := entries[relative]; ok {
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			bytes += info.Size()
			if bytes > 2<<30 || len(entries) >= 100000 {
				return errors.New("IOS_SIGNED_PRODUCTS_BUDGET")
			}
			item := ProductEntry{Path: relative, Mode: uint32(info.Mode().Perm() & 0700), Directory: entry.IsDir()}
			if info.Mode()&os.ModeSymlink != 0 {
				item.Link, err = os.Readlink(current)
				if err != nil {
					return err
				}
				resolved, err := filepath.EvalSymlinks(current)
				if err != nil {
					return err
				}
				rel, err := filepath.Rel(root, resolved)
				if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(item.Link) {
					return errors.New("IOS_SIGNED_PRODUCT_OUT_OF_SCOPE")
				}
			}
			entries[relative] = item
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	ordered := make([]ProductEntry, 0, len(entries))
	for _, entry := range entries {
		ordered = append(ordered, entry)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Path < ordered[j].Path })
	return ordered, nil
}
func PreparedTestProducts(record contracts.PreparationRecord) ([]ProductEntry, error) {
	raw, err := json.Marshal(record.Parameters["productEntries"])
	if err != nil {
		return nil, err
	}
	var entries []ProductEntry
	if err = json.Unmarshal(raw, &entries); err != nil || len(entries) == 0 {
		return nil, errors.New("IOS_PRODUCT_PLAN_REQUIRED")
	}
	return entries, nil
}

func FreezeTestProducts(r *AgentRegistry, record contracts.PreparationRecord) (string, string, error) {
	source := filepath.Dir(Parameter(record, "artifact"))
	target := filepath.Join(PreparationDir(r, record), "products")
	entries, err := PreparedTestProducts(record)
	if err != nil {
		return "", "", err
	}
	if err = os.MkdirAll(target, 0700); err != nil {
		return "", "", err
	}
	for _, entry := range entries {
		clean := filepath.Clean(entry.Path)
		if clean == "." || clean == ".." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return "", "", errors.New("IOS_PRODUCT_SNAPSHOT_OUT_OF_SCOPE")
		}
		original, destination := filepath.Join(source, clean), filepath.Join(target, clean)
		if entry.Directory {
			if err = os.MkdirAll(destination, os.FileMode(entry.Mode)); err != nil {
				return "", "", err
			}
			continue
		}
		if err = os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
			return "", "", err
		}
		if entry.Link != "" {
			actual, e := os.Readlink(original)
			if e != nil {
				return "", "", e
			}
			if err = os.Symlink(actual, destination); err != nil {
				return "", "", err
			}
			continue
		}
		if e := copyArtifactFile(original, destination); e != nil {
			return "", "", e
		}
		if err = os.Chmod(destination, os.FileMode(entry.Mode)); err != nil {
			return "", "", err
		}
	}
	descriptor := filepath.Join(target, filepath.Base(Parameter(record, "artifact")))
	return descriptor, target, nil
}
