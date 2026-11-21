package netplane

import (
	"context"
	"errors"
	"slices"
	"sort"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// A root is created only in the original source admission transaction. It is
// never synthesized by Verify, receipt import or a later rules publication.
func captureRootSourceID(captureID, generation string) string { return captureID + ":" + generation }
func captureRootSourceDoc(s Session, b contracts.Binding, captureID, generation string, kind store.NetworkSourceKind) store.Doc {
	row := store.NetworkBindingSource{WorkspaceID: s.WorkspaceID, BindingID: b.BindingID, SessionID: s.SessionID, DeviceID: s.DeviceID, RulesGeneration: b.Revision, OwnerScope: b.OwnerScope, OwnerID: b.OwnerID, AttemptID: b.AttemptID, SourceID: captureRootSourceID(captureID, generation), SourceBindingID: b.BindingID, SourceRulesGeneration: b.Revision, SourceGeneration: generation, GrantHash: captureHash(sourceGrant(s, b)), SourceKind: kind, CaptureID: captureID, State: "active"}
	return store.Doc{Kind: "network_binding_source", ID: store.NetworkBindingSourceID(row.WorkspaceID, row.BindingID, row.SourceID), Workspace: s.WorkspaceID, Value: row, CreateOnly: true}
}

// The caller already owns the actual platform/source join proof. Only the
// root retires here; buffered host sockets keep their separate live ownership.
func (n *Netplane) retireCaptureRootDocs(ctx context.Context, w, captureID, generation string) ([]store.Doc, error) {
	rows, err := n.DB.NetworkSourceBindings(ctx, w, captureRootSourceID(captureID, generation))
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errors.New("NETWORK_SOURCE_ROOT_MISSING")
	}
	docs := []store.Doc{}
	for _, row := range rows {
		if row.State != "active" {
			continue
		}
		if row.CaptureID != captureID || row.SourceGeneration != generation || row.TunnelID != "" || row.NativeConnectionID != "" {
			return nil, errors.New("NETWORK_SOURCE_ROOT_OWNER_CHANGED")
		}
		id := store.NetworkBindingSourceID(w, row.BindingID, row.SourceID)
		var old store.NetworkBindingSource
		rev, e := n.DB.GetInWorkspace(ctx, "network_binding_source", id, w, &old)
		if e != nil || old != row {
			return nil, errors.Join(e, errors.New("NETWORK_SOURCE_ROOT_CHANGED"))
		}
		row.State, row.RetiredAt = "retired", store.Now()
		docs = append(docs, store.Doc{Kind: "network_binding_source", ID: id, Workspace: w, Value: row, Expected: &rev})
	}
	return docs, nil
}

// Read original gaps under their immutable birth binding. An association adds
// applicability, never a rewritten event sequence, owner or metadata hash.
func (n *Netplane) requestSourceCoverage(ctx context.Context, w string, target contracts.Binding, after, through, knowledge int64, plan *rulePlan, recording *recordingPrefixWindow) (requestCoverage, error) {
	rows, err := n.DB.NetworkBindingSources(ctx, w, target.BindingID)
	if err != nil {
		return requestCoverage{}, err
	}
	byBirth := map[string][]store.NetworkBindingSource{target.BindingID: nil}
	for _, row := range rows {
		if row.SessionID != target.SessionID || row.DeviceID != target.DeviceID || row.RulesGeneration != target.Revision || row.OwnerScope != target.OwnerScope || row.OwnerID != target.OwnerID || row.AttemptID != target.AttemptID {
			return requestCoverage{}, errors.New("NETWORK_SOURCE_ASSOCIATION_OWNER_CHANGED")
		}
		if row.SourceBindingID != target.BindingID {
			byBirth[row.SourceBindingID] = append(byBirth[row.SourceBindingID], row)
		}
	}
	result := requestCoverage{}
	refs := map[string]bool{}
	for id, scope := range byBirth {
		v, e := n.requestCaptureSourceWindowCoverage(ctx, w, id, after, through, knowledge, plan, scope, recording)
		if e != nil {
			return result, e
		}
		result.Gap = result.Gap || v.Gap
		result.GapReasons = append(result.GapReasons, v.GapReasons...)
		for _, ref := range v.EvidenceRefs {
			refs[ref] = true
		}
	}
	sort.Strings(result.GapReasons)
	result.GapReasons = slices.Compact(result.GapReasons)
	for ref := range refs {
		result.EvidenceRefs = append(result.EvidenceRefs, ref)
	}
	return result, nil
}
func sourceGapAssociated(source requestSourceGap, rows []store.NetworkBindingSource) bool {
	// Missing or conflicting owner fields are not evidence of another source.
	// Keep them for the ordinary strict owner validator below, which leaves a
	// gap unknown. Only a different explicit source identity is out of scope.
	if source.CaptureSourceID == "" {
		return true
	}
	for _, row := range rows {
		// Child protocol scopes inherit the physical source across rule heads.
		// Missing parent/layer fields still leave a possibly related native source
		// applicable; the strict receipt verifier must retain it as unknown.
		if row.TunnelID != "" && source.NativeConnectionID != "" && source.NativeConnectionID == row.NativeConnectionID {
			return true
		}
		if row.TunnelID != "" && source.CaptureSourceID == row.TunnelID {
			return true
		}
		if row.CaptureID != "" && row.TunnelID == "" && source.CaptureSourceID == row.CaptureID {
			return true
		}
	}
	return false
}

// hostCaptureSourceForTransport resolves the category from the original root
// producer, not from an Android-shaped connection ID. The connection association
// and root must name the same capture under this exact source birth.
func (n *Netplane) hostCaptureSourceForTransport(ctx context.Context, workspace string, birth contracts.Binding, association []store.NetworkBindingSource, tunnel, native string) (string, bool, error) {
	rows := association
	if rows == nil {
		var err error
		if native != "" {
			rows, err = n.DB.NetworkNativeSourceAndRoots(ctx, workspace, birth.BindingID, native)
		} else {
			rows, err = n.DB.NetworkBindingSources(ctx, workspace, birth.BindingID)
		}
		if err != nil {
			return "", false, err
		}
	}
	connectionCapture := ""
	connectionGeneration := ""
	ordinaryConnection := false
	hostRootPresent := false
	rootKinds := map[string]store.NetworkSourceKind{}
	rootGenerations := map[string]string{}
	for _, row := range rows {
		if row.SourceBindingID != birth.BindingID || row.SourceRulesGeneration != birth.Revision {
			continue
		}
		switch row.SourceKind {
		case store.NetworkSourceHostCapture:
			if row.CaptureID == "" || row.SourceGeneration == "" || row.TunnelID != "" || row.NativeConnectionID != "" {
				return "", true, errors.New("HOST_CAPTURE_SOURCE_ROOT_INVALID")
			}
			if prior := rootKinds[row.CaptureID]; prior != "" && prior != row.SourceKind {
				return "", true, errors.New("NETWORK_SOURCE_ROOT_KIND_CHANGED")
			}
			if prior := rootGenerations[row.CaptureID]; prior != "" && prior != row.SourceGeneration {
				return "", true, errors.New("NETWORK_SOURCE_ROOT_GENERATION_CHANGED")
			}
			rootKinds[row.CaptureID] = row.SourceKind
			rootGenerations[row.CaptureID] = row.SourceGeneration
			hostRootPresent = true
		case store.NetworkSourceIngress:
			if row.TunnelID != tunnel || row.NativeConnectionID != native {
				continue
			}
			if row.CaptureID == "" {
				if connectionCapture != "" {
					return "", false, errors.New("NETWORK_INGRESS_CAPTURE_SOURCE_CONFLICT")
				}
				ordinaryConnection = true
				continue
			}
			if ordinaryConnection {
				return "", false, errors.New("NETWORK_INGRESS_CAPTURE_SOURCE_CONFLICT")
			}
			if row.SourceGeneration == "" {
				return "", false, errors.New("NETWORK_INGRESS_CAPTURE_SOURCE_MISSING")
			}
			if connectionCapture != "" && connectionCapture != row.CaptureID {
				return "", false, errors.New("NETWORK_INGRESS_CAPTURE_SOURCE_CONFLICT")
			}
			if connectionGeneration != "" && connectionGeneration != row.SourceGeneration {
				return "", false, errors.New("NETWORK_INGRESS_CAPTURE_GENERATION_CONFLICT")
			}
			connectionCapture = row.CaptureID
			connectionGeneration = row.SourceGeneration
		default:
			if row.CaptureID != "" {
				if prior := rootKinds[row.CaptureID]; prior != "" && prior != row.SourceKind {
					return "", false, errors.New("NETWORK_SOURCE_ROOT_KIND_CHANGED")
				}
				if prior := rootGenerations[row.CaptureID]; prior != "" && prior != row.SourceGeneration {
					return "", false, errors.New("NETWORK_SOURCE_ROOT_GENERATION_CHANGED")
				}
				rootKinds[row.CaptureID] = row.SourceKind
				rootGenerations[row.CaptureID] = row.SourceGeneration
			}
		}
	}
	if connectionCapture == "" {
		if hostRootPresent && !ordinaryConnection {
			return "", true, errors.New("HOST_CAPTURE_CONNECTION_SOURCE_MISSING")
		}
		return "", false, nil
	}
	kind := rootKinds[connectionCapture]
	if kind == "" {
		return "", false, errors.New("NETWORK_SOURCE_ROOT_MISSING")
	}
	if kind != store.NetworkSourceHostCapture {
		return "", false, nil
	}
	if connectionGeneration != birth.BindingID || rootGenerations[connectionCapture] != connectionGeneration {
		return "", true, errors.New("HOST_CAPTURE_SOURCE_GENERATION_CHANGED")
	}
	return connectionCapture, true, nil
}

func hostCaptureTCPTerminalEvidenceRefs(terminal *hostCaptureTCPTerminal) []string {
	if terminal == nil {
		return nil
	}
	return []string{
		terminal.Selected.EvidenceID,
		terminal.Connected.EvidenceID,
		terminal.Closed.EvidenceID,
	}
}

// A framing receipt covers the entire source, including requests selected
// under earlier or later rule heads. Only explicitly linked Flow rows count.
func (n *Netplane) receiptRuleBindings(ctx context.Context, w string, birth contracts.Binding, tunnel, native string) ([]contracts.Binding, error) {
	rows, err := n.DB.NetworkBindingSources(ctx, w, birth.BindingID)
	if err != nil {
		return nil, err
	}
	var source *store.NetworkBindingSource
	for _, row := range rows {
		if row.SourceBindingID == birth.BindingID && row.TunnelID == tunnel && row.NativeConnectionID == native {
			if source != nil && source.SourceID != row.SourceID {
				return nil, errors.New("NETWORK_SOURCE_RECEIPT_CONFLICT")
			}
			value := row
			source = &value
		}
	}
	if source == nil {
		return nil, nil
	}
	linked, err := n.DB.NetworkSourceBindings(ctx, w, source.SourceID)
	if err != nil {
		return nil, err
	}
	result := []contracts.Binding{}
	for _, row := range linked {
		if row.SourceBindingID != birth.BindingID || row.SourceRulesGeneration != birth.Revision || row.SessionID != birth.SessionID || row.DeviceID != birth.DeviceID || row.GrantHash != source.GrantHash || row.TunnelID != tunnel || row.NativeConnectionID != native {
			return nil, errors.New("NETWORK_SOURCE_RECEIPT_OWNER_CHANGED")
		}
		var b contracts.Binding
		if _, err = n.DB.GetInWorkspace(ctx, "binding", row.BindingID, w, &b); err != nil {
			return nil, err
		}
		if b.SessionID != row.SessionID || b.DeviceID != row.DeviceID || b.Revision != row.RulesGeneration || b.OwnerScope != row.OwnerScope || b.OwnerID != row.OwnerID || b.AttemptID != row.AttemptID {
			return nil, errors.New("NETWORK_SOURCE_RULES_OWNER_CHANGED")
		}
		result = append(result, b)
	}
	return result, nil
}
func (n *Netplane) verifyFlowSource(ctx context.Context, w string, flow contracts.Flow, birth contracts.Binding, tunnel, native string) (bool, error) {
	link, err := n.DB.GetNetworkFlowSource(ctx, w, flow.FlowID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if link.BindingID != flow.BindingID || link.SessionID != flow.SessionID || link.DeviceID != flow.DeviceID || link.RulesGeneration != flow.Generation || link.SourceBindingID != birth.BindingID || link.SourceRulesGeneration != birth.Revision || link.TunnelID != tunnel || link.NativeConnectionID != native {
		return false, errors.New("NETWORK_FLOW_SOURCE_OWNER_CHANGED")
	}
	var row store.NetworkBindingSource
	if _, err = n.DB.GetInWorkspace(ctx, "network_binding_source", store.NetworkBindingSourceID(w, flow.BindingID, link.SourceID), w, &row); err != nil {
		return false, err
	}
	if row.SourceID != link.SourceID || row.SourceBindingID != link.SourceBindingID || row.SourceRulesGeneration != link.SourceRulesGeneration || row.BindingID != link.BindingID || row.RulesGeneration != link.RulesGeneration || row.GrantHash != link.GrantHash || row.SourceKind != link.SourceKind || row.CaptureID != link.CaptureID || row.SourceGeneration != link.SourceGeneration || row.TunnelID != link.TunnelID || row.NativeConnectionID != link.NativeConnectionID || row.OwnerScope != link.OwnerScope || row.OwnerID != link.OwnerID || row.AttemptID != link.AttemptID {
		return false, errors.New("NETWORK_FLOW_SOURCE_ASSOCIATION_CHANGED")
	}
	return true, nil
}

// Native journal ownership may predate a host TCP admitted after a rules edit.
// Follow exact capture/source relations to its original host receipt owner.
func (n *Netplane) transportSourceBinding(ctx context.Context, w string, birth contracts.Binding, native, tunnel string) (contracts.Binding, error) {
	var all []store.NetworkBindingSource
	if native != "" {
		rows, err := n.DB.NetworkNativeTransportSources(ctx, w, birth.BindingID, native)
		if err != nil {
			return birth, err
		}
		all = rows
	} else {
		rows, err := n.DB.NetworkBindingSources(ctx, w, birth.BindingID)
		if err != nil {
			return birth, err
		}
		all = append([]store.NetworkBindingSource{}, rows...)
		seenCapture := map[string]bool{}
		for _, row := range rows {
			if row.CaptureID == "" || seenCapture[row.CaptureID] {
				continue
			}
			seenCapture[row.CaptureID] = true
			linked, err := n.DB.NetworkCaptureBindings(ctx, w, row.CaptureID)
			if err != nil {
				return birth, err
			}
			all = append(all, linked...)
		}
	}
	var found *store.NetworkBindingSource
	for _, row := range all {
		if native != "" && row.NativeConnectionID != native || tunnel != "" && row.TunnelID != tunnel || row.TunnelID == "" {
			continue
		}
		if row.SessionID != birth.SessionID || row.DeviceID != birth.DeviceID || row.OwnerScope != birth.OwnerScope || row.OwnerID != birth.OwnerID || row.AttemptID != birth.AttemptID {
			continue
		}
		if found != nil && (found.SourceID != row.SourceID || found.SourceBindingID != row.SourceBindingID || found.SourceGeneration != row.SourceGeneration || found.GrantHash != row.GrantHash) {
			return birth, errors.New("NETWORK_TRANSPORT_SOURCE_CONFLICT")
		}
		value := row
		found = &value
	}
	if found == nil {
		return birth, nil
	}
	var owner contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", found.SourceBindingID, w, &owner); err != nil {
		return owner, err
	}
	if owner.SessionID != birth.SessionID || owner.DeviceID != birth.DeviceID || owner.Revision != found.SourceRulesGeneration || owner.OwnerScope != birth.OwnerScope || owner.OwnerID != birth.OwnerID || owner.AttemptID != birth.AttemptID {
		return owner, errors.New("NETWORK_TRANSPORT_SOURCE_OWNER_CHANGED")
	}
	return owner, nil
}
