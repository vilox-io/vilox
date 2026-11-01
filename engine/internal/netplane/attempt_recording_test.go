package netplane

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

func recordingRequest(t *testing.T, client *http.Client, target string, body []byte) (int, string) {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/octet-stream")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, string(raw)
}

func TestAttemptRecordingWireReplaySequenceIsolationAndCleanup(t *testing.T) {
	n := setupNet(t)
	var hits atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		w.Header().Add("X-Repeat", "one")
		w.Header().Add("X-Repeat", "two")
		_, _ = w.Write(append([]byte(strconv.FormatInt(hits.Add(1), 10)+":"), body...))
	}))
	defer upstream.Close()
	session, binding := scopedAttempt(t, n, "device-record", "run-record", "attempt-record", nil)
	client := proxyClient(t, session)
	t.Cleanup(client.CloseIdleConnections)
	url := upstream.URL + "/data?x=one&x=two&empty="
	wire := []byte{0, 255, 10, 7}
	recordingRequest(t, client, upstream.URL+"/before", nil)
	recording, err := n.StartAttemptRecording(t.Context(), "w", binding.BindingID, contracts.AttemptNetRecordStartParams{})
	if err != nil {
		t.Fatal(err)
	}
	_, first := recordingRequest(t, client, url, wire)
	_, second := recordingRequest(t, client, url, wire)
	stopped, err := n.StopAttemptRecording(t.Context(), "w", binding.BindingID, contracts.AttemptNetRecordStopParams{RecordingID: recording.RecordingID})
	if err != nil || stopped.State != "complete" || stopped.Count != 2 || stopped.ArchiveEvidenceID == "" || stopped.ThroughSeq == nil {
		t.Fatal(stopped, err)
	}
	raw, _, release, err := n.Evidence.ReadOwned(t.Context(), stopped.ArchiveEvidenceID, "w")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if digest.Hash(raw) != stopped.ArchiveHash {
		t.Fatal("archive receipt hash differs from immutable bytes")
	}
	var archive contracts.NetworkReplayArchive
	if err := contracts.DecodeJSON(raw, &archive); err != nil {
		t.Fatal(err)
	}
	if len(archive.Entries) != 2 || archive.Entries[0].URL != url || archive.Entries[0].RequestBodySHA256 != digest.Hash(wire) || len(archive.Entries[0].EvidenceRefs) < 3 {
		t.Fatal("archive lost raw URL, body identity or original evidence", archive)
	}
	if archive.Entries[0].SourceBindingID != binding.BindingID || archive.Entries[0].SourceFlowID == "" {
		t.Fatal("archive lost producer attribution", archive.Entries[0])
	}
	registration, err := n.ReplayAttempt(t.Context(), "w", binding.BindingID, raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{first, second} {
		status, got := recordingRequest(t, client, url, wire)
		if status != 200 || got != want {
			t.Fatal("replay sequence changed", status, got, want)
		}
	}
	if status, _ := recordingRequest(t, client, url, wire); status != 503 {
		t.Fatal("exhausted replay dispatched upstream", status)
	}
	for _, request := range []struct {
		url  string
		body []byte
	}{{upstream.URL + "/data?x=two&x=one&empty=", wire}, {url, []byte{0, 255, 10, 8}}, {upstream.URL + "/unknown", nil}} {
		if status, _ := recordingRequest(t, client, request.url, request.body); status != 502 {
			t.Fatal("unrecorded wire identity passed replay", status)
		}
	}
	if hits.Load() != 3 {
		t.Fatal("replay performed real upstream HTTP", hits.Load())
	}
	if _, err := n.RemoveAttemptMock(t.Context(), "w", binding.BindingID, contracts.AttemptNetUnmockParams{MockID: registration.MockID}); err != nil {
		t.Fatal(err)
	}
	if status, _ := recordingRequest(t, client, url, wire); status != 200 || hits.Load() != 4 {
		t.Fatal("stopping replay did not restore ordinary proxy", status, hits.Load())
	}
	otherSession, other := scopedAttempt(t, n, "device-other", "run-other", "attempt-other", nil)
	otherClient := proxyClient(t, otherSession)
	t.Cleanup(otherClient.CloseIdleConnections)
	if _, err := n.StopAttemptRecording(t.Context(), "w", other.BindingID, contracts.AttemptNetRecordStopParams{RecordingID: recording.RecordingID}); err == nil {
		t.Fatal("another attempt read a recording handle")
	}
	left, err := n.StartAttemptRecording(t.Context(), "w", binding.BindingID, contracts.AttemptNetRecordStartParams{})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.CloseAttempt(t.Context(), "w", session.SessionID, "device-record", "run-record", "attempt-record"); err != nil {
		t.Fatal(err)
	}
	var cancelled attemptRecording
	if _, err := n.DB.GetInWorkspace(t.Context(), "network_recording", left.RecordingID, "w", &cancelled); err != nil || cancelled.State != "cancelled" || cancelled.ArchiveEvidenceID != "" {
		t.Fatal("attempt close did not cancel its unfinished recording", cancelled, err)
	}
	if _, err := n.StartAttemptRecording(t.Context(), "w", binding.BindingID, contracts.AttemptNetRecordStartParams{}); err == nil {
		t.Fatal("sealed attempt accepted new recording")
	}
	if status, _ := recordingRequest(t, otherClient, url, wire); status != 200 || hits.Load() != 5 {
		t.Fatal("recording closure affected concurrent attempt", status, hits.Load())
	}
}

func TestAttemptRecordingStopWaitsForAdmittedResponseAndCancel(t *testing.T) {
	n := setupNet(t)
	entered := make(chan struct{})
	finish := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		close(entered)
		select {
		case <-finish:
			_, _ = io.WriteString(w, "late-body")
		case <-r.Context().Done():
		}
	}))
	defer upstream.Close()
	session, binding := scopedAttempt(t, n, "device-late-record", "run-late-record", "attempt-late-record", nil)
	client := proxyClient(t, session)
	t.Cleanup(client.CloseIdleConnections)
	recording, err := n.StartAttemptRecording(t.Context(), "w", binding.BindingID, contracts.AttemptNetRecordStartParams{})
	if err != nil {
		t.Fatal(err)
	}
	requestCtx, cancelRequest := context.WithCancel(t.Context())
	defer cancelRequest()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, upstream.URL+"/late", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	<-entered
	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() {
		_, err := n.StopAttemptRecording(ctx, "w", binding.BindingID, contracts.AttemptNetRecordStopParams{RecordingID: recording.RecordingID})
		result <- err
	}()
	// Wait for the actual stop boundary publication, so cancellation tests the
	// response producer wait rather than a scheduling race before admission.
	for {
		wake := n.DB.Wake()
		var current attemptRecording
		if _, err := n.DB.GetInWorkspace(t.Context(), "network_recording", recording.RecordingID, "w", &current); err != nil {
			t.Fatal(err)
		}
		if current.ThroughSeq != nil {
			break
		}
		select {
		case <-wake:
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		}
	}
	select {
	case err := <-result:
		t.Fatal("stop finished while response body was blocked", err)
	default:
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	close(finish)
	if body, err := io.ReadAll(response.Body); err != nil || string(body) != "late-body" {
		t.Fatal(string(body), err)
	}
	stopped, err := n.StopAttemptRecording(t.Context(), "w", binding.BindingID, contracts.AttemptNetRecordStopParams{RecordingID: recording.RecordingID})
	if err != nil || stopped.State != "complete" || stopped.Count != 1 {
		t.Fatal(stopped, err)
	}
}

func TestAttemptRecordingCloseCancelsStopAndActualStreamingProducer(t *testing.T) {
	n := setupNet(t)
	producerClosed := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(producerClosed)
	}))
	defer upstream.Close()
	session, binding := scopedAttempt(t, n, "device-close-record", "run-close-record", "attempt-close-record", nil)
	client := proxyClient(t, session)
	t.Cleanup(client.CloseIdleConnections)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	recording, err := n.StartAttemptRecording(ctx, "w", binding.BindingID, contracts.AttemptNetRecordStartParams{})
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequestWithContext(ctx, "GET", upstream.URL+"/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	stopped := make(chan error, 1)
	go func() {
		_, err := n.StopAttemptRecording(ctx, "w", binding.BindingID, contracts.AttemptNetRecordStopParams{RecordingID: recording.RecordingID})
		stopped <- err
	}()
	for {
		wake := n.DB.Wake()
		var current attemptRecording
		if _, err := n.DB.GetInWorkspace(ctx, "network_recording", recording.RecordingID, "w", &current); err != nil {
			t.Fatal(err)
		}
		if current.ThroughSeq != nil {
			break
		}
		select {
		case <-wake:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if err := n.CloseAttempt(ctx, "w", session.SessionID, "device-close-record", "run-close-record", "attempt-close-record"); err != nil {
		t.Fatal(err)
	}
	if err := <-stopped; err == nil {
		t.Fatal("binding close completed a still-open recording")
	}
	select {
	case <-producerClosed:
	case <-ctx.Done():
		t.Fatal("actual upstream producer survived closure", ctx.Err())
	}
	var current attemptRecording
	if _, err := n.DB.GetInWorkspace(ctx, "network_recording", recording.RecordingID, "w", &current); err != nil {
		t.Fatal(err)
	}
	if current.State != "cancelled" || current.ArchiveEvidenceID != "" {
		t.Fatal(current)
	}
	var closed contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", binding.BindingID, "w", &closed); err != nil {
		t.Fatal(err)
	}
	if closed.State != "sealed" || closed.Ready {
		t.Fatal("recording cancellation did not accompany the binding's actual closure", closed)
	}
}

func TestReplayUsesRawWireHashWithoutGuessingEncoding(t *testing.T) {
	n := setupNet(t)
	session, binding := scopedAttempt(t, n, "device-wire", "run-wire", "attempt-wire", nil)
	client := proxyClient(t, session)
	t.Cleanup(client.CloseIdleConnections)
	body := []byte("arbitrary binary, not gzip or protobuf")
	archive := contracts.NetworkReplayArchive{Version: 1, Entries: []contracts.NetworkReplayEntry{{Method: "POST", URL: "http://wire.invalid/rpc?a=1&a=2", RequestBodySHA256: digest.Hash(body), Response: contracts.NetworkMockResponse{Status: 200, BodyBase64: base64.StdEncoding.EncodeToString([]byte("wire matched"))}, SourceFlowID: "flow", SourceBindingID: "binding", EvidenceRefs: []string{}}}}
	raw, err := json.Marshal(archive)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.ReplayAttempt(t.Context(), "w", binding.BindingID, raw); err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest("POST", archive.Entries[0].URL, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Encoding", "gzip")
	request.Header.Set("Content-Type", "application/grpc")
	request.Header.Set("Grpc-Encoding", "unknown")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	got, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != 200 || string(got) != "wire matched" {
		t.Fatal(response.StatusCode, string(got), err)
	}
}

func TestAttemptRecordingReplaysActualH2GRPCMultiFrameAndTrailers(t *testing.T) {
	n := setupNet(t)
	messages := []GRPCMessage{{Body: []byte{0x0a, 1, 'a'}}, {Compressed: true, Body: []byte{0x0a, 1, 'b'}}}
	wire, err := EncodeGRPC(messages, "zstd")
	if err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int64
	origin := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 {
			t.Errorf("upstream was %s", r.Proto)
		}
		hits.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/grpc+proto")
		w.Header().Set("Grpc-Encoding", "zstd")
		w.Header().Set("Trailer", "Grpc-Status, X-Repeat")
		_, _ = w.Write(wire)
		w.Header().Set("Grpc-Status", "0")
		w.Header()["X-Repeat"] = []string{"one", "two"}
	}))
	origin.EnableHTTP2 = true
	origin.StartTLS()
	defer origin.Close()
	session, binding := scopedAttempt(t, n, "device-h2-record", "run-h2-record", "attempt-h2-record", nil)
	locked, _, err := n.lockAttemptBinding(t.Context(), "w", binding.BindingID)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(origin.Certificate())
	locked.Transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	locked.Transport.ForceAttemptHTTP2 = true
	locked.admission.Unlock()
	client := tunnelClient(t, n, session, true)
	send := func() {
		t.Helper()
		request, err := http.NewRequestWithContext(t.Context(), "POST", origin.URL+"/fixture.Service/Stream", bytes.NewReader(wire))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/grpc+proto")
		request.Header.Set("Grpc-Encoding", "zstd")
		request.Header.Set("Te", "trailers")
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil || response.ProtoMajor != 2 || response.StatusCode != 200 || !bytes.Equal(body, wire) {
			t.Fatal(response.Proto, response.StatusCode, body, err)
		}
		decoded, err := DecodeGRPC(body, response.Header.Get("Grpc-Encoding"))
		if err != nil || !reflect.DeepEqual(decoded, messages) || response.Trailer.Get("Grpc-Status") != "0" || !reflect.DeepEqual(response.Trailer.Values("X-Repeat"), []string{"one", "two"}) {
			t.Fatal(decoded, response.Header, response.Trailer, err)
		}
	}
	recording, err := n.StartAttemptRecording(t.Context(), "w", binding.BindingID, contracts.AttemptNetRecordStartParams{})
	if err != nil {
		t.Fatal(err)
	}
	send()
	stopped, err := n.StopAttemptRecording(t.Context(), "w", binding.BindingID, contracts.AttemptNetRecordStopParams{RecordingID: recording.RecordingID})
	if err != nil || stopped.State != "complete" || stopped.Count != 1 {
		t.Fatal(stopped, err)
	}
	raw, _, release, err := n.Evidence.ReadOwned(t.Context(), stopped.ArchiveEvidenceID, "w")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := n.ReplayAttempt(t.Context(), "w", binding.BindingID, raw); err != nil {
		t.Fatal(err)
	}
	send()
	if hits.Load() != 1 {
		t.Fatal("replay reached real H2 origin", hits.Load())
	}
}

func TestAttemptRecordingInterruptedResponseIsNotReplayable(t *testing.T) {
	n := setupNet(t)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(w, "partial")
	}))
	defer origin.Close()
	session, binding := scopedAttempt(t, n, "device-incomplete-record", "run-incomplete-record", "attempt-incomplete-record", nil)
	client := proxyClient(t, session)
	t.Cleanup(client.CloseIdleConnections)
	recording, err := n.StartAttemptRecording(t.Context(), "w", binding.BindingID, contracts.AttemptNetRecordStartParams{})
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Get(origin.URL + "/partial")
	if err != nil {
		t.Fatal(err)
	}
	_, readErr := io.ReadAll(response.Body)
	response.Body.Close()
	if readErr == nil {
		t.Fatal("actual truncated HTTP unexpectedly completed")
	}
	stopped, err := n.StopAttemptRecording(t.Context(), "w", binding.BindingID, contracts.AttemptNetRecordStopParams{RecordingID: recording.RecordingID})
	if err != nil || stopped.State != "incomplete" || stopped.Count != 1 || stopped.ArchiveEvidenceID != "" || len(stopped.EvidenceRefs) == 0 {
		t.Fatal(stopped, err)
	}
}

func TestAttemptRecordingCompleteHTTPWithInvalidGRPCIsIncomplete(t *testing.T) {
	for _, test := range []struct {
		name, status, encoding string
		wire                   []byte
	}{
		{name: "truncated frame", status: "0", wire: []byte{0, 0, 0, 0, 2, 'a'}},
		{name: "unknown compression", status: "0", encoding: "unknown", wire: []byte{1, 0, 0, 0, 1, 'a'}},
		{name: "missing terminal status", wire: []byte{0, 0, 0, 0, 0}},
		{name: "noncanonical terminal status", status: "00", wire: []byte{0, 0, 0, 0, 0}},
	} {
		t.Run(test.name, func(t *testing.T) {
			n := setupNet(t)
			origin := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.ProtoMajor != 2 {
					t.Errorf("actual upstream is %s", r.Proto)
				}
				_, _ = io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "application/grpc+proto")
				w.Header().Set("Grpc-Encoding", test.encoding)
				w.Header().Set("Trailer", "Grpc-Status")
				_, _ = w.Write(test.wire)
				if test.status != "" {
					w.Header().Set("Grpc-Status", test.status)
				}
			}))
			origin.EnableHTTP2 = true
			origin.StartTLS()
			defer origin.Close()
			session, binding := scopedAttempt(t, n, "device-invalid-grpc", "run-invalid-grpc", "attempt-invalid-grpc", nil)
			locked, _, err := n.lockAttemptBinding(t.Context(), "w", binding.BindingID)
			if err != nil {
				t.Fatal(err)
			}
			roots := x509.NewCertPool()
			roots.AddCert(origin.Certificate())
			locked.Transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
			locked.admission.Unlock()
			client := tunnelClient(t, n, session, true)
			recording, err := n.StartAttemptRecording(t.Context(), "w", binding.BindingID, contracts.AttemptNetRecordStartParams{})
			if err != nil {
				t.Fatal(err)
			}
			request, err := http.NewRequestWithContext(t.Context(), "POST", origin.URL+"/fixture.Service/Stream", bytes.NewReader([]byte{0, 0, 0, 0, 0}))
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Content-Type", "application/grpc+proto")
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil || response.ProtoMajor != 2 || !bytes.Equal(body, test.wire) {
				t.Fatal("HTTP itself must complete with the exact observed invalid gRPC bytes", response.Proto, body, err)
			}
			stopped, err := n.StopAttemptRecording(t.Context(), "w", binding.BindingID, contracts.AttemptNetRecordStopParams{RecordingID: recording.RecordingID})
			if err != nil || stopped.State != "incomplete" || stopped.Count != 1 || stopped.ArchiveEvidenceID != "" || len(stopped.EvidenceRefs) < 3 {
				t.Fatal("unreplayable terminal gRPC was published as a complete archive", stopped, err)
			}
			flows, err := n.BindingFlows(t.Context(), "w", binding.BindingID)
			if err != nil || len(flows) != 1 {
				t.Fatal(flows, err)
			}
			flow := flows[0]
			if flow.Lifecycle != "closed" || flow.Incomplete || flow.Truncated || flow.Error != "" || !bytes.Equal(rawEvidence(t, n, flow.DeliveredResponseBodyRef), test.wire) {
				t.Fatal("recording eligibility changed the actual complete HTTP capture", flow)
			}
		})
	}
}

func TestAttemptRecordingWindowUsesFirstPublicationNotLaterUpdates(t *testing.T) {
	n := setupNet(t)
	finishOld := make(chan struct{})
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old" {
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			select {
			case <-finishOld:
			case <-r.Context().Done():
				return
			}
		}
		_, _ = io.WriteString(w, r.URL.Path)
	}))
	defer origin.Close()
	session, binding := scopedAttempt(t, n, "device-window", "run-window", "attempt-window", nil)
	client := proxyClient(t, session)
	t.Cleanup(client.CloseIdleConnections)
	oldCtx, cancelOld := context.WithCancel(t.Context())
	defer cancelOld()
	oldRequest, err := http.NewRequestWithContext(oldCtx, "GET", origin.URL+"/old", nil)
	if err != nil {
		t.Fatal(err)
	}
	oldResponse, err := client.Do(oldRequest)
	if err != nil {
		t.Fatal(err)
	}
	defer oldResponse.Body.Close()
	recording, err := n.StartAttemptRecording(t.Context(), "w", binding.BindingID, contracts.AttemptNetRecordStartParams{})
	if err != nil {
		t.Fatal(err)
	}
	recordingRequest(t, client, origin.URL+"/inside", nil)
	stopped, err := n.StopAttemptRecording(t.Context(), "w", binding.BindingID, contracts.AttemptNetRecordStopParams{RecordingID: recording.RecordingID})
	if err != nil || stopped.State != "complete" || stopped.Count != 1 {
		t.Fatal(stopped, err)
	}
	close(finishOld)
	if _, err := io.ReadAll(oldResponse.Body); err != nil {
		t.Fatal(err)
	}
	recordingRequest(t, client, origin.URL+"/outside", nil)
	again, err := n.StopAttemptRecording(t.Context(), "w", binding.BindingID, contracts.AttemptNetRecordStopParams{RecordingID: recording.RecordingID})
	if err != nil || again.ArchiveHash != stopped.ArchiveHash || again.Count != 1 {
		t.Fatal("post-stop updates changed frozen membership", again, err)
	}
}
