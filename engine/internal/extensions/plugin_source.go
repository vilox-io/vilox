package extensions

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/vilox-io/vilox/engine/contracts"
)

// PreparePlugin takes one source snapshot for catalog installation, local
// builds and publication. Only a Go source package needs the toolchain.
func (m Manager) PreparePlugin(ctx context.Context, sourceDir, snapshot, catalogDigest string, progress func(phase, detail string)) (string, error) {
	root, err := filepath.EvalSymlinks(sourceDir)
	if err != nil {
		return "", err
	}
	var files []string
	if catalogDigest != "" {
		files, err = trackedPluginFiles(ctx, root)
	} else {
		files, err = localPluginFiles(ctx, root)
	}
	if err != nil {
		return "", err
	}
	digest, err := pluginSourceDigest(ctx, root, files, snapshot)
	if err != nil {
		return "", err
	}
	if catalogDigest != "" && digest != catalogDigest {
		return "", errors.New("CATALOG_PACKAGE_DIGEST_MISMATCH")
	}
	manifest, err := ReadSourceManifest(snapshot)
	if err != nil {
		return "", err
	}
	if goSourcePackage(snapshot) {
		return buildGoPlugin(ctx, filepath.Join(m.Root, "plugin-build-cache"), snapshot, digest, manifest, progress)
	}
	if len(manifest.Artifacts) != 0 {
		if progress != nil {
			progress("install", "Preparing verified host artifact")
		}
		return prepareArtifact(ctx, m.directory(), snapshot, manifest)
	}
	_, err = readInstallManifest(snapshot, contracts.CommandNamespaces())
	return snapshot, err
}

// Local authors can start without a Git repository. An index, when present,
// explicitly selects the files shared by the build and publication.
func localPluginFiles(ctx context.Context, root string) ([]string, error) {
	for dir := root; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return trackedPluginFiles(ctx, root)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	manifest, err := ReadSourceManifest(root)
	if err != nil {
		return nil, err
	}
	if len(manifest.Artifacts) > 0 {
		return []string{"plugin.json"}, nil
	}
	if err := validateGoModule(root); err != nil {
		return nil, err
	}
	files := map[string]bool{"go.mod": true, "plugin.json": true}
	if _, err := os.Stat(filepath.Join(root, "go.sum")); err == nil {
		files["go.sum"] = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, decoder := range manifest.Decoders {
		files[decoder.SchemaPath] = true
		if decoder.ContextSchemaPath != "" {
			files[decoder.ContextSchemaPath] = true
		}
	}
	// Let Go select root-package inputs, including embedded data. Preserve
	// the complete vendored dependency tree and its license files.
	goPath, err := findGoForPlugin(ctx)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, goPath, "list", "-deps", "-json=Dir,Standard,GoFiles,HFiles,SFiles,SysoFiles,EmbedFiles", ".")
	cmd.Dir, cmd.Env = root, goPluginBuildEnvironment()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, goPluginCommandError(err, stderr.String())
	}
	decoder := json.NewDecoder(bytes.NewReader(output))
	for decoder.More() {
		var pkg struct {
			Dir                                            string
			Standard                                       bool
			GoFiles, HFiles, SFiles, SysoFiles, EmbedFiles []string
		}
		if err := decoder.Decode(&pkg); err != nil {
			return nil, err
		}
		if pkg.Standard {
			continue
		}
		rel, err := filepath.Rel(root, pkg.Dir)
		if err != nil || !filepath.IsLocal(rel) {
			return nil, fmt.Errorf("PLUGIN_SOURCE_PATH_INVALID: %s", pkg.Dir)
		}
		for _, name := range slices.Concat(pkg.GoFiles, pkg.HFiles, pkg.SFiles, pkg.SysoFiles, pkg.EmbedFiles) {
			files[filepath.ToSlash(filepath.Join(rel, name))] = true
		}
	}
	vendor := filepath.Join(root, "vendor")
	err = filepath.WalkDir(vendor, func(path string, entry fs.DirEntry, err error) error {
		if path == vendor && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = true
		return nil
	})
	return slices.Collect(maps.Keys(files)), err
}

// Preserve the existing catalog digest format. When taking a snapshot, hash
// the very bytes copied for compilation, including prebuilt catalog packages.
func pluginSourceDigest(ctx context.Context, root string, names []string, destination string) (string, error) {
	source, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer source.Close()
	slices.Sort(names)
	hash := sha256.New()
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		rel := filepath.FromSlash(name)
		if !RelativePath(rel) {
			return "", fmt.Errorf("PLUGIN_SOURCE_PATH_INVALID: %s", name)
		}
		info, err := source.Lstat(rel)
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("PLUGIN_REGULAR_FILE_REQUIRED: %s", name)
		}
		input, err := source.Open(rel)
		if err != nil {
			return "", err
		}
		io.WriteString(hash, name+"\x00")
		if destination == "" {
			_, err = io.Copy(hash, input)
		} else {
			err = copyFile(filepath.Join(destination, rel), io.TeeReader(input, hash), info.Mode())
		}
		if err = errors.Join(err, input.Close()); err != nil {
			return "", err
		}
		hash.Write([]byte{0})
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
