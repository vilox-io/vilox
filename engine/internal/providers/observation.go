package providers

import (
	"bytes"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"image/png"
	"strconv"
)

// ValidateObservation checks bytes and geometry at the trust boundary, before
// publishing readiness, retaining evidence, or resolving input coordinates.
func ValidateObservation(o RawObservation, d contracts.Device) error {
	if o.Projection != contracts.ObserveTree && o.Projection != contracts.ObservePixels && o.Projection != contracts.ObserveCombined {
		return errors.New("NATIVE_OBSERVATION_PROJECTION_INVALID")
	}
	hasTree, hasPixels := contracts.ObservationHasTree(o.Projection), contracts.ObservationHasPixels(o.Projection)
	if hasTree && o.TreeStructure != "hierarchical" && o.TreeStructure != "flat" {
		return errors.New("NATIVE_TREE_STRUCTURE_INVALID")
	}
	if o.SessionID == "" || o.SessionID != d.SessionID || o.AppContext == "" {
		return errors.New("NATIVE_OBSERVATION_IDENTITY_MISMATCH")
	}
	if seq, err := strconv.ParseUint(o.CaptureSeq, 10, 64); err != nil || seq == 0 {
		return errors.New("NATIVE_CAPTURE_SEQUENCE_INVALID")
	}
	width, height, err := validateViewport(o.Viewport)
	if err != nil {
		return err
	}
	if hasPixels {
		if len(o.Screenshot) == 0 || len(o.Screenshot) > 32<<20 {
			return errors.New("NATIVE_SCREENSHOT_BUDGET")
		}
		config, err := png.DecodeConfig(bytes.NewReader(o.Screenshot))
		if err != nil || config.Width < 1 || config.Height < 1 || int64(config.Width)*int64(config.Height) > 40_000_000 {
			return errors.New("NATIVE_SCREENSHOT_INVALID")
		}
		if width != config.Width || height != config.Height {
			return errors.New("NATIVE_SCREENSHOT_GEOMETRY_MISMATCH")
		}
	} else if len(o.Screenshot) != 0 {
		return errors.New("NATIVE_UNREQUESTED_PIXELS")
	}
	if hasTree {
		if err := validateObservationTree(o.Tree, o.TreeStructure, width, height); err != nil {
			return err
		}
	} else if len(o.Tree) != 0 || o.TreeStructure != "" || o.TreeComplete != nil || o.KeyboardVisible != nil {
		return errors.New("NATIVE_UNREQUESTED_TREE")
	}
	var capture contracts.NativeCaptureEvidence
	if contracts.Validate("NativeCaptureEvidence", o.Capture) != nil || contracts.DecodeJSON(o.Capture, &capture) != nil {
		return errors.New("NATIVE_CAPTURE_EVIDENCE_INVALID")
	}
	if capture.Source.SessionID != d.SessionID {
		return errors.New("NATIVE_CAPTURE_SOURCE_MISMATCH")
	}
	if o.Projection == contracts.ObserveTree {
		if capture.Method != "tree-only-v1" {
			return errors.New("NATIVE_CAPTURE_METHOD_MISMATCH")
		}
		return nil
	}
	if o.Projection == contracts.ObservePixels {
		if capture.Method != "pixels-only-v1" {
			return errors.New("NATIVE_CAPTURE_METHOD_MISMATCH")
		}
		return nil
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
	if err := validateObservationTree(capture.PeerTree, o.TreeStructure, width, height); err != nil {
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
	return validateNativeTree(tree, structure, width, height, true)
}

func validateNativeTree(tree []contracts.UINode, structure string, width, height int, requireVisibility bool) error {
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
			if requireVisibility && n.Visible == nil {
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
