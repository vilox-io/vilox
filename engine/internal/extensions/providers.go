package extensions

import (
	"context"
	"errors"
	"regexp"
	"slices"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/redact"
)

var sha256Pattern = regexp.MustCompile("^[a-f0-9]{64}$")

func validCapability(id string) bool {
	return id == "vision.template" || id == "vision.ocr"
}

func validateOffers(actions []Action) error {
	seen := map[string]bool{}
	for _, action := range actions {
		offer := action.Provides
		if offer == nil {
			continue
		}
		if !validCapability(offer.ID) || offer.Version != 1 || seen[offer.ID] ||
			action.Effect != "read" || len(action.DeviceEndpoints) > 0 ||
			(offer.MatchRange && offer.ID != "vision.ocr") ||
			(offer.ModelDigest != "" || offer.ID == "vision.ocr") && !sha256Pattern.MatchString(offer.ModelDigest) {
			return errors.New("PLUGIN_CAPABILITY_INVALID")
		}
		seen[offer.ID] = true
	}
	return nil
}

func capabilityOnly(m Manifest) bool {
	if len(m.Actions) == 0 || len(m.Sources) > 0 || len(m.Decoders) > 0 || m.ResolveApp != nil || m.Context != nil || m.Environment != nil || m.Descriptor != nil {
		return false
	}
	for _, action := range m.Actions {
		if action.Provides == nil {
			return false
		}
	}
	return true
}

func (m Manager) SelectProvider(ctx context.Context, workspaceID string, choice contracts.ProviderChoice) ([]contracts.ProviderChoice, error) {
	workspace, revision, selection, err := m.loadWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if !validCapability(choice.ID) {
		return nil, errors.New("CAPABILITY_UNKNOWN")
	}
	selection.Providers = slices.DeleteFunc(selection.Providers, func(p contracts.ProviderChoice) bool { return p.ID == choice.ID })
	if choice.PluginID != "" {
		selection.Providers = append(selection.Providers, choice)
		snapshot := m.ResolveProvider(selection, choice.ID, contracts.ProjectProvider{})
		if snapshot.Problem != "" {
			return nil, errors.New(snapshot.Problem)
		}
	}
	if err = m.saveWorkspaceSelection(ctx, workspace, revision, selection, nil); err != nil {
		return nil, err
	}
	return append([]contracts.ProviderChoice{}, selection.Providers...), nil
}

// A digest pins the project implementation. An unpinned recommendation
// applies only when the workspace has no explicit choice.
func (m Manager) ResolveProvider(selection WorkspaceSelection, id string, project contracts.ProjectProvider) contracts.ProviderSnapshot {
	p := contracts.ProviderSnapshot{ID: id, Version: 1, PluginID: project.PluginID, Parameters: project.Parameters}
	for _, choice := range selection.Providers {
		if choice.ID != id {
			continue
		}
		if project.PackageDigest != "" || project.ModelDigest != "" {
			if choice.PluginID != project.PluginID {
				p.Parameters = nil
				p.Problem = "PROVIDER_LOCK_CONFLICT"
				return p
			}
		} else {
			p.PluginID = choice.PluginID
			p.Parameters = choice.Parameters
		}
		break
	}
	if redact.SensitiveValue(p.Parameters, nil) {
		p.Parameters = nil
		p.Problem = "PROVIDER_PARAMETERS_SENSITIVE"
		return p
	}
	entry, ok := workspaceEntryByPluginID(selection, p.PluginID)
	switch {
	case p.PluginID == "":
		p.Problem = "PROVIDER_NOT_SELECTED"
	case !ok || entry.Entry.Version == "":
		p.Problem = "PROVIDER_NOT_INSTALLED"
	case !entry.Enabled:
		p.Problem = "PROVIDER_DISABLED"
	default:
		p.Entry = entry.Entry
		m.ExpectedPackageDigest = p.Entry.PackageDigest
		plugin, err := m.VerifiedVersion(p.PluginID, p.Entry.Version)
		if err != nil {
			p.Problem = "PROVIDER_UNAVAILABLE"
			return p
		}
		p.Entry.PackageDigest = plugin.PackageDigest
		for _, action := range plugin.Actions {
			offer := action.Provides
			if offer == nil || offer.ID != p.ID || offer.Version != p.Version {
				continue
			}
			p.Action = action.ID
			p.ModelDigest = offer.ModelDigest
			p.MatchRange = offer.MatchRange
			if (project.PackageDigest != "" && project.PackageDigest != p.Entry.PackageDigest) ||
				(project.ModelDigest != "" && project.ModelDigest != p.ModelDigest) {
				p.Problem = "PROVIDER_LOCK_MISMATCH"
			}
			return p
		}
		p.Problem = "PROVIDER_CAPABILITY_MISSING"
	}
	return p
}

func (m Executor) VerifyProvider(p contracts.ProviderSnapshot) (Installed, Action, error) {
	if p.Problem != "" {
		return Installed{}, Action{}, errors.New(p.Problem)
	}
	if p.Entry.Version == "" || p.Entry.PackageDigest == "" {
		return Installed{}, Action{}, errors.New("PROVIDER_SNAPSHOT_INVALID")
	}
	m.ExpectedPackageDigest = p.Entry.PackageDigest
	plugin, err := m.VerifiedVersion(p.PluginID, p.Entry.Version)
	if err != nil {
		return Installed{}, Action{}, err
	}
	for _, action := range plugin.Actions {
		offer := action.Provides
		if action.ID == p.Action && offer != nil && offer.ID == p.ID && offer.Version == p.Version &&
			offer.ModelDigest == p.ModelDigest && offer.MatchRange == p.MatchRange {
			return plugin, action, nil
		}
	}
	return Installed{}, Action{}, errors.New("PROVIDER_SNAPSHOT_MISMATCH")
}
