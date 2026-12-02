package authz

import (
	"errors"
	"fmt"
)

// Principal is the per-request caller. Nothing is stored. The only security
// boundary is the same-user local socket; these are product rules.
type Principal struct {
	ID        string // "operator", "mcp", "program", or "worker:"+AttemptID
	Kind      string // operator | mcp | program | worker
	AttemptID string
}

func Operator() Principal { return Principal{ID: "operator", Kind: "operator"} }
func Worker(attempt string) Principal {
	return Principal{ID: "worker:" + attempt, Kind: "worker", AttemptID: attempt}
}
func Client(kind string) Principal { return Principal{ID: kind, Kind: kind} } // mcp or program

func (p Principal) IsOperator() bool { return p.Kind == "operator" }

// Has keeps the existing call sites; workspace is not part of the rule.
func (p Principal) Has(scope, workspace string) bool {
	switch p.Kind {
	case "operator":
		return true
	case "worker":
		return scope == "attempt"
	}
	return scope != "attempt" && scope != "engine.manage" && scope != "bootstrap.mcp"
}

func (p Principal) Require(scope, workspace string, human bool) error {
	if !p.Has(scope, workspace) {
		return fmt.Errorf("FORBIDDEN: %s", scope)
	}
	if human && !p.IsOperator() {
		return errors.New("HUMAN_REQUIRED")
	}
	return nil
}
