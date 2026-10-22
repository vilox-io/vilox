package privacy

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"io"
	"strings"
	"sync"
)

var ErrKeyNotFound = errors.New("key not found")

type KeyStore interface {
	Get(string) ([]byte, error)
	Set(string, []byte) error
	Delete(string) error
}
type MemoryKeys struct {
	mu   sync.Mutex
	keys map[string][]byte
}

func NewMemoryKeys() *MemoryKeys { return &MemoryKeys{keys: map[string][]byte{}} }
func (m *MemoryKeys) Get(k string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.keys[k]
	if !ok {
		return nil, ErrKeyNotFound
	}
	return append([]byte{}, b...), nil
}
func (m *MemoryKeys) Set(k string, b []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.keys[k] = append([]byte{}, b...)
	return nil
}

type Privacy struct {
	Keys           KeyStore
	mu             sync.RWMutex
	workspaceKnown map[string]map[string]string
	keyLocks       sync.Map
}

func New(keys KeyStore) *Privacy {
	return &Privacy{Keys: keys, workspaceKnown: map[string]map[string]string{}}
}
func (p *Privacy) WorkspaceKey(workspace string) ([]byte, error) {
	lockValue, _ := p.keyLocks.LoadOrStore(workspace, &sync.Mutex{})
	lock := lockValue.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()
	name := "workspace/" + workspace
	k, e := p.Keys.Get(name)
	if e == nil {
		if len(k) != 32 {
			return nil, errors.New("invalid workspace encryption key")
		}
		return k, nil
	}
	if !errors.Is(e, ErrKeyNotFound) {
		return nil, e
	}
	k = make([]byte, 32)
	if _, e = rand.Read(k); e != nil {
		return nil, e
	}
	if e = p.Keys.Set(name, k); e != nil {
		return nil, e
	}
	return k, nil
}

// Credential reads a named Keychain credential without warming any global
// redaction state. Persisted/user data always uses a workspace Context.
func (p *Privacy) Credential(ref string) ([]byte, error) {
	if !ValidSecretRef(ref) {
		return nil, errors.New("only keychain:vilox references are accepted")
	}
	raw, err := p.Keys.Get("secret/" + strings.TrimPrefix(ref, "keychain:vilox/"))
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || len(raw) > 64<<10 {
		return nil, errors.New("credential unavailable")
	}
	return raw, nil
}
func Encrypt(key, plain, aad []byte) ([]byte, error) {
	b, e := aes.NewCipher(key)
	if e != nil {
		return nil, e
	}
	g, e := cipher.NewGCM(b)
	if e != nil {
		return nil, e
	}
	n := make([]byte, g.NonceSize())
	if _, e = io.ReadFull(rand.Reader, n); e != nil {
		return nil, e
	}
	return g.Seal(n, n, plain, aad), nil
}
func Decrypt(key, sealed, aad []byte) ([]byte, error) {
	b, e := aes.NewCipher(key)
	if e != nil {
		return nil, e
	}
	g, e := cipher.NewGCM(b)
	if e != nil {
		return nil, e
	}
	if len(sealed) < g.NonceSize() {
		return nil, errors.New("invalid encrypted object")
	}
	return g.Open(nil, sealed[:g.NonceSize()], sealed[g.NonceSize():], aad)
}
func Hash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

type Rect struct{ X0, Y0, X1, Y1 int }

// Mask only certifies these known rectangles. Nonatomic captures never certify absence of PII.
func Mask(raw []byte, before, after []Rect) ([]byte, string, error) {
	a, _ := json.Marshal(before)
	b, _ := json.Marshal(after)
	if !bytes.Equal(a, b) {
		return raw, "mask_unreliable", nil
	}
	config, _, configErr := image.DecodeConfig(bytes.NewReader(raw))
	if configErr != nil || config.Width <= 0 || config.Height <= 0 || config.Width > 8192 || config.Height > 8192 || int64(config.Width)*int64(config.Height) > 16777216 {
		return raw, "mask_unreliable", errors.New("image dimensions exceed capture budget")
	}
	img, _, e := image.Decode(bytes.NewReader(raw))
	if e != nil {
		return raw, "mask_unreliable", e
	}
	var encoded image.Image = img
	var dst *image.RGBA
	if len(before) > 0 {
		dst = image.NewRGBA(img.Bounds())
		draw.Draw(dst, img.Bounds(), img, img.Bounds().Min, draw.Src)
		encoded = dst
	}
	for _, r := range before {
		if r.X0 < 0 || r.Y0 < 0 || r.X1 < r.X0 || r.Y1 < r.Y0 || r.X1 > img.Bounds().Max.X || r.Y1 > img.Bounds().Max.Y {
			return raw, "mask_unreliable", fmt.Errorf("invalid mask bounds")
		}
		draw.Draw(dst, image.Rect(r.X0, r.Y0, r.X1, r.Y1), image.NewUniform(color.Black), image.Point{}, draw.Src)
	}
	var out bytes.Buffer
	// Captures are latency-sensitive and remain lossless. Decoding and
	// re-encoding also keeps untrusted source metadata out of evidence.
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	e = encoder.Encode(&out, encoded)
	return out.Bytes(), "masked", e
}

func (m *MemoryKeys) Delete(k string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.keys, k)
	return nil
}
