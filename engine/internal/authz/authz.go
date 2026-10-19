package authz

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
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
	Store *store.Store
	Keys  privacy.KeyStore
}

func New(s *store.Store, k privacy.KeyStore) *Auth { return &Auth{s, k} }
func Token() string {
	b := make([]byte, 32)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b)
}
func Hash(t string) string { h := sha256.Sum256([]byte(t)); return hex.EncodeToString(h[:]) }
func (a *Auth) Client(ctx context.Context, id, kind string, scopes []string) (string, error) {
	key := "client/" + id
	token, err := a.Keys.Get(key)
	if errors.Is(err, privacy.ErrKeyNotFound) {
		token = []byte(Token())
		if err = a.Keys.Set(key, token); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}
	var old Principal
	_, err = a.Store.Get(ctx, "principal", id, &old)
	if err == nil {
		if old.Revoked {
			return "", errors.New("client explicitly revoked")
		}
		if subtle.ConstantTimeCompare([]byte(old.TokenHash), []byte(Hash(string(token)))) != 1 {
			return "", errors.New("client Keychain/engine identity mismatch")
		}
		return string(token), nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	p := Principal{ID: id, Kind: kind, Scopes: scopes, Workspaces: []string{"*"}, TokenHash: Hash(string(token))}
	if err = a.Store.Put(ctx, "principal", id, "", p); err != nil {
		return "", err
	}
	return string(token), nil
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
	rows, e := a.Store.List(ctx, "principal", "")
	if e != nil {
		return zero, e
	}
	for _, r := range rows {
		var p Principal
		if e = decode(r, &p); e != nil {
			return zero, e
		}
		if subtle.ConstantTimeCompare([]byte(p.TokenHash), []byte(hash)) == 1 && !p.Revoked {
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
			}
			return p, nil
		}
	}
	return zero, errors.New("UNAUTHENTICATED")
}
func (a *Auth) RevokeAttempt(ctx context.Context, attempt, workspace string) error {
	rows, e := a.Store.List(ctx, "principal", workspace)
	if e != nil {
		return e
	}
	for _, r := range rows {
		var p Principal
		if e = decode(r, &p); e != nil {
			return e
		}
		if p.AttemptID == attempt && !p.Revoked {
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
	if human && (p.Kind != "desktop" && p.Kind != "cli") {
		return errors.New("HUMAN_REQUIRED")
	}
	return nil
}
