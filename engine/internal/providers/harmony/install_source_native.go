package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"errors"
	"reflect"
)

func lifecycleInstallationPlan(spec providers.LifecycleSourceSpec) (installSourcePlan, error) {
	artifact, _ := spec.Command.Params["artifact"].(string)
	app, _ := spec.Command.Params["app"].(string)
	mode, _ := spec.Command.Params["mode"].(string)
	if spec.SourceID == "" || spec.OwnerID == "" || spec.Command.RequestID == "" || spec.HoldID == "" || spec.Deadline == "" || artifact == "" || !providers.ValidAppID(app) {
		return installSourcePlan{}, errors.New("HARMONY_INSTALL_SOURCE_SPEC_INVALID")
	}
	operation := spec.Command.Operation
	if operation == "reset" && mode == "reinstall" {
		operation = "reinstall"
	} else if operation != "install" {
		return installSourcePlan{}, errors.New("HARMONY_INSTALL_SOURCE_OPERATION_INVALID")
	}
	hash, err := sourceJSONHash(spec)
	if err != nil {
		return installSourcePlan{}, err
	}
	return installSourcePlan{SourceID: spec.SourceID, OwnerKind: "native", OwnerID: spec.Command.RequestID, RequestHash: hash, WorkspaceID: spec.WorkspaceID, Device: spec.Device, Operation: operation, AppID: app, Artifact: artifact, Deadline: spec.Deadline}, nil
}
func lifecycleInstallationBinding(spec providers.LifecycleSourceSpec, b installSourceBinding) providers.LifecycleSourceBinding {
	raw, _ := json.Marshal(b)
	return providers.LifecycleSourceBinding{Spec: spec, Kind: harmonyInstallationSource, Ready: b.Stage == "ready", State: map[string]string{"artifactHash": b.Plan.ArtifactHash, "artifactSize": b.Plan.ArtifactSize, "artifactPath": b.Plan.Artifact, "installation": string(raw)}}
}
func unwrapLifecycleInstallation(binding providers.LifecycleSourceBinding) (installSourceBinding, error) {
	plan, err := lifecycleInstallationPlan(binding.Spec)
	if err != nil {
		return installSourceBinding{}, err
	}
	if binding.Kind != "" && binding.Kind != harmonyInstallationSource {
		return installSourceBinding{}, errors.New("HARMONY_INSTALL_SOURCE_KIND_MISMATCH")
	}
	if len(binding.State) == 0 {
		return installSourceBinding{Plan: plan, Root: sourceRoot(plan), Stage: "planned"}, nil
	}
	if len(binding.State) != 4 || binding.State["artifactPath"] != plan.Artifact {
		return installSourceBinding{}, errors.New("HARMONY_INSTALL_SOURCE_STATE_INVALID")
	}
	b, err := decodeInstallation(binding.State["installation"])
	if err != nil {
		return b, err
	}
	plan.ArtifactHash, plan.ArtifactSize = binding.State["artifactHash"], binding.State["artifactSize"]
	if !reflect.DeepEqual(plan, b.Plan) || binding.Ready != (b.Stage == "ready") {
		return b, errors.New("HARMONY_INSTALL_SOURCE_SPEC_MISMATCH")
	}
	return b, nil
}
func (p *Provider) PrepareLifecycle(ctx context.Context, spec providers.LifecycleSourceSpec) (providers.LifecycleSourceBinding, error) {
	out := providers.LifecycleSourceBinding{Spec: spec, Kind: harmonyInstallationSource}
	plan, err := lifecycleInstallationPlan(spec)
	if err != nil {
		return out, err
	}
	plan.ArtifactHash, plan.ArtifactSize, err = frozenInstallationArtifact(plan.Artifact)
	if err != nil {
		return out, err
	}
	planned, planErr := plannedInstallSource(plan)
	if planErr != nil {
		return out, planErr
	}
	out = lifecycleInstallationBinding(spec, planned)
	if id, err := hapIdentity(plan.Artifact); err != nil || id != plan.AppID {
		return out, errors.New("FROZEN_HAP_BUNDLE_ID_MISMATCH")
	}
	if err = p.ValidateInstallArtifact(ctx, plan.Device, plan.AppID, plan.Artifact); err != nil {
		return out, err
	}
	b, err := p.prepareInstallation(ctx, plan, providers.Run)
	return lifecycleInstallationBinding(spec, b), err
}
func (p *Provider) DispatchLifecycle(ctx context.Context, binding providers.LifecycleSourceBinding) error {
	b, err := unwrapLifecycleInstallation(binding)
	if err != nil {
		return err
	}
	return p.dispatchInstallation(ctx, b, providers.Run)
}
func lifecycleInspection(binding providers.LifecycleSourceBinding, s installSourceSnapshot) providers.LifecycleSourceInspection {
	result := providers.LifecycleSourceInspection{Binding: lifecycleInstallationBinding(binding.Spec, s.Binding), ProducerClosed: s.ProducerClosed, MaterialClosed: s.MaterialClosed, Evidence: s.Evidence}
	if s.Outcome == "settled_ok" || s.Outcome == "settled_error" {
		c := binding.Spec.Command
		result.Receipt = &contracts.Receipt{InputID: c.RequestID, PayloadHash: binding.Spec.RequestHash, Epoch: binding.Spec.Device.Epoch, SessionID: binding.Spec.Device.SessionID, Source: "verified_tool_receipt", At: s.DoneAt, Outcome: "native_" + s.Outcome, TerminalBasis: s.Proof}
	}
	return result
}
func (p *Provider) InspectLifecycle(ctx context.Context, binding providers.LifecycleSourceBinding) (providers.LifecycleSourceInspection, error) {
	b, err := unwrapLifecycleInstallation(binding)
	if err != nil {
		return providers.LifecycleSourceInspection{Binding: binding}, err
	}
	s, err := p.inspectInstallation(ctx, b)
	return lifecycleInspection(binding, s), err
}
func (p *Provider) RetireLifecycle(ctx context.Context, binding providers.LifecycleSourceBinding) (providers.LifecycleSourceInspection, error) {
	b, err := unwrapLifecycleInstallation(binding)
	if err != nil {
		return providers.LifecycleSourceInspection{Binding: binding}, err
	}
	s, err := p.inspectInstallation(ctx, b)
	if err != nil {
		return lifecycleInspection(binding, s), err
	}
	if !s.ProducerClosed {
		return lifecycleInspection(binding, s), errors.New("HARMONY_INSTALL_SOURCE_STILL_RUNNING")
	}
	s, err = p.closeInstallationMaterial(ctx, s, providers.Run)
	return lifecycleInspection(binding, s), err
}

var _ providers.LifecycleSource = (*Provider)(nil)
