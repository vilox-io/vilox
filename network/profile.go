package network

import (
	"encoding/json"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// ProtocolProfile extends the generic proxy with one product protocol. The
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

// GenericProtocolProfile deliberately has no product conventions.
type GenericProtocolProfile struct{}

func (GenericProtocolProfile) ID() string                                 { return "generic" }
func (GenericProtocolProfile) MetadataTypes() map[string]string           { return nil }
func (GenericProtocolProfile) ValidateRule(Rule, *Registry) (bool, error) { return false, nil }
func (GenericProtocolProfile) MatchRule(Rule, json.RawMessage) (bool, bool, error) {
	return false, false, nil
}
func (GenericProtocolProfile) ValidatePatch(PBPatch) (bool, error) { return false, nil }
func (GenericProtocolProfile) PrepareJSONPatches(_ json.RawMessage, patches []PBPatch) ([]PBPatch, error) {
	return append([]PBPatch(nil), patches...), nil
}
func (GenericProtocolProfile) PreparePBPatches(_ *Registry, _ string, _ protoreflect.Message, patches []PBPatch) ([]PBPatch, error) {
	return append([]PBPatch(nil), patches...), nil
}
