package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/model"
	"github.com/vilox-io/vilox/engine/internal/redact"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/store"
)

// ReviewRun evaluates archived evidence independently of the original run.
// The request selects steps, never arbitrary paths or live device observations.
func (o *Orchestrator) ReviewRun(ctx context.Context, workspace string, request contracts.RunReviewRequest) (contracts.RunReviewResult, error) {
	result := contracts.RunReviewResult{Current: request.Current, Reference: request.Reference, Status: "unverified",
		ReviewID: store.ID("review"), ReviewedAt: store.Now(), Expectation: redact.RedactText(request.Expectation),
		Direct: request.Direct, UseArchivedReference: request.UseArchivedReference}
	if strings.TrimSpace(request.Expectation) == "" {
		return result, errors.New("REVIEW_EXPECTATION_REQUIRED")
	}
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return result, err
	}
	if redact.SensitiveText(request.Expectation) {
		return result, errors.New("AGENT_CHECK_EXPECTATION_SENSITIVE")
	}
	if o.Model == nil || o.Evidence == nil {
		result.Explanation = "MODEL_GATEWAY_UNAVAILABLE"
		return result, nil
	}
	var refs []model.ReviewReference
	defer func() {
		for _, ref := range refs {
			o.Evidence.Delete(ref.EvidenceID)
		}
	}()
	addFrame := func(role string, frame contracts.RunReviewFrame) error {
		sample, err := archivedReviewFrame(w.Root, frame, role == "current" && request.UseArchivedReference)
		if err != nil {
			return err
		}
		for _, input := range []struct {
			kind string
			data []byte
		}{{"screenshot", sample.image}, {"tree", sample.tree}} {
			item, err := o.Evidence.Put(ctx, workspace, input.kind, input.data)
			if err != nil {
				return err
			}
			refs = append(refs, model.ReviewReference{Role: role, EvidenceID: item.EvidenceID})
		}
		if len(sample.reference) > 0 {
			item, err := o.Evidence.Put(ctx, workspace, "screenshot", sample.reference)
			if err != nil {
				return err
			}
			refs = append(refs, model.ReviewReference{Role: "reference", EvidenceID: item.EvidenceID})
		}
		return nil
	}
	goal := "Evaluate the archived CURRENT screenshot against this fixed expectation: "
	err = addFrame("current", request.Current)
	if request.UseArchivedReference {
		goal = "Judge CURRENT against its saved case REFERENCE. Cite both screenshots. Fixed expectation: "
	}
	if err == nil && request.Reference.RunID != "" {
		if request.Current == request.Reference {
			return result, errors.New("REVIEW_REFERENCE_EQUALS_CURRENT")
		}
		err = addFrame("reference", request.Reference)
		goal = "Judge CURRENT with REFERENCE as comparison. Do not infer chronology from roles. Cite both screenshots. Fixed expectation: "
	}
	if err != nil {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			result.Explanation = "REVIEW_EVIDENCE_MISSING"
		case errors.Is(err, errReviewFrameUnavailable):
			result.Explanation = err.Error()
		default:
			return result, err
		}
		return result, nil
	}
	config, err := o.Model.Start(ctx, workspace, model.VisionCapability)
	if err != nil {
		result.Explanation = modelUnavailableCode(err)
		return result, nil
	}
	result.Model = config.Model
	ctx = model.WithCallRecorder(ctx, func(record map[string]any) {
		input, _ := record["inputTokens"].(int64)
		output, _ := record["outputTokens"].(int64)
		result.InputTokens += input
		result.OutputTokens += output
		if name, ok := record["model"].(string); ok && name != result.Model {
			result.Model += " → " + name
		}
	})
	span := model.ReviewSpan{OnStart: ctx.Err}
	var decision map[string]any
	if request.Direct {
		decision, err = o.Model.Review(ctx, workspace, result.ReviewID, config, refs, goal+request.Expectation, &span)
	} else {
		decision, err = o.Model.Assess(ctx, workspace, result.ReviewID, config, refs, request.Expectation, nil, &span, &result.Details)
	}
	if !span.Started.IsZero() {
		result.DurationMs = span.Finished.Sub(span.Started).Milliseconds()
	}
	if err != nil {
		if code, ok := modelReviewUnavailableCode(err); ok {
			result.Explanation = code
			var rejection *model.ProviderRejection
			if errors.As(err, &rejection) {
				result.Explanation = fmt.Sprintf("%s (HTTP %d)", code, rejection.Status)
			}
			return result, saveStepReview(w.Root, result)
		}
		return result, err
	}
	result.Status, _ = decision["status"].(string)
	result.Explanation, _ = decision["publicExplanation"].(string)
	return result, saveStepReview(w.Root, result)
}

var errReviewFrameUnavailable = errors.New("REVIEW_FRAME_UNAVAILABLE")

type archivedReview struct {
	image, tree, reference []byte
	review                 *rundir.Review
	casePath               string
}

func (o *Orchestrator) UpdateReference(ctx context.Context, workspace string, frame contracts.RunReviewFrame, version string) (string, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return "", err
	}
	sample, err := archivedReviewFrame(w.Root, frame, false)
	if err != nil {
		return "", err
	}
	r := sample.review
	if r == nil || r.ReferenceKey == "" || version != r.ReferenceVersion {
		return "", errors.New("CASE_REFERENCE_STEP_INVALID")
	}
	var target string
	err = o.WorkspaceExclusive(workspace, func() error {
		var updateErr error
		target, _, updateErr = casepkg.SaveReference(ctx, w.Root, sample.casePath, r.ReferenceKey, r.ReferencePlatform, version, sample.image)
		return updateErr
	})
	return target, err
}

func reviewAttempt(workspaceRoot string, frame contracts.RunReviewFrame) (*os.Root, rundir.CellResult, error) {
	run, err := rundir.Open(workspaceRoot, frame.RunID)
	if err != nil {
		return nil, rundir.CellResult{}, err
	}
	if !rundir.Terminal(run.Record().Status) {
		return nil, rundir.CellResult{}, errors.New("REVIEW_RUN_NOT_FINISHED")
	}
	cell, err := selectAttempt(run, frame.CellID, int(frame.Attempt))
	if err != nil {
		return nil, rundir.CellResult{}, err
	}
	dir := rundir.AttemptPath(cell.CaseID, cell.DeviceID, cell.Attempt)
	root, err := os.OpenRoot(workspaceRoot)
	if err != nil {
		return nil, rundir.CellResult{}, err
	}
	defer root.Close()
	attempt, err := root.OpenRoot(filepath.Join("runs", frame.RunID, dir))
	if err != nil {
		return nil, rundir.CellResult{}, err
	}
	return attempt, cell, nil
}

func archivedReviewFrame(workspaceRoot string, frame contracts.RunReviewFrame, includeReference bool) (archivedReview, error) {
	var empty archivedReview
	attempt, cell, err := reviewAttempt(workspaceRoot, frame)
	if err != nil {
		return empty, err
	}
	dir := rundir.AttemptPath(cell.CaseID, cell.DeviceID, cell.Attempt)
	defer attempt.Close()
	raw, err := attempt.ReadFile("steps.jsonl")
	if err != nil {
		return empty, err
	}
	steps, err := decodeSteps(raw)
	if err != nil {
		return empty, err
	}
	for _, step := range steps {
		if step.Attempt != cell.Attempt || int64(step.Index) != frame.Step {
			continue
		}
		imageName := fmt.Sprintf("step-%03d.jpg", step.Index)
		if step.Review != nil && step.Review.ReferenceKey != "" && filepath.Ext(step.Screenshot) == ".png" {
			imageName = fmt.Sprintf("step-%03d.png", step.Index)
		}
		treeName := fmt.Sprintf("tree-%03d.json", step.Index)
		if step.Screenshot != filepath.Join(dir, imageName) || step.Tree != filepath.Join(dir, treeName) {
			return empty, fmt.Errorf("%w: matching screenshot and tree required", errReviewFrameUnavailable)
		}
		data, err := attempt.ReadFile(treeName)
		if err != nil {
			return empty, err
		}
		var tree archivedStepTree
		if json.Unmarshal(data, &tree) != nil || reviewScreenBlocked(tree.Projection, tree.Tree, tree.TreeComplete) {
			return empty, fmt.Errorf("%w: protected or incomplete observation", errReviewFrameUnavailable)
		}
		image, err := attempt.ReadFile(imageName)
		if err != nil {
			return empty, err
		}
		nodes, err := json.Marshal(tree.Tree)
		if err != nil {
			return empty, err
		}
		sample := archivedReview{image: image, tree: nodes, review: step.Review, casePath: cell.CasePath}
		if includeReference {
			name := fmt.Sprintf("reference-%03d.png", step.Index)
			if step.Review == nil || step.Review.ReferenceImage != filepath.Join(dir, name) {
				return empty, fmt.Errorf("%w: no archived reference", errReviewFrameUnavailable)
			}
			sample.reference, err = attempt.ReadFile(name)
		}
		return sample, err
	}
	return empty, errors.New("REVIEW_STEP_NOT_FOUND")
}

// Store each independent review beside its originating attempt. Archive cleanup
// removes the review and its inputs together. No result.json is rewritten.
func saveStepReview(root string, result contracts.RunReviewResult) error {
	unlock := rundir.LockRunManagement(root)
	defer unlock()
	attempt, _, err := reviewAttempt(root, result.Current)
	if err != nil {
		return err
	}
	defer attempt.Close()
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("review-%03d-%s.json", result.Current.Step, result.ReviewID)
	f, err := attempt.OpenFile(name+".tmp", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer attempt.Remove(name + ".tmp")
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return attempt.Rename(name+".tmp", name)
}

func (o *Orchestrator) StepReviews(ctx context.Context, workspace string, frame contracts.RunReviewFrame) ([]contracts.RunReviewResult, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return nil, err
	}
	attempt, _, err := reviewAttempt(w.Root, frame)
	if err != nil {
		return nil, err
	}
	defer attempt.Close()
	names, err := fs.Glob(attempt.FS(), fmt.Sprintf("review-%03d-review_*.json", frame.Step))
	if err != nil {
		return nil, err
	}
	results := make([]contracts.RunReviewResult, 0, len(names))
	for _, name := range names {
		raw, err := attempt.ReadFile(name)
		if err != nil {
			return nil, err
		}
		var result contracts.RunReviewResult
		if json.Unmarshal(raw, &result) != nil || result.Current != frame || name != fmt.Sprintf("review-%03d-%s.json", frame.Step, result.ReviewID) {
			return nil, errors.New("REVIEW_RECORD_INVALID")
		}
		results = append(results, result)
	}
	slices.SortFunc(results, func(a, b contracts.RunReviewResult) int { return strings.Compare(b.ReviewedAt, a.ReviewedAt) })
	return results, nil
}
