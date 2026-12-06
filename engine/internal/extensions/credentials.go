package extensions

import (
	"sort"
)

// DeclaredEnvKeys lists every environment key a plugin manifest declares in
// requires.env. Only these keys may be injected into the plugin process; a
// plugin never receives the rest of the workspace credential store.
func DeclaredEnvKeys(p Installed) []string {
	if p.Requires == nil {
		return nil
	}
	keys := make([]string, 0, len(p.Requires.Env))
	for _, requirement := range p.Requires.Env {
		keys = append(keys, requirement.Key)
	}
	sort.Strings(keys)
	return keys
}

// NarrowEnv filters the resolved workspace environment down to the keys the
// plugin declared. Undeclared workspace secrets never reach the process.
func NarrowEnv(p Installed, values map[string]string) map[string]string {
	out := map[string]string{}
	for _, key := range DeclaredEnvKeys(p) {
		if value, ok := values[key]; ok {
			out[key] = value
		}
	}
	return out
}

// EnvRequirement is the configuration state of one declared environment key:
// set when the workspace credential store holds a value, missing otherwise.
type EnvRequirement struct {
	Key      string `json:"key"`
	Secret   bool   `json:"secret,omitempty"`
	Required bool   `json:"required,omitempty"`
	Set      bool   `json:"set"`
}

// EnvRequirements resolves the manifest's requires.env against the resolved
// workspace environment, reporting per-key set state without ever exposing
// a value.
func EnvRequirements(p Installed, values map[string]string) []EnvRequirement {
	if p.Requires == nil || len(p.Requires.Env) == 0 {
		return nil
	}
	out := make([]EnvRequirement, 0, len(p.Requires.Env))
	for _, requirement := range p.Requires.Env {
		_, set := values[requirement.Key]
		out = append(out, EnvRequirement{
			Key:      requirement.Key,
			Secret:   requirement.Secret,
			Required: requirement.Required,
			Set:      set,
		})
	}
	return out
}

// MissingRequiredEnv lists the required keys the workspace has not set. A
// write-level operation refuses to run while this list is non-empty; read
// operations degrade to a warning to the caller.
func MissingRequiredEnv(p Installed, values map[string]string) []string {
	missing := []string{}
	for _, requirement := range EnvRequirements(p, values) {
		if requirement.Required && !requirement.Set {
			missing = append(missing, requirement.Key)
		}
	}
	return missing
}

// OperationWriteLevel reports whether an operation's effect can change
// state outside the Engine. Write-level operations fail closed when their
// required credentials are missing; read operations degrade to a warning.
func OperationWriteLevel(effect string) bool {
	switch effect {
	case "write", "execute", "admin":
		return true
	}
	return false
}
