package harmony

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

// BMS serializes BundleInfo, HapModuleInfo and AbilityInfo in bm dump -n.
// Only a module's declared main PAGE Ability becomes a launch target. A main
// ExtensionAbility or a non-UI Ability is valid metadata without a UI target.
// https://github.com/openharmony/bundlemanager_bundle_framework/tree/7865b761797896f384e9465298014cdb541cb73e/interfaces/inner_api/appexecfwk_base
func appInspectionMetadata(raw []byte, appID string) ([]contracts.AppLaunchTarget, error) {
	invalid := errors.New("HARMONY_APP_INSPECTION_METADATA_INVALID")
	text := strings.TrimSpace(string(raw))
	start := strings.IndexByte(text, '{')
	if start < 0 {
		return nil, invalid
	}
	if prefix := strings.TrimSpace(text[:start]); prefix != "" && prefix != appID+":" {
		return nil, invalid
	}
	root, err := webViewUniqueObject([]byte(text[start:]))
	if err != nil {
		return nil, invalid
	}
	var bundle struct {
		Name            string            `json:"name"`
		EntryModuleName string            `json:"entryModuleName"`
		Modules         []json.RawMessage `json:"hapModuleInfos"`
	}
	var application struct {
		Name       string `json:"name"`
		BundleName string `json:"bundleName"`
	}
	if contracts.DecodeJSON([]byte(text[start:]), &bundle) != nil || bundle.Name != appID || len(bundle.Modules) == 0 {
		return nil, invalid
	}
	if _, err := webViewUniqueObject(root["applicationInfo"]); err != nil || contracts.DecodeJSON(root["applicationInfo"], &application) != nil || application.Name != appID || application.BundleName != appID {
		return nil, invalid
	}
	targets := []contracts.AppLaunchTarget{}
	modules := map[string]bool{}
	for _, rawModule := range bundle.Modules {
		if _, err := webViewUniqueObject(rawModule); err != nil {
			return nil, invalid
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
			return nil, invalid
		}
		modules[module.ModuleName] = true
		abilities := map[string]bool{}
		mainDeclared := false
		mainIsPage := false
		for kind, components := range [][]json.RawMessage{module.Abilities, module.Extensions} {
			for _, rawAbility := range components {
				if _, err := webViewUniqueObject(rawAbility); err != nil {
					return nil, invalid
				}
				var ability struct {
					Name       string `json:"name"`
					BundleName string `json:"bundleName"`
					ModuleName string `json:"moduleName"`
					Type       *int   `json:"type"`
				}
				if contracts.DecodeJSON(rawAbility, &ability) != nil || ability.Name == "" || abilities[ability.Name] || ability.BundleName != appID || ability.ModuleName != module.ModuleName {
					return nil, invalid
				}
				abilities[ability.Name] = true
				if ability.Name == *module.MainAbility {
					mainDeclared = true
					if kind == 0 {
						if ability.Type == nil {
							return nil, invalid
						}
						mainIsPage = *ability.Type == 1 // AbilityType::PAGE
					}
				}
			}
		}
		if *module.MainAbility != "" && !mainDeclared {
			return nil, invalid
		}
		if mainIsPage {
			targets = append(targets, contracts.AppLaunchTarget{Ability: *module.MainAbility, Module: module.ModuleName})
		}
	}
	if bundle.EntryModuleName != "" && !modules[bundle.EntryModuleName] {
		return nil, invalid
	}
	sort.Slice(targets, func(i, j int) bool {
		if targets[i].Module == targets[j].Module {
			return targets[i].Ability < targets[j].Ability
		}
		return targets[i].Module < targets[j].Module
	})
	return targets, nil
}

func appInspectionInstalled(raw []byte, appID string) (int, map[string]int, error) {
	invalid := errors.New("HARMONY_APP_INSPECTION_VERSION_INVALID")
	text := strings.TrimSpace(string(raw))
	start := strings.IndexByte(text, '{')
	if start < 0 {
		return 0, nil, invalid
	}
	if prefix := strings.TrimSpace(text[:start]); prefix != "" && prefix != appID+":" {
		return 0, nil, invalid
	}
	root, err := webViewUniqueObject([]byte(text[start:]))
	if err != nil {
		return 0, nil, invalid
	}
	if _, err := webViewUniqueObject(root["applicationInfo"]); err != nil {
		return 0, nil, invalid
	}
	var bundle struct {
		Name        string            `json:"name"`
		VersionCode int               `json:"versionCode"`
		Modules     []json.RawMessage `json:"hapModuleInfos"`
	}
	if contracts.DecodeJSON([]byte(text[start:]), &bundle) != nil || bundle.Name != appID || bundle.VersionCode < 1 {
		return 0, nil, invalid
	}
	modules := map[string]int{}
	for _, rawModule := range bundle.Modules {
		if _, err := webViewUniqueObject(rawModule); err != nil {
			return 0, nil, invalid
		}
		var module struct {
			ModuleName  string `json:"moduleName"`
			VersionCode int    `json:"versionCode"`
		}
		if contracts.DecodeJSON(rawModule, &module) != nil || module.ModuleName == "" {
			return 0, nil, invalid
		}
		if _, exists := modules[module.ModuleName]; exists {
			return 0, nil, invalid
		}
		modules[module.ModuleName] = module.VersionCode
	}
	if len(modules) == 0 {
		return 0, nil, invalid
	}
	return bundle.VersionCode, modules, nil
}
