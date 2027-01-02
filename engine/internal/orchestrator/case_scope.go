package orchestrator

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/vilox-io/vilox-device/errs"
	"github.com/vilox-io/vilox-device/executiontrace"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/recording"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/store"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

type CaseSummary struct {
	Diagnostic     *CaseParseError             `json:"diagnostic,omitempty"`
	VisualChecks   []contracts.CaseVisualCheck `json:"visualChecks,omitempty"`
	declaredApp    bool
	qualifications map[string]caseMarks
	WorkspaceID    string   `json:"workspaceId"`
	TestID         string   `json:"testId,omitempty"`
	RuntimeKinds   []string `json:"runtimeKinds,omitempty"`
	AppID          string   `json:"appId,omitempty"`
	AppName        string   `json:"appName,omitempty"`
	Path           string   `json:"path"`
	Title          string   `json:"title"`
	Platforms      []string `json:"platforms"`
	Verified       bool     `json:"verified"`
	LastRunID      string   `json:"lastRunId,omitempty"`
	PackageID      string   `json:"packageId,omitempty"`
	Publishable    bool     `json:"publishable,omitempty"`
}

type CaseView struct {
	DraftOrigin *contracts.CaseDraftOrigin `json:"draftOrigin,omitempty"`
	Path        string                     `json:"path"`
	Source      string                     `json:"source"`
	Version     string                     `json:"version"`
	Steps       []recording.Step           `json:"steps,omitempty"`
	Editable    bool                       `json:"editable"`
	outline     CaseOutline
}

type CaseCheck struct {
	OK         bool                        `json:"ok"`
	Errors     []CaseParseError            `json:"errors"`
	UsesVision *bool                       `json:"usesVision,omitempty"`
	Scopes     []contracts.CaseDeviceScope `json:"scopes,omitempty"`
}

type caseMarks struct {
	verified  bool
	lastRunID string
}

func (o *Orchestrator) caseRoot(ctx context.Context, workspace string) (contracts.Workspace, *os.Root, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return contracts.Workspace{}, nil, err
	}
	finish := executiontrace.Stage(ctx, "case.openRoot")
	root, err := os.OpenRoot(w.Root)
	finish()
	if err != nil {
		return contracts.Workspace{}, nil, err
	}
	// Opening a user-managed directory can block in the OS permission
	// prompt. A cancelled request must not write after the prompt clears.
	if err := ctx.Err(); err != nil {
		root.Close()
		return contracts.Workspace{}, nil, err
	}
	return w, root, nil
}

func NormalizeCasePath(root, given string) (string, error) {
	name := strings.TrimSpace(given)
	if name == "" {
		return "", errors.New("CASE_PATH_REQUIRED")
	}
	if filepath.IsAbs(name) {
		relative, err := filepath.Rel(root, name)
		if err != nil {
			return "", errors.New("CASE_PATH_INVALID")
		}
		name = relative
	}
	name = filepath.ToSlash(filepath.Clean(name))
	if !fs.ValidPath(name) || name == "." || strings.Contains(name, "\\") {
		return "", errors.New("CASE_PATH_INVALID")
	}
	if !strings.HasSuffix(name, ".vilox.ts") {
		return "", errors.New("CASE_PATH_INVALID")
	}
	return name, nil
}

var (
	caseTitlePattern     = regexp.MustCompile(`(?s)\btest\s*\(\s*(?:"((?:[^"\\]|\\.)*)"|'((?:[^'\\]|\\.)*)')`)
	casePlatformsPattern = regexp.MustCompile(`(?s)\bplatforms\s*:\s*\[([^\]]*)\]`)
	caseStringPattern    = regexp.MustCompile(`(?:"((?:[^"\\]|\\.)*)"|'((?:[^'\\]|\\.)*)')`)
)

func unquoteCaseString(value string) string {
	if strings.HasPrefix(value, `"`) {
		if decoded, err := strconv.Unquote(value); err == nil {
			return decoded
		}
	}
	return value
}

func caseMetadata(source string) (string, []string) {
	title := ""
	if match := caseTitlePattern.FindStringSubmatch(source); len(match) == 3 {
		value := match[1]
		if value == "" {
			value = match[2]
		}
		title = unquoteCaseString(value)
	}
	platforms := []string{}
	if match := casePlatformsPattern.FindStringSubmatch(source); len(match) == 2 {
		for _, item := range caseStringPattern.FindAllStringSubmatch(match[1], -1) {
			value := item[1]
			if value == "" {
				value = item[2]
			}
			if value != "" {
				platforms = append(platforms, unquoteCaseString(value))
			}
		}
	}
	return title, platforms
}

func (o *Orchestrator) qualificationMarks(ctx context.Context, workspace string, caseHashes map[string]string) (map[string]map[string]caseMarks, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return nil, err
	}
	runs, err := rundir.List(w.Root)
	if err != nil {
		return nil, err
	}
	marks := map[string]map[string]caseMarks{}
	for _, summary := range runs {
		if summary.Kind != "qualify" {
			continue
		}
		run, err := rundir.Open(w.Root, summary.RunID)
		if err != nil {
			return nil, err
		}
		plan := run.Plan()
		if plan.Repeat != qualificationRepeat || len(plan.Cells) > 0 {
			continue
		}
		inputs, err := rundir.ReadInputsManifest(run.Dir())
		if err != nil {
			return nil, err
		}
		inputHashes := map[string]string{}
		for _, item := range inputs.Files {
			if item.Kind == casepkg.KindCase && item.SHA256 != "" {
				inputHashes[item.Path] = item.SHA256
			}
		}
		// Summaries are newest first. Only the first matching source for
		// each application supplies a mark, even when verification fails.
		checked, complete := false, false
		for _, item := range plan.Cases {
			current, exists := caseHashes[item.Path]
			if !exists || current != inputHashes[item.Path] {
				continue
			}
			if _, exists := marks[item.Path][item.AppID]; exists {
				continue
			}
			if !checked {
				complete = qualificationRunComplete(run, summary)
				checked = true
			}
			if marks[item.Path] == nil {
				marks[item.Path] = make(map[string]caseMarks)
			}
			marks[item.Path][item.AppID] = caseMarks{verified: complete, lastRunID: summary.RunID}
		}
	}
	return marks, nil
}

func (item *CaseSummary) applyQualification() {
	mark := item.qualifications[item.AppID]
	item.Verified, item.LastRunID = mark.verified, mark.lastRunID
}

func applicationName(apps []contracts.Application, id, fallback string) string {
	for _, app := range apps {
		if app.ID == id {
			return app.Name
		}
	}
	return fallback
}

type CaseQuery struct {
	AppID   string `json:"appId"`
	Path    string `json:"path"`
	Search  string `json:"search"`
	Collect bool   `json:"collect"`
	Offset  int    `json:"offset"`
	Limit   int    `json:"limit"`
}

// Pagination belongs after merging the authorized workspaces. Stable sorting
// preserves the Worker's registration order for tests from the same file.
func (o *Orchestrator) FindCases(ctx context.Context, workspaces []string, query CaseQuery) ([]CaseSummary, error) {
	if query.Offset < 0 || query.Limit < 0 {
		return nil, errors.New("INVALID_CASE_PAGE")
	}
	if query.Path != "" && (!fs.ValidPath(query.Path) || strings.Contains(query.Path, `\`) || !strings.HasSuffix(query.Path, ".vilox.ts")) {
		return nil, errors.New("CASE_PATH_INVALID")
	}
	needle := strings.ToLower(strings.TrimSpace(query.Search))
	rows := []CaseSummary{}
	for _, workspace := range workspaces {
		items, err := o.discoverCases(ctx, workspace, query)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if needle == "" || item.matches(needle) {
				rows = append(rows, item)
			}
		}
	}
	if len(workspaces) > 1 {
		sort.SliceStable(rows, func(i, j int) bool {
			a, b := rows[i], rows[j]
			return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.AppName, b.AppName), cmp.Compare(a.WorkspaceID, b.WorkspaceID)) < 0
		})
	}
	rows = rows[min(query.Offset, len(rows)):]
	if query.Limit > 0 && len(rows) > query.Limit {
		rows = rows[:query.Limit]
	}
	return rows, nil
}

func (item CaseSummary) matches(needle string) bool {
	contains := func(text string) bool { return strings.Contains(strings.ToLower(text), needle) }
	if contains(item.Title) || contains(item.Path) || contains(item.TestID) {
		return true
	}
	for _, check := range item.VisualChecks {
		if contains(check.ObligationID) || contains(check.Reference) {
			return true
		}
	}
	return false
}

// Read-only browsing never evaluates a project's TypeScript.
func (o *Orchestrator) discoverCases(ctx context.Context, workspace string, query CaseQuery) ([]CaseSummary, error) {
	files, err := o.listCaseFiles(ctx, workspace, query.Path)
	if err != nil {
		return nil, err
	}
	appID, collect := query.AppID, query.Collect
	selected := files[:0]
	for _, file := range files {
		if appID == "" || file.AppID == appID || (collect && file.PackageID == "") {
			selected = append(selected, file)
		}
	}
	if !collect || len(selected) == 0 {
		return selected, nil
	}
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return nil, err
	}
	_, selectedApp := contracts.ApplicationTargets(w.Applications, w.AppID, w.Apps, appID)
	paths := make([]string, len(selected))
	for i, file := range selected {
		paths[i] = file.Path
	}
	// Diagnose syntax before bundling. Loading a group of broken files
	// could otherwise execute unrelated top-level code twice.
	valid, issues, err := o.checkEntries(ctx, w.Root, paths)
	if err != nil {
		return nil, err
	}
	var definition workersup.Definition
	if len(valid) > 0 {
		definition, err = o.Collect(ctx, workspace, valid, nil, "")
		if err != nil {
			return nil, err
		}
		defer o.Workers.ReleaseDefinition(definition)
	}
	rows := make([]CaseSummary, 0, len(definition.Manifest))
	tests := indexManifest(w.Root, definition.Manifest)
	for _, file := range selected {
		issue, broken := issues[file.Path]
		if !broken && len(tests[file.Path]) == 0 {
			issue = CaseParseError{Line: 1, Message: "此文件未注册测试，请检查 test 定义和注册条件"}
			broken = true
		}
		if broken {
			if appID == "" || file.AppID == appID {
				file.Diagnostic = &issue
				rows = append(rows, file)
			}
			continue
		}
		var inventory *caseVisualInventory
		for _, test := range tests[file.Path] {
			row := file
			id := test.Options.AppID
			if id == "" && !row.declaredApp && selectedApp {
				id = appID
			}
			if id != "" {
				if row.declaredApp && row.AppID != id {
					return nil, errors.New("CASE_APPLICATION_CONFLICT")
				}
				row.AppID = id
				row.AppName = applicationName(w.Applications, id, w.Name)
			}
			if appID != "" && row.AppID != appID {
				continue
			}
			row.applyQualification()
			row.Title, row.TestID = test.Title, test.TestID
			if len(test.VisualChecks) > 0 {
				if inventory == nil {
					inventory = inspectCaseImages(w.Root, file.Path)
				}
				row.VisualChecks = inventory.describe(test)
			}
			row.Platforms = append([]string{}, test.Options.Platforms...)
			row.RuntimeKinds = test.Options.RuntimeKinds
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func (o *Orchestrator) ListCases(ctx context.Context, workspace string) ([]CaseSummary, error) {
	return o.listCaseFiles(ctx, workspace, "")
}

func (o *Orchestrator) listCaseFiles(ctx context.Context, workspace, onlyPath string) ([]CaseSummary, error) {
	w, root, err := o.caseRoot(ctx, workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	workspaceRoot := w.Root
	items := []CaseSummary{}
	caseHashes := map[string]string{}
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrNotExist) && name == "." {
				return fs.SkipAll
			}
			return walkErr
		}
		if entry.IsDir() {
			switch entry.Name() {
			case "node_modules", "runs", ".vilox":
				return fs.SkipDir
			}
			if onlyPath != "" && name != "." && !strings.HasPrefix(onlyPath, name+"/") {
				return fs.SkipDir
			}
			if strings.HasPrefix(entry.Name(), ".") && name != "." {
				return fs.SkipDir
			}
			return nil
		}
		relative := filepath.ToSlash(name)
		if onlyPath != "" && relative != onlyPath || !strings.HasSuffix(relative, ".vilox.ts") {
			return nil
		}
		body, err := root.ReadFile(filepath.FromSlash(relative))
		if err != nil {
			return err
		}
		title, platforms := caseMetadata(string(body))
		item := CaseSummary{WorkspaceID: workspace, Path: relative, Title: title, Platforms: platforms, AppID: w.AppID, AppName: w.Name}
		caseHashes[relative] = rundir.HashBytes(body)
		manifest, found, manifestErr := caseManifestForEntry(workspaceRoot, relative)
		if manifestErr == nil && found {
			item.declaredApp = true
			item.AppID = manifest.App.ID
			item.AppName = manifest.App.Name
			if item.AppName == "" {
				item.AppName = manifest.App.ID
			}
			if strings.HasPrefix(relative, "cases/"+manifest.ID+"/") {
				item.PackageID = manifest.ID
				item.Publishable = true
			}
		}
		items = append(items, item)
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if len(items) == 0 {
		return items, nil
	}
	marks, err := o.qualificationMarks(ctx, workspace, caseHashes)
	if err != nil {
		return nil, err
	}
	for index := range items {
		items[index].qualifications = marks[items[index].Path]
		items[index].applyQualification()
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Path < items[j].Path })
	return items, nil
}

// The same workspace/path/content identity binds editor writes and draft
// attribution. Keep the stored case_draft keys valid across upgrades.
func caseFileVersion(workspace, path string, body []byte) string {
	return rundir.HashBytes([]byte(workspace + "\x00" + path + "\x00" + rundir.HashBytes(body)))
}

// Compare while holding the same case file lock as the following write or removal.
func checkCaseVersion(root *os.Root, workspace, path, expected string) error {
	current, err := root.ReadFile(filepath.FromSlash(path))
	if errors.Is(err, fs.ErrNotExist) || err == nil && caseFileVersion(workspace, path, current) != expected {
		return errors.New("CASE_VERSION_CONFLICT")
	}
	return err
}

func (o *Orchestrator) ReadCase(ctx context.Context, workspace, original string) (CaseView, error) {
	return o.readCase(ctx, workspace, original, false)
}

func (o *Orchestrator) readCase(ctx context.Context, workspace, original string, diagnose bool) (CaseView, error) {
	w, root, err := o.caseRoot(ctx, workspace)
	if err != nil {
		return CaseView{}, err
	}
	defer root.Close()
	name, err := NormalizeCasePath(w.Root, original)
	if err != nil {
		return CaseView{}, err
	}
	body, err := root.ReadFile(filepath.FromSlash(name))
	if err != nil {
		return CaseView{}, err
	}
	return o.describeCase(ctx, workspace, w.Root, name, string(body), diagnose)
}

func (o *Orchestrator) describeCase(ctx context.Context, workspace, root, name, source string, diagnose bool) (CaseView, error) {
	outline, err := o.outlineCase(ctx, filepath.Join(root, filepath.FromSlash(name)), source, diagnose)
	if err != nil {
		return CaseView{}, err
	}
	view := CaseView{
		Path: name, Source: source, Editable: outline.Editable, outline: outline,
		Version: caseFileVersion(workspace, name, []byte(source)),
	}
	var origin contracts.CaseDraftOrigin
	if _, err := o.Store.GetInWorkspace(ctx, "case_draft", view.Version, workspace, &origin); err == nil {
		view.DraftOrigin = &origin
	} else if !errors.Is(err, store.ErrNotFound) {
		return CaseView{}, err
	}
	if outline.Editable {
		view.Steps = outline.Steps
	}
	return view, nil
}

func (o *Orchestrator) CheckCase(ctx context.Context, workspace, original, project string) (CaseCheck, error) {
	view, err := o.readCase(ctx, workspace, original, true)
	if err != nil {
		return CaseCheck{}, err
	}
	if len(view.outline.Errors) > 0 {
		return CaseCheck{OK: false, Errors: view.outline.Errors}, nil
	}
	definition, err := o.Collect(ctx, workspace, []string{view.Path}, nil, project)
	defer o.Workers.ReleaseDefinition(definition)
	if err != nil {
		return CaseCheck{OK: false, Errors: []CaseParseError{collectCaseError(err)}}, nil
	}
	check := CaseCheck{OK: true, Errors: []CaseParseError{}, UsesVision: view.outline.UsesVision}
	for _, test := range definition.Manifest {
		if len(test.VisualChecks) > 0 {
			enabled := true
			check.UsesVision = &enabled
		}
		scope := contracts.CaseDeviceScope{Platforms: test.Options.Platforms, RuntimeKinds: test.Options.RuntimeKinds}
		if !slices.ContainsFunc(check.Scopes, func(old contracts.CaseDeviceScope) bool {
			return slices.Equal(old.Platforms, scope.Platforms) && slices.Equal(old.RuntimeKinds, scope.RuntimeKinds)
		}) {
			check.Scopes = append(check.Scopes, scope)
		}
	}
	return check, nil
}

var collectLinePattern = regexp.MustCompile(`:(\d+):(\d+):`)

func collectCaseError(err error) CaseParseError {
	message := err.Error()
	var author *workersup.AuthorError
	if errors.As(err, &author) {
		if author.Message != "" {
			message = author.Code + ": " + author.Message
		}
	}
	line := 1
	if match := collectLinePattern.FindStringSubmatch(message); len(match) == 3 {
		if parsed, parseErr := strconv.Atoi(match[1]); parseErr == nil && parsed > 0 {
			line = parsed
		}
	}
	return CaseParseError{Line: line, Message: message}
}

func (o *Orchestrator) DeleteCase(ctx context.Context, workspace, original, expectedVersion string) error {
	w, root, err := o.caseRoot(ctx, workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	name, err := NormalizeCasePath(w.Root, original)
	if err != nil {
		return err
	}
	lock, err := casepkg.LockFiles(w.Root)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := root.Stat(filepath.FromSlash(name))
	if err != nil {
		return err
	}
	if info.IsDir() {
		return errors.New("CASE_PATH_IS_DIRECTORY")
	}
	if expectedVersion != "" {
		if err := checkCaseVersion(root, workspace, name, expectedVersion); err != nil {
			return err
		}
	}
	return root.Remove(filepath.FromSlash(name))
}

type CaseWrite struct {
	Source          *string
	Steps           []recording.Step
	CreateOnly      bool
	ExpectedVersion string
	Origin          *contracts.CaseDraftOrigin
	Recording       bool
	FromStep        int
}

func (o *Orchestrator) SaveCase(ctx context.Context, workspace, original string, edit CaseWrite) (CaseView, error) {
	if edit.CreateOnly && edit.ExpectedVersion != "" {
		return CaseView{}, errors.New("CASE_WRITE_CONDITIONS_EXCLUSIVE")
	}
	if !edit.CreateOnly && edit.ExpectedVersion == "" {
		return CaseView{}, errors.New("CASE_VERSION_REQUIRED")
	}
	w, root, err := o.caseRoot(ctx, workspace)
	if err != nil {
		return CaseView{}, err
	}
	defer root.Close()
	name, err := NormalizeCasePath(w.Root, original)
	if err != nil {
		return CaseView{}, err
	}
	var source string
	var previous []recording.Step
	switch {
	case edit.Source != nil && edit.Steps != nil:
		return CaseView{}, errors.New("CASE_SOURCE_AND_STEPS_EXCLUSIVE")
	case edit.Source != nil:
		source = *edit.Source
	case edit.Steps == nil:
		return CaseView{}, errors.New("CASE_SOURCE_OR_STEPS_REQUIRED")
	case edit.CreateOnly:
		source, err = recording.Source(strings.TrimSuffix(path.Base(name), ".vilox.ts"), edit.Steps)
	default:
		current, readErr := o.readLinearCase(ctx, workspace, name, edit.ExpectedVersion, edit.Recording)
		if readErr != nil {
			return CaseView{}, readErr
		}
		if edit.Recording {
			source, err = current.insertSteps(edit.FromStep, edit.Steps)
		} else {
			previous = current.Steps
			source, err = replaceCaseBody(current.Source, current.outline, edit.Steps)
		}
	}
	if err != nil {
		return CaseView{}, err
	}
	// Describe the proposed bytes before publication. A second disk read after
	// committing could otherwise acknowledge another client's newer edit.
	diagnose := edit.Recording || edit.Steps != nil
	view, err := o.describeCase(ctx, workspace, w.Root, name, source, diagnose)
	if err != nil {
		return CaseView{}, err
	}
	if diagnose {
		if err := o.checkProposedSteps(ctx, w.Root, view, previous); err != nil {
			return CaseView{}, err
		}
	}
	if err := commitCase(ctx, root, workspace, view, edit.ExpectedVersion); err != nil {
		return CaseView{}, err
	}
	if edit.Origin != nil {
		// The exclusive link committed the file. Finish attributing this exact
		// version even when the client closes the preview immediately afterwards.
		if err := o.Store.Put(context.WithoutCancel(ctx), "case_draft", view.Version, workspace, edit.Origin); err != nil {
			return view, &errs.CaseCreatedError{Cause: fmt.Errorf("CASE_SAVED_ORIGIN_WRITE_FAILED: %w", err)}
		}
		view.DraftOrigin = edit.Origin
	}
	return view, nil
}

func commitCase(ctx context.Context, root *os.Root, workspace string, view CaseView, expected string) error {
	defer executiontrace.Stage(ctx, "case.save.write")()
	lock, err := casepkg.LockFiles(root.Name())
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	name := filepath.FromSlash(view.Path)
	mode := fs.FileMode(0644)
	if expected == "" {
		if err := root.MkdirAll(filepath.Dir(name), 0755); err != nil {
			return err
		}
	} else {
		info, err := root.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			return errors.New("CASE_VERSION_CONFLICT")
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("CASE_FILE_TARGET_NOT_FILE")
		}
		mode = info.Mode().Perm()
	}
	temp := filepath.Join(filepath.Dir(name), store.ID(".draft"))
	f, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	_, writeErr := f.WriteString(view.Source)
	if err := errors.Join(writeErr, f.Close(), ctx.Err()); err != nil {
		return err
	}
	if expected == "" {
		err := root.Link(temp, name)
		if errors.Is(err, fs.ErrExist) {
			return errors.New("CASE_ALREADY_EXISTS")
		}
		return err
	}
	if err := checkCaseVersion(root, workspace, view.Path, expected); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return root.Rename(temp, name)
}

func (view CaseView) checkDiagnostics() error {
	if len(view.outline.Errors) != 0 {
		first := view.outline.Errors[0]
		return fmt.Errorf("CASE_DIAGNOSTICS: %s:%d: %s", view.Path, first.Line, first.Message)
	}
	return nil
}

func (o *Orchestrator) readLinearCase(ctx context.Context, workspace, name, version string, recording bool) (CaseView, error) {
	view, err := o.readCase(ctx, workspace, name, recording)
	if errors.Is(err, fs.ErrNotExist) || err == nil && view.Version != version {
		return CaseView{}, errors.New("CASE_VERSION_CONFLICT")
	}
	if err != nil {
		return CaseView{}, err
	}
	if !view.Editable {
		return CaseView{}, errors.New("CASE_NOT_LINEAR")
	}
	return view, nil
}

func (view CaseView) recordingStatement(fromStep int) (caseStatement, error) {
	outline := view.outline
	if err := view.checkDiagnostics(); err != nil {
		return caseStatement{}, err
	}
	if outline.Bindings.UI == "" && outline.Bindings.App == "" {
		return caseStatement{}, errors.New("RECORDING_CONTEXT_REQUIRED")
	}
	if fromStep < -1 || fromStep >= len(view.Steps) {
		return caseStatement{}, errors.New("RECORDING_FROM_STEP_INVALID")
	}
	if fromStep == -1 {
		fromStep = len(view.Steps) - 1
	}
	if len(outline.Statements) != len(view.Steps) || outline.BodyStart < 0 || outline.BodyEnd > len(view.Source) {
		return caseStatement{}, errors.New("CASE_BODY_UNAVAILABLE")
	}
	statement := caseStatement{Start: outline.BodyStart, End: outline.BodyStart}
	if fromStep >= 0 {
		statement = outline.Statements[fromStep]
	}
	if statement.Start < outline.BodyStart || statement.Start > statement.End || statement.End > outline.BodyEnd {
		return caseStatement{}, errors.New("CASE_BODY_UNAVAILABLE")
	}
	return statement, nil
}

func caseNewline(source string) string {
	if strings.Contains(source, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

// PrepareRecording uses the same statement boundary for replay and insertion.
// Only the suffix of the callback is omitted from the temporary replay.
func (o *Orchestrator) PrepareRecording(ctx context.Context, workspace string, target *recording.Target) (string, error) {
	view, err := o.readLinearCase(ctx, workspace, target.Path, target.Version, true)
	if err != nil {
		return "", err
	}
	statement, err := view.recordingStatement(target.FromStep)
	if err != nil {
		return "", err
	}
	target.Source = view.Source
	if target.FromStep == -1 {
		return "", nil
	}
	if target.FromStep == len(view.Steps)-1 {
		return view.Source, nil
	}
	return view.Source[:statement.End] + caseNewline(view.Source) + view.Source[view.outline.BodyEnd:], nil
}

func (view CaseView) insertSteps(fromStep int, steps []recording.Step) (string, error) {
	statement, err := view.recordingStatement(fromStep)
	if err != nil {
		return "", err
	}
	line := strings.LastIndexByte(view.Source[:statement.Start], '\n') + 1
	indent := view.Source[line:statement.Start]
	if strings.TrimSpace(indent) != "" {
		indent = view.outline.Indent
	}
	body, err := view.outline.Bindings.RenderBody(steps, indent)
	if err != nil {
		return "", err
	}
	nl := caseNewline(view.Source)
	addition := nl + strings.ReplaceAll(body, "\n", nl)
	tail := view.Source[statement.End:]
	if !strings.HasPrefix(strings.TrimLeft(tail, " \t"), nl) {
		addition += nl
	}
	return view.Source[:statement.End] + addition + tail, nil
}

func recordingPrefixCase(w contracts.Workspace, name, appID string, definition workersup.Definition) (rundir.Case, error) {
	if len(definition.Manifest) != 1 {
		return rundir.Case{}, errors.New("RECORDING_PREFIX_TEST_REQUIRED")
	}
	// CollectSource registers a draft. Match the original package and file
	// only for selection, keeping the Worker's execution snapshot intact.
	test := definition.Manifest[0]
	test.File = name
	definition.Manifest = []workersup.ManifestTest{test}
	request := RunRequest{AppID: appID}
	selection := runCaseSelection{Path: name, Test: test.TestID}
	cases, err := request.selectedCases(w.Root, w.Name, definition, []runCaseSelection{selection}, nil)
	if err != nil {
		return rundir.Case{}, err
	}
	return cases[0], nil
}

// ExecuteRecordingPrefix replays the selected step and everything before it
// through the normal TypeScript executor. The temporary run lives below
// .vilox so a recording gesture never becomes a visible run.
func (o *Orchestrator) ExecuteRecordingPrefix(ctx context.Context, session recording.Session, prefix string) (resultErr error) {
	workspace, deviceID, name := session.WorkspaceID, session.DeviceID, session.Path
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return err
	}
	definition, err := o.collectTypeScript(ctx, w, nil, &prefix, nil, "")
	if err != nil {
		return err
	}
	defer o.Workers.ReleaseDefinition(definition)
	item, err := recordingPrefixCase(w, name, session.AppID, definition)
	if err != nil {
		return err
	}
	device, err := o.Authority.LiveDevice(ctx, deviceID)
	if err != nil {
		return err
	}
	item.CaseID = name
	request := RunRequest{AppID: session.AppID, DeviceIDs: []string{deviceID}}
	matrix, err := o.planMatrix(w, request, definition, []rundir.Case{item}, []contracts.Device{device}, false)
	if err != nil {
		return err
	}
	planned := matrix.batches[deviceID][0]
	if !planned.applicable {
		return errors.New("PLATFORM_NOT_APPLICABLE")
	}
	if planned.targetErr != nil {
		return planned.targetErr
	}
	if planned.provider == nil {
		return errors.New("PROVIDER_UNAVAILABLE")
	}
	if err := matrix.planCapture(ctx, netplane.ScenePreview{}, nil); err != nil {
		return err
	}
	if planned.capture.err != nil {
		return planned.capture.err
	}
	if reason := checkCapabilities(matrix.providers.snapshots, planned.test, device.Platform, nil); reason != "" {
		return errors.New(reason)
	}
	bindings, err := o.resolveRunBindings(ctx, w, []string{name}, contracts.RunApp{Platform: device.Platform}, matrix)
	if err != nil {
		return err
	}
	cacheRoot := filepath.Join(w.Root, ".vilox")
	if err := os.MkdirAll(cacheRoot, 0755); err != nil {
		return err
	}
	tempRoot, err := os.MkdirTemp(cacheRoot, "recording-prefix-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tempRoot)
	run, err := rundir.Create(tempRoot, rundir.Plan{
		Kind:    "recording",
		Cases:   []rundir.Case{item},
		Devices: []string{deviceID},
	})
	if err != nil {
		return err
	}
	defer run.Finish("")
	if err := rundir.WriteBindings(run, bindings); err != nil {
		return err
	}
	release, err := o.Authority.AcquireDevice(deviceID, "recording-prefix")
	if err != nil {
		return err
	}
	defer release()
	defer o.clearRunObservation(deviceID)
	live, err := o.Authority.LiveDevice(ctx, deviceID)
	if err != nil {
		return err
	}
	if live.Platform != device.Platform || live.Kind != device.Kind {
		return errors.New("DEVICE_TARGET_CHANGED")
	}
	if err := run.Begin(); err != nil {
		return err
	}
	batch := newBatchCapture(o, deviceID, workspace, run.ID())
	defer func() {
		if err := batch.close(context.WithoutCancel(ctx)); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("RECORDING_CAPTURE_CLEANUP_FAILED: %w", err))
		}
	}()
	cell := run.Cell(item.CaseID, deviceID)
	if err := o.ExecuteCell(ctx, CellJob{
		Run: run, Cell: cell, Definition: definition, Test: planned.test, Capture: planned.capture, EnsureCapture: batch.ensure,
		Target: planned.target, CasePath: item.Path, WorkspaceID: workspace, Device: live, Provider: planned.provider,
	}); err != nil {
		return err
	}
	result := lastCellResult(run, item.CaseID, deviceID)
	if result.Status != rundir.StatusPassed {
		if result.Reason != "" {
			return fmt.Errorf("RECORDING_PREFIX_FAILED: %s", result.Reason)
		}
		return errors.New("RECORDING_PREFIX_FAILED")
	}
	return nil
}

func (o *Orchestrator) checkProposedSteps(ctx context.Context, root string, view CaseView, previous []recording.Step) error {
	if err := view.checkDiagnostics(); err != nil || previous == nil || !view.Editable || !strings.Contains(view.Source, "@ts-") {
		return err
	}
	// Preserve comments on disk. Check changed commands without inheriting
	// their predecessor's TypeScript suppression, keeping all offsets intact.
	if err := view.outline.validateStatements(view.Source); err != nil {
		return err
	}
	var masked []byte
	for i, span := range view.outline.Statements {
		if i < len(previous) && view.Steps[i].Source == previous[i].Source {
			continue
		}
		// TypeScript applies a directive to the following statement even
		// when the comment belongs to the previous statement's edit span.
		start := view.outline.BodyStart
		if i > 0 {
			start = view.outline.Statements[i-1].Start + len(view.Steps[i-1].Source)
		}
		gap := view.Source[start:span.Start]
		if !strings.Contains(gap, "@ts-ignore") && !strings.Contains(gap, "@ts-expect-error") {
			continue
		}
		if masked == nil {
			masked = []byte(view.Source)
		}
		copy(masked[start:span.Start], strings.ReplaceAll(gap, "@ts-", "_ts-"))
	}
	if masked == nil {
		return nil
	}
	outline, err := o.outlineCase(ctx, filepath.Join(root, filepath.FromSlash(view.Path)), string(masked), true)
	if err != nil {
		return err
	}
	view.outline = outline
	return view.checkDiagnostics()
}

func (outline CaseOutline) validateStatements(source string) error {
	boundary := func(pos int) bool {
		return pos == len(source) || pos >= 0 && pos < len(source) && utf8.RuneStart(source[pos])
	}
	if !boundary(outline.BodyStart) || !boundary(outline.BodyEnd) || outline.BodyStart > outline.BodyEnd ||
		len(outline.Statements) != len(outline.Steps) {
		return errors.New("CASE_BODY_UNAVAILABLE")
	}
	end := outline.BodyStart
	for i, span := range outline.Statements {
		text := outline.Steps[i].Source
		if span.Start < end || span.Start > span.End || span.End > outline.BodyEnd ||
			!boundary(span.Start) || !boundary(span.End) || !strings.HasPrefix(source[span.Start:span.End], text) {
			return errors.New("CASE_BODY_UNAVAILABLE")
		}
		end = span.End
	}
	return nil
}

// Explicit source takes precedence over position. Reserve it before matching
// older clients' source-less commands, including moves, additions and deletes.
func statementOrigins(original, edits []recording.Step) ([]int, error) {
	bySource := make(map[string]int, len(original))
	for i, old := range original {
		if _, duplicate := bySource[old.Source]; duplicate {
			bySource[old.Source] = -1
		} else {
			bySource[old.Source] = i
		}
	}
	origins := make([]int, len(edits))
	used := make([]bool, len(original))
	type command struct{ operation, params string }
	type occurrences struct{ old, next []int }
	missing := make(map[command]*occurrences)
	// Target is a display label. Options supplied by an expression may not
	// appear in the public params, so keep the original text when possible.
	project := func(step recording.Step) (command, error) {
		data, err := json.Marshal(step.Params)
		return command{step.Operation, string(data)}, err
	}
	for i, edit := range edits {
		origins[i] = -1
		if edit.Source == "" {
			key, err := project(edit)
			if err != nil {
				return nil, err
			}
			if missing[key] == nil {
				missing[key] = &occurrences{}
			}
			missing[key].next = append(missing[key].next, i)
			continue
		}
		index := edit.Index
		if origin, ok := bySource[edit.Source]; ok && origin >= 0 {
			index = origin
		}
		if index >= 0 && index < len(original) && !used[index] && edit.Source == original[index].Source {
			origins[i] = index
			used[index] = true
		}
	}

	// Only legacy inputs need a key for the public projection. In particular
	// two different option expressions can project to the same selector.
	if len(missing) == 0 {
		return origins, nil
	}
	removed := make(map[string]bool)
	for i, old := range original {
		if used[i] {
			continue
		}
		key, err := project(old)
		if err != nil {
			return nil, err
		}
		if matches := missing[key]; matches != nil {
			matches.old = append(matches.old, i)
		} else {
			removed[old.Operation] = true
		}
	}
	replaced := make(map[string]bool)
	for key, matches := range missing {
		if len(matches.old) == 0 {
			replaced[key.operation] = removed[key.operation]
			continue
		}
		if len(matches.old) != len(matches.next) {
			return nil, errors.New("CASE_BODY_UNAVAILABLE: ambiguous step source, edit the source directly")
		}
		for ordinal, index := range matches.next {
			origins[index] = matches.old[ordinal]
		}
	}
	// A → B and B → C can look like a move of B. Do not borrow B's hidden
	// options across replacements. Editing a key cannot invalidate a tap.
	for i, edit := range edits {
		if edit.Source == "" && replaced[edit.Operation] && edit.Index != origins[i] {
			origins[i] = -1
		}
	}
	return origins, nil
}

func replaceCaseBody(source string, outline CaseOutline, steps []recording.Step) (string, error) {
	if err := outline.validateStatements(source); err != nil {
		return "", err
	}
	end := outline.BodyStart
	gaps := make([]string, len(outline.Statements)+1)
	for i, span := range outline.Statements {
		gaps[i] = source[end:span.Start]
		end = span.End
	}
	gaps[len(outline.Statements)] = source[end:outline.BodyEnd]
	origins, err := statementOrigins(outline.Steps, steps)
	if err != nil {
		return "", err
	}
	setup, lines, err := outline.Bindings.RenderStatements(steps, outline.Indent)
	if err != nil {
		return "", err
	}
	nl := caseNewline(source)
	needsExpect := false
	for i, step := range steps {
		index := origins[i]
		unchanged := index >= 0 && step.Operation == outline.Steps[index].Operation &&
			reflect.DeepEqual(step.Params, outline.Steps[index].Params)
		if !unchanged {
			needsExpect = needsExpect || strings.Contains(lines[i], "expect(")
		}
		if index >= 0 {
			span := outline.Statements[index]
			if unchanged {
				lines[i] = source[span.Start:span.End]
			} else {
				lines[i] += source[span.Start+len(outline.Steps[index].Source) : span.End]
			}
		}
		// Moved or edited comments must not absorb the next statement or brace.
		next := min(i+1, len(outline.Statements))
		if (!unchanged || i != index) && (i < len(outline.Statements) || i == len(lines)-1) && !strings.ContainsAny(gaps[next], "\r\n") {
			lines[i] += nl
		}
	}

	var body strings.Builder
	if setup != "" {
		body.WriteString(nl + strings.ReplaceAll(strings.TrimSuffix(setup, "\n"), "\n", nl))
	}
	for i, line := range lines {
		if i < len(outline.Statements) {
			body.WriteString(gaps[i])
		} else {
			body.WriteString(nl + outline.Indent)
		}
		body.WriteString(line)
	}
	for i := len(lines); i < len(outline.Statements); i++ {
		if strings.TrimSpace(gaps[i]) != "" {
			body.WriteString(strings.TrimRight(gaps[i], " \t"))
		}
	}
	body.WriteString(gaps[len(outline.Statements)])
	generated := source[:outline.BodyStart] + body.String() + source[outline.BodyEnd:]
	if needsExpect && !strings.Contains(source[:outline.BodyStart], "expect") {
		generated = ensureExpectImport(generated)
	}
	return generated, nil
}

func ensureExpectImport(source string) string {
	pattern := regexp.MustCompile(`import\s*\{\s*([^}]*)\}\s*from\s*['"]@vilox/test['"]`)
	if !pattern.MatchString(source) {
		return source
	}
	return pattern.ReplaceAllStringFunc(source, func(line string) string {
		match := pattern.FindStringSubmatch(line)
		for _, name := range strings.Split(match[1], ",") {
			if strings.TrimSpace(name) == "expect" {
				return line
			}
		}
		return strings.Replace(line, match[1], "expect, "+match[1], 1)
	})
}
