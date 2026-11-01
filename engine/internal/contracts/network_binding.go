package contracts

import (
	"dev.vilox/engine/internal/digest"
	"encoding/json"
)

// NetworkBindingScopeHash binds the actual rules and the already normalized
// environment. RulesHash remains the rules-only identity used by Flow proofs.
func NetworkBindingScopeHash(rulesHash string, environment *NetworkEnvironment) string {
	value := NetworkEnvironment{}
	if environment != nil {
		value = *environment
	}
	raw, _ := json.Marshal(struct {
		RulesHash   string             `json:"rulesHash"`
		Environment NetworkEnvironment `json:"environment"`
	}{rulesHash, value})
	return digest.Hash(raw)
}
