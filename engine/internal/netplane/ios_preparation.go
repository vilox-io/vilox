package netplane

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dev.vilox/engine/internal/proxyroute/iospreparation"
)

var ErrIOSWriterUnavailable = errors.New("IOS_MAC_PROXY_WRITER_NOT_DEPLOYED")

// IOSPreparationConfig is startup configuration, never an RPC argument. The
// writer gate checks deployment and the exact human transaction approval. The
// pinned component obtains macOS authorization inside that transaction.
type IOSPreparationConfig struct {
	EngineInstance       string
	ComponentPath        string
	ComponentSHA256      string
	SharedLeaseDirectory string
	AuthorizeWriter      func(context.Context, iospreparation.Plan) error
	Physical             iospreparation.PhysicalPlatform
}

type IOSPreparationPlanOptions struct {
	AppID      string
	ServiceIDs []string
}

type IOSPreparationService struct {
	n       *Netplane
	manager *iospreparation.Manager
	config  IOSPreparationConfig
	qr      func(context.Context, string) ([]byte, error)
}

type iosPreparationDocument struct {
	Record  iospreparation.Record `json:"record"`
	Claimed bool                  `json:"claimed"`
}

// ConfigureIOSPreparation installs an explicit component. It performs no proxy,
// keychain, device or trust mutation and never compiles/downloads a component.
func (n *Netplane) ConfigureIOSPreparation(c IOSPreparationConfig) error {
	if c.ComponentPath == "" && c.ComponentSHA256 == "" && c.Physical != nil {
		return n.installIOSPreparation(c, nil)
	}
	if !filepath.IsAbs(c.ComponentPath) || len(c.ComponentSHA256) != 64 {
		return errors.New("IOS_PREPARATION_COMPONENT_REQUIRED")
	}
	verify := func() error {
		info, e := os.Stat(c.ComponentPath)
		if e != nil {
			return e
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			return errors.New("IOS_PREPARATION_COMPONENT_NOT_EXECUTABLE")
		}
		b, e := os.ReadFile(c.ComponentPath)
		if e != nil {
			return e
		}
		sum := sha256.Sum256(b)
		if hex.EncodeToString(sum[:]) != c.ComponentSHA256 {
			return errors.New("IOS_PREPARATION_COMPONENT_CHANGED")
		}
		return nil
	}
	if e := verify(); e != nil {
		return e
	}
	return n.installIOSPreparation(c, &iosPreparationPlatform{base: iospreparation.NewCommand(c.ComponentPath, c.SharedLeaseDirectory), verify: verify, authorize: c.AuthorizeWriter})
}

func (n *Netplane) installIOSPreparation(c IOSPreparationConfig, p iospreparation.Platform) error {
	if c.EngineInstance == "" || !filepath.IsAbs(c.SharedLeaseDirectory) {
		return iospreparation.ErrInvalid
	}
	if rel, e := filepath.Rel(n.DB.Root, c.SharedLeaseDirectory); e != nil || rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("IOS_HOST_PROXY_LEASE_MUST_BE_SHARED_ACROSS_ENGINE_ROOTS")
	}
	s := &IOSPreparationService{n: n, config: c}
	if p != nil {
		s.qr = p.QRCode
		m, e := iospreparation.New(c.SharedLeaseDirectory, p, iospreparation.Hooks{ValidateLive: s.validateLive, ValidateCleanup: s.validateCleanup, Claim: s.claim, Publish: s.publish, BeforeRestore: s.authorizeWriter})
		if e != nil {
			return e
		}
		s.manager = m
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.IOSPreparation != nil {
		return errors.New("IOS_PREPARATION_ALREADY_CONFIGURED")
	}
	n.IOSPreparation = s
	return nil
}

func (s *IOSPreparationService) authorizeWriter(ctx context.Context, p iospreparation.Plan) error {
	if s.config.AuthorizeWriter == nil {
		return ErrIOSWriterUnavailable
	}
	return s.config.AuthorizeWriter(ctx, p)
}

type iosWriterPlanKey struct{}
type iosPreparationPlatform struct {
	base      iospreparation.Platform
	verify    func() error
	authorize func(context.Context, iospreparation.Plan) error
}

func (p *iosPreparationPlatform) Read(ctx context.Context) (iospreparation.Snapshot, error) {
	if e := p.verify(); e != nil {
		return iospreparation.Snapshot{}, e
	}
	return p.base.Read(ctx)
}
func (p *iosPreparationPlatform) SystemAuthorizationRequired() bool {
	return p.base.SystemAuthorizationRequired()
}
func (p *iosPreparationPlatform) HasSessionAuthorization(plan iospreparation.Plan) bool {
	base, ok := p.base.(iospreparation.SessionPlatform)
	return ok && base.HasSessionAuthorization(plan)
}
func (p *iosPreparationPlatform) SetSessionEndpoint(ctx context.Context, plan iospreparation.Plan, change iospreparation.Swap, target string) (iospreparation.SwapReceipt, error) {
	if e := p.verify(); e != nil {
		return iospreparation.SwapReceipt{}, e
	}
	base, ok := p.base.(iospreparation.SessionPlatform)
	if !ok {
		return iospreparation.SwapReceipt{}, errors.New("IOS_PROXY_TRANSACTION_COMPONENT_REQUIRED")
	}
	return base.SetSessionEndpoint(ctx, plan, change, target)
}
func (p *iosPreparationPlatform) QRCode(ctx context.Context, url string) ([]byte, error) {
	if e := p.verify(); e != nil {
		return nil, e
	}
	return p.base.QRCode(ctx, url)
}
func (p *iosPreparationPlatform) Swap(ctx context.Context, change iospreparation.Swap) (iospreparation.SwapReceipt, error) {
	plan, ok := ctx.Value(iosWriterPlanKey{}).(iospreparation.Plan)
	if !ok || p.authorize == nil {
		return iospreparation.SwapReceipt{Outcome: "rejected", Code: ErrIOSWriterUnavailable.Error()}, nil
	}
	if e := p.verify(); e != nil {
		return iospreparation.SwapReceipt{Outcome: "rejected", Code: e.Error()}, nil
	}
	if e := p.authorize(ctx, plan); e != nil {
		return iospreparation.SwapReceipt{Outcome: "rejected", Code: e.Error()}, nil
	}
	return p.base.Swap(ctx, change)
}

// Snapshot exposes only current host configuration, independent of a device or
// NetworkSession. The configured platform verifies the component pin per read.
func (s *IOSPreparationService) Snapshot(ctx context.Context) (iospreparation.Snapshot, error) {
	if s.manager == nil {
		return iospreparation.Snapshot{}, ErrIOSWriterUnavailable
	}
	return s.manager.Snapshot(ctx)
}

func (s *IOSPreparationService) Plan(ctx context.Context, workspace, sessionID string, o IOSPreparationPlanOptions) (iospreparation.Record, error) {
	s.n.mu.Lock()
	b, der, _, e := s.liveBindingLocked(ctx, workspace, sessionID, o.AppID, nil)
	s.n.mu.Unlock()
	if e != nil {
		return iospreparation.Record{}, e
	}
	if b.RuntimeKind == "physical" {
		return s.planPhysical(ctx, b, der, o.ServiceIDs)
	}
	if s.manager == nil {
		return iospreparation.Record{}, ErrIOSWriterUnavailable
	}
	r, e := s.manager.Plan(ctx, iospreparation.Request{Binding: b, ServiceIDs: o.ServiceIDs, CADER: der})
	if e != nil {
		return r, e
	}
	s.n.mu.Lock()
	defer s.n.mu.Unlock()
	_, _, docs, e := s.liveBindingLocked(ctx, workspace, sessionID, o.AppID, &b)
	if e != nil {
		return r, e
	}
	docs = append(docs, preparationCreateDocument(r))
	e = s.n.DB.Batch(ctx, docs, "network.ios_preparation_planned", r.Plan.ID, nil)
	return r, e
}

func (s *IOSPreparationService) Get(ctx context.Context, workspace, id string) (iospreparation.Record, error) {
	d, _, e := s.document(ctx, workspace, id)
	if e != nil {
		return iospreparation.Record{}, e
	}
	if d.Record.Plan.Scope == iospreparation.PhysicalSettingsScope {
		return d.Record, nil
	}
	if s.manager == nil {
		return d.Record, ErrIOSWriterUnavailable
	}
	r, e := s.manager.Get(ctx, id)
	if e != nil {
		return d.Record, e
	}
	if r.Plan.Hash != d.Record.Plan.Hash || r.Plan.Binding != d.Record.Plan.Binding {
		return r, errors.New("IOS_PREPARATION_JOURNAL_OWNER_CHANGED")
	}
	return r, nil
}

func (s *IOSPreparationService) Apply(ctx context.Context, workspace, id string, a iospreparation.Authorization) (iospreparation.Record, error) {
	r, e := s.Get(ctx, workspace, id)
	if e != nil {
		return r, e
	}
	if r.Plan.Scope == iospreparation.PhysicalSettingsScope {
		return s.applyPhysical(ctx, r, a)
	}
	if r.State == "planned" {
		if e = s.n.DB.DispatchError(); e != nil {
			return r, e
		}
	}
	if r.State == "planned" && r.Plan.Scope == "shared-mac-host" {
		ctx, e = iospreparation.WithHumanSystemAuthorization(ctx, r.Plan, a, iospreparation.SystemApply)
		if e != nil {
			return r, e
		}
		if s.config.AuthorizeWriter == nil {
			return r, ErrIOSWriterUnavailable
		}
		if e = s.config.AuthorizeWriter(ctx, r.Plan); e != nil {
			return r, e
		}
		if e = s.prepareHostProxy(ctx, r.Plan); e != nil {
			return r, e
		}
	}
	return s.manager.Apply(context.WithValue(ctx, iosWriterPlanKey{}, r.Plan), id, a)
}
func (s *IOSPreparationService) Verify(ctx context.Context, workspace, id string) (iospreparation.Record, error) {
	r, e := s.Get(ctx, workspace, id)
	if e != nil {
		return iospreparation.Record{}, e
	}
	if r.Plan.Scope == iospreparation.PhysicalSettingsScope {
		return s.verifyPhysical(ctx, r)
	}
	r, e = s.manager.Verify(ctx, id)
	if e == nil {
		s.releaseHostProxy(r)
	}
	return r, e
}
func (s *IOSPreparationService) Close(ctx context.Context, workspace, id string) (iospreparation.Record, error) {
	r, e := s.Get(ctx, workspace, id)
	if e != nil {
		return r, e
	}
	if r.Plan.Scope == iospreparation.PhysicalSettingsScope {
		return s.closePhysical(ctx, r)
	}
	r, e = s.manager.Close(context.WithValue(ctx, iosWriterPlanKey{}, r.Plan), id)
	if e == nil {
		s.releaseHostProxy(r)
	}
	return r, e
}

// CloseInteractive is selected only by an authenticated human close request.
// The selected plan is immutable; its original services and deltas are the
// restoration being approved. Automatic session cleanup uses Close instead.
func (s *IOSPreparationService) CloseInteractive(ctx context.Context, workspace, id string) (iospreparation.Record, error) {
	r, e := s.Get(ctx, workspace, id)
	if e != nil {
		return r, e
	}
	if r.Plan.Scope == iospreparation.PhysicalSettingsScope {
		return s.closePhysical(ctx, r)
	}
	if r.Plan.Scope == "shared-mac-host" {
		services := make([]string, len(r.Plan.Changes))
		for i, change := range r.Plan.Changes {
			services[i] = change.ServiceID
		}
		approval := iospreparation.Authorization{PlanHash: r.Plan.Hash, BindingHash: r.Plan.BindingHash, SharedHostApproved: true, ServiceIDs: services}
		ctx, e = iospreparation.WithHumanSystemAuthorization(ctx, r.Plan, approval, iospreparation.SystemRestore)
		if e != nil {
			return r, e
		}
	}
	r, e = s.manager.Close(context.WithValue(ctx, iosWriterPlanKey{}, r.Plan), id)
	if e == nil {
		s.releaseHostProxy(r)
	}
	return r, e
}
func (s *IOSPreparationService) Materials(ctx context.Context, workspace, id string) (iospreparation.Materials, error) {
	r, e := s.Get(ctx, workspace, id)
	if e != nil {
		return iospreparation.Materials{}, e
	}
	ca, e := ReadHostCA(s.n.DB)
	if e != nil {
		return iospreparation.Materials{}, e
	}
	if !bytes.Equal(r.Plan.CADER, ca.Cert.Raw) {
		return iospreparation.Materials{}, errors.New("IOS_PREPARATION_CA_CHANGED")
	}
	if r.Plan.Scope == iospreparation.PhysicalSettingsScope {
		return iospreparation.MaterialsForRecord(r)
	}
	return s.manager.Materials(ctx, id)
}

func preparationResourceID(id string) string { return id + ":ios_proxy_configuration" }
func preparationError(code string, cause error) error {
	return errors.Join(fmt.Errorf("%s", code), cause)
}
