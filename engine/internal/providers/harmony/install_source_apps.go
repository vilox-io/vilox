package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"errors"
)

func checkpointForInstallation(owner providers.AppInstallationOwner, b installSourceBinding) providers.AppInstallationCheckpoint {
	raw, _ := json.Marshal(b)
	return providers.AppInstallationCheckpoint{Kind: harmonyInstallationSource, SourceID: owner.SourceID, OperationID: owner.OperationID, RequestHash: owner.RequestHash, Deadline: owner.Deadline, Binding: raw}
}
func checkpointInstallationResult(c providers.AppInstallationCheckpoint, s installSourceSnapshot) providers.AppInstallationCheckpoint {
	c.Evidence = s.Evidence
	c.TerminalReceipt = append([]byte(nil), s.TerminalReceipt...)
	c.Outcome, c.Proof, c.ProducerClosed, c.MaterialClosed = s.Outcome, s.Proof, s.ProducerClosed, s.MaterialClosed
	if s.Outcome == "settled_error" {
		c.ErrorCode = s.terminalFailureCode()
	}
	return c
}

func (s installSourceSnapshot) terminalFailureCode() string {
	if len(s.Phases) > 0 {
		phase := s.Phases[len(s.Phases)-1]
		if phase.Outcome == "settled_error" && phase.ErrorCode != "" {
			return phase.ErrorCode
		}
	}
	return "HARMONY_INSTALL_FAILED"
}
func (p *Provider) executeInstallationApp(ctx context.Context, d contracts.Device, r providers.AppRequest, commands providers.AppCommands) (string, error) {
	recorder, ok := commands.(providers.AppInstallationRecorder)
	if !ok {
		return "", providers.RejectApp(errors.New("APP_INSTALLATION_CHECKPOINT_REQUIRED"))
	}
	owner := recorder.InstallationOwner()
	hash, size, err := frozenInstallationArtifact(r.Artifact)
	if err != nil {
		return "", providers.RejectApp(err)
	}
	plan := installSourcePlan{SourceID: owner.SourceID, OwnerKind: "management", OwnerID: owner.OperationID, WorkspaceID: owner.WorkspaceID, RequestHash: owner.RequestHash, Device: d, Operation: "install", AppID: r.AppID, Artifact: r.Artifact, ArtifactHash: hash, ArtifactSize: size, Deadline: owner.Deadline}
	b, err := plannedInstallSource(plan)
	if err != nil {
		return "", providers.RejectApp(err)
	}
	c := checkpointForInstallation(owner, b)
	// This sync precedes directory creation, upload and source launch. A crash
	// before the next checkpoint still leaves the same deterministic task owner.
	if err = recorder.CheckpointInstallation(c); err != nil {
		return "", err
	}
	b, prepareErr := p.prepareInstallation(ctx, plan, commands.Run)
	c = checkpointForInstallation(owner, b)
	if err = recorder.CheckpointInstallation(c); err != nil {
		return "", err
	}
	if prepareErr != nil {
		return "", prepareErr
	}
	if err = p.dispatchInstallation(ctx, b, commands.Run); err != nil {
		original := err
		c = checkpointInstallationResult(c, installationFailureSnapshot(b, original))
		if checkpointErr := recorder.CheckpointInstallation(c); checkpointErr != nil {
			return "", errors.Join(original, checkpointErr)
		}
		return "", err
	}
	snapshot, err := p.awaitInstallation(ctx, b)
	if err != nil {
		return "", err
	}
	c = checkpointInstallationResult(c, snapshot)
	if err = recorder.CheckpointInstallation(c); err != nil {
		return "", err
	}
	snapshot, err = p.closeInstallationMaterial(ctx, snapshot, commands.Run)
	if err != nil {
		return "", err
	}
	c = checkpointInstallationResult(c, snapshot)
	if err = recorder.CheckpointInstallation(c); err != nil {
		return "", err
	}
	switch snapshot.Outcome {
	case "settled_ok":
		return snapshot.Proof, nil
	case "settled_error":
		return "", &providers.AppTerminalError{Code: snapshot.terminalFailureCode(), Proof: snapshot.Proof}
	default:
		return "", errors.New("HARMONY_INSTALL_SOURCE_OUTCOME_UNCONFIRMED")
	}
}
