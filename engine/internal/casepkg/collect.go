package casepkg

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

var (
	importPattern           = regexp.MustCompile(`(?:from\s+|import\s*)["']([^"']+)["']`)
	requirePattern          = regexp.MustCompile(`require\s*\(\s*["']([^"']+)["']\s*\)`)
	dynamicImportPattern    = regexp.MustCompile(`\bimport\s*\(\s*`)
	dynamicMockPattern      = regexp.MustCompile(`(?:context\.net\.)?mock\s*\(\s*`)
	mockPattern             = regexp.MustCompile(`(?:context\.net\.)?mock\s*\(\s*["']([^"']+)["'](?:\s*,\s*["']([^"'\\]+)["']\s*[,\)])?`)
	assetPattern            = regexp.MustCompile(`(?:data\.(?:json|csv)|asset)\s*\(\s*["']([^"']+)["']`)
	dynamicAssetPattern     = regexp.MustCompile(`(?:\basset|data\.(?:json|csv))\s*\(\s*`)
	visualPattern           = regexp.MustCompile(`expect\.visual(?:Component)?\s*\(\s*([^;]+?)\)\s*(?:\.\s*toMatch\s*\(|;|$)`)
	componentKeyPattern     = regexp.MustCompile(`(?:^|[,{])\s*["']?(component|state)["']?\s*:\s*["']([A-Za-z0-9][A-Za-z0-9._-]*)["']`)
	quotedPattern           = regexp.MustCompile(`"((?:[^"\\\r\n]|\\.)*)"|'((?:[^'\\\r\n]|\\.)*)'`)
	expectedSnapshotPattern = regexp.MustCompile(`expectedSnapshotPath\s*:\s*["']([^"']+)["']`)
)

func Collect(request CollectRequest) (Collection, error) {
	root, err := filepath.Abs(request.Root)
	if err != nil {
		return Collection{}, err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return Collection{}, err
	}
	if !stableIDPattern.MatchString(request.ID) {
		return Collection{}, invalid("CASE_ID_INVALID", request.ID)
	}
	if len(request.Entries) == 0 {
		return Collection{}, invalid("CASE_ENTRIES_REQUIRED", "")
	}
	app := request.App
	for index, platform := range app.Platforms {
		app.Platforms[index] = strings.ToLower(platform)
	}

	queue := make([]string, 0, len(request.Entries))
	entrySet := map[string]bool{}
	for _, original := range request.Entries {
		relative, err := workspaceRelative(realRoot, original)
		if err != nil {
			return Collection{}, err
		}
		if !strings.HasSuffix(relative, ".vilox.ts") {
			return Collection{}, invalid("CASE_ENTRY_INVALID", original)
		}
		queue = append(queue, relative)
		entrySet[relative] = true
	}

	visited := map[string]bool{}
	sources := map[string]bool{}
	inputRefs := slices.Clone(request.InputRefs)
	mockResponses := map[string][]string{}
	confirmations := []AuthorConfirmation{}

	for len(queue) > 0 {
		relative := queue[0]
		queue = queue[1:]
		if visited[relative] {
			continue
		}
		visited[relative] = true
		raw, err := readWithinRoot(realRoot, relative)
		if err != nil {
			return Collection{}, err
		}
		sources[relative] = true

		for _, match := range importPattern.FindAllSubmatchIndex(raw, -1) {
			spec := string(raw[match[2]:match[3]])
			if !strings.HasPrefix(spec, ".") {
				continue
			}
			resolved, err := resolveImport(realRoot, relative, spec)
			if err != nil {
				return Collection{}, fmt.Errorf("CASE_IMPORT_NOT_FOUND: %s imports %s", relative, spec)
			}
			queue = append(queue, resolved)
		}
		for _, match := range requirePattern.FindAllSubmatchIndex(raw, -1) {
			spec := string(raw[match[2]:match[3]])
			if !strings.HasPrefix(spec, ".") {
				continue
			}
			resolved, err := resolveImport(realRoot, relative, spec)
			if err != nil {
				return Collection{}, fmt.Errorf("CASE_IMPORT_NOT_FOUND: %s requires %s", relative, spec)
			}
			queue = append(queue, resolved)
		}
		for _, match := range dynamicImportPattern.FindAllIndex(raw, -1) {
			if startsLiteral(raw, match[1]) {
				continue
			}
			confirmations = append(confirmations, AuthorConfirmation{
				File: relative, Line: lineAt(raw, match[0]),
				Reason: "dynamic import path requires author confirmation",
			})
		}
		for _, match := range dynamicMockPattern.FindAllIndex(raw, -1) {
			if startsLiteral(raw, match[1]) || nextByte(raw, match[1]) == '[' {
				continue
			}
			confirmations = append(confirmations, AuthorConfirmation{
				File: relative, Line: lineAt(raw, match[0]),
				Reason: "dynamic Mock reference requires author confirmation",
			})
		}
		for _, match := range dynamicAssetPattern.FindAllIndex(raw, -1) {
			if startsLiteral(raw, match[1]) {
				continue
			}
			confirmations = append(confirmations, AuthorConfirmation{
				File: relative, Line: lineAt(raw, match[0]),
				Reason: "dynamic data path requires author confirmation",
			})
		}
		for _, match := range mockPattern.FindAllSubmatch(raw, -1) {
			// An empty response means the author computes it at runtime.
			name := string(match[1])
			mockResponses[name] = append(mockResponses[name], string(match[2]))
		}
		for _, match := range assetPattern.FindAllSubmatch(raw, -1) {
			resolved, err := resolvePathLiteral(realRoot, relative, string(match[1]))
			if err == nil {
				queue = append(queue, resolved)
			}
		}

		for _, match := range visualPattern.FindAllSubmatchIndex(raw, -1) {
			args := string(raw[match[2]:match[3]])
			baseline, dynamic := visualBaseline(args)
			if strings.HasPrefix(string(raw[match[0]:match[1]]), "expect.visualComponent") {
				keys := map[string]string{}
				for _, field := range componentKeyPattern.FindAllStringSubmatch(args, -1) {
					keys[field[1]] = field[2]
				}
				dynamic = keys["component"] == "" || keys["state"] == ""
				baseline = path.Join("components", keys["component"], keys["state"])
			}
			if dynamic {
				confirmations = append(confirmations, AuthorConfirmation{
					File: relative, Line: lineAt(raw, match[0]),
					Reason: "dynamic baseline path requires author confirmation",
				})
				continue
			}
			if baseline == "" {
				continue
			}
			resolved, err := ResolveBaselineManifest(realRoot, relative, baseline)
			if err != nil {
				confirmations = append(confirmations, AuthorConfirmation{
					File: relative, Line: lineAt(raw, match[0]), Reason: err.Error(),
				})
				continue
			}
			queue = append(queue, resolved)
			addBaselineVariants(realRoot, resolved, sources)
		}

		for _, match := range expectedSnapshotPattern.FindAllSubmatch(raw, -1) {
			snapName := string(match[1])
			resolved, ok := resolveLayoutSnapshotLiteral(realRoot, relative, snapName)
			if ok {
				queue = append(queue, resolved)
				sources[resolved] = true
			}
		}
		inputs, err := request.sourceInputs(relative, raw)
		if err != nil {
			return Collection{}, err
		}
		inputRefs = append(inputRefs, inputs.Paths...)
		for _, line := range inputs.DynamicLines {
			confirmations = append(confirmations, AuthorConfirmation{
				File: relative, Line: line,
				Reason: "dynamic data path requires author confirmation",
			})
		}
		for _, candidate := range inputs.OtherLiterals {
			if !isPathCandidate(candidate) {
				continue
			}
			resolved, err := resolvePathLiteral(realRoot, relative, candidate)
			if err == nil {
				queue = append(queue, resolved)
			}
		}
	}

	// Both replay and registration use asset(), which resolves from the
	// workspace root, rejects parent segments and never adds an extension.
	workspaceAssets := map[string]bool{}
	for _, name := range inputRefs {
		if slices.Contains(strings.Split(strings.ReplaceAll(name, `\`, "/"), "/"), "..") {
			return Collection{}, invalid("WORKSPACE_PATH_ESCAPES_ROOT", name)
		}
		relative, err := cleanRelativePath(name)
		if err != nil {
			return Collection{}, err
		}
		if hasPathSegment(relative, "__baseline-candidates__") {
			continue
		}
		workspaceAssets[relative] = true
		if sources[relative] {
			continue
		}
		if _, err := readWithinRoot(realRoot, relative); err != nil {
			return Collection{}, err
		}
		sources[relative] = true
	}

	external := []CollectedFile{}
	for name, responses := range mockResponses {
		matches, err := findMockFiles(realRoot, name)
		if err != nil {
			return Collection{}, err
		}
		switch len(matches) {
		case 0:
			confirmations = append(confirmations, AuthorConfirmation{
				File: "mocks", Line: 1,
				Reason: "Mock " + name + " is not backed by a static .mock.json file",
			})
		case 1:
			source := matches[0]
			external = append(external, CollectedFile{
				Path: "mocks/" + path.Base(source), Target: source, Kind: KindMock,
				Source: filepath.Join(realRoot, filepath.FromSlash(source)), MockResponses: responses,
			})
		default:
			confirmations = append(confirmations, AuthorConfirmation{
				File: "mocks", Line: 1,
				Reason: "Mock " + name + " has multiple .mock.json files",
			})
		}
	}

	sourcePaths := make([]string, 0, len(sources))
	for source := range sources {
		if hasPathSegment(source, "__baseline-candidates__") {
			continue
		}
		sourcePaths = append(sourcePaths, source)
	}
	slices.Sort(sourcePaths)
	commonBase := commonDirectory(realRoot, sourcePaths)
	files := make([]CollectedFile, 0, len(sourcePaths)+len(mockResponses)+1)
	entries := []string{}
	for _, source := range sourcePaths {
		relative, err := filepath.Rel(commonBase, filepath.Join(realRoot, filepath.FromSlash(source)))
		if err != nil {
			return Collection{}, err
		}
		packagePath := filepath.ToSlash(relative)
		if _, err := cleanRelativePath(packagePath); err != nil {
			return Collection{}, invalid("CASE_FILE_PATH_INVALID", source)
		}
		item := CollectedFile{
			Path: packagePath, Target: path.Join("cases", request.ID, packagePath),
			Kind: fileKind(source), Source: filepath.Join(realRoot, filepath.FromSlash(source)),
		}
		if workspaceAssets[source] && !entrySet[source] {
			item.Target = source
		}
		files = append(files, item)
		if entrySet[source] {
			entries = append(entries, packagePath)
		}
	}
	if len(mockResponses) > 0 {
		scenes := "mocks/scenes.json"
		if _, err := os.Stat(filepath.Join(realRoot, filepath.FromSlash(scenes))); err == nil && !sources[scenes] {
			external = append(external, CollectedFile{
				Path: scenes, Target: scenes, Kind: KindMock,
				Source: filepath.Join(realRoot, filepath.FromSlash(scenes)),
			})
		}
	}
	usedPaths := map[string]bool{}
	for _, item := range files {
		usedPaths[item.Path] = true
	}
	for _, item := range external {
		for usedPaths[item.Path] {
			item.Path = "shared-" + item.Path
		}
		usedPaths[item.Path] = true
		files = append(files, item)
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].Path == files[j].Path {
			return files[i].Target < files[j].Target
		}
		return files[i].Path < files[j].Path
	})
	collection := Collection{
		ID: request.ID, App: app, Entries: entries,
		Dependencies: cloneDependencies(request.Dependencies),
		Files:        files, AuthorConfirmations: confirmations,
	}
	if err := ValidateManifest(collection.Manifest()); err != nil {
		return Collection{}, err
	}
	return collection, nil
}

func workspaceRelative(root, name string) (string, error) {
	if !filepath.IsAbs(name) {
		clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(name)))
		if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
			return "", invalid("WORKSPACE_PATH_ESCAPES_ROOT", name)
		}
		return clean, nil
	}
	relative, err := filepath.Rel(root, name)
	if err != nil {
		return "", err
	}
	relative = filepath.ToSlash(relative)
	if relative == "." || relative == ".." || strings.HasPrefix(relative, "../") {
		return "", invalid("WORKSPACE_PATH_ESCAPES_ROOT", name)
	}
	return relative, nil
}

func readWithinRoot(root, relative string) ([]byte, error) {
	absolute := filepath.Join(root, filepath.FromSlash(relative))
	realFile, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return nil, err
	}
	check, err := filepath.Rel(root, realFile)
	if err != nil || check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) {
		return nil, invalid("WORKSPACE_PATH_ESCAPES_ROOT", relative)
	}
	return os.ReadFile(realFile)
}

func resolveImport(root, source, spec string) (string, error) {
	target := filepath.Join(root, filepath.Dir(filepath.FromSlash(source)), filepath.FromSlash(spec))
	candidates := []string{target}
	if stem, ok := strings.CutSuffix(target, ".js"); ok {
		candidates = append(candidates, stem+".ts", stem+".tsx")
	}
	candidates = append(candidates,
		target+".ts", target+".tsx", target+".js", target+".mjs", target+".cjs",
		filepath.Join(target, "index.ts"), filepath.Join(target, "index.js"),
	)
	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			continue
		}
		relative, err := filepath.Rel(root, candidate)
		if err != nil {
			return "", err
		}
		return filepath.ToSlash(relative), nil
	}
	return "", os.ErrNotExist
}

func visualBaseline(args string) (string, bool) {
	comma := -1
	quote := byte(0)
	escaped := false
	for index := 0; index < len(args); index++ {
		char := args[index]
		if escaped {
			escaped = false
			continue
		}
		if char == '\\' {
			escaped = true
			continue
		}
		if quote != 0 {
			if char == quote {
				quote = 0
			}
			continue
		}
		if char == '\'' || char == '"' {
			quote = char
			continue
		}
		if char == ',' {
			comma = index
			break
		}
	}
	if comma < 0 {
		return "", false
	}
	rest := strings.TrimSpace(args[comma+1:])
	if rest == "" {
		return "", true
	}
	if rest[0] != '\'' && rest[0] != '"' {
		return "", true
	}
	quote = rest[0]
	end := 1
	for ; end < len(rest); end++ {
		if rest[end] == '\\' {
			end++
			continue
		}
		if rest[end] == quote {
			return rest[1:end], false
		}
	}
	return "", true
}

// ComponentBaselineDir keeps the image and its manifest under the case
// package so approval, catalog installation and snapshotting share one path.
func ComponentBaselineDir(casePath, reference string) string {
	return path.Join(path.Dir(filepath.ToSlash(casePath)), "__baselines__", reference)
}

var ErrBaselineNotFound = errors.New("BASELINE_NOT_FOUND")

// ResolveBaselineManifest returns a workspace-relative formal manifest. The
// collector and the frozen runtime must apply exactly the same name rules.
func ResolveBaselineManifest(root, casePath, reference string) (string, error) {
	clean, err := cleanWorkspaceTarget(reference)
	if err != nil || hasPathSegment(casePath, "__baseline-candidates__") || hasPathSegment(clean, "__baseline-candidates__") || strings.Contains(reference, "\\") {
		return "", errors.New("BASELINE_PATH_INVALID")
	}
	component := strings.HasPrefix(clean, "components/")
	explicit := hasPathSegment(clean, "__baselines__") || strings.HasPrefix(clean, "cases/components/")
	var dirs []string
	if component {
		dirs = append(dirs, ComponentBaselineDir(casePath, clean))
	}
	if explicit || component {
		dirs = append(dirs, clean)
		if !strings.HasPrefix(clean, "cases/") {
			dirs = append(dirs, path.Join("cases", clean))
		}
	}
	if !explicit {
		dirs = append(dirs, path.Join("cases", "__baselines__", clean))
	}
	for _, dir := range dirs {
		manifest := path.Join(dir, "baseline.json")
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(manifest)))
		if err == nil && info.Mode().IsRegular() {
			return manifest, nil
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	if explicit || component {
		return "", ErrBaselineNotFound
	}

	// Resolve a short name only if its complete suffix is unique. Never
	// match one/card to two/card or count a directory without a manifest.
	var match string
	err = filepath.WalkDir(filepath.Join(root, "cases"), func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && entry.Name() == "__baseline-candidates__" {
			return filepath.SkipDir
		}
		if entry.Name() != "baseline.json" || !entry.Type().IsRegular() {
			return nil
		}
		relative, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if !hasPathSegment(relative, "__baselines__") || !strings.HasSuffix(path.Dir(relative), "/"+clean) {
			return nil
		}
		if match != "" {
			return errors.New("BASELINE_AMBIGUOUS")
		}
		match = relative
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if match == "" {
		return "", ErrBaselineNotFound
	}
	return match, nil
}

// BaselineVariantPath keeps a manifest's image inside its formal directory.
func BaselineVariantPath(dir, file string) (string, error) {
	file = path.Clean(file)
	if !fs.ValidPath(file) || file == "." || strings.Contains(file, "\\") || hasPathSegment(file, "__baseline-candidates__") {
		return "", errors.New("BASELINE_VARIANT_FILE_INVALID:" + file)
	}
	return path.Join(dir, file), nil
}

func addBaselineVariants(realRoot, manifestPath string, sources map[string]bool) {
	manifestDir := path.Dir(manifestPath)
	body, err := readWithinRoot(realRoot, manifestPath)
	if err != nil {
		return
	}
	var bm struct {
		Variants map[string]string `json:"variants"`
	}
	if json.Unmarshal(body, &bm) != nil {
		return
	}
	for _, variantFile := range bm.Variants {
		cleanVariant, err := BaselineVariantPath(manifestDir, variantFile)
		if err != nil {
			continue
		}
		if b, readErr := readWithinRoot(realRoot, cleanVariant); readErr == nil && len(b) > 0 {
			sources[cleanVariant] = true
		}
	}
}

func hasPathSegment(value, segment string) bool {
	clean := "/" + strings.Trim(filepath.ToSlash(filepath.Clean(filepath.FromSlash(value))), "/") + "/"
	return strings.Contains(clean, "/"+segment+"/")
}

func resolveLayoutSnapshotLiteral(root, source, name string) (string, bool) {
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(name)))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") || !strings.HasSuffix(clean, ".json") || hasPathSegment(clean, "__baseline-candidates__") {
		return "", false
	}
	candidates := []string{}
	if strings.HasPrefix(clean, ".") || strings.Contains(clean, "__layouts__/") {
		candidates = append(candidates, filepath.Join(filepath.FromSlash(filepath.Dir(source)), filepath.FromSlash(clean)))
	}
	candidates = append(candidates, clean, filepath.Join("cases", clean))
	seen := map[string]bool{}
	for _, cand := range candidates {
		candClean := filepath.ToSlash(filepath.Clean(cand))
		if seen[candClean] || strings.HasPrefix(candClean, "..") {
			continue
		}
		seen[candClean] = true
		if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(candClean))); err == nil && !info.IsDir() {
			return candClean, true
		}
	}
	return "", false
}

// Runs already have the AST facts from bundling. Publication supplies the
// same parser for source files without loading the author's modules.
func (request CollectRequest) sourceInputs(file string, raw []byte) (contracts.ReplayInputs, error) {
	if inputs, ok := request.ReplayInputs[file]; ok {
		return inputs, nil
	}
	if request.InspectReplay != nil && bytes.Contains(raw, []byte("replay")) {
		kind := fileKind(file)
		if kind == KindCase || kind == KindHelper {
			return request.InspectReplay(file, raw)
		}
	}
	// Keep quoted matches on one line so a comment cannot hide a later asset.
	var inputs contracts.ReplayInputs
	for _, match := range quotedPattern.FindAllSubmatch(raw, -1) {
		value := string(match[1])
		if value == "" {
			value = string(match[2])
		}
		if strings.HasPrefix(value, ".") || strings.Contains(value, "/") {
			inputs.OtherLiterals = append(inputs.OtherLiterals, value)
		}
	}
	return inputs, nil
}

func isPathCandidate(value string) bool {
	if hasPathSegment(value, "__baseline-candidates__") {
		return false
	}
	return strings.HasPrefix(value, ".") || strings.Contains(value, "__baselines__/") || conventionalAssetPath(value)
}

func conventionalAssetPath(value string) bool {
	if filepath.IsAbs(value) || strings.Contains(value, "://") {
		return false
	}
	parts := strings.Split(value, "/")
	for _, part := range parts[:len(parts)-1] {
		if part == "data" || part == "fixtures" || part == "inputs" || part == "assets" || part == "__layouts__" || strings.HasSuffix(part, "-assets") {
			return true
		}
	}
	return false
}

func resolvePathLiteral(root, source, candidate string) (string, error) {
	var target string
	if strings.HasPrefix(candidate, ".") {
		target = filepath.Join(root, filepath.Dir(filepath.FromSlash(source)), filepath.FromSlash(candidate))
	} else {
		target = filepath.Join(root, filepath.FromSlash(candidate))
	}
	candidates := []string{target, target + ".json"}
	for _, item := range candidates {
		info, err := os.Stat(item)
		if err != nil || info.IsDir() {
			continue
		}
		relative, err := filepath.Rel(root, item)
		if err != nil {
			return "", err
		}
		return filepath.ToSlash(relative), nil
	}
	return "", os.ErrNotExist
}

func findMockFiles(root, name string) ([]string, error) {
	matches := []string{}
	mockRoot := filepath.Join(root, "mocks")
	err := filepath.WalkDir(mockRoot, func(file string, entry fs.DirEntry, walkErr error) error {
		if errors.Is(walkErr, os.ErrNotExist) {
			return fs.SkipAll
		}
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".mock.json") {
			return nil
		}
		if strings.TrimSuffix(entry.Name(), ".mock.json") != name {
			return nil
		}
		relative, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		matches = append(matches, filepath.ToSlash(relative))
		return nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	sort.Strings(matches)
	return matches, nil
}

func fileKind(source string) string {
	switch {
	case strings.HasSuffix(source, ".vilox.ts"):
		return KindCase
	case hasPathSegment(source, "__baseline-candidates__"):
		return KindData
	case strings.Contains(source, "__baselines__/"):
		return KindBaseline
	case strings.HasSuffix(source, ".ts"), strings.HasSuffix(source, ".tsx"),
		strings.HasSuffix(source, ".js"), strings.HasSuffix(source, ".mjs"),
		strings.HasSuffix(source, ".cjs"):
		return KindHelper
	default:
		return KindData
	}
}

func commonDirectory(root string, values []string) string {
	if len(values) == 0 {
		return root
	}
	common := filepath.Dir(filepath.Join(root, filepath.FromSlash(values[0])))
	for _, value := range values[1:] {
		candidate := filepath.Dir(filepath.Join(root, filepath.FromSlash(value)))
		for {
			relative, err := filepath.Rel(common, candidate)
			if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				break
			}
			next := filepath.Dir(common)
			if next == common {
				break
			}
			common = next
		}
	}
	return common
}

func lineAt(raw []byte, offset int) int {
	if offset < 0 {
		return 0
	}
	if offset > len(raw) {
		offset = len(raw)
	}
	return 1 + strings.Count(string(raw[:offset]), "\n")
}

func startsLiteral(raw []byte, offset int) bool {
	value := nextByte(raw, offset)
	return value == '\'' || value == '"'
}

func nextByte(raw []byte, offset int) byte {
	for offset < len(raw) {
		switch raw[offset] {
		case ' ', '\t', '\r', '\n':
			offset++
		default:
			return raw[offset]
		}
	}
	return 0
}
