package privacy

import (
	"bytes"
	"dev.vilox/engine/internal/contracts"
	"errors"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestEncryptionAndExactKnownSecretRedaction(t *testing.T) {
	keys := NewMemoryKeys()
	p := New(keys)
	if err := keys.Set("secret/fixture", []byte(`a"b\\c`)); err != nil {
		t.Fatal(err)
	}
	pc, err := p.ForWorkspace(contracts.Workspace{WorkspaceID: "one", Policy: map[string]any{"secretRefs": []any{"keychain:vilox/fixture"}}})
	if err != nil {
		t.Fatal(err)
	}
	value := pc.RedactValue(map[string]any{"secret": `prefix a"b\\c suffix`}).(map[string]any)
	if value["secret"] != `prefix [redacted] suffix` {
		t.Fatal(value)
	}
	key, e := p.WorkspaceKey("one")
	if e != nil {
		t.Fatal(e)
	}
	sealed, e := Encrypt(key, []byte("secret"), []byte("one:screenshot"))
	if e != nil || bytes.Contains(sealed, []byte("secret")) {
		t.Fatal(e)
	}
	plain, e := Decrypt(key, sealed, []byte("one:screenshot"))
	if e != nil || string(plain) != "secret" {
		t.Fatal(e)
	}
	if _, e = Decrypt(key, sealed, []byte("two:screenshot")); e == nil {
		t.Fatal("AAD workspace escaped")
	}
}

type deniedKeys struct{}

func (deniedKeys) Get(string) ([]byte, error) { return nil, errors.New("access denied") }
func (deniedKeys) Set(string, []byte) error   { panic("must never overwrite a denied existing key") }
func TestDeniedKeyDoesNotGenerateReplacement(t *testing.T) {
	if _, e := New(deniedKeys{}).WorkspaceKey("w"); e == nil {
		t.Fatal("denied key bypassed")
	}
}
func TestMaskSandwichFailClosed(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 40, 40))
	for y := 0; y < 40; y++ {
		for x := 0; x < 40; x++ {
			img.Set(x, y, color.White)
		}
	}
	var raw bytes.Buffer
	png.Encode(&raw, img)
	rects := []Rect{{2, 2, 10, 10}}
	masked, status, e := Mask(raw.Bytes(), rects, rects)
	if e != nil || status != "masked" {
		t.Fatal(e, status)
	}
	decoded, _, e := image.Decode(bytes.NewReader(masked))
	if e != nil {
		t.Fatal(e)
	}
	r, g, b, _ := decoded.At(3, 3).RGBA()
	if r != 0 || g != 0 || b != 0 {
		t.Fatal("known rect not masked")
	}
	_, status, e = Mask(raw.Bytes(), rects, []Rect{})
	if e != nil || status != "mask_unreliable" {
		t.Fatal(status, e)
	}
}

func (deniedKeys) Delete(string) error { return errors.New("access denied") }
