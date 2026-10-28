// Package testdevice supplies isolated UI fixtures to Go tests only.
package testdevice

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"strconv"
	"sync"
	"time"
)

type Provider struct {
	id                      string
	mu                      sync.Mutex
	state                   state
	session, status, active string
	sequence                uint64
	commands                []contracts.NativeCommand
	inputFaults             map[string]string
	inputDelays             map[string]time.Duration
	defaultDelay            time.Duration
	taskDone                chan struct{}
}
type state struct {
	Seq    uint64
	Page   string
	Values map[string]string
}

func New(root string) (*Provider, error) { return NewDevice(root, "fake-device") }
func NewDevice(_ string, id string) (*Provider, error) {
	return &Provider{id: id, session: store.ID("session"), status: "idle", state: state{Page: "login", Values: map[string]string{}}, inputFaults: map[string]string{}, inputDelays: map[string]time.Duration{}}, nil
}
func (p *Provider) Close() error {
	p.mu.Lock()
	done := p.taskDone
	p.mu.Unlock()
	if done != nil {
		<-done
	}
	return nil
}
func (p *Provider) Platform() string { return "android" }
func (p *Provider) SetInputFault(id, fault string) error {
	if id == "" || fault != "" && fault != "disconnect" {
		return errors.New("invalid test input fault")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.inputFaults[id] = fault
	return nil
}
func (p *Provider) SetInputDelay(id string, delay time.Duration) error {
	if id == "" || delay < 0 || delay > time.Minute {
		return errors.New("invalid test delay")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.inputDelays[id] = delay
	return nil
}
func (p *Provider) SetDefaultInputDelay(delay time.Duration) error {
	if delay < 0 || delay > time.Minute {
		return errors.New("invalid test delay")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.defaultDelay = delay
	return nil
}
func (p *Provider) Commands() []contracts.NativeCommand {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]contracts.NativeCommand{}, p.commands...)
}
func (p *Provider) device() contracts.Device {
	caps := map[string]contracts.Capability{}
	for _, op := range []string{"tap", "type", "swipe", "key", "gesture", "launch", "terminate", "observe", "reset.app-data", "reset.reinstall", "install"} {
		caps[op] = contracts.Capability{Operation: op, Status: "available", Basis: "isolated SDK fixture, not device acceptance", ProtocolVersion: contracts.NativeProtocolVersion, CertaintyMode: "native_rpc"}
		if op == "install" || op == "reset.app-data" || op == "reset.reinstall" {
			capability := caps[op]
			capability.CertaintyMode = "verified_tool_receipt"
			capability.ProtocolVersion = contracts.ProtocolVersion
			caps[op] = capability
		}
	}
	ready := map[string]contracts.Readiness{}
	for _, channel := range []string{"debug", "program", "native", "proxy"} {
		ready[channel] = contracts.Readiness{Status: "ready", Basis: "isolated SDK fixture"}
	}
	return contracts.Device{DeviceID: p.id, PlatformIdentityRef: "test:" + p.id, Platform: "android", Kind: "unknown", Model: "Isolated UI fixture", OSVersion: "simulation", Epoch: "1", SessionID: p.session, Readiness: ready, Capabilities: caps}
}
func (p *Provider) ProbeControl(ctx context.Context, d contracts.Device) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if d.SessionID != p.session {
		return providers.ErrNativeControlIdentityChanged
	}
	return nil
}
func (p *Provider) Reattach(ctx context.Context, d contracts.Device, _ contracts.PreparationRecord) (contracts.Device, error) {
	return d, p.ProbeControl(ctx, d)
}
func (p *Provider) ValidateInstallArtifact(context.Context, contracts.Device, string, string) error {
	return nil
}
func (p *Provider) Discover(context.Context) (providers.Discovery, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return providers.Discovery{Devices: []contracts.Device{p.device()}, CompletedKinds: []string{"physical", "simulator", "unknown"}}, nil
}
func (p *Provider) PreparationArtifactsMatch(ctx context.Context, r contracts.PreparationRecord, requested providers.Preparation) (bool, error) {
	return (&providers.PlatformProvider{}).PreparationArtifactsMatch(ctx, r, requested)
}
func (p *Provider) PlanPreparation(_ context.Context, r contracts.PreparationRecord, _ providers.Preparation) (contracts.PreparationRecord, error) {
	providers.AddStep(&r, "test_bind")
	return r, nil
}
func (p *Provider) ExecutePreparation(_ context.Context, r contracts.PreparationRecord, _ int) (providers.PreparationResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.status == "stopped" || p.status == "restart_required" {
		p.session, p.status, p.active, p.sequence = store.ID("session"), "idle", "", 0
	}
	d := p.device()
	d.PreparationID = r.PreparationID
	return providers.PreparationResult{Device: d}, nil
}
func (p *Provider) ClosePreparationResource(context.Context, contracts.PreparationRecord, contracts.ResourceClosure) (string, error) {
	p.mu.Lock()
	p.status = "stopped"
	p.mu.Unlock()
	return "isolated-executor-closed", nil
}
func (p *Provider) observationFacts(ctx context.Context, d contracts.Device) (providers.RawObservation, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.state.Seq++
	texts := map[string]string{"login": "登录", "username": p.state.Values["username"], "password": "", "greeting": "你好，林同学", "badge": "普通会员", "save": "保存"}
	readNodes := func() []contracts.UINode {
		nodes := []contracts.UINode{}
		for i, id := range []string{"login", "username", "password", "greeting", "badge", "save"} {
			editable := id == "username" || id == "password"
			nodes = append(nodes, contracts.UINode{Editable: &editable, NodeID: id, ID: id, Text: texts[id], Package: "dev.vilox.fixture", Bounds: []int64{20, int64(40 + i*60), 300, int64(90 + i*60)}, Enabled: true, Clickable: true, Visible: func() *bool { v := true; return &v }(), Children: []contracts.UINode{}})
		}
		return nodes
	}
	// Independent materializations of the isolated fixture state, never device
	// acceptance or a production fallback for missing native bookends.
	nodes := readNodes()
	capture, err := json.Marshal(map[string]any{"method": "android-ax-bookends-v1", "source": map[string]any{"sessionId": d.SessionID}, "peerTree": readNodes()})
	if err != nil {
		return providers.RawObservation{}, err
	}
	complete := true
	return providers.RawObservation{Capture: capture, TreeStructure: "hierarchical", TreeComplete: &complete, Tree: nodes, AppContext: "dev.vilox.fixture", Viewport: map[string]any{"physicalSize": []int{360, 640}, "logicalSize": []int{360, 640}, "orientation": "portrait", "transform": []int{1, 0, 0, 1, 0, 0}}, CaptureSeq: strconv.FormatUint(p.state.Seq, 10), SessionID: p.session, Projection: "combined"}, nil
}
func (p *Provider) Observe(ctx context.Context, d contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	facts, err := p.observationFacts(ctx, d)
	if err != nil {
		return facts, err
	}
	facts.Projection = projection
	if projection != contracts.ObserveCombined {
		method := "tree-only-v1"
		if projection == contracts.ObservePixels {
			method = "pixels-only-v1"
			facts.Tree, facts.TreeComplete, facts.KeyboardVisible, facts.TreeStructure = nil, nil, nil, ""
		}
		facts.Capture, err = json.Marshal(map[string]any{"method": method, "source": map[string]any{"sessionId": d.SessionID}})
		if err != nil {
			return facts, err
		}
	}
	if !contracts.ObservationHasPixels(projection) {
		return facts, nil
	}
	img := image.NewRGBA(image.Rect(0, 0, 360, 640))
	for y := 0; y < 640; y++ {
		for x := 0; x < 360; x++ {
			img.Set(x, y, color.RGBA{245, 247, 250, 255})
		}
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	facts.Screenshot = b.Bytes()
	return facts, nil
}
func (p *Provider) AppContext(ctx context.Context, d contracts.Device) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if d.SessionID != p.session {
		return "", errors.New("NATIVE_SESSION_CHANGED")
	}
	return "dev.vilox.fixture", nil
}

func (p *Provider) ObserveCandidate(ctx context.Context, d contracts.Device, options providers.CaptureOptions) (contracts.NativeCandidate, error) {
	facts, err := p.observationFacts(ctx, d)
	return contracts.NativeCandidate{CaptureSeq: facts.CaptureSeq, SessionID: facts.SessionID, AppContext: facts.AppContext, Viewport: facts.Viewport, Tree: facts.Tree, TreeStructure: facts.TreeStructure, TreeComplete: true}, err
}

func (p *Provider) Execute(ctx context.Context, d contracts.Device, c contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	reply := contracts.NativeExecutionReply{RequestID: c.RequestID, SessionID: c.SessionID, Status: "rejected"}
	p.mu.Lock()
	sequence, err := strconv.ParseUint(c.Sequence, 10, 64)
	if err != nil || sequence <= p.sequence || c.SessionID != p.session || d.SessionID != p.session {
		p.mu.Unlock()
		reply.Code = "NATIVE_REQUEST_STALE"
		return reply, nil
	}
	p.sequence = sequence
	if p.status != "idle" {
		p.mu.Unlock()
		reply.Code = "NATIVE_SESSION_BUSY"
		return reply, nil
	}
	p.active, p.status = c.RequestID, "running"
	p.commands = append(p.commands, c)
	if p.inputFaults[c.RequestID] == "disconnect" {
		p.status = "restart_required"
		p.mu.Unlock()
		return contracts.NativeExecutionReply{}, &providers.TransportError{Written: true, Cause: errors.New("isolated response lost")}
	}
	delay := p.defaultDelay
	if value, ok := p.inputDelays[c.RequestID]; ok {
		delay = value
	}
	done := make(chan contracts.NativeExecutionReply, 1)
	finished := make(chan struct{})
	p.taskDone = finished
	p.mu.Unlock()
	go func() {
		defer close(finished)
		if delay > 0 {
			time.Sleep(delay)
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		if c.Operation == "reset" {
			p.state.Values = map[string]string{}
			p.state.Page = "login"
		}
		if c.Operation == "type" {
			if selector, ok := c.Params["selector"].(map[string]any); ok {
				if id, ok := selector["nodeId"].(string); ok {
					p.state.Values[id], _ = c.Params["text"].(string)
				}
			}
		}
		reply.Status = "completed"
		if p.status == "stopping" {
			reply.Status = "interrupted"
			reply.Code = "NATIVE_SESSION_STOPPED"
			p.status = "stopped"
		} else {
			p.status = "idle"
		}
		p.active = ""
		done <- reply
	}()
	select {
	case reply := <-done:
		return reply, nil
	case <-ctx.Done():
		return contracts.NativeExecutionReply{}, &providers.TransportError{Written: true, Cause: ctx.Err()}
	}
}

func (p *Provider) ExecuteTool(ctx context.Context, d contracts.Device, command contracts.NativeCommand) (contracts.Receipt, error) {
	if command.Operation != "install" && command.Operation != "reset" {
		return contracts.Receipt{}, errors.New("ISOLATED_TOOL_UNSUPPORTED")
	}
	if err := ctx.Err(); err != nil {
		return contracts.Receipt{}, &providers.TransportError{Cause: err}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.commands = append(p.commands, command)
	if p.inputFaults[command.RequestID] == "disconnect" {
		return contracts.Receipt{}, &providers.TransportError{Written: true, Cause: errors.New("isolated platform tool completion unavailable")}
	}
	if command.Operation == "reset" {
		p.state.Values = map[string]string{}
		p.state.Page = "login"
	}
	return contracts.Receipt{InputID: command.RequestID, Epoch: d.Epoch, SessionID: d.SessionID,
		Outcome: "native_settled_ok", Source: "verified_tool_receipt", TerminalBasis: "isolated-platform-tool-completed", At: store.Now()}, nil
}
func (p *Provider) SessionStatus(_ context.Context, d contracts.Device) (contracts.NativeExecutionStatus, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if d.SessionID != p.session {
		return contracts.NativeExecutionStatus{}, providers.ErrNativeControlIdentityChanged
	}
	return contracts.NativeExecutionStatus{SessionID: p.session, State: p.status, ActiveRequestID: p.active}, nil
}
func (p *Provider) StopSession(_ context.Context, d contracts.Device) (contracts.NativeSessionStopResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if d.SessionID != p.session {
		return contracts.NativeSessionStopResult{}, providers.ErrNativeControlIdentityChanged
	}
	switch p.status {
	case "idle":
		p.status = "stopped"
	case "running":
		p.status = "stopping"
	}
	return contracts.NativeSessionStopResult{SessionID: p.session, State: p.status}, nil
}
func (p *Provider) OpenSession(_ context.Context, d contracts.Device) (contracts.NativeHello, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if d.SessionID != p.session || p.status != "stopped" {
		return contracts.NativeHello{}, errors.New("SESSION_NOT_STOPPED")
	}
	p.session, p.status, p.sequence = store.ID("session"), "idle", 0
	return contracts.NativeHello{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: p.id, Platform: "android", Session: contracts.NativeExecutionStatus{SessionID: p.session, State: p.status}, Capabilities: p.device().Capabilities}, nil
}
func (p *Provider) Reset(context.Context, contracts.Device, providers.ResetRequest) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.state.Values = map[string]string{}
	p.state.Page = "login"
	return "isolated-reset", nil
}
func (p *Provider) Boot(context.Context, contracts.Device) (string, error) {
	return "isolated-boot", nil
}
