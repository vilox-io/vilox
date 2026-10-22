package workersup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

const runtimeManifestFormat = "vilox-runtime-v1"

var errRuntimeManifest = errors.New("RUNTIME_MANIFEST_INVALID")
var runtimePackageName = regexp.MustCompile(`^(?:@[a-zA-Z0-9._-]+/)?[a-zA-Z0-9._-]+$`)
var runtimeDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)
var runtimeHashBuffers = sync.Pool{New: func() any { return make([]byte, 128*1024) }}

type runtimeFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

func (f *runtimeFile) UnmarshalJSON(b []byte) error {
	var raw struct {
		Path   *string `json:"path"`
		Size   *int64  `json:"size"`
		SHA256 *string `json:"sha256"`
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&raw); err != nil || raw.Path == nil || raw.Size == nil || raw.SHA256 == nil {
		return errRuntimeManifest
	}
	*f = runtimeFile{Path: *raw.Path, Size: *raw.Size, SHA256: *raw.SHA256}
	return nil
}

type runtimeManifest struct {
	Format             string        `json:"format"`
	Version            string        `json:"version"`
	ProtocolVersion    string        `json:"protocolVersion"`
	SDKHash            string        `json:"sdkHash"`
	BootstrapFilesHash string        `json:"bootstrapFilesHash"`
	SDKFiles           []runtimeFile `json:"sdkFiles"`
	BootstrapFiles     []runtimeFile `json:"bootstrapFiles"`
}
type runtimeMetadata struct {
	Name                 string            `json:"name"`
	Version              string            `json:"version"`
	Dependencies         map[string]string `json:"dependencies"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
	PeerDependencies     map[string]string `json:"peerDependencies"`
	PeerDependenciesMeta map[string]struct {
		Optional bool `json:"optional"`
	} `json:"peerDependenciesMeta"`
}

func portableRuntimePath(path string) bool {
	if path == "" || !utf8.ValidString(path) || strings.Contains(path, `\`) {
		return false
	}
	for _, c := range path {
		if c < 32 || c == 127 {
			return false
		}
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}
func runtimeRelative(root, path string) (string, error) {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.Join(root, rel) != path {
		return "", errRuntimeManifest
	}
	rel = filepath.ToSlash(rel)
	if !portableRuntimePath(rel) {
		return "", errRuntimeManifest
	}
	return rel, nil
}
func plainRuntimePath(root, path string, directory bool) error {
	rel, err := runtimeRelative(root, path)
	if err != nil {
		return err
	}
	current := root
	for _, part := range strings.Split(rel, "/") {
		current = filepath.Join(current, part)
		s, e := os.Lstat(current)
		if e != nil {
			return e
		}
		if s.Mode()&os.ModeSymlink != 0 || (!s.IsDir() && !s.Mode().IsRegular()) {
			return errRuntimeManifest
		}
		if current == path && (directory && !s.IsDir() || !directory && !s.Mode().IsRegular()) {
			return errRuntimeManifest
		}
	}
	return nil
}
func runtimeFileIdentity(ctx context.Context, root, path string) (runtimeFile, error) {
	if err := ctx.Err(); err != nil {
		return runtimeFile{}, err
	}
	if err := plainRuntimePath(root, path, false); err != nil {
		return runtimeFile{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return runtimeFile{}, err
	}
	defer f.Close()
	h := sha256.New()
	b := runtimeHashBuffers.Get().([]byte)
	defer runtimeHashBuffers.Put(b)
	var size int64
	for {
		if err = ctx.Err(); err != nil {
			return runtimeFile{}, err
		}
		n, e := f.Read(b)
		if n > 0 {
			_, _ = h.Write(b[:n])
			size += int64(n)
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return runtimeFile{}, e
		}
	}
	rel, err := runtimeRelative(root, path)
	if err != nil {
		return runtimeFile{}, err
	}
	return runtimeFile{Path: rel, Size: size, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}
func runtimeFilesHash(files []runtimeFile) string {
	h := sha256.New()
	_, _ = io.WriteString(h, "vilox-runtime-files-v1\n")
	for _, f := range files {
		_, _ = io.WriteString(h, f.Path+"\x00"+strconv.FormatInt(f.Size, 10)+"\x00"+f.SHA256+"\n")
	}
	return hex.EncodeToString(h.Sum(nil))
}
func runtimeBootstrapHash(filesHash, nodeHash string) string {
	return Hash([]byte("vilox-runtime-bootstrap-v1\n" + filesHash + "\n" + nodeHash + "\n"))
}
func readRuntimeMetadata(root, directory string) (runtimeMetadata, error) {
	path := filepath.Join(directory, "package.json")
	if err := plainRuntimePath(root, path, false); err != nil {
		return runtimeMetadata{}, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return runtimeMetadata{}, err
	}
	var meta runtimeMetadata
	var raw map[string]json.RawMessage
	if err = json.Unmarshal(b, &raw); err != nil || raw == nil {
		return runtimeMetadata{}, errRuntimeManifest
	}
	for _, key := range []string{"name", "version", "dependencies", "optionalDependencies", "peerDependencies", "peerDependenciesMeta"} {
		if value, ok := raw[key]; ok && bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return runtimeMetadata{}, errRuntimeManifest
		}
	}
	if rawPeers, ok := raw["peerDependenciesMeta"]; ok {
		var peers map[string]json.RawMessage
		if err = json.Unmarshal(rawPeers, &peers); err != nil {
			return runtimeMetadata{}, errRuntimeManifest
		}
		for _, b := range peers {
			var peer map[string]json.RawMessage
			if err = json.Unmarshal(b, &peer); err != nil || peer == nil {
				return runtimeMetadata{}, errRuntimeManifest
			}
			if optional, ok := peer["optional"]; ok && !bytes.Equal(bytes.TrimSpace(optional), []byte("true")) && !bytes.Equal(bytes.TrimSpace(optional), []byte("false")) {
				return runtimeMetadata{}, errRuntimeManifest
			}
		}
	}
	if err = json.Unmarshal(b, &meta); err != nil {
		return runtimeMetadata{}, errRuntimeManifest
	}
	return meta, nil
}
func runtimeDependencies(meta runtimeMetadata) (map[string]bool, error) {
	deps := map[string]bool{}
	for _, group := range []struct {
		values   map[string]string
		optional bool
		peer     bool
	}{{meta.Dependencies, false, false}, {meta.OptionalDependencies, true, false}, {meta.PeerDependencies, false, true}} {
		for name, version := range group.values {
			if !runtimePackageName.MatchString(name) || !portableRuntimePath(name) || version == "" {
				return nil, errRuntimeManifest
			}
			if _, ok := deps[name]; group.peer && ok {
				continue
			}
			deps[name] = group.optional || group.peer && meta.PeerDependenciesMeta[name].Optional
		}
	}
	return deps, nil
}
func resolveRuntimeDependency(root, from, name string, optional bool) (string, error) {
	for current := from; ; current = filepath.Dir(current) {
		if filepath.Base(current) != "node_modules" {
			candidate := filepath.Join(current, "node_modules", filepath.FromSlash(name))
			if err := plainRuntimePath(root, candidate, true); err == nil {
				return candidate, nil
			} else if !os.IsNotExist(err) {
				return "", err
			}
		}
		if current == root {
			break
		}
		if _, err := runtimeRelative(root, current); err != nil {
			return "", err
		}
	}
	if !optional {
		return "", errors.New("RUNTIME_DEPENDENCY_MISSING")
	}
	return "", nil
}
func walkRuntimeFiles(ctx context.Context, root, directory string, selectFile func(string) bool, skipModules bool, files *[]runtimeFile) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := plainRuntimePath(root, directory, true); err != nil {
		return err
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		path := filepath.Join(directory, entry.Name())
		rel, e := runtimeRelative(root, path)
		if e != nil || entry.Type()&os.ModeSymlink != 0 || (!entry.IsDir() && !entry.Type().IsRegular()) {
			return errRuntimeManifest
		}
		if entry.IsDir() {
			if !skipModules || entry.Name() != "node_modules" {
				if err = walkRuntimeFiles(ctx, root, path, selectFile, skipModules, files); err != nil {
					return err
				}
			}
		} else if selectFile(rel) {
			f, e := runtimeFileIdentity(ctx, root, path)
			if e != nil {
				return e
			}
			*files = append(*files, f)
		}
	}
	return nil
}
func actualSDKFiles(ctx context.Context, root string) ([]runtimeFile, error) {
	metadata, err := runtimeFileIdentity(ctx, root, filepath.Join(root, "package.json"))
	if err != nil {
		return nil, err
	}
	files := []runtimeFile{metadata}
	err = walkRuntimeFiles(ctx, root, filepath.Join(root, "dist"), func(path string) bool {
		return (strings.HasSuffix(path, ".js") || strings.HasSuffix(path, ".json")) && path != "dist/runner.js" && path != "dist/runtime.json"
	}, false, &files)
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	index := false
	for _, f := range files {
		index = index || f.Path == "dist/index.js"
	}
	if !index {
		return nil, errRuntimeManifest
	}
	return files, nil
}
func actualBootstrapFiles(ctx context.Context, root string, sdk []runtimeFile, meta runtimeMetadata) ([]runtimeFile, error) {
	runner, err := runtimeFileIdentity(ctx, root, filepath.Join(root, "dist", "runner.js"))
	if err != nil {
		return nil, err
	}
	files := append(append([]runtimeFile{}, sdk...), runner)
	visited := map[string]bool{}
	var visit func(string, runtimeMetadata) error
	visit = func(directory string, meta runtimeMetadata) error {
		deps, e := runtimeDependencies(meta)
		if e != nil {
			return e
		}
		names := make([]string, 0, len(deps))
		for name := range deps {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			dep, e := resolveRuntimeDependency(root, directory, name, deps[name])
			if e != nil {
				return e
			}
			if dep == "" || visited[dep] {
				continue
			}
			visited[dep] = true
			depMeta, e := readRuntimeMetadata(root, dep)
			if e != nil {
				return e
			}
			if e = walkRuntimeFiles(ctx, root, dep, func(string) bool { return true }, true, &files); e != nil {
				return e
			}
			if e = visit(dep, depMeta); e != nil {
				return e
			}
		}
		return nil
	}
	if err = visit(root, meta); err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}
func validRuntimeFiles(files []runtimeFile) bool {
	if len(files) == 0 {
		return false
	}
	previous := ""
	for _, f := range files {
		if !portableRuntimePath(f.Path) || previous != "" && previous >= f.Path || f.Size < 0 || f.Size > 9007199254740991 || !runtimeDigest.MatchString(f.SHA256) {
			return false
		}
		previous = f.Path
	}
	return true
}
func verifyRuntimeIdentity(ctx context.Context, bootstrap, node string) (RuntimeIdentity, error) {
	absolute, err := filepath.Abs(bootstrap)
	if err != nil {
		return RuntimeIdentity{}, err
	}
	root, err := filepath.EvalSymlinks(filepath.Dir(filepath.Dir(absolute)))
	if err != nil {
		return RuntimeIdentity{}, err
	}
	if filepath.Join(root, "dist", "runner.js") != filepath.Join(root, filepath.Base(filepath.Dir(absolute)), filepath.Base(absolute)) {
		return RuntimeIdentity{}, errRuntimeManifest
	}
	manifestPath := filepath.Join(root, "dist", "runtime.json")
	if err = plainRuntimePath(root, manifestPath, false); err != nil {
		return RuntimeIdentity{}, err
	}
	b, err := os.ReadFile(manifestPath)
	if err != nil {
		return RuntimeIdentity{}, err
	}
	var manifest runtimeManifest
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&manifest); err != nil || manifest.Format != runtimeManifestFormat || manifest.Version == "" || manifest.ProtocolVersion == "" || !runtimeDigest.MatchString(manifest.SDKHash) || !runtimeDigest.MatchString(manifest.BootstrapFilesHash) || !validRuntimeFiles(manifest.SDKFiles) || !validRuntimeFiles(manifest.BootstrapFiles) {
		return RuntimeIdentity{}, errRuntimeManifest
	}
	var trailing any
	if decoder.Decode(&trailing) != io.EOF {
		return RuntimeIdentity{}, errRuntimeManifest
	}
	meta, err := readRuntimeMetadata(root, root)
	if err != nil || meta.Name != "@vilox/wright" || meta.Version != manifest.Version {
		return RuntimeIdentity{}, errRuntimeManifest
	}
	sdk, err := actualSDKFiles(ctx, root)
	if err != nil {
		return RuntimeIdentity{}, err
	}
	if !reflect.DeepEqual(sdk, manifest.SDKFiles) || runtimeFilesHash(sdk) != manifest.SDKHash {
		return RuntimeIdentity{}, errors.New("SDK_RUNTIME_HASH_MISMATCH")
	}
	files, err := actualBootstrapFiles(ctx, root, sdk, meta)
	if err != nil {
		return RuntimeIdentity{}, err
	}
	if !reflect.DeepEqual(files, manifest.BootstrapFiles) || runtimeFilesHash(files) != manifest.BootstrapFilesHash {
		return RuntimeIdentity{}, errors.New("BOOTSTRAP_RUNTIME_HASH_MISMATCH")
	}
	resolvedNode, err := exec.LookPath(node)
	if err == nil {
		resolvedNode, err = filepath.Abs(resolvedNode)
	}
	if err == nil {
		resolvedNode, err = filepath.EvalSymlinks(resolvedNode)
	}
	if err != nil {
		return RuntimeIdentity{}, errors.New("NODE_RUNTIME_UNAVAILABLE")
	}
	// Node is the explicitly configured executable, outside the Worker package.
	// It is never obtained from a path in an untrusted runtime manifest.
	nodeRoot, err := filepath.EvalSymlinks(filepath.Dir(resolvedNode))
	if err != nil {
		return RuntimeIdentity{}, errors.New("NODE_RUNTIME_UNAVAILABLE")
	}
	nodeFile, err := runtimeFileIdentity(ctx, nodeRoot, resolvedNode)
	if err != nil {
		return RuntimeIdentity{}, fmt.Errorf("NODE_RUNTIME_UNAVAILABLE: %w", err)
	}
	cmd := exec.CommandContext(ctx, resolvedNode, "--version")
	cmd.Env = workerEnvironment(nil)
	v, err := cmd.Output()
	if err != nil {
		return RuntimeIdentity{}, errors.New("NODE_RUNTIME_UNAVAILABLE")
	}
	return RuntimeIdentity{NodeVersion: strings.TrimSpace(string(v)), BootstrapHash: runtimeBootstrapHash(manifest.BootstrapFilesHash, nodeFile.SHA256), SDKHash: manifest.SDKHash, ProtocolVersion: manifest.ProtocolVersion}, nil
}
