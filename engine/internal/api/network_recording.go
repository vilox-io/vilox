package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

func (s *Server) exportNetworkRecording(ctx context.Context, workspace, id string) (any, error) {
	var raw json.RawMessage
	if _, err := s.Store.GetInWorkspace(ctx, "network_recording", id, workspace, &raw); err != nil {
		return nil, err
	}
	var recording contracts.NetworkRecording
	if err := json.Unmarshal(raw, &recording); err != nil {
		return nil, err
	}
	if recording.RecordingID != id || recording.State != "complete" || recording.ArchiveEvidenceID == "" || recording.ArchiveHash == "" {
		return nil, errors.New("NETWORK_RECORDING_NOT_COMPLETE")
	}
	body, item, release, err := s.Evidence.ReadOwned(ctx, recording.ArchiveEvidenceID, workspace)
	if err != nil {
		return nil, err
	}
	if item.Kind != "network_replay_archive" || item.Truncated || item.Hash != recording.ArchiveHash || digest.Hash(body) != recording.ArchiveHash {
		release()
		return nil, errors.New("NETWORK_RECORDING_ARCHIVE_MISMATCH")
	}
	return ownedResponse{value: contracts.EvidencePayload{Item: item, Base64: base64.StdEncoding.EncodeToString(body)}, release: release}, nil
}
