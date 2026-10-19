// Package fake is an explicit isolated-test provider, never a production fallback.
package fake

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
	id    string
	Delay time.Duration
	mu    sync.Mutex
	db    *store.Store
	state state
}
type state struct {
	Instance string            `json:"instance"`
	Journal  string            `json:"journal"`
	Boot     string            `json:"boot"`
	Epoch    string            `json:"epoch"`
	Seq      uint64            `json:"seq"`
	Page     string            `json:"page"`
	Values   map[string]string `json:"values"`
}

func New(root string) (*Provider, error) { return NewDevice(root, "fake-device") }
func NewDevice(root, id string) (*Provider, error) {
	db, e := store.Open(root)
	if e != nil {
		return nil, e
	}
	p := &Provider{db: db, id: id}
	_, e = db.Get(context.Background(), "state", "device", &p.state)
	if errors.Is(e, store.ErrNotFound) {
		p.state = state{Instance: store.ID("provider"), Journal: store.ID("journal"), Boot: store.ID("boot"), Epoch: "1", Page: "login", Values: map[string]string{}}
		e = p.save()
	}
	if e != nil {
		db.Close()
		return nil, e
	}
	return p, nil
}
func (p *Provider) Close() error { return p.db.Close() }
func (p *Provider) save() error {
	return p.db.Put(context.Background(), "state", "device", "", p.state)
}
func (p *Provider) Platform() string { return "fake" }
func (p *Provider) device() contracts.Device {
	caps := map[string]contracts.Capability{}
	for _, op := range []string{"tap", "type", "swipe", "key", "gesture", "launch", "terminate", "observe", "reset.app-data", "reset.reinstall", "install"} {
		caps[op] = contracts.Capability{Operation: op, Status: "available", Basis: "isolated fake simulation, not hardware evidence", ProtocolVersion: contracts.ProtocolVersion, CertaintyMode: "device_journal"}
	}
	ready := map[string]contracts.Readiness{}
	for _, ch := range []string{"debug", "program", "native", "proxy"} {
		ready[ch] = contracts.Readiness{Status: "ready", Basis: "explicit test provider"}
	}
	return contracts.Device{DeviceID: p.id, PlatformIdentityRef: "test:" + p.id, Platform: "fake", Model: "Isolated test device", OSVersion: "simulation", Epoch: p.state.Epoch, ProviderInstance: p.state.Instance, JournalInstanceID: p.state.Journal, ControllerBinding: "fake-controller", BootIdentity: p.state.Boot, Readiness: ready, Capabilities: caps}
}
func (p *Provider) ProbeControl(ctx context.Context, d contracts.Device) error {
	proof, err := p.Journal(ctx, d)
	if err != nil {
		return err
	}
	return contracts.ValidateJournal(proof, d)
}
func (p *Provider) Discover(context.Context) ([]contracts.Device, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return []contracts.Device{p.device()}, nil
}
func (p *Provider) PlanPreparation(ctx context.Context, r contracts.PreparationRecord, prep providers.Preparation) (contracts.PreparationRecord, error) {
	providers.AddStep(&r, "fake_bind")
	return r, nil
}
func (p *Provider) ExecutePreparation(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return providers.PreparationResult{Device: p.device()}, nil
}
func (p *Provider) ClosePreparationResource(context.Context, contracts.PreparationRecord, contracts.ResourceClosure) (string, error) {
	return "isolated-fake-closed", nil
}
func (p *Provider) Observe(ctx context.Context, d contracts.Device) (providers.RawObservation, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.state.Seq++
	if e := p.save(); e != nil {
		return providers.RawObservation{}, e
	}
	nodes := []contracts.UINode{}
	texts := map[string]string{"login": "登录", "username": p.state.Values["username"], "password": "", "greeting": "你好，林同学", "badge": "普通会员", "save": "保存"}
	for i, id := range []string{"login", "username", "password", "greeting", "badge", "save"} {
		nodes = append(nodes, contracts.UINode{NodeID: id, ID: id, Text: texts[id], Package: "dev.vilox.fixture", Bounds: []int64{20, int64(40 + i*60), 300, int64(90 + i*60)}, Sensitive: id == "password", Enabled: true, Clickable: true, Children: []contracts.UINode{}})
	}
	img := image.NewRGBA(image.Rect(0, 0, 360, 640))
	for y := 0; y < 640; y++ {
		for x := 0; x < 360; x++ {
			img.Set(x, y, color.RGBA{245, 247, 250, 255})
		}
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return providers.RawObservation{Tree: nodes, Screenshot: b.Bytes(), AppContext: "dev.vilox.fixture", Viewport: map[string]any{"physicalSize": []int{360, 640}, "logicalSize": []int{360, 640}, "orientation": "portrait", "transform": []int{1, 0, 0, 1, 0, 0}}, CaptureSeq: strconv.FormatUint(p.state.Seq, 10), ProviderInstance: p.state.Instance, Epoch: d.Epoch}, nil
}
func (p *Provider) Input(ctx context.Context, d contracts.Device, c contracts.NativeCommand) (contracts.Receipt, error) {
	p.mu.Lock()
	var existing contracts.Receipt
	_, e := p.db.Get(context.Background(), "receipt", c.InputID, &existing)
	if e == nil {
		p.mu.Unlock()
		if existing.PayloadHash != c.PayloadHash {
			return contracts.Receipt{}, errors.New("INPUT_ID_CONFLICT")
		}
		return existing, nil
	}
	if !errors.Is(e, store.ErrNotFound) {
		p.mu.Unlock()
		return existing, e
	}
	r := contracts.Receipt{InputID: c.InputID, PayloadHash: c.PayloadHash, Epoch: c.Epoch, ProviderInstance: p.state.Instance, JournalInstanceID: p.state.Journal, Source: "device_journal", At: store.Now()}
	if c.Epoch != p.state.Epoch || c.ControllerBinding != "fake-controller" || c.ProviderInstance != p.state.Instance || c.JournalInstanceID != p.state.Journal {
		r.Outcome = "rejected_before_effect"
		r.TerminalBasis = "admission_rejected"
		p.mu.Unlock()
		return r, nil
	}
	rows, e := p.db.List(ctx, "receipt", "")
	if e != nil {
		p.mu.Unlock()
		return r, e
	}
	if len(rows) >= 10000 {
		r.Outcome = "rejected_before_effect"
		r.TerminalBasis = "journal_capacity"
		p.mu.Unlock()
		return r, nil
	}
	p.state.Seq++
	r.Seq = strconv.FormatUint(p.state.Seq, 10)
	r.Outcome = "in_flight"
	if e = p.db.Batch(ctx, []store.Doc{{Kind: "receipt", ID: c.InputID, Value: r}, {Kind: "state", ID: "device", Value: p.state}}, "native.admitted", c.InputID, nil); e != nil {
		p.mu.Unlock()
		return contracts.Receipt{}, e
	}
	p.mu.Unlock()
	if c.Params["fault"] == "disconnect" {
		return contracts.Receipt{}, errors.New("simulated connection lost after admission")
	}
	delay := p.Delay
	if n, ok := c.Params["delayMs"].(float64); ok {
		delay = time.Duration(n) * time.Millisecond
	}
	done := make(chan contracts.Receipt, 1)
	go func() {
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
				if id, ok := selector["id"].(string); ok {
					p.state.Values[id], _ = c.Params["text"].(string)
				}
			}
		}
		p.state.Seq++
		r.Outcome = "native_settled_ok"
		r.TerminalBasis = "fake synchronous injection returned with zero active contacts"
		r.Seq = strconv.FormatUint(p.state.Seq, 10)
		r.At = store.Now()
		e := p.db.Batch(context.Background(), []store.Doc{{Kind: "receipt", ID: c.InputID, Value: r}, {Kind: "state", ID: "device", Value: p.state}}, "native.finished", c.InputID, nil)
		if e != nil {
			r.Outcome = "unknown"
			r.TerminalBasis = ""
		}
		done <- r
	}()
	select {
	case r := <-done:
		return r, nil
	case <-ctx.Done():
		return contracts.Receipt{}, ctx.Err()
	}
}
func (p *Provider) proof() (contracts.JournalProof, error) {
	rows, e := p.db.List(context.Background(), "receipt", "")
	if e != nil {
		return contracts.JournalProof{}, e
	}
	entries := []contracts.Receipt{}
	for _, b := range rows {
		var r contracts.Receipt
		if e = json.Unmarshal(b, &r); e != nil {
			return contracts.JournalProof{}, e
		}
		entries = append(entries, r)
	}
	proof := contracts.JournalProof{JournalInstanceID: p.state.Journal, ProviderInstance: p.state.Instance, FenceEpoch: p.state.Epoch, FenceSeq: strconv.FormatUint(p.state.Seq, 10), Complete: true, AtomicFence: true, UniquePath: true, Entries: entries}
	proof.Checksum = contracts.JournalChecksum(proof)
	return proof, nil
}
func (p *Provider) Fence(ctx context.Context, d contracts.Device, epoch string) (contracts.JournalProof, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	a, e := strconv.ParseUint(epoch, 10, 64)
	if e != nil {
		return contracts.JournalProof{}, e
	}
	old, _ := strconv.ParseUint(p.state.Epoch, 10, 64)
	if a < old {
		return contracts.JournalProof{}, errors.New("epoch rollback")
	}
	p.state.Epoch = epoch
	p.state.Seq++
	if e = p.save(); e != nil {
		return contracts.JournalProof{}, e
	}
	return p.proof()
}
func (p *Provider) Journal(context.Context, contracts.Device) (contracts.JournalProof, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.proof()
}
func (p *Provider) Reset(ctx context.Context, d contracts.Device, request providers.ResetRequest) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.state.Values = map[string]string{}
	p.state.Page = "login"
	if e := p.save(); e != nil {
		return "", e
	}
	return "fake_reset:" + store.ID("receipt"), nil
}
func (p *Provider) Boot(context.Context, contracts.Device) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state.Boot, nil
}
