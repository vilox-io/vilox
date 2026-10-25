package orchestrator

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"math"
	"strings"
)

// A visual target is an immutable attempt artifact, never an executor or a
// reusable coordinate command. Every action grounds its description anew.
type visualTargetArtifact struct {
	AttemptID string                       `json:"attemptId"`
	HoldID    string                       `json:"holdId"`
	Source    contracts.Observation        `json:"source"`
	Result    contracts.VisualTargetResult `json:"result"`
}

func (o *Orchestrator) locateVisualTarget(ctx context.Context, workspace string, a contracts.Attempt, params map[string]any) (contracts.VisualTargetResult, error) {
	if err := contracts.Validate("AttemptAgentLocateParams", params); err != nil {
		return contracts.VisualTargetResult{}, err
	}
	_, release, err := o.enterAgentAction(ctx, a.AttemptID)
	if err != nil {
		return contracts.VisualTargetResult{}, err
	}
	defer release()
	result, source, err := o.groundVisualTarget(ctx, workspace, a, getString(params, "description"), getString(params, "precision"), nil)
	if err != nil {
		return contracts.VisualTargetResult{}, err
	}
	return o.saveVisualTarget(ctx, workspace, a, source, result)
}

func (o *Orchestrator) inputVisualTarget(ctx context.Context, principal authz.Principal, workspace string, a contracts.Attempt, params map[string]any) (contracts.NativeInput, error) {
	if err := contracts.Validate("AttemptAgentTargetInputParams", params); err != nil {
		return contracts.NativeInput{}, err
	}
	_, release, err := o.enterAgentAction(ctx, a.AttemptID)
	if err != nil {
		return contracts.NativeInput{}, err
	}
	defer release()
	return o.inputVisualTargetLocked(ctx, principal, workspace, a, params)
}

// The caller owns the attempt's agent action gate.
func (o *Orchestrator) inputVisualTargetLocked(ctx context.Context, principal authz.Principal, workspace string, a contracts.Attempt, params map[string]any) (contracts.NativeInput, error) {
	authored := map[string]any{"operation": "agent.targetInput", "params": params}
	inputID := getString(params, "inputId")
	if prior, found, err := o.priorVisualInput(ctx, workspace, a, inputID, authored); found || err != nil {
		return prior, err
	}
	var artifact visualTargetArtifact
	if _, err := o.Store.GetInWorkspace(ctx, "visual_target", getString(params, "targetId"), workspace, &artifact); err != nil ||
		artifact.AttemptID != a.AttemptID || artifact.HoldID != a.HoldID || artifact.Source.DeviceID != a.DeviceID ||
		artifact.Result.TargetID != getString(params, "targetId") {
		return contracts.NativeInput{}, errors.New("VISUAL_TARGET_OUT_OF_SCOPE")
	}
	if err := contracts.Validate("VisualTargetResult", artifact.Result); err != nil {
		return contracts.NativeInput{}, errors.New("VISUAL_TARGET_ARTIFACT_INVALID")
	}
	// The old capture supplies identity and intent only. It is intentionally
	// not admitted for input after a later settled operation changed the page.
	result, source, err := o.groundVisualTarget(ctx, workspace, a, artifact.Result.Description, artifact.Result.Precision, &artifact)
	if err != nil {
		return contracts.NativeInput{}, err
	}
	if !sameVisualOwner(artifact.Source, source) {
		return contracts.NativeInput{}, errors.New("VISUAL_TARGET_OWNER_CHANGED")
	}
	if _, err := o.saveVisualTarget(ctx, workspace, a, source, result); err != nil {
		return contracts.NativeInput{}, err
	}
	input, _, err := o.executeGroundedVisual(ctx, principal, workspace, a, source, result, inputID, params, authored)
	return input, err
}

func (o *Orchestrator) executeGroundedVisual(ctx context.Context, principal authz.Principal, workspace string, a contracts.Attempt, source contracts.Observation, result contracts.VisualTargetResult, inputID string, params, authored map[string]any) (contracts.NativeInput, contracts.Observation, error) {
	operation := getString(params, "operation")
	projection := contracts.ObservePixels
	if operation != "tap" {
		projection = contracts.ObserveCombined
	}
	current, err := o.agentObservation(ctx, workspace, a, projection)
	if err != nil {
		return contracts.NativeInput{}, current, err
	}
	if err := o.verifyVisualRegion(ctx, workspace, a, source, current, result.Bounds); err != nil {
		return contracts.NativeInput{}, current, err
	}
	wire := map[string]any{"app": current.AppContext}
	if operation == "tap" {
		wire["x"] = (result.Bounds[0] + result.Bounds[2]) / 2
		wire["y"] = (result.Bounds[1] + result.Bounds[3]) / 2
		wire["visualGuard"] = map[string]any{"bounds": result.Bounds}
	} else {
		node, err := visualEditable(current, result.Bounds)
		if err != nil {
			return contracts.NativeInput{}, current, err
		}
		wire["selector"] = map[string]any{"nodeId": node.NodeID}
		wire["text"] = params["text"]
		if replace, ok := params["replace"]; ok {
			wire["replace"] = replace
		}
	}
	input, err := o.dispatchVisualInput(ctx, principal, workspace, a, inputID, operation, wire, current.ObsID, authored)
	return input, current, err
}

func (o *Orchestrator) saveVisualTarget(ctx context.Context, workspace string, a contracts.Attempt, source contracts.Observation, result contracts.VisualTargetResult) (contracts.VisualTargetResult, error) {
	_, guard, err := o.workspaceBoundary(ctx, workspace)
	if err != nil {
		return contracts.VisualTargetResult{}, err
	}

	if err := o.Authority.ValidateCaptureRead(ctx, workspace, a.HoldID, source); err != nil {
		return contracts.VisualTargetResult{}, err
	}
	result.TargetID = store.ID("visual_target")
	// The evidence contains the immutable result before its own evidence ID
	// exists. The stored document links that result to this exact evidence.
	item, release, err := o.Evidence.PutVisualTargetPinned(ctx, workspace, result)
	if err != nil {
		return contracts.VisualTargetResult{}, err
	}
	defer release()
	result.EvidenceID = item.EvidenceID
	if err := contracts.Validate("VisualTargetResult", result); err != nil {
		return contracts.VisualTargetResult{}, err
	}
	if err := o.addAttemptEvidence(ctx, workspace, a.AttemptID, append(result.EvidenceRefs, item.EvidenceID)); err != nil {
		return contracts.VisualTargetResult{}, err
	}
	artifact := visualTargetArtifact{AttemptID: a.AttemptID, HoldID: a.HoldID, Source: source, Result: result}
	if err := o.Store.Batch(ctx, []store.Doc{guard, {Kind: "visual_target", ID: result.TargetID, Workspace: workspace, CreateOnly: true, Value: artifact}}, "agent.visual_target", a.AttemptID, map[string]any{"targetId": result.TargetID, "evidenceId": item.EvidenceID}); err != nil {
		return contracts.VisualTargetResult{}, err
	}
	return result, nil
}

func (o *Orchestrator) groundVisualTarget(ctx context.Context, workspace string, a contracts.Attempt, description, precision string, reference *visualTargetArtifact) (contracts.VisualTargetResult, contracts.Observation, error) {
	source, err := o.agentObservation(ctx, workspace, a, contracts.ObservePixels)
	if err != nil {
		return contracts.VisualTargetResult{}, source, err
	}
	return o.groundVisualObservation(ctx, workspace, a, source, description, precision, reference)
}

func (o *Orchestrator) groundVisualObservation(ctx context.Context, workspace string, a contracts.Attempt, source contracts.Observation, description, precision string, reference *visualTargetArtifact) (contracts.VisualTargetResult, contracts.Observation, error) {
	empty := contracts.VisualTargetResult{}
	if strings.TrimSpace(description) == "" {
		return empty, contracts.Observation{}, errors.New("VISUAL_DESCRIPTION_REQUIRED")
	}
	_, guard, err := o.workspaceBoundary(ctx, workspace)
	if err != nil {
		return empty, contracts.Observation{}, err
	}

	if err := o.Authority.ValidateCaptureRead(ctx, workspace, a.HoldID, source); err != nil {
		return empty, source, err
	}
	if reference != nil && !sameVisualOwner(reference.Source, source) {
		return empty, source, errors.New("VISUAL_TARGET_OWNER_CHANGED")
	}
	full, sourceItem, release, err := o.visualImage(ctx, workspace, a.AttemptID, source)
	if err != nil {
		return empty, source, err
	}
	defer release()
	config, session, err := o.agentModelCapability(ctx, workspace, a.AttemptID, "vision")
	if err != nil {
		return empty, source, err
	}
	region := full.Bounds()
	frames := []contracts.VisualTargetFrame{}
	refs := []string{source.ScreenshotRef}
	var referenceRef string
	if reference != nil {
		frame, width, height, releaseFrame, err := o.Evidence.PutScreenshotRegionPinned(ctx, workspace, reference.Source.ScreenshotRef, reference.Result.Bounds, 1280, 2<<20)
		if err != nil {
			return empty, source, err
		}
		defer releaseFrame()
		referenceRef = frame.EvidenceID
		frames = append(frames, contracts.VisualTargetFrame{EvidenceID: referenceRef, SourceScreenshotRef: reference.Source.ScreenshotRef, Role: "reference",
			SourceBounds: reference.Result.Bounds, SourceWidth: reference.Result.Width, SourceHeight: reference.Result.Height, Width: int64(width), Height: int64(height)})
		refs = append(refs, reference.Result.EvidenceID, referenceRef)
		if err := o.addAttemptEvidence(ctx, workspace, a.AttemptID, []string{referenceRef}); err != nil {
			return empty, source, err
		}
	}
	var explanation string
	stages := []string{"ModelVisualGround"}
	if precision == "refine" {
		stages = []string{"ModelVisualSearch", "ModelVisualGround"}
	}
	for _, definition := range stages {
		frame, width, height, releaseFrame, err := o.Evidence.PutScreenshotRegionPinned(ctx, workspace, source.ScreenshotRef, visualBounds(region), 1280, 2<<20)
		if err != nil {
			return empty, source, err
		}
		defer releaseFrame()
		role := "precise"
		if definition == "ModelVisualSearch" {
			role = "search"
		}
		frames = append(frames, contracts.VisualTargetFrame{EvidenceID: frame.EvidenceID, SourceScreenshotRef: source.ScreenshotRef, Role: role,
			SourceBounds: visualBounds(region), SourceWidth: int64(full.Bounds().Dx()), SourceHeight: int64(full.Bounds().Dy()), Width: int64(width), Height: int64(height)})
		refs = append(refs, frame.EvidenceID)
		if err := o.addAttemptEvidence(ctx, workspace, a.AttemptID, []string{frame.EvidenceID}); err != nil {
			return empty, source, err
		}
		stageRefs := []string{frame.EvidenceID}
		goal := "Locate the described visible target: " + description + ". CURRENT imageIndex=0, evidenceRef=" + frame.EvidenceID + ". Return normalized bounds relative ONLY to the CURRENT image. This is " + definition + "; a search area is context, never an executable target."
		if referenceRef != "" {
			stageRefs = []string{referenceRef, frame.EvidenceID}
			goal = "Locate the described visible target: " + description + ". REFERENCE imageIndex=0, evidenceRef=" + referenceRef + " is a historical crop of the originally chosen target. CURRENT imageIndex=1, evidenceRef=" + frame.EvidenceID + ". Find that same target in CURRENT; if identity is ambiguous return ambiguous. Return normalized bounds relative ONLY to CURRENT, never the REFERENCE. This is " + definition + "."
		}
		decision, err := o.Model.Generate(ctx, workspace, a.AttemptID, config, session, definition, stageRefs, goal)
		if err != nil {
			return empty, source, err
		}
		if err := validateAgentEvidenceRefs(decision, stageRefs); err != nil {
			return empty, source, err
		}
		citesCurrent := false
		for _, ref := range decision["evidenceRefs"].([]any) {
			citesCurrent = citesCurrent || ref == frame.EvidenceID
		}
		if !citesCurrent {
			return empty, source, errors.New("VISUAL_CURRENT_EVIDENCE_REQUIRED")
		}
		status := getString(decision, "status")
		if status == "not_found" || status == "ambiguous" {
			return empty, source, errors.New("VISUAL_TARGET_" + map[string]string{"not_found": "NOT_FOUND", "ambiguous": "AMBIGUOUS"}[status])
		}
		region, err = visualDecisionRegion(decision["bounds"], region)
		if err != nil {
			return empty, source, err
		}
		explanation = getString(decision, "publicExplanation")
	}
	if err := o.Authority.ValidateCaptureRead(ctx, workspace, a.HoldID, source); err != nil {
		return empty, source, err
	}
	if err := o.checkWorkspaceRevision(ctx, guard); err != nil {
		return empty, source, err
	}
	return contracts.VisualTargetResult{Description: description, Precision: precision, ObservationID: source.ObsID, CaptureSeq: source.CaptureSeq,
		DeviceID: source.DeviceID, AppContext: source.AppContext, ScreenshotRef: source.ScreenshotRef, ImageHash: sourceItem.Hash,
		Width: int64(full.Bounds().Dx()), Height: int64(full.Bounds().Dy()), Bounds: visualBounds(region), Frames: frames, PublicExplanation: explanation, EvidenceRefs: refs}, source, nil
}

func sameVisualOwner(a, b contracts.Observation) bool {
	return a.DeviceID == b.DeviceID && a.Epoch == b.Epoch && a.SessionID == b.SessionID && a.AppContext == b.AppContext && a.StudioInstanceID == b.StudioInstanceID
}

func (o *Orchestrator) verifyVisualRegion(ctx context.Context, workspace string, a contracts.Attempt, source, current contracts.Observation, bounds []int64) error {
	oldViewport, _ := json.Marshal(source.Viewport)
	newViewport, _ := json.Marshal(current.Viewport)
	if !sameVisualOwner(source, current) || source.InputStateHash != current.InputStateHash || !bytes.Equal(oldViewport, newViewport) {
		return errors.New("VISUAL_TARGET_CONTEXT_CHANGED")
	}
	before, _, releaseBefore, err := o.visualImage(ctx, workspace, a.AttemptID, source)
	if err != nil {
		return err
	}
	defer releaseBefore()
	after, _, releaseAfter, err := o.visualImage(ctx, workspace, a.AttemptID, current)
	if err != nil {
		return err
	}
	defer releaseAfter()
	if !visualRegionEqual(before, after, bounds) {
		return errors.New("VISUAL_TARGET_PIXELS_CHANGED")
	}
	return o.Authority.CurrentObservation(ctx, workspace, a.HoldID, current)
}

func (o *Orchestrator) visualImage(ctx context.Context, workspace, owner string, source contracts.Observation) (image.Image, contracts.EvidenceItem, func(), error) {
	data, item, release, err := o.Evidence.ReadOwned(ctx, source.ScreenshotRef, workspace)
	if err != nil {
		return nil, item, func() {}, err
	}
	fail := func(code string) (image.Image, contracts.EvidenceItem, func(), error) {
		release()
		return nil, item, func() {}, errors.New(code)
	}
	if item.Kind != "screenshot" || item.Truncated {
		return fail("VISUAL_SOURCE_UNVERIFIED")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 16384 || cfg.Height > 16384 || int64(cfg.Width)*int64(cfg.Height) > 32<<20 {
		return fail("VISUAL_IMAGE_BUDGET_EXCEEDED")
	}
	var size []int
	encoded, _ := json.Marshal(source.Viewport["physicalSize"])
	if json.Unmarshal(encoded, &size) != nil || len(size) != 2 || size[0] != cfg.Width || size[1] != cfg.Height {
		return fail("VISUAL_IMAGE_VIEWPORT_MISMATCH")
	}
	full, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return fail("VISUAL_IMAGE_UNAVAILABLE")
	}
	return full, item, release, nil
}

func visualDecisionRegion(value any, source image.Rectangle) (image.Rectangle, error) {
	raw, _ := json.Marshal(value)
	var values []float64
	if json.Unmarshal(raw, &values) != nil || len(values) != 4 {
		return image.Rectangle{}, errors.New("VISUAL_BOUNDS_INVALID")
	}
	for _, v := range values {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
			return image.Rectangle{}, errors.New("VISUAL_BOUNDS_INVALID")
		}
	}
	if values[2] <= values[0] || values[3] <= values[1] {
		return image.Rectangle{}, errors.New("VISUAL_BOUNDS_INVALID")
	}
	result := image.Rect(source.Min.X+int(math.Floor(values[0]*float64(source.Dx()))), source.Min.Y+int(math.Floor(values[1]*float64(source.Dy()))),
		source.Min.X+int(math.Ceil(values[2]*float64(source.Dx()))), source.Min.Y+int(math.Ceil(values[3]*float64(source.Dy()))))
	if result.Empty() || !result.In(source) {
		return image.Rectangle{}, errors.New("VISUAL_BOUNDS_INVALID")
	}
	return result, nil
}

func visualBounds(region image.Rectangle) []int64 {
	return []int64{int64(region.Min.X), int64(region.Min.Y), int64(region.Max.X), int64(region.Max.Y)}
}

func visualRegionEqual(before, after image.Image, bounds []int64) bool {
	if len(bounds) != 4 || before.Bounds() != after.Bounds() {
		return false
	}
	region := image.Rect(int(bounds[0]), int(bounds[1]), int(bounds[2]), int(bounds[3]))
	if region.Empty() || !region.In(before.Bounds()) {
		return false
	}
	for y := region.Min.Y; y < region.Max.Y; y++ {
		for x := region.Min.X; x < region.Max.X; x++ {
			ar, ag, ab, aa := before.At(x, y).RGBA()
			br, bg, bb, ba := after.At(x, y).RGBA()
			if ar != br || ag != bg || ab != bb || aa != ba {
				return false
			}
		}
	}
	return true
}

func visualEditable(observation contracts.Observation, bounds []int64) (contracts.UINode, error) {
	if observation.TreeComplete == nil || !*observation.TreeComplete || len(bounds) != 4 {
		return contracts.UINode{}, errors.New("VISUAL_EDITABLE_FACTS_UNAVAILABLE")
	}
	x, y := (bounds[0]+bounds[2])/2, (bounds[1]+bounds[3])/2
	var matches []contracts.UINode
	unavailable := false
	var visit func([]contracts.UINode)
	visit = func(nodes []contracts.UINode) {
		for _, node := range nodes {
			b := node.Bounds
			if len(b) == 4 && x >= b[0] && y >= b[1] && x < b[2] && y < b[3] && authority.Visible(node) && node.Enabled {
				if node.Editable == nil {
					unavailable = true
				} else if *node.Editable {
					matches = append(matches, node)
				}
			}
			visit(node.Children)
		}
	}
	visit(observation.Tree)
	if unavailable {
		return contracts.UINode{}, errors.New("VISUAL_EDITABLE_FACTS_UNAVAILABLE")
	}
	if len(matches) != 1 {
		return contracts.UINode{}, errors.New("VISUAL_EDITABLE_TARGET_NOT_UNIQUE")
	}
	return matches[0], nil
}
