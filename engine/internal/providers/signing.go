package providers

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// IOSSigningConfig selects the operator's local Apple development signing
// material. It contains no private key or password.
type IOSSigningConfig struct {
	Identity string `json:"identity"`
	Profile  string `json:"profile"`
}

func userHome() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("USER_HOME_UNAVAILABLE")
	}
	return home, nil
}

// CleanLocalSigningPath accepts an existing regular local file. Signing
// material is operator-selected host input, never workspace-controlled data.
func CleanLocalSigningPath(value string) (string, error) {
	if strings.TrimSpace(value) != value || value == "" || strings.ContainsRune(value, 0) {
		return "", errors.New("DEVICE_SIGNING_PATH_INVALID")
	}
	if strings.HasPrefix(value, "~/") {
		home, err := userHome()
		if err != nil {
			return "", err
		}
		value = filepath.Join(home, strings.TrimPrefix(value, "~/"))
	}
	if !filepath.IsAbs(value) {
		return "", errors.New("DEVICE_SIGNING_PATH_ABSOLUTE_REQUIRED")
	}
	clean := filepath.Clean(value)
	info, err := os.Stat(clean)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("DEVICE_SIGNING_PATH_NOT_REGULAR")
	}
	return clean, nil
}

func readJSONFile(path string, budget int64, out any) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > budget {
		return errors.New("DEVICE_SIGNING_CONFIG_INVALID")
	}
	decoder := json.NewDecoder(file)
	if err = decoder.Decode(out); err != nil || decoder.Decode(new(any)) == nil {
		return errors.New("DEVICE_SIGNING_CONFIG_INVALID")
	}
	return nil
}

// LoadIOSSigningConfig reads the only user-level iOS signing selection:
// ~/.vilox/device-signing.json {"ios":{"identity":...,"profile":...}}.
func LoadIOSSigningConfig() (IOSSigningConfig, error) {
	home, err := userHome()
	if err != nil {
		return IOSSigningConfig{}, err
	}
	path := filepath.Join(home, ".vilox", "device-signing.json")
	var document struct {
		IOS *IOSSigningConfig `json:"ios"`
	}
	if err = readJSONFile(path, 1<<20, &document); errors.Is(err, os.ErrNotExist) {
		return IOSSigningConfig{}, errors.New("IOS_SIGNING_CONFIG_REQUIRED")
	} else if err != nil {
		return IOSSigningConfig{}, err
	}
	if document.IOS == nil || document.IOS.Identity == "" || document.IOS.Profile == "" {
		return IOSSigningConfig{}, errors.New("IOS_SIGNING_CONFIG_REQUIRED")
	}
	if strings.ContainsAny(document.IOS.Identity, "\x00\r\n") {
		return IOSSigningConfig{}, errors.New("IOS_SIGNING_IDENTITY_INVALID")
	}
	profile, err := CleanLocalSigningPath(document.IOS.Profile)
	if err != nil {
		return IOSSigningConfig{}, fmt.Errorf("IOS_SIGNING_PROFILE_INVALID: %w", err)
	}
	return IOSSigningConfig{Identity: document.IOS.Identity, Profile: profile}, nil
}
