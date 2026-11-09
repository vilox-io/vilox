package iossimcapture

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/macho"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"time"

	"dev.vilox/engine/internal/providers"
)

// This is an independent source-retirement observation. It never supplies a
// missing original configure PID or changes that operation's unknown outcome.
type ControllerRetirementProof struct {
	HostBoot         string
	UID              int
	Executable       string
	BuildIdentity    string
	ObservedAt       string
	Scanned          int
	NoController     bool
	ExecutableSHA256 string
	ExecutableUUIDs  []string
	UUIDExclusions   []ControllerExecutableExclusion
}

// These are exclusion facts, not reconstructed identities for deleted files.
// The kernel executable UUID must differ from every signed Controller slice.
type ControllerExecutableExclusion struct {
	PID               int
	UID               int
	StartSeconds      uint64
	StartMicroseconds uint64
	StartAbsolute     uint64
	ExecutableUUID    string
	PathErrno         int
}

// Caller holds the singleton capture operation mutex and durable provider owner
// throughout retirement. No new managed writer can be admitted during this
// exact-executable process-set observation and the following stop/remove steps.
func (c Component) ObserveControllerRetired(ctx context.Context) (ControllerRetirementProof, error) {
	var proof ControllerRetirementProof
	if err := c.validate(ctx); err != nil {
		return proof, err
	}
	executable, err := filepath.EvalSymlinks(c.Executable)
	if err != nil {
		return proof, err
	}
	image, err := os.ReadFile(executable)
	if err != nil {
		return proof, err
	}
	uuids, err := controllerImageUUIDs(image)
	if err != nil {
		return proof, err
	}
	imageHash := sha256.Sum256(image)
	boot, err := providers.ReadHostRuntimeBoot()
	if err != nil {
		return proof, err
	}
	pids, err := controllerUIDProcesses()
	if err != nil {
		return proof, err
	}
	exclusions := make([]ControllerExecutableExclusion, 0)
	for _, pid := range pids {
		path, exclusion, readErr := observeControllerProcess(pid, uuids)
		if readErr != nil {
			return proof, readErr
		}
		if path == executable {
			return proof, errors.New("IOS_SIMULATOR_CAPTURE_CONFIGURE_PRODUCER_STILL_ACTIVE")
		}
		if exclusion != nil {
			exclusions = append(exclusions, *exclusion)
		}
	}
	// Bind the UUID set to the same unchanged, valid signed artifact throughout
	// the observation. The caller's operation mutex prevents managed launches.
	if err := c.validate(ctx); err != nil {
		return proof, err
	}
	finalImage, err := os.ReadFile(executable)
	if err != nil {
		return proof, err
	}
	if sha256.Sum256(finalImage) != imageHash {
		return proof, errors.New("IOS_SIMULATOR_CAPTURE_CONTROLLER_EXECUTABLE_CHANGED")
	}
	uuidStrings := make([]string, len(uuids))
	for i, uuid := range uuids {
		uuidStrings[i] = hex.EncodeToString(uuid[:])
	}
	return ControllerRetirementProof{HostBoot: boot, UID: os.Getuid(), Executable: executable, BuildIdentity: c.Identity, ObservedAt: time.Now().UTC().Format(time.RFC3339Nano), Scanned: len(pids), NoController: true, ExecutableSHA256: hex.EncodeToString(imageHash[:]), ExecutableUUIDs: uuidStrings, UUIDExclusions: exclusions}, nil
}

func controllerImageUUIDs(image []byte) ([][16]byte, error) {
	reader := bytes.NewReader(image)
	var files []*macho.File
	fat, err := macho.NewFatFile(reader)
	if errors.Is(err, macho.ErrNotFat) {
		file, err := macho.NewFile(reader)
		if err != nil {
			return nil, err
		}
		files = append(files, file)
	} else if err != nil {
		return nil, err
	} else {
		for _, arch := range fat.Arches {
			files = append(files, arch.File)
		}
	}
	uuids := make([][16]byte, 0, len(files))
	for _, file := range files {
		if file.Type != macho.TypeExec {
			return nil, errors.New("IOS_SIMULATOR_CAPTURE_CONTROLLER_UUID_UNCONFIRMED")
		}
		var uuid [16]byte
		found := false
		for _, load := range file.Loads {
			raw := load.Raw()
			if file.ByteOrder.Uint32(raw[:4]) != 0x1b { // LC_UUID, mach-o/loader.h.
				continue
			}
			if found || len(raw) != 24 {
				return nil, errors.New("IOS_SIMULATOR_CAPTURE_CONTROLLER_UUID_UNCONFIRMED")
			}
			copy(uuid[:], raw[8:24])
			found = true
		}
		if !found || uuid == [16]byte{} {
			return nil, errors.New("IOS_SIMULATOR_CAPTURE_CONTROLLER_UUID_UNCONFIRMED")
		}
		for _, prior := range uuids {
			if prior == uuid {
				return nil, errors.New("IOS_SIMULATOR_CAPTURE_CONTROLLER_UUID_UNCONFIRMED")
			}
		}
		uuids = append(uuids, uuid)
	}
	if len(uuids) == 0 {
		return nil, errors.New("IOS_SIMULATOR_CAPTURE_CONTROLLER_UUID_UNCONFIRMED")
	}
	return uuids, nil
}
