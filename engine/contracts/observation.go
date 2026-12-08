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
