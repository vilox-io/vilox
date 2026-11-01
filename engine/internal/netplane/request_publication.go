package netplane

import (
	"errors"
	"strconv"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
)

// The request reader publishes bytes it owns at the exact end of the upload.
// A slow upstream response therefore cannot delay request assertions/capture.
// It never reads mutable response fields or a buffer owned by another producer.
func (record *flowCapture) publishRequestBody(body *capture) (result error) {
	defer func() {
		if result != nil {
			record.publicationFailed(result)
		}
	}()
	record.commitGate.Lock()
	defer record.commitGate.Unlock()
	var flow contracts.Flow
	revision, err := record.n.DB.GetInWorkspace(record.ctx, "flow", record.flow.FlowID, record.l.workspaceID, &flow)
	if err != nil {
		return err
	}
	if flow.BindingID != record.binding.Info.BindingID || flow.Lifecycle != "open" {
		return errors.New("NETWORK_REQUEST_OWNER_CHANGED")
	}
	flow.RequestComplete, flow.RequestHash, flow.RequestSize = true, body.digest(), strconv.FormatInt(body.total, 10)
	flow.Truncated = flow.Truncated || body.truncated
	writes := []evidence.StageWrite{}
	if body.prefix.Len() > 0 && !body.truncated {
		writes = append(writes, evidence.StageWrite{Kind: "request_body", Body: body.prefix.Bytes()})
	}
	items, release, err := record.n.Evidence.PutStagePinned(record.ctx, record.l.workspaceID, writes, func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
		if len(items) > 0 {
			flow.RequestBodyRef = items[0].EvidenceID
		}
		return []store.Doc{{Kind: "flow", ID: flow.FlowID, Workspace: record.l.workspaceID, Value: flow, Expected: &revision}}, []store.EventData{{Workspace: record.l.workspaceID, Kind: "flow.updated", Subject: flow.FlowID}}, nil
	})
	if err != nil {
		return err
	}
	if len(items) > 0 {
		body.bodyRef = items[0].EvidenceID
	}
	record.pins = append(record.pins, release)
	return nil
}
