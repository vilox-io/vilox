package orchestrator

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/draw"
	"image/png"
	"sync"
)

func (o *Orchestrator) artifactScreenshot(ctx context.Context, workspace string, a contracts.Attempt, params map[string]any) (any, error) {
	observation, err := o.agentObservation(ctx, workspace, a)
	if err != nil {
		return nil, err
	}
	nodes, err := resolveCapturedSelector(observation, object(params, "selector"))
	if err != nil {
		return nil, err
	}
	if len(nodes) != 1 || !authority.Visible(nodes[0]) {
		return nil, errors.New("SCREENSHOT_TARGET_UNAVAILABLE")
	}
	data, item, release, err := o.Evidence.ReadOwned(ctx, observation.ScreenshotRef, workspace, a.AttemptID, false)
	if err != nil {
		return nil, err
	}
	defer release()
	if item.Kind != "screenshot" || item.Sensitive || item.Mask != "masked" {
		return nil, errors.New("SCREENSHOT_MASK_UNVERIFIED")
	}
	full, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("SCREENSHOT_UNAVAILABLE")
	}
	b := nodes[0].Bounds
	region := image.Rect(int(b[0]), int(b[1]), int(b[2]), int(b[3]))
	if !region.In(full.Bounds()) || region.Empty() {
		return nil, errors.New("SCREENSHOT_GEOMETRY_CHANGED")
	}
	crop := image.NewRGBA(image.Rect(0, 0, region.Dx(), region.Dy()))
	draw.Draw(crop, crop.Bounds(), full, region.Min, draw.Src)
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, crop); err != nil {
		return nil, err
	}
	if encoded.Len() > 8<<20 {
		return nil, errors.New("SCREENSHOT_BUDGET_EXCEEDED")
	}
	if err := o.verifyObservationPrivacy(ctx, workspace, observation); err != nil {
		return nil, err
	}
	return map[string]any{"base64": base64.StdEncoding.EncodeToString(encoded.Bytes()), "evidenceId": item.EvidenceID, "bounds": b}, nil
}

func (o *Orchestrator) verifyObservationPrivacy(ctx context.Context, workspace string, observations ...contracts.Observation) error {
	pc, guard, err := o.privacyBoundary(ctx, workspace)
	if err != nil {
		return err
	}
	for _, observation := range observations {
		if observation.PrivacyFingerprint != pc.Fingerprint() {
			return errors.New("OBSERVATION_PRIVACY_CHANGED")
		}
	}
	return o.checkPrivacyRevision(ctx, guard)
}

func (o *Orchestrator) artifactAttach(ctx context.Context, workspace string, a contracts.Attempt, params map[string]any) (any, error) {
	name, contentType := getString(params, "name"), getString(params, "contentType")
	attachment := contracts.AttemptAttachment{Name: name, ContentType: contentType}
	ref := getString(params, "evidenceId")
	if ref != "" {
		var current contracts.Attempt
		if _, err := o.Store.Get(ctx, "attempt", a.AttemptID, &current); err != nil {
			return nil, err
		}
		if !contains(current.EvidenceRefs, ref) || contentType != "image/png" {
			return nil, errors.New("ATTACHMENT_SOURCE_NOT_FROM_ATTEMPT")
		}
		data, item, release, err := o.Evidence.ReadOwned(ctx, ref, workspace, a.AttemptID, false)
		if err != nil {
			return nil, err
		}
		defer release()
		if item.Kind != "screenshot" || item.Sensitive || item.Mask != "masked" {
			return nil, errors.New("ATTACHMENT_SOURCE_UNVERIFIED")
		}
		config, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return nil, errors.New("ATTACHMENT_SOURCE_UNAVAILABLE")
		}
		var bounds []int
		raw, _ := json.Marshal(params["bounds"])
		if json.Unmarshal(raw, &bounds) != nil || len(bounds) != 4 || bounds[0] < 0 || bounds[1] < 0 || bounds[2] > config.Width || bounds[3] > config.Height || bounds[2] <= bounds[0] || bounds[3] <= bounds[1] {
			return nil, errors.New("ATTACHMENT_BOUNDS_REQUIRED")
		}
		for _, value := range bounds {
			attachment.Bounds = append(attachment.Bounds, int64(value))
		}
	} else {
		if contentType != "text/plain" && contentType != "application/json" {
			return nil, errors.New("ATTACHMENT_CONTENT_UNSUPPORTED")
		}
		item, releaseEvidence, err := o.Evidence.PutPinned(ctx, workspace, "author_attachment", []byte(getString(params, "text")), false, "masked")
		if err != nil {
			return nil, err
		}
		defer releaseEvidence()
		ref = item.EvidenceID
	}
	attachment.EvidenceID = ref
	if err := contracts.Validate("AttemptAttachment", attachment); err != nil {
		return nil, errors.New("INVALID_ATTACHMENT_METADATA")
	}
	pc, guard, err := o.privacyBoundary(ctx, workspace)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(pc.RedactValue(attachment))
	if err != nil {
		return nil, err
	}
	if err := contracts.DecodeJSON(raw, &attachment); err != nil {
		return nil, err
	}
	lockRaw, _ := o.attemptLocks.LoadOrStore(a.AttemptID, &sync.Mutex{})
	lock := lockRaw.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()
	var current contracts.Attempt
	revision, err := o.Store.GetInWorkspace(ctx, "attempt", a.AttemptID, workspace, &current)
	if err != nil {
		return nil, err
	}
	if current.SealedAt != "" {
		return nil, errors.New("ATTEMPT_SEALED")
	}
	current.Attachments = append(current.Attachments, attachment)
	if !contains(current.EvidenceRefs, ref) {
		current.EvidenceRefs = append(current.EvidenceRefs, ref)
	}
	if err := o.Store.Batch(ctx, []store.Doc{guard, {Kind: "attempt", ID: a.AttemptID, Workspace: workspace, Value: current, Expected: &revision}}, "attempt.attachment", a.AttemptID, attachment); err != nil {
		return nil, err
	}
	return map[string]any{"evidenceId": ref}, nil
}
