package harmonysign

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/localipc"
)

var errInvalidConfig = errors.New("HARMONY_AUTOSIGN_EXISTING_CONFIG_INVALID")

type signingConfig struct {
	path     string
	document map[string]any
	harmony  map[string]any
}

func readSigningConfig(root string) (signingConfig, error) {
	config := signingConfig{
		path:     filepath.Join(filepath.Dir(root), "device-signing.json"),
		document: map[string]any{},
	}
	raw, err := os.ReadFile(config.path)
	if err == nil {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if !json.Valid(raw) || decoder.Decode(&config.document) != nil || config.document == nil {
			return signingConfig{}, errInvalidConfig
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return signingConfig{}, err
	}
	config.harmony, err = configObject(config.document, "harmony")
	return config, err
}

func configObject(parent map[string]any, key string) (map[string]any, error) {
	if parent[key] == nil {
		parent[key] = map[string]any{}
	}
	object, ok := parent[key].(map[string]any)
	if !ok {
		return nil, errInvalidConfig
	}
	return object, nil
}

func (c signingConfig) store() string {
	path, _ := c.harmony["storeFile"].(string)
	if strings.HasPrefix(path, "~/") {
		path = filepath.Join(filepath.Dir(filepath.Dir(c.path)), path[2:])
	}
	if path == "" {
		return ""
	}
	return filepath.Clean(path)
}

// A user may upgrade while A's only password is in the global selection,
// then run setup for B first. Preserve A before replacing that selection.
// Imported identities live elsewhere and must never be adopted.
func (c signingConfig) preserveLegacy(root string) error {
	store := c.store()
	dir := filepath.Dir(store)
	if filepath.Dir(dir) != root || filepath.Base(store) != storeName {
		return nil
	}
	if err := localipc.SecureDir(dir); err != nil {
		return err
	}
	password, _ := c.harmony["storePassword"].(string)
	_, err := loadIdentity(store, password)
	return err
}

// The Device reader applies one certificate to every active profile. Keep
// other stores' profile maps out of that selection, including on A -> B -> A.
func (c signingConfig) selectProfiles(store string) (map[string]any, error) {
	profiles, err := configObject(c.harmony, "profiles")
	if err != nil {
		return nil, err
	}
	if previous := c.store(); previous != "" && previous != store {
		saved, err := configObject(c.harmony, "profilesByStore")
		if err != nil {
			return nil, err
		}
		if len(profiles) != 0 {
			saved[previous] = profiles
		}
		profiles, err = configObject(saved, store)
		if err != nil {
			return nil, err
		}
		delete(saved, store)
	}
	// Device decodes the entire active map as map[string]string.
	for _, path := range profiles {
		if _, ok := path.(string); !ok {
			return nil, errInvalidConfig
		}
	}
	return profiles, nil
}

func writeSigningConfig(ctx context.Context, root string, id signingIdentity, bundle, certPath, profilePath string) error {
	config, err := readSigningConfig(root)
	if err != nil {
		return err
	}
	if config.store() != id.store {
		if err := config.preserveLegacy(root); err != nil {
			return err
		}
	}
	profiles, err := config.selectProfiles(id.store)
	if err != nil {
		return err
	}
	profiles[bundle] = profilePath
	harmony := config.harmony
	harmony["storeFile"] = id.store
	// A reused legacy password can look identical to a DevEco encrypted value.
	harmony["passwordSource"] = "vilox"
	harmony["storePassword"] = id.password
	harmony["keyAlias"] = keyAlias
	harmony["keyPassword"] = id.password
	harmony["certPath"] = certPath
	harmony["signAlg"] = keyAlgorithm
	harmony["profiles"] = profiles
	raw, err := json.MarshalIndent(config.document, "", "  ")
	if err != nil {
		return err
	}
	if len(raw) > 1<<20 {
		return errInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return writePrivate(config.path, raw)
}
