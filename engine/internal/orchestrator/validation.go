package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/workersup"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
)

// Validate the frozen graph and schema before taking any device owner.
func (o *Orchestrator) validateDefinition(ctx context.Context, d workersup.Definition, kind string) error {
	raw, e := os.ReadFile(d.SnapshotPath)
	if e != nil {
		return e
	}
	if workersup.Hash(raw) != d.SnapshotHash {
		return errors.New("DEFINITION_MISMATCH")
	}
	snapshot, e := workersup.VerifySnapshot(raw)
	if e != nil {
		return e
	}
	bundle, e := base64.StdEncoding.DecodeString(snapshot.Bundle)
	if e != nil || workersup.Hash(bundle) != snapshot.BundleHash {
		return errors.New("DEFINITION_BUNDLE_MISMATCH")
	}
	for _, asset := range snapshot.Assets {
		b, e := base64.StdEncoding.DecodeString(asset.Base64)
		if e != nil || workersup.Hash(b) != asset.Hash {
			return errors.New("DEFINITION_ASSET_MISMATCH")
		}
	}
	artifacts := d.Config["frozenInstallArtifacts"]
	if workersup.DefinitionIdentity(d.WorkspaceID, d.SnapshotHash, d.Runtime, artifacts) != d.DefinitionHash {
		return errors.New("DEFINITION_ENVELOPE_MISMATCH")
	}
	if items, ok := artifacts.(map[string]any); ok {
		for _, raw := range items {
			asset, ok := raw.(map[string]any)
			if !ok {
				return errors.New("INVALID_INSTALL_ASSET")
			}
			if _, err := o.Workers.ArtifactPath(asset); err != nil {
				return err
			}
		}
	}
	for _, test := range d.Manifest {
		if _, err := networkRules(ctx, d, test); err != nil {
			return err
		}
		obligations, e := obligations(test)
		if e != nil {
			return e
		}
		for _, ob := range obligations {
			if e = contracts.Validate("Obligation", ob); e != nil {
				return errors.New("INVALID_OBLIGATION")
			}
		}
		if test.Options.Reset["ios"] == "app-data" {
			return errors.New("IOS_RESET_UNSUPPORTED")
		}
		if test.Options.Retry < 0 || test.Options.Retry > 3 {
			return errors.New("INVALID_RETRY_BUDGET")
		}
	}
	if raw, exists := d.Config["rules"]; exists {
		bytes, e := json.Marshal(raw)
		if e != nil {
			return e
		}
		var definitions []any
		if json.Unmarshal(bytes, &definitions) != nil {
			return errors.New("INVALID_FROZEN_NETWORK_RULES")
		}
		for _, rule := range definitions {
			if err := contracts.Validate("NetworkRule", rule); err != nil {
				return errors.New("INVALID_FROZEN_NETWORK_RULE")
			}
		}
		var rules []netplane.Rule
		if e = json.Unmarshal(bytes, &rules); e != nil {
			return e
		}
		if e = netplane.ValidateRules(ctx, rules); e != nil {
			return e
		}
	}
	if kind == "regression" {
		versions, e := o.Store.List(ctx, "case_version", d.WorkspaceID)
		if e != nil {
			return e
		}
		frozen := false
		for _, raw := range versions {
			var version contracts.CaseVersion
			if json.Unmarshal(raw, &version) == nil && version.DefinitionHash == d.DefinitionHash && !version.Draft {
				frozen = true
			}
		}
		if !frozen {
			return errors.New("FROZEN_CASE_REQUIRED")
		}
	}
	return nil
}
