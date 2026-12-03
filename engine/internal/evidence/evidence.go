// Package evidence keeps transient image and tree bytes that the model needs
// during one attempt. Run reports never read this store: their screenshots and
// trees live in runs/<runId>/<caseId>/<deviceId>/.
package evidence

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

type record struct {
	item      contracts.EvidenceItem
	workspace string
}

type Store struct {
	root  string
	mu    sync.Mutex
	items map[string]record
}

func New(s *store.Store) (*Store, error) {
	root := filepath.Join(s.Root, "evidence")
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	return &Store{root: root, items: map[string]record{}}, nil
}

func (s *Store) Put(ctx context.Context, workspace, kind string, body []byte) (contracts.EvidenceItem, error) {
	item, _, err := s.PutPinned(ctx, workspace, kind, body)
	return item, err
}

func (s *Store) PutPinned(ctx context.Context, workspace, kind string, body []byte) (contracts.EvidenceItem, func(), error) {
	if err := ctx.Err(); err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	id := store.ID("ev")
	sum := sha256.Sum256(body)
	item := contracts.EvidenceItem{
		EvidenceID: id, WorkspaceID: workspace, Kind: kind,
		Hash: hex.EncodeToString(sum[:]), Size: strconv.Itoa(len(body)),
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano), Availability: "available",
	}
	if err := os.WriteFile(filepath.Join(s.root, id+".bin"), body, 0600); err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	s.mu.Lock()
	s.items[id] = record{item: item, workspace: workspace}
	s.mu.Unlock()
	return item, func() {}, nil
}

func (s *Store) ReadOwned(ctx context.Context, id, workspace string) ([]byte, contracts.EvidenceItem, func(), error) {
	s.mu.Lock()
	value, ok := s.items[id]
	s.mu.Unlock()
	if !ok || value.workspace != workspace {
		return nil, contracts.EvidenceItem{}, nil, errors.New("EVIDENCE_NOT_FOUND")
	}
	body, err := os.ReadFile(filepath.Join(s.root, id+".bin"))
	if err != nil {
		return nil, contracts.EvidenceItem{}, nil, err
	}
	return body, value.item, func() {}, nil
}

func (s *Store) ReadModelOwned(ctx context.Context, id, workspace string) ([]byte, contracts.EvidenceItem, func(), error) {
	return s.ReadOwned(ctx, id, workspace)
}

func (s *Store) Lease(id string) func() { return func() {} }

// Delete removes one transient item. Run reports keep their own copies under
// runs/<runId>/; this store only backs live model and attachment reads.
func (s *Store) Delete(id string) {
	s.mu.Lock()
	delete(s.items, id)
	s.mu.Unlock()
	_ = os.Remove(filepath.Join(s.root, id+".bin"))
}

func (s *Store) Verify(ctx context.Context, id, workspace string) (contracts.EvidenceItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.items[id]
	if !ok || value.workspace != workspace {
		return contracts.EvidenceItem{}, errors.New("EVIDENCE_NOT_FOUND")
	}
	return value.item, nil
}

func (s *Store) Collect(ctx context.Context, workspace string, now time.Time) error { return nil }

func (s *Store) Close(ctx context.Context) error { return nil }
