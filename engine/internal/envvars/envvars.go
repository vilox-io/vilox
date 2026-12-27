package envvars

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/store"
)

const Kind = "process_env"

var keyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type document struct {
	WorkspaceID string                           `json:"workspaceId"`
	Values      map[string]contracts.EnvVarEntry `json:"values"`
}

type Service struct {
	Store *store.Store
}

func ValidateKey(key string) error {
	if !keyPattern.MatchString(key) {
		return errors.New("ENV_VAR_KEY_INVALID")
	}
	lower := strings.ToLower(key)
	if strings.HasPrefix(lower, "vilox_") {
		return errors.New("ENV_VAR_KEY_RESERVED")
	}
	switch lower {
	case "http_proxy", "https_proxy", "all_proxy", "no_proxy":
		return errors.New("ENV_VAR_KEY_RESERVED")
	}
	if RuntimeOverride(lower) {
		return errors.New("ENV_VAR_KEY_RESERVED")
	}
	return nil
}

func RuntimeOverride(lower string) bool {
	if strings.HasPrefix(lower, "dyld_") || strings.HasPrefix(lower, "esbuild_") {
		return true
	}
	switch lower {
	case "node_options", "node_path", "node_icu_data", "node_extra_ca_certs", "node_compile_cache",
		"ld_preload", "ld_library_path", "ld_audit", "openssl_conf", "openssl_modules", "openssl_engines":
		return true
	}
	return false
}

func (s *Service) read(ctx context.Context, workspace string) (document, error) {
	value := document{WorkspaceID: workspace, Values: map[string]contracts.EnvVarEntry{}}
	_, err := s.Store.GetInWorkspace(ctx, Kind, workspace, workspace, &value)
	if errors.Is(err, store.ErrNotFound) {
		return value, nil
	}
	if err != nil {
		return document{}, err
	}
	if value.Values == nil {
		value.Values = map[string]contracts.EnvVarEntry{}
	}
	return value, nil
}

func (s *Service) Entry(ctx context.Context, workspace, key string) (contracts.EnvVarEntry, error) {
	value, err := s.read(ctx, workspace)
	if err != nil {
		return contracts.EnvVarEntry{}, err
	}
	return value.Values[key], nil
}

func (s *Service) Resolve(ctx context.Context, workspace string) (map[string]string, error) {
	value, err := s.read(ctx, workspace)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(value.Values))
	for key, entry := range value.Values {
		out[key] = entry.Value
	}
	return out, nil
}

func (s *Service) Status(ctx context.Context, workspace string) (contracts.EnvVarValues, error) {
	value, err := s.read(ctx, workspace)
	if err != nil {
		return contracts.EnvVarValues{}, err
	}
	return status(value), nil
}

func status(value document) contracts.EnvVarValues {
	out := contracts.EnvVarValues{Values: map[string]contracts.EnvVarStatus{}}
	for key, entry := range value.Values {
		out.Values[key] = contracts.EnvVarStatus{Set: true, Secret: entry.Secret, Length: int64(len(entry.Value)), UpdatedAt: entry.UpdatedAt, PublishOrigin: entry.PublishOrigin}
	}
	return out
}

func (s *Service) Set(ctx context.Context, workspace string, values map[string]contracts.EnvVarEntry, remove []string) (contracts.EnvVarValues, error) {
	for key := range values {
		if err := ValidateKey(key); err != nil {
			return contracts.EnvVarValues{}, err
		}
	}
	for _, key := range remove {
		if err := ValidateKey(key); err != nil {
			return contracts.EnvVarValues{}, err
		}
	}
	value, err := s.read(ctx, workspace)
	if err != nil {
		return contracts.EnvVarValues{}, err
	}
	for _, key := range remove {
		delete(value.Values, key)
	}
	now := store.Now()
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		entry := values[key]
		entry.UpdatedAt = now
		value.Values[key] = entry
	}
	if len(value.Values) == 0 {
		if err := s.Store.Batch(ctx, []store.Doc{{Kind: Kind, ID: workspace, Workspace: workspace, Value: value}}, Kind+".updated", workspace, map[string]any{"keys": []string{}}); err != nil {
			return contracts.EnvVarValues{}, err
		}
		return status(value), nil
	}
	metadataKeys := make([]string, 0, len(value.Values))
	for key := range value.Values {
		metadataKeys = append(metadataKeys, key)
	}
	sort.Strings(metadataKeys)
	if err := s.Store.Batch(ctx, []store.Doc{{Kind: Kind, ID: workspace, Workspace: workspace, Value: value}}, Kind+".updated", workspace, map[string]any{"keys": metadataKeys}); err != nil {
		return contracts.EnvVarValues{}, err
	}
	return status(value), nil
}

func WorkerBase(base []string) []string {
	out := make([]string, 0, len(base))
	for _, item := range base {
		key := strings.ToLower(strings.SplitN(item, "=", 2)[0])
		if strings.HasPrefix(key, "vilox_") || key == "http_proxy" || key == "https_proxy" || key == "all_proxy" || key == "no_proxy" || RuntimeOverride(key) {
			continue
		}
		out = append(out, item)
	}
	return out
}

func StripInternal(base []string) []string {
	out := make([]string, 0, len(base))
	for _, item := range base {
		if !strings.HasPrefix(strings.ToLower(strings.SplitN(item, "=", 2)[0]), "vilox_") {
			out = append(out, item)
		}
	}
	return out
}

func Merge(base []string, values map[string]string, internal []string) []string {
	type entry struct {
		value string
		set   bool
	}
	ordered := []string{}
	merged := map[string]entry{}
	put := func(item string) {
		key, value, _ := strings.Cut(item, "=")
		if key == "" {
			return
		}
		if _, exists := merged[key]; !exists {
			ordered = append(ordered, key)
		}
		merged[key] = entry{value: value, set: true}
	}
	for _, item := range base {
		put(item)
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if ValidateKey(key) != nil {
			continue
		}
		put(key + "=" + values[key])
	}
	for _, item := range internal {
		put(item)
	}
	out := make([]string, 0, len(merged))
	for _, key := range ordered {
		if value, exists := merged[key]; exists {
			out = append(out, key+"="+value.value)
		}
	}
	return out
}
