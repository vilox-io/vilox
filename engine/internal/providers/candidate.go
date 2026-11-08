package providers

import (
	"encoding/json"
	"errors"
	"math"
	"strconv"

	"dev.vilox/engine/internal/contracts"
)

// ValidateCandidate accepts readiness facts only. A candidate has no pixels,
// retained input target, observation ID, or permission to dispatch an input.
func ValidateCandidate(c contracts.NativeCandidate, d contracts.Device, options CaptureOptions) error {
	if c.SessionID == "" || c.SessionID != d.SessionID || c.AppContext == "" {
		return errors.New("NATIVE_CANDIDATE_IDENTITY_MISMATCH")
	}
	if seq, err := strconv.ParseUint(c.CaptureSeq, 10, 64); err != nil || seq == 0 {
		return errors.New("NATIVE_CAPTURE_SEQUENCE_INVALID")
	}
	if c.TreeStructure != "hierarchical" && c.TreeStructure != "flat" {
		return errors.New("NATIVE_TREE_STRUCTURE_INVALID")
	}
	width, height, err := validateViewport(c.Viewport)
	if err != nil {
		return err
	}
	// A scoped query needs complete structure, not visibility for unrelated nodes.
	// The selector and requested value still reject unknown facts at consumption.
	return validateNativeTree(c.Tree, c.TreeStructure, width, height, options.NeedsVisibility() && len(options.Selectors) == 0)
}

func validateViewport(view map[string]any) (int, int, error) {
	numbers := func(key string, count int) ([]float64, bool) {
		raw, err := json.Marshal(view[key])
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
	if !ok || size[0] < 1 || size[1] < 1 || size[0] != math.Trunc(size[0]) || size[1] != math.Trunc(size[1]) || size[0]*size[1] > 40_000_000 {
		return 0, 0, errors.New("NATIVE_PHYSICAL_GEOMETRY_INVALID")
	}
	logical, ok := numbers("logicalSize", 2)
	if !ok || logical[0] <= 0 || logical[1] <= 0 {
		return 0, 0, errors.New("NATIVE_LOGICAL_GEOMETRY_INVALID")
	}
	transform, ok := numbers("transform", 6)
	if !ok || math.Abs(transform[0]*transform[3]-transform[1]*transform[2]) < 1e-9 {
		return 0, 0, errors.New("NATIVE_TRANSFORM_INVALID")
	}
	orientation, _ := view["orientation"].(string)
	if orientation != "portrait" && orientation != "landscape" || orientation == "landscape" && size[0] <= size[1] || orientation == "portrait" && size[0] > size[1] {
		return 0, 0, errors.New("NATIVE_ORIENTATION_MISMATCH")
	}
	return int(size[0]), int(size[1]), nil
}
