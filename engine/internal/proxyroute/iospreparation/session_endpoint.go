package iospreparation

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
)

func (m *Manager) HasSessionAuthorization(plan Plan) bool {
	writer, ok := m.platform.(SessionPlatform)
	return ok && writer.HasSessionAuthorization(plan)
}

func endpointPlan(r Record) (Plan, error) {
	p := r.Plan
	if r.EndpointAddress == "" {
		return p, nil
	}
	host, portText, err := net.SplitHostPort(r.EndpointAddress)
	if err != nil {
		return p, ErrInvalid
	}
	baseHost, _, err := net.SplitHostPort(p.Binding.ProxyAddress)
	port, parseErr := strconv.Atoi(portText)
	if err != nil || parseErr != nil || host != baseHost || port < 1 || port > 65535 {
		return p, ErrInvalid
	}
	p.Changes = append([]Change(nil), p.Changes...)
	for i, change := range p.Changes {
		var proxy map[string]any
		if err := json.Unmarshal(change.After, &proxy); err != nil {
			return p, err
		}
		proxy["HTTPProxy"], proxy["HTTPSProxy"], proxy["HTTPPort"], proxy["HTTPSPort"] = host, host, port, port
		raw, err := json.Marshal(proxy)
		if err != nil {
			return p, err
		}
		p.Changes[i].After = raw
	}
	p.Binding.ProxyAddress = r.EndpointAddress
	return p, nil
}

// SetEndpoint switches only within the approved Session's exact host/services.
// A detached proxy is the original environment; the writer keeps its bounded
// rights for the next attempt, without keeping any old listener admission open.
func (m *Manager) SetEndpoint(ctx context.Context, id, address string) (out Record, err error) {
	err = m.locked(ctx, func(path string, j *journal, current Snapshot) error {
		var ok bool
		out, ok = j.Records[id]
		if !ok {
			return ErrInvalid
		}
		if out.Plan.Scope != "shared-mac-host" || j.Active[resourceKey(out.Plan)] != id {
			return ErrLease
		}
		writer, ok := m.platform.(SessionPlatform)
		if !ok || !writer.HasSessionAuthorization(out.Plan) {
			return ErrSystemAuthorizationRequired
		}
		if out.State == "unresolved" || out.State == "applying" || out.State == "restoring" || out.State == "switching" {
			return ErrUnknown
		}
		if address == out.EndpointAddress && out.Detached == (address == "") {
			return m.verifyLocked(ctx, path, j, &out)
		}
		previous, err := endpointPlan(out)
		if err != nil {
			return err
		}
		expected := desiredSnapshot(previous)
		if out.Detached {
			expected = out.Plan.Original
		}
		if address == "" {
			if !ownedConfigurationEqual(current, expected, out.Plan.Changes) {
				return ErrConflict
			}
		} else if !liveSessionEqual(current, expected, out.Plan.Changes) {
			return ErrConflict
		}
		out.EndpointAddress = address
		out.Detached = address == ""
		out.Operation = "switch"
		out.State = "switching"
		out.ProxyVerified = false
		next, err := endpointPlan(out)
		if err != nil {
			return err
		}
		target := desiredSnapshot(next)
		if out.Detached {
			target = out.Plan.Original
		}
		changes := make([]Change, 0, len(out.Plan.Changes))
		for _, root := range out.Plan.Changes {
			var before, after *Service
			for i := range current.Services {
				if current.Services[i].ID == root.ServiceID {
					before = &current.Services[i]
				}
			}
			for i := range target.Services {
				if target.Services[i].ID == root.ServiceID {
					after = &target.Services[i]
				}
			}
			if before == nil || after == nil {
				return ErrInvalid
			}
			changes = append(changes, Change{ServiceID: root.ServiceID, BeforeEnabled: before.ProxiesEnabled, Before: before.Proxies, AfterEnabled: after.ProxiesEnabled, After: after.Proxies})
		}
		if err = m.persist(ctx, path, j, &out); err != nil {
			return err
		}
		receipt, callErr := writer.SetSessionEndpoint(ctx, out.Plan, Swap{Expected: current, Changes: changes}, address)
		if callErr != nil || receipt.Outcome != "applied" {
			out.State = "unresolved"
			out.ErrorCode = "IOS_PROXY_SWITCH_UNCONFIRMED"
			if callErr == nil && receipt.Outcome == "rejected" {
				out.ErrorCode = receipt.Code
			}
			return errors.Join(callErr, ErrUnknown, m.persist(ctx, path, j, &out))
		}
		return m.verifyLocked(ctx, path, j, &out)
	})
	return
}
