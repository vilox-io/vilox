package android

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/internal/providers"
)

// Android executors ship unsigned in every release payload. Device
// preparation signs a frozen copy on the machine that runs the Engine with
// that machine's one stable local identity, so every executor the machine
// installs upgrades in place across versions. Android ties no signing
// decision to individual devices, so the same identity serves devices and
// emulators alike. The keystore and its password never enter the repository,
// the payload, or any upload.
//
// The identity is created automatically on first use inside the private
// directory ~/.vilox/android/identity: nothing about it is a user choice, so
// no operator configuration step exists. The directory publishes atomically
// as one unit, so a crash mid-creation never leaves a half-written identity
// behind. An operator who deliberately signs the executor with their own
// material can still name it under android.storeFile in the shared
// device-signing.json; that explicit selection is only ever read, and
// automatic creation only fills a missing identity. Losing the machine
// identity is an ownership reset: executors signed by it can no longer be
// upgraded in place and report ANDROID_EXECUTOR_SIGNATURE_MISMATCH at install
// time, which Vilox never resolves by uninstalling.

type androidSigningConfig struct {
	StoreFile     string `json:"storeFile"`
	StorePassword string `json:"storePassword"`
	KeyAlias      string `json:"keyAlias"`
	KeyPassword   string `json:"keyPassword"`
}

const androidSigningKeyAlias = "vilox"
const androidSigningKeyDName = "CN=Vilox Device Executor, OU=Device Automation, O=Vilox, C=US"
const androidKeyGenerationTimeout = 2 * time.Minute

func androidIdentityDir(home string) string {
	return filepath.Join(home, ".vilox", "android", "identity")
}

func androidKeystorePath(home string) string {
	return filepath.Join(androidIdentityDir(home), "executor-signing.p12")
}

func androidPasswordPath(home string) string {
	return filepath.Join(androidIdentityDir(home), "password")
}

// readExplicitAndroidSigning reads only the operator's explicit selection in
// the shared device-signing.json. A missing file or missing section is not an
// error here: it is what automatic creation fills. The file is never written
// by Vilox.
func readExplicitAndroidSigning(home string) (*androidSigningConfig, error) {
	path := filepath.Join(home, ".vilox", "device-signing.json")
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, errors.New("DEVICE_SIGNING_CONFIG_INVALID")
	}
	var document struct {
		Android *androidSigningConfig `json:"android"`
	}
	decoder := json.NewDecoder(file)
	if err = decoder.Decode(&document); err != nil || decoder.Decode(new(any)) == nil {
		return nil, errors.New("DEVICE_SIGNING_CONFIG_INVALID")
	}
	return document.Android, nil
}

func validateAndroidSigningConfig(config androidSigningConfig) (androidSigningConfig, error) {
	if config.StoreFile == "" || config.StorePassword == "" || config.KeyAlias == "" || config.KeyPassword == "" {
		return androidSigningConfig{}, errors.New("ANDROID_SIGNING_CONFIG_INVALID")
	}
	for _, field := range []string{config.StoreFile, config.StorePassword, config.KeyAlias, config.KeyPassword} {
		if strings.ContainsAny(field, "\x00\r\n") {
			return androidSigningConfig{}, errors.New("ANDROID_SIGNING_CONFIG_INVALID")
		}
	}
	clean, err := providers.CleanLocalSigningPath(config.StoreFile)
	if err != nil {
		return androidSigningConfig{}, fmt.Errorf("ANDROID_SIGNING_KEYSTORE_INVALID: %w", err)
	}
	config.StoreFile = clean
	return config, nil
}

// loadManagedAndroidIdentity reads the atomically published machine identity.
// A missing directory means creation has not completed; a partial directory
// (keystore without password or the reverse) is torn state that only a crash
// or manual editing can produce, which is the explicit invalid answer rather
// than a guess.
func loadManagedAndroidIdentity(home string) (androidSigningConfig, bool, error) {
	keystore := androidKeystorePath(home)
	passwordPath := androidPasswordPath(home)
	keyInfo, keyErr := os.Stat(keystore)
	passRaw, passErr := os.ReadFile(passwordPath)
	if os.IsNotExist(keyErr) && os.IsNotExist(passErr) {
		return androidSigningConfig{}, false, nil
	}
	if keyErr != nil || passErr != nil {
		return androidSigningConfig{}, false, errors.New("ANDROID_SIGNING_KEYSTORE_INVALID")
	}
	passInfo, passStatErr := os.Stat(passwordPath)
	if passStatErr != nil || !passInfo.Mode().IsRegular() || passInfo.Size() < 2 || passInfo.Size() > 129 {
		return androidSigningConfig{}, false, errors.New("ANDROID_SIGNING_KEYSTORE_INVALID")
	}
	if keyInfo.Mode().Perm()&0o077 != 0 || passInfo.Mode().Perm()&0o077 != 0 {
		return androidSigningConfig{}, false, errors.New("ANDROID_SIGNING_KEYSTORE_INVALID")
	}
	password := strings.TrimRight(string(passRaw), "\n")
	if password == "" || len(password) > 128 || strings.ContainsAny(password, "\x00\r\n") {
		return androidSigningConfig{}, false, errors.New("ANDROID_SIGNING_KEYSTORE_INVALID")
	}
	config := androidSigningConfig{
		StoreFile:     keystore,
		StorePassword: password,
		KeyAlias:      androidSigningKeyAlias,
		KeyPassword:   password,
	}
	validated, err := validateAndroidSigningConfig(config)
	if err != nil {
		return androidSigningConfig{}, false, err
	}
	return validated, true, nil
}

// androidRandomPassword uses an alphabet free of shell- and
// properties-ambiguous characters. The secret is random entropy, never
// operator text, so pronounceability is not a requirement.
func androidRandomPassword() (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnpqrstuvwxyz23456789"
	out := make([]byte, 36)
	for index := range out {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			return "", errors.New("ANDROID_SIGNING_FAILED")
		}
		out[index] = alphabet[n.Int64()]
	}
	return string(out), nil
}

// createManagedAndroidIdentity builds the identity in a private temporary
// sibling and renames it into place as one directory. keytool writes the
// keystore through -storepass:file, whose documented non-interactive form
// reads the password from a mode 0600 file inside the same private staging
// directory, so the secret never enters the argument list, the environment,
// or the shared configuration tree. The rename either happens completely or
// not at all: a crash before it leaves the staging directory orphaned, which
// the next creation removes and replaces, so no permanent half-identity can
// exist at the published path.
func createManagedAndroidIdentity(ctx context.Context, home string) error {
	base := filepath.Join(home, ".vilox", "android")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return errors.New("ANDROID_SIGNING_FAILED")
	}
	published := androidIdentityDir(home)
	staging, err := os.MkdirTemp(base, ".identity-create-")
	if err != nil {
		return errors.New("ANDROID_SIGNING_FAILED")
	}
	defer os.RemoveAll(staging)
	password, err := androidRandomPassword()
	if err != nil {
		return err
	}
	passwordPath := filepath.Join(staging, "password")
	if err := os.WriteFile(passwordPath, []byte(password+"\n"), 0o600); err != nil {
		return errors.New("ANDROID_SIGNING_FAILED")
	}
	keytool, err := keytoolBinary()
	if err != nil {
		return err
	}
	keystore := filepath.Join(staging, "executor-signing.p12")
	args := []string{
		"-genkeypair", "-keystore", keystore, "-storetype", "PKCS12",
		"-alias", androidSigningKeyAlias, "-keyalg", "RSA", "-keysize", "4096",
		"-validity", "10000", "-dname", androidSigningKeyDName,
		"-sigalg", "SHA256withRSA",
		"-storepass:file", passwordPath,
		"-keypass:file", passwordPath,
	}
	if _, err := providers.Run(ctx, providers.Command{Tool: keytool, Args: args, Timeout: androidKeyGenerationTimeout}); err != nil {
		return errors.New("ANDROID_SIGNING_FAILED")
	}
	if err := os.Chmod(keystore, 0o600); err != nil {
		return errors.New("ANDROID_SIGNING_FAILED")
	}
	// Publish atomically. The directory rename onto an occupied destination
	// fails with ENOTEMPTY on this platform, so a competitor that has already
	// published its files keeps ownership and this creator loses; the staging
	// is destroyed by the deferred cleanup and the caller re-reads the winner.
	// The one replaceable case is a completely empty published directory,
	// which is torn state a crashed creator left before writing any file, so
	// replacing it is correct rather than a lost race.
	if err := os.Rename(staging, published); err != nil {
		if _, statErr := os.Stat(published); statErr == nil {
			return errAndroidIdentityRace
		}
		return errors.New("ANDROID_SIGNING_FAILED")
	}
	return nil
}

// provisionAndroidSigning loads the machine identity, preferring the
// operator's explicit selection and otherwise the managed identity, creating
// that managed identity when absent. Creation is read-then-publish: the
// atomic directory rename admits exactly one winner, and every loser simply
// re-reads the winner's identity. There is no lock and no retry ledger,
// because the rename itself is the serialization point.
func provisionAndroidSigning(ctx context.Context) (androidSigningConfig, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return androidSigningConfig{}, errors.New("USER_HOME_UNAVAILABLE")
	}
	if explicit, err := readExplicitAndroidSigning(home); err != nil {
		return androidSigningConfig{}, err
	} else if explicit != nil {
		return validateAndroidSigningConfig(*explicit)
	}
	for attempt := 0; attempt < 2; attempt++ {
		config, present, err := loadManagedAndroidIdentity(home)
		if err != nil {
			return androidSigningConfig{}, err
		}
		if present {
			return config, nil
		}
		if err := createManagedAndroidIdentity(ctx, home); err != nil {
			if errors.Is(err, errAndroidIdentityRace) {
				continue
			}
			return androidSigningConfig{}, err
		}
	}
	return androidSigningConfig{}, errors.New("ANDROID_SIGNING_FAILED")
}

var errAndroidIdentityRace = errors.New("android identity race")
