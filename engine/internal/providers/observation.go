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
	seen, count := map[string]bool{}, 0
	var walk func([]contracts.UINode, int) error
	walk = func(nodes []contracts.UINode, depth int) error {
		if depth > 64 {
			return errors.New("NATIVE_TREE_BUDGET")
		}
		for _, n := range nodes {
			count++
			if count > 10000 || n.NodeID == "" || seen[n.NodeID] {
				return errors.New("NATIVE_NODE_IDENTITY_INVALID")
			}
			seen[n.NodeID] = true
			b := n.Bounds
			if len(b) != 4 || b[0] < 0 || b[1] < 0 || b[2] < b[0] || b[3] < b[1] || b[2] > int64(config.Width) || b[3] > int64(config.Height) {
				return errors.New("NATIVE_NODE_GEOMETRY_INVALID")
			}
			if err := walk(n.Children, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(o.Tree, 0)
}
