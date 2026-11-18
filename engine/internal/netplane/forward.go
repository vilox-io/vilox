package netplane

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type flowCapture struct {
	n                                                *Netplane
	l                                                *listener
	binding                                          *runtimeBinding
	source                                           store.NetworkFlowSource
	ctx                                              context.Context
	cancel                                           context.CancelFunc
	flow                                             contracts.Flow
	firstPublicationSeq                              int64
	admission                                        *requestAdmissionTicket
	exchange                                         contracts.NetworkExchange
	request, outgoing                                *http.Request
	response                                         *http.Response
	requestBody, responseBody                        *capture
	matchedRequest                                   *rewriteInput
	websocket                                        *websocketCapture
	websocketComplete                                bool
	connectHandshakeComplete                         bool
	scope                                            *rewriteScope
	trace                                            *outgoingTrace
	forwardedBody, deliveredBody                     []byte
	forwardedKnown, deliveredKnown, suppressTrailers bool
	deliveredMirror, deliveredComplete               bool
	deliveredStatus                                  int
	deliveredHeaders                                 http.Header
	deliveredGRPCTrailersOnly                        *bool
	pins                                             []func()
	commitGate                                       sync.Mutex
	stream                                           *streamCapture
	stageWrites                                      []evidence.StageWrite
	stageRefs                                        []func(*contracts.Flow, string)
	initialPublicationError                          error
}

func (record *flowCapture) requestComplete() bool {
	if record.request.ContentLength >= 0 {
		return record.requestBody.total == record.request.ContentLength
	}
	return record.requestBody.eof
}

func (record *flowCapture) fail(w http.ResponseWriter, status int, code, message string) {
	record.flow.Status = int64(status)
	record.flow.Error = code
	record.suppressTrailers = true
	record.deliveredGRPCTrailersOnly = nil
	for _, key := range []string{"Content-Encoding", "Content-Length", "Grpc-Encoding", "Trailer", "ETag", "Content-MD5", "Digest", "Content-Digest"} {
		w.Header().Del(key)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-VILOX-Error", code)
	body := []byte(message + "\n")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	record.deliver(w, status, body)
}
func (record *flowCapture) deliver(w http.ResponseWriter, status int, body []byte) {
	record.deliveredStatus = status
	record.deliveredKnown = true
	if grpcMediaType(w.Header().Get("Content-Type")) {
		shape := false
		record.deliveredGRPCTrailersOnly = &shape
	}
	record.prepareDelivery(w, status)
	w.WriteHeader(status)
	if record.request.Method == http.MethodHead || status == 204 || status == 304 || status < 200 {
		record.deliveredBody = []byte{}
		return
	}
	written, err := w.Write(body)
	record.deliveredBody = body[:written]
	if err != nil || written != len(body) {
		record.flow.Incomplete = true
	}
}

func (record *flowCapture) prepareDelivery(w http.ResponseWriter, status int) {
	if _, exists := w.Header()["Date"]; !exists {
		w.Header().Set("Date", time.Now().UTC().Format(http.TimeFormat))
	}
	if status < 200 || status == 204 || status == 304 {
		for _, key := range []string{"Content-Length", "Content-Type", "Transfer-Encoding"} {
			w.Header().Del(key)
		}
	}
}
func (record *flowCapture) gap(reason string) {
	record.flow.Incomplete = true
	record.flow.Truncated = true
	if record.flow.Error == "" {
		record.flow.Error = reason
	}
	if err := record.n.DB.Append(context.Background(), record.l.workspaceID, "network.capture_gap", record.flow.FlowID, map[string]any{"reason": reason}); err != nil {
		record.binding.stop()
	}
}
func (record *flowCapture) queueEvidence(kind string, body []byte, assign func(*contracts.Flow, string)) {
	record.stageWrites = append(record.stageWrites, evidence.StageWrite{Kind: kind, Body: body})
	record.stageRefs = append(record.stageRefs, assign)
}
func (record *flowCapture) putBody(kind string, body []byte, assign func(*contracts.Flow, string), hash, size *string) {
	*hash = digest.Hash(body)
	*size = strconv.Itoa(len(body))
	record.queueEvidence(kind, body, assign)
}

// Each visible stage and its immutable evidence references become durable in
// the same FULL transaction. Construction is pure; no Flow is published before
// the actor returns its actual commit receipt.
func (record *flowCapture) publishStage(ctx context.Context, view contracts.Flow) error {
	record.commitGate.Lock()
	defer record.commitGate.Unlock()
	writes, assign := record.stageWrites, record.stageRefs
	defer func() { record.stageWrites = nil; record.stageRefs = nil }()
	var current contracts.Flow
	// An initial Flow is published atomically with its source. A later
	// response or diagnostic must never create that Flow on its own.
	revision, err := record.n.DB.GetInWorkspace(ctx, "flow", view.FlowID, record.l.workspaceID, &current)
	if err != nil {
		return err
	}
	if current.BindingID != view.BindingID || current.SessionID != view.SessionID || current.DeviceID != view.DeviceID {
		return errors.New("NETWORK_FLOW_OWNER_CHANGED")
	}
	view.StreamEvidenceRefs = current.StreamEvidenceRefs
	view.StreamChunkCount = current.StreamChunkCount
	view.RequestComplete = view.RequestComplete || current.RequestComplete
	if current.RequestBodyRef != "" {
		view.RequestBodyRef, view.RequestHash, view.RequestSize = current.RequestBodyRef, current.RequestHash, current.RequestSize
	}
	if current.MockState != nil {
		if view.MockState != nil && *view.MockState != *current.MockState {
			return errors.New("NETWORK_MOCK_ALLOCATION_CHANGED")
		}
		// A commit receipt can be lost after the durable allocation. A later
		// capture failure must not overwrite that original decision with nil.
		view.MockState, record.flow.MockState = current.MockState, current.MockState
		view.RuleID, record.flow.RuleID = current.RuleID, current.RuleID
	}
	view.Truncated = view.Truncated || current.Truncated
	if current.Truncated && view.Error == "" {
		view.Error = current.Error
		view.Incomplete = true
	}
	items, release, err := record.n.Evidence.PutStagePinned(ctx, record.l.workspaceID, writes, func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
		next := view
		for i, item := range items {
			assign[i](&next, item.EvidenceID)
		}
		if err := contracts.Validate("Flow", next); err != nil {
			return nil, nil, err
		}
		return []store.Doc{{Kind: "flow", ID: next.FlowID, Workspace: record.l.workspaceID, Expected: &revision, Value: next}}, []store.EventData{{Workspace: record.l.workspaceID, Kind: "flow.updated", Subject: next.FlowID}}, nil
	})
	if err != nil {
		return err
	}
	for i, item := range items {
		assign[i](&record.flow, item.EvidenceID)
	}
	record.pins = append(record.pins, release)
	return nil
}

func (record *flowCapture) publicationFailed(err error) {
	// Overload and a cancelled request belong to this flow. A real storage or
	// ownership failure still seals the binding, since later facts cannot be trusted.
	if record.n.DB.DispatchError() != nil || !(errors.Is(err, evidence.ErrPublicationCapacity) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		record.binding.stop()
	}
}

// start is the sole initial Flow publisher. A selected state program is data
// in that same accepted job; no second writer transaction runs on the handler.
func (record *flowCapture) start(allocation *store.MockAllocation) (result error) {
	defer func() { record.initialPublicationError = result }()
	if ticket := record.admission; ticket != nil && ticket.http2Resolution != nil {
		proof, release, err := ticket.http2Resolution()
		if err != nil {
			return err
		}
		defer release()
		if proof != nil {
			bound, boundErr := evidence.MetadataSizeBound(proof)
			if boundErr != nil {
				return boundErr
			}
			if !record.n.captureMemory.acquire(record.l.workspaceID, int(bound)) {
				return errors.New("HTTP2_ADMISSION_RESOLUTION_MEMORY_BUDGET")
			}
			defer record.n.captureMemory.release(record.l.workspaceID, int(bound))
			raw, err := json.Marshal(proof)
			if err != nil {
				return err
			}
			item, pin, err := record.n.Evidence.PutPinned(record.ctx, record.l.workspaceID, "network_http2_original_admission_resolution", raw)
			if err != nil {
				return err
			}
			record.pins = append(record.pins, pin)
			record.source.HTTP2OriginEvidenceRef = item.EvidenceID
		}
		ticket.http2Resolution = nil
	}

	view := record.flow
	view.Lifecycle, view.Incomplete = "open", true
	scope := &rewriteScope{pool: record.n.captureMemory, workspace: record.l.workspaceID}
	defer scope.close()
	encoded, err := scope.allocated(exchangeBound(record.exchange), func() ([]byte, error) { return json.Marshal(record.exchange) })
	var exchange []byte
	if err == nil {
		exchange = encoded.Bytes()
	} else {
		view.Error = "exchange_memory_budget_exhausted"
	}
	publication := record.ctx
	if allocation == nil {
		// The parser already admitted these headers. A client abandoning its
		// response does not erase that request from the capture owner's evidence.
		// This owns only the initial publication; request I/O and stateful Mock
		// allocation still use the request's original cancellation boundary.
		publication = record.binding.ctx
	}
	receipt, release, err := record.n.Evidence.PutNetworkFlowStartPinned(publication, record.l.workspaceID, store.InitialNetworkFlow{Flow: view, Mock: allocation, Source: &record.source}, exchange)
	if err != nil {
		if record.admission != nil {
			record.admission.fail(err)
		}
		return err
	}
	record.flow.ExchangeRef, record.flow.MockState = receipt.Flow.ExchangeRef, receipt.Flow.MockState
	record.firstPublicationSeq = receipt.FirstPublicationSeq
	record.pins = append(record.pins, release)
	if record.admission != nil {
		return record.admission.committed(receipt, record.source)
	}
	return nil
}

// Checkpoints publish only immutable header facts. The live body buffers remain
// owned by the active handler and are never copied by a timer or read endpoint.
func (record *flowCapture) checkpoint() error {
	view := record.flow
	view.Lifecycle = "open"
	view.Incomplete = true
	if record.response != nil {
		record.exchange.Response = responseMetadata(record.response)
	}
	if record.trace != nil {
		if metadata, known, _ := record.trace.snapshot(record.outgoing); known {
			record.exchange.ForwardedRequest = metadata
			view.ForwardedRequestHeaders = headerMap(http.Header(metadata.Headers))
		}
	}
	scope := &rewriteScope{pool: record.n.captureMemory, workspace: record.l.workspaceID}
	defer scope.close()
	encoded, err := scope.allocated(exchangeBound(record.exchange), func() ([]byte, error) { return json.Marshal(record.exchange) })
	if err == nil {
		record.queueEvidence("network_exchange", encoded.Bytes(), func(flow *contracts.Flow, id string) { flow.ExchangeRef = id })
	} else {
		view.Error = "exchange_memory_budget_exhausted"
	}
	return record.publishStage(record.ctx, view)
}
func (record *flowCapture) persist(w http.ResponseWriter) {
	interrupted := record.ctx.Err() != nil || record.websocket != nil && !record.websocketComplete
	if record.websocketComplete && record.binding.ctx.Err() == nil {
		// Both peers' actual close frames preceded our transport close. The
		// latter cancels the server request context even for a clean handshake.
		interrupted = false
	}
	if record.connectHandshakeComplete && record.binding.ctx.Err() == nil {
		// A CONNECT control exchange ends when the original proxy's success
		// headers reach the App. Its nested TLS/HTTP owner separately reports
		// protocol, cancellation, close and drain failures.
		interrupted = false
	}
	record.flow.Lifecycle = "closed"
	record.cancel()
	requestDone := record.trace == nil || record.trace.wait()
	if record.stream != nil {
		if err := record.stream.close(); err != nil {
			record.gap(err.Error())
		}
	}
	closeBuffers := func() {
		record.requestBody.prefix.close()
		if record.responseBody != nil {
			record.responseBody.prefix.close()
		}
		if record.websocket != nil {
			record.websocket.close()
		}
		record.scope.close()
		for _, release := range record.pins {
			release()
		}
		record.pins = nil
	}
	if requestDone {
		defer closeBuffers()
	} else {
		persisted := make(chan struct{})
		defer close(persisted)
		go func() {
			<-record.trace.done
			<-persisted
			closeBuffers()
		}()
		record.gap("request_writer_completion_unconfirmed")
		record.flow.Lifecycle = "interrupted"
	}
	if requestDone {
		record.flow.RequestComplete = record.requestComplete()
		record.flow.Incomplete = record.flow.Incomplete || !record.flow.RequestComplete
		record.flow.RequestHash = record.requestBody.digest()
		record.flow.RequestSize = strconv.FormatInt(record.requestBody.total, 10)
		record.flow.Truncated = record.flow.Truncated || record.requestBody.truncated
		if record.requestBody.bodyRef != "" {
			record.flow.RequestBodyRef = record.requestBody.bodyRef
		} else if record.requestBody.prefix.Len() > 0 {
			record.queueEvidence("request_body", record.requestBody.prefix.Bytes(), func(flow *contracts.Flow, id string) { flow.RequestBodyRef = id })
		}
		record.flow.RequestTrailers = trailerMap(record.request.Trailer)
		record.exchange.Request.Trailers = exchangeHeaders(record.request.Trailer)
		if record.requestBody.memoryExhausted {
			record.gap("capture_memory_budget_exhausted")
		}
	}
	if record.responseBody != nil {
		record.flow.ResponseHash = record.responseBody.digest()
		record.flow.ResponseSize = strconv.FormatInt(record.responseBody.total, 10)
		record.flow.Truncated = record.flow.Truncated || record.responseBody.truncated
		if record.flow.Grpc {
			record.flow.GrpcFrameCount = grpcFrameCount(record.responseBody.prefix.Bytes())
		}
		if record.responseBody.prefix.Len() > 0 {
			record.queueEvidence("response_body", record.responseBody.prefix.Bytes(), func(flow *contracts.Flow, id string) { flow.ResponseBodyRef = id })
		}
		if record.responseBody.memoryExhausted {
			record.gap("capture_memory_budget_exhausted")
		}
	}
	if record.response != nil {
		record.exchange.Response = responseMetadata(record.response)
		record.flow.ResponseTrailers = trailerMap(record.response.Trailer)
		if record.flow.Grpc {
			terminal := record.response.Trailer
			if grpcTrailersOnly(record.response, record.request.Method) {
				terminal = record.response.Header
			}
			record.flow.GrpcStatus = terminal.Get("Grpc-Status")
			record.flow.GrpcStatusMessage = terminal.Get("Grpc-Message")
		}
	}
	if record.trace != nil {
		metadata, headersKnown, writeComplete := record.trace.snapshot(record.outgoing)
		if headersKnown {
			record.exchange.ForwardedRequest = metadata
			record.flow.ForwardedRequestHeaders = headerMap(http.Header(metadata.Headers))
		}
		if !writeComplete {
			record.flow.Incomplete = true
			record.flow.Lifecycle = "interrupted"
		}
		if record.forwardedKnown && writeComplete {
			record.putBody("forwarded_request_body", record.forwardedBody, func(flow *contracts.Flow, id string) { flow.ForwardedRequestBodyRef = id }, &record.flow.ForwardedRequestHash, &record.flow.ForwardedRequestSize)
		} else if writeComplete && record.flow.RequestComplete && !record.requestBody.truncated {
			// The transport confirmed the unchanged upload. Preserve its actual
			// effective body independently of the original request evidence, just
			// as a rewritten upload has its own body/hash/size receipt.
			record.putBody("forwarded_request_body", record.requestBody.prefix.Bytes(), func(flow *contracts.Flow, id string) { flow.ForwardedRequestBodyRef = id }, &record.flow.ForwardedRequestHash, &record.flow.ForwardedRequestSize)
		}
	}
	if record.deliveredStatus > 0 {
		headers := http.Header{}
		trailers := http.Header{}
		source := w.Header()
		if record.deliveredHeaders != nil {
			source = record.deliveredHeaders
		}
		for key, values := range source {
			if len(values) == 0 {
				continue
			}
			if strings.HasPrefix(key, http.TrailerPrefix) {
				trailers[strings.TrimPrefix(key, http.TrailerPrefix)] = values
			} else {
				headers[key] = values
			}
		}
		record.exchange.DeliveredResponse = contracts.NetworkResponseMetadata{Status: int64(record.deliveredStatus), Headers: exchangeHeaders(headers), Trailers: exchangeHeaders(trailers), Protocol: record.request.Proto, ContentLength: headers.Get("Content-Length"), GrpcTrailersOnly: record.deliveredGRPCTrailersOnly}
		record.flow.DeliveredResponseHeaders = headerMap(headers)
	}
	if record.deliveredKnown {
		record.putBody("delivered_response_body", record.deliveredBody, func(flow *contracts.Flow, id string) { flow.DeliveredResponseBodyRef = id }, &record.flow.DeliveredResponseHash, &record.flow.DeliveredResponseSize)
	}
	if record.deliveredMirror && record.deliveredComplete && record.responseBody != nil {
		record.flow.DeliveredResponseHash = record.responseBody.digest()
		record.flow.DeliveredResponseSize = strconv.FormatInt(record.responseBody.total, 10)
		if !record.responseBody.truncated {
			record.putBody("delivered_response_body", record.responseBody.prefix.Bytes(), func(flow *contracts.Flow, id string) { flow.DeliveredResponseBodyRef = id }, &record.flow.DeliveredResponseHash, &record.flow.DeliveredResponseSize)
		}
	}
	if record.websocket != nil {
		truncated, exhausted, total := record.websocket.snapshot()
		record.flow.WebsocketFrameCount = total
		record.flow.Incomplete = record.flow.Incomplete || truncated
		record.flow.Truncated = record.flow.Truncated || truncated
		if exhausted {
			record.gap("capture_memory_budget_exhausted")
		}
	}
	storeDecoded := func(source *capture, encoding, kind string, assign func(*contracts.Flow, string)) {
		if source == nil || source.truncated || source.total == 0 || strings.TrimSpace(encoding) == "" || strings.EqualFold(strings.TrimSpace(encoding), "identity") {
			return
		}
		decoded, err := record.scope.decode(context.Background(), source.prefix.Bytes(), encoding)
		if err != nil {
			if errors.Is(err, errRewriteMemory) {
				record.gap("capture_memory_budget_exhausted")
			}
			return
		}
		record.queueEvidence(kind, decoded, assign)
	}
	if requestDone {
		storeDecoded(record.requestBody, record.flow.RequestContentEncoding, "decoded_request_body", func(flow *contracts.Flow, id string) { flow.RequestDecodedBodyRef = id })
	}
	storeDecoded(record.responseBody, record.flow.ResponseContentEncoding, "decoded_response_body", func(flow *contracts.Flow, id string) { flow.ResponseDecodedBodyRef = id })
	metadata, err := record.scope.allocated(exchangeBound(record.exchange), func() ([]byte, error) { return json.Marshal(record.exchange) })
	if err != nil {
		record.gap("exchange_memory_budget_exhausted")
	} else {
		record.queueEvidence("network_exchange", metadata.Bytes(), func(flow *contracts.Flow, id string) { flow.ExchangeRef = id })
	}
	if interrupted {
		record.flow.Lifecycle = "interrupted"
		record.flow.Incomplete = true
		if record.flow.Error == "" {
			record.flow.Error = "terminated_by_switch_or_disconnect"
		}
	}
	if err := record.publishStage(context.WithoutCancel(record.ctx), record.flow); err != nil {
		// Retain an explicit interrupted fact, never a closed Flow pointing at
		// an uncommitted body. Original stage receipts remain in the ledger.
		record.commitGate.Lock()
		var gap contracts.Flow
		revision, readErr := record.n.DB.GetInWorkspace(context.Background(), "flow", record.flow.FlowID, record.l.workspaceID, &gap)
		reason := "evidence_publication_failed"
		if errors.Is(err, evidence.ErrPublicationCapacity) {
			reason = "evidence_publication_capacity"
		}
		gapErr := readErr
		if readErr == nil {
			gap.Lifecycle = "interrupted"
			gap.Incomplete = true
			gap.Truncated = true
			gap.Error = reason
			gapErr = record.n.DB.Batch(context.Background(), []store.Doc{{Kind: "flow", ID: gap.FlowID, Workspace: record.l.workspaceID, Expected: &revision, Value: gap}}, "flow.updated", gap.FlowID, nil)
		} else if errors.Is(readErr, store.ErrNotFound) {
			// Record the missing request on the original binding, where
			// coverage readers will see it. It has no Flow publication.
			source := record.source
			captureSourceID := source.CaptureID
			if source.TunnelID != "" {
				captureSourceID = source.TunnelID
			}
			cause := err
			if record.initialPublicationError != nil {
				cause = record.initialPublicationError
			}
			failure := "unconfirmed"
			switch {
			case errors.Is(cause, evidence.ErrPublicationCapacity):
				failure = "capacity"
			case errors.Is(cause, context.Canceled), errors.Is(cause, context.DeadlineExceeded):
				failure = "cancelled"
			case errors.Is(cause, store.ErrConflict), errors.Is(cause, store.ErrNotFound):
				failure = "storage_state"
			}
			gapErr = record.n.DB.Append(context.Background(), record.l.workspaceID, "network.capture_gap", source.BindingID, map[string]any{
				"reason": "request_initial_publication_missing", "publicationFailure": failure, "flowId": source.FlowID, "sourceId": source.SourceID,
				"sessionId": source.SessionID, "bindingId": source.BindingID, "deviceId": source.DeviceID, "generation": source.RulesGeneration,
				"captureSourceId": captureSourceID, "captureId": source.CaptureID, "tunnelId": source.TunnelID, "nativeConnectionId": source.NativeConnectionID,
			})
			err = cause
		}
		record.commitGate.Unlock()
		if gapErr != nil {
			record.binding.stop()
		} else {
			record.publicationFailed(err)
		}
	}
}
func grpcTrailersOnly(response *http.Response, method string) bool {
	// net/http gives a non-HEAD H2 response NoBody only when its initial
	// HEADERS carried END_STREAM. An empty body read to EOF is insufficient:
	// it may still have had a separate terminal block, including missing status.
	return method != http.MethodHead && response.ProtoMajor == 2 && response.StatusCode == http.StatusOK && response.Body == http.NoBody && grpcMediaType(response.Header.Get("Content-Type"))
}
func bodyRewrite(rule *Rule) bool {
	return rule != nil && (rule.Action == "patch" || rule.Action == "jsonPatch")
}
func jsonMediaType(contentType string) bool {
	if contentType == "" {
		return true
	}
	name, _, err := mime.ParseMediaType(contentType)
	return err == nil && (name == "application/json" || strings.HasSuffix(name, "+json"))
}
func clearBodyHeaders(headers http.Header) {
	for _, key := range []string{"Content-Encoding", "Content-Length", "Content-MD5", "Digest", "Content-Digest", "ETag"} {
		headers.Del(key)
	}
}

func (n *Netplane) forward(l *listener, c *boundConn, w http.ResponseWriter, r *http.Request) {
	admission := requestPublicationAdmission(r)
	failAdmission := func(err error) {
		if admission != nil {
			admission.fail(err)
		}
	}
	if admission != nil {
		// Every return before a successful initial commit is a failed handoff,
		// including cancellation and failures before a flowCapture exists.
		defer failAdmission(errRequestPublicationUncommitted)
		if _, settled := admission.snapshot(); settled {
			http.Error(w, "capture request admission unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	binding, releaseBinding, err := n.acquireRequestBinding(c)
	if err != nil {
		failAdmission(err)
		http.Error(w, "binding sealed", 503)
		return
	}
	defer releaseBinding()
	if !c.enterRequest() {
		failAdmission(errors.New("NETWORK_BINDING_DRAINING"))
		http.Error(w, "binding draining", 503)
		return
	}
	defer c.leaveRequest()
	// acquireRequestBinding already selected a ready binding and acquired its
	// lease. Selecting again could drop an admitted request when both Ready
	// and the peer's EOF cancellation are ready.
	ctx, cancel := context.WithCancel(binding.ctx)
	defer cancel()
	stop := context.AfterFunc(r.Context(), cancel)
	defer stop()
	if r.Context().Err() != nil {
		cancel() // AfterFunc may not have run yet.
	}
	rules, releaseRules, err := binding.acquireRules()
	if err != nil {
		failAdmission(err)
		http.Error(w, "binding sealed", 503)
		return
	}
	defer releaseRules()
	hasAttempt := r.Header.Get("X-VILOX-Attempt") != ""
	r.Header.Del("X-VILOX-Attempt")
	var flowID string
	if admission != nil {
		flowID = admission.facts().FlowID
	} else {
		flowID = store.ID("flow")
	}
	flow := contracts.Flow{FlowID: flowID, SessionID: binding.Info.SessionID, Generation: binding.Info.Revision, BindingID: binding.Info.BindingID, DeviceID: l.deviceID, Method: r.Method, URL: r.URL.String(), SourceLevel: "L2", At: store.Now(), Protocol: r.Proto, MockSetID: binding.Info.MockSetID, MockRevision: binding.Info.MockRevision, RequestHeaders: headerMap(r.Header), RequestContentType: r.Header.Get("Content-Type"), RequestContentEncoding: r.Header.Get("Content-Encoding")}
	ctx, err = n.upstreamRouteContext(ctx, c, binding, flow.FlowID)
	if err != nil {
		failAdmission(err)
		http.Error(w, "capture upstream ownership unavailable", http.StatusServiceUnavailable)
		return
	}

	if request, ok := r.Context().Value(httpConnectSourceKey{}).(httpConnectRequest); ok {
		request.source.mu.Lock()
		if request.source.flowErr == nil {
			request.source.flowIDs = append(request.source.flowIDs, flow.FlowID)
			_, _ = request.source.acknowledgments.Write(request.metadata)
		}
		request.source.mu.Unlock()
	}
	if source := c.capture; source != nil {
		// Only the authenticated in-process carrier can attach this owner.
		// The policy and transport origin do not invent per-flow App identity.
		if err := n.DB.Append(context.WithoutCancel(ctx), l.workspaceID, "network.capture_ingress", flow.FlowID, map[string]any{"flowId": flow.FlowID, "bindingId": flow.BindingID, "captureSourceId": source.Owner.CaptureID, "owner": source.Owner, "planHash": source.PlanHash, "carrierId": source.CarrierID, "sourceStrength": "connection"}); err != nil {
			failAdmission(err)
			binding.stop()
			http.Error(w, "capture provenance unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	flow.ExplicitProxySource = c.explicitProxy
	flow.HostRouteSource = c.hostRoute
	flow.TransportFacts = transparentRequestFacts(r)
	flow.RuleRevision = binding.Info.RuleRevision
	flow.RequestComplete = r.ContentLength == 0
	flow.RuleSnapshotID, flow.RulesHash = rules.version, rules.hash
	flow.Grpc = grpcMediaType(flow.RequestContentType)
	if r.TLS != nil || r.URL.Scheme == "https" {
		flow.SourceLevel = "L3"
	}
	if hasAttempt {
		flow.AppIdentity = "unverified_token"
	}
	source := c.requestSource(binding.Info, flow.FlowID)
	if admission != nil {
		facts := admission.facts()
		source.Admission = &facts
	}
	capture := &flowCapture{n: n, l: l, binding: binding, source: source, ctx: ctx, cancel: cancel, flow: flow, admission: admission, request: r, requestBody: newCapture(r.Body, n.captureMemory, l.workspaceID), scope: &rewriteScope{pool: n.captureMemory, workspace: l.workspaceID}}
	capture.exchange = contracts.NetworkExchange{Version: 1, FlowID: flow.FlowID, Request: requestMetadata(r)}
	capture.requestBody.expected = r.ContentLength
	if r.ContentLength != 0 {
		capture.requestBody.complete = capture.publishRequestBody
	}
	defer capture.persist(w)
	if ctx.Err() != nil || r.Context().Err() != nil {
		// The parser admitted these headers under this binding. Publish only
		// their actual receipt; no upstream I/O, response or Mock allocation.
		cancel()
		if err := capture.start(nil); err != nil {
			capture.publicationFailed(err)
		}
		// Returning normally would let net/http send an implicit 200, which
		// would falsely acknowledge a CONNECT that never reached upstream.
		panic(http.ErrAbortHandler)
	}
	// The handler owns this publisher before any body matcher or transport reads.
	ensureStream := func() *streamCapture {
		if capture.stream == nil {
			capture.stream = newStreamCapture(capture)
		}
		return capture.stream
	}
	match := &requestMatch{request: r, patterns: rules.plan.patterns}
	bodyMatched := rules.plan.needsRequestBody(match)
	var rule *Rule
	if bodyMatched {
		if err := capture.start(nil); err != nil {
			capture.publicationFailed(err)
			capture.flow.Incomplete = true
			capture.fail(w, 503, "capture_checkpoint_unavailable", "Vilox capture ownership could not be persisted")
			return
		}
		if r.ContentLength < 0 || flow.Grpc {
			capture.requestBody.live = ensureStream().body("request")
		}
		rule, err = capture.matchRequest(ctx, rules.plan, w, match)
		if err != nil {
			capture.flow.Incomplete = true
			if capture.requestBody.completionError() != nil {
				capture.fail(w, 503, "request_capture_unavailable", "Vilox request capture could not be persisted")
				return
			}
			capture.fail(w, 503, "request_match_unavailable", err.Error())
			return
		}
	} else {
		rule = selectRule(rules.plan.rules, match)
	}
	var compiled *compiledRule
	if rule != nil {
		compiled = rules.plan.compiled[rule.ID]
	}
	pins := binding.Info.MockStates
	applicationID := ""
	if rule != nil {
		capture.flow.RuleID, capture.flow.SourceLevel = rule.ID, "L4"
		if origin := rules.origins[rule.ID]; origin != nil {
			capture.flow.RuleRevision = origin.application.RuleRevision
			pins, applicationID = origin.application.MockStates, origin.application.MockID
		}
	}
	var allocation *store.MockAllocation
	if compiled != nil && compiled.state != nil {
		capture.flow.RuleID = rule.ID
		var pin contracts.NetworkMockStatePin
		for _, candidate := range pins {
			if candidate.RuleID == rule.ID {
				pin = candidate
				break
			}
		}
		allocation = &store.MockAllocation{Workspace: l.workspaceID, FlowID: flow.FlowID, BindingID: binding.Info.BindingID, RuleRevision: capture.flow.RuleRevision, ApplicationID: applicationID, SnapshotID: rules.version, Pin: pin, Counts: compiled.state.counts, Exhaustion: compiled.state.exhaustion}
	}
	if !bodyMatched {
		if err := capture.start(allocation); err != nil {
			capture.publicationFailed(err)
			capture.flow.Incomplete = true
			capture.fail(w, 503, "capture_checkpoint_unavailable", "Vilox capture ownership could not be persisted")
			return
		}
	} else if allocation != nil {
		capture.commitGate.Lock()
		decision, err := n.DB.AssignNetworkFlowState(ctx, *allocation)
		if err == nil {
			capture.flow.MockState = &decision
		}
		capture.commitGate.Unlock()
		if err != nil {
			capture.publicationFailed(err)
			capture.flow.Incomplete = true
			capture.flow.RuleID = ""
			capture.fail(w, 503, "mock_selection_unavailable", "Vilox Mock selection could not be persisted")
			return
		}
	}
	stateExhausted := false
	if compiled != nil && compiled.state != nil {
		decision := capture.flow.MockState
		switch decision.Outcome {
		case "passThrough":
			passthrough := *rule
			passthrough.Action, passthrough.State = "pass", nil
			rule, compiled = &passthrough, nil
		case "failClosed":
			stateExhausted = true
		case "mock":
			state := compiled.state
			response := state.responses[decision.ResponseIndex]
			response.ID, response.Method, response.DelayMs = rule.ID, rule.Method, rule.DelayMs
			rule, compiled = &response, state.compiled[decision.ResponseIndex]
		}
	}
	if !bodyMatched && (r.ContentLength < 0 || flow.Grpc) {
		capture.requestBody.live = ensureStream().body("request")
	}
	// A proxy must be able to return an upstream early response while an HTTP/1
	// upload is still active. The standard server otherwise drains that upload
	// before writing, which can deadlock bidirectional application protocols.
	// HTTP/2 already permits independent request and response streaming.
	if r.ProtoMajor == 1 {
		if err := http.NewResponseController(w).EnableFullDuplex(); err != nil {
			capture.flow.Incomplete = true
			capture.fail(w, 503, "duplex_transport_unavailable", "Vilox proxy transport does not support independent streaming")
			return
		}
	}
	if rule != nil {
		capture.flow.RuleID = rule.ID
		capture.flow.SourceLevel = "L4"
		if rule.DelayMs > 0 {
			select {
			case <-time.After(time.Duration(rule.DelayMs) * time.Millisecond):
			case <-ctx.Done():
				capture.flow.Incomplete = true
				return
			}
		}
		if stateExhausted {
			capture.fail(w, 503, "mock_state_exhausted", "Vilox Mock sequence is exhausted")
			return
		}
		if rule.Action == "error" {
			capture.fail(w, 502, "injected_error", "Vilox injected network error")
			return
		}
		if rule.Action == "disconnect" {
			capture.flow.Error, capture.flow.Incomplete = "injected_disconnect", true
			if r.ProtoMajor == 2 {
				// net/http2 owns the stream and emits RST_STREAM(INTERNAL_ERROR)
				// for ErrAbortHandler; no connection or sibling stream is closed.
				panic(http.ErrAbortHandler)
			}
			if err := c.Close(); err != nil {
				capture.flow.Error = "disconnect_transport_unconfirmed"
			}
			return
		}
		if rule.Action == "mock" {
			if rule.Grpc && *rule.GrpcTrailersOnly && r.ProtoMajor != 2 {
				capture.fail(w, 400, "grpc_trailers_only_requires_http2", "Vilox trailers-only gRPC Mock requires HTTP/2")
				return
			}
			if err := retireUnusedGateway(r); err != nil {
				capture.flow.Incomplete = true
				capture.fail(w, 503, "gateway_transport_unconfirmed", "Vilox could not confirm unused gateway transport retirement")
				return
			}
			if _, err := io.Copy(io.Discard, capture.requestBody); err != nil {
				capture.flow.Incomplete = true
				if capture.requestBody.completionError() != nil {
					capture.fail(w, 503, "request_capture_unavailable", "Vilox request capture could not be persisted")
					return
				}
			}
			for key, values := range rule.Headers {
				for _, value := range values {
					w.Header().Add(key, value)
				}
			}
			body, bodyLength, err := mockReader(*rule, compiled)
			if err != nil {
				capture.fail(w, 502, "mock_body_unavailable", "Vilox mock body rejected or memory budget exhausted")
				return
			}
			if rule.Grpc {
				capture.flow.Grpc = true
				if w.Header().Get("Content-Type") == "" {
					w.Header().Set("Content-Type", "application/grpc+proto")
				}
				capture.deliveredGRPCTrailersOnly = rule.GrpcTrailersOnly
				for key, values := range rule.Trailers {
					name := http.CanonicalHeaderKey(key)
					if *rule.GrpcTrailersOnly {
						w.Header()[name] = append([]string{}, values...)
					} else {
						w.Header().Add("Trailer", name)
						w.Header()[http.TrailerPrefix+name] = append([]string{}, values...)
					}
				}
				capture.flow.GrpcStatus = rule.Trailers["grpc-status"][0]
				if values := rule.Trailers["grpc-message"]; len(values) > 0 {
					capture.flow.GrpcStatusMessage = values[0]
				}
				// Repeated metadata is retained in the immutable exchange.
				if !*rule.GrpcTrailersOnly {
					terminal := http.Header{}
					for key, values := range rule.Trailers {
						terminal[http.CanonicalHeaderKey(key)] = values
					}
					capture.flow.ResponseTrailers = trailerMap(terminal)
				}
			}
			if w.Header().Get("Content-Type") == "" {
				w.Header()["Content-Type"] = nil
			}
			w.Header().Del("Content-Length")
			if !rule.Grpc {
				w.Header().Set("Content-Length", strconv.Itoa(bodyLength))
			}
			capture.flow.ResponseContentType = w.Header().Get("Content-Type")
			capture.flow.ResponseContentEncoding = w.Header().Get("Content-Encoding")
			capture.flow.ResponseHeaders = headerMap(w.Header())
			capture.flow.Status = rule.Status
			capture.responseBody = newCapture(body, n.captureMemory, l.workspaceID)
			capture.deliveredStatus = int(rule.Status)
			capture.prepareDelivery(w, int(rule.Status))
			w.WriteHeader(int(rule.Status))
			if rule.Grpc && *rule.GrpcTrailersOnly {
				capture.deliveredKnown = true
				capture.deliveredBody = []byte{}
				return
			}
			if rule.Grpc {
				// Even a bodyless non-OK RPC has a distinct terminal HEADERS
				// block unless the author explicitly selected trailers-only.
				if err := http.NewResponseController(w).Flush(); err != nil {
					capture.flow.Incomplete = true
					return
				}
			}
			if r.Method == http.MethodHead || rule.Status == 204 || rule.Status == 304 {
				capture.responseBody = newCapture(http.NoBody, n.captureMemory, l.workspaceID)
				capture.deliveredKnown = true
				capture.deliveredBody = []byte{}
				return
			}
			capture.deliveredMirror = true
			written, err := io.Copy(streamWriter{writer: w, ctx: ctx, flush: rule.Grpc}, capture.responseBody)
			capture.deliveredComplete = err == nil && written == int64(bodyLength)
			if err != nil {
				capture.flow.Incomplete = true
			}
			return
		}
	}
	outgoing := r.Clone(ctx)
	capture.outgoing = outgoing
	outgoing.RequestURI = ""
	if outgoing.URL.Scheme == "" {
		outgoing.URL.Scheme = "http"
	}
	if outgoing.URL.Scheme != "http" && outgoing.URL.Scheme != "https" {
		capture.fail(w, 400, "unsupported_scheme", "unsupported upstream scheme")
		return
	}
	if outgoing.URL.Host == "" {
		outgoing.URL.Host = r.Host
	}
	outgoing.Header = r.Header.Clone()
	outgoing.Trailer = r.Trailer
	websocket := strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
	removeRequestHop(outgoing.Header, r.Header)
	if websocket {
		outgoing.Header.Set("Connection", "Upgrade")
		outgoing.Header.Set("Upgrade", "websocket")
	}
	if r.Body != nil {
		// Preserve the server's known empty-body boundary. Wrapping an empty
		// HTTP/2 body in NopCloser makes Transport send an open request stream,
		// so an early response can race its unnecessary body writer/reset.
		if r.ContentLength == 0 && len(r.Trailer) == 0 && len(r.TransferEncoding) == 0 {
			outgoing.Body = http.NoBody
		} else {
			outgoing.Body = io.NopCloser(capture.originalRequest())
		}
	}
	outgoing.GetBody = nil
	if bodyRewrite(rule) && rule.Direction == "request" {
		var input *rewriteInput
		var data []byte
		if rule.Action == "jsonPatch" && !jsonMediaType(r.Header.Get("Content-Type")) {
			err = errors.New("JSON_CONTENT_TYPE_REQUIRED")
		} else {
			if capture.matchedRequest != nil {
				input = capture.matchedRequest
			} else {
				input, err = capture.scope.read(ctx, capture.requestBody)
			}
			if err == nil {
				data, err = capture.scope.patch(ctx, *rule, rules.plan.compiled[rule.ID], input.buffer.Bytes(), r.Header.Get("Content-Encoding"), r.Header.Get("Grpc-Encoding"))
			}
		}
		if err != nil {
			capture.flow.Incomplete = true
			capture.flow.Error = "request_rewrite_not_applied"
			if rule.OnError != "passThrough" {
				capture.fail(w, 502, "request_rewrite_failed", "Vilox request rewrite rejected")
				return
			}
			if input != nil && outgoing.Body != http.NoBody {
				outgoing.Body = io.NopCloser(input.replay(capture.requestBody))
			}
		} else {
			clearBodyHeaders(outgoing.Header)
			outgoing.Body = io.NopCloser(bytes.NewReader(data))
			if len(data) == 0 && len(outgoing.Trailer) == 0 {
				outgoing.Body = http.NoBody
			}
			outgoing.ContentLength = int64(len(data))
			outgoing.GetBody = nil
			capture.forwardedBody = data
			capture.forwardedKnown = true
		}
	}
	binding.environment.applyHeaders(outgoing.Header)
	if compiled != nil && compiled.requestHeaders != nil {
		compiled.requestHeaders.applyHeaders(outgoing.Header)
	}
	// A missing key makes Go's transports add their default User-Agent.
	// A present nil value keeps it off the wire after explicit header rules.
	if _, present := outgoing.Header["User-Agent"]; !present {
		outgoing.Header["User-Agent"] = nil
	}
	capture.trace = newOutgoingTrace(binding)
	outgoing.Body = capture.trace.body(outgoing.Body)
	outgoing = outgoing.WithContext(capture.trace.context(ctx))
	capture.outgoing = outgoing
	response, err := transparentRoundTrip(binding.Transport, r, outgoing)
	capture.trace.returnedFromTransport()
	if facts := capture.flow.TransportFacts; facts != nil {
		facts.DialDestination = capture.trace.destination()
		facts.DialAttemptDestination = capture.trace.dialAttemptDestination()
	}
	if err != nil {
		capture.upstreamFailed(err)
		capture.flow.Incomplete = true
		if capture.requestBody.completionError() != nil {
			capture.fail(w, 503, "request_capture_unavailable", "Vilox request capture could not be persisted")
			return
		}
		proxyForm, _ := r.Context().Value(transparentProxyFormKey{}).(bool)
		// Only a registered explicit proxy (iOS simulator, Harmony VM) or a
		// proxy-form request to a transparent ingress is a real proxy client that
		// should receive 502. Every other captured request, including Android's
		// system-proxy loopback traffic that bypasses the TUN, must observe the
		// origin failure exactly as it would without capture.
		if c.explicitProxy == nil && !proxyForm && r.Method != http.MethodConnect {
			// An origin transport failure has no HTTP response to deliver. Let
			// the protocol owner close H1 or reset only this H2 stream; persist
			// the real failure without manufacturing status, headers or a body.
			capture.flow.Error = "upstream_error"
			panic(http.ErrAbortHandler)
		}
		capture.fail(w, 502, "upstream_error", "Vilox upstream unavailable")
		return
	}
	defer response.Body.Close()
	capture.response = response
	if grpcMediaType(response.Header.Get("Content-Type")) {
		shape := grpcTrailersOnly(response, r.Method)
		capture.deliveredGRPCTrailersOnly = &shape
	}
	capture.flow.Status = int64(response.StatusCode)
	capture.flow.ResponseHeaders = headerMap(response.Header)
	capture.flow.ResponseContentType = response.Header.Get("Content-Type")
	capture.flow.ResponseContentEncoding = response.Header.Get("Content-Encoding")
	capture.flow.Grpc = capture.flow.Grpc || grpcMediaType(capture.flow.ResponseContentType)
	if err := capture.checkpoint(); err != nil {
		capture.publicationFailed(err)
		capture.flow.Incomplete = true
		capture.fail(w, 503, "capture_checkpoint_unavailable", "Vilox response headers could not be persisted")
		return
	}
	if capture.serveTransparentConnect(w) {
		return
	}
	if websocket && response.StatusCode == 101 {
		capture.websocket = &websocketCapture{pool: n.captureMemory, workspace: l.workspaceID, stream: ensureStream()}
		complete, err := n.websocket(l, c, binding, w, r, response, capture.flow.FlowID, capture.websocket, func() {
			capture.deliveredStatus = 101
			capture.deliveredHeaders = response.Header
		})
		capture.websocketComplete = complete
		if err != nil {
			capture.flow.Incomplete = true
			capture.flow.Error = "websocket_incomplete"
		}
		return
	}
	headers := response.Header.Clone()
	removeHop(headers)
	for key, values := range headers {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	if _, exists := headers["Content-Type"]; !exists {
		w.Header()["Content-Type"] = nil
	}
	capture.responseBody = newCapture(response.Body, n.captureMemory, l.workspaceID)
	if streamingResponse(response) {
		capture.responseBody.live = ensureStream().body("response")
	}
	for key := range response.Trailer {
		w.Header().Add("Trailer", key)
	}
	if len(response.Trailer) > 0 {
		w.Header().Del("Content-Length")
	}
	defer func() {
		if capture.suppressTrailers {
			return
		}
		for key, values := range response.Trailer {
			for _, value := range values {
				w.Header().Add(http.TrailerPrefix+key, value)
			}
		}
	}()
	if bodyRewrite(rule) && rule.Direction != "request" {
		var input *rewriteInput
		var data []byte
		if rule.Action == "jsonPatch" && !jsonMediaType(response.Header.Get("Content-Type")) {
			err = errors.New("JSON_CONTENT_TYPE_REQUIRED")
		} else {
			input, err = capture.scope.read(ctx, capture.responseBody)
			if err == nil {
				data, err = capture.scope.patch(ctx, *rule, rules.plan.compiled[rule.ID], input.buffer.Bytes(), response.Header.Get("Content-Encoding"), response.Header.Get("Grpc-Encoding"))
			}
		}
		if err != nil {
			capture.flow.Incomplete = true
			capture.flow.Error = "response_rewrite_not_applied"
			if rule.OnError != "passThrough" {
				capture.fail(w, 502, "response_rewrite_failed", "Vilox response rewrite rejected")
				return
			}
			capture.deliveredStatus = response.StatusCode
			if capture.deliveredGRPCTrailersOnly != nil {
				shape := false
				capture.deliveredGRPCTrailersOnly = &shape
			}
			capture.prepareDelivery(w, response.StatusCode)
			w.WriteHeader(response.StatusCode)
			reader := io.Reader(capture.responseBody)
			if input != nil {
				reader = input.replay(capture.responseBody)
			}
			if _, err := io.Copy(streamWriter{writer: w, ctx: ctx, flush: streamingResponse(response)}, reader); err != nil {
				capture.flow.Incomplete = true
			}
			return
		}
		clearBodyHeaders(w.Header())
		if len(response.Trailer) == 0 {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		}
		capture.deliver(w, response.StatusCode, data)
		return
	}
	capture.deliveredStatus = response.StatusCode
	capture.prepareDelivery(w, response.StatusCode)
	w.WriteHeader(response.StatusCode)
	// Keep genuine trailers-only responses in one ending HEADERS block. An
	// eager Flush would turn them into initial metadata followed by empty DATA.
	stream := streamingResponse(response) && !grpcTrailersOnly(response, r.Method)
	if stream {
		if err := http.NewResponseController(w).Flush(); err != nil {
			capture.flow.Incomplete = true
			return
		}
	}
	capture.deliveredMirror = true
	if _, err := io.Copy(streamWriter{writer: w, ctx: ctx, flush: stream}, capture.responseBody); err != nil {
		capture.flow.Incomplete = true
	} else {
		capture.deliveredComplete = true
	}
}
