package hub

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"dev.vilox/engine/internal/baselineasset"
	"dev.vilox/engine/internal/protodescriptor"
)

// Descriptor sources retain the existing extension bundle unchanged. Complete
// is its publisher's coverage declaration, separate from structural validity.
type descriptorVersionSource struct {
	Descriptor []byte          `json:"descriptorBase64"`
	Source     json.RawMessage `json:"source"`
	Complete   *bool           `json:"complete"`
}

func sourceObject(source string, out any) error {
	d := json.NewDecoder(strings.NewReader(source))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return fail("HUB_ASSET_SOURCE_INVALID")
	}
	return nil
}

func assetSourceError(detail string) error {
	return fmt.Errorf("%s: %w", detail, fail("HUB_ASSET_SOURCE_INVALID"))
}

// ValidateVersionSource checks the source to be shared, without importing it
// into an Engine, accepting a baseline, or changing any frozen execution plan.
func ValidateVersionSource(kind, source string) error {
	_, err := validateVersionSource(kind, source)
	return err
}

func validateVersionSource(kind, source string) (int64, error) {
	switch kind {
	case "case", "mock":
		return 0, nil
	case "descriptor":
		var bundle descriptorVersionSource
		if err := sourceObject(source, &bundle); err != nil || len(bundle.Descriptor) == 0 || bundle.Complete == nil {
			return 0, assetSourceError("descriptorBase64 and an explicit complete declaration are required")
		}
		var provenance map[string]json.RawMessage
		if err := json.Unmarshal(bundle.Source, &provenance); err != nil {
			return 0, assetSourceError("descriptor source provenance is required")
		}
		var kind, reference, hash string
		if json.Unmarshal(provenance["kind"], &kind) != nil || json.Unmarshal(provenance["reference"], &reference) != nil || json.Unmarshal(provenance["sha256"], &hash) != nil || strings.TrimSpace(kind) == "" || strings.TrimSpace(reference) == "" || hash != digest(bundle.Descriptor) {
			return 0, assetSourceError("descriptor source kind, reference and matching SHA-256 are required")
		}
		files, err := protodescriptor.Parse(bundle.Descriptor)
		if err != nil || files.NumFiles() == 0 {
			return 0, assetSourceError("descriptor bytes must contain a resolvable nonempty FileDescriptorSet")
		}
		return int64(len(bundle.Descriptor)), nil
	case "baseline":
		_, data, err := baselineasset.Decode([]byte(source))
		if err != nil {
			return 0, assetSourceError(err.Error())
		}
		return int64(len(data)), nil
	}
	return 0, assetSourceError("unsupported version kind")
}

// ValidateVersion verifies immutable source integrity before a caller writes
// it. Source semantics are checked at publication; reads do not recompile the
// persisted descriptor. PublishedBy is the Hub publisher, not AcceptedBy.
func ValidateVersion(version Version) error {
	if version.SHA256 != digest([]byte(version.Source)) {
		return fail("HUB_VERSION_CHANGED")
	}
	if (version.Kind == "descriptor" || version.Kind == "baseline") && version.PublishedBy == "" {
		return fail("HUB_VERSION_CHANGED")
	}
	return nil
}
