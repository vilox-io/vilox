package harmonysign

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/vilox-io/vilox/engine/internal/localipc"
)

const storeName = "vilox-debug.p12"

// Keep one lock inode across atomic replacements of the cache and config.
// Like runtimecontrol, wait only on lock contention so Ctrl-C cancels a waiter.
func lockSetup(ctx context.Context, root string) (*os.File, error) {
	if err := localipc.SecureDir(root); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(root, ".setup.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	for {
		if err = ctx.Err(); err != nil {
			break
		}
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return lock, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(25 * time.Millisecond):
		}
	}
	lock.Close()
	return nil, err
}

func writePrivate(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".signing-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

type signingIdentity struct {
	store     string
	password  string
	publicKey []byte
}

func (id signingIdentity) passwordPath() string {
	return filepath.Join(filepath.Dir(id.store), "password")
}

// Older releases used a flat account directory. Keep its exact filename
// and adopt a password only after decoding that store with it.
func loadIdentity(store, legacyPassword string) (signingIdentity, error) {
	id := signingIdentity{store: store}
	if err := privateFile(store); err != nil {
		return signingIdentity{}, err
	}
	err := privateFile(id.passwordPath())
	migrate := errors.Is(err, os.ErrNotExist)
	if migrate {
		id.password = legacyPassword
	} else {
		if err != nil {
			return signingIdentity{}, err
		}
		raw, err := os.ReadFile(id.passwordPath())
		if err != nil {
			return signingIdentity{}, err
		}
		id.password = strings.TrimSuffix(string(raw), "\n")
	}
	if id.password == "" || strings.ContainsAny(id.password, "\r\n\x00") {
		return signingIdentity{}, errors.New("HARMONY_AUTOSIGN_KEYSTORE_PASSWORD_UNKNOWN")
	}
	id.publicKey, err = keystorePublicKey(id.store, id.password)
	if err != nil {
		return signingIdentity{}, err
	}
	if migrate {
		if err := writePrivate(id.passwordPath(), []byte(id.password+"\n")); err != nil {
			return signingIdentity{}, err
		}
	}
	return id, nil
}

func privateFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("HARMONY_AUTOSIGN_IDENTITY_INVALID")
	}
	if info.Mode().Perm() != 0600 {
		return os.Chmod(path, 0600)
	}
	return nil
}

func ensureIdentity(ctx context.Context, keytool, root, account string) (signingIdentity, error) {
	if account == "" || account == "." || account == ".." {
		return signingIdentity{}, errors.New("HARMONY_AUTOSIGN_ACCOUNT_INVALID")
	}
	// Match the old filename mapping only when looking up an existing flat
	// store. Escape new names so e.g. a+b and a_b keep distinct identities.
	legacyName := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			return r
		}
		return '_'
	}, account)
	legacy := filepath.Join(root, legacyName, storeName)
	if _, err := os.Lstat(legacy); err == nil {
		if err := localipc.SecureDir(filepath.Dir(legacy)); err != nil {
			return signingIdentity{}, err
		}
		config, err := readSigningConfig(root)
		if err != nil {
			return signingIdentity{}, err
		}
		var password string
		if config.store() == legacy {
			password, _ = config.harmony["storePassword"].(string)
		}
		return loadIdentity(legacy, password)
	} else if !errors.Is(err, os.ErrNotExist) {
		return signingIdentity{}, err
	}

	dir := filepath.Join(root, url.PathEscape(account))
	if err := localipc.SecureDir(dir); err != nil {
		return signingIdentity{}, err
	}
	published := filepath.Join(dir, "identity")
	store := filepath.Join(published, storeName)
	if _, err := os.Lstat(published); err == nil {
		if err := localipc.SecureDir(published); err != nil {
			return signingIdentity{}, err
		}
		return loadIdentity(store, "")
	} else if !errors.Is(err, os.ErrNotExist) {
		return signingIdentity{}, err
	}

	// keytool operates only on a private, unpublished sibling. A single rename
	// makes both files reusable before the first CSR or issuance request.
	stage, err := os.MkdirTemp(dir, ".identity-*")
	if err != nil {
		return signingIdentity{}, err
	}
	defer os.RemoveAll(stage)
	password, err := randomPassword()
	if err != nil {
		return signingIdentity{}, err
	}
	candidate := signingIdentity{store: filepath.Join(stage, storeName)}
	if err := writePrivate(candidate.passwordPath(), []byte(password+"\n")); err != nil {
		return signingIdentity{}, err
	}
	if err := generateKeypair(ctx, keytool, candidate.store, candidate.passwordPath()); err != nil {
		return signingIdentity{}, err
	}
	id, err := loadIdentity(candidate.store, "")
	if err != nil {
		return signingIdentity{}, err
	}
	if err := os.Rename(stage, published); err != nil {
		return signingIdentity{}, err
	}
	id.store = store
	return id, nil
}
