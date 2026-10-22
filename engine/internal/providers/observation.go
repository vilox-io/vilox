package providers

import (
	"bytes"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"image/png"
	"math"
	"strconv"
)

// ValidateObservation checks bytes and geometry at the trust boundary, before
// publishing readiness, masking, retaining evidence, or resolving input coordinates.
func ValidateObservation(o RawObservation, d contracts.Device) error {
	if o.TreeStructure != "hierarchical" && o.TreeStructure != "flat" {
		return errors.New("NATIVE_TREE_STRUCTURE_INVALID")
	}
	if o.ProviderInstance != d.ProviderInstance || o.Epoch != d.Epoch || o.AppContext == "" {
		return errors.New("NATIVE_OBSERVATION_IDENTITY_MISMATCH")
	}
	if seq, err := strconv.ParseUint(o.CaptureSeq, 10, 64); err != nil || seq == 0 {
		return errors.New("NATIVE_CAPTURE_SEQUENCE_INVALID")
	}
	if len(o.Screenshot) == 0 || len(o.Screenshot) > 32<<20 {
		return errors.New("NATIVE_SCREENSHOT_BUDGET")
	}
	config, err := png.DecodeConfig(bytes.NewReader(o.Screenshot))
	if err != nil || config.Width < 1 || config.Height < 1 || int64(config.Width)*int64(config.Height) > 40_000_000 {
		return errors.New("NATIVE_SCREENSHOT_INVALID")
	}
	numbers := func(key string, count int) ([]float64, bool) {
		raw, err := json.Marshal(o.Viewport[key])
		var values []float64
		if err != nil || json.Unmarshal(raw, &values) != nil || len(values) != count {
			return nil, false
		}
		for _, v := range values {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, false
			}
		}
		return values, true
	}
	size, ok := numbers("physicalSize", 2)
	if !ok || size[0] != float64(config.Width) || size[1] != float64(config.Height) {
		return errors.New("NATIVE_SCREENSHOT_GEOMETRY_MISMATCH")
	}
	logical, ok := numbers("logicalSize", 2)
	if !ok || logical[0] <= 0 || logical[1] <= 0 {
		return errors.New("NATIVE_LOGICAL_GEOMETRY_INVALID")
	}
	transform, ok := numbers("transform", 6)
	if !ok || math.Abs(transform[0]*transform[3]-transform[1]*transform[2]) < 1e-9 {
		return errors.New("NATIVE_TRANSFORM_INVALID")
	}
	orientation, _ := o.Viewport["orientation"].(string)
	if orientation != "portrait" && orientation != "landscape" || orientation == "landscape" && size[0] <= size[1] || orientation == "portrait" && size[0] > size[1] {
		return errors.New("NATIVE_ORIENTATION_MISMATCH")
	}
	if err := validateObservationTree(o.Tree, o.TreeStructure, config.Width, config.Height); err != nil {
		return err
	}
	var capture contracts.NativeCaptureEvidence
	if contracts.Validate("NativeCaptureEvidence", o.Capture) != nil || contracts.DecodeJSON(o.Capture, &capture) != nil {
		return errors.New("NATIVE_CAPTURE_EVIDENCE_INVALID")
	}
	if capture.Source.JournalInstanceID != d.JournalInstanceID || capture.Source.ControllerBinding != d.ControllerBinding {
		return errors.New("NATIVE_CAPTURE_SOURCE_MISMATCH")
	}
	method := map[string]string{"android": "android-ax-bookends-v1", "ios": "ios-xctest-bookends-v1", "harmony": "harmony-uitest-bookends-v1"}[d.Platform]
	if capture.Method == "screen-only-v1" {
		if d.Platform != "ios" || len(o.Tree) != 0 || o.TreeComplete == nil || *o.TreeComplete || o.KeyboardVisible != nil || o.AppContext != "unknown" {
			return errors.New("NATIVE_SCREEN_ONLY_FACTS_INVALID")
		}
		return nil
	}
	if method == "" || capture.Method != method {
		return errors.New("NATIVE_CAPTURE_METHOD_MISMATCH")
	}
	if err := validateObservationTree(capture.PeerTree, o.TreeStructure, config.Width, config.Height); err != nil {
		return err
	}
	// Native compares its actual identities, fields and frame around the PNG.
	// The other materialized read must agree too; a malformed producer response
	// is not a typed UI-change signal and cannot authorize a read retry.
	// Compare canonical wire facts: absent/empty optional children have the
	// same representation, while unknown and known-false facts stay distinct.
	mainTree, mainErr := json.Marshal(o.Tree)
	peerTree, peerErr := json.Marshal(capture.PeerTree)
	if mainErr != nil || peerErr != nil || !bytes.Equal(mainTree, peerTree) {
		return errors.New("NATIVE_CAPTURE_PEER_MISMATCH")
	}
	return nil
}

func validateObservationTree(tree []contracts.UINode, structure string, width, height int) error {
	seen, count := map[string]bool{}, 0
	var walk func([]contracts.UINode, int) error
	walk = func(nodes []contracts.UINode, depth int) error {
		if depth > 64 {
			return errors.New("NATIVE_TREE_BUDGET")
		}
		for _, n := range nodes {
			if structure == "flat" && len(n.Children) != 0 {
				return errors.New("NATIVE_FLAT_TREE_HAS_DESCENDANTS")
			}
			count++
			if count > 10000 || n.NodeID == "" || seen[n.NodeID] {
				return errors.New("NATIVE_NODE_IDENTITY_INVALID")
			}
			seen[n.NodeID] = true
			if n.Visible == nil {
				return errors.New("NATIVE_NODE_VISIBILITY_UNCONFIRMED")
			}
			b := n.Bounds
			if len(b) != 4 || b[0] < 0 || b[1] < 0 || b[2] < b[0] || b[3] < b[1] || b[2] > int64(width) || b[3] > int64(height) {
				return errors.New("NATIVE_NODE_GEOMETRY_INVALID")
			}
			if err := walk(n.Children, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(tree, 0)
}
