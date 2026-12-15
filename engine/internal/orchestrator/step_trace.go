package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"log/slog"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authority"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/store"
)

// stepOutcome is what one authored operation contributes to steps.jsonl.
// Value is returned to the worker unchanged; the rest is reporting metadata.
type stepOutcome struct {
	Review      *rundir.Review
	Value       any
	Assertion   *rundir.Assertion
	Target      string
	Err         error
	Observation *contracts.Observation
	// CheckedUIObservation is the validated observation that satisfied a
	// check.ui assertion. Unlike Observation, it does not replace the normal
	// post-operation evidence capture; it only identifies the assertion input
	// when that capture cannot write a tree.
	CheckedUIObservation *contracts.Observation
	AttachmentType       string
}

type attemptFailure struct {
	code      string
	explained bool
}

// stepIndexedError exposes the durable steps.jsonl index of an operation
// failure without changing the operation's canonical code, message or outcome
// data. Errors that never reached the trace must not carry this index.
type stepIndexedError struct {
	err       error
	stepIndex int
}

func (e stepIndexedError) Error() string { return e.err.Error() }
func (e stepIndexedError) Unwrap() error { return e.err }
func (e stepIndexedError) StepIndex() int {
	return e.stepIndex
}

// beginStep reserves the next step index. Steps are recorded even when the
// operation fails, so a failed run always names the step that failed.
func (c *cellRun) beginStep() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextStep++
	return c.nextStep
}

func (c *cellRun) recordStep(ctx context.Context, index int, operation string, started time.Time, outcome stepOutcome) error {
	status := rundir.StatusPassed
	message := ""
	if outcome.Err != nil {
		status = rundir.StatusFailed
		message = outcome.Err.Error()
	}
	step := rundir.Step{
		Review:         outcome.Review,
		Index:          index,
		Action:         operation,
		Target:         outcome.Target,
		StartedAt:      started.UTC().Format(time.RFC3339Nano),
		Status:         status,
		Error:          message,
		Assertion:      outcome.Assertion,
		AttachmentType: outcome.AttachmentType,
	}
	step.DurationMs = time.Since(started).Milliseconds()
	if status == rundir.StatusFailed || outcome.Assertion != nil {
		operationMs := step.DurationMs
		c.saveStepEvidence(ctx, &step, outcome)
		step.DurationMs = time.Since(started).Milliseconds()
		step.EvidenceTiming.DurationMs = step.DurationMs - operationMs
	}
	if err := c.cell.Step(step); err != nil {
		c.cell.MarkEvidenceIncomplete()
		slog.Error("write run step", "runId", c.runID, "caseId", c.cell.CaseID(), "deviceId", c.device.DeviceID, "error", err)
		return err
	}
	defer c.publishTrace("steps")
	if status == rundir.StatusFailed {
		c.recordFailure(index, outcome)
		return stepIndexedError{err: outcome.Err, stepIndex: index}
	}
	c.explainRejectedFailure(outcome.Assertion)
	return nil
}

func (c *cellRun) recordFailure(index int, outcome stepOutcome) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failures[index] = attemptFailure{
		code: operationFailure(outcome.Err),
	}
}

func (c *cellRun) failure(index int) (attemptFailure, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	failure, ok := c.failures[index]
	return failure, ok
}

func (c *cellRun) explainRejectedFailure(assertion *rundir.Assertion) {
	if assertion == nil || assertion.Kind != "rejection" || assertion.RejectedStep == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	failure, ok := c.failures[assertion.RejectedStep]
	if !ok {
		return
	}
	failure.explained = true
	c.failures[assertion.RejectedStep] = failure
}

func (c *cellRun) stepVerdict(status, reason string) (string, string, int) {
	if status != rundir.StatusPassed && status != rundir.StatusFailed {
		return status, reason, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	failedStep := 0
	for index, failure := range c.failures {
		// Only a failure the author confirmed through expect.rejection is
		// explained. Any other operation failure the script caught and dropped
		// must not pass the cell. Framework probing never enters c.failures.
		if failure.explained {
			continue
		}
		if failedStep == 0 || index < failedStep {
			failedStep = index
		}
	}
	if status == rundir.StatusPassed && failedStep != 0 {
		return rundir.StatusFailed, c.failures[failedStep].code, failedStep
	}
	return status, reason, failedStep
}

// Save both artifacts independently. If a new capture failed, the validated
// assertion tree remains useful and the missing screenshot stays explicit.
func (c *cellRun) saveStepEvidence(ctx context.Context, step *rundir.Step, outcome stepOutcome) {
	step.EvidenceTiming = &rundir.StepEvidenceTiming{Source: "postOperation"}
	var observation providers.RawObservation
	var captureErr, shotErr, treeErr error
	if original := outcome.Observation; original != nil {
		step.EvidenceTiming.Source = "operation"
		observation = providers.RawObservation{Projection: original.Projection, AppContext: original.AppContext, Viewport: original.Viewport, Tree: original.Tree}
		if original.ScreenshotRef != "" {
			observation.Screenshot, _, shotErr = c.o.Evidence.ReadOwned(ctx, original.ScreenshotRef, c.workspaceID)
		}
	} else {
		observation, captureErr = c.captureStepEvidence(ctx)
	}
	if captureErr != nil && outcome.CheckedUIObservation != nil {
		step.EvidenceTiming.Source = "checkedTree"
		checked := outcome.CheckedUIObservation
		observation = providers.RawObservation{Projection: checked.Projection, AppContext: checked.AppContext, Viewport: checked.Viewport, Tree: checked.Tree}
	}
	if shotErr == nil {
		step.Screenshot, shotErr = c.writeStepScreenshot(step.Index, observation.Screenshot)
	}
	step.Tree, treeErr = c.writeStepTree(step.Index, observation.Projection, observation.AppContext, observation.Viewport, observation.Tree)
	if err := errors.Join(captureErr, shotErr, treeErr); err != nil {
		step.EvidenceError = err.Error()
	}
}

func (c *cellRun) captureStepEvidence(ctx context.Context) (providers.RawObservation, error) {
	captureCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	started := time.Now()
	observation, err := c.provider.Observe(captureCtx, c.device, contracts.ObserveCombined, providers.CaptureOptions{})
	c.recordObservationTiming(contracts.ObserveCombined, started)
	if err != nil {
		return providers.RawObservation{}, err
	}
	if err := providers.ValidateObservation(observation, c.device); err != nil {
		return providers.RawObservation{}, err
	}
	// The run-owned device cannot be observed live, so this validated frame is
	// also the latest evidence a viewer may see. Keep the raw bytes: the tree
	// coordinates belong to this exact screenshot, not a downscaled copy.
	if len(observation.Screenshot) != 0 || len(observation.Tree) != 0 {
		c.o.putRunObservation(c.device.DeviceID, authority.RunObservation{
			Screenshot:    append([]byte(nil), observation.Screenshot...),
			Tree:          append([]contracts.UINode(nil), observation.Tree...),
			AppID:         observation.AppContext,
			CapturedAt:    time.Now().UTC().Format(time.RFC3339Nano),
			ObservationID: store.ID("obs"),
			RunID:         c.runID,
			CasePath:      c.casePath,
			CaseID:        c.cell.CaseID(),
		})
	}
	return observation, nil
}

func (c *cellRun) writeStepScreenshot(index int, pixels []byte) (string, error) {
	if len(pixels) == 0 {
		return "", errors.New("screenshot missing")
	}
	encoded, err := screenshotJPEG(pixels)
	if err != nil {
		return "", fmt.Errorf("screenshot invalid: %v", err)
	}
	path, err := c.cell.File(fmt.Sprintf("step-%03d.jpg", index), encoded)
	if err != nil {
		return "", fmt.Errorf("screenshot write failed: %v", err)
	}
	return path, nil
}

func (c *cellRun) writeStepTree(index int, projection contracts.ObservationProjection, app string, viewport map[string]any, nodes []contracts.UINode) (string, error) {
	if len(nodes) == 0 {
		return "", errors.New("interface tree missing")
	}
	raw, err := json.MarshalIndent(map[string]any{
		"projection": projection,
		"appContext": app,
		"viewport":   viewport,
		"tree":       nodes,
	}, "", "  ")
	if err != nil {
		return "", fmt.Errorf("tree encode failed: %v", err)
	}
	path, err := c.cell.File(fmt.Sprintf("tree-%03d.json", index), append(raw, '\n'))
	if err != nil {
		return "", fmt.Errorf("tree write failed: %v", err)
	}
	return path, nil
}

func screenshotJPEG(raw []byte) ([]byte, error) {
	if len(raw) > 32<<20 {
		return nil, fmt.Errorf("screenshot too large")
	}
	decoded, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		// The executors currently return PNG. Accept JPEG input as-is so an
		// executor that already encodes JPEG does not need a second codec.
		if _, decodeErr := jpeg.Decode(bytes.NewReader(raw)); decodeErr == nil {
			return raw, nil
		}
		return nil, err
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, downscaleScreenshot(decoded), &jpeg.Options{Quality: 82}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Screenshots in run directories are for humans. Cap the long side so a
// 1440x3200 phone frame stays readable without multi-megabyte files.
func downscaleScreenshot(source image.Image) image.Image {
	bounds := source.Bounds()
	long := bounds.Dx()
	if bounds.Dy() > long {
		long = bounds.Dy()
	}
	if long <= 1600 {
		return source
	}
	scale := float64(1600) / float64(long)
	width := int(float64(bounds.Dx()) * scale)
	height := int(float64(bounds.Dy()) * scale)
	target := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		sourceY := bounds.Min.Y + y*bounds.Dy()/height
		for x := 0; x < width; x++ {
			sourceX := bounds.Min.X + x*bounds.Dx()/width
			target.Set(x, y, source.At(sourceX, sourceY))
		}
	}
	return target
}
