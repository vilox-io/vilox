package harmony

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// BMS serializes BundleInfo, HapModuleInfo and AbilityInfo in bm dump -n.
// Only a module's declared main PAGE Ability becomes a launch target. A main
// ExtensionAbility or a non-UI Ability is valid metadata without a UI target.
// https://github.com/openharmony/bundlemanager_bundle_framework/tree/7865b761797896f384e9465298014cdb541cb73e/interfaces/inner_api/appexecfwk_base
func appInspectionMetadata(raw []byte, appID string) (contracts.InstalledApp, []contracts.AppLaunchTarget, error) {
	invalid := errors.New("HARMONY_APP_INSPECTION_METADATA_INVALID")
	text := strings.TrimSpace(string(raw))
	start := strings.IndexByte(text, '{')
	if start < 0 {
		return contracts.InstalledApp{}, nil, invalid
	}
	if prefix := strings.TrimSpace(text[:start]); prefix != "" && prefix != appID+":" {
		return contracts.InstalledApp{}, nil, invalid
	}
	root, err := webViewUniqueObject([]byte(text[start:]))
	if err != nil {
		return contracts.InstalledApp{}, nil, invalid
	}
	var bundle struct {
		Name            string            `json:"name"`
		VersionName     string            `json:"versionName"`
		EntryModuleName string            `json:"entryModuleName"`
		Modules         []json.RawMessage `json:"hapModuleInfos"`
	}
	var application struct {
		Name       string `json:"name"`
		BundleName string `json:"bundleName"`
	}
	if contracts.DecodeJSON([]byte(text[start:]), &bundle) != nil || bundle.Name != appID || len(bundle.Modules) == 0 {
		return contracts.InstalledApp{}, nil, invalid
	}
	if _, err := webViewUniqueObject(root["applicationInfo"]); err != nil || contracts.DecodeJSON(root["applicationInfo"], &application) != nil || application.Name != appID || application.BundleName != appID {
		return contracts.InstalledApp{}, nil, invalid
	}
	targets := []contracts.AppLaunchTarget{}
	modules := map[string]bool{}
	for _, rawModule := range bundle.Modules {
		if _, err := webViewUniqueObject(rawModule); err != nil {
			return contracts.InstalledApp{}, nil, invalid
		}
		var module struct {
			BundleName      string            `json:"bundleName"`
			ModuleName      string            `json:"moduleName"`
			MainAbility     *string           `json:"mainAbility"`
			MainElementName *string           `json:"mainElementName"`
			Abilities       []json.RawMessage `json:"abilityInfos"`
			Extensions      []json.RawMessage `json:"extensionInfos"`
		}
		if contracts.DecodeJSON(rawModule, &module) != nil || module.BundleName != appID || module.ModuleName == "" || modules[module.ModuleName] || module.MainAbility == nil || module.MainElementName == nil || module.Abilities == nil || module.Extensions == nil || *module.MainAbility != *module.MainElementName {
			return contracts.InstalledApp{}, nil, invalid
		}
		modules[module.ModuleName] = true
		abilities := map[string]bool{}
		mainDeclared := false
		mainIsPage := false
		for kind, components := range [][]json.RawMessage{module.Abilities, module.Extensions} {
			for _, rawAbility := range components {
				if _, err := webViewUniqueObject(rawAbility); err != nil {
					return contracts.InstalledApp{}, nil, invalid
				}
				var ability struct {
					Name       string `json:"name"`
					BundleName string `json:"bundleName"`
					ModuleName string `json:"moduleName"`
					Type       *int   `json:"type"`
				}
				if contracts.DecodeJSON(rawAbility, &ability) != nil || ability.Name == "" || abilities[ability.Name] || ability.BundleName != appID || ability.ModuleName != module.ModuleName {
					return contracts.InstalledApp{}, nil, invalid
				}
				abilities[ability.Name] = true
				if ability.Name == *module.MainAbility {
					mainDeclared = true
					if kind == 0 {
						if ability.Type == nil {
							return contracts.InstalledApp{}, nil, invalid
						}
						mainIsPage = *ability.Type == 1 // AbilityType::PAGE
					}
				}
			}
		}
		if *module.MainAbility != "" && !mainDeclared {
			return contracts.InstalledApp{}, nil, invalid
		}
		if mainIsPage {
			targets = append(targets, contracts.AppLaunchTarget{Ability: *module.MainAbility, Module: module.ModuleName})
		}
	}
	if bundle.EntryModuleName != "" && !modules[bundle.EntryModuleName] {
		return contracts.InstalledApp{}, nil, invalid
	}
	sort.Slice(targets, func(i, j int) bool {
		if targets[i].Module == targets[j].Module {
			return targets[i].Ability < targets[j].Ability
		}
		return targets[i].Module < targets[j].Module
	})
	return contracts.InstalledApp{AppID: appID, Version: bundle.VersionName}, targets, nil
}

func (p *Provider) InspectApp(ctx context.Context, d contracts.Device, appID string) (contracts.AppInspection, error) {
	inventory, err := p.Apps(ctx, d)
	if err != nil {
		return contracts.AppInspection{}, err
	}
	inspection, err := providers.InspectionFromInventory(d, appID, inventory)
	if err != nil {
		return contracts.AppInspection{}, err
	}
	// Apps' closing hardware check starts the enclosure for this fresh metadata
	// read. shell quotes each word, including the exact caller-selected App ID.
	raw, err := p.shell(ctx, d, []string{"bm", "dump", "-n", appID})
	if err != nil {
		return contracts.AppInspection{}, err
	}
	app, targets, err := appInspectionMetadata(raw, appID)
	if err != nil {
		return contracts.AppInspection{}, err
	}
	if err := p.verifyDeviceIdentity(ctx, d); err != nil {
		return contracts.AppInspection{}, err
	}
	inspection.App = app
	inspection.LaunchTargets = targets
	inspection.ObservedAt = time.Now().UTC().Format(time.RFC3339Nano)
	return inspection, nil
}
