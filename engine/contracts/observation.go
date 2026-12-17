package contracts

const (
	ObserveTree     ObservationProjection = "tree"
	ObservePixels   ObservationProjection = "pixels"
	ObserveCombined ObservationProjection = "combined"
)

func ObservationHasTree(projection ObservationProjection) bool {
	return projection == ObserveTree || projection == ObserveCombined
}

func ObservationHasPixels(projection ObservationProjection) bool {
	return projection == ObservePixels || projection == ObserveCombined
}

// HasProtectedInput checks the full observation before a model receives
// pixels or text. An editable control without a proven public input policy is
// protected as well: platforms that cannot identify secure editors often
// report "unknown" or omit inputProtection.
func HasProtectedInput(nodes []UINode) bool {
	for _, node := range nodes {
		if node.Visible != nil && !*node.Visible {
			continue
		}
		editable := node.Editable != nil && *node.Editable
		unknown := editable && (node.InputProtection == "" || node.InputProtection == "unknown")
		if node.InputProtection == "protected" || unknown || HasProtectedInput(node.Children) {
			return true
		}
	}
	return false
}
