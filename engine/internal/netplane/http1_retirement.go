package netplane

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"net/http"

	"dev.vilox/engine/internal/store"
)

// HTTP/1's bufio reader is private to net/http. Independently parse the exact
// finite source prefix with that same public parser, then match its request
// sequence to actual server handler admission. A zero socket-drain tail cannot
// establish how much of net/http's private read-ahead was a complete request.
type http1RequestPrefixFacts struct {
	Producer             string `json:"producer"`
	ClientBytes          int64  `json:"clientBytes"`
	ClientSHA256         string `json:"clientSha256"`
	ParserConsumedBytes  int64  `json:"parserConsumedBytes"`
	RequestBoundary      bool   `json:"requestBoundary"`
	ParserAcknowledged   bool   `json:"parserAcknowledged"`
	AdmittedRequests     int64  `json:"admittedRequests"`
	ReturnedRequests     int64  `json:"returnedRequests"`
	AbortedRequests      int64  `json:"abortedRequests"`
	UpgradedRequests     int64  `json:"upgradedRequests"`
	UpgradeRequestSHA256 string `json:"upgradeRequestSha256"`
	ParsedRequests       int64  `json:"parsedRequests"`
	AcknowledgedSHA256   string `json:"acknowledgedSha256"`
	ParsedSHA256         string `json:"parsedSha256"`
	RetainedComplete     bool   `json:"retainedComplete"`
	Error                string `json:"error"`
}

type http1Retirement struct {
	prefix                                  captureBuffer
	bytes                                   int64
	digest                                  hash.Hash
	acknowledgments                         hash.Hash
	admitted, returned, aborted, upgraded   int64
	failure                                 string
	lastRequestSHA256, upgradeRequestSHA256 string
	domainID                                string
	admissionTickets                        []*requestAdmissionTicket
}

func newHTTP1Retirement(pool *captureMemory, workspace string) *http1Retirement {
	return &http1Retirement{prefix: captureBuffer{pool: pool, workspace: workspace}, digest: sha256.New(), acknowledgments: sha256.New()}
}

// Called under the original connection owner's lock, after the actual Read.
// Budget loss makes this proof unavailable; forwarding never waits or retries.
func (h *http1Retirement) observe(raw []byte) {
	h.bytes += int64(len(raw))
	_, _ = h.digest.Write(raw)
	if h.failure == "" && !h.prefix.append(raw) {
		h.failure = "HTTP1_PREFIX_RETENTION_UNCONFIRMED"
		h.prefix.close()
	}
}

func (h *http1Retirement) handoff(buffered []byte) error {
	if h.failure != "" || len(buffered) > h.prefix.Len() || !bytes.Equal(h.prefix.Bytes()[h.prefix.Len()-len(buffered):], buffered) {
		return errors.New("HTTP1_UPGRADE_BOUNDARY_UNCONFIRMED")
	}
	h.prefix.data = h.prefix.data[:h.prefix.Len()-len(buffered)]
	h.bytes = int64(h.prefix.Len())
	h.digest = sha256.New()
	_, _ = h.digest.Write(h.prefix.Bytes())
	return nil
}

func http1RequestAcknowledgment(r *http.Request, digest io.Writer) error {
	headers := r.Header.Clone()
	headers.Del("Host") // net/http.Server removes Host after readRequest.
	metadata := struct {
		Method, RequestURI, Proto, Host string
		ContentLength                   int64
		TransferEncoding                []string
		Headers                         http.Header
	}{r.Method, r.RequestURI, r.Proto, r.Host, r.ContentLength, r.TransferEncoding, headers}
	raw, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	_, _ = digest.Write(raw)
	_, _ = digest.Write([]byte{'\n'})
	return nil
}

func (h *http1Retirement) admittedRequest(r *http.Request) *http.Request {
	h.admitted++
	var writer io.Writer = h.acknowledgments
	var upgradeHash hash.Hash
	if isTunnelH2CUpgrade(r) {
		upgradeHash = sha256.New()
		writer = io.MultiWriter(writer, upgradeHash)
	}
	if err := http1RequestAcknowledgment(r, writer); err != nil && h.failure == "" {
		h.failure = err.Error()
	}
	if upgradeHash != nil {
		h.lastRequestSHA256 = hex.EncodeToString(upgradeHash.Sum(nil))
	}
	if h.domainID != "" {
		r = admitRequestPublication(r, h.domainID, uint64(h.admitted))
		// Prefix retention failure already makes the live inventory unknown;
		// do not grow an unbounded ticket roster after losing that prefix.
		if h.failure == "" {
			h.admissionTickets = append(h.admissionTickets, requestPublicationAdmission(r))
		}
	}
	return r
}

// Called only after the original protocol reader is joined. The in-memory
// parser never reads the device/socket or substitutes its EOF for source EOF.
func (h *http1Retirement) finish(hijacked bool) *http1RequestPrefixFacts {
	defer h.prefix.close()
	return parseHTTP1Prefix(h.prefixFacts(), h.prefix.Bytes(), hijacked, true)
}

func (h *http1Retirement) prefixFacts() *http1RequestPrefixFacts {
	facts := &http1RequestPrefixFacts{Producer: "go_http1_client_request_prefix_v1",
		ClientBytes: h.bytes, ClientSHA256: hex.EncodeToString(h.digest.Sum(nil)),
		AdmittedRequests: h.admitted, ReturnedRequests: h.returned,
		AbortedRequests: h.aborted, UpgradedRequests: h.upgraded, UpgradeRequestSHA256: h.upgradeRequestSHA256,
		AcknowledgedSHA256: hex.EncodeToString(h.acknowledgments.Sum(nil)),
		RetainedComplete:   h.failure == "" && int64(h.prefix.Len()) == h.bytes, Error: h.failure}
	return facts
}

// Copy under the original owner's lock, parse after releasing that lock. This
// neither retires the live reader nor releases its original prefix retention.
type http1CheckpointSnapshot struct {
	prefix   captureBuffer
	facts    *http1RequestPrefixFacts
	domainID string
	tickets  []*requestAdmissionTicket
}

func (h *http1Retirement) checkpointSnapshot() *http1CheckpointSnapshot {
	s := &http1CheckpointSnapshot{prefix: captureBuffer{pool: h.prefix.pool, workspace: h.prefix.workspace}, facts: h.prefixFacts()}
	s.domainID = h.domainID
	s.tickets = append([]*requestAdmissionTicket(nil), h.admissionTickets...)
	s.facts.Producer = "go_http1_live_request_prefix_v1"
	if s.facts.RetainedComplete && !s.prefix.append(h.prefix.Bytes()) {
		s.facts.RetainedComplete = false
		s.facts.Error = "HTTP1_CHECKPOINT_RETENTION_UNCONFIRMED"
	}
	return s
}

func (s *http1CheckpointSnapshot) admissions() ([]store.NetworkRequestAdmission, []*requestAdmissionTicket, error) {
	facts := make([]store.NetworkRequestAdmission, 0, len(s.tickets))
	if s.domainID == "" || int64(len(s.tickets)) != s.facts.AdmittedRequests {
		return facts, s.tickets, errors.New("HTTP1_CHECKPOINT_ADMISSION_MAPPING_UNCONFIRMED")
	}
	for i, ticket := range s.tickets {
		admission := ticket.facts()
		if admission.DomainID != s.domainID || admission.Ordinal != uint64(i+1) || admission.FlowID == "" {
			return facts, s.tickets, errors.New("HTTP1_CHECKPOINT_ADMISSION_MAPPING_UNCONFIRMED")
		}
		facts = append(facts, admission)
	}
	return facts, s.tickets, nil
}

func (s *http1CheckpointSnapshot) parse() *http1RequestPrefixFacts {
	defer s.prefix.close()
	return parseHTTP1Prefix(s.facts, s.prefix.Bytes(), false, false)
}

func parseHTTP1Prefix(facts *http1RequestPrefixFacts, prefix []byte, hijacked, terminal bool) *http1RequestPrefixFacts {
	parsed := sha256.New()
	defer func() { facts.ParsedSHA256 = hex.EncodeToString(parsed.Sum(nil)) }()
	if !facts.RetainedComplete {
		return facts
	}
	if hijacked {
		facts.Error = "HTTP1_PREFIX_OWNER_TRANSFERRED"
		return facts
	}
	source := bytes.NewReader(prefix)
	reader := bufio.NewReader(source)
	for facts.ParserConsumedBytes < facts.ClientBytes {
		request, err := http.ReadRequest(reader)
		if err != nil {
			facts.Error = err.Error()
			return facts
		}
		// Consume the original body framing, including chunks and trailers, before
		// acknowledging a boundary. Partial bodies never become complete requests.
		_, readErr := io.Copy(io.Discard, request.Body)
		closeErr := request.Body.Close()
		if readErr != nil {
			facts.Error = readErr.Error()
			return facts
		}
		if closeErr != nil {
			facts.Error = closeErr.Error()
			return facts
		}
		if err := http1RequestAcknowledgment(request, parsed); err != nil {
			facts.Error = err.Error()
			return facts
		}
		facts.ParsedRequests++
		facts.ParserConsumedBytes = facts.ClientBytes - int64(source.Len()) - int64(reader.Buffered())
	}
	facts.RequestBoundary = facts.ParserConsumedBytes == facts.ClientBytes
	// Terminal retirement keeps its existing handler-return requirement. A
	// live snapshot only inventories the finite original request prefix; its
	// caller separately needs upstream exhaustion and durable admission proof.
	facts.ParserAcknowledged = facts.RequestBoundary && facts.ParsedRequests == facts.AdmittedRequests &&
		hex.EncodeToString(parsed.Sum(nil)) == facts.AcknowledgedSHA256 &&
		(!terminal || facts.AdmittedRequests > 0 && facts.AdmittedRequests == facts.ReturnedRequests+facts.AbortedRequests+facts.UpgradedRequests)
	if !facts.ParserAcknowledged && facts.ClientBytes > 0 {
		facts.Error = "HTTP1_REQUEST_ACK_UNCONFIRMED"
	}
	return facts
}
