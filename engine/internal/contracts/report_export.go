package contracts

// ExportFailureReceipt identifies only the resources of this export attempt.
// An empty ArchiveID means reservation was never dispatched for this request.
// Retired is true only after confirmed cleanup, or before any dispatch.
type ExportFailureReceipt struct {
	ArchiveID string `json:"archiveId,omitempty"`
	RunID     string `json:"runId"`
	Retired   bool   `json:"retired"`
}
