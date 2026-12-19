package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/agentloop"
)

// resolveAgentDataScope is the api-layer DataScopeResolver injected into the
// agent loop. It answers only from the operator-declared workspace snapshot
// and the live device binding, and it can never widen a scope: any missing
// fact, stale declaration, platform or package mismatch, undeclared origin
// or unreadable input yields ScopeUnclassified. Errors are reserved for
// infrastructure failures (workspace unreadable, policy corrupt, device
// discovery failing); the agent loop collapses those to the same fail-closed
// verdict while data-scope determination failures keep their own reason so
// the approval preview explains why human approval is needed.
func (s *Server) resolveAgentDataScope(ctx context.Context, req agentloop.ScopeRequest) (agentloop.ScopeResolution, error) {
	workspace, err := s.workspace(ctx, req.WorkspaceID)
	if err != nil {
		return agentloop.ScopeResolution{}, err
	}
	entry, found, matched, err := resolveWorkspaceDataScope(workspace, req.AppID)
	if err != nil {
		return agentloop.ScopeResolution{}, err
	}
	if !found {
		return dataScopeUnclassified("data_scope_not_declared", ""), nil
	}
	fingerprint := dataScopeFingerprint(entry)
	if !matched {
		return dataScopeUnclassified("data_scope_declaration_stale", fingerprint), nil
	}

	if req.DeviceID == "" {
		return dataScopeUnclassified("data_scope_device_unknown", fingerprint), nil
	}
	if s.Authority == nil {
		return agentloop.ScopeResolution{}, errors.New("DATA_SCOPE_DEVICE_UNRESOLVABLE")
	}
	device, err := s.Authority.LiveDevice(ctx, req.DeviceID)
	if err != nil {
		return agentloop.ScopeResolution{}, err
	}

	// The receiver of a device.act input is whatever is in the foreground,
	// falling back to the session target package when no screen facts exist.
	// Web inputs land inside the host application, which scopeRequestFor
	// already places in ForegroundPackage. Either way the package must be
	// exactly the one the declaration maps for this device's platform and
	// kind, using the same variant resolution as application validation.
	receiver := req.ForegroundPackage
	if receiver == "" {
		receiver = req.Package
	}
	if receiver == "" {
		return dataScopeUnclassified("data_scope_receiver_unknown", fingerprint), nil
	}
	expected := contracts.AppID(entry.Packages, device.Platform, device.Kind)
	if expected == "" || expected != receiver {
		return dataScopeUnclassified("data_scope_package_mismatch", fingerprint), nil
	}

	if req.Method != "device.act" {
		if reason := dataScopeOriginsVerdict(entry, req); reason != "" {
			return dataScopeUnclassified(reason, fingerprint), nil
		}
	}
	return agentloop.ScopeResolution{Scope: agentloop.ScopeResettableTest, Fingerprint: fingerprint}, nil
}

func dataScopeUnclassified(reason, fingerprint string) agentloop.ScopeResolution {
	return agentloop.ScopeResolution{
		Scope:       agentloop.ScopeUnclassified,
		Reason:      reason,
		Fingerprint: fingerprint,
	}
}

// dataScopeFingerprint binds a verdict to the exact declaration snapshot it
// consumed. The entry is the frozen copy of the platform package mapping, the
// backend origins and the network environment binding written at declaration
// time, so its canonical JSON digest covers every input the verdict depends
// on. Normalizing through the same JSON round trip as equality keeps the
// fingerprint stable across store serialization and independent of field
// order; any edit, redeclaration or drift changes the digest and voids
// approvals taken under it.
func dataScopeFingerprint(entry workspaceDataScopeEntry) string {
	raw, err := json.Marshal(normalizeDataScopeEntry(entry))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// dataScopeOriginsVerdict checks every web document and frame origin against
// the declared backend origins. An empty or unparseable document URL means
// the engine cannot know where the click or fill lands, so it never passes.
// Frame URLs are already filtered of empties when they are frozen into the
// session; any that survive must each normalize and match.
func dataScopeOriginsVerdict(entry workspaceDataScopeEntry, req agentloop.ScopeRequest) string {
	declared := map[string]bool{}
	for _, raw := range entry.BackendOrigins {
		if origin, ok := normalizeDataScopeOrigin(raw); ok {
			declared[origin] = true
		}
	}
	document, ok := normalizeDataScopeOrigin(req.DocumentURL)
	if !ok {
		return "data_scope_document_origin_unverified"
	}
	if !declared[document] {
		return "data_scope_origin_not_declared"
	}
	for _, raw := range req.FrameURLs {
		frame, ok := normalizeDataScopeOrigin(raw)
		if !ok {
			return "data_scope_frame_origin_unverified"
		}
		if !declared[frame] {
			return "data_scope_origin_not_declared"
		}
	}
	return ""
}

// normalizeDataScopeOrigin reduces a URL to its origin triple: lowercase
// scheme, lowercase host and effective port. Only absolute http and https
// URLs with a host produce an origin. Explicit ports equal the scheme default
// (80 for http, 443 for https) as if omitted; a scheme mismatch never equals.
// Paths, queries, fragments and credentials are ignored because they are not
// part of an origin. Comparison of the returned triples is exact equality —
// no prefix, subdomain or parent-domain matching ever widens the declared
// scope.
func normalizeDataScopeOrigin(raw string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return "", false
	}
	port := parsed.Port()
	if port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return "", false
		}
	} else if !strings.Contains(host, ":") && strings.Contains(strings.ToLower(parsed.Host), ":") {
		// A colon in the authority of a non-IPv6 host that the parser did not
		// surface as a valid port means malformed input such as an empty or
		// non-numeric port; never match it.
		return "", false
	}
	if port == "" {
		if scheme == "http" {
			port = "80"
		} else {
			port = "443"
		}
	}
	return scheme + "://" + host + ":" + port, true
}
