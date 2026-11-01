package android

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func captureRoutingRequest() contracts.NativeNetworkCaptureRoutingRequest {
	return contracts.NativeNetworkCaptureRoutingRequest{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: "device", PreparationID: "preparation"}
}
func captureRoutingResult() contracts.NativeNetworkCaptureRoutingResult {
	return contracts.NativeNetworkCaptureRoutingResult{DeviceID: "device", PreparationID: "preparation", UnderlyingNetworkHandle: "9007199254740993", DnsAddress: "192.0.2.53:53"}
}

func TestNetworkCaptureRoutingPreparedCarrierExactRequestAndCallerDeadline(t *testing.T) {
	for _, dns := range []string{"192.0.2.53:53", "[2001:db8::53]:53"} {
		t.Run(dns, func(t *testing.T) {
			var calls atomic.Int64
			provider, agent := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != "/v2/network-capture/routing" {
					t.Error("routing performed a capture mutation", r.URL.Path)
				}
				var got contracts.NativeNetworkCaptureRoutingRequest
				captureDecode(t, r, &got)
				if got != captureRoutingRequest() {
					t.Error("routing request changed", got)
				}
				result := captureRoutingResult()
				result.DnsAddress = dns
				captureWrite(t, w, result)
			})
			provider.DialAgent = func(context.Context, contracts.Device, string) (*providers.Agent, error) {
				t.Error("routing attempted a native reconnect")
				return nil, errors.New("unexpected reconnect")
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
			defer cancel()
			deadline, _ := ctx.Deadline()
			transport := agent.Control.Transport
			agent.Control.Transport = captureRoundTrip(func(r *http.Request) (*http.Response, error) {
				if got, ok := r.Context().Deadline(); !ok || !got.Equal(deadline) {
					t.Error("routing invented another deadline", got, deadline)
				}
				return transport.RoundTrip(r)
			})
			got, err := provider.NetworkCaptureRouting(ctx, captureDevice(), captureRoutingRequest())
			want := captureRoutingResult()
			want.DnsAddress = dns
			if err != nil || !reflect.DeepEqual(got, want) || calls.Load() != 1 {
				t.Fatal(got, err, calls.Load())
			}
		})
	}
}

func TestNetworkCaptureRoutingIdentitySchemaAndMissingCarrierRejectBeforeWrite(t *testing.T) {
	var calls atomic.Int64
	provider, agent := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(500) })
	for _, change := range []func(*contracts.NativeNetworkCaptureRoutingRequest){
		func(q *contracts.NativeNetworkCaptureRoutingRequest) { q.DeviceID = "foreign" },
		func(q *contracts.NativeNetworkCaptureRoutingRequest) { q.PreparationID = "foreign" },
		func(q *contracts.NativeNetworkCaptureRoutingRequest) { q.ProtocolVersion = "1.0.0" },
		func(q *contracts.NativeNetworkCaptureRoutingRequest) { q.DeviceID = "" },
	} {
		q := captureRoutingRequest()
		change(&q)
		_, err := provider.NetworkCaptureRouting(t.Context(), captureDevice(), q)
		captureNotWritten(t, err)
	}
	untyped := map[string]any{"protocolVersion": "2.0.0", "deviceId": "device", "preparationId": "preparation", "dnsAddress": "192.0.2.1:53"}
	var result contracts.NativeNetworkCaptureRoutingResult
	captureNotWritten(t, agent.Call(t.Context(), "network-capture/routing", untyped, &result))
	delete(untyped, "dnsAddress")
	delete(untyped, "preparationId")
	captureNotWritten(t, agent.Call(t.Context(), "network-capture/routing", untyped, &result))
	wrongPlatform := captureDevice()
	wrongPlatform.Platform = "ios"
	_, err := provider.NetworkCaptureRouting(t.Context(), wrongPlatform, captureRoutingRequest())
	captureNotWritten(t, err)
	missing := New("must-not-execute-adb", providers.NewRegistry())
	missing.DialAgent = func(context.Context, contracts.Device, string) (*providers.Agent, error) {
		t.Error("missing carrier triggered reconnect")
		return nil, errors.New("unexpected reconnect")
	}
	_, err = missing.NetworkCaptureRouting(t.Context(), captureDevice(), captureRoutingRequest())
	captureNotWritten(t, err)
	if calls.Load() != 0 {
		t.Fatal("invalid read reached native", calls.Load())
	}
}

func TestNetworkCaptureRoutingValidatesNativeResponseShapeAndExactBootstrap(t *testing.T) {
	for _, field := range []string{"deviceId", "preparationId", "underlyingNetworkHandle", "dnsAddress"} {
		t.Run("missing-"+field, func(t *testing.T) {
			provider, _ := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
				value := map[string]any{"deviceId": "device", "preparationId": "preparation", "underlyingNetworkHandle": "123", "dnsAddress": "192.0.2.53:53"}
				delete(value, field)
				captureWrite(t, w, value)
			})
			_, err := provider.NetworkCaptureRouting(t.Context(), captureDevice(), captureRoutingRequest())
			captureCode(t, err, "NATIVE_RESPONSE_SHAPE_INVALID")
		})
	}
	for _, field := range []string{"deviceId", "preparationId"} {
		t.Run("foreign-"+field, func(t *testing.T) {
			provider, _ := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
				value := map[string]any{"deviceId": "device", "preparationId": "preparation", "underlyingNetworkHandle": "123", "dnsAddress": "192.0.2.53:53"}
				value[field] = "foreign"
				captureWrite(t, w, value)
			})
			_, err := provider.NetworkCaptureRouting(t.Context(), captureDevice(), captureRoutingRequest())
			captureCode(t, err, "NETWORK_CAPTURE_ROUTING_REPLY_OWNER_MISMATCH")
		})
	}
	for name, value := range map[string]any{"number": int64(123), "zero": "0", "leading-zero": "01", "negative": "-1", "fraction": "1.5"} {
		t.Run("handle-"+name, func(t *testing.T) {
			provider, _ := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
				captureWrite(t, w, map[string]any{"deviceId": "device", "preparationId": "preparation", "underlyingNetworkHandle": value, "dnsAddress": "192.0.2.53:53"})
			})
			_, err := provider.NetworkCaptureRouting(t.Context(), captureDevice(), captureRoutingRequest())
			captureCode(t, err, "NATIVE_RESPONSE_SHAPE_INVALID")
		})
	}
}

func TestNetworkCaptureRoutingRejectsUnknownResponseFields(t *testing.T) {
	provider, _ := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		captureWrite(t, w, map[string]any{"deviceId": "device", "preparationId": "preparation", "underlyingNetworkHandle": "123", "dnsAddress": "192.0.2.53:53", "dnsServers": []string{"192.0.2.53"}})
	})
	_, err := provider.NetworkCaptureRouting(t.Context(), captureDevice(), captureRoutingRequest())
	captureCode(t, err, "NATIVE_RESPONSE_SHAPE_INVALID")
}

func TestNetworkCaptureRoutingRejectsNonNumericDnsPortAndHandleOverflow(t *testing.T) {
	for _, dns := range []string{"hostname.invalid:53", "http://192.0.2.53:53", "192.0.2.53:53/path", "192.0.2.53:5353", "2001:db8::53:53", "192.0.2.53:0"} {
		t.Run(dns, func(t *testing.T) {
			provider, _ := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
				value := captureRoutingResult()
				value.DnsAddress = dns
				captureWrite(t, w, value)
			})
			_, err := provider.NetworkCaptureRouting(t.Context(), captureDevice(), captureRoutingRequest())
			captureCode(t, err, "NETWORK_CAPTURE_ROUTING_REPLY_INVALID")
		})
	}
	provider, _ := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		value := captureRoutingResult()
		value.UnderlyingNetworkHandle = "9223372036854775808"
		captureWrite(t, w, value)
	})
	_, err := provider.NetworkCaptureRouting(t.Context(), captureDevice(), captureRoutingRequest())
	captureCode(t, err, "NETWORK_CAPTURE_ROUTING_REPLY_INVALID")
}

func TestNetworkCaptureRoutingUnavailableReplyAndCancellationNeverReconnectOrRetry(t *testing.T) {
	var calls atomic.Int64
	provider, _ := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"NATIVE_REQUEST_INVALID","message":"VPN_CURRENT_NETWORK_DNS_UNAVAILABLE"}`))
	})
	_, err := provider.NetworkCaptureRouting(t.Context(), captureDevice(), captureRoutingRequest())
	captureCode(t, err, "NATIVE_HTTP_RESPONSE_INVALID")
	if calls.Load() != 1 {
		t.Fatal("unavailable routing triggered another operation", calls.Load())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = provider.NetworkCaptureRouting(ctx, captureDevice(), captureRoutingRequest())
	captureNotWritten(t, err)
	if calls.Load() != 1 || !errors.Is(err, context.Canceled) {
		t.Fatal(calls.Load(), err)
	}
}

func TestNetworkCaptureRoutingCallerCancellationAbortsOnlyCurrentRead(t *testing.T) {
	entered, abandoned, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	defer close(release)
	var calls atomic.Int64
	provider, _ := captureTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var request contracts.NativeNetworkCaptureRoutingRequest
		captureDecode(t, r, &request)
		close(entered)
		select {
		case <-r.Context().Done():
			close(abandoned)
		case <-release:
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := provider.NetworkCaptureRouting(ctx, captureDevice(), captureRoutingRequest())
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("routing did not enter native carrier")
	}
	cancel()
	select {
	case err := <-result:
		var transport *providers.TransportError
		if !errors.As(err, &transport) || !transport.Written || !errors.Is(err, context.Canceled) {
			t.Fatal("read cancellation lost exact write facts", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("routing did not return after cancellation")
	}
	select {
	case <-abandoned:
	case <-time.After(5 * time.Second):
		t.Fatal("native read connection remained open")
	}
	if calls.Load() != 1 {
		t.Fatal("read cancellation retried", calls.Load())
	}
}
