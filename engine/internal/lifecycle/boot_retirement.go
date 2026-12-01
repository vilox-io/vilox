package lifecycle

// KernelBootObservation is a platform read made on one verified debug carrier.
// It proves a kernel generation, never a command's historical outcome.
type KernelBootObservation struct {
	PlatformIdentityRef string `json:"platformIdentityRef"`
	RuntimeKind         string `json:"runtimeKind"`
	DebugTarget         string `json:"debugTarget"`
	CarrierID           string `json:"carrierId"`
	Before              string `json:"before"`
	After               string `json:"after"`
}
