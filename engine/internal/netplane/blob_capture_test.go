package netplane

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestProxyMaximumBodyWithSmallTrafficRecordsByteAndReceiptTimings(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	body := bytes.Repeat([]byte("x"), contracts.MaxCapturedBodyBytes)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data := []byte("small")
		if r.URL.Path == "/large" {
			data = body
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(data)
	}))
	defer origin.Close()
	session, err := n.Open(ctx, Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	proxy, _ := url.Parse("http://" + session.Address)
	transport := &http.Transport{Proxy: http.ProxyURL(proxy), DisableCompression: true, MaxConnsPerHost: 17}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
	var workers sync.WaitGroup
	failures := make(chan error, 16)
	for i := 0; i < cap(failures); i++ {
		workers.Add(1)
		go func(index int) {
			defer workers.Done()
			response, err := client.Get(fmt.Sprintf("%s/small/%d", origin.URL, index))
			if err == nil {
				var count int64
				count, err = io.Copy(io.Discard, response.Body)
				response.Body.Close()
				if err == nil && (count != 5 || response.StatusCode != 200) {
					err = fmt.Errorf("small response: %d/%d", response.StatusCode, count)
				}
			}
			failures <- err
		}(i)
	}
	started := time.Now()
	var firstByte time.Time
	request, _ := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotFirstResponseByte: func() { firstByte = time.Now() }}), http.MethodGet, origin.URL+"/large", nil)
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	count, err := io.Copy(io.Discard, response.Body)
	response.Body.Close()
	eof := time.Now()
	if err != nil || count != int64(len(body)) || response.StatusCode != 200 || firstByte.IsZero() {
		t.Fatal("maximum body changed or was refused", count, err)
	}
	workers.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	var large contracts.Flow
	var states []string
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	for {
		wake := n.DB.Wake()
		rows, err := n.DB.List(ctx, "flow", "w")
		if err != nil {
			t.Fatal(err)
		}
		closed := 0
		states = states[:0]
		for _, raw := range rows {
			var flow contracts.Flow
			if err := contracts.DecodeJSON(raw, &flow); err != nil {
				t.Fatal(err)
			}
			states = append(states, fmt.Sprintf("%s lifecycle=%s incomplete=%t truncated=%t error=%q requestComplete=%t responseSize=%s deliveredSize=%s responseRef=%s deliveredRef=%s", flow.URL, flow.Lifecycle, flow.Incomplete, flow.Truncated, flow.Error, flow.RequestComplete, flow.ResponseSize, flow.DeliveredResponseSize, flow.ResponseBodyRef, flow.DeliveredResponseBodyRef))
			if flow.Lifecycle == "closed" && !flow.Incomplete && !flow.Truncated {
				closed++
				if strings.HasSuffix(flow.URL, "/large") {
					large = flow
				}
			}
		}
		if closed == 17 {
			break
		}
		select {
		case <-wake:
		case <-deadline.C:
			t.Fatalf("actual completed captures: %d/17\n%s", closed, strings.Join(states, "\n"))
		}
	}
	receiptObserved := time.Now()
	if large.ResponseSize != strconv.Itoa(len(body)) || large.ResponseHash != digest.Hash(body) || large.ResponseBodyRef == "" || large.DeliveredResponseSize != large.ResponseSize || large.DeliveredResponseHash != large.ResponseHash || large.DeliveredResponseBodyRef == "" || large.DeliveredResponseBodyRef == large.ResponseBodyRef {
		t.Fatal("maximum forwarded bytes did not have exact complete evidence", large)
	}
	data, item, release, err := n.Evidence.ReadOwned(ctx, large.ResponseBodyRef, "w")
	if err != nil {
		t.Fatal(err)
	}
	if item.Kind != "response_body" || !bytes.Equal(data, body) {
		release()
		t.Fatal("maximum body did not survive the actual proxy/BLOB/AES path")
	}
	release()
	delivered, deliveredItem, release, err := n.Evidence.ReadOwned(ctx, large.DeliveredResponseBodyRef, "w")
	if err != nil {
		t.Fatal(err)
	}
	if deliveredItem.Kind != "delivered_response_body" || !bytes.Equal(delivered, body) {
		release()
		t.Fatal("maximum actual delivered bytes lost their distinct evidence kind or exact content")
	}
	release()
	t.Logf("32MiB plus16 small: TTFB=%s EOF=%s durable-receipt-observed=%s; receipt observation is an upper bound, not the internal commit timestamp", firstByte.Sub(started), eof.Sub(started), receiptObserved.Sub(started))
}
