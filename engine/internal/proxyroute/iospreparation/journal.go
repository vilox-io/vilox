package iospreparation

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type journal struct {
	Version int               `json:"version"`
	Active  map[string]string `json:"active"`
	Records map[string]Record `json:"records"`
}

func randomID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return "iosprep_" + hex.EncodeToString(b[:])
}
func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func readJournal(path string) (journal, error) {
	j := journal{Version: 1, Active: map[string]string{}, Records: map[string]Record{}}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return j, nil
	}
	if err != nil {
		return j, err
	}
	if err = json.Unmarshal(b, &j); err != nil {
		return j, err
	}
	if j.Version != 1 || j.Active == nil || j.Records == nil {
		return j, ErrInvalid
	}
	for id, r := range j.Records {
		if id != r.Plan.ID || r.Plan.Hash == "" || r.Plan.Hash != PlanHash(r.Plan) || r.Plan.BindingHash != BindingHash(r.Plan.Binding) {
			return j, ErrInvalid
		}
	}
	return j, nil
}

// The pre-dispatch state is fsynced before calling the platform. A failed
// post-dispatch save leaves applying/restoring durable and therefore fenced.
func saveJournal(path string, j journal) error {
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".iosprep-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

func resourceKey(p Plan) string {
	if p.Scope == "shared-mac-host" {
		return "host-proxy"
	}
	return "physical:" + p.Binding.DeviceID
}

func journalPath(root, host string) string {
	return filepath.Join(root, hashBytes([]byte(host))+".json")
}

func prepareRoot(root string) error {
	if !filepath.IsAbs(root) {
		return fmt.Errorf("%w: globally shared absolute lease directory required", ErrInvalid)
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	fi, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("%w: lease directory must be private", ErrInvalid)
	}
	return nil
}
