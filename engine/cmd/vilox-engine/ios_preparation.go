package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/payload"
	"dev.vilox/engine/internal/proxyroute/iospreparation"
)

const iosProxyComponentRelative = "native/vilox-proxy-preferences"
const iosProxyReceiptRelative = "native/macos-proxy-component.json"

type iosProxyComponentReceipt struct {
	Path                string   `json:"path"`
	SHA256              string   `json:"sha256"`
	SourceHash          string   `json:"sourceHash"`
	Architectures       []string `json:"architectures"`
	MinimumMacOS        string   `json:"minimumMacOS"`
	Signature           string   `json:"signature"`
	SystemWriteExecuted bool     `json:"systemWriteExecuted"`
}

// Installing the pinned component performs no authorization or system writes.
// Human apply/restore obtains exact product approval before the component asks
// macOS for transaction-local configuration rights.
func configureIOSPreparation(ctx context.Context, n *netplane.Netplane, a *authority.Authority, c config, engineInstance string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path, digest, err := iosProxyComponentSelection(c)
	if err != nil {
		return err
	}
	var physical iospreparation.PhysicalPlatform
	if a != nil {
		physical = a.IOSProxyConfigurationPlatform()
	}
	if path == "" && physical == nil {
		return nil
	}
	return n.ConfigureIOSPreparation(netplane.IOSPreparationConfig{
		EngineInstance: engineInstance, ComponentPath: path, ComponentSHA256: digest,
		SharedLeaseDirectory: filepath.Join(c.paths.Root, "ios-proxy"),
		AuthorizeWriter:      iospreparation.SystemWriterPreflight,
		Physical:             physical,
	})
}

func iosProxyComponentSelection(c config) (string, string, error) {
	explicit := c.iosProxyComponent != "" || c.iosProxyComponentSHA256 != ""
	if explicit && (!filepath.IsAbs(c.iosProxyComponent) || !iosProxyDigestValid(c.iosProxyComponentSHA256)) {
		return "", "", errors.New("IOS_PROXY_COMPONENT_OPTIONS_INVALID")
	}
	if c.payloadManifest == "" {
		return c.iosProxyComponent, c.iosProxyComponentSHA256, nil
	}
	manifest, err := payload.Load(c.payloadManifest)
	if err != nil {
		return "", "", err
	}
	componentEntry, componentDeclared := manifest.Files[iosProxyComponentRelative]
	receiptEntry, receiptDeclared := manifest.Files[iosProxyReceiptRelative]
	if !componentDeclared && !receiptDeclared {
		return c.iosProxyComponent, c.iosProxyComponentSHA256, nil
	}
	if !componentDeclared || !receiptDeclared {
		return "", "", errors.New("IOS_PROXY_COMPONENT_DECLARATION_INCOMPLETE")
	}
	root, err := filepath.Abs(filepath.Dir(c.payloadManifest))
	if err != nil {
		return "", "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", err
	}
	path, err := iosProxyBundleFile(root, iosProxyComponentRelative, componentEntry.Size, true)
	if err != nil {
		return "", "", err
	}
	receiptPath, err := iosProxyBundleFile(root, iosProxyReceiptRelative, receiptEntry.Size, false)
	if err != nil {
		return "", "", err
	}
	if receiptEntry.Size > 16384 {
		return "", "", errors.New("IOS_PROXY_COMPONENT_RECEIPT_INVALID")
	}
	raw, err := os.ReadFile(receiptPath)
	if err != nil {
		return "", "", err
	}
	receipt, err := decodeIOSProxyReceipt(raw)
	if err != nil {
		return "", "", err
	}
	component, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	if hashIOSComponent(component) != receipt.SHA256 {
		return "", "", errors.New("IOS_PROXY_COMPONENT_HASH_MISMATCH")
	}
	// Build manifests contain hashes; installed manifests intentionally retain
	// sizes. In both formats the component is pinned by its immutable receipt.
	manifestRaw, err := os.ReadFile(c.payloadManifest)
	if err != nil {
		return "", "", err
	}
	var hashes struct {
		Files map[string]map[string]json.RawMessage `json:"files"`
	}
	if err = json.Unmarshal(manifestRaw, &hashes); err != nil {
		return "", "", err
	}
	for name, data := range map[string][]byte{iosProxyComponentRelative: component, iosProxyReceiptRelative: raw} {
		if declared, present := hashes.Files[name]["sha256"]; present {
			var expected string
			if json.Unmarshal(declared, &expected) != nil || !iosProxyDigestValid(expected) || expected != hashIOSComponent(data) {
				return "", "", errors.New("IOS_PROXY_COMPONENT_MANIFEST_HASH_MISMATCH")
			}
		}
	}
	if explicit {
		return "", "", errors.New("IOS_PROXY_COMPONENT_SELECTION_CONFLICT")
	}
	return path, receipt.SHA256, nil
}

func iosProxyBundleFile(root, relative string, size int64, executable bool) (string, error) {
	path, err := filepath.EvalSymlinks(filepath.Join(root, relative))
	if err != nil {
		return "", err
	}
	within, err := filepath.Rel(root, path)
	if err != nil || within != relative {
		return "", errors.New("IOS_PROXY_COMPONENT_PATH_INVALID")
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() != size || executable && info.Mode().Perm()&0111 == 0 {
		return "", errors.New("IOS_PROXY_COMPONENT_FILE_INVALID")
	}
	return path, nil
}

func hashIOSComponent(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func decodeIOSProxyReceipt(raw []byte) (iosProxyComponentReceipt, error) {
	var out iosProxyComponentReceipt
	invalid := errors.New("IOS_PROXY_COMPONENT_RECEIPT_INVALID")
	known := map[string]bool{"path": true, "sha256": true, "sourceHash": true, "architectures": true, "minimumMacOS": true, "signature": true, "systemWriteExecuted": true}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return out, invalid
	}
	fields := map[string]json.RawMessage{}
	for decoder.More() {
		token, err = decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok || !known[key] || fields[key] != nil {
			return out, invalid
		}
		var value json.RawMessage
		if err = decoder.Decode(&value); err != nil {
			return out, invalid
		}
		fields[key] = value
	}
	if _, err = decoder.Token(); err != nil {
		return out, invalid
	}
	if err = decoder.Decode(new(any)); err != io.EOF || len(fields) != len(known) {
		return out, invalid
	}
	normalized, _ := json.Marshal(fields)
	if err = json.Unmarshal(normalized, &out); err != nil {
		return out, invalid
	}
	if out.Path != iosProxyComponentRelative || !iosProxyDigestValid(out.SHA256) || !iosProxyDigestValid(out.SourceHash) || out.MinimumMacOS != "13.0" || out.Signature != "ad-hoc" || out.SystemWriteExecuted || !bytes.Equal(fields["systemWriteExecuted"], []byte("false")) || len(out.Architectures) != 2 {
		return out, invalid
	}
	arches := map[string]bool{}
	for _, arch := range out.Architectures {
		arches[arch] = true
	}
	if !arches["arm64"] || !arches["x86_64"] {
		return out, invalid
	}
	return out, nil
}
