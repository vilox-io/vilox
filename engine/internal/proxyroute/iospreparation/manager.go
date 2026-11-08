package iospreparation

import (
	"context"
	"errors"
	"fmt"
)

type Manager struct {
	root     string
	platform Platform
	hooks    Hooks
}

// sharedLeaseDirectory must be the SAME per-user host-wide location across all
// Engine installations/state roots. A private Engine DB is insufficient.
// Public integration/authorization is intentionally not registered here.
func New(sharedLeaseDirectory string, p Platform, h Hooks) (*Manager, error) {
	if p == nil || h.ValidateLive == nil || h.ValidateCleanup == nil || h.Claim == nil || h.Publish == nil {
		return nil, ErrInvalid
	}
	if err := prepareRoot(sharedLeaseDirectory); err != nil {
		return nil, err
	}
	return &Manager{sharedLeaseDirectory, p, h}, nil
}

// Snapshot reads current Mac host facts without creating a plan or entering a
// journal transaction. These routes do not describe an iPhone's Wi-Fi settings.
func (m *Manager) Snapshot(ctx context.Context) (Snapshot, error) {
	s, err := m.platform.Read(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if s.HostID == "" || !primaryRoutesValid(s) {
		return Snapshot{}, ErrInvalid
	}
	return s, nil
}

func (m *Manager) locked(ctx context.Context, fn func(string, *journal, Snapshot) error) error {
	s, err := m.platform.Read(ctx)
	if err != nil {
		return err
	}
	if s.HostID == "" {
		return ErrInvalid
	}
	path := journalPath(m.root, s.HostID)
	unlock, err := lockFile(path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	j, err := readJournal(path)
	if err != nil {
		return err
	}
	return fn(path, &j, s)
}

func (m *Manager) Plan(ctx context.Context, req Request) (out Record, err error) {
	if err = m.hooks.ValidateLive(ctx, req.Binding); err != nil {
		return out, err
	}
	err = m.locked(ctx, func(path string, j *journal, s Snapshot) error {
		p, e := newPlan(req, s)
		if e != nil {
			return e
		}
		out = Record{Plan: p, State: "planned", UpdatedAt: now()}
		j.Records[p.ID] = out
		return saveJournal(path, *j)
	})
	return
}

func (m *Manager) Get(ctx context.Context, id string) (out Record, err error) {
	err = m.locked(ctx, func(_ string, j *journal, _ Snapshot) error {
		var ok bool
		out, ok = j.Records[id]
		if !ok {
			return ErrInvalid
		}
		return nil
	})
	return
}

func (m *Manager) persist(ctx context.Context, path string, j *journal, r *Record) error {
	r.UpdatedAt = now()
	j.Records[r.Plan.ID] = *r
	if err := saveJournal(path, *j); err != nil {
		return err
	}
	if err := m.hooks.Publish(ctx, *r); err != nil {
		return err
	}
	if (r.State == "closed" || r.State == "rejected") && j.Active[resourceKey(r.Plan)] == r.Plan.ID {
		delete(j.Active, resourceKey(r.Plan))
		return saveJournal(path, *j)
	}
	return nil
}

func (m *Manager) Apply(ctx context.Context, id string, a Authorization) (out Record, err error) {
	err = m.locked(ctx, func(path string, j *journal, s Snapshot) error {
		var ok bool
		out, ok = j.Records[id]
		if !ok {
			return ErrInvalid
		}
		if !authorized(out.Plan, a) {
			return ErrAuthorization
		}
		// A repeated apply is a query even after an uncertain dispatch or crash.
		if out.State != "planned" {
			return nil
		}
		swapContext := withWriterTransaction(ctx, out.Plan, SystemApply)
		if out.Plan.Scope == "shared-mac-host" && requiresSystemAuthorization(m.platform) {
			if e := SystemWriterPreflight(swapContext, out.Plan); e != nil {
				return e
			}
		}
		if e := m.hooks.ValidateLive(ctx, out.Plan.Binding); e != nil {
			return e
		}
		if out.Plan.Scope == "shared-mac-host" && !liveSessionEqual(s, out.Plan.Original, out.Plan.Changes) || s.HostID != out.Plan.Original.HostID || s.UID != out.Plan.Original.UID {
			return ErrConflict
		}
		key := resourceKey(out.Plan)
		if owner := j.Active[key]; owner != "" && owner != id {
			return ErrLease
		}
		if e := m.hooks.Claim(ctx, out); e != nil {
			return e
		}
		j.Active[key] = id
		out.State = "applying"
		out.Operation = "apply"
		if out.Plan.Scope == "physical-manual" {
			out.State = "manual_pending"
			return m.persist(ctx, path, j, &out)
		}
		if e := m.persist(ctx, path, j, &out); e != nil {
			return e
		}
		receipt, e := m.platform.Swap(swapContext, Swap{Expected: s, Changes: out.Plan.Changes})
		if e != nil || receipt.Outcome != "applied" {
			out.State = "unresolved"
			out.ErrorCode = "IOS_PROXY_APPLY_UNCONFIRMED"
			if e == nil && receipt.Outcome == "rejected" {
				out.State = "rejected"
				out.ErrorCode = receipt.Code
			}
			if out.State == "rejected" {
				return errors.Join(errors.New(out.ErrorCode), m.persist(ctx, path, j, &out))
			}
			return errors.Join(e, ErrUnknown, m.persist(ctx, path, j, &out))
		}
		return m.verifyLocked(ctx, path, j, &out)
	})
	return
}

func (m *Manager) Verify(ctx context.Context, id string) (out Record, err error) {
	err = m.locked(ctx, func(path string, j *journal, _ Snapshot) error {
		var ok bool
		out, ok = j.Records[id]
		if !ok {
			return ErrInvalid
		}
		if out.State == "closed" || out.State == "planned" || out.State == "rejected" {
			return nil
		}
		if out.Operation == "restore" {
			if e := m.hooks.ValidateCleanup(ctx, out); e != nil {
				return e
			}
		} else if e := m.hooks.ValidateLive(ctx, out.Plan.Binding); e != nil {
			return e
		}
		return m.verifyLocked(ctx, path, j, &out)
	})
	return
}

func (m *Manager) verifyLocked(ctx context.Context, path string, j *journal, r *Record) error {
	if r.Plan.Scope == "physical-manual" {
		return ErrManual
	}
	s, e := m.platform.Read(ctx)
	if e != nil {
		if r.State == "restore_rejected" {
			// A failed observation cannot turn a known before-effect rejection
			// into an uncertain dispatch or replace its original receipt.
			return errors.Join(e, errors.New(r.ErrorCode))
		}
		r.State = "unresolved"
		r.ProxyVerified = false
		r.ErrorCode = "IOS_PROXY_READBACK_UNAVAILABLE"
		return errors.Join(e, ErrUnknown, m.persist(ctx, path, j, r))
	}
	r.Readback = &s
	r.ProxyVerified = false
	if r.Operation == "restore" {
		if ownedRestorationVerified(s, r.Plan) {
			r.State = "closed"
			r.RestoreVerified = true
			r.ErrorCode = ""
			return m.persist(ctx, path, j, r)
		}
		if r.State == "restore_rejected" {
			return errors.Join(errors.New(r.ErrorCode), m.persist(ctx, path, j, r))
		}
	} else if r.Detached && ownedRestorationVerified(s, r.Plan) {
		r.State = "proxy_detached"
		r.ErrorCode = ""
		return m.persist(ctx, path, j, r)
	} else if current, planErr := endpointPlan(*r); planErr == nil && !r.Detached && liveSessionEqual(s, desiredSnapshot(current), current.Changes) && appliedEqual(s, current.Changes, false) && effectiveMatches(s, current) {
		r.State = "proxy_configured"
		r.ProxyVerified = true
		r.ErrorCode = ""
		return m.persist(ctx, path, j, r)
	}
	r.State = "unresolved"
	r.ErrorCode = "IOS_PROXY_READBACK_CONFLICT"
	return errors.Join(ErrConflict, m.persist(ctx, path, j, r))
}

func (m *Manager) Close(ctx context.Context, id string) (out Record, err error) {
	err = m.locked(ctx, func(path string, j *journal, s Snapshot) error {
		var ok bool
		out, ok = j.Records[id]
		if !ok {
			return ErrInvalid
		}
		if e := m.hooks.ValidateCleanup(ctx, out); e != nil {
			return e
		}
		if out.State == "closed" {
			return m.persist(ctx, path, j, &out)
		}
		if out.State == "planned" || out.State == "rejected" {
			out.State = "closed"
			out.ErrorCode = ""
			return m.persist(ctx, path, j, &out)
		}
		if j.Active[resourceKey(out.Plan)] != id {
			return fmt.Errorf("%w: owner", ErrLease)
		}
		if out.Plan.Scope == "physical-manual" {
			out.State = "restore_pending"
			out.ErrorCode = "IOS_MANUAL_RESTORE_READBACK_UNAVAILABLE"
			return errors.Join(ErrManual, m.persist(ctx, path, j, &out))
		}
		// Unknown restoration is never dispatched twice. Read-only reconciliation
		// can finish it only from the exact original configuration + applied state.
		if out.Operation == "restore" {
			return m.verifyLocked(ctx, path, j, &out)
		}
		writer, bounded := m.platform.(SessionPlatform)
		held := bounded && writer.HasSessionAuthorization(out.Plan)
		if !held && ownedRestorationVerified(s, out.Plan) {
			out.Operation = "restore"
			return m.verifyLocked(ctx, path, j, &out)
		}
		current, planErr := endpointPlan(out)
		if planErr != nil {
			return planErr
		}
		desired := desiredSnapshot(current)
		if out.Detached {
			desired = out.Plan.Original
		}
		if !ownedConfigurationEqual(s, desired, out.Plan.Changes) {
			out.State = "unresolved"
			out.ErrorCode = "IOS_PROXY_EXTERNAL_CHANGE_PRESERVED"
			out.Readback = &s
			out.ProxyVerified = false
			return errors.Join(ErrConflict, m.persist(ctx, path, j, &out))
		}
		changes := make([]Change, len(out.Plan.Changes))
		for i, c := range current.Changes {
			changes[i] = Change{ServiceID: c.ServiceID, BeforeEnabled: c.AfterEnabled, Before: c.After, AfterEnabled: c.BeforeEnabled, After: c.Before}
			if out.Detached {
				changes[i].Before, changes[i].BeforeEnabled = c.Before, c.BeforeEnabled
			}
		}
		swapContext := withWriterTransaction(ctx, out.Plan, SystemRestore)
		if held {
			swapContext = withHeldSystemAuthorization(swapContext, out.Plan)
		}
		if requiresSystemAuthorization(m.platform) {
			if e := SystemWriterPreflight(swapContext, out.Plan); e != nil {
				return e
			}
		}
		if m.hooks.BeforeRestore != nil {
			if e := m.hooks.BeforeRestore(swapContext, out.Plan); e != nil {
				return e
			}
		}
		out.State = "restoring"
		out.Operation = "restore"
		out.ProxyVerified = false
		if e := m.persist(ctx, path, j, &out); e != nil {
			return e
		}
		receipt, e := m.platform.Swap(swapContext, Swap{Expected: s, Changes: changes})
		if e != nil || receipt.Outcome != "applied" {
			out.State = "unresolved"
			out.ErrorCode = "IOS_PROXY_RESTORE_UNCONFIRMED"
			if e == nil && receipt.Outcome == "rejected" {
				out.State = "restore_rejected"
				out.ErrorCode = receipt.Code
				return errors.Join(errors.New(out.ErrorCode), m.persist(ctx, path, j, &out))
			}
			return errors.Join(e, ErrUnknown, m.persist(ctx, path, j, &out))
		}
		return m.verifyLocked(ctx, path, j, &out)
	})
	return
}
