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
// pixels or text. Some platforms report "unknown" for all editable controls.
func HasProtectedInput(nodes []UINode) bool {
	for _, node := range nodes {
		if node.Visible != nil && !*node.Visible {
			continue
		}
		if node.InputProtection == "protected" || HasProtectedInput(node.Children) {
			return true
		}
	}
	return false
}
