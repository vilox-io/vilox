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

func deviceSigningDocument(out any) error {
	home, err := userHome()
	if err != nil {
		return err
	}
	return readJSONFile(filepath.Join(home, ".vilox", "device-signing.json"), 1<<20, out)
}

// HarmonySigningConfig selects the operator's local HarmonyOS debug signing
// material: the DevEco-generated certificate chain and keystore passwords.
// The keystore itself and its passwords never enter the repository, the
// payload, or any upload; this file is mode 0600 user-local material exactly
// like the DevEco build profile it replaces at runtime.
type HarmonySigningConfig struct {
	StoreFile     string `json:"storeFile"`
	StorePassword string `json:"storePassword"`
	KeyAlias      string `json:"keyAlias"`
	KeyPassword   string `json:"keyPassword"`
	CertPath      string `json:"certPath"`
	Profile       string `json:"profile"`
	SignAlg       string `json:"signAlg"`
	MaterialDir   string `json:"materialDir"`
}

const harmonyExecutorBundle = "dev.vilox.mobile"

// Auto-signing shares a keystore, but each profile authorizes one bundle.
func loadSharedHarmonySigningConfig(bundle string) (HarmonySigningConfig, error) {
	var document struct {
		Harmony struct {
			HarmonySigningConfig
			Profiles map[string]string `json:"profiles"`
		} `json:"harmony"`
	}
	if err := deviceSigningDocument(&document); errors.Is(err, os.ErrNotExist) {
		return HarmonySigningConfig{}, errors.New("HARMONY_SIGNING_CONFIG_REQUIRED")
	} else if err != nil {
		return HarmonySigningConfig{}, err
	}
	config := document.Harmony.HarmonySigningConfig
	config.Profile = document.Harmony.Profiles[bundle]
	if config.Profile == "" && bundle != harmonyExecutorBundle {
		return HarmonySigningConfig{}, errors.New("HARMONY_SIGNING_PROFILE_NOT_CONFIGURED")
	}
	return validateHarmonySigningMaterial(&config)
}

func LoadHarmonyExecutorSigningConfig() (HarmonySigningConfig, error) {
	path, err := harmonyExecutorSigningPath()
	if err != nil {
		return HarmonySigningConfig{}, err
	}
	var config HarmonySigningConfig
	if err := readJSONFile(path, 1<<20, &config); errors.Is(err, os.ErrNotExist) {
		return loadSharedHarmonySigningConfig(harmonyExecutorBundle)
	} else if err != nil {
		return HarmonySigningConfig{}, err
	}
	return validateHarmonySigningMaterial(&config)
}

func ValidateHarmonyExecutorSigningConfig(config HarmonySigningConfig) (HarmonySigningConfig, error) {
	return validateHarmonySigningMaterial(&config)
}

func saveHarmonySigningConfig(path, tempPattern string, config HarmonySigningConfig) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), tempPattern)
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := file.Chmod(0600); err != nil {
		file.Close()
		return err
	}
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func SaveHarmonyExecutorSigningConfig(config HarmonySigningConfig) error {
	path, err := harmonyExecutorSigningPath()
	if err != nil {
		return err
	}
	return saveHarmonySigningConfig(path, ".harmony-runner-signing-*", config)
}

func validateHarmonySigningBundle(bundle string) error {
	if bundle == harmonyExecutorBundle || !ValidAppID(bundle) {
		return errors.New("HARMONY_SIGNING_BUNDLE_INVALID")
	}
	return nil
}

func harmonyAppSigningPath(bundle string) (string, error) {
	if err := validateHarmonySigningBundle(bundle); err != nil {
		return "", err
	}
	home, err := userHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".vilox", "harmony-signing", bundle+".json"), nil
}

// ValidateHarmonyAppSigningConfig validates one application bundle's complete
// signing identity before importing its bundle-specific document.
func ValidateHarmonyAppSigningConfig(bundle string, config HarmonySigningConfig) (HarmonySigningConfig, error) {
	if err := validateHarmonySigningBundle(bundle); err != nil {
		return HarmonySigningConfig{}, err
	}
	return validateHarmonySigningMaterial(&config)
}

// LoadHarmonyAppSigningConfig prefers the identity imported for this bundle.
func LoadHarmonyAppSigningConfig(bundle string) (HarmonySigningConfig, error) {
	path, err := harmonyAppSigningPath(bundle)
	if err != nil {
		return HarmonySigningConfig{}, err
	}
	var config HarmonySigningConfig
	if err := readJSONFile(path, 1<<20, &config); errors.Is(err, os.ErrNotExist) {
		return loadSharedHarmonySigningConfig(bundle)
	} else if err != nil {
		return HarmonySigningConfig{}, err
	}
	return ValidateHarmonyAppSigningConfig(bundle, config)
}

func SaveHarmonyAppSigningConfig(bundle string, config HarmonySigningConfig) error {
	path, err := harmonyAppSigningPath(bundle)
	if err != nil {
		return err
	}
	return saveHarmonySigningConfig(path, ".harmony-app-signing-*", config)
}

func harmonyExecutorSigningPath() (string, error) {
	home, err := userHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".vilox", "harmony-runner-signing.json"), nil
}

func validateHarmonySigningMaterial(config *HarmonySigningConfig) (HarmonySigningConfig, error) {
	if config == nil || config.Profile == "" || config.StoreFile == "" || config.StorePassword == "" || config.KeyAlias == "" ||
		config.KeyPassword == "" || config.CertPath == "" {
		return HarmonySigningConfig{}, errors.New("HARMONY_SIGNING_CONFIG_REQUIRED")
	}
	for _, field := range []string{config.StoreFile, config.StorePassword, config.KeyAlias, config.KeyPassword, config.CertPath} {
		if strings.ContainsAny(field, "\x00\r\n") {
			return HarmonySigningConfig{}, errors.New("HARMONY_SIGNING_CONFIG_INVALID")
		}
	}
	if strings.ContainsAny(config.Profile, "\x00\r\n") {
		return HarmonySigningConfig{}, errors.New("HARMONY_SIGNING_CONFIG_INVALID")
	}
	var err error
	if config.StoreFile, err = CleanLocalSigningPath(config.StoreFile); err != nil {
		return HarmonySigningConfig{}, fmt.Errorf("HARMONY_SIGNING_KEYSTORE_INVALID: %w", err)
	}
	if config.MaterialDir == "" {
		if material, materialErr := CleanLocalSigningDir(filepath.Join(filepath.Dir(config.StoreFile), "material")); materialErr == nil {
			config.MaterialDir = material
		}
	}
	if config.CertPath, err = CleanLocalSigningPath(config.CertPath); err != nil {
		return HarmonySigningConfig{}, fmt.Errorf("HARMONY_SIGNING_CERT_INVALID: %w", err)
	}
	if config.Profile, err = CleanLocalSigningPath(config.Profile); err != nil {
		return HarmonySigningConfig{}, fmt.Errorf("HARMONY_SIGNING_PROFILE_INVALID: %w", err)
	}
	if config.SignAlg == "" {
		config.SignAlg = "SHA256withECDSA"
	}
	switch config.SignAlg {
	case "SHA256withECDSA", "SHA384withECDSA", "SHA256withRSA", "SHA384withRSA":
	default:
		return HarmonySigningConfig{}, errors.New("HARMONY_SIGNING_ALGORITHM_INVALID")
	}
	if config.MaterialDir != "" {
		var err error
		if config.MaterialDir, err = CleanLocalSigningDir(config.MaterialDir); err != nil {
			return HarmonySigningConfig{}, errors.New("HARMONY_SIGNING_MATERIAL_INVALID")
		}
	}
	return *config, nil
}

// CleanLocalSigningDir accepts an existing local directory. DevEco's signing
// material lives in a directory of small key fragments rather than one file.
func CleanLocalSigningDir(value string) (string, error) {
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
	if !info.IsDir() {
		return "", errors.New("DEVICE_SIGNING_PATH_NOT_DIRECTORY")
	}
	return clean, nil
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
	var document struct {
		IOS *IOSSigningConfig `json:"ios"`
	}
	if err := deviceSigningDocument(&document); errors.Is(err, os.ErrNotExist) {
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
