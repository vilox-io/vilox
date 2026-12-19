package authority

import (
	"context"
	"errors"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

type actTestProvider struct {
	device contracts.Device
	reply  contracts.NativeExecutionReply
	err    error
	calls  int
}

func (p *actTestProvider) Platform() string { return "android" }

func (p *actTestProvider) Discover(context.Context, ...contracts.Device) (providers.Discovery, error) {
	return providers.Discovery{Devices: []contracts.Device{p.device}}, nil
}

func (p *actTestProvider) PlanPreparation(_ context.Context, record contracts.PreparationRecord, _ providers.Preparation) (contracts.PreparationRecord, error) {
	record.CandidateDevice.SessionID = "session-test"
	return record, nil
}

func (p *actTestProvider) ExecutePreparation(context.Context, contracts.PreparationRecord, int) (providers.PreparationResult, error) {
	return providers.PreparationResult{}, nil
}

func (p *actTestProvider) AppContext(context.Context, contracts.Device) (string, error) {
	return "dev.example.app", nil
}

func (p *actTestProvider) Observe(context.Context, contracts.Device, contracts.ObservationProjection, providers.CaptureOptions) (providers.RawObservation, error) {
	return providers.RawObservation{}, nil
}

func (p *actTestProvider) Execute(context.Context, contracts.Device, contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	p.calls++
	return p.reply, p.err
}

func (p *actTestProvider) Reset(context.Context, contracts.Device, providers.ResetRequest) error {
	return nil
}

func (p *actTestProvider) SetDeviceProxy(context.Context, contracts.Device, string) error {
	return nil
}

func (p *actTestProvider) ClearDeviceProxy(context.Context, contracts.Device) error {
	return nil
}

func (p *actTestProvider) InstallDeviceCA(context.Context, contracts.Device, string) (bool, error) {
	return false, nil
}

func prepareActAuthority(t *testing.T, provider *actTestProvider) (*Authority, contracts.Device) {
	t.Helper()
	ctx := context.Background()
	device := contracts.Device{
		DeviceID:            "device_act_test",
		Platform:            "android",
		Kind:                "simulator",
		PlatformIdentityRef: "android:emulator-act-test",
	}
	provider.device = device
	a := New([]providers.Provider{provider})
	if _, err := a.PrepareDevice(ctx, device.DeviceID, providers.Preparation{WorkspaceID: "workspace_act_test"}); err != nil {
		t.Fatalf("prepare act test device: %v", err)
	}
	return a, device
}

func actOutcomeFacts(t *testing.T, err error) map[string]any {
	t.Helper()
	var outcome actOutcomeError
	if !errors.As(err, &outcome) {
		t.Fatalf("error %T does not carry structured act facts: %v", err, err)
	}
	data, ok := outcome.OutcomeData().(map[string]any)
	if !ok {
		t.Fatalf("outcome data = %#v, want map", outcome.OutcomeData())
	}
	return data
}

func TestActDevicePreservesUnsettledCompletedReply(t *testing.T) {
	cases := []struct {
		name       string
		reply      contracts.NativeExecutionReply
		wantEffect string
	}{
		{
			name: "completed partial",
			reply: contracts.NativeExecutionReply{
				RequestID: "act-1", SessionID: "session-test", Status: "completed", Partial: true,
				Act: &contracts.NativeActResult{ActionID: "act-1", SessionID: "session-test", Effect: "unknown"},
			},
			wantEffect: "unknown",
		},
		{
			name: "text mutation unconfirmed",
			reply: contracts.NativeExecutionReply{
				RequestID: "act-1", SessionID: "session-test", Status: "completed", Partial: true, Code: "TEXT_MUTATION_UNCONFIRMED",
				Act: &contracts.NativeActResult{ActionID: "act-1", SessionID: "session-test", Effect: "unknown"},
			},
			wantEffect: "unknown",
		},
		{
			name: "post effect verification failure",
			reply: contracts.NativeExecutionReply{
				RequestID: "act-1", SessionID: "session-test", Status: "failed", Partial: true, Code: "VERIFY_FAILED",
				Act: &contracts.NativeActResult{ActionID: "act-1", SessionID: "session-test", Effect: "applied"},
			},
			wantEffect: "applied",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider := &actTestProvider{reply: tc.reply}
			a, device := prepareActAuthority(t, provider)
			result, err := a.ActDevice(context.Background(), device.DeviceID, ActRequest{Action: "tap", X: floatPointer(10), Y: floatPointer(20)})
			if err == nil {
				t.Fatalf("unsettled completed reply must not become success: %+v", result)
			}
			facts := actOutcomeFacts(t, err)
			if facts["status"] != tc.reply.Status || facts["partial"] != tc.reply.Partial || facts["effect"] != tc.wantEffect {
				t.Fatalf("facts = %#v, want status=%q partial=%v effect=%q", facts, tc.reply.Status, tc.reply.Partial, tc.wantEffect)
			}
			if facts["written"] != true || facts["outcome"] == "applied" {
				t.Fatalf("sent unsettled input must remain uncertain: %#v", facts)
			}
			if facts["code"] != tc.reply.Code {
				t.Fatalf("code = %#v, want %q", facts["code"], tc.reply.Code)
			}
			if provider.calls != 1 {
				t.Fatalf("provider execute calls = %d, want exactly one send", provider.calls)
			}
		})
	}
}

func TestActDeviceReturnsAppliedFactsWithoutError(t *testing.T) {
	provider := &actTestProvider{reply: contracts.NativeExecutionReply{
		RequestID: "act-1", SessionID: "session-test", Status: "completed",
		Act: &contracts.NativeActResult{ActionID: "act-1", SessionID: "session-test", Effect: "applied"},
	}}
	a, device := prepareActAuthority(t, provider)
	result, err := a.ActDevice(context.Background(), device.DeviceID, ActRequest{Action: "tap", X: floatPointer(10), Y: floatPointer(20)})
	if err != nil {
		t.Fatalf("settled applied reply returned error: %v", err)
	}
	if result.Facts["outcome"] != "applied" || result.Facts["status"] != "completed" || result.Facts["partial"] != false || result.Facts["effect"] != "applied" || result.Facts["written"] != true {
		t.Fatalf("unexpected applied facts: %#v", result.Facts)
	}
	if result.Execution.Act == nil || result.Execution.Act.Effect != "applied" {
		t.Fatalf("raw execution act was not preserved: %+v", result.Execution)
	}
}

func TestActDeviceRejectedReplyIsRejectedBeforeEffect(t *testing.T) {
	provider := &actTestProvider{reply: contracts.NativeExecutionReply{
		RequestID: "act-1", SessionID: "session-test", Status: "rejected", Code: "TARGET_NOT_FOUND",
		Act: &contracts.NativeActResult{ActionID: "act-1", SessionID: "session-test", Effect: "not_applied"},
	}}
	a, device := prepareActAuthority(t, provider)
	_, err := a.ActDevice(context.Background(), device.DeviceID, ActRequest{Action: "tap", X: floatPointer(10), Y: floatPointer(20)})
	if err == nil {
		t.Fatal("rejected reply must remain an error")
	}
	facts := actOutcomeFacts(t, err)
	if facts["outcome"] != "rejected_before_effect" || facts["status"] != "rejected" || facts["partial"] != false || facts["effect"] != "not_applied" {
		t.Fatalf("unexpected rejection facts: %#v", facts)
	}
}

func TestActDeviceTransportWrittenBoundary(t *testing.T) {
	cases := []struct {
		name        string
		written     bool
		wantOutcome string
	}{
		{name: "not written", written: false, wantOutcome: "rejected_before_effect"},
		{name: "written", written: true, wantOutcome: "unknown"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider := &actTestProvider{err: &providers.TransportError{Written: tc.written, Cause: errors.New("connection reset")}}
			a, device := prepareActAuthority(t, provider)
			_, err := a.ActDevice(context.Background(), device.DeviceID, ActRequest{Action: "tap", X: floatPointer(10), Y: floatPointer(20)})
			if err == nil {
				t.Fatal("transport error must not become success")
			}
			facts := actOutcomeFacts(t, err)
			if facts["written"] != tc.written || facts["outcome"] != tc.wantOutcome {
				t.Fatalf("transport facts = %#v, want written=%v outcome=%q", facts, tc.written, tc.wantOutcome)
			}
			if provider.calls != 1 {
				t.Fatalf("provider execute calls = %d, want exactly one send", provider.calls)
			}
		})
	}
}

func TestActDeviceProtocolErrorProvesWrittenInput(t *testing.T) {
	provider := &actTestProvider{err: &providers.ProtocolError{Code: "NATIVE_ACT_REPLY_INVALID"}}
	a, device := prepareActAuthority(t, provider)
	_, err := a.ActDevice(context.Background(), device.DeviceID, ActRequest{Action: "tap", X: floatPointer(10), Y: floatPointer(20)})
	if err == nil {
		t.Fatal("protocol error must not become success")
	}
	facts := actOutcomeFacts(t, err)
	if facts["written"] != true || facts["outcome"] != "unknown" {
		t.Fatalf("protocol error facts = %#v, want written=true outcome=unknown", facts)
	}
}

func floatPointer(value float64) *float64 { return &value }
