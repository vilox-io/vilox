package runtimecontrol

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

type Instance struct {
	RuntimeID       string `json:"runtimeId"`
	RuntimeRoot     string `json:"runtimeRoot"`
	StoreID         string `json:"storeId"`
	StateRoot       string `json:"stateRoot"`
	Socket          string `json:"socket"`
	OperatorSocket  string `json:"operatorSocket"`
	PID             int    `json:"pid"`
	StartedAt       string `json:"startedAt"`
	Version         string `json:"version,omitempty"`
	BuildID         string `json:"buildId,omitempty"`
	ProtocolVersion string `json:"protocolVersion"`
	SchemaHash      string `json:"schemaHash"`
	Phase           string `json:"phase"`
	WebURL          string `json:"webURL,omitempty"`
}
type RuntimeSelection struct {
	Version        string `json:"version"`
	BuildID        string `json:"buildId"`
	InstallationID string `json:"installationId"`
}
type Status struct {
	Instance
	InFlight int               `json:"inFlight"`
	Selected *RuntimeSelection `json:"selected,omitempty"`
}
type Lifecycle struct {
	mu         sync.Mutex
	paths      Paths
	instance   Instance
	inflight   int
	lastDone   time.Time
	drained    chan struct{}
	exit       func()
	stopping   bool
	finalizing bool
	// ShutdownTimeout is configured by the composition root before serving.
	// It bounds only the drain of in-flight requests: domain shutdown owners
	// run after exit() on the serving path with their own budgets, so a slow
	// drain never eats the time their cleanup needs.
	ShutdownTimeout time.Duration
}

func NewLifecycle(paths Paths, instance Instance) (*Lifecycle, error) {
	// The instance records its own registry root: a stop confirmation must
	// resolve the instance record and engine lock under exactly this root,
	// never under whatever root the caller happened to select.
	instance.RuntimeRoot = paths.Root
	instance.Phase = "ready"
	drained := make(chan struct{})
	close(drained)
	c := &Lifecycle{paths: paths, instance: instance, drained: drained, ShutdownTimeout: 2 * time.Minute}
	return c, c.paths.Write("instance", instance)
}
func (c *Lifecycle) SetExit(exit func()) {
	c.exit = exit
}

// Begin and the transition to closing share one admission lock. The returned
// release includes response serialization and byte transfer, not just dispatch.
func (c *Lifecycle) Begin(allowClosing bool) (func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.finalizing || c.instance.Phase != "ready" && !allowClosing {
		return nil, ErrEngineClosing
	}
	if c.inflight == 0 {
		c.drained = make(chan struct{})
	}
	c.inflight++
	var once sync.Once
	return func() {
		once.Do(func() {
			c.mu.Lock()
			c.inflight--
			c.lastDone = time.Now()
			if c.inflight == 0 {
				close(c.drained)
			}
			c.mu.Unlock()
		})
	}, nil
}
func (c *Lifecycle) Status() Status {
	c.mu.Lock()
	status := Status{Instance: c.instance, InFlight: c.inflight}
	c.mu.Unlock()
	var installed Installed
	if err := c.paths.Read("active", &installed); err == nil {
		status.Selected = &RuntimeSelection{
			Version:        installed.Version,
			BuildID:        installed.BuildID,
			InstallationID: installed.InstallationID,
		}
	}
	return status
}

// QuietFor is Idle with the settle window honestly measured: true only when
// nothing is in flight and at least settle has passed since the last request
// finished. An Engine that never served a request counts as quiet.
func (c *Lifecycle) QuietFor(settle time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.instance.Phase != "ready" || c.inflight != 0 {
		return false
	}
	if c.lastDone.IsZero() {
		return true
	}
	return time.Since(c.lastDone) >= settle
}

// Closing reports whether the instance has begun its end: update decisions
// stop with it — a shutting-down Engine never starts a handover.
func (c *Lifecycle) Closing() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.instance.Phase != "ready"
}

// InFlight is the count of requests being served right now. It is the update
// loop's crisp transport fact: zero means the last byte of every answered
// call is with its client already.
func (c *Lifecycle) InFlight() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.inflight
}

// Stop marks the instance before returning a receipt. StartStop is called only
// after the response has been written.
func (c *Lifecycle) Stop(drain bool) (Status, error) {
	c.mu.Lock()
	if !drain && c.inflight > 0 {
		c.mu.Unlock()
		return c.Status(), errors.New("ENGINE_BUSY")
	}
	// The closing record obeys the same ownership rule as Stopped: a handover
	// successor publishes its own ready record while this generation is still
	// draining, and overwriting that with closing would tell every launcher
	// the service is leaving while its replacement already serves. When the
	// record names another runtime, this generation's stop is meaningless.
	var current Instance
	owned := true
	if readErr := c.paths.Read("instance", &current); readErr == nil && current.RuntimeID != c.instance.RuntimeID {
		owned = false
	}
	var err error
	if owned {
		// The closing record carries this generation's identity for the same
		// reason Stopped does: it is the last write before the drain, and a
		// successor that takes over mid-drain republishes its own ready record
		// over it — the record never claims a generation down while its
		// replacement is up.
		c.instance.Phase = "closing"
		err = c.paths.Write("instance", c.instance)
	}
	c.mu.Unlock()
	if !owned {
		return c.Status(), ErrEngineClosing
	}
	if err != nil {
		return Status{}, err
	}
	return c.Status(), nil
}
func (c *Lifecycle) StartStop() {
	c.mu.Lock()
	if c.stopping || c.finalizing || c.instance.Phase != "closing" {
		c.mu.Unlock()
		return
	}
	c.stopping = true
	c.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), c.ShutdownTimeout)
		defer cancel()
		// A cleanup request may enter while draining. Recheck the current counter
		// under the admission lock, then seal every domain request before exit;
		// a previously closed drained channel is not a final barrier. A drain
		// that outlives its budget never skips the exit: the serving path owns
		// domain shutdown after cancel and must run whether or not the last
		// request answered in time.
		var drainedCleanly bool
		for {
			c.mu.Lock()
			if ctx.Err() != nil || c.inflight == 0 {
				drainedCleanly = c.inflight == 0
				c.finalizing = true
				c.mu.Unlock()
				break
			}
			drained := c.drained
			c.mu.Unlock()
			select {
			case <-drained:
			case <-ctx.Done():
			}
		}
		if !drainedCleanly {
			slog.Error("engine drain timed out with requests in flight", "inFlight", c.InFlight())
		}
		c.mu.Lock()
		c.stopping = false
		c.mu.Unlock()
		if c.exit != nil {
			c.exit()
		}
	}()
}

func (c *Lifecycle) Stopped(result error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := c.instance
	if result != nil {
		next.Phase = "interrupted"
	} else {
		next.Phase = "stopped"
	}
	// The instance record belongs to whichever generation wrote it last. A
	// handover ends this process after its successor has already published
	// its own ready record, and writing stopped over that would tell every
	// launcher the Engine is down while it serves — the one stale-write
	// that turns a clean takeover into a false death certificate. The
	// runtimeId is the ownership fact: when the record names another
	// generation, this one's end leaves the record alone.
	var current Instance
	if readErr := c.paths.Read("instance", &current); readErr == nil && current.RuntimeID != c.instance.RuntimeID {
		c.instance = next
		return nil
	}
	if err := c.paths.Write("instance", next); err != nil {
		return err
	}
	c.instance = next
	return nil
}
