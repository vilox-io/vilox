// Package handoff hands the Engine's listening sockets from the daemon
// restarting to update to the version that replaces it, so the unix socket
// paths are never closed between them: the new process serves on the same
// sockets, and the old one stops accepting and finishes what it has.
//
// The daemon handing over Opens an Offer: a unix socket in a folder only its
// user can enter, named in a pointer file in the runtime registry. The new
// process Takes it: it connects, says hello, and is sent the listening
// sockets (SCM_RIGHTS) with a Meta; once it serves on them, it Acks, and the
// process before lets go. Handover is darwin-only; elsewhere Open answers
// ErrUnsupported and Take finds nothing.
package handoff

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// ErrUnsupported is Open's error where a socket can't be handed to another
// process.
var ErrUnsupported = errors.New("handing the listeners over isn't supported here")

// pointerName is the pointer file in the runtime registry.
const pointerName = "handover.json"

// pointerFresh is how long an Offer's pointer is taken: one older is a
// handover that gave up (Offer.Close removes it; a crash may not).
const pointerFresh = 2 * time.Minute

// pointer is what the pointer file says.
type pointer struct {
	PID  int       `json:"pid"`
	Sock string    `json:"sock"`
	Exe  string    `json:"exe"`
	At   time.Time `json:"at"`
}

// Hello is what the new process says it is.
type Hello struct {
	PID     int    `json:"pid"`
	Version string `json:"version"`
}

// Meta comes with the sockets handed over.
type Meta struct {
	// Socket is the restricted listener's path.
	Socket string `json:"socket"`
	// OperatorSocket is the operator listener's path.
	OperatorSocket string `json:"operatorSocket"`
	// Version is the handing-over daemon's payload version.
	Version string `json:"version"`
	// PID is the handing-over daemon.
	PID int `json:"pid"`
}

// ackLine is what Ack writes.
const ackLine = "serving\n"

// readPointer is the Offer named in dir, if one is there, fresh, from a
// process still running and not this one. The exe value is not part of the
// decision: vilox hands over across versions/ trees, so equality would reject
// the exact update this protocol exists for, and basename equality would add
// no meaningful proof beyond the parent-side PID/version check.
func readPointer(dir string) (pointer, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, pointerName))
	if err != nil {
		return pointer{}, false
	}
	var p pointer
	if json.Unmarshal(raw, &p) != nil || p.Sock == "" || p.PID <= 0 || p.PID == os.Getpid() {
		return pointer{}, false
	}
	if time.Since(p.At) > pointerFresh || p.At.After(time.Now().Add(time.Minute)) {
		return pointer{}, false
	}
	if !alive(p.PID) {
		return pointer{}, false
	}
	return p, true
}

// alive is whether a process pid is running.
func alive(pid int) bool {
	err := syscallKill(pid, 0)
	return err == nil || errors.Is(err, errPerm)
}
