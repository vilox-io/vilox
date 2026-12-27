package netplane

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/textproto"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/evidence"
	"github.com/vilox-io/vilox/engine/internal/store"
	"golang.org/x/net/http/httpguts"
)

type Rule = contracts.NetworkRule

type Netplane struct {
	DB              *store.Store
	Evidence        *evidence.Store
	Descriptors     DescriptorProvider
	AppCommit       func(deviceID string) string
	Descriptor      func(ctx context.Context, workspace, appCommit string) (string, error)
	Authority       CaptureAuthority
	ProxyPlatforms  map[string]providers.Provider
	descriptorMu    sync.Mutex
	descriptorCache map[string]string
	memory          *captureMemory
	capture         *capturePlane
}

// CaptureAuthority supplies the same live target and operation slot used by
// device controls. Netplane owns proxy lifetime, not device discovery.
type CaptureAuthority interface {
	AcquireOperation(deviceID, owner string) (func(), error)
	AcquireDeviceCleanup(deviceID, owner string, finish func()) (func(), error)
	LiveDevice(context.Context, string) (contracts.Device, error)
	NextNativeSequence(deviceID string) (string, error)
}

type DescriptorProvider interface {
	DescriptorForMessage(context.Context, string, string) (string, error)
}

func New(s *store.Store, e *evidence.Store) *Netplane {
	capture := newCapturePlane()
	return &Netplane{
		DB:              s,
		Evidence:        e,
		descriptorCache: map[string]string{},
		ProxyPlatforms:  map[string]providers.Provider{},
		memory:          newCaptureMemory(capture, contracts.MaxCaptureMemoryBytes, contracts.MaxWorkspaceCaptureMemoryBytes),
		capture:         capture,
	}
}

func (n *Netplane) proxyProvider(platform string) providers.Provider {
	return n.ProxyPlatforms[platform]
}

func (n *Netplane) nextNativeSequence(deviceID string) (string, error) {
	if n.Authority == nil {
		return "", errors.New("NATIVE_SEQUENCE_ALLOCATOR_UNAVAILABLE")
	}
	return n.Authority.NextNativeSequence(deviceID)
}

func ValidateRules(ctx context.Context, rules []Rule) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return validateRuleShapes(ctx, rules)
}

func validateRuleShapes(ctx context.Context, rules []Rule) error {
	ids := map[string]bool{}
	for index, rule := range rules {
		if err := contracts.Validate("NetworkRule", rule); err != nil {
			return errors.New("INVALID_NETWORK_RULE")
		}
		if rule.ID == "" || ids[rule.ID] {
			return errors.New("rule IDs must be unique and nonempty")
		}
		ids[rule.ID] = true
		if rule.State != nil {
			for _, step := range rule.State.Sequence {
				if err := validateRuleShapes(ctx, []Rule{responseRule(rule, step.Response)}); err != nil {
					return err
				}
			}
		}
		if rule.PathRegex != "" {
			if rule.Path != "" {
				return errors.New("NETWORK_PATH_MATCH_EXCLUSIVE")
			}
			if _, err := regexp.Compile(rule.PathRegex); err != nil {
				return err
			}
		}
		if rule.URL != "" {
			parsed, err := url.Parse(rule.URL)
			if err != nil || parsed.Host == "" || parsed.Scheme != "http" && parsed.Scheme != "https" {
				return errors.New("NETWORK_REPLAY_URL_INVALID")
			}
		}
		if err := validateRequestBodyMatch(ctx, rule); err != nil {
			return err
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
		if len(rule.RequestHeaderOverrides) != 0 {
			names := map[string]bool{}
			for key, values := range rule.RequestHeaderOverrides {
				lower := strings.ToLower(key)
				if !ValidRequestHeaderOverrideName(key) {
					return errors.New("invalid request header override name")
				}
				if names[lower] {
					return errors.New("duplicate request header override")
				}
				names[lower] = true
				for _, value := range values {
					if !httpguts.ValidHeaderFieldValue(value) || textproto.TrimString(value) != value {
						return errors.New("invalid or noncanonical request header override value")
					}
				}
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
			schemas, err := ruleSchemas(ctx, rule)
			if err != nil {
				return err
			}
			for patchIndex := range rule.Patches {
				if _, err := schemas.PatchMessage(rule.MessageType, nil, rule.Patches[:patchIndex+1]); err != nil {
					return fmt.Errorf("rules[%d].patches[%d]: %w", index, patchIndex, err)
				}
			}
		}
		if rule.Action == "mock" && rule.MessageType != "" && rule.BodyBase64 == "" {
			schemas, err := ruleSchemas(ctx, rule)
			if err != nil {
				return err
			}
			if _, err := schemas.FromJSON(rule.MessageType, []byte(rule.Body)); err != nil {
				return err
			}
		}
		if rule.Action == "mock" && rule.Grpc && rule.BodyBase64 != "" {
			body, err := base64.StdEncoding.Strict().DecodeString(rule.BodyBase64)
			if err != nil {
				return errors.New("invalid mock wire body")
			}
			if _, err := DecodeGRPC(body, firstHeaderValue(rule.Headers, "Grpc-Encoding")); err != nil {
				return err
			}
		}
	}
	return nil
}

func ruleSchemas(ctx context.Context, rule Rule) (*Schemas, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return LoadProto(ctx, rule.SchemaSources, rule.SchemaRoots, rule.SchemaDescriptorBase64)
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
