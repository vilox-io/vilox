package privacy

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// TestKeys is only constructed with the explicit fake-only host mode. Production has no file-key fallback.
type TestKeys struct {
	mu   sync.Mutex
	path string
	keys map[string][]byte
}

func NewTestKeys(root string) (*TestKeys, error) {
	p := filepath.Join(root, "fake-only-keys.json")
	m := &TestKeys{path: p, keys: map[string][]byte{}}
	raw, e := os.ReadFile(p)
	if e == nil {
		if e = json.Unmarshal(raw, &m.keys); e != nil {
			return nil, e
		}
	} else if !os.IsNotExist(e) {
		return nil, e
	}
	return m, nil
}
func (m *TestKeys) Get(k string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.keys[k]
	if !ok {
		return nil, ErrKeyNotFound
	}
	return append([]byte{}, v...), nil
}
func (m *TestKeys) Set(k string, b []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(b) == 0 {
		return errors.New("empty key")
	}
	m.keys[k] = append([]byte{}, b...)
	return m.save()
}
func (m *TestKeys) Delete(k string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.keys, k)
	return m.save()
}
func (m *TestKeys) save() error {
	raw, e := json.Marshal(m.keys)
	if e != nil {
		return e
	}
	tmp, e := os.CreateTemp(filepath.Dir(m.path), ".test-key-")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	if e = tmp.Chmod(0600); e == nil {
		_, e = tmp.Write(raw)
	}
	if e == nil {
		e = tmp.Sync()
	}
	ce := tmp.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	return os.Rename(tmp.Name(), m.path)
}
