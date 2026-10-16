package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
)

// A private receipt binds the process to the pre-spawn owner, never a reusable PID alone.
type workerLifetime struct {
	WorkerID  string `json:"workerId"`
	OwnerPID  int    `json:"ownerPid"`
	PID       int    `json:"pid"`
	TokenHash string `json:"tokenHash"`
	State     string `json:"state"`
	Admin     string `json:"admin,omitempty"`
	Proxy     string `json:"proxy,omitempty"`
	file      string
}

func newWorkerLifetime(token string) (*workerLifetime, error) {
	id, filename := os.Getenv("VILOX_NETWORK_WORKER_ID"), os.Getenv("VILOX_NETWORK_LIFECYCLE")
	owner, err := strconv.Atoi(os.Getenv("VILOX_NETWORK_OWNER_PID"))
	if err != nil || owner < 1 || !regexp.MustCompile(`^network_[a-f0-9]{32}$`).MatchString(id) || !filepath.IsAbs(filename) || filepath.Base(filename) != id+".json" {
		return nil, fmt.Errorf("network worker lifecycle identity is required")
	}
	digest := sha256.Sum256([]byte(token))
	life := &workerLifetime{WorkerID: id, OwnerPID: owner, PID: os.Getpid(), TokenHash: hex.EncodeToString(digest[:]), State: "starting", file: filename}
	// Refuse an existing lifecycle file; a worker identity may never be reused.
	file, err := os.OpenFile(filename, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	err = json.NewEncoder(file).Encode(life)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	return life, err
}
func (life *workerLifetime) save(state string) error {
	life.State = state
	file, err := os.CreateTemp(filepath.Dir(life.file), ".lifecycle-")
	if err != nil {
		return err
	}
	name := file.Name()
	defer os.Remove(name)
	err = file.Chmod(0600)
	if err == nil {
		err = json.NewEncoder(file).Encode(life)
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(name, life.file); err != nil {
		return err
	}
	directory, err := os.Open(filepath.Dir(life.file))
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}
