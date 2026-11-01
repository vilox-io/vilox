package main

import (
	"context"
	"dev.vilox/engine/internal/netplane/bilibili"
)

func remoteCommand(ctx context.Context, command string, data []byte) (any, bool, error) {
	switch command {
	case "bsr fetch":
		var input struct {
			bilibili.RemoteConfig
			Owners    []string `json:"owners"`
			Reference string   `json:"reference"`
		}
		if err := parse(data, &input); err != nil {
			return nil, true, err
		}
		result, err := (bilibili.RemoteClient{Config: input.RemoteConfig}).BSRFetch(ctx, input.Owners, input.Reference)
		return result, true, err
	case "bsr references":
		var input struct {
			bilibili.RemoteConfig
			Module string `json:"module"`
		}
		if err := parse(data, &input); err != nil {
			return nil, true, err
		}
		result, err := (bilibili.RemoteClient{Config: input.RemoteConfig}).BSRReferences(ctx, input.Module)
		return map[string]any{"references": result}, true, err
	case "hassan fetch":
		var input bilibili.HassanFetchInput
		if err := parse(data, &input); err != nil {
			return nil, true, err
		}
		result, err := (bilibili.RemoteClient{Config: input.RemoteConfig}).HassanHosts(ctx, input)
		return result, true, err
	case "hassan rules":
		var input struct {
			bilibili.RemoteConfig
			Environment string `json:"environment"`
		}
		if err := parse(data, &input); err != nil {
			return nil, true, err
		}
		result, err := (bilibili.RemoteClient{Config: input.RemoteConfig}).HassanRules(ctx, input.Environment)
		return map[string]any{"environment": input.Environment, "rules": result}, true, err
	case "descriptor bapis":
		var input bilibili.BapisInput
		if err := parse(data, &input); err != nil {
			return nil, true, err
		}
		result, err := bilibili.CompileBapis(ctx, input)
		return result, true, err
	case "descriptor import":
		var input struct {
			Descriptor []byte `json:"descriptorBase64"`
			Reference  string `json:"reference"`
		}
		if err := parse(data, &input); err != nil {
			return nil, true, err
		}
		result, err := bilibili.ImportDescriptor(input.Descriptor, input.Reference)
		return result, true, err
	default:
		return nil, false, nil
	}
}
