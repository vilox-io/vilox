// Package baselineasset validates shared visual baseline snapshots without
// approving them, observing a device, or changing an execution definition.
package baselineasset

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"strconv"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

func invalid(detail string) error {
	return fmt.Errorf("BASELINE_SOURCE_INVALID: %s", detail)
}

// Decode validates the original source before constructing its typed value.
// The caller retains raw unchanged when computing its shared version identity.
func Decode(raw []byte) (contracts.BaselineSource, []byte, error) {
	var source contracts.BaselineSource
	var value any
	if err := contracts.DecodeJSON(raw, &value); err != nil || contracts.Validate("BaselineSource", value) != nil {
		return source, nil, invalid("the complete BaselineSource is required")
	}
	if err := contracts.DecodeJSON(raw, &source); err != nil {
		return source, nil, invalid("the source cannot be decoded")
	}
	data, err := base64.StdEncoding.DecodeString(source.Evidence.Base64)
	if err != nil {
		return source, nil, invalid("the original screenshot base64 is invalid")
	}
	if err := validate(source, data); err != nil {
		return source, nil, err
	}
	return source, data, nil
}

// FromEvidence uses an existing owned evidence read without decoding another
// copy of its bytes. The caller keeps that read reservation through output.
func FromEvidence(approval contracts.BaselineApproval, item contracts.EvidenceItem, declared contracts.BaselineContext, data []byte) (contracts.BaselineSource, error) {
	// Validate only metadata here. Re-encoding the complete base64 payload for
	// schema validation would make additional screenshot-sized copies outside
	// the original evidence read's output reservation.
	if contracts.Validate("BaselineApproval", approval) != nil || contracts.Validate("EvidenceItem", item) != nil || contracts.Validate("BaselineContext", declared) != nil {
		return contracts.BaselineSource{}, invalid("the complete approval, evidence and declared context are required")
	}
	source := contracts.BaselineSource{ImportedApproval: approval, Evidence: contracts.EvidencePayload{Item: item, Base64: base64.StdEncoding.EncodeToString(data)}, DeclaredContext: declared}
	return source, validate(source, data)
}

func validate(source contracts.BaselineSource, data []byte) error {
	approval := source.ImportedApproval
	for _, field := range []string{approval.BaselineID, approval.WorkspaceID, approval.Name, approval.EvidenceID, approval.AcceptedBy, approval.AcceptedAt} {
		if strings.TrimSpace(field) == "" {
			return invalid("the original approval identity is required")
		}
	}
	if _, err := time.Parse(time.RFC3339Nano, approval.AcceptedAt); err != nil {
		return invalid("the original approval time must be an RFC3339 timestamp")
	}
	item := source.Evidence.Item
	size, err := strconv.ParseInt(item.Size, 10, 64)
	if err != nil || len(data) == 0 || size != int64(len(data)) || item.Kind != "screenshot" || item.Truncated || item.Availability != "available" || item.EvidenceID != approval.EvidenceID || item.WorkspaceID != approval.WorkspaceID || item.Hash != approval.Hash || digest.Hash(data) != item.Hash {
		return invalid("the available screenshot bytes must match the approval and evidence identity")
	}
	declared := source.DeclaredContext
	for _, field := range []string{declared.AppID, declared.AppVersion, declared.DeviceID, declared.Orientation, declared.Locale, declared.Theme, declared.PageState, declared.SourceReference, declared.ExpectationSource, declared.ApprovalNote} {
		if strings.TrimSpace(field) == "" {
			return invalid("explicit app, device, presentation, page state and expected basis declarations are required")
		}
	}
	if declared.SourceType == "old_version_reference" && strings.TrimSpace(declared.KnownDefectsExcluded) == "" {
		return invalid("an old-version reference requires an explicit known-defect exclusion declaration")
	}
	frame, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || int64(frame.Width) != declared.Width || int64(frame.Height) != declared.Height {
		return invalid("the image dimensions must match the declared resolution")
	}
	return nil
}
