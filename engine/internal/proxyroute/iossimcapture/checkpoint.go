package iossimcapture

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
)

const CheckpointContract = "mac_app_proxy_source_prefix_v1"

type CheckpointBudgets struct {
	HeldBytes     uint64 `json:"heldBytes"`
	Sources       uint64 `json:"sources"`
	DurationNanos uint64 `json:"durationNanos"`
}

type CheckpointExpected struct {
	CutEpoch              uint64 `json:"cutEpoch"`
	RosterSHA256          string `json:"rosterSha256"`
	ProducerReceiptSHA256 string `json:"producerReceiptSha256"`
}

type CheckpointRequest struct {
	Contract                string              `json:"contract"`
	CheckpointID            string              `json:"checkpointID"`
	Budgets                 *CheckpointBudgets  `json:"budgets,omitempty"`
	Expected                *CheckpointExpected `json:"expected,omitempty"`
	HostCommitReceiptSHA256 string              `json:"hostCommitReceiptSha256,omitempty"`
	Reason                  string              `json:"reason,omitempty"`
}

func checkpointIDValid(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func checkpointDigestValid(value string) bool {
	if len(value) != 64 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func (r RegistryRequest) validateCheckpoint() error {
	isCheckpoint := r.Action == "checkpoint-begin" || r.Action == "checkpoint-status" || r.Action == "checkpoint-release" || r.Action == "checkpoint-cancel"
	if !isCheckpoint {
		if r.Checkpoint != nil {
			return errors.New("HOST_CAPTURE_CHECKPOINT_NOT_ALLOWED")
		}
		return nil
	}
	c := r.Checkpoint
	if c == nil || c.Contract != CheckpointContract || !checkpointIDValid(c.CheckpointID) || !checkpointIDValid(r.JournalID) || r.SessionID == "" || r.CaptureID == "" || r.Generation == "" || !checkpointDigestValid(r.ConfigurationHash) || r.Registry.ProviderEpoch == "" {
		return errors.New("HOST_CAPTURE_CHECKPOINT_IDENTITY_REQUIRED")
	}
	valid := false
	switch r.Action {
	case "checkpoint-begin":
		valid = c.Budgets != nil && c.Budgets.HeldBytes > 0 && c.Budgets.Sources > 0 && c.Budgets.DurationNanos > 0 && c.Budgets.DurationNanos <= uint64(1<<63-1) && c.Expected == nil && c.HostCommitReceiptSHA256 == "" && c.Reason == ""
	case "checkpoint-status":
		valid = c.Budgets == nil && c.Expected == nil && c.HostCommitReceiptSHA256 == "" && c.Reason == ""
	case "checkpoint-release":
		valid = c.Budgets == nil && c.Expected != nil && c.Expected.CutEpoch > 0 && checkpointDigestValid(c.Expected.RosterSHA256) && checkpointDigestValid(c.Expected.ProducerReceiptSHA256) && checkpointDigestValid(c.HostCommitReceiptSHA256) && c.Reason == ""
	case "checkpoint-cancel":
		valid = c.Budgets == nil && c.Expected == nil && c.HostCommitReceiptSHA256 == "" && c.Reason != "" && len(c.Reason) <= 512
	}
	if !valid {
		return errors.New("HOST_CAPTURE_CHECKPOINT_REQUEST_INVALID")
	}
	return nil
}

// ProducerReady proves only a finite native input prefix. The host must still
// bind wire/TLS/parser and durable first-publication evidence to this receipt.
type CheckpointStatus struct {
	Contract                string `json:"contract"`
	CheckpointID            string `json:"checkpointID"`
	CheckpointState         string `json:"checkpointState"`
	ReleaseState            string `json:"releaseState"`
	Revision                uint64 `json:"revision"`
	CutEpoch                uint64 `json:"cutEpoch"`
	NextEpoch               uint64 `json:"nextEpoch"`
	MarkerOrdinal           uint64 `json:"markerOrdinal"`
	SourceCount             uint64 `json:"sourceCount"`
	HeldBytes               uint64 `json:"heldBytes"`
	HeldSources             uint64 `json:"heldSources"`
	DeadlineMonotonicNanos  uint64 `json:"deadlineMonotonicNanos"`
	RosterSHA256            string `json:"rosterSha256"`
	ProducerReceiptSHA256   string `json:"producerReceiptSha256"`
	HostCommitReceiptSHA256 string `json:"hostCommitReceiptSha256"`
	SealSequence            uint64 `json:"sealSequence"`
	JournalThrough          uint64 `json:"journalThrough"`
	FailureReason           string `json:"failureReason"`
}

func (s *CheckpointStatus) UnmarshalJSON(data []byte) error {
	type wire CheckpointStatus
	var value wire
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for _, key := range []string{"contract", "checkpointID", "checkpointState", "releaseState", "revision", "cutEpoch", "nextEpoch", "markerOrdinal", "sourceCount", "heldBytes", "heldSources", "deadlineMonotonicNanos", "rosterSha256", "producerReceiptSha256", "hostCommitReceiptSha256", "sealSequence", "journalThrough", "failureReason"} {
		if raw, ok := fields[key]; !ok || string(raw) == "null" {
			return errors.New("HOST_CAPTURE_CHECKPOINT_CURRENT_FIELDS_REQUIRED")
		}
	}
	if value.Contract != CheckpointContract || !checkpointIDValid(value.CheckpointID) || value.Revision == 0 || value.CutEpoch == 0 || value.NextEpoch <= value.CutEpoch || value.NextEpoch != value.CutEpoch+1 || value.MarkerOrdinal == 0 || value.DeadlineMonotonicNanos == 0 || value.JournalThrough == 0 || value.JournalThrough < value.SealSequence {
		return errors.New("HOST_CAPTURE_CHECKPOINT_RECEIPT_INVALID")
	}
	if value.ReleaseState != "held" && value.ReleaseState != "released" && value.ReleaseState != "unresolved" {
		return errors.New("HOST_CAPTURE_CHECKPOINT_RELEASE_INVALID")
	}
	for _, digest := range []string{value.RosterSHA256, value.ProducerReceiptSHA256, value.HostCommitReceiptSHA256} {
		if digest != "" && !checkpointDigestValid(digest) {
			return errors.New("HOST_CAPTURE_CHECKPOINT_DIGEST_INVALID")
		}
	}
	if value.ReleaseState == "held" && value.HostCommitReceiptSHA256 != "" {
		return errors.New("HOST_CAPTURE_CHECKPOINT_RELEASE_NOT_OBSERVED")
	}
	switch value.CheckpointState {
	case "settling":
		if value.ReleaseState != "held" || value.FailureReason != "" || value.SealSequence != 0 || value.RosterSHA256 != "" || value.ProducerReceiptSHA256 != "" {
			return errors.New("HOST_CAPTURE_CHECKPOINT_SETTLING_INVALID")
		}
	case "producer_ready":
		if value.SealSequence == 0 || value.FailureReason != "" || !checkpointDigestValid(value.RosterSHA256) || !checkpointDigestValid(value.ProducerReceiptSHA256) || value.ReleaseState == "unresolved" || (value.ReleaseState == "released" && !checkpointDigestValid(value.HostCommitReceiptSHA256)) {
			return errors.New("HOST_CAPTURE_CHECKPOINT_PREFIX_INVALID")
		}
	case "incomplete":
		if value.FailureReason == "" {
			return errors.New("HOST_CAPTURE_CHECKPOINT_FAILURE_REQUIRED")
		}
	default:
		return errors.New("HOST_CAPTURE_CHECKPOINT_STATE_INVALID")
	}
	if value.ReleaseState == "released" && (value.HeldBytes != 0 || value.HeldSources != 0) {
		return errors.New("HOST_CAPTURE_CHECKPOINT_HOLD_UNRELEASED")
	}
	*s = CheckpointStatus(value)
	return nil
}
