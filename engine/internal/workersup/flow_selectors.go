package workersup

import (
	"bytes"
	"dev.vilox/engine/internal/contracts"
	uiselect "dev.vilox/engine/internal/selector"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
)

var flowSourceDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)

var errFlowSelectors = errors.New("FLOW_SELECTOR_DECLARATION_INVALID")

type flowSelectorDeclaration struct {
	Kind       string            `json:"kind"`
	SourceHash string            `json:"sourceHash"`
	Path       *string           `json:"path,omitempty"`
	Source     *string           `json:"source,omitempty"`
	Selectors  []json.RawMessage `json:"selectors"`
}

// These are exact keys from Worker assets, not runtime-install paths. Preserve
// legitimate author spellings such as ./saved.flow.yaml; collection has already
// resolved them inside its workspace. No declaration may escape that grammar.
func flowSourceAssetPath(value string) bool {
	if value == "" || strings.HasPrefix(value, "/") || strings.ContainsRune(value, 0) {
		return false
	}
	for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return false
		}
	}
	return true
}

// These declarations are compiler output from this Worker collection,
// like its manifest and obligations. This validates the output and binds it to
// frozen source bytes; it is not another Flow parser or an analysis of dynamic
// test bodies. Engine's one selector compiler supplies all RE2 semantics.
func validateFlowSelectors(snapshot Snapshot, directSource string) error {
	var declarations []flowSelectorDeclaration
	decoder := json.NewDecoder(bytes.NewReader(snapshot.FlowSelectors))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&declarations); err != nil || declarations == nil || len(declarations) > 4096 {
		return errFlowSelectors
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errFlowSelectors
	}
	seen := map[string]bool{}
	directFound := directSource == ""
	for _, declaration := range declarations {
		if !flowSourceDigest.MatchString(declaration.SourceHash) || declaration.Selectors == nil || len(declaration.Selectors) > 1000 {
			return errFlowSelectors
		}
		var source []byte
		var identity string
		switch declaration.Kind {
		case "asset":
			if declaration.Path == nil || declaration.Source != nil || !flowSourceAssetPath(*declaration.Path) {
				return errFlowSelectors
			}
			asset, exists := snapshot.Assets[*declaration.Path]
			if !exists || asset.Path != *declaration.Path || asset.Hash != declaration.SourceHash {
				return errFlowSelectors
			}
			var err error
			source, err = base64.StdEncoding.Strict().DecodeString(asset.Base64)
			if err != nil {
				return errFlowSelectors
			}
			identity = "asset:" + *declaration.Path
			if directSource != "" && *declaration.Path == "case.flow.yaml" && string(source) == directSource {
				directFound = true
			}
		case "inline":
			if declaration.Source == nil || declaration.Path != nil {
				return errFlowSelectors
			}
			source = []byte(*declaration.Source)
			identity = "inline:" + declaration.SourceHash
		default:
			return errFlowSelectors
		}
		if seen[identity] || Hash(source) != declaration.SourceHash {
			return errFlowSelectors
		}
		seen[identity] = true
		for _, raw := range declaration.Selectors {
			var selector any
			if err := contracts.DecodeJSON(raw, &selector); err != nil {
				return errFlowSelectors
			}
			if err := uiselect.Validate(selector); err != nil {
				return err
			}
		}
	}
	if !directFound {
		return errFlowSelectors
	}
	return nil
}
