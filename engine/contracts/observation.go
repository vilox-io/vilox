package contracts

import device "github.com/vilox-io/vilox-device/contracts"

const (
	ObserveTree     = device.ObserveTree
	ObservePixels   = device.ObservePixels
	ObserveCombined = device.ObserveCombined
)

func ObservationHasTree(projection ObservationProjection) bool {
	return device.ObservationHasTree(projection)
}

func ObservationHasPixels(projection ObservationProjection) bool {
	return device.ObservationHasPixels(projection)
}

// HasProtectedInput follows Device's policy for visible secure and unclassified editors.
func HasProtectedInput(nodes []UINode) bool {
	return device.HasProtectedInput(nodes)
}
