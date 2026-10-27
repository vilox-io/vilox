package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

type nativeCaptureHTTPProvider struct {
	providers.Provider
	agent *providers.Agent
}

func (p *nativeCaptureHTTPProvider) Observe(ctx context.Context, d contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	var raw providers.RawObservation
	err := p.agent.Call(ctx, "observe", contracts.NativeObservationRequest{SessionID: d.SessionID, Projection: projection}, &raw)
	return raw, err
}

// Real JSON/HTTP decoding checks both the read amplification boundary and the
// trust decision. This is protocol-fixture evidence, never device acceptance.
func TestObserveConsumesOneNativeCaptureAndRejectsInvalidBookends(t *testing.T) {
	for _, mode := range []string{"bookended", "different peer", "screen only"} {
		t.Run(mode, func(t *testing.T) {
			a, base, hold := setup(t)
			ctx := context.Background()
			d, err := a.Device(ctx, hold.DeviceID)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "screen only" {
				d.Platform = "ios"
				if err := a.Store.Put(ctx, "device", d.DeviceID, "", d); err != nil {
					t.Fatal(err)
				}
			}
			var calls atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v2/observe" {
					t.Error("unexpected native endpoint", r.URL.Path)
					w.WriteHeader(404)
					return
				}
				calls.Add(1)
				raw, err := base.Observe(r.Context(), d, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
				if err != nil {
					t.Error(err)
					w.WriteHeader(500)
					return
				}
				if mode == "different peer" {
					var capture contracts.NativeCaptureEvidence
					if err := contracts.DecodeJSON(raw.Capture, &capture); err != nil {
						t.Error(err)
						w.WriteHeader(500)
						return
					}
					capture.PeerTree[0].Text = "changed across PNG"
					raw.Capture, _ = json.Marshal(capture)
				}
				if mode == "screen only" {
					complete := false
					raw.Tree, raw.TreeComplete, raw.KeyboardVisible, raw.AppContext = []contracts.UINode{}, &complete, nil, "unknown"
					raw.Capture, _ = json.Marshal(map[string]any{"method": "screen-only-v1", "source": contracts.NativeCaptureSource{SessionID: d.SessionID}})
				}
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(raw); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			agent, err := providers.NewAgent(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer agent.Close(ctx)
			a.providers[d.Platform] = &nativeCaptureHTTPProvider{Provider: base, agent: agent}
			observation, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
			if calls.Load() != 1 {
				t.Fatal("Engine repeated the complete native capture", calls.Load())
			}
			if mode == "different peer" {
				if ObservationFailureCode(err) != "OBSERVATION_NATIVE_VALIDATION_FAILED" {
					t.Fatal("mismatching peer became usable or retryable", observation, err)
				}
				for _, kind := range []string{"observation", "evidence"} {
					rows, err := a.Store.List(ctx, kind, "w")
					if err != nil || len(rows) != 0 {
						t.Fatal("invalid capture published evidence", kind, len(rows), err)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if mode == "screen only" {
				if observation.TreeComplete == nil || *observation.TreeComplete || observation.KeyboardVisible != nil {
					t.Fatal("screen-only capture invented certified facts", observation)
				}
			} else if !observation.AfterSettled {
				t.Fatal("valid bookended capture lost settlement", observation)
			}
		})
	}
}
