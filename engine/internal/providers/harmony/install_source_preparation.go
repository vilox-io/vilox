package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"time"
)

func preparationInstallationNames(test bool) (step, key, artifact, hash, size string) {
	if test {
		return "install_test_source", "harmonyTestInstallationSource", "testArtifactSnapshot", "testArtifactHash", "testArtifactSize"
	}
	return "install_source", "harmonyMainInstallationSource", "artifactSnapshot", "artifactHash", "artifactSize"
}
func preparationInstallationBinding(r contracts.PreparationRecord, test bool) (installSourceBinding, error) {
	kind, key, artifact, hash, size := preparationInstallationNames(test)
	var sourceStep *contracts.PreparationStep
	for i := range r.Steps {
		if r.Steps[i].Kind == kind {
			sourceStep = &r.Steps[i]
			break
		}
	}
	if sourceStep == nil {
		return installSourceBinding{}, errors.New("HARMONY_INSTALL_ORIGINAL_SOURCE_NOT_RECORDED")
	}
	started, err := time.Parse(time.RFC3339Nano, sourceStep.StartedAt)
	if err != nil {
		return installSourceBinding{}, errors.New("HARMONY_INSTALL_SOURCE_START_NOT_RECORDED")
	}
	requestHash, _ := sourceJSONHash([]string{r.PreparationID, sourceStep.StepID, providers.Parameter(r, hash)})
	plan := installSourcePlan{SourceID: sourceStep.StepID, OwnerKind: "preparation", OwnerID: r.PreparationID, RequestHash: requestHash, WorkspaceID: r.WorkspaceID, Device: r.BaseDevice, Operation: "install", AppID: "dev.vilox.mobile", Artifact: providers.BindingString(r, artifact), ArtifactHash: providers.Parameter(r, hash), ArtifactSize: providers.Parameter(r, size), Deadline: started.Add(5 * time.Minute).UTC().Format(time.RFC3339Nano)}
	expected, err := plannedInstallSource(plan)
	if err != nil {
		return expected, err
	}
	if raw, ok := r.BindingProof[key]; ok {
		bytes, err := json.Marshal(raw)
		if err != nil {
			return expected, err
		}
		b, err := decodeInstallation(string(bytes))
		if err != nil {
			return expected, err
		}
		if sourceBaseHash(b.Plan) != sourceBaseHash(plan) || b.Plan.ArtifactHash != plan.ArtifactHash || b.Plan.ArtifactSize != plan.ArtifactSize {
			return expected, errors.New("HARMONY_INSTALL_SOURCE_PREPARATION_CHANGED")
		}
		return b, nil
	}
	return expected, nil
}
func (p *Provider) prepareInstallationStep(ctx context.Context, r contracts.PreparationRecord, index int, test bool) (providers.PreparationResult, error) {
	_, key, _, _, _ := preparationInstallationNames(test)
	b, err := preparationInstallationBinding(r, test)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	b, err = p.prepareInstallation(ctx, b.Plan, providers.Run)
	result := providers.PreparationResult{Binding: map[string]any{key: b}}
	if err == nil {
		result.Resources = providers.FinishedResources(r, index, "harmony-install-source-ready:"+b.ReadyHash, true)
	}
	return result, err
}
func (p *Provider) executeInstallationStep(ctx context.Context, r contracts.PreparationRecord, index int, test bool) (providers.PreparationResult, error) {
	b, err := preparationInstallationBinding(r, test)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	if err = p.dispatchInstallation(ctx, b, providers.Run); err != nil {
		// Dispatch can return after the command completed but before its capture
		// reached the source. Preserve that original fact without marking ready.
		s := installationFailureSnapshot(b, err)
		return providers.PreparationResult{Binding: map[string]any{"harmonyInstallSourceResult:" + strconv.Itoa(index): s}}, err
	}
	s, err := p.awaitInstallation(ctx, b)
	result := providers.PreparationResult{Binding: map[string]any{"harmonyInstallSourceResult:" + strconv.Itoa(index): s}}
	if err != nil {
		return result, err
	}
	if s.Outcome != "settled_ok" && s.Outcome != "settled_error" {
		return result, errors.New("HARMONY_INSTALL_SOURCE_OUTCOME_UNCONFIRMED")
	}
	result.Resources = providers.FinishedResources(r, index, s.Proof, false)
	if s.Outcome == "settled_error" {
		return result, &providers.AppTerminalError{Code: "HARMONY_INSTALL_FAILED", Proof: s.Proof}
	}
	// Preserve the original terminal proof even if the new candidate identity
	// cannot be checked; this failure must not publish a ready native executor.
	if err = p.verifyPreparationIdentity(ctx, r); err != nil {
		return result, err
	}
	return result, nil
}
func (p *Provider) closePreparationInstallation(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure) (string, error) {
	return p.closePreparationInstallationOn(ctx, r, resource, r.BaseDevice)
}

func (p *Provider) closePreparationInstallationOn(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device) (string, error) {
	test := resource.Kind == "harmony_test_installation" || resource.Kind == "harmony_test_install_source"
	b, err := preparationInstallationBinding(r, test)
	if err != nil {
		return "", err
	}
	var s installSourceSnapshot
	if resource.Kind == "harmony_main_install_source" || resource.Kind == "harmony_test_install_source" {
		_, key, _, _, _ := preparationInstallationNames(test)
		encoded, encodeErr := json.Marshal(r.BindingProof[key+"Evidence"])
		var persisted installSourceSnapshot
		if encodeErr != nil || json.Unmarshal(encoded, &persisted) != nil || validateInstallSourceBinding(persisted.Binding) != nil || sourceBaseHash(persisted.Binding.Plan) != sourceBaseHash(b.Plan) || persisted.Binding.Plan.ArtifactHash != b.Plan.ArtifactHash || persisted.Binding.Plan.ArtifactSize != b.Plan.ArtifactSize || b.RootIdentity != "" && persisted.Binding.RootIdentity != b.RootIdentity {
			return "", errors.New("HARMONY_INSTALL_SOURCE_EVIDENCE_NOT_CHECKPOINTED")
		}
		b = persisted.Binding
		s, err = p.retireInstallationOn(ctx, b, carrier, providers.Run)
		if err == nil && s.ProducerClosed && s.Proof != "" {
			_, key, _, _, _ := preparationInstallationNames(test)
			encoded, encodeErr := json.Marshal(r.BindingProof[key+"Evidence"])
			var checkpoint installSourceSnapshot
			if encodeErr != nil || json.Unmarshal(encoded, &checkpoint) != nil || checkpoint.DoneHash != s.DoneHash || !reflect.DeepEqual(checkpoint.Evidence, s.Evidence) {
				return "", errors.New("HARMONY_INSTALL_SOURCE_EVIDENCE_NOT_CHECKPOINTED")
			}
			s, err = p.closeInstallationMaterialOn(ctx, s, carrier, providers.Run)
		}
		if err == nil && (!s.ProducerClosed || !s.MaterialClosed) {
			err = errors.New("HARMONY_INSTALL_SOURCE_CLOSURE_UNCONFIRMED")
		}
	} else {
		s, err = p.inspectInstallationOn(ctx, b, carrier)
		if err == nil && s.Outcome != "settled_ok" && s.Outcome != "settled_error" && s.Outcome != "retired_before_effect" {
			err = errors.New("HARMONY_INSTALL_EFFECT_COMPLETION_REQUIRED")
		}
	}
	if err != nil {
		return "", err
	}
	return s.Proof, nil
}

func (p *Provider) InspectPreparationInstallation(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device) (providers.PreparationResult, error) {
	switch resource.Kind {
	case "harmony_main_install_source", "harmony_test_install_source":
	default:
		return providers.PreparationResult{}, nil
	}
	if resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID {
		return providers.PreparationResult{}, errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	test := resource.Kind == "harmony_test_install_source"
	_, key, _, _, _ := preparationInstallationNames(test)
	b, err := preparationInstallationBinding(r, test)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	s, err := p.inspectInstallationOn(ctx, b, carrier)
	if err != nil {
		if !incompleteInstallation(err) || !sourceDirectoryIdentity(s.Binding.RootIdentity) || s.Binding.Root != sourceRoot(b.Plan) || sourceBaseHash(s.Binding.Plan) != sourceBaseHash(b.Plan) {
			return providers.PreparationResult{}, err
		}
		return providers.PreparationResult{Binding: map[string]any{key + "Evidence": s, key + "TerminalUnavailable": err.Error()}}, nil
	}
	return providers.PreparationResult{Binding: map[string]any{key + "Evidence": s}}, nil
}
