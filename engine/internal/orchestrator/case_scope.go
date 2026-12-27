package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/vilox-io/vilox-device/errs"
	"github.com/vilox-io/vilox-device/executiontrace"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/recording"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/store"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

type CaseSummary struct {
	WorkspaceID  string   `json:"workspaceId"`
	TestID       string   `json:"testId,omitempty"`
	RuntimeKinds []string `json:"runtimeKinds,omitempty"`
	AppID        string   `json:"appId,omitempty"`
	AppName      string   `json:"appName,omitempty"`
	Path         string   `json:"path"`
	Title        string   `json:"title"`
	Platforms    []string `json:"platforms"`
	Verified     bool     `json:"verified"`
	LastRunID    string   `json:"lastRunId,omitempty"`
	PackageID    string   `json:"packageId,omitempty"`
	Publishable  bool     `json:"publishable,omitempty"`
}

type CaseView struct {
	DraftOrigin *contracts.CaseDraftOrigin `json:"draftOrigin,omitempty"`
	Path        string                     `json:"path"`
	Source      string                     `json:"source"`
	Steps       []recording.Step           `json:"steps,omitempty"`
	Editable    bool                       `json:"editable"`
}

type CaseCheck struct {
	OK     bool             `json:"ok"`
	Errors []CaseParseError `json:"errors"`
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

func (o *Orchestrator) qualificationMarks(ctx context.Context, workspace string, caseHashes map[string]string) (map[string]caseMarks, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return nil, err
	}
	runs, err := rundir.List(w.Root)
	if err != nil {
		return nil, err
	}
	marks := map[string]caseMarks{}
	for _, summary := range runs {
		if summary.Kind != "qualify" {
			continue
		}
		run, err := rundir.Open(w.Root, summary.RunID)
		if err != nil {
			return nil, err
		}
		plan := run.Plan()
		if plan.Repeat != 2 || len(plan.Cells) > 0 {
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
		matrix := rundir.Matrix(run.Record(), run.Results())
		matchedFiles := make(map[string]bool)
		casePaths := make(map[string]string)
		// A qualification applies only to the archived source bytes it ran.
		for _, item := range plan.Cases {
			casePaths[item.CaseID] = item.Path
			if current, exists := caseHashes[item.Path]; exists && current == inputHashes[item.Path] {
				matchedFiles[item.Path] = true
			}
		}
		if len(matchedFiles) == 0 {
			continue
		}
		complete := summary.Status == rundir.StatusPassed && !summary.EvidenceIncomplete && len(summary.CleanupErrors) == 0
		if complete {
			complete = qualificationRunComplete(run, summary)
		}
		files := make(map[string]bool, len(matchedFiles))
		for name := range matchedFiles {
			files[name] = complete
		}
		matchedCells := make(map[string]int)
		for _, cell := range matrix {
			name := casePaths[cell.CaseID]
			if _, matched := files[name]; !matched {
				continue
			}
			matchedCells[name]++
			if cell.Status != rundir.StatusPassed || cell.EvidenceIncomplete ||
				cell.Attempts != plan.Repeat || cell.PassedAttempts != plan.Repeat {
				files[name] = false
			}
		}
		for name, verified := range files {
			if _, exists := marks[name]; !exists {
				marks[name] = caseMarks{verified: verified && matchedCells[name] > 0, lastRunID: summary.RunID}
			}
		}
	}
	return marks, nil
}

func applicationName(apps []contracts.Application, id, fallback string) string {
	for _, app := range apps {
		if app.ID == id {
			return app.Name
		}
	}
	return fallback
}

// DiscoverCases can expand files into their actual registered tests.
// Read-only browsing never evaluates a project's TypeScript.
func (o *Orchestrator) DiscoverCases(ctx context.Context, workspace, appID string, collect bool) ([]CaseSummary, error) {
	files, err := o.ListCases(ctx, workspace)
	if err != nil {
		return nil, err
	}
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
	paths := make([]string, len(selected))
	for i, file := range selected {
		paths[i] = file.Path
	}
	definition, err := o.Collect(ctx, workspace, paths, nil, "")
	if err != nil {
		return nil, err
	}
	defer o.Workers.ReleaseDefinition(definition)
	rows := make([]CaseSummary, 0, len(definition.Manifest))
	for _, file := range selected {
		for _, test := range manifestTestsForFile(w.Root, definition.Manifest, file.Path) {
			row := file
			if id := test.Options.AppID; id != "" {
				if row.PackageID != "" && row.AppID != id {
					return nil, errors.New("CASE_APPLICATION_CONFLICT")
				}
				row.AppID = id
				row.AppName = applicationName(w.Applications, id, w.Name)
			}
			if appID != "" && row.AppID != appID {
				continue
			}
			row.Title, row.TestID = test.Title, test.TestID
			row.Platforms = append([]string{}, test.Options.Platforms...)
			row.RuntimeKinds = test.Options.RuntimeKinds
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func (o *Orchestrator) ListCases(ctx context.Context, workspace string) ([]CaseSummary, error) {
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
			if strings.HasPrefix(entry.Name(), ".") && name != "." {
				return fs.SkipDir
			}
			return nil
		}
		relative := filepath.ToSlash(name)
		if !strings.HasSuffix(relative, ".vilox.ts") {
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
	marks, err := o.qualificationMarks(ctx, workspace, caseHashes)
	if err != nil {
		return nil, err
	}
	for index := range items {
		if mark, exists := marks[items[index].Path]; exists {
			items[index].Verified, items[index].LastRunID = mark.verified, mark.lastRunID
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Path < items[j].Path })
	return items, nil
}

// Case history can revisit an older file. Only attach the reviewed trace to
// the exact source version that the author saved in this workspace.
func draftOriginKey(workspace, path string, body []byte) string {
	return rundir.HashBytes([]byte(workspace + "\x00" + path + "\x00" + rundir.HashBytes(body)))
}

func (o *Orchestrator) ReadCase(ctx context.Context, workspace, original string) (CaseView, error) {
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
	outline, err := o.outlineCase(ctx, filepath.Join(w.Root, filepath.FromSlash(name)))
	if err != nil {
		return CaseView{}, err
	}
	view := CaseView{Path: name, Source: string(body), Editable: outline.Editable}
	var origin contracts.CaseDraftOrigin
	if _, err := o.Store.GetInWorkspace(ctx, "case_draft", draftOriginKey(workspace, name, body), workspace, &origin); err == nil {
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
	w, root, err := o.caseRoot(ctx, workspace)
	if err != nil {
		return CaseCheck{}, err
	}
	defer root.Close()
	name, err := NormalizeCasePath(w.Root, original)
	if err != nil {
		return CaseCheck{}, err
	}
	if _, err := root.Stat(filepath.FromSlash(name)); err != nil {
		return CaseCheck{}, err
	}
	outline, err := o.outlineCase(ctx, filepath.Join(w.Root, filepath.FromSlash(name)))
	if err != nil {
		return CaseCheck{}, err
	}
	if len(outline.Errors) > 0 {
		return CaseCheck{OK: false, Errors: outline.Errors}, nil
	}
	definition, err := o.Collect(ctx, workspace, []string{name}, nil, project)
	o.Workers.ReleaseDefinition(definition)
	if err != nil {
		return CaseCheck{OK: false, Errors: []CaseParseError{collectCaseError(err)}}, nil
	}
	return CaseCheck{OK: true, Errors: []CaseParseError{}}, nil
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

func (o *Orchestrator) DeleteCase(ctx context.Context, workspace, original string) error {
	w, root, err := o.caseRoot(ctx, workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	name, err := NormalizeCasePath(w.Root, original)
	if err != nil {
		return err
	}
	info, err := root.Stat(filepath.FromSlash(name))
	if err != nil {
		return err
	}
	if info.IsDir() {
		return errors.New("CASE_PATH_IS_DIRECTORY")
	}
	return root.Remove(filepath.FromSlash(name))
}

func (o *Orchestrator) SaveCase(ctx context.Context, workspace, original string, source *string, steps []recording.Step, createOnly bool) (CaseView, error) {
	return o.saveCase(ctx, workspace, original, source, steps, createOnly, nil)
}

func (o *Orchestrator) SaveDraft(ctx context.Context, workspace, original, source string, origin contracts.CaseDraftOrigin) (CaseView, error) {
	return o.saveCase(ctx, workspace, original, &source, nil, true, &origin)
}

func (o *Orchestrator) saveCase(ctx context.Context, workspace, original string, source *string, steps []recording.Step, createOnly bool, origin *contracts.CaseDraftOrigin) (CaseView, error) {
	w, root, err := o.caseRoot(ctx, workspace)
	if err != nil {
		return CaseView{}, err
	}
	defer root.Close()
	name, err := NormalizeCasePath(w.Root, original)
	if err != nil {
		return CaseView{}, err
	}
	if createOnly && source == nil {
		return CaseView{}, errors.New("CASE_SOURCE_REQUIRED")
	}
	if source != nil {
		if steps != nil {
			return CaseView{}, errors.New("CASE_SOURCE_AND_STEPS_EXCLUSIVE")
		}
		finishWrite := executiontrace.Stage(ctx, "case.save.write")
		if createOnly {
			// Publish the complete source only if no other editor has
			// created this case since the draft was previewed.
			temp := path.Join(path.Dir(name), store.ID(".draft"))
			if err := writeCaseFile(root, temp, []byte(*source)); err != nil {
				return CaseView{}, err
			}
			defer root.Remove(filepath.FromSlash(temp))
			if err := root.Link(filepath.FromSlash(temp), filepath.FromSlash(name)); err != nil {
				if errors.Is(err, fs.ErrExist) {
					return CaseView{}, errors.New("CASE_ALREADY_EXISTS")
				}
				return CaseView{}, err
			}
		} else if err := writeCaseFile(root, name, []byte(*source)); err != nil {
			return CaseView{}, err
		}
		finishWrite()
		if origin != nil {
			// The exclusive link committed the file. Complete its attribution
			// even when the client closes the preview immediately afterwards.
			key := draftOriginKey(workspace, name, []byte(*source))
			if err := o.Store.Put(context.WithoutCancel(ctx), "case_draft", key, workspace, origin); err != nil {
				return CaseView{}, &errs.CaseCreatedError{Cause: fmt.Errorf("CASE_SAVED_ORIGIN_WRITE_FAILED: %w", err)}
			}
		}
		view, err := o.ReadCase(ctx, workspace, name)
		if err != nil && createOnly {
			return CaseView{}, &errs.CaseCreatedError{Cause: err}
		}
		return view, err
	}
	if steps == nil {
		return CaseView{}, errors.New("CASE_SOURCE_OR_STEPS_REQUIRED")
	}
	existing, readErr := root.ReadFile(filepath.FromSlash(name))
	var generated string
	if errors.Is(readErr, os.ErrNotExist) {
		title := strings.TrimSuffix(path.Base(name), ".vilox.ts")
		generated, err = recording.Source(title, steps)
		if err != nil {
			return CaseView{}, err
		}
	} else if readErr != nil {
		return CaseView{}, readErr
	} else {
		outline, err := o.outlineCase(ctx, filepath.Join(w.Root, filepath.FromSlash(name)))
		if err != nil {
			return CaseView{}, err
		}
		if !outline.Editable {
			return CaseView{}, errors.New("CASE_NOT_LINEAR")
		}
		generated, err = replaceCaseBody(string(existing), outline, steps)
		if err != nil {
			return CaseView{}, err
		}
	}
	if err := writeCaseFile(root, name, []byte(generated)); err != nil {
		return CaseView{}, err
	}
	return o.ReadCase(ctx, workspace, name)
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
func (o *Orchestrator) ExecuteRecordingPrefix(ctx context.Context, workspace, original, deviceID, appID string, fromStep int) error {
	w, root, err := o.caseRoot(ctx, workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	name, err := NormalizeCasePath(w.Root, original)
	if err != nil {
		return err
	}
	body, err := root.ReadFile(filepath.FromSlash(name))
	if err != nil {
		return err
	}
	outline, err := o.outlineCase(ctx, filepath.Join(w.Root, filepath.FromSlash(name)))
	if err != nil {
		return err
	}
	if !outline.Editable || fromStep < 0 || fromStep >= len(outline.Steps) {
		return errors.New("RECORDING_FROM_STEP_INVALID")
	}
	prefix, err := replaceCaseBody(string(body), outline, outline.Steps[:fromStep+1])
	if err != nil {
		return err
	}
	definition, err := o.CollectSource(ctx, workspace, prefix, nil, "")
	if err != nil {
		return err
	}
	defer o.Workers.ReleaseDefinition(definition)
	item, err := recordingPrefixCase(w, name, appID, definition)
	if err != nil {
		return err
	}
	device, err := o.Authority.LiveDevice(ctx, deviceID)
	if err != nil {
		return err
	}
	if _, err := resolveRunApp(definition, device, item.AppID); err != nil {
		return err
	}
	provider := o.Providers[device.Platform]
	if provider == nil {
		return errors.New("PROVIDER_UNAVAILABLE")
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
	item.CaseID, item.Title = name, outline.Title
	run, err := rundir.Create(tempRoot, rundir.Plan{
		Kind:    "recording",
		Cases:   []rundir.Case{item},
		Devices: []string{deviceID},
	})
	if err != nil {
		return err
	}
	defer run.Finish("")
	release, err := o.Authority.AcquireDevice(deviceID, "recording-prefix")
	if err != nil {
		return err
	}
	defer release()
	defer o.clearRunObservation(deviceID)
	if err := run.Begin(); err != nil {
		return err
	}
	if o.Net != nil {
		// Recording owns its capture session like a run batch does: establish
		// before the cell, release after it. Cells never create capture sessions
		// themselves anymore.
		if _, err := o.Net.EnsureRunDevice(ctx, device, workspace, run.ID()); err != nil {
			return err
		}
		defer func() {
			if err := o.Net.StopRunDevice(context.WithoutCancel(ctx), deviceID, workspace, run.ID()); err != nil {
				slog.Error("release recording prefix proxy", "runId", run.ID(), "deviceId", deviceID, "error", err)
			}
		}()
	}
	cell := run.Cell(item.CaseID, deviceID)
	if err := o.ExecuteCell(ctx, CellJob{
		Run: run, Cell: cell, Definition: definition, Test: definition.Manifest[0],
		CaseAppID: item.AppID, CasePath: item.Path, WorkspaceID: workspace, Device: device, Provider: provider,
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

func writeCaseFile(root *os.Root, name string, body []byte) error {
	full := filepath.FromSlash(name)
	if err := root.MkdirAll(filepath.Dir(full), 0755); err != nil {
		return err
	}
	return root.WriteFile(full, body, 0644)
}

func replaceCaseBody(source string, outline CaseOutline, steps []recording.Step) (string, error) {
	if outline.BodyStart < 0 || outline.BodyEnd < outline.BodyStart || outline.BodyEnd > len(source) {
		return "", errors.New("CASE_BODY_UNAVAILABLE")
	}
	body, err := recording.RenderBody(steps, outline.Indent)
	if err != nil {
		return "", err
	}
	closing := ""
	if lineStart := strings.LastIndex(source[:outline.BodyEnd], "\n") + 1; lineStart < outline.BodyEnd {
		prefix := source[lineStart:outline.BodyEnd]
		if strings.TrimSpace(prefix) == "" {
			closing = prefix
		}
	}
	if closing == "" {
		closing = strings.TrimSuffix(outline.Indent, "  ")
	}
	replacement := "\n"
	if body != "" {
		replacement += body + "\n"
	}
	replacement += closing
	generated := source[:outline.BodyStart] + replacement + source[outline.BodyEnd:]
	if strings.Contains(body, "expect(") && !strings.Contains(source[:outline.BodyStart], "expect") {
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
