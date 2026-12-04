package netplane

import (
	"context"
	"errors"
	"log/slog"
	"net/textproto"
	"strings"
	"sync"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"golang.org/x/net/http/httpguts"
)

type Rule = contracts.NetworkRule

type Netplane struct {
	DB              *store.Store
	Evidence        *evidence.Store
	Descriptors     DescriptorProvider
	AppCommit       func(deviceID string) string
	Descriptor      func(ctx context.Context, workspace, appCommit string) (string, error)
	Proxy           providers.Provider
	ProxyPlatforms  map[string]providers.Provider
	descriptorMu    sync.Mutex
	descriptorCache map[string]string
	ruleMemory      *captureMemory
	capture         *capturePlane
}

type DescriptorProvider interface {
	DescriptorForMessage(context.Context, string) (string, error)
}

func New(s *store.Store, e *evidence.Store) *Netplane {
	return &Netplane{
		DB:              s,
		Evidence:        e,
		descriptorCache: map[string]string{},
		ProxyPlatforms:  map[string]providers.Provider{},
		ruleMemory:      newCaptureMemory(contracts.MaxCaptureMemoryBytes, contracts.MaxWorkspaceCaptureMemoryBytes),
		capture:         newCapturePlane(),
	}
}

func (n *Netplane) proxyProvider(platform string) providers.Provider {
	if n.ProxyPlatforms != nil {
		return n.ProxyPlatforms[platform]
	}
	return n.Proxy
}

func ValidateRules(ctx context.Context, rules []Rule) error {
	plan, err := compileRulePlan(ctx, validationRuleMemory, "validation", rules)
	if err == nil {
		plan.close()
	}
	return err
}

func validateRuleShapes(rules []Rule) error {
	ids := map[string]bool{}
	for _, rule := range rules {
		if err := contracts.Validate("NetworkRule", rule); err != nil {
			return errors.New("INVALID_NETWORK_RULE")
		}
		if rule.ID == "" || ids[rule.ID] {
			return errors.New("rule IDs must be unique and nonempty")
		}
		ids[rule.ID] = true
		if rule.State != nil {
			for _, step := range rule.State.Sequence {
				if err := validateRuleShapes([]Rule{responseRule(rule, step.Response)}); err != nil {
					return err
				}
			}
		}
		headerNames := map[string]bool{}
		for key, values := range rule.Headers {
			if !httpguts.ValidHeaderFieldName(key) {
				return errors.New("invalid rule header name")
			}
			for _, value := range values {
				if !httpguts.ValidHeaderFieldValue(value) || textproto.TrimString(value) != value {
					return errors.New("invalid or noncanonical rule header value")
				}
			}
			name := strings.ToLower(key)
			if headerNames[name] {
				return errors.New("duplicate case-insensitive rule header")
			}
			headerNames[name] = true
			if name == "grpc-encoding" && len(values) != 1 {
				return errors.New("gRPC encoding requires one header value")
			}
		}
		if rule.DelayMs < 0 || rule.DelayMs > 60000 {
			return errors.New("rule delay outside budget")
		}
		switch rule.Action {
		case "mock", "pass", "error", "disconnect", "patch", "jsonPatch", "requestHeaders":
		default:
			return errors.New("unsupported rule action")
		}
		if rule.Action == "mock" && rule.State == nil && (rule.Status < 200 || rule.Status > 599) {
			return errors.New("invalid mock status")
		}
		if rule.OnError != "" && rule.OnError != "failClosed" && rule.OnError != "passThrough" {
			return errors.New("invalid rule error strategy")
		}
		if rule.Direction != "" && rule.Direction != "request" && rule.Direction != "response" {
			return errors.New("invalid patch direction")
		}
		if err := validateGRPCMock(rule); err != nil {
			return err
		}
		if rule.Action == "jsonPatch" {
			if err := validateJSONPatchRule(rule); err != nil {
				return err
			}
		} else if len(rule.JsonPatches) > 0 {
			return errors.New("JSON_PATCH_ACTION_REQUIRED")
		}
		if rule.Action == "patch" {
			if rule.MessageType == "" || len(rule.Patches) == 0 {
				return errors.New("typed patch requires message type and operations")
			}
		}
	}
	return nil
}

func (n *Netplane) Close() error {
	if n == nil {
		return nil
	}
	err := errors.Join(n.closeCapture(), n.stopMockWatchers())
	if err != nil {
		slog.Warn("Network capture closed with errors", "error", err)
	}
	return err
}
