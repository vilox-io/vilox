package resources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"dev.vilox/engine/internal/extensions"
)

type PluginBuildResolver struct {
	Plugins     extensions.Manager
	PluginID    string
	OperationID string
}

func (resolver PluginBuildResolver) Resolve(ctx context.Context, input BuildInput) (BuildResolution, error) {
	if resolver.PluginID == "" || resolver.OperationID == "" {
		return BuildResolution{}, errors.New("BUILD_RESOLVER_NOT_CONFIGURED")
	}
	plugins, err := resolver.Plugins.List()
	if err != nil {
		return BuildResolution{}, fmt.Errorf("BUILD_RESOLVER_UNAVAILABLE: %w", err)
	}
	for _, plugin := range plugins {
		if plugin.ID != resolver.PluginID {
			continue
		}
		if !plugin.Enabled || plugin.Problem != "" {
			return BuildResolution{}, errors.New("BUILD_RESOLVER_UNAVAILABLE")
		}
		for _, operation := range plugin.Operations {
			if operation.ID != resolver.OperationID {
				continue
			}
			payload, err := json.Marshal(input)
			if err != nil {
				return BuildResolution{}, err
			}
			_, output, err := resolver.Plugins.RunCommand(ctx, plugin.ID, plugin.Version, operation.Command, payload)
			if err != nil {
				return BuildResolution{}, fmt.Errorf("BUILD_RESOLVE_FAILED: %w", err)
			}
			raw, err := json.Marshal(output)
			if err != nil {
				return BuildResolution{}, err
			}
			var result BuildResolution
			if json.Unmarshal(raw, &result) != nil || result.Commits == nil {
				return BuildResolution{}, errors.New("BUILD_RESOLVER_OUTPUT_INVALID")
			}
			for id, revision := range result.Commits {
				if !result.Fallback[id] && !resourceCommitPattern.MatchString(revision) {
					return BuildResolution{}, fmt.Errorf("BUILD_RESOLVER_REVISION_INVALID: %s", id)
				}
			}
			return result, nil
		}
		return BuildResolution{}, errors.New("BUILD_RESOLVER_OPERATION_NOT_FOUND")
	}
	return BuildResolution{}, errors.New("BUILD_RESOLVER_PLUGIN_NOT_FOUND")
}

func validateBuildInput(input BuildInput) error {
	for _, value := range []string{input.Platform, input.Source, input.Build, input.Commit, input.Workspace} {
		if strings.ContainsAny(value, "\x00\r\n") {
			return errors.New("BUILD_INPUT_INVALID")
		}
	}
	if input.Commit != "" && !resourceCommitPattern.MatchString(input.Commit) {
		return errors.New("BUILD_INPUT_INVALID")
	}
	return nil
}
