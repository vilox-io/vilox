package netplane

import (
	"encoding/hex"
	"encoding/json"
	"errors"
)

// These facts are emitted only when the original net/http owner has joined
// its actual zero-byte read and restored its deadline. The domain and kind
// distinguish a CONNECT parent's Hijack from its child's response cleanup.
type retiredReadInterrupt struct {
	Contract         string                    `json:"contract"`
	DomainID         string                    `json:"domainId"`
	Kind             string                    `json:"kind"`
	Read             inputCheckpointReadResult `json:"read"`
	Client           inputCheckpointPrefix     `json:"client"`
	ReadJoined       bool                      `json:"readJoined"`
	DeadlineRestored bool                      `json:"deadlineRestored"`
}

// This qualification belongs to the original server idle read. Its deadline
// and zero-byte ticket are frozen before Close joins and restores that reader.
// It bounds parser input; it never supplies a peer EOF.
type http1IdleReadQualification struct {
	Contract         string                    `json:"contract"`
	DomainID         string                    `json:"domainId"`
	Read             inputCheckpointReadResult `json:"read"`
	Client           inputCheckpointPrefix     `json:"client"`
	DeadlineUnixNano int64                     `json:"deadlineUnixNano"`
	ObservedUnixNano int64                     `json:"observedUnixNano"`
	ReadJoined       bool                      `json:"readJoined"`
	DeadlineRestored bool                      `json:"deadlineRestored"`
	SourceDrained    bool                      `json:"sourceDrained"`
}

func (c *retiringTunnelHTTPConn) observeHTTP1IdleRead(now int64) {
	if tlsCheckpointOwner(c.Conn) != nil || c.inputDomainID == "" || c.http1 == nil || c.http1.failure != "" {
		return
	}
	q := &http1IdleReadQualification{Contract: "go_http1_original_idle_read_v1", DomainID: c.inputDomainID,
		Read:             c.result.lastOriginalRead,
		Client:           inputCheckpointPrefix{Bytes: c.result.applicationReadBytes, SHA256: hex.EncodeToString(c.http1ApplicationDigest.Sum(nil))},
		DeadlineUnixNano: c.readDeadline.UnixNano(), ObservedUnixNano: now}
	raw, err := json.Marshal(q)
	if err != nil || !c.http1.prefix.pool.acquire(c.http1.prefix.workspace, len(raw)) {
		return
	}
	c.readInterruptCharge += len(raw)
	c.result.http1IdleQualification = q
}

func verifyHTTP1IdleRead(p *retiredProtocolInputFacts) bool {
	q := p.IdleRead
	if q == nil {
		return p.ReadEnd != "http1_idle_deadline"
	}
	if p.TLS != nil || p.Connect != nil || p.HTTP1 == nil || p.HTTP2 != nil || p.ReadEnd != "http1_idle_deadline" || p.OwnedReadInterrupt ||
		q.Contract != "go_http1_original_idle_read_v1" || q.DomainID != p.DomainID || q.Read != p.Read || q.Client != p.Client ||
		q.Read.Ticket == 0 || q.Read.Bytes != 0 || q.Read.Error == "" || q.DeadlineUnixNano <= 0 || q.ObservedUnixNano < q.DeadlineUnixNano ||
		!q.ReadJoined || !q.DeadlineRestored || !q.SourceDrained {
		return false
	}
	for _, f := range p.ReadInterrupts {
		if f.Read.Ticket >= q.Read.Ticket {
			return false
		}
	}
	return true
}

// Caller holds c.mu and supplies the actual confirmed error object. TLS H1
// keeps its existing record/application/wire interrupt inventory instead.
func (c *retiringTunnelHTTPConn) recordPlainReadInterrupt(kind string, original error) {
	if tlsCheckpointOwner(c.Conn) != nil || c.http1 == nil || c.http1.failure != "" || c.inputDomainID == "" || original == nil ||
		c.result.lastOriginalRead.Ticket == 0 || c.result.lastOriginalRead.Bytes != 0 ||
		!errors.Is(original, c.result.lastOriginalReadErr) {
		return
	}
	fact := retiredReadInterrupt{
		Contract: "go_http_owned_read_interrupt_v1", DomainID: c.inputDomainID, Kind: kind,
		Read:       c.result.lastOriginalRead,
		Client:     inputCheckpointPrefix{Bytes: c.result.applicationReadBytes, SHA256: hex.EncodeToString(c.http1ApplicationDigest.Sum(nil))},
		ReadJoined: true, DeadlineRestored: true,
	}
	raw, err := json.Marshal(fact)
	if err != nil || !c.http1.prefix.pool.acquire(c.http1.prefix.workspace, len(raw)) {
		return // the full interrupt-count check refuses an incomplete inventory
	}
	c.readInterruptCharge += len(raw)
	c.result.readInterrupts = append(c.result.readInterrupts, fact)
	c.result.readInterruptOriginals = append(c.result.readInterruptOriginals, c.result.lastOriginalReadErr)
}

func verifyRetiredReadInterrupts(p *retiredProtocolInputFacts) bool {
	var ticket uint64
	var size int64
	for index, f := range p.ReadInterrupts {
		if f.Contract != "go_http_owned_read_interrupt_v1" || f.DomainID != p.DomainID || !f.ReadJoined || !f.DeadlineRestored ||
			f.Read.Ticket <= ticket || f.Read.Bytes != 0 || f.Read.Error == "" || f.Client.Bytes < size ||
			f.Client.Bytes > p.Client.Bytes || !validLowerSHA256(f.Client.SHA256) ||
			f.Client.Bytes == p.Client.Bytes && f.Client.SHA256 != p.Client.SHA256 {
			return false
		}
		if p.Connect != nil {
			header := inputCheckpointPrefix{Bytes: p.Connect.Handoff.HeaderBytes, SHA256: p.Connect.Handoff.HeaderSHA256}
			if f.Client.Bytes > header.Bytes || f.Kind != "hijack" && f.Kind != "http1_background_abort" ||
				f.Kind == "hijack" && (index != len(p.ReadInterrupts)-1 || f.Client != header) ||
				f.Kind == "http1_background_abort" && index >= len(p.Connect.HeaderPublications) {
				return false
			}
		} else if f.Kind != "http1_background_abort" || p.TLS != nil || p.HTTP1 == nil || int64(len(p.ReadInterrupts)) > p.HTTP1.AdmittedRequests || f.Read.Ticket > p.Read.Ticket {
			return false
		}
		ticket, size = f.Read.Ticket, f.Client.Bytes
	}
	return true
}

func (p *retiredProtocolInputFacts) lastReadIsHTTP1Abort() bool {
	if p == nil || p.TLS != nil || p.HTTP1 == nil || len(p.ReadInterrupts) == 0 {
		return false
	}
	f := p.ReadInterrupts[len(p.ReadInterrupts)-1]
	return f.Kind == "http1_background_abort" && f.DomainID == p.DomainID && f.Read == p.Read && f.Client == p.Client
}

// Ordered raw errors are compared only after their producers proved error
// object ownership. Text/count consistency cannot establish that ownership.
func retiredReadInterruptErrors(p *retiredProtocolInputFacts) []error {
	if p == nil {
		return nil
	}
	var out []error
	for _, f := range p.ReadInterrupts {
		out = append(out, errors.New(f.Read.Error))
	}
	if p.IdleRead != nil {
		out = append(out, errors.New(p.IdleRead.Read.Error))
	}
	if p.Connect != nil {
		out = append(out, retiredReadInterruptErrors(p.Connect.Child)...)
	} else if p.TLS != nil {
		if history := p.TLS.HTTP1Interrupts; history != nil {
			for _, entry := range history.Entries {
				out = append(out, errors.New(entry.WireRead.Error))
			}
		}
		if p.ReadEnd == "deadline" {
			out = append(out, errors.New(p.TLS.WireRead.Error))
		}
	} else if p.ReadEnd == "deadline" {
		out = append(out, errors.New(p.Read.Error))
	}
	return out
}

func retiredReadInterruptErrorText(p *retiredProtocolInputFacts) (int64, string) {
	all := retiredReadInterruptErrors(p)
	if joined := errors.Join(all...); joined != nil {
		return int64(len(all)), joined.Error()
	}
	return 0, ""
}

func hasRetiredReadInterrupts(p *retiredProtocolInputFacts) bool {
	return p != nil && (p.IdleRead != nil || len(p.ReadInterrupts) != 0 || p.Connect != nil && hasRetiredReadInterrupts(p.Connect.Child))
}

func retiredReadInterruptFieldsPresent(raw map[string]json.RawMessage) bool {
	value, exists := raw["readInterrupts"]
	if !exists {
		return true
	}
	var entries []json.RawMessage
	if json.Unmarshal(value, &entries) != nil || len(entries) == 0 {
		return false
	}
	for _, entry := range entries {
		if !requiredJSONFields(entry, "contract", "domainId", "kind", "read", "client", "readJoined", "deadlineRestored") {
			return false
		}
		var f map[string]json.RawMessage
		if json.Unmarshal(entry, &f) != nil || !requiredJSONFields(f["read"], "ticket", "bytes", "error") || !requiredJSONFields(f["client"], "bytes", "sha256") {
			return false
		}
	}
	return true
}
