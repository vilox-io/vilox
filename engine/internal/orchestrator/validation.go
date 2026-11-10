package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"time"
)

// Milliseconds are exact author values. Check before multiplication so an
// otherwise valid frozen declaration cannot wrap Go's nanosecond duration.
func authorBudget(milliseconds int, code string) (time.Duration, error) {
	if milliseconds < 1 || int64(milliseconds) > int64((1<<63-1)/time.Millisecond) {
		return 0, errors.New(code)
	}
	return time.Duration(milliseconds) * time.Millisecond, nil
}

func validateAuthorBudgets(d workersup.Definition) error {
	if raw, exists := d.Config["run"]; exists {
		run, ok := raw.(map[string]any)
		if !ok {
			return errors.New("INVALID_PROJECT_RUN_POLICY")
		}
		if raw, exists := run["timeouts"]; exists {
			timeouts, ok := raw.(map[string]any)
			if !ok {
				return errors.New("INVALID_PROJECT_RUN_POLICY")
			}
			for key := range timeouts {
				if key != "test" && key != "assertion" && key != "lifecycleSettle" {
					return errors.New("INVALID_PROJECT_TIMEOUT_POLICY")
				}
			}
			for _, budget := range []struct{ key, code string }{{"test", "INVALID_TEST_TIMEOUT"}, {"assertion", "INVALID_ASSERTION_TIMEOUT"}, {"lifecycleSettle", "INVALID_LIFECYCLE_SETTLEMENT_BUDGET"}} {
				if raw, exists := timeouts[budget.key]; exists {
					text, ok := raw.(string)
					if !ok {
						return errors.New(budget.code)
					}
					parsed, err := time.ParseDuration(text)
					if err != nil || parsed <= 0 {
						return errors.New(budget.code)
					}
				}
			}
		}
	}
	for _, test := range d.Manifest {
		if _, err := authorBudget(test.Options.TimeoutMs, "INVALID_TEST_TIMEOUT"); err != nil {
			return err
		}
		if test.Options.Retry < 0 {
			return errors.New("INVALID_RETRY_BUDGET")
		}
		recovery := test.Options.Recovery
		if recovery.Max < 0 || recovery.Max > 0 && (recovery.Baseline != "beforeEach" && recovery.Baseline != "reset") {
			return errors.New("INVALID_CASE_RECOVERY_POLICY")
		}
		if recovery.TimeoutMs != 0 || recovery.Max > 0 {
			if _, err := authorBudget(recovery.TimeoutMs, "INVALID_CASE_RECOVERY_POLICY"); err != nil {
				return err
			}
		}
	}
	return nil
}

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
	if workersup.DefinitionIdentity(d.WorkspaceID, d.SnapshotHash, artifacts) != d.DefinitionHash {
		return errors.New("DEFINITION_ENVELOPE_MISMATCH")
	}
	if artifacts != nil {
		raw, err := json.Marshal(artifacts)
		var items []map[string]any
		if err != nil || contracts.DecodeJSON(raw, &items) != nil {
			return errors.New("INVALID_FROZEN_INSTALL_TARGET_SET")
		}
		for _, asset := range items {
			if contracts.Validate("FrozenInstallArtifact", asset) != nil {
				return errors.New("INVALID_INSTALL_ASSET")
			}
			if _, err := o.Workers.ArtifactPath(asset); err != nil {
				return err
			}
		}
	}
	if _, err := frozenMockScopes(d.Config); err != nil {
		return err
	}
	if _, err := selectedTests(d); err != nil {
		return err
	}
	if err := validateAuthorBudgets(d); err != nil {
		return err
	}
	for _, test := range d.Manifest {
		for _, group := range []struct{ values, allowed []string }{{test.Options.Platforms, []string{"android", "ios", "harmony"}}, {test.Options.RuntimeKinds, []string{"physical", "simulator"}}} {
			seen := map[string]bool{}
			for _, v := range group.values {
				if seen[v] || !contains(group.allowed, v) {
					return errors.New("INVALID_TEST_TARGET_SELECTOR")
				}
				seen[v] = true
			}
		}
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
	}
	if kind == "qualification" {
		if err := validateQualificationDefinition(d); err != nil {
			return err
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
