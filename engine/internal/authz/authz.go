package authz

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"dev.vilox/engine/internal/store"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Principal struct {
	ParentID   string   `json:"parentId,omitempty"`
	ExpiresAt  string   `json:"expiresAt,omitempty"`
	ID         string   `json:"id"`
	Kind       string   `json:"kind"`
	Scopes     []string `json:"scopes"`
	Workspaces []string `json:"workspaces"`
	AttemptID  string   `json:"attemptId,omitempty"`
	TokenHash  string   `json:"tokenHash"`
	Revoked    bool     `json:"revoked"`
}
type Auth struct {
	Store    *store.Store
	mcpGates sync.Map
}

func New(s *store.Store) *Auth { return &Auth{Store: s} }

// Operator has no bearer credential. Only the private operator transport can
// construct this principal, after kernel peer verification.
func (a *Auth) Operator(ctx context.Context) (Principal, error) {
	p := Principal{ID: "operator_" + strconv.Itoa(os.Getuid()), Kind: "operator", Scopes: []string{"view", "control.manual", "device.manage", "run", "network.manual", "policy.admin", "bootstrap.mcp", "engine.manage"}, Workspaces: []string{"*"}}
	var current Principal
	_, err := a.Store.Get(ctx, "principal", p.ID, &current)
	if err == nil {
		if current.Kind != "operator" || current.TokenHash != "" || current.Revoked {
			return Principal{}, errors.New("OPERATOR_IDENTITY_UNAVAILABLE")
		}
		return p, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return Principal{}, err
	}
	return p, a.Store.Put(ctx, "principal", p.ID, "", p)
}
func (p Principal) IsOperator() bool { return p.Kind == "operator" }
func Token() string {
	b := make([]byte, 32)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b)
}
func Hash(t string) string { h := sha256.Sum256([]byte(t)); return hex.EncodeToString(h[:]) }

// Client issues an automatic connection identity, without a saved bearer credential or OS authorization.
func (a *Auth) Client(ctx context.Context, id, kind string, scopes []string) (string, error) {
	token := Token()
	p := Principal{ID: id, Kind: kind, Scopes: scopes, Workspaces: []string{"*"}, TokenHash: Hash(token)}
	return token, a.Store.Batch(ctx, []store.Doc{{Kind: "principal", ID: id, Value: p, CreateOnly: true}}, "", "", nil)
}

func (a *Auth) Attempt(ctx context.Context, attempt, workspace string) (string, error) {
	token := Token()
	p := Principal{ID: store.ID("worker"), Kind: "worker", Scopes: []string{"attempt"}, Workspaces: []string{workspace}, AttemptID: attempt, TokenHash: Hash(token)}
	return token, a.Store.Put(ctx, "principal", p.ID, workspace, p)
}
func (a *Auth) Authenticate(ctx context.Context, header string) (Principal, error) {
	var zero Principal
	if !strings.HasPrefix(header, "Bearer ") {
		return zero, errors.New("UNAUTHENTICATED")
	}
	hash := Hash(strings.TrimPrefix(header, "Bearer "))
	var p Principal
	if _, err := a.Store.PrincipalByTokenHash(ctx, hash, &p); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return zero, errors.New("UNAUTHENTICATED")
		}
		return zero, err
	}
	if p.IsOperator() || subtle.ConstantTimeCompare([]byte(p.TokenHash), []byte(hash)) != 1 || p.Revoked {
		return zero, errors.New("UNAUTHENTICATED")
	}
	if p.ExpiresAt != "" {
		expiry, err := time.Parse(time.RFC3339Nano, p.ExpiresAt)
		if err != nil || time.Now().After(expiry) {
			return zero, errors.New("CREDENTIAL_EXPIRED")
		}
	}
	if p.ParentID != "" {
		var parent Principal
		if _, err := a.Store.Get(ctx, "principal", p.ParentID, &parent); err != nil || parent.Revoked {
			return zero, errors.New("CREDENTIAL_REVOKED")
		}
		if p.Kind == "program" {
			if len(p.Workspaces) != 1 {
				return zero, errors.New("CREDENTIAL_REVOKED")
			}
			current := p.Scopes[:0]
			for _, scope := range p.Scopes {
				if parent.Has(scope, p.Workspaces[0]) {
					current = append(current, scope)
				}
			}
			p.Scopes = current
		}
	}
	return p, nil
}
func (a *Auth) RevokeAttempt(ctx context.Context, attempt, workspace string) error {
	return a.RevokeAttempts(ctx, []string{attempt}, workspace)
}

// A run's historical attempts share one indexed credential query at recovery.
func (a *Auth) RevokeAttempts(ctx context.Context, attempts []string, workspace string) error {
	if len(attempts) == 0 {
		return nil
	}
	owners := make(map[string]bool, len(attempts))
	for _, attempt := range attempts {
		owners[attempt] = true
	}
	rows, e := a.Store.AttemptPrincipals(ctx, workspace, attempts...)
	if e != nil {
		return e
	}
	for _, r := range rows {
		var p Principal
		if e = decode(r, &p); e != nil {
			return e
		}
		if owners[p.AttemptID] && !p.Revoked {
			p.Revoked = true
			if e = a.Store.Put(ctx, "principal", p.ID, workspace, p); e != nil {
				return e
			}
		}
	}
	return nil
}
func (p Principal) Has(scope, workspace string) bool {
	found := false
	for _, s := range p.Scopes {
		if s == scope {
			found = true
		}
	}
	if !found {
		return false
	}
	if workspace == "" {
		return p.Kind != "worker"
	}
	for _, w := range p.Workspaces {
		if w == workspace || w == "*" {
			return true
		}
	}
	return false
}
func (p Principal) Require(scope, workspace string, human bool) error {
	if !p.Has(scope, workspace) {
		return fmt.Errorf("FORBIDDEN: %s", scope)
	}
	if human && !p.IsOperator() && (p.Kind != "desktop" && p.Kind != "cli") {
		return errors.New("HUMAN_REQUIRED")
	}
	return nil
}
