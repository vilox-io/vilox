package resourceinjection

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/protodescriptor"
	"dev.vilox/engine/internal/resources"
)

const (
	ProtobufDescriptorSet  = "protobuf-descriptor-set"
	descriptorBase64Field  = "descriptorBase64"
	schemaCompileOperation = "schema.compile"
)

type Manager struct {
	Resources *resources.Manager
	Plugins   extensions.Manager
}

type artifactMapping struct {
	Field             string
	CompilerOperation string
}

type cacheIdentity struct {
	CompilerOperation string `json:"compilerOperation"`
	PluginID          string `json:"pluginId"`
	PluginVersion     string `json:"pluginVersion"`
	SourceID          string `json:"sourceId"`
	EntryID           string `json:"entryId"`
	EntryRevision     string `json:"entryRevision"`
	ResolvedRevision  string `json:"resolvedRevision"`
	VersionPolicy     string `json:"versionPolicy"`
}

func (manager Manager) Inject(
	ctx context.Context,
	workspace string,
	plugin extensions.Installed,
	pluginVersion string,
	operation extensions.Operation,
	resourceInput extensions.ResourceInput,
	binding contracts.ResourceBinding,
	input map[string]any,
) (map[string]any, error) {
	mapping, err := artifactMappingFor(resourceInput.Accepts)
	if err != nil {
		return nil, err
	}
	declared, err := declaresStringProperty(operation.Input, mapping.Field)
	if err != nil {
		return nil, err
	}
	if !declared {
		return nil, fmt.Errorf("RESOURCE_INPUT_FIELD_UNDECLARED: %s/%s", operation.ID, mapping.Field)
	}
	if _, exists := input[mapping.Field]; exists {
		return nil, fmt.Errorf("RESOURCE_INPUT_CONFLICT: %s", resourceInput.Name)
	}
	descriptor, err := manager.descriptorBase64(ctx, workspace, plugin, pluginVersion, mapping, binding)
	if err != nil {
		return nil, err
	}
	result := make(map[string]any, len(input)+1)
	for key, value := range input {
		result[key] = value
	}
	result[mapping.Field] = descriptor
	return result, nil
}

func artifactMappingFor(accepts string) (artifactMapping, error) {
	switch accepts {
	case ProtobufDescriptorSet:
		return artifactMapping{Field: descriptorBase64Field, CompilerOperation: schemaCompileOperation}, nil
	default:
		return artifactMapping{}, fmt.Errorf("RESOURCE_INPUT_FORMAT_UNSUPPORTED: %s", accepts)
	}
}

func declaresStringProperty(schema json.RawMessage, name string) (bool, error) {
	if len(schema) == 0 {
		return false, nil
	}
	var document struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(schema, &document); err != nil {
		return false, errors.New("RESOURCE_OPERATION_SCHEMA_INVALID")
	}
	property, found := document.Properties[name]
	if !found {
		return false, nil
	}
	var declaration struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(property, &declaration); err != nil {
		return false, errors.New("RESOURCE_OPERATION_SCHEMA_INVALID")
	}
	return declaration.Type == "string", nil
}

func (manager Manager) descriptorBase64(
	ctx context.Context,
	workspace string,
	plugin extensions.Installed,
	pluginVersion string,
	mapping artifactMapping,
	binding contracts.ResourceBinding,
) (string, error) {
	if manager.Resources == nil {
		return "", errors.New("RESOURCE_MANAGER_UNAVAILABLE")
	}
	compiler, found := pluginOperation(plugin, mapping.CompilerOperation)
	if !found {
		return "", fmt.Errorf("RESOURCE_COMPILER_UNAVAILABLE: %s", mapping.CompilerOperation)
	}
	checkout, err := manager.Resources.Checkout(ctx, workspace, binding.Input)
	if err != nil {
		return "", err
	}
	if checkout.Source != binding.EntryRef.EntryID {
		return "", fmt.Errorf("RESOURCE_CHECKOUT_ENTRY_MISMATCH: %s", binding.EntryRef.EntryID)
	}
	if checkout.Revision != binding.ResolvedRevision {
		return "", fmt.Errorf("RESOURCE_CHECKOUT_REVISION_MISMATCH: %s", binding.ResolvedRevision)
	}
	cachePath, err := cachePath(manager.Resources.Root, cacheIdentity{
		CompilerOperation: compiler.ID,
		PluginID:          plugin.ID,
		PluginVersion:     pluginVersion,
		SourceID:          binding.EntryRef.SourceID,
		EntryID:           binding.EntryRef.EntryID,
		EntryRevision:     binding.EntryRef.Revision,
		ResolvedRevision:  binding.ResolvedRevision,
		VersionPolicy:     binding.VersionPolicy,
	})
	if err != nil {
		return "", err
	}
	unlock, err := lockDescriptor(cachePath)
	if err != nil {
		return "", err
	}
	defer unlock()
	if cached, err := readDescriptor(cachePath); err == nil {
		return cached, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	sources, roots, err := protoSources(checkout)
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(map[string]any{"sources": sources, "roots": roots})
	if err != nil {
		return "", err
	}
	_, output, err := manager.Plugins.RunCommand(ctx, plugin.ID, pluginVersion, compiler.Command, payload)
	if err != nil {
		return "", err
	}
	encoded, ok := output[descriptorBase64Field].(string)
	if !ok || encoded == "" {
		return "", errors.New("RESOURCE_DESCRIPTOR_OUTPUT_INVALID")
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || base64.StdEncoding.EncodeToString(raw) != encoded {
		return "", errors.New("RESOURCE_DESCRIPTOR_OUTPUT_INVALID")
	}
	if _, err := protodescriptor.Parse(raw); err != nil {
		return "", errors.New("RESOURCE_DESCRIPTOR_OUTPUT_INVALID")
	}
	if err := writeDescriptor(cachePath, raw); err != nil {
		return "", err
	}
	return encoded, nil
}

func pluginOperation(plugin extensions.Installed, operationID string) (extensions.Operation, bool) {
	for _, operation := range plugin.Operations {
		if operation.ID == operationID {
			return operation, true
		}
	}
	return extensions.Operation{}, false
}

func cachePath(root string, identity cacheIdentity) (string, error) {
	raw, err := json.Marshal(identity)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return filepath.Join(root, "processed", "protobuf-descriptor-set", hex.EncodeToString(sum[:])+".desc"), nil
}

func readDescriptor(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if _, err := protodescriptor.Parse(raw); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}

func lockDescriptor(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		file.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		_ = file.Close()
	}, nil
}

func writeDescriptor(path string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".descriptor-")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer os.Remove(temp)
	if _, err = file.Write(raw); err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err != nil {
		return err
	}
	if err = os.Chmod(temp, 0o600); err != nil {
		return err
	}
	return os.Rename(temp, path)
}

func protoSources(checkout resources.Checkout) (map[string]string, []string, error) {
	sources := map[string]string{}
	roots := []string{}
	total := 0
	add := func(base string, asRoot bool) error {
		return filepath.WalkDir(base, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() || !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".proto") {
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			total += int(info.Size())
			if total > contracts.RPCRequestBytes {
				return errors.New("RESOURCE_PROTO_CLOSURE_TOO_LARGE")
			}
			relative, err := filepath.Rel(base, path)
			if err != nil {
				return err
			}
			name := filepath.ToSlash(relative)
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if previous, exists := sources[name]; exists {
				if previous != string(raw) {
					return fmt.Errorf("RESOURCE_PROTO_SOURCE_CONFLICT: %s", name)
				}
				return nil
			}
			sources[name] = string(raw)
			if asRoot {
				roots = append(roots, name)
			}
			return nil
		})
	}
	if err := add(checkout.Path, true); err != nil {
		return nil, nil, err
	}
	thirdParty := filepath.Join(checkout.Root, "third_party")
	if info, err := os.Stat(thirdParty); err == nil {
		if !info.IsDir() {
			return nil, nil, errors.New("RESOURCE_THIRD_PARTY_INVALID")
		}
		if err := add(thirdParty, false); err != nil {
			return nil, nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	if len(roots) == 0 {
		return nil, nil, errors.New("RESOURCE_PROTO_SOURCES_UNAVAILABLE")
	}
	sort.Strings(roots)
	return sources, roots, nil
}
