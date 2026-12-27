package orchestrator

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	"image/png"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

const (
	baselineCandidatesDir      = "__baseline-candidates__"
	baselineDirName            = "__baselines__"
	baselineCandidateVersion   = 1
	baselineManifestVersion    = 2
	baselineCandidateStatusNew = "candidate"
	baselineCandidateApproved  = "approved"
	baselineCandidateRejected  = "rejected"
)

type BaselineCandidateSource struct {
	AppID      string `json:"appId,omitempty"`
	Platform   string `json:"platform,omitempty"`
	RunID      string `json:"runId"`
	CellID     string `json:"cellId"`
	CaseID     string `json:"caseId,omitempty"`
	DeviceID   string `json:"deviceId,omitempty"`
	Attempt    int    `json:"attempt"`
	Step       int    `json:"step"`
	Screenshot string `json:"screenshot,omitempty"`
	Tree       string `json:"tree,omitempty"`
}

type BaselineCandidatePublished struct {
	ManifestPath   string `json:"manifestPath"`
	ImagePath      string `json:"imagePath"`
	Variant        string `json:"variant"`
	Replaced       bool   `json:"replaced,omitempty"`
	ReplacedBackup string `json:"replacedBackup,omitempty"`
}

type BaselineCandidate struct {
	SchemaVersion   int                         `json:"schemaVersion"`
	CandidateID     string                      `json:"candidateId"`
	Status          string                      `json:"status"`
	CapturedAt      string                      `json:"capturedAt"`
	CasePath        string                      `json:"casePath"`
	BaselineRef     string                      `json:"baselineRef"`
	BaselineKind    string                      `json:"baselineKind"`
	BaselineDir     string                      `json:"baselineDir"`
	ProfileKey      string                      `json:"profileKey"`
	Profile         map[string]any              `json:"profile"`
	Facts           map[string]any              `json:"facts,omitempty"`
	Image           string                      `json:"image"`
	SHA256          string                      `json:"sha256"`
	Width           int                         `json:"width"`
	Height          int                         `json:"height"`
	Bounds          []int                       `json:"bounds,omitempty"`
	Target          *visualTarget               `json:"target,omitempty"`
	Source          BaselineCandidateSource     `json:"source"`
	ApprovedAt      string                      `json:"approvedAt,omitempty"`
	ApprovedBy      string                      `json:"approvedBy,omitempty"`
	SourceCandidate string                      `json:"sourceCandidate,omitempty"`
	RejectedAt      string                      `json:"rejectedAt,omitempty"`
	RejectionReason string                      `json:"rejectionReason,omitempty"`
	Published       *BaselineCandidatePublished `json:"published,omitempty"`
	ReplacedBackup  string                      `json:"replacedBackup,omitempty"`
}

type BaselineDiffSummary struct {
	State            string  `json:"state"`
	BaselineDir      string  `json:"baselineDir"`
	BaselineManifest string  `json:"baselineManifest,omitempty"`
	Variant          string  `json:"variant,omitempty"`
	ExistingImage    string  `json:"existingImage,omitempty"`
	ExistingSHA256   string  `json:"existingSha256,omitempty"`
	CandidateSHA256  string  `json:"candidateSha256"`
	SameBytes        bool    `json:"sameBytes,omitempty"`
	WidthDelta       int     `json:"widthDelta,omitempty"`
	HeightDelta      int     `json:"heightDelta,omitempty"`
	DiffPixels       int     `json:"diffPixels,omitempty"`
	DiffRatio        float64 `json:"diffRatio,omitempty"`
	DiffPercentage   float64 `json:"diffPercentage,omitempty"`
	Summary          string  `json:"summary"`
}

type BaselineCandidateListEntry struct {
	BaselineCandidate
	ImagePath string              `json:"imagePath"`
	Diff      BaselineDiffSummary `json:"diff"`
}

type BaselineCaptureOptions struct {
	BaselineRef      string
	Selector         json.RawMessage
	Expand           []float64
	Include          []json.RawMessage
	Enclosing        json.RawMessage
	ExpandRelativeTo string
	cropMargins      []float64
	// RequireStable demands a second frame. Nil still compares a same-state
	// adjacent screenshot when the run has one, and always honors SecondRunID.
	RequireStable *bool
	// MaxDiffRatio overrides the stability limit. Second-run comparison
	// otherwise uses 0.02, and an adjacent frame uses 0.01.
	MaxDiffRatio  *float64
	SecondRunID   string
	SecondAttempt int
}

// SetTarget decodes the same selector and geometry used by check.visual.
func (opts *BaselineCaptureOptions) SetTarget(raw json.RawMessage) error {
	var target visualTarget
	if err := json.Unmarshal(raw, &target); err != nil {
		return errors.New("VISUAL_TARGET_INVALID")
	}
	if err := target.validate("VISUAL_TARGET"); err != nil {
		return err
	}
	opts.Selector, opts.Include, opts.Enclosing = target.Selector, target.Include, target.Enclosing
	opts.Expand, opts.ExpandRelativeTo = target.Expand, target.ExpandRelativeTo
	return nil
}

func (c BaselineCandidate) DirPath() string {
	return path.Join(path.Dir(c.CasePath), baselineCandidatesDir, c.CandidateID)
}

func (c BaselineCandidate) ManifestPath() string {
	return path.Join(c.DirPath(), "candidate.json")
}

// Concurrent decisions can update different profiles in the same manifest.
// Use the package edit lock for the whole read/modify/write operation.
func (o *Orchestrator) baselineWriteRoot(ctx context.Context, workspace string) (*os.Root, func(), error) {
	_, root, err := o.caseRoot(ctx, workspace)
	if err != nil {
		return nil, nil, err
	}
	lock, err := casepkg.LockFiles(root.Name())
	if err != nil {
		root.Close()
		return nil, nil, err
	}
	closeRoot := func() {
		lock.Close()
		root.Close()
	}
	if err := ctx.Err(); err != nil {
		closeRoot()
		return nil, nil, err
	}
	return root, closeRoot, nil
}

// SaveCaseBaseline is the legacy entry point. It now captures an isolated
// candidate and never writes into the formal __baselines__ directory.
func (o *Orchestrator) SaveCaseBaseline(ctx context.Context, workspace, original, runID, cellID string, attempt, stepIndex int) (string, error) {
	candidate, err := o.CaptureCaseBaseline(ctx, workspace, original, runID, cellID, attempt, stepIndex, BaselineCaptureOptions{})
	if err != nil {
		return "", err
	}
	return candidate.ManifestPath(), nil
}

// CaptureCaseBaseline extracts one completed run step screenshot into the
// isolated candidate area next to its case. It never writes under
// __baselines__, so routine capture can never alter runtime assertions.
func (o *Orchestrator) CaptureCaseBaseline(ctx context.Context, workspace, original, runID, cellID string, attempt, stepIndex int, opts BaselineCaptureOptions) (BaselineCandidate, error) {
	if stepIndex < 0 {
		return BaselineCandidate{}, errors.New("CASE_BASELINE_STEP_INVALID")
	}
	if opts.MaxDiffRatio != nil {
		value := *opts.MaxDiffRatio
		if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 1 {
			return BaselineCandidate{}, errors.New("BASELINE_MAX_DIFF_RATIO_INVALID")
		}
	}
	if opts.SecondAttempt < 0 {
		return BaselineCandidate{}, errors.New("CASE_BASELINE_ATTEMPT_INVALID")
	}
	root, closeRoot, err := o.baselineWriteRoot(ctx, workspace)
	if err != nil {
		return BaselineCandidate{}, err
	}
	defer closeRoot()
	casePath, err := NormalizeCasePath(root.Name(), original)
	if err != nil {
		return BaselineCandidate{}, err
	}
	if _, err := root.Stat(filepath.FromSlash(casePath)); err != nil {
		return BaselineCandidate{}, err
	}
	sample, err := readBaselineSample(root.Name(), casePath, runID, cellID, attempt, stepIndex)
	if err != nil {
		return BaselineCandidate{}, err
	}
	profile := sample.profile
	baselineRef, baselineKind, baselineDir, err := resolveCaptureBaselineRef(root.Name(), casePath, baselineRefFromStep(sample.step), opts.BaselineRef)
	if err != nil {
		return BaselineCandidate{}, err
	}
	// Use the recorded crop even on a missing-baseline failure. Both stability
	// samples must resolve these same selectors against their own observations.
	if len(opts.Selector) == 0 {
		region := sample.region
		opts.cropMargins = region.CropMargins
		if region.Target != nil {
			if err := opts.SetTarget(region.Target); err != nil {
				return BaselineCandidate{}, err
			}
		}
	}
	target, cropped, bounds, err := captureTargetForStep(sample.observation, sample.raw, opts)
	if err != nil {
		return BaselineCandidate{}, err
	}
	imageBytes, width, height, err := normalizeCandidateImage(sample.raw, cropped)
	if err != nil {
		return BaselineCandidate{}, err
	}
	if err := ensureCandidateStable(root.Name(), sample, imageBytes, opts); err != nil {
		return BaselineCandidate{}, err
	}
	sum := sha256.Sum256(imageBytes)
	imageSHA := hex.EncodeToString(sum[:])
	identity := strings.Join([]string{casePath, runID, cellID, fmt.Sprint(sample.cell.Attempt), fmt.Sprint(stepIndex), profile.key(), baselineDir, fmt.Sprint(bounds), imageSHA}, "|")
	identitySum := sha256.Sum256([]byte(identity))
	candidateID := "cand-" + hex.EncodeToString(identitySum[:8])
	capturedAt := time.Now().UTC().Format(time.RFC3339Nano)

	facts := map[string]any{"profileSource": "archived-step"}
	mergeProfileFacts(facts, profile)
	if len(opts.cropMargins) > 0 {
		facts["cropMargins"] = opts.cropMargins
	}
	candidate := BaselineCandidate{
		SchemaVersion: baselineCandidateVersion,
		CandidateID:   candidateID,
		Status:        baselineCandidateStatusNew,
		CapturedAt:    capturedAt,
		CasePath:      casePath,
		BaselineRef:   baselineRef,
		BaselineKind:  baselineKind,
		BaselineDir:   baselineDir,
		ProfileKey:    profile.key(),
		Profile:       profile.manifest(),
		Facts:         facts,
		Image:         "candidate.png",
		SHA256:        imageSHA,
		Width:         width,
		Height:        height,
		Target:        target,
		Source:        sample.source,
	}
	if target != nil {
		candidate.Bounds = bounds[:]
	}
	manifestJSON, err := json.MarshalIndent(candidate, "", "  ")
	if err != nil {
		return BaselineCandidate{}, err
	}
	if err := ctx.Err(); err != nil {
		return BaselineCandidate{}, err
	}
	if err := writeCaseFile(root, path.Join(candidate.DirPath(), candidate.Image), imageBytes); err != nil {
		return BaselineCandidate{}, err
	}
	if err := writeCaseFile(root, candidate.ManifestPath(), append(manifestJSON, '\n')); err != nil {
		return BaselineCandidate{}, err
	}
	return candidate, nil
}

type archivedVisualRegion struct {
	Platform    string          `json:"platform"`
	Target      json.RawMessage `json:"visualTarget"`
	CropMargins []float64       `json:"cropMargins"`
	ProfileKey  string          `json:"profileKey"`
}

func recordedVisualRegion(step *rundir.Step) (archivedVisualRegion, error) {
	var region archivedVisualRegion
	if step.Assertion == nil || step.Assertion.Kind != "visual" || step.Assertion.Actual == "" {
		return region, nil
	}
	if err := json.Unmarshal([]byte(step.Assertion.Actual), &region); err != nil || !validCropMargins(region.CropMargins) {
		return region, errors.New("CASE_BASELINE_VISUAL_FACTS_INVALID")
	}
	return region, nil
}

// Each sample is resolved entirely from its own run and selected attempt.
type baselineSample struct {
	run         *rundir.Run
	cell        rundir.CellResult
	steps       []rundir.Step
	step        *rundir.Step
	source      BaselineCandidateSource
	region      archivedVisualRegion
	profile     renderProfile
	observation contracts.Observation
	raw         []byte
}

func readBaselineSample(workspaceRoot, casePath, runID, cellID string, attempt, stepIndex int) (*baselineSample, error) {
	run, err := rundir.Open(workspaceRoot, runID)
	if err != nil {
		return nil, err
	}
	if !rundir.Terminal(run.Record().Status) {
		return nil, errors.New("CASE_BASELINE_RUN_NOT_FINISHED")
	}
	cell, err := selectAttempt(run, cellID, attempt)
	if err != nil {
		return nil, err
	}
	plan := run.Plan()
	caseIndex := slices.IndexFunc(plan.Cases, func(item rundir.Case) bool { return item.CaseID == cell.CaseID })
	if caseIndex < 0 || plan.Cases[caseIndex].Path != casePath || cell.CasePath != casePath {
		return nil, errBaselineCaseMismatch
	}
	dir := rundir.AttemptPath(cell.CaseID, cell.DeviceID, cell.Attempt)
	steps, err := readSteps(filepath.Join(run.Dir(), dir, "steps.jsonl"))
	if err != nil {
		return nil, err
	}
	index := slices.IndexFunc(steps, func(step rundir.Step) bool {
		return step.Attempt == cell.Attempt && step.Index == stepIndex
	})
	if index < 0 {
		return nil, errors.New("CASE_BASELINE_STEP_NOT_FOUND")
	}
	step := &steps[index]
	region, err := recordedVisualRegion(step)
	if err != nil {
		return nil, err
	}
	platform, err := baselinePlatform(plan, cell.DeviceID, step, region)
	if err != nil {
		return nil, err
	}
	observation, raw, err := readBaselineFrame(run, cell, step)
	if err != nil {
		return nil, err
	}
	source := BaselineCandidateSource{
		RunID: run.ID(), CellID: cellID, AppID: plan.Cases[caseIndex].AppID, CaseID: cell.CaseID,
		DeviceID: cell.DeviceID, Platform: platform, Attempt: cell.Attempt, Step: stepIndex,
		Screenshot: step.Screenshot, Tree: step.Tree,
	}
	return &baselineSample{
		run: run, cell: cell, steps: steps, step: step, source: source, region: region,
		profile: profileFromObservation(platform, observation.Viewport, raw), observation: observation, raw: raw,
	}, nil
}

func baselinePlatform(plan rundir.Plan, deviceID string, step *rundir.Step, region archivedVisualRegion) (string, error) {
	device, _ := snapshotDevice(plan, deviceID)
	stepPlatform, _ := step.Facts["platform"].(string)
	stepKey, _ := step.Facts["profileKey"].(string)
	platform := ""
	for _, value := range []string{device.Platform, stepPlatform, region.Platform, stepKey, region.ProfileKey} {
		name, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(value)), "-")
		switch name {
		case "android", "ios", "harmony":
			if platform != "" && name != platform {
				return "", errors.New("CASE_BASELINE_PLATFORM_MISMATCH")
			}
			platform = name
		}
	}
	if platform == "" {
		return "", errors.New("CASE_BASELINE_PLATFORM_UNCONFIRMED")
	}
	return platform, nil
}

func captureDiffLimit(opts BaselineCaptureOptions, secondRun bool) float64 {
	if opts.MaxDiffRatio != nil {
		return *opts.MaxDiffRatio
	}
	if secondRun {
		return 0.02
	}
	return 0.01
}

func ensureCandidateStable(workspaceRoot string, sample *baselineSample, primary []byte, opts BaselineCaptureOptions) error {
	selected := sample.step
	hasSecond := strings.TrimSpace(opts.SecondRunID) != ""
	if hasSecond {
		other, err := loadSecondRunPixels(workspaceRoot, sample, opts)
		if err != nil {
			return err
		}
		if err := rejectUnstablePair(primary, other, captureDiffLimit(opts, true), opts.cropMargins); err != nil {
			return err
		}
	}
	if opts.RequireStable != nil && !*opts.RequireStable {
		return nil
	}
	explicit := opts.RequireStable != nil && *opts.RequireStable
	visual := selected.Assertion != nil && selected.Assertion.Kind == "visual"
	neighbor := adjacentStableStep(sample.steps, sample.cell.Attempt, selected.Index, selected, explicit && !visual)
	if neighbor == nil {
		if explicit && !hasSecond {
			return errors.New("BASELINE_CANDIDATE_UNSTABLE: no adjacent frame to prove stability")
		}
		return nil
	}
	observation, raw, err := readBaselineFrame(sample.run, sample.cell, neighbor)
	if err != nil {
		return err
	}
	other, err := capturePixels(observation, raw, opts)
	if err != nil {
		return err
	}
	return rejectUnstablePair(primary, other, captureDiffLimit(opts, false), opts.cropMargins)
}

func adjacentStableStep(steps []rundir.Step, attempt, stepIndex int, selected *rundir.Step, anyScreenshot bool) *rundir.Step {
	var best *rundir.Step
	bestDistance := 0
	for index := range steps {
		step := &steps[index]
		if step.Attempt != attempt || step.Index == stepIndex || strings.TrimSpace(step.Screenshot) == "" {
			continue
		}
		if !anyScreenshot && !sameCaptureState(selected, step) {
			continue
		}
		distance := absInt(step.Index - stepIndex)
		if best == nil || distance < bestDistance || (distance == bestDistance && step.Index < best.Index) {
			best = step
			bestDistance = distance
		}
	}
	return best
}

func sameCaptureState(selected, other *rundir.Step) bool {
	if selected == nil || other == nil {
		return false
	}
	if selected.Assertion != nil && selected.Assertion.Kind == "visual" {
		if other.Assertion == nil || other.Assertion.Kind != "visual" || selected.Assertion.ID == "" ||
			selected.Assertion.ID != other.Assertion.ID || selected.Assertion.Expected != other.Assertion.Expected {
			return false
		}
		left, err := recordedVisualRegion(selected)
		right, otherErr := recordedVisualRegion(other)
		return err == nil && otherErr == nil && left.ProfileKey == right.ProfileKey &&
			slices.Equal(left.CropMargins, right.CropMargins) && bytes.Equal(left.Target, right.Target)
	}
	return selected.Target != "" && selected.Target == other.Target && absInt(selected.Index-other.Index) == 1
}

func loadSecondRunPixels(workspaceRoot string, primary *baselineSample, opts BaselineCaptureOptions) ([]byte, error) {
	attempt := opts.SecondAttempt
	if attempt == 0 {
		attempt = primary.cell.Attempt
	}
	runID := strings.TrimSpace(opts.SecondRunID)
	if runID == primary.source.RunID && attempt == primary.cell.Attempt {
		return nil, errors.New("BASELINE_CANDIDATE_UNSTABLE: distinct capture required")
	}
	second, err := readBaselineSample(workspaceRoot, primary.cell.CasePath, runID, primary.source.CellID, attempt, primary.step.Index)
	if err != nil {
		return nil, fmt.Errorf("BASELINE_CANDIDATE_UNSTABLE: %w", err)
	}
	if primary.source.AppID != second.source.AppID || (runID != primary.source.RunID && primary.source.AppID == "") ||
		primary.observation.AppContext != second.observation.AppContext || primary.profile.key() != second.profile.key() {
		return nil, errors.New("BASELINE_CANDIDATE_UNSTABLE: second run application or profile mismatch")
	}
	if !sameRunCheckpoint(primary.step, second.step) {
		return nil, errors.New("BASELINE_CANDIDATE_UNSTABLE: second run checkpoint mismatch")
	}
	return capturePixels(second.observation, second.raw, opts)
}

func sameRunCheckpoint(first, other *rundir.Step) bool {
	if first.Action != other.Action || first.Target != other.Target {
		return false
	}
	if first.Assertion == nil || other.Assertion == nil {
		return first.Assertion == nil && other.Assertion == nil
	}
	if first.Assertion.Kind == "visual" {
		return sameCaptureState(first, other)
	}
	return first.Assertion.Kind == other.Assertion.Kind && first.Assertion.ID == other.Assertion.ID &&
		first.Assertion.Expected == other.Assertion.Expected
}

func readBaselineFrame(run *rundir.Run, cell rundir.CellResult, step *rundir.Step) (contracts.Observation, []byte, error) {
	dir := rundir.AttemptPath(cell.CaseID, cell.DeviceID, cell.Attempt)
	if filepath.FromSlash(step.Screenshot) != filepath.Join(dir, fmt.Sprintf("step-%03d.jpg", step.Index)) {
		return contracts.Observation{}, nil, errors.New("CASE_BASELINE_SCREENSHOT_INVALID")
	}
	if step.Tree != "" && filepath.FromSlash(step.Tree) != filepath.Join(dir, fmt.Sprintf("tree-%03d.json", step.Index)) {
		return contracts.Observation{}, nil, errors.New("CASE_BASELINE_TREE_INVALID")
	}
	raw, err := os.ReadFile(filepath.Join(run.Dir(), filepath.FromSlash(step.Screenshot)))
	if err != nil {
		return contracts.Observation{}, nil, err
	}
	observation, err := readStepObservation(run.Dir(), step.Tree)
	return observation, raw, err
}

func capturePixels(observation contracts.Observation, raw []byte, opts BaselineCaptureOptions) ([]byte, error) {
	_, cropped, _, err := captureTargetForStep(observation, raw, opts)
	if err != nil {
		return nil, err
	}
	pixels, _, _, err := normalizeCandidateImage(raw, cropped)
	return pixels, err
}

func rejectUnstablePair(left, right []byte, limit float64, margins []float64) error {
	ratio, err := imageDiffRatio(left, right, margins)
	if err != nil {
		return err
	}
	if ratio > limit {
		return fmt.Errorf("BASELINE_CANDIDATE_UNSTABLE: diffRatio=%.6f maxDiffRatio=%.6f", ratio, limit)
	}
	return nil
}

func imageDiffRatio(left, right []byte, margins []float64) (float64, error) {
	leftImage, _, err := image.Decode(bytes.NewReader(left))
	if err != nil {
		return 0, errors.New("CASE_BASELINE_SCREENSHOT_INVALID")
	}
	rightImage, _, err := image.Decode(bytes.NewReader(right))
	if err != nil {
		return 0, errors.New("CASE_BASELINE_SCREENSHOT_INVALID")
	}
	// Keep the full PNG for replay. Only the stability measurement uses the
	// same fractional edge cuts as the worker's cropMarginsFraction.
	diffPixels, total := compareDecodedPixels(leftImage, rightImage, margins)
	if total == 0 {
		return 0, errors.New("CASE_BASELINE_SCREENSHOT_INVALID")
	}
	return float64(diffPixels) / float64(total), nil
}

func stabilityRegion(box image.Rectangle, margins []float64) image.Rectangle {
	if len(margins) == 0 {
		return box
	}
	width, height := float64(box.Dx()), float64(box.Dy())
	box.Min.X += int(math.Round(width * margins[0]))
	box.Max.X -= int(math.Round(width * margins[1]))
	box.Min.Y += int(math.Round(height * margins[2]))
	box.Max.Y -= int(math.Round(height * margins[3]))
	return box
}

func readStepObservation(runDir, treeRel string) (contracts.Observation, error) {
	observation := contracts.Observation{TreeStructure: "hierarchical"}
	if treeRel == "" {
		return observation, nil
	}
	raw, err := os.ReadFile(filepath.Join(runDir, filepath.FromSlash(treeRel)))
	if errors.Is(err, os.ErrNotExist) {
		return observation, nil
	}
	if err != nil {
		return observation, err
	}
	// Older files still contain readable nodes, but cannot prove uniqueness.
	archived := archivedStepTree{TreeStructure: "hierarchical"}
	if err := json.Unmarshal(raw, &archived); err != nil {
		return observation, errors.New("CASE_BASELINE_TREE_INVALID")
	}
	observation.TreeStructure = archived.TreeStructure
	observation.TreeComplete = archived.TreeComplete
	observation.Tree = archived.Tree
	observation.Viewport = archived.Viewport
	observation.AppContext = archived.AppContext
	observation.Projection = archived.Projection
	return observation, nil
}

func baselineRefFromStep(selected *rundir.Step) string {
	if selected == nil {
		return ""
	}
	if selected.Assertion != nil && selected.Assertion.Kind == "visual" {
		raw := strings.TrimSpace(selected.Assertion.Expected)
		var decoded string
		if json.Unmarshal([]byte(raw), &decoded) == nil {
			return strings.TrimSpace(decoded)
		}
	}
	return ""
}

func sanitizeBaselineKey(value string) string {
	value = strings.TrimSuffix(path.Base(strings.TrimSpace(value)), filepath.Ext(path.Base(strings.TrimSpace(value))))
	value = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			return r
		}
		return '-'
	}, value)
	value = strings.Trim(value, ".-")
	if value == "" || value == "." || value == ".." || value == "/" {
		return ""
	}
	return value
}

func resolveCaptureBaselineRef(workspaceRoot, casePath, recordedRef, explicitRef string) (ref, kind, dir string, err error) {
	candidate := strings.TrimSpace(explicitRef)
	if candidate == "" {
		candidate = strings.TrimSpace(recordedRef)
	}
	if candidate == "" {
		key := sanitizeBaselineKey(strings.TrimSuffix(path.Base(casePath), ".vilox.ts"))
		if key == "" {
			key = "case"
		}
		ref = path.Join(path.Dir(casePath), baselineDirName, key)
		return ref, "local-baseline", ref, nil
	}
	clean := path.Clean(filepath.ToSlash(filepath.FromSlash(candidate)))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || path.IsAbs(clean) ||
		strings.Contains(candidate, "\\") || hasPathSegment(candidate, baselineCandidatesDir) {
		return "", "", "", errors.New("CASE_BASELINE_REF_INVALID")
	}
	if strings.HasPrefix(clean, "components/") {
		dir = casepkg.ComponentBaselineDir(casePath, clean)
		return dir, "component", dir, nil
	}
	if strings.HasPrefix(clean, "cases/components/") {
		return clean, "component", clean, nil
	}
	if hasPathSegment(clean, baselineDirName) {
		dir = clean
		if !strings.HasPrefix(dir, "cases/") {
			dir = path.Join("cases", clean)
		}
		if strings.HasPrefix(dir, casepkg.ComponentBaselineDir(casePath, "components")+"/") {
			return dir, "component", dir, nil
		}
		return dir, "local-baseline", dir, nil
	}
	manifest, err := casepkg.ResolveBaselineManifest(workspaceRoot, casePath, clean)
	switch {
	case err == nil:
		dir = path.Dir(manifest)
	case errors.Is(err, casepkg.ErrBaselineNotFound):
		dir = path.Join(path.Dir(casePath), baselineDirName, clean)
	default:
		return "", "", "", err
	}
	return dir, "local-baseline", dir, nil
}

func captureTargetForStep(observation contracts.Observation, raw []byte, opts BaselineCaptureOptions) (*visualTarget, []byte, [4]int, error) {
	var bounds [4]int
	if len(opts.Selector) == 0 || string(opts.Selector) == "null" {
		if len(opts.Expand) != 0 || opts.Include != nil || opts.Enclosing != nil || opts.ExpandRelativeTo != "" {
			return nil, nil, bounds, errors.New("VISUAL_TARGET_INVALID")
		}
		return nil, nil, bounds, nil
	}
	target := &visualTarget{Selector: opts.Selector, Expand: opts.Expand, Include: opts.Include,
		Enclosing: opts.Enclosing, ExpandRelativeTo: opts.ExpandRelativeTo}
	if err := target.validate("VISUAL_TARGET"); err != nil {
		return nil, nil, bounds, err
	}
	if observation.TreeComplete == nil || !*observation.TreeComplete || len(observation.Tree) == 0 {
		return nil, nil, bounds, errors.New("CASE_BASELINE_TARGET_TREE_UNAVAILABLE")
	}
	cropped, bounds, err := cropVisualTarget(observation, raw, target)
	return target, cropped, bounds, err
}

func normalizeCandidateImage(raw, target []byte) ([]byte, int, int, error) {
	if len(target) != 0 {
		decoded, err := png.Decode(bytes.NewReader(target))
		if err != nil {
			return nil, 0, 0, errors.New("CASE_BASELINE_SCREENSHOT_INVALID")
		}
		var encoded bytes.Buffer
		if err := png.Encode(&encoded, decoded); err != nil {
			return nil, 0, 0, err
		}
		rect := decoded.Bounds()
		return encoded.Bytes(), rect.Dx(), rect.Dy(), nil
	}
	decoded, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, 0, 0, errors.New("CASE_BASELINE_SCREENSHOT_INVALID")
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, decoded); err != nil {
		return nil, 0, 0, err
	}
	rect := decoded.Bounds()
	return encoded.Bytes(), rect.Dx(), rect.Dy(), nil
}

var errBaselineCaseMismatch = errors.New("CASE_BASELINE_CASE_MISMATCH")

func readBaselineCandidate(root *os.Root, manifestRelative, casePath string) (BaselineCandidate, []byte, error) {
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(manifestRelative)))
	if !hasPathSegment(clean, baselineCandidatesDir) || filepath.IsAbs(clean) || strings.HasPrefix(clean, "../") {
		return BaselineCandidate{}, nil, errors.New("CASE_BASELINE_CANDIDATE_INVALID")
	}
	raw, err := root.ReadFile(filepath.FromSlash(clean))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return BaselineCandidate{}, nil, errors.New("CASE_BASELINE_CANDIDATE_NOT_FOUND")
		}
		return BaselineCandidate{}, nil, err
	}
	var candidate BaselineCandidate
	if err := json.Unmarshal(raw, &candidate); err != nil || candidate.CandidateID == "" {
		return BaselineCandidate{}, nil, errors.New("CASE_BASELINE_CANDIDATE_INVALID")
	}
	if clean != candidate.ManifestPath() {
		return BaselineCandidate{}, nil, errors.New("CASE_BASELINE_CANDIDATE_INVALID")
	}
	if casePath != "" && candidate.CasePath != casePath {
		return BaselineCandidate{}, nil, errBaselineCaseMismatch
	}
	if candidate.Image != "candidate.png" {
		return BaselineCandidate{}, nil, errors.New("CASE_BASELINE_CANDIDATE_INVALID")
	}
	imageRelative := path.Join(candidate.DirPath(), candidate.Image)
	imageBytes, err := root.ReadFile(filepath.FromSlash(imageRelative))
	if err != nil {
		return BaselineCandidate{}, nil, errors.New("CASE_BASELINE_CANDIDATE_IMAGE_MISSING")
	}
	sum := sha256.Sum256(imageBytes)
	if hex.EncodeToString(sum[:]) != candidate.SHA256 {
		return BaselineCandidate{}, nil, errors.New("CASE_BASELINE_CANDIDATE_DIGEST_MISMATCH")
	}
	return candidate, imageBytes, nil
}

// BaselinePreview reads the same candidate bytes that approval will publish,
// including the recorded crop even if the source run has since been removed.
func BaselinePreview(root *os.Root, imagePath string) ([]byte, error) {
	manifest := path.Join(path.Dir(imagePath), "candidate.json")
	candidate, data, err := readBaselineCandidate(root, manifest, "")
	if err != nil {
		return nil, err
	}
	if imagePath != path.Join(candidate.DirPath(), candidate.Image) {
		return nil, errors.New("CASE_BASELINE_CANDIDATE_INVALID")
	}
	return data, nil
}

func findCandidateByID(workspaceRoot, workspaceCasePath, candidateID string) (string, error) {
	if candidateID == "" {
		return "", errors.New("CASE_BASELINE_CANDIDATE_REQUIRED")
	}
	cleanID := filepath.ToSlash(filepath.Clean(filepath.FromSlash(candidateID)))
	if cleanID != candidateID || strings.ContainsAny(candidateID, `/\`) || candidateID == "." || candidateID == ".." {
		return "", errors.New("CASE_BASELINE_CANDIDATE_INVALID")
	}
	if workspaceCasePath != "" {
		manifest := path.Join(path.Dir(workspaceCasePath), baselineCandidatesDir, candidateID, "candidate.json")
		if _, err := os.Stat(filepath.Join(workspaceRoot, filepath.FromSlash(manifest))); err == nil {
			return manifest, nil
		}
		return "", errors.New("CASE_BASELINE_CANDIDATE_NOT_FOUND")
	}
	matches := []string{}
	_ = filepath.WalkDir(filepath.Join(workspaceRoot, "cases"), func(file string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if entry.IsDir() && entry.Name() == candidateID {
			rel, err := filepath.Rel(workspaceRoot, file)
			if err != nil {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			if hasPathSegment(relSlash, baselineCandidatesDir) {
				candidate := path.Join(relSlash, "candidate.json")
				if _, statErr := os.Stat(filepath.Join(workspaceRoot, filepath.FromSlash(candidate))); statErr == nil {
					matches = append(matches, candidate)
				}
			}
			return filepath.SkipDir
		}
		return nil
	})
	if len(matches) == 0 {
		return "", errors.New("CASE_BASELINE_CANDIDATE_NOT_FOUND")
	}
	if len(matches) > 1 {
		return "", errors.New("CASE_BASELINE_CANDIDATE_AMBIGUOUS")
	}
	return matches[0], nil
}

// ListCaseBaselines returns candidate manifests with a comparison summary
// against the current formal baseline variant for their render profile.
func (o *Orchestrator) ListCaseBaselines(ctx context.Context, workspace, original string) ([]BaselineCandidateListEntry, error) {
	w, root, err := o.caseRoot(ctx, workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	casePath := ""
	if strings.TrimSpace(original) != "" {
		casePath, err = NormalizeCasePath(w.Root, original)
		if err != nil {
			return nil, err
		}
		if _, err := root.Stat(filepath.FromSlash(casePath)); err != nil {
			return nil, err
		}
	}
	manifests := []string{}
	_ = filepath.WalkDir(filepath.Join(w.Root, "cases"), func(file string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if !entry.IsDir() || entry.Name() != baselineCandidatesDir {
			return nil
		}
		relBase, err := filepath.Rel(w.Root, file)
		if err != nil {
			return filepath.SkipDir
		}
		relBaseSlash := filepath.ToSlash(relBase)
		if casePath != "" && relBaseSlash != path.Join(path.Dir(casePath), baselineCandidatesDir) {
			return filepath.SkipDir
		}
		entries, err := os.ReadDir(file)
		if err != nil {
			return filepath.SkipDir
		}
		for _, item := range entries {
			if item.IsDir() {
				manifest := path.Join(relBaseSlash, item.Name(), "candidate.json")
				if _, statErr := os.Stat(filepath.Join(w.Root, filepath.FromSlash(manifest))); statErr == nil {
					manifests = append(manifests, manifest)
				}
			}
		}
		return filepath.SkipDir
	})
	sort.Strings(manifests)
	result := make([]BaselineCandidateListEntry, 0, len(manifests))
	for _, manifest := range manifests {
		candidate, imageBytes, err := readBaselineCandidate(root, manifest, casePath)
		if errors.Is(err, errBaselineCaseMismatch) {
			continue
		}
		if err != nil {
			return nil, err
		}
		diff := computeCandidateDiff(w.Root, candidate, imageBytes)
		result = append(result, BaselineCandidateListEntry{
			BaselineCandidate: candidate, ImagePath: path.Join(candidate.DirPath(), candidate.Image), Diff: diff,
		})
	}
	return result, nil
}

func computeCandidateDiff(workspaceRoot string, candidate BaselineCandidate, imageBytes []byte) BaselineDiffSummary {
	summary := BaselineDiffSummary{
		State:           "baseline_missing",
		BaselineDir:     candidate.BaselineDir,
		CandidateSHA256: candidate.SHA256,
		Summary:         "no formal baseline manifest exists for this render profile",
	}
	manifestRelative := path.Join(candidate.BaselineDir, "baseline.json")
	manifestPath := filepath.Join(workspaceRoot, filepath.FromSlash(manifestRelative))
	rawManifest, err := os.ReadFile(manifestPath)
	if err != nil {
		return summary
	}
	summary.BaselineManifest = manifestRelative
	var manifest baselineManifest
	if json.Unmarshal(rawManifest, &manifest) != nil || len(manifest.Variants) == 0 {
		summary.State = "baseline_invalid"
		summary.Summary = "formal baseline manifest is unreadable or has no variants"
		return summary
	}
	profileKey := candidate.ProfileKey
	file, ok := manifest.Variants[profileKey]
	if !ok {
		summary.State = "profile_missing"
		summary.Summary = "formal baseline has no variant for the candidate render profile"
		return summary
	}
	summary.Variant = profileKey
	imageRelative, err := casepkg.BaselineVariantPath(candidate.BaselineDir, file)
	if err != nil {
		summary.State = "baseline_invalid"
		summary.Summary = err.Error()
		return summary
	}
	summary.ExistingImage = imageRelative
	existing, err := os.ReadFile(filepath.Join(workspaceRoot, filepath.FromSlash(imageRelative)))
	if err != nil {
		summary.State = "baseline_file_missing"
		summary.Summary = "formal baseline variant file is missing"
		return summary
	}
	sum := sha256.Sum256(existing)
	summary.ExistingSHA256 = hex.EncodeToString(sum[:])
	existingDecoded, _, err := image.Decode(bytes.NewReader(existing))
	if err != nil {
		summary.State = "baseline_image_invalid"
		summary.Summary = "existing baseline image cannot be decoded"
		return summary
	}
	candidateDecoded, _, err := image.Decode(bytes.NewReader(imageBytes))
	if err != nil {
		summary.State = "candidate_image_invalid"
		summary.Summary = "candidate image cannot be decoded"
		return summary
	}
	existingBounds, candidateBounds := existingDecoded.Bounds(), candidateDecoded.Bounds()
	summary.WidthDelta = candidateBounds.Dx() - existingBounds.Dx()
	summary.HeightDelta = candidateBounds.Dy() - existingBounds.Dy()
	if summary.ExistingSHA256 == summary.CandidateSHA256 {
		summary.State = "identical"
		summary.SameBytes = true
		summary.Summary = "candidate bytes match the current formal baseline variant"
		return summary
	}
	diffPixels, total := compareDecodedPixels(existingDecoded, candidateDecoded, nil)
	summary.State = "different"
	summary.DiffPixels = diffPixels
	if total > 0 {
		summary.DiffRatio = float64(diffPixels) / float64(total)
		summary.DiffPercentage = summary.DiffRatio * 100
	}
	if summary.WidthDelta != 0 || summary.HeightDelta != 0 {
		summary.State = "dimension_changed"
		summary.Summary = fmt.Sprintf("dimensions differ by %+dx%+d px", summary.WidthDelta, summary.HeightDelta)
		return summary
	}
	summary.Summary = fmt.Sprintf("images differ by %.2f%% of pixels", summary.DiffPercentage)
	return summary
}

func compareDecodedPixels(left, right image.Image, margins []float64) (int, int) {
	leftBounds := stabilityRegion(left.Bounds(), margins)
	rightBounds := stabilityRegion(right.Bounds(), margins)
	if leftBounds.Empty() || rightBounds.Empty() {
		return 0, 0
	}
	width := min(leftBounds.Dx(), rightBounds.Dx())
	height := min(leftBounds.Dy(), rightBounds.Dy())
	total := max(leftBounds.Dx()*leftBounds.Dy(), rightBounds.Dx()*rightBounds.Dy())
	if total == 0 {
		return 0, 0
	}
	differing := absInt(leftBounds.Dx()*leftBounds.Dy() - rightBounds.Dx()*rightBounds.Dy())
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			lr, lg, lb, la := left.At(leftBounds.Min.X+x, leftBounds.Min.Y+y).RGBA()
			rr, rg, rb, ra := right.At(rightBounds.Min.X+x, rightBounds.Min.Y+y).RGBA()
			if absInt(int(lr>>8)-int(rr>>8)) > 16 ||
				absInt(int(lg>>8)-int(rg>>8)) > 16 ||
				absInt(int(lb>>8)-int(rb>>8)) > 16 ||
				absInt(int(la>>8)-int(ra>>8)) > 16 {
				differing++
			}
		}
	}
	return differing, total
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

func decisionCandidate(root *os.Root, original, candidateID string) (BaselineCandidate, []byte, error) {
	var casePath string
	var err error
	if strings.TrimSpace(original) != "" {
		casePath, err = NormalizeCasePath(root.Name(), original)
		if err != nil {
			return BaselineCandidate{}, nil, err
		}
	}
	manifest, err := findCandidateByID(root.Name(), casePath, candidateID)
	if err != nil {
		return BaselineCandidate{}, nil, err
	}
	return readBaselineCandidate(root, manifest, casePath)
}

func confirmBaselineSource(workspaceRoot string, candidate *BaselineCandidate) error {
	source := &candidate.Source
	// Legacy candidates derived the platform from the first device. Only
	// the original attempt can establish which profile was actually seen.
	if source.Platform == "" {
		sample, err := readBaselineSample(workspaceRoot, candidate.CasePath, source.RunID, source.CellID, source.Attempt, source.Step)
		if err != nil {
			return fmt.Errorf("CASE_BASELINE_PLATFORM_UNCONFIRMED: %w", err)
		}
		if source.DeviceID != sample.source.DeviceID || source.CaseID != sample.source.CaseID ||
			source.Screenshot != sample.source.Screenshot || source.Tree != sample.source.Tree {
			return errBaselineCaseMismatch
		}
		source.AppID, source.Platform = sample.source.AppID, sample.source.Platform
	}
	if candidate.Profile["platform"] != source.Platform || !strings.HasPrefix(candidate.ProfileKey, source.Platform+"-") {
		return errors.New("CASE_BASELINE_PLATFORM_MISMATCH")
	}
	pkg, found, err := caseManifestForEntry(workspaceRoot, candidate.CasePath)
	if err != nil {
		return err
	}
	if found && source.AppID != "" && pkg.App.ID != source.AppID {
		return errors.New("CASE_BASELINE_APP_MISMATCH")
	}
	return nil
}

func (o *Orchestrator) ApproveCaseBaseline(ctx context.Context, workspace, original, candidateID string, replace bool, targetBaselineRef ...string) (BaselineCandidate, error) {
	root, closeRoot, err := o.baselineWriteRoot(ctx, workspace)
	if err != nil {
		return BaselineCandidate{}, err
	}
	defer closeRoot()
	candidate, imageBytes, err := decisionCandidate(root, original, candidateID)
	if err != nil {
		return BaselineCandidate{}, err
	}
	if candidate.Status == baselineCandidateRejected {
		return BaselineCandidate{}, errors.New("CASE_BASELINE_CANDIDATE_REJECTED")
	}
	requestedRef := ""
	if len(targetBaselineRef) > 0 {
		requestedRef = targetBaselineRef[0]
	}
	if err := confirmBaselineSource(root.Name(), &candidate); err != nil {
		return BaselineCandidate{}, err
	}
	baselineRef, baselineKind, baselineDir, err := resolveCaptureBaselineRef(root.Name(), candidate.CasePath, candidate.BaselineRef, requestedRef)
	if err != nil {
		return BaselineCandidate{}, err
	}
	if strings.TrimSpace(requestedRef) == "" && baselineDir != candidate.BaselineDir {
		return BaselineCandidate{}, errors.New("CASE_BASELINE_REF_INVALID")
	}
	manifestRelative := path.Join(baselineDir, "baseline.json")
	manifest := baselineManifest{
		SchemaVersion: baselineManifestVersion,
		Status:        "approved",
		Variants:      map[string]string{},
		Profiles:      map[string]any{},
		Provenance:    map[string]any{},
	}
	if existing, readErr := root.ReadFile(filepath.FromSlash(manifestRelative)); readErr == nil {
		if err := json.Unmarshal(existing, &manifest); err != nil {
			return BaselineCandidate{}, errors.New("BASELINE_MANIFEST_INVALID:" + path.Base(baselineDir))
		}
		if manifest.Status != "" && strings.ToLower(strings.TrimSpace(manifest.Status)) != "approved" {
			return BaselineCandidate{}, errors.New("BASELINE_MANIFEST_UNPUBLISHED:" + path.Base(baselineDir))
		}
	} else if !errors.Is(readErr, fs.ErrNotExist) {
		return BaselineCandidate{}, readErr
	}
	if manifest.Variants == nil {
		manifest.Variants = map[string]string{}
	}
	if manifest.Profiles == nil {
		manifest.Profiles = map[string]any{}
	}
	if manifest.Provenance == nil {
		manifest.Provenance = map[string]any{}
	}
	profileKey := candidate.ProfileKey
	targetImageName := profileKey + ".png"
	replacedBackup := ""
	if existingFile, exists := manifest.Variants[profileKey]; exists {
		if !replace {
			return BaselineCandidate{}, errors.New("BASELINE_VARIANT_EXISTS:" + profileKey)
		}
		targetImageName = existingFile
		existingPath, err := casepkg.BaselineVariantPath(baselineDir, existingFile)
		if err != nil {
			return BaselineCandidate{}, err
		}
		if existingBytes, readErr := root.ReadFile(filepath.FromSlash(existingPath)); readErr == nil {
			label := time.Now().UTC().Format("20060102T150405.000000000Z")
			backupRelative := path.Join(candidate.DirPath(), "_backups", fmt.Sprintf("%s.%s.png", label, profileKey))
			if err := writeCaseFile(root, backupRelative, existingBytes); err != nil {
				return BaselineCandidate{}, err
			}
			replacedBackup = backupRelative
		} else if !errors.Is(readErr, fs.ErrNotExist) {
			return BaselineCandidate{}, readErr
		}
	}
	imageRelative, err := casepkg.BaselineVariantPath(baselineDir, targetImageName)
	if err != nil {
		return BaselineCandidate{}, err
	}
	if err := writeCaseFile(root, imageRelative, imageBytes); err != nil {
		return BaselineCandidate{}, err
	}
	manifest.SchemaVersion = baselineManifestVersion
	manifest.Status = "approved"
	manifest.Variants[profileKey] = targetImageName
	manifest.Profiles[profileKey] = candidate.Profile
	capturedAt := candidate.CapturedAt
	if capturedAt == "" {
		capturedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	approvedAt := time.Now().UTC().Format(time.RFC3339Nano)
	manifest.Provenance[profileKey] = map[string]any{
		"appId":           candidate.Source.AppID,
		"casePath":        candidate.CasePath,
		"runId":           candidate.Source.RunID,
		"cellId":          candidate.Source.CellID,
		"deviceId":        candidate.Source.DeviceID,
		"attempt":         candidate.Source.Attempt,
		"step":            candidate.Source.Step,
		"sha256":          candidate.SHA256,
		"capturedAt":      capturedAt,
		"approvedAt":      approvedAt,
		"sourceCandidate": candidate.CandidateID,
		"status":          "reviewed/approved",
		"baselineRef":     baselineRef,
		"baselineKind":    baselineKind,
	}
	if len(candidate.Facts) != 0 {
		if prov, ok := manifest.Provenance[profileKey].(map[string]any); ok {
			prov["facts"] = candidate.Facts
		}
	}
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return BaselineCandidate{}, err
	}
	if err := writeCaseFile(root, manifestRelative, append(manifestJSON, '\n')); err != nil {
		return BaselineCandidate{}, err
	}
	if err := registerBaselineInCaseManifest(root, baselineDir, &manifest); err != nil {
		return BaselineCandidate{}, err
	}
	candidate.BaselineRef, candidate.BaselineKind, candidate.BaselineDir = baselineRef, baselineKind, baselineDir
	candidate.Status = baselineCandidateApproved
	candidate.ApprovedAt = approvedAt
	candidate.SourceCandidate = candidate.CandidateID
	candidate.ReplacedBackup = replacedBackup
	candidate.Published = &BaselineCandidatePublished{
		ManifestPath:   manifestRelative,
		ImagePath:      imageRelative,
		Variant:        profileKey,
		Replaced:       replacedBackup != "",
		ReplacedBackup: replacedBackup,
	}
	candidateJSON, err := json.MarshalIndent(candidate, "", "  ")
	if err != nil {
		return BaselineCandidate{}, err
	}
	if err := writeCaseFile(root, candidate.ManifestPath(), append(candidateJSON, '\n')); err != nil {
		return BaselineCandidate{}, err
	}
	return candidate, nil
}

// registerBaselineInCaseManifest records published baseline files in the owning
// case package manifest so catalog packaging and run input snapshots include
// them. Candidate directories and backup files are never registered.
func registerBaselineInCaseManifest(root *os.Root, baselineDir string, manifest *baselineManifest) error {
	cleanDir := path.Clean(baselineDir)
	if strings.Contains(cleanDir, baselineCandidatesDir) {
		return errors.New("CASE_BASELINE_REF_INVALID")
	}
	dir := cleanDir
	for {
		manifestPath := path.Join(dir, casepkg.ManifestName)
		if raw, err := root.ReadFile(filepath.FromSlash(manifestPath)); err == nil {
			var pkgManifest casepkg.Manifest
			if jsonErr := json.Unmarshal(raw, &pkgManifest); jsonErr != nil {
				return jsonErr
			}
			wanted := map[string]bool{path.Join(cleanDir, "baseline.json"): true}
			for _, file := range manifest.Variants {
				variant, err := casepkg.BaselineVariantPath(cleanDir, file)
				if err != nil {
					return err
				}
				wanted[variant] = true
			}
			kept := make([]casepkg.File, 0, len(pkgManifest.Files)+len(wanted))
			for _, item := range pkgManifest.Files {
				target := filepath.ToSlash(filepath.Join(item.Target))
				if strings.Contains(target, "/"+baselineCandidatesDir+"/") {
					continue
				}
				// Update or keep existing baseline entries under this directory.
				if wanted[target] {
					delete(wanted, target)
					item.Kind = casepkg.KindBaseline
				}
				kept = append(kept, item)
			}
			added := make([]casepkg.File, 0, len(wanted))
			for target := range wanted {
				rel, err := filepath.Rel(filepath.FromSlash(dir), filepath.FromSlash(target))
				if err != nil {
					return err
				}
				added = append(added, casepkg.File{
					Path:   filepath.ToSlash(rel),
					Target: target,
					Kind:   casepkg.KindBaseline,
				})
			}
			sort.Slice(added, func(i, j int) bool { return added[i].Path < added[j].Path })
			pkgManifest.Files = append(kept, added...)
			if err := casepkg.ValidateManifest(pkgManifest); err != nil {
				return err
			}
			updated, err := json.MarshalIndent(pkgManifest, "", "  ")
			if err != nil {
				return err
			}
			return writeCaseFile(root, manifestPath, append(updated, '\n'))
		}
		if dir == "cases" || dir == "." || !strings.Contains(dir, "/") {
			return nil
		}
		dir = path.Dir(dir)
	}
}

func (o *Orchestrator) RejectCaseBaseline(ctx context.Context, workspace, original, candidateID, reason string) (BaselineCandidate, error) {
	root, closeRoot, err := o.baselineWriteRoot(ctx, workspace)
	if err != nil {
		return BaselineCandidate{}, err
	}
	defer closeRoot()
	candidate, _, err := decisionCandidate(root, original, candidateID)
	if err != nil {
		return BaselineCandidate{}, err
	}
	// Rejection keeps the candidate directory and metadata as an audit record.
	candidate.Status = baselineCandidateRejected
	candidate.RejectedAt = time.Now().UTC().Format(time.RFC3339Nano)
	candidate.RejectionReason = strings.TrimSpace(reason)
	candidateJSON, err := json.MarshalIndent(candidate, "", "  ")
	if err != nil {
		return BaselineCandidate{}, err
	}
	if err := writeCaseFile(root, candidate.ManifestPath(), append(candidateJSON, '\n')); err != nil {
		return BaselineCandidate{}, err
	}
	return candidate, nil
}
