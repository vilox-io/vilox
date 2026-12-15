package harmony

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
)

// physicalProxyRecord is one pending restore for one WLAN network. Multiple
// networks can be pending on the same physical device after the user switches
// WLAN during capture.
type physicalProxyRecord struct {
	OriginalMode string `json:"originalMode"`
	OriginalHost string `json:"originalHost,omitempty,omitzero"`
	OriginalPort string `json:"originalPort,omitempty,omitzero"`
	WrittenHost  string `json:"writtenHost"`
	WrittenPort  string `json:"writtenPort"`
	WrittenAt    string `json:"writtenAt"`
}

func (record physicalProxyRecord) change(network string) (wlanProxyChange, error) {
	if network == "" || record.WrittenHost == "" || record.WrittenPort == "" {
		return wlanProxyChange{}, errors.New("HARMONY_PROXY_STATE_INCOMPLETE")
	}
	original := wlanProxyState{}
	switch record.OriginalMode {
	case "none":
	case "manual":
		if record.OriginalHost == "" || record.OriginalPort == "" {
			return wlanProxyChange{}, errors.New("HARMONY_PROXY_STATE_INCOMPLETE")
		}
		original = wlanProxyState{manual: true, host: record.OriginalHost, port: record.OriginalPort}
	default:
		return wlanProxyChange{}, errors.New("HARMONY_PROXY_STATE_INCOMPLETE")
	}
	if port, err := strconv.Atoi(record.WrittenPort); err != nil || port < 1 || port > 65535 || strconv.Itoa(port) != record.WrittenPort {
		return wlanProxyChange{}, errors.New("HARMONY_PROXY_STATE_INCOMPLETE")
	}
	if record.WrittenAt == "" {
		return wlanProxyChange{}, errors.New("HARMONY_PROXY_STATE_INCOMPLETE")
	}
	return wlanProxyChange{
		network:  network,
		original: original,
		written:  wlanProxyState{manual: true, host: record.WrittenHost, port: record.WrittenPort},
	}, nil
}

func physicalProxyRecordForChange(change wlanProxyChange) physicalProxyRecord {
	record := physicalProxyRecord{
		WrittenHost: change.written.host,
		WrittenPort: change.written.port,
		WrittenAt:   time.Now().UTC().Format(time.RFC3339Nano),
	}
	if change.original.manual {
		record.OriginalMode = "manual"
		record.OriginalHost = change.original.host
		record.OriginalPort = change.original.port
	} else {
		record.OriginalMode = "none"
	}
	return record
}

// The capture lock serializes proxy changes per device. Keep each phone's
// networks in a separate file so concurrent phones never share a writer.
func (p *Provider) physicalProxyRecords(deviceID string) (map[string]physicalProxyRecord, string, error) {
	if p.StateRoot == "" || !filepath.IsLocal(deviceID) || filepath.Base(deviceID) != deviceID {
		return nil, "", errors.New("HARMONY_PROXY_STATE_PATH_INVALID")
	}
	path := filepath.Join(p.StateRoot, "harmony-device-proxies", deviceID+".json")
	records := make(map[string]physicalProxyRecord)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return records, path, nil
	}
	if err != nil {
		return nil, path, err
	}
	if err := json.Unmarshal(raw, &records); err != nil || records == nil {
		return nil, path, errors.New("HARMONY_PROXY_STATE_INVALID")
	}
	return records, path, nil
}

func (p *Provider) rememberPhysicalWLANProxy(deviceID string, change wlanProxyChange) error {
	records, path, err := p.physicalProxyRecords(deviceID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	records[change.network] = physicalProxyRecordForChange(change)
	return writeRunnerReceipt(path, records)
}

func (p *Provider) forgetPhysicalWLANProxy(deviceID, network string, written wlanProxyState) error {
	records, path, err := p.physicalProxyRecords(deviceID)
	if err != nil {
		return err
	}
	record, ok := records[network]
	if !ok || record.WrittenHost != written.host || record.WrittenPort != written.port {
		return nil
	}
	delete(records, network)
	if len(records) == 0 {
		return os.Remove(path)
	}
	return writeRunnerReceipt(path, records)
}

func (p *Provider) pendingPhysicalWLANProxy(deviceID, network string) (wlanProxyChange, bool, error) {
	records, _, err := p.physicalProxyRecords(deviceID)
	record, ok := records[network]
	if !ok {
		return wlanProxyChange{}, false, err
	}
	change, err := record.change(network)
	return change, true, err
}

func (p *Provider) physicalWLANProxyWritten(d contracts.Device, host, port string) (bool, error) {
	records, _, err := p.physicalProxyRecords(d.DeviceID)
	for _, record := range records {
		if record.WrittenHost == host && record.WrittenPort == port {
			return true, nil
		}
	}
	return false, err
}

func (p *Provider) SavedDeviceProxy(d contracts.Device) (string, error) {
	records, _, err := p.physicalProxyRecords(d.DeviceID)
	var latest physicalProxyRecord
	for _, record := range records {
		if record.WrittenAt > latest.WrittenAt {
			latest = record
		}
	}
	if len(records) == 0 {
		return "", err
	}
	return net.JoinHostPort(latest.WrittenHost, latest.WrittenPort), nil
}
