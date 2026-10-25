package providers

// RuntimeProcessIdentity identifies an owned host tool process independently
// of PID reuse. It does not describe the phone's boot or native UI session.
type RuntimeProcessIdentity struct {
	PID, UID              int
	Seconds, Microseconds uint64
	Executable            string
}
