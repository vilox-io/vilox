package netplane

import (
	"context"
	"reflect"
	"strconv"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

type preparedRecordingTerminalReceipt struct {
	refs   hostCaptureTCPConnectionRefs
	record store.NetworkTransportEvidenceRecord
	host   *tcpHostReceipt
	unpin  func()
}

type recordingTerminalReceipts struct {
	binding   contracts.Binding
	pool      *captureMemory
	workspace string
	prepared  map[string]preparedRecordingTerminalReceipt
	charge    int
	hits      int
}

func (p *recordingTerminalReceipts) close() {
	for _, receipt := range p.prepared {
		receipt.unpin()
	}
	clear(p.prepared)
	p.pool.release(p.workspace, p.charge)
	p.charge = 0
}

// Read retired host evidence before the producer starts its short native hold.
// This does not assign a source to the cut. The held inventory, exact transport
// owner and receipt lookup still decide membership, and the original native
// terminal, parser facts and request publications still have to join.
func (n *Netplane) preflightRecordingTerminalReceipts(ctx context.Context, r *hostCaptureRecord) error {
	pages, _ := ctx.Value(hostCaptureReceiptPagesKey{}).(*hostCaptureReceiptPages)
	if pages == nil || pages.terminalReceipts == nil {
		return nil
	}
	p := pages.terminalReceipts
	sequence, err := n.DB.Seq(ctx)
	if err != nil {
		return err
	}
	through, err := strconv.ParseInt(sequence, 10, 64)
	if err != nil {
		return err
	}
	// Leave room for the native tail, live leases and prefix serialization.
	budget := p.pool.available(p.workspace) / 3
	p.prepared = make(map[string]preparedRecordingTerminalReceipt)
	for connection, refs := range r.SourceCursor.TCPConnections {
		if err := ctx.Err(); err != nil {
			return err
		}
		if p.charge >= budget {
			break
		}
		if refs.Connected.EventID == "" || refs.Closed.EventID == "" || refs.Closed.Sequence > r.SourceCursor.After {
			continue
		}
		record, err := n.DB.NetworkTCPHostReceipt(ctx, p.workspace, p.binding.BindingID, connection, through)
		if err != nil || record == nil || !record.MatchesBinding(p.workspace, p.binding) {
			continue // if selected at the cut, its original lookup still applies
		}
		id := record.EvidenceRefs[0]
		unpin := n.Evidence.Lease(id)
		body, item, release, err := n.Evidence.ReadOwned(ctx, id, p.workspace)
		if err != nil {
			unpin()
			continue
		}
		charge := len(body)*2 + 1024
		if charge > budget-p.charge || !p.pool.acquire(p.workspace, charge) {
			release()
			unpin()
			continue
		}
		host, err := validateTCPHostReceipt(body, item, p.workspace, *record)
		release()
		if err != nil {
			p.pool.release(p.workspace, charge)
			unpin()
			continue
		}
		p.charge += charge
		p.prepared[connection] = preparedRecordingTerminalReceipt{refs: refs, record: *record, host: host, unpin: unpin}
	}
	return ctx.Err()
}

func (n *Netplane) recordingTerminalReceipt(ctx context.Context, workspace string, source hostRecordingNativeSource, record store.NetworkTransportEvidenceRecord) (*tcpHostReceipt, error) {
	if pages, _ := ctx.Value(hostCaptureReceiptPagesKey{}).(*hostCaptureReceiptPages); pages != nil && pages.terminalReceipts != nil {
		p := pages.terminalReceipts
		if prepared, ok := p.prepared[source.ConnectionID]; ok && p.workspace == workspace &&
			prepared.refs == (hostCaptureTCPConnectionRefs{Selected: source.Selected, Connected: source.Connected, Closed: source.Closed}) && reflect.DeepEqual(prepared.record, record) {
			p.hits++
			return prepared.host, nil
		}
	}
	return n.verifyTCPHostReceipt(ctx, workspace, record)
}
