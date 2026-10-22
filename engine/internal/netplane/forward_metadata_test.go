package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestStaticMockStillDeliversAllBytesWhenCaptureBudgetIsExhausted(t *testing.T) {
	n := setupNet(t)
	n.captureMemory = newCaptureMemory(64, 64)
	body := strings.Repeat("static-mock-", 1000)
	session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{{ID: "static", Action: "mock", Status: 200, Body: body}}})
	if err != nil {
		t.Fatal(err)
	}
	client := proxyClient(t, session)
	defer client.CloseIdleConnections()
	response, err := client.Get("http://upstream.invalid/mock")
	if err != nil {
		t.Fatal(err)
	}
	actual, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || string(actual) != body || response.StatusCode != 200 {
		t.Fatal("capture pressure changed static mock bytes", response.StatusCode, len(actual), err)
	}
	flow := savedFlow(t, n, "w")
	if !flow.Incomplete || !flow.Truncated || flow.Lifecycle != "closed" || flow.ResponseSize != strconv.Itoa(len(body)) {
		t.Fatal("capture gap was not explicit", flow)
	}
}

func TestMockMetadataRetainsRepeatedCookiesDateAndActualBodySemantics(t *testing.T) {
	for _, test := range []struct {
		name, method string
		status       int64
		body         string
	}{
		{"body", http.MethodGet, 200, "actual response"},
		{"head", http.MethodHead, 200, "representation omitted for HEAD"},
		{"no-content", http.MethodGet, 204, "must not be sent"},
		{"not-modified", http.MethodGet, 304, "must not be sent"},
	} {
		t.Run(test.name, func(t *testing.T) {
			n := setupNet(t)
			session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{{ID: "metadata", Action: "mock", Status: test.status, Body: test.body, Headers: map[string][]string{"Set-Cookie": {"one=1; Path=/", "two=2; Path=/"}}}}})
			if err != nil {
				t.Fatal(err)
			}
			client := proxyClient(t, session)
			defer client.CloseIdleConnections()
			request, _ := http.NewRequest(test.method, "http://upstream.invalid/mock", nil)
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			actual, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil || response.StatusCode != int(test.status) || len(response.Header.Values("Set-Cookie")) != 2 {
				t.Fatal(response.Header, err)
			}
			flow := savedFlow(t, n, "w")
			exchange := decodedExchange(t, n, flow)
			metadata := exchange.DeliveredResponse
			if flow.Incomplete || metadata.Headers["Date"][0] != response.Header.Get("Date") || len(metadata.Headers["Set-Cookie"]) != 2 || metadata.Status != test.status {
				t.Fatal("delivered metadata disagreed with actual HTTP client", flow, metadata, response.Header)
			}
			if exchange.Response.Status != 0 {
				t.Fatal("mock invented an upstream response", exchange.Response)
			}
			if test.method == http.MethodHead || test.status == 204 || test.status == 304 {
				if len(actual) != 0 || flow.ResponseBodyRef != "" || flow.DeliveredResponseSize != "0" || len(rawEvidence(t, n, flow.DeliveredResponseBodyRef)) != 0 {
					t.Fatal("unsent representation was recorded as delivered bytes", flow, string(actual))
				}
			} else if string(actual) != test.body || string(rawEvidence(t, n, flow.DeliveredResponseBodyRef)) != test.body {
				t.Fatal("actual delivered body was lost", flow)
			}
			if test.status == 204 || test.status == 304 {
				if metadata.ContentLength != "" || response.Header.Get("Content-Length") != "" {
					t.Fatal("body-forbidden status claimed Content-Length", metadata, response.Header)
				}
			} else if metadata.ContentLength != strconv.Itoa(len(test.body)) || metadata.Headers["Content-Length"][0] != response.Header.Get("Content-Length") {
				t.Fatal("explicit delivered representation length disagreed", metadata, response.Header)
			}
		})
	}
}

func TestRecoveryInterruptsOpenFlowWithoutMovingWorkspaceOrReplacingRawCheckpoint(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	if err := n.DB.Put(ctx, "workspace", "other", "other", contracts.Workspace{WorkspaceID: "other"}); err != nil {
		t.Fatal(err)
	}
	checkpoint, err := n.Evidence.Put(ctx, "other", "network_exchange", []byte(`{"version":1,"private":"header-checkpoint"}`), true, "unmasked")
	if err != nil {
		t.Fatal(err)
	}
	before := contracts.Flow{FlowID: "open-flow", Lifecycle: "open", Incomplete: true, ExchangeRef: checkpoint.EvidenceID, BindingID: "binding", DeviceID: "device"}
	if err := n.DB.Put(ctx, "flow", before.FlowID, "other", before); err != nil {
		t.Fatal(err)
	}
	if err := n.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	var recovered contracts.Flow
	if _, err := n.DB.GetInWorkspace(ctx, "flow", before.FlowID, "other", &recovered); err != nil {
		t.Fatal(err)
	}
	if recovered.Lifecycle != "interrupted" || !recovered.Incomplete || recovered.Error != "host_interrupted_capture" || recovered.ExchangeRef != before.ExchangeRef || recovered.ResponseBodyRef != "" {
		t.Fatal("restart fabricated completion or replaced immutable evidence", recovered)
	}
	if _, err := n.DB.GetInWorkspace(ctx, "flow", before.FlowID, "w", &recovered); err == nil {
		t.Fatal("recovery moved an open flow to a different workspace")
	}
}
