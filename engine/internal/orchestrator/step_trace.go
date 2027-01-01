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

	"github.com/vilox-io/vilox-device/errs"
	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

// stepOutcome is what one authored operation contributes to steps.jsonl.
// Value is returned to the worker unchanged; the rest is reporting metadata.
type stepOutcome struct {
	CapabilityBlocked bool
	CapabilityPixels  []byte
	CapabilityFacts   map[string]any
	ReferencePixels   []byte
	Network           *contracts.NetworkTrace
	NativeTarget      *contracts.NativeActTargetInfo
	NativeTiming      *contracts.NativeActTiming
	NativeEffect      string
	InputCaptureSeq   string
	InputSent         bool
	InputPartial      bool
	NativeDiagnostics *contracts.NativeActDiagnostics
	WaitForReadIdle   bool
	NativeAction      string
	Transfers         []rundir.ObservationTransfer
	Review            *rundir.Review
	Value             any
	Assertion         *rundir.Assertion
	Target            string
	Err               error
	Unverified        string
	Observation       *contracts.Observation
	RawObservation    *providers.RawObservation
	// SkipEvidence records an intentional refusal to archive pixels or a tree.
	// The omission is policy-required, so it is not reported as an evidence gap.
	SkipEvidence bool
	// CheckedUIObservation is the validated observation that satisfied a
	// check.ui assertion. Unlike Observation, it does not replace the normal
	// post-operation evidence capture; it only identifies the assertion input
	// when that capture cannot write a tree.
	CheckedUIObservation *contracts.Observation
	AttachmentType       string
}

type attemptFailure struct {
	archived   bool
	blocked    bool
	code       string
	explained  bool
	unverified bool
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
func (c *cellRun) beginStep() (int, time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextStep++
	return c.nextStep, time.Now()
}

func (c *cellRun) recordStep(ctx context.Context, index int, operation string, started time.Time, outcome stepOutcome) error {
	if outcome.Assertion != nil {
		outcome.Assertion.AfterUnknownInput = c.unsettledInput.Load()
	}
	status := rundir.StatusPassed
	message := ""
	if outcome.Err != nil {
		// The case deadline can interrupt an RPC after the write. Attribute
		// the timeout to the case while retaining the underlying input facts.
		cancelled := errors.Is(outcome.Err, context.Canceled) || errors.Is(outcome.Err, context.DeadlineExceeded)
		inputTimeout := outcome.InputSent && (cancelled || errs.HasCode(outcome.Err, "TIMEOUT") || errs.HasCode(outcome.Err, "EXECUTION_TIMEOUT"))
		if errors.Is(c.execution.Err(), context.DeadlineExceeded) && (inputTimeout || cancelled && errs.CodeOf(outcome.Err) == "") {
			outcome.Err = fmt.Errorf("%w: %w", workersup.ErrWorkerTimedOut, outcome.Err)
		}
		status = rundir.StatusFailed
		message = outcome.Err.Error()
		if errors.Is(c.execution.Err(), context.Canceled) {
			status = rundir.StatusCancelled
		}
	} else if outcome.Unverified != "" {
		status = rundir.StatusUnverified
		message = outcome.Unverified
		if errors.Is(c.execution.Err(), context.Canceled) {
			status = rundir.StatusCancelled
		}
	}
	step := rundir.Step{
		Transfers:         outcome.Transfers,
		Review:            outcome.Review,
		Index:             index,
		Action:            operation,
		NativeAction:      outcome.NativeAction,
		Network:           outcome.Network,
		NativeTarget:      outcome.NativeTarget,
		NativeTiming:      outcome.NativeTiming,
		NativeEffect:      outcome.NativeEffect,
		InputCaptureSeq:   outcome.InputCaptureSeq,
		InputPartial:      outcome.InputPartial,
		NativeDiagnostics: outcome.NativeDiagnostics,
		Target:            outcome.Target,
		StartedAt:         started.UTC().Format(time.RFC3339Nano),
		Status:            status,
		Error:             message,
		Assertion:         outcome.Assertion,
		AttachmentType:    outcome.AttachmentType,
	}
	if outcome.NativeEffect != "" || outcome.InputSent {
		step.InputSent = &outcome.InputSent
	}
	finished := time.Now()
	var evidenceErr error
	if !outcome.SkipEvidence && status != rundir.StatusCancelled && (status == rundir.StatusFailed || status == rundir.StatusUnverified || outcome.Assertion != nil) {
		operationMs := finished.Sub(started).Milliseconds()
		evidenceErr = c.saveStepEvidence(ctx, &step, outcome)
		if len(outcome.ReferencePixels) > 0 {
			path, err := c.cell.File(fmt.Sprintf("reference-%03d.png", index), outcome.ReferencePixels)
			evidenceErr = errors.Join(evidenceErr, err)
			step.Review.ReferenceImage = path
		}
		finished = time.Now()
		step.EvidenceTiming.DurationMs = finished.Sub(started).Milliseconds() - operationMs
	}
	if len(outcome.CapabilityPixels) > 0 && status != rundir.StatusCancelled {
		path, err := c.cell.File(fmt.Sprintf("step-%03d.png", index), outcome.CapabilityPixels)
		evidenceErr = errors.Join(evidenceErr, err)
		step.Screenshot = path
		step.EvidenceTiming = &rundir.StepEvidenceTiming{Source: "operation", DurationMs: time.Since(finished).Milliseconds()}
		finished = time.Now()
	}
	if evidenceErr != nil {
		step.EvidenceError = evidenceErr.Error()
	}
	if outcome.CapabilityFacts != nil {
		if step.Facts == nil {
			step.Facts = map[string]any{}
		}
		step.Facts["capability"] = outcome.CapabilityFacts
	}
	step.DurationMs = finished.Sub(started).Milliseconds()
	step.FinishedAt = finished.UTC().Format(time.RFC3339Nano)
	// A missing append cannot change a dispatched input's receipt or erase an
	// assertion failure. Only a persisted step may be referenced by index.
	writeErr := c.cell.Step(step)
	if writeErr != nil {
		c.cell.MarkEvidenceIncomplete()
		slog.Error("write run step", "runId", c.runID, "caseId", c.cell.CaseID(), "deviceId", c.device.DeviceID, "index", index, "error", writeErr)
	} else {
		defer c.publishTrace("steps")
	}
	if status == rundir.StatusFailed {
		c.recordFailure(index, outcome, writeErr == nil)
		if writeErr != nil {
			return outcome.Err
		}
		return stepIndexedError{err: outcome.Err, stepIndex: index}
	}
	if status == rundir.StatusUnverified {
		c.recordUnverified(index, outcome)
		return nil
	}
	// A net.observe result must name a step for subsequent check.value calls.
	if operation == "net.observe" && outcome.Err == nil && writeErr != nil {
		return writeErr
	}
	c.explainRejectedFailure(outcome.Assertion)
	return nil
}

func (c *cellRun) recordFailure(index int, outcome stepOutcome, archived bool) {
	code := operationFailure(outcome.Err)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failures[index] = attemptFailure{
		archived:   archived,
		blocked:    outcome.CapabilityBlocked,
		code:       code,
		unverified: code == "OBSERVATION_WAIT_UNVERIFIED",
	}
}

func (c *cellRun) recordUnverified(index int, outcome stepOutcome) {
	code := errs.CodeOf(errors.New(outcome.Unverified))
	if code == "" {
		code = "ASSERTION_UNVERIFIED"
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failures[index] = attemptFailure{
		code:       code,
		unverified: true,
	}
}

func (c *cellRun) failure(index int) (attemptFailure, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	failure, ok := c.failures[index]
	if !ok || !failure.archived || failure.unverified {
		return attemptFailure{}, false
	}
	return failure, ok
}

func (c *cellRun) explainRejectedFailure(assertion *rundir.Assertion) {
	if assertion == nil || assertion.Kind != "rejection" || assertion.RejectedStep == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	failure, ok := c.failures[assertion.RejectedStep]
	if !ok || failure.unverified {
		return
	}
	failure.explained = true
	c.failures[assertion.RejectedStep] = failure
}

func (c *cellRun) stepVerdict(status, reason string) (string, string, int) {
	// Storage exhaustion blocks further work, but a failure already observed
	// before that interruption still determines the business verdict.
	switch status {
	case rundir.StatusPassed, rundir.StatusFailed, rundir.StatusUnverified, rundir.StatusBlocked:
	default:
		return status, reason, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	failedStep := 0
	unverifiedStep := 0
	for index, failure := range c.failures {
		if failure.unverified {
			if unverifiedStep == 0 || index < unverifiedStep {
				unverifiedStep = index
			}
			continue
		}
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
	if failedStep != 0 {
		failure := c.failures[failedStep]
		if !failure.archived {
			failedStep = 0
		}
		if failure.blocked {
			return rundir.StatusBlocked, failure.code, failedStep
		}
		return rundir.StatusFailed, failure.code, failedStep
	}
	if (status == rundir.StatusPassed || status == rundir.StatusUnverified) && unverifiedStep != 0 {
		return rundir.StatusUnverified, c.failures[unverifiedStep].code, 0
	}
	return status, reason, 0
}

func stepTreeObservation(frame *contracts.Observation) providers.RawObservation {
	return providers.RawObservation{
		Projection: frame.Projection, AppContext: frame.AppContext, Viewport: frame.Viewport, CaptureSeq: frame.CaptureSeq,
		Tree: frame.Tree, TreeStructure: frame.TreeStructure, TreeComplete: frame.TreeComplete,
	}
}

// Save both artifacts independently. If a new capture failed, the validated
// assertion tree remains useful and the missing screenshot stays explicit.
func (c *cellRun) saveStepEvidence(ctx context.Context, step *rundir.Step, outcome stepOutcome) error {
	step.EvidenceTiming = &rundir.StepEvidenceTiming{Source: "postOperation"}
	var observation providers.RawObservation
	var captureErr, shotErr, treeErr error
	if outcome.RawObservation != nil {
		step.EvidenceTiming.Source = "operation"
		step.EvidenceTiming.TransferID, _ = outcome.RawObservation.TransferDiagnostics()
		observation = *outcome.RawObservation
	} else if original := outcome.Observation; original != nil {
		step.EvidenceTiming.Source = "operation"
		observation = stepTreeObservation(original)
		if original.ScreenshotRef != "" {
			observation.Screenshot, _, shotErr = c.o.Evidence.ReadOwned(ctx, original.ScreenshotRef, c.workspaceID)
		}
	} else {
		// A later evidence read must not replace the operation's last
		// transfer, especially when that transfer was interrupted.
		captureCtx := context.WithValue(ctx, transferKey{}, &step.EvidenceTiming.Transfers)
		observation, captureErr = c.captureStepEvidence(captureCtx, outcome.WaitForReadIdle)
	}
	if captureErr != nil && outcome.CheckedUIObservation != nil {
		step.EvidenceTiming.Source = "checkedTree"
		observation = stepTreeObservation(outcome.CheckedUIObservation)
	}
	step.EvidenceTiming.CaptureSeq = observation.CaptureSeq
	if shotErr == nil {
		// A later explicit update must use the reviewed pixels, without a
		// lossy intermediate encoding or a second screen capture.
		if step.Review != nil && step.Review.ReferenceKey != "" && bytes.HasPrefix(observation.Screenshot, []byte("\x89PNG\r\n\x1a\n")) {
			step.Screenshot, shotErr = c.cell.File(fmt.Sprintf("step-%03d.png", step.Index), observation.Screenshot)
		} else {
			step.Screenshot, shotErr = c.writeStepScreenshot(step.Index, observation.Screenshot)
		}
	}
	step.Tree, treeErr = c.writeStepTree(step.Index, observation)
	step.Facts = stepProfileFacts(string(c.device.Platform), observation.Viewport, observation.Screenshot)
	return errors.Join(captureErr, shotErr, treeErr)
}

func stepProfileFacts(platform string, viewport map[string]any, screenshot []byte) map[string]any {
	if len(viewport) == 0 && len(screenshot) == 0 {
		return nil
	}
	profile := profileFromObservation(platform, viewport, screenshot)
	facts := map[string]any{}
	mergeProfileFacts(facts, profile)
	return facts
}

func (c *cellRun) captureStepEvidence(ctx context.Context, wait bool) (providers.RawObservation, error) {
	captureCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	// The SDK can still own the slot after the client stopped waiting for
	// headers. Wait for release within the evidence budget, then capture once.
	_, raw, err := c.observeUIFrame(captureCtx, providers.CaptureOptions{WaitForReadIdle: wait})
	return raw, err
}

func (c *cellRun) writeStepScreenshot(index int, pixels []byte) (string, error) {
	if len(pixels) == 0 {
		return "", errors.New("screenshot missing")
	}
	started := time.Now()
	defer func() {
		c.cell.Run().RecordTiming(c.device.DeviceID, rundir.TimingArchiveImage, time.Since(started).Milliseconds())
	}()
	encoded, err := screenshotJPEG(pixels)
	if err != nil {
		return "", fmt.Errorf("screenshot invalid: %v", err)
	}
	path, err := c.cell.File(fmt.Sprintf("step-%03d.jpg", index), encoded)
	if err != nil {
		return "", fmt.Errorf("screenshot write failed: %w", err)
	}
	return path, nil
}

type archivedStepTree struct {
	Projection    contracts.ObservationProjection `json:"projection"`
	AppContext    string                          `json:"appContext"`
	Viewport      map[string]any                  `json:"viewport"`
	Tree          []contracts.UINode              `json:"tree"`
	TreeStructure string                          `json:"treeStructure"`
	TreeComplete  *bool                           `json:"treeComplete"`
}

func (c *cellRun) writeStepTree(index int, frame providers.RawObservation) (string, error) {
	if len(frame.Tree) == 0 {
		if frame.TreeComplete != nil && !*frame.TreeComplete {
			return "", errors.New("OBSERVATION_TREE_UNAVAILABLE")
		}
		return "", errors.New("interface tree missing")
	}
	raw, err := json.MarshalIndent(archivedStepTree{
		Projection: frame.Projection, AppContext: frame.AppContext, Viewport: frame.Viewport,
		Tree: frame.Tree, TreeStructure: frame.TreeStructure, TreeComplete: frame.TreeComplete,
	}, "", "  ")
	if err != nil {
		return "", fmt.Errorf("tree encode failed: %v", err)
	}
	path, err := c.cell.File(fmt.Sprintf("tree-%03d.json", index), append(raw, '\n'))
	if err != nil {
		return "", fmt.Errorf("tree write failed: %w", err)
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
	// The PNG decoder implements RGBA64Image. Avoid boxing every sample as
	// color.Color while retaining Set's premultiplied alpha conversion.
	pixels, direct := source.(image.RGBA64Image)
	for y := 0; y < height; y++ {
		sourceY := bounds.Min.Y + y*bounds.Dy()/height
		for x := 0; x < width; x++ {
			sourceX := bounds.Min.X + x*bounds.Dx()/width
			if direct {
				target.SetRGBA64(x, y, pixels.RGBA64At(sourceX, sourceY))
			} else {
				target.Set(x, y, source.At(sourceX, sourceY))
			}
		}
	}
	return target
}
