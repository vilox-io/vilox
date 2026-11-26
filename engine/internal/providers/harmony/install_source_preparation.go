package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"errors"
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
		return result, &providers.AppTerminalError{Code: s.terminalFailureCode(), Proof: s.Proof}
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

// Installation is an HDC shell job created before the native/UI session. Its
// immutable job and private root own retirement even if a candidate was later
// created. BaseDevice's boot is historical, not a fresh carrier observation;
// inspectInstallationOn verifies current hardware and the original source's
// root/script/job/receipts before any retirement or material removal.
func validatePreparationHardwareCarrier(r contracts.PreparationRecord, carrier contracts.Device) error {
	expected := r.BaseDevice
	if expected.DeviceID == "" || expected.PlatformIdentityRef == "" || expected.Kind == "" || carrier.DebugTarget == "" {
		return errors.New("PREPARATION_CARRIER_IDENTITY_REQUIRED")
	}
	if expected.DeviceID != r.DeviceID || expected.Platform != "harmony" ||
		carrier.DeviceID != expected.DeviceID || carrier.Platform != expected.Platform ||
		carrier.Kind != expected.Kind || carrier.PlatformIdentityRef != expected.PlatformIdentityRef {
		return errors.New("PREPARATION_CARRIER_IDENTITY_MISMATCH")
	}
	return nil
}

func checkpointedPreparationInstallation(r contracts.PreparationRecord, b installSourceBinding, test bool) (installSourceSnapshot, error) {
	_, key, _, _, _ := preparationInstallationNames(test)
	encoded, encodeErr := json.Marshal(r.BindingProof[key+"Evidence"])
	var persisted installSourceSnapshot
	if encodeErr != nil || json.Unmarshal(encoded, &persisted) != nil || validateInstallSourceBinding(persisted.Binding) != nil || sourceBaseHash(persisted.Binding.Plan) != sourceBaseHash(b.Plan) || persisted.Binding.Plan.ArtifactHash != b.Plan.ArtifactHash || persisted.Binding.Plan.ArtifactSize != b.Plan.ArtifactSize || b.RootIdentity != "" && persisted.Binding.RootIdentity != b.RootIdentity {
		return persisted, errors.New("HARMONY_INSTALL_SOURCE_EVIDENCE_NOT_CHECKPOINTED")
	}
	return persisted, nil
}

func (p *Provider) closePreparationInstallationOn(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device) (string, error) {
	if err := validatePreparationHardwareCarrier(r, carrier); err != nil {
		return "", err
	}
	test := resource.Kind == "harmony_test_installation" || resource.Kind == "harmony_test_install_source"
	b, err := preparationInstallationBinding(r, test)
	if err != nil {
		return "", err
	}
	s, err := checkpointedPreparationInstallation(r, b, test)
	if err != nil {
		return "", err
	}
	if resource.Kind == "harmony_main_install_source" || resource.Kind == "harmony_test_install_source" {
		if s.ProducerClosed && s.Proof != "" {
			s, err = p.closeInstallationMaterialOn(ctx, s, carrier, providers.Run)
		}
		if err == nil && (!s.ProducerClosed || !s.MaterialClosed) {
			err = errors.New("HARMONY_INSTALL_SOURCE_CLOSURE_UNCONFIRMED")
		}
	} else if s.Outcome != "settled_ok" && s.Outcome != "settled_error" && s.Outcome != "retired_before_effect" {
		err = errors.New("HARMONY_INSTALL_EFFECT_COMPLETION_REQUIRED")
	}
	if err != nil {
		return "", err
	}
	return s.Proof, nil
}

// An explicit executor retirement proves the installed package is absent.
// That is enough to close an old installation resource without inventing the
// original install result. For copied source material, remove the exact frozen
// artifact after proving the original producer is closed and the remote root
// still has its checkpointed identity.
func (p *Provider) closePreparationInstallationAfterExecutorRetirement(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device, retirement providers.ExecutorResourceRetirementContext) (string, error) {
	if err := validatePreparationHardwareCarrier(r, carrier); err != nil {
		return "", err
	}
	test := resource.Kind == "harmony_test_installation" || resource.Kind == "harmony_test_install_source"
	b, err := preparationInstallationBinding(r, test)
	if err != nil {
		return "", err
	}
	if resource.Kind == "harmony_main_installation" || resource.Kind == "harmony_test_installation" {
		return retirement.Proof, nil
	}
	s, err := checkpointedPreparationInstallation(r, b, test)
	if err != nil {
		return "", err
	}
	if !s.ProducerClosed || !sourceDirectoryIdentity(s.Binding.RootIdentity) ||
		s.Binding.Root != sourceRoot(b.Plan) || sourceBaseHash(s.Binding.Plan) != sourceBaseHash(b.Plan) ||
		s.Binding.Plan.ArtifactHash != b.Plan.ArtifactHash || s.Binding.Plan.ArtifactSize != b.Plan.ArtifactSize ||
		b.RootIdentity != "" && s.Binding.RootIdentity != b.RootIdentity {
		return "", errors.New("HARMONY_INSTALL_SOURCE_CLOSURE_UNCONFIRMED")
	}
	body := "set -eu; [ ! -L " + word(s.Binding.Root) + " ]; [ \"$(/bin/toybox stat -c '%d:%i:%u:%g:%a' " + word(s.Binding.Root) + ")\" = " + word(s.Binding.RootIdentity) + " ]; " +
		"if [ -e " + word(s.Binding.Root+"/artifact.hap") + " ] || [ -L " + word(s.Binding.Root+"/artifact.hap") + " ]; then " +
		"[ -f " + word(s.Binding.Root+"/artifact.hap") + " ]; [ ! -L " + word(s.Binding.Root+"/artifact.hap") + " ]; " +
		"[ \"$(/bin/toybox sha256sum " + word(s.Binding.Root+"/artifact.hap") + " | /bin/toybox cut -d ' ' -f 1)\" = " + word(s.Binding.Plan.ArtifactHash) + " ]; " +
		"/bin/toybox rm " + word(s.Binding.Root+"/artifact.hap") + "; fi; /bin/toybox fsync " + word(s.Binding.Root)
	if _, err = p.installationShellVia(ctx, carrier, body, providers.Run); err != nil {
		return "", err
	}
	return "install-source-cleared-after-executor-retirement:" + retirement.Proof, nil
}

func (p *Provider) InspectPreparationInstallation(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device) (providers.PreparationResult, error) {
	switch resource.Kind {
	case "harmony_main_installation", "harmony_test_installation", "harmony_main_install_source", "harmony_test_install_source":
	default:
		return providers.PreparationResult{}, nil
	}
	if resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID {
		return providers.PreparationResult{}, errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	if err := validatePreparationHardwareCarrier(r, carrier); err != nil {
		return providers.PreparationResult{}, err
	}
	test := resource.Kind == "harmony_test_installation" || resource.Kind == "harmony_test_install_source"
	_, key, _, _, _ := preparationInstallationNames(test)
	b, err := preparationInstallationBinding(r, test)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	s, err := p.inspectPreparationInstallationSource(ctx, b, carrier)
	if err != nil {
		if !incompleteInstallation(err) || !sourceDirectoryIdentity(s.Binding.RootIdentity) || s.Binding.Root != sourceRoot(b.Plan) || sourceBaseHash(s.Binding.Plan) != sourceBaseHash(b.Plan) {
			return providers.PreparationResult{Binding: map[string]any{key + "InspectionObservation": s, key + "TerminalUnavailable": err.Error()}}, err
		}
		return providers.PreparationResult{Binding: map[string]any{key + "Evidence": s, key + "TerminalUnavailable": err.Error()}}, nil
	}
	return providers.PreparationResult{Binding: map[string]any{key + "Evidence": s}}, nil
}

func (p *Provider) RetirePreparationInstallation(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device) (providers.PreparationResult, error) {
	switch resource.Kind {
	case "harmony_main_installation", "harmony_test_installation", "harmony_main_install_source", "harmony_test_install_source":
	default:
		return providers.PreparationResult{}, nil
	}
	if resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID {
		return providers.PreparationResult{}, errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	if err := validatePreparationHardwareCarrier(r, carrier); err != nil {
		return providers.PreparationResult{}, err
	}
	test := resource.Kind == "harmony_test_installation" || resource.Kind == "harmony_test_install_source"
	_, key, _, _, _ := preparationInstallationNames(test)
	b, err := preparationInstallationBinding(r, test)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	checkpoint, err := checkpointedPreparationInstallation(r, b, test)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return providers.PreparationResult{Binding: map[string]any{key + "RetirementUnavailable": err.Error()}}, err
	}
	// The caller has persisted this original source observation. Retirement
	// can only acquire its unclaimed gate; it cannot dispatch a package command.
	retired, retireErr := p.retireInstallationOn(ctx, checkpoint.Binding, carrier, providers.Run)
	result := providers.PreparationResult{Binding: map[string]any{key + "RetirementObservation": retired}}
	if retireErr == nil && checkpoint.Binding.Stage == "ready" {
		var receipt []byte
		receipt, retireErr = p.retireUnreservedInstallationPhase(ctx, checkpoint, carrier)
		if receipt != nil {
			result.Binding[key+"PhaseRetirementReceipt"] = receipt
		}
	}
	checkpointObservation := func(s installSourceSnapshot, observationErr error) bool {
		if (observationErr == nil || incompleteInstallation(observationErr)) && len(s.Evidence) > 0 &&
			validateInstallSourceBinding(s.Binding) == nil && sourceDirectoryIdentity(s.Binding.RootIdentity) &&
			s.Binding.Root == sourceRoot(b.Plan) && sourceBaseHash(s.Binding.Plan) == sourceBaseHash(b.Plan) &&
			s.Binding.Plan.ArtifactHash == b.Plan.ArtifactHash && s.Binding.Plan.ArtifactSize == b.Plan.ArtifactSize &&
			(b.RootIdentity == "" || s.Binding.RootIdentity == b.RootIdentity) {
			result.Binding[key+"Evidence"] = s
			return true
		}
		return false
	}
	if checkpoint.Binding.Stage != "ready" {
		checkpointObservation(retired, retireErr)
	}
	// This is a separate observation after the retirement phase, never a
	// repeated retirement dispatch, including when that phase returned an
	// error. A cancelled owner preserves existing observations without new IO.
	inspectErr := ctx.Err()
	if inspectErr == nil {
		var observed installSourceSnapshot
		observed, inspectErr = p.inspectPreparationInstallationSource(ctx, checkpoint.Binding, carrier)
		if !checkpointObservation(observed, inspectErr) && inspectErr == nil {
			inspectErr = errors.New("HARMONY_INSTALL_SOURCE_EVIDENCE_NOT_CHECKPOINTED")
		}
		if inspectErr != nil {
			result.Binding[key+"RetirementInspectionObservation"] = observed
		}
	}
	err = errors.Join(retireErr, inspectErr)
	if err != nil {
		result.Binding[key+"RetirementUnavailable"] = err.Error()
	}
	return result, err
}
