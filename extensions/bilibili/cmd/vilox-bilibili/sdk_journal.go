package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
)

// The admission contains no tool parameters. Its fingerprint binds the original
// input, while the device and manifest bind the producer of any saved response.
type sdkReceiptRecord struct {
	Version      int                        `json:"version"`
	RequestID    string                     `json:"requestId"`
	SessionID    string                     `json:"sessionId"`
	RequestHash  string                     `json:"requestHash"`
	ManifestHash string                     `json:"manifestHash"`
	DeviceID     string                     `json:"deviceId"`
	Response     *extensions.BridgeResponse `json:"response,omitempty"`
}

type sdkReceiptJournal struct {
	directory string
	path      string
	record    sdkReceiptRecord
}

type sdkReceiptAdmission struct {
	journal sdkReceiptJournal
	lock    *os.File
}

func sdkManifestHash() (string, error) {
	root := os.Getenv("VILOX_PLUGIN_ROOT")
	if root == "" {
		return "", errors.New("APP_SDK_MANIFEST_UNAVAILABLE")
	}
	data, err := os.ReadFile(filepath.Join(root, "vilox-plugin.json"))
	if err != nil {
		return "", errors.New("APP_SDK_MANIFEST_UNAVAILABLE")
	}
	return sdkReceiptHash(data), nil
}

func sdkReceiptHash(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func newSDKReceiptJournal(request extensions.BridgeRequest, params map[string]any, manifestHash, deviceID string) (sdkReceiptJournal, error) {
	state := os.Getenv("VILOX_STATE")
	if state == "" {
		return sdkReceiptJournal{}, errors.New("APP_SDK_RECEIPT_UNAVAILABLE")
	}
	// encoding/json sorts object keys; UseNumber at the request boundary preserves
	// integer precision. Deadlines and transport operations are not input identity.
	input, err := json.Marshal(struct {
		RequestID string         `json:"requestId"`
		SessionID string         `json:"sessionId"`
		Tool      string         `json:"tool"`
		Params    map[string]any `json:"params"`
	}{request.RequestID, request.SessionID, request.Tool, params})
	if err != nil {
		return sdkReceiptJournal{}, errors.New("APP_SDK_PARAMETERS_INVALID")
	}
	key, err := json.Marshal(struct {
		SessionID string `json:"sessionId"`
		RequestID string `json:"requestId"`
	}{request.SessionID, request.RequestID})
	if err != nil {
		return sdkReceiptJournal{}, err
	}
	directory := filepath.Join(state, "app-sdk-receipts", manifestHash)
	return sdkReceiptJournal{directory: directory, path: filepath.Join(directory, sdkReceiptHash(key)+".json"), record: sdkReceiptRecord{
		Version: 1, RequestID: request.RequestID, SessionID: request.SessionID,
		RequestHash: sdkReceiptHash(input), ManifestHash: manifestHash, DeviceID: deviceID,
	}}, nil
}

func (j sdkReceiptJournal) unknown(deviceID string) extensions.BridgeResponse {
	identity := map[string]any{"manifestHash": j.record.ManifestHash}
	if deviceID != "" {
		identity["deviceId"] = deviceID
	}
	return extensions.BridgeResponse{RequestID: j.record.RequestID, SessionID: j.record.SessionID,
		Identity: identity, Settlement: "unknown", Dispatched: true,
		Error: &extensions.BridgeFailure{Code: "APP_SDK_RECEIPT_UNAVAILABLE", Message: "APP_SDK_RECEIPT_UNAVAILABLE"}}
}

// read never infers execution from process or transport state. A valid admission
// without a terminal response is permanently non-replayable and remains unknown.
func (j sdkReceiptJournal) read() (*extensions.BridgeResponse, bool, error) {
	file, err := os.Open(j.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, errors.New("APP_SDK_RECEIPT_UNAVAILABLE")
	}
	defer file.Close()
	var record sdkReceiptRecord
	decoder := json.NewDecoder(io.LimitReader(file, contracts.RPCResponseBytes+(1<<20)))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	if decoder.Decode(&record) != nil || decoder.Decode(new(any)) != io.EOF || record.Version != 1 {
		return nil, true, errors.New("APP_SDK_RECEIPT_UNAVAILABLE")
	}
	if record.RequestID != j.record.RequestID || record.SessionID != j.record.SessionID || record.ManifestHash != j.record.ManifestHash || record.DeviceID == "" || record.DeviceID != j.record.DeviceID {
		return nil, true, errors.New("APP_SDK_RECEIPT_IDENTITY_MISMATCH")
	}
	if record.RequestHash != j.record.RequestHash {
		return nil, true, errors.New("APP_SDK_RECEIPT_REQUEST_MISMATCH")
	}
	if record.Response == nil {
		response := j.unknown(record.DeviceID)
		return &response, true, nil
	}
	response := record.Response
	if response.RequestID != record.RequestID || response.SessionID != record.SessionID || response.Identity["deviceId"] != record.DeviceID || response.Identity["manifestHash"] != record.ManifestHash ||
		(response.Settlement != "completed" && response.Settlement != "unknown" && response.Settlement != "not_dispatched") ||
		(response.Settlement != "not_dispatched" && !response.Dispatched) || (response.Settlement == "not_dispatched" && response.Dispatched) {
		return nil, true, errors.New("APP_SDK_RECEIPT_UNAVAILABLE")
	}
	// A writer may have died after rename but before the directory sync. Establish
	// durability here before allowing the recovered terminal response onto stdout.
	if file.Sync() != nil || syncSDKReceiptDirectory(j.directory) != nil {
		return nil, true, errors.New("APP_SDK_RECEIPT_UNAVAILABLE")
	}
	return response, true, nil
}

func (j sdkReceiptJournal) lookup() (extensions.BridgeResponse, error) {
	response, _, err := j.read()
	if response != nil {
		return *response, err
	}
	return j.unknown(""), err
}

func (j sdkReceiptJournal) admit() (*sdkReceiptAdmission, *extensions.BridgeResponse, error) {
	// Sync both new directory links before admitting an operation. VILOX_STATE is
	// Engine-owned and already exists; journal directories and files are private.
	for _, directory := range []string{filepath.Dir(j.directory), j.directory} {
		if err := os.Mkdir(directory, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, nil, errors.New("APP_SDK_RECEIPT_UNAVAILABLE")
		}
		info, err := os.Stat(directory)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 || syncSDKReceiptDirectory(filepath.Dir(directory)) != nil {
			return nil, nil, errors.New("APP_SDK_RECEIPT_UNAVAILABLE")
		}
	}
	lock, err := os.OpenFile(j.path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, nil, errors.New("APP_SDK_RECEIPT_UNAVAILABLE")
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			response, readErr := j.lookup()
			return nil, &response, readErr
		}
		return nil, nil, errors.New("APP_SDK_RECEIPT_UNAVAILABLE")
	}
	admission := &sdkReceiptAdmission{journal: j, lock: lock}
	response, exists, err := j.read()
	if exists || err != nil {
		admission.close()
		if response == nil {
			unknown := j.unknown("")
			response = &unknown
		}
		return nil, response, err
	}
	data, err := json.Marshal(j.record)
	if err == nil {
		var file *os.File
		file, err = os.OpenFile(j.path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			_, err = file.Write(data)
			if err == nil {
				err = file.Sync()
			}
			err = errors.Join(err, file.Close())
		}
	}
	if err == nil {
		err = syncSDKReceiptDirectory(j.directory)
	}
	if err != nil {
		admission.close()
		return nil, nil, errors.New("APP_SDK_RECEIPT_UNAVAILABLE")
	}
	return admission, nil, nil
}

func (a *sdkReceiptAdmission) complete(response extensions.BridgeResponse) error {
	record := a.journal.record
	record.Response = &response
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(a.journal.directory, ".receipt-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = io.Copy(file, bytes.NewReader(data)); err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err != nil {
		return err
	}
	if err = os.Rename(file.Name(), a.journal.path); err != nil {
		return err
	}
	return syncSDKReceiptDirectory(a.journal.directory)
}

func (a *sdkReceiptAdmission) close() {
	_ = syscall.Flock(int(a.lock.Fd()), syscall.LOCK_UN)
	_ = a.lock.Close()
}

func syncSDKReceiptDirectory(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}
