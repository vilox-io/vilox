package netplane

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
	"golang.org/x/net/http/httpguts"
)

func validateReplayURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Opaque != "" || strings.Contains(raw, "#") {
		return errors.New("NETWORK_EXACT_URL_INVALID")
	}
	return nil
}

// Replay compiles wire identities into the same immutable state programs used
// by authored Mock rules. Unknown requests and exhausted sequences fail closed.
// The caller must supply bytes from the attempt's frozen, hash-verified asset.
func (n *Netplane) ReplayAttempt(ctx context.Context, workspace, bindingID string, raw []byte) (contracts.NetworkMockRegistration, error) {
	if len(raw) > contracts.MaxWorkspaceCaptureMemoryBytes/2 || !n.ruleMemory.acquire(workspace, len(raw)*2) {
		return contracts.NetworkMockRegistration{}, errRuleMemory
	}
	defer n.ruleMemory.release(workspace, len(raw)*2)
	var archive contracts.NetworkReplayArchive
	if err := contracts.DecodeJSON(raw, &archive); err != nil {
		return contracts.NetworkMockRegistration{}, err
	}
	if err := contracts.Validate("NetworkReplayArchive", archive); err != nil {
		return contracts.NetworkMockRegistration{}, err
	}
	rules, err := replayRules(archive, store.ID("replay"))
	if err != nil {
		return contracts.NetworkMockRegistration{}, err
	}
	return n.RegisterAttemptMock(ctx, workspace, bindingID, contracts.AttemptNetMockParams{Rules: rules})
}

func replayRules(archive contracts.NetworkReplayArchive, prefix string) ([]Rule, error) {
	rules := []Rule{}
	indices := map[string]int{}
	for _, entry := range archive.Entries {
		if err := validateReplayURL(entry.URL); err != nil {
			return nil, err
		}
		if !httpguts.ValidHeaderFieldName(entry.Method) {
			return nil, errors.New("NETWORK_REPLAY_METHOD_INVALID")
		}
		key := entry.Method + "\n" + entry.URL + "\n" + entry.RequestBodySHA256
		index, exists := indices[key]
		if !exists {
			index = len(rules)
			indices[key] = index
			rules = append(rules, Rule{ID: prefix + "_" + strconv.Itoa(index), Action: "mock", Method: entry.Method, URL: entry.URL, RequestBodySHA256: entry.RequestBodySHA256, State: &contracts.NetworkMockStateSpec{Exhaustion: "failClosed", Sequence: []contracts.NetworkMockStep{}}})
		}
		rules[index].State.Sequence = append(rules[index].State.Sequence, contracts.NetworkMockStep{Count: 1, Response: entry.Response})
	}
	rules = append(rules, Rule{ID: prefix + "_unrecorded", Action: "error"})
	return rules, nil
}

func replayHeaders(source map[string][]string, trailers bool) map[string][]string {
	result := map[string][]string{}
	blocked := map[string]bool{"connection": true, "proxy-connection": true, "keep-alive": true, "proxy-authenticate": true, "proxy-authorization": true, "te": true, "trailer": true, "transfer-encoding": true, "upgrade": true, "content-length": true}
	for _, value := range http.Header(source).Values("Connection") {
		for _, name := range strings.Split(value, ",") {
			blocked[strings.ToLower(strings.TrimSpace(name))] = true
		}
	}
	for name, values := range source {
		name = strings.ToLower(name)
		if !blocked[name] && len(values) != 0 {
			if !trailers {
				name = http.CanonicalHeaderKey(name)
			}
			result[name] = append([]string{}, values...)
		}
	}
	return result
}

// Only terminal complete publications can become replay assets. The payload is
// the response actually delivered to the client, including preserved gRPC wire
// frames and terminal metadata; protobuf types are never inferred.
func (n *Netplane) recordedEntry(ctx context.Context, workspace string, flow contracts.Flow, reserve func(int) error) (contracts.NetworkReplayEntry, bool, error) {
	entry := contracts.NetworkReplayEntry{Method: flow.Method, URL: flow.URL, SourceFlowID: flow.FlowID, SourceBindingID: flow.BindingID, EvidenceRefs: []string{}}
	for _, ref := range []string{flow.ExchangeRef, flow.RequestBodyRef, flow.ResponseBodyRef, flow.DeliveredResponseBodyRef} {
		if ref != "" {
			entry.EvidenceRefs = append(entry.EvidenceRefs, ref)
		}
	}
	// Incomplete members also retain their already committed stream evidence.
	entry.EvidenceRefs = append(entry.EvidenceRefs, flow.StreamEvidenceRefs...)
	if flow.Lifecycle == "open" || flow.Lifecycle == "" || flow.Incomplete || flow.Truncated || flow.Error != "" || !flow.RequestComplete || flow.Status == http.StatusSwitchingProtocols || flow.ExchangeRef == "" {
		return entry, false, nil
	}
	if err := validateReplayURL(flow.URL); err != nil {
		return entry, false, err
	}
	raw, _, release, err := n.Evidence.ReadOwned(ctx, flow.ExchangeRef, workspace)
	if err != nil {
		return entry, false, err
	}
	defer release()
	if err := reserve(len(raw)*4 + 256); err != nil {
		return entry, false, err
	}
	var exchange contracts.NetworkExchange
	if err := contracts.DecodeJSON(raw, &exchange); err != nil {
		return entry, false, err
	}
	if exchange.FlowID != flow.FlowID || exchange.Request.Method != flow.Method || exchange.Request.URL != flow.URL {
		return entry, false, errors.New("NETWORK_RECORDING_EXCHANGE_MISMATCH")
	}
	readBody := func(ref, hash, size string, consume func([]byte) error) (bool, error) {
		if ref == "" {
			return size == "0" && hash == digest.Hash(nil), nil
		}
		body, _, release, err := n.Evidence.ReadOwned(ctx, ref, workspace)
		if err != nil {
			return false, err
		}
		defer release()
		if size != strconv.Itoa(len(body)) || hash != digest.Hash(body) {
			return false, nil
		}
		if consume != nil {
			if err := consume(body); err != nil {
				return false, err
			}
		}
		return true, nil
	}
	complete, err := readBody(flow.RequestBodyRef, flow.RequestHash, flow.RequestSize, nil)
	if err != nil || !complete {
		return entry, false, err
	}
	entry.RequestBodySHA256 = flow.RequestHash
	response := exchange.DeliveredResponse
	var encodedBody string
	wireReplayable := true
	complete, err = readBody(flow.DeliveredResponseBodyRef, flow.DeliveredResponseHash, flow.DeliveredResponseSize, func(body []byte) error {
		if response.GrpcTrailersOnly != nil {
			scope := &rewriteScope{pool: n.ruleMemory, workspace: workspace}
			err := scope.validateGRPCWire(ctx, body, http.Header(response.Headers).Get("Grpc-Encoding"))
			scope.close()
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if errors.Is(err, errRewriteMemory) {
					return err
				}
				// A complete HTTP body may still be an invalid or unsupported
				// framed stream. Keep its source facts, but publish no replay.
				wireReplayable = false
				return nil
			}
		}
		// Retain the base64 string and its JSON publication copies under the
		// existing rule memory budget until the archive commit settles.
		if err := reserve(base64.StdEncoding.EncodedLen(len(body)) * 3); err != nil {
			return err
		}
		encodedBody = base64.StdEncoding.EncodeToString(body)
		return nil
	})
	if err != nil || !complete || !wireReplayable {
		return entry, false, err
	}
	if response.Status < 200 || response.Status > 599 {
		return entry, false, nil
	}
	entry.Response = contracts.NetworkMockResponse{Status: response.Status, Headers: replayHeaders(response.Headers, false), BodyBase64: encodedBody, Trailers: replayHeaders(response.Trailers, true), Grpc: response.GrpcTrailersOnly != nil, GrpcTrailersOnly: response.GrpcTrailersOnly}
	if entry.Response.Grpc && *entry.Response.GrpcTrailersOnly {
		for _, name := range []string{"grpc-status", "grpc-message", "grpc-status-details-bin"} {
			key := http.CanonicalHeaderKey(name)
			if values := entry.Response.Headers[key]; len(values) != 0 {
				entry.Response.Trailers[name] = values
				delete(entry.Response.Headers, key)
			}
		}
	}
	if !entry.Response.Grpc && len(entry.Response.Trailers) != 0 {
		// The existing Mock response contract cannot emit HTTP terminal
		// trailers. Preserve that gap instead of dropping observed metadata.
		return entry, false, nil
	}
	if entry.Response.Grpc && validateGRPCMock(responseRule(Rule{Method: flow.Method}, entry.Response)) != nil {
		return entry, false, nil
	}
	return entry, true, nil
}
