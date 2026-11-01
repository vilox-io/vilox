package orchestrator

import "dev.vilox/engine/internal/contracts"

const publicHistoryLimit = 8

// History is context only. It never contains action params, native handles or
// observations that could authorize a later input.
type publicActionRecord struct {
	Operation         string   `json:"operation"`
	PublicExplanation string   `json:"publicExplanation"`
	Result            string   `json:"result"`
	EvidenceRefs      []string `json:"evidenceRefs"`
}

type publicActionHistory struct{ records []publicActionRecord }

func (h *publicActionHistory) Native(input contracts.NativeInput, operation, explanation string, refs ...string) {
	if input.InputID == "" {
		return
	}
	switch input.Settlement {
	case "settled_ok", "settled_error", "rejected_before_effect":
		h.append(publicActionRecord{operation, explanation, input.Settlement, refs})
	}
}

// Call only after a read-only wait has actually completed, never on cancellation.
func (h *publicActionHistory) Wait(explanation string, refs ...string) {
	h.append(publicActionRecord{"wait", explanation, "completed", refs})
}

func (h *publicActionHistory) append(record publicActionRecord) {
	record.EvidenceRefs = append([]string(nil), record.EvidenceRefs...)
	h.records = append(h.records, record)
	if len(h.records) > publicHistoryLimit {
		h.records = append([]publicActionRecord(nil), h.records[len(h.records)-publicHistoryLimit:]...)
	}
}

func (h publicActionHistory) Context() []publicActionRecord {
	result := make([]publicActionRecord, len(h.records))
	for i, record := range h.records {
		// Preserve the original bounded explanation in the model history.
		explanation := []rune(record.PublicExplanation)
		if len(explanation) > 300 {
			explanation = explanation[:300]
		}
		record.PublicExplanation = string(explanation)
		record.EvidenceRefs = append([]string(nil), record.EvidenceRefs...)
		result[i] = record
	}
	return result
}
