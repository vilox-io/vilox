package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"

	"dev.vilox/engine/internal/contracts"
)

// Export preserves the Engine's exact replay archive bytes. Re-encoding JSON
// here would change the asset subsequently frozen by net.replay.
func writeNetworkRecordingExport(raw json.RawMessage, workspace, destination string) (contracts.EvidenceItem, error) {
	var payload contracts.EvidencePayload
	if err := contracts.DecodeJSON(raw, &payload); err != nil {
		return payload.Item, err
	}
	item := payload.Item
	if item.WorkspaceID != workspace || item.Kind != "network_replay_archive" || item.EvidenceID == "" || item.Truncated {
		return item, errors.New("NETWORK_RECORDING_ARCHIVE_INVALID")
	}
	body, err := base64.StdEncoding.Strict().DecodeString(payload.Base64)
	if err != nil {
		return item, errors.New("NETWORK_RECORDING_ARCHIVE_INVALID")
	}
	sum := sha256.Sum256(body)
	if hex.EncodeToString(sum[:]) != item.Hash || strconv.FormatInt(int64(len(body)), 10) != item.Size {
		return item, errors.New("NETWORK_RECORDING_ARCHIVE_HASH_MISMATCH")
	}
	var archive contracts.NetworkReplayArchive
	if err := contracts.DecodeJSON(body, &archive); err != nil {
		return item, errors.New("NETWORK_RECORDING_ARCHIVE_INVALID")
	}
	if err := contracts.Validate("NetworkReplayArchive", archive); err != nil {
		return item, errors.New("NETWORK_RECORDING_ARCHIVE_INVALID")
	}
	if destination == "" {
		return item, errors.New("network recording export requires an explicit --output NEW_FILE")
	}
	return item, writeNewReportFile(destination, body)
}
