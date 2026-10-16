package network

import (
	"encoding/json"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// ProtocolProfile extends the core proxy with one product protocol. The
// network core owns transport, capture and standard JSON/PB patches; a profile
// owns its metadata, custom rule modes and product-specific patch guards.
type ProtocolProfile interface {
	ID() string
	MetadataTypes() map[string]string
	ValidateRule(rule Rule, registry *Registry) (handled bool, err error)
	MatchRule(rule Rule, request json.RawMessage) (handled bool, matched bool, err error)
	ValidatePatch(patch PBPatch) (handled bool, err error)
	PrepareJSONPatches(original json.RawMessage, patches []PBPatch) ([]PBPatch, error)
	PreparePBPatches(registry *Registry, method string, message protoreflect.Message, patches []PBPatch) ([]PBPatch, error)
}

// CoreProtocolProfile deliberately has no product conventions.
type CoreProtocolProfile struct{}

func (CoreProtocolProfile) ID() string                                 { return "core" }
func (CoreProtocolProfile) MetadataTypes() map[string]string           { return nil }
func (CoreProtocolProfile) ValidateRule(Rule, *Registry) (bool, error) { return false, nil }
func (CoreProtocolProfile) MatchRule(Rule, json.RawMessage) (bool, bool, error) {
	return false, false, nil
}
func (CoreProtocolProfile) ValidatePatch(PBPatch) (bool, error) { return false, nil }
func (CoreProtocolProfile) PrepareJSONPatches(_ json.RawMessage, patches []PBPatch) ([]PBPatch, error) {
	return append([]PBPatch(nil), patches...), nil
}
func (CoreProtocolProfile) PreparePBPatches(_ *Registry, _ string, _ protoreflect.Message, patches []PBPatch) ([]PBPatch, error) {
	return append([]PBPatch(nil), patches...), nil
}

// RegisterProfiles preserves the live core registration and later override order.
// It has no transport, certificate, persistence or listener side effects.
func RegisterProfiles(profiles ...ProtocolProfile) map[string]ProtocolProfile {
	core := CoreProtocolProfile{}
	registered := map[string]ProtocolProfile{core.ID(): core}
	for _, profile := range profiles {
		if profile != nil {
			registered[profile.ID()] = profile
		}
	}
	return registered
}
