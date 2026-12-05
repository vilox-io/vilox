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
	StoreID         string `json:"storeId"`
	StateRoot       string `json:"stateRoot"`
	Socket          string `json:"socket"`
	OperatorSocket  string `json:"operatorSocket"`
	PID             int    `json:"pid"`
	StartedAt       string `json:"startedAt"`
	ProtocolVersion string `json:"protocolVersion"`
	SchemaHash      string `json:"schemaHash"`
	Phase           string `json:"phase"`
	WebURL          string `json:"webURL,omitempty"`
}
type Status struct {
	Instance
	InFlight int `json:"inFlight"`
}
type Lifecycle struct {
	mu         sync.Mutex
	paths      Paths
	instance   Instance
	inflight   int
	drained    chan struct{}
	shutdown   func(context.Context) error
	exit       func()
	stopping   bool
	finalizing bool
	// ShutdownTimeout is configured by the composition root before serving.
	// It bounds this observation, never the lifetime of a domain shutdown owner.
	ShutdownTimeout time.Duration
}

func NewLifecycle(paths Paths, instance Instance) (*Lifecycle, error) {
	instance.Phase = "ready"
	drained := make(chan struct{})
	close(drained)
	c := &Lifecycle{paths: paths, instance: instance, drained: drained, ShutdownTimeout: 2 * time.Minute}
	return c, c.paths.Write("instance", instance)
}
func (c *Lifecycle) SetShutdown(shutdown func(context.Context) error, exit func()) {
	c.shutdown = shutdown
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
			if c.inflight == 0 {
				close(c.drained)
			}
			c.mu.Unlock()
		})
	}, nil
}
func (c *Lifecycle) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Status{Instance: c.instance, InFlight: c.inflight}
}

// Stop marks the instance before returning a receipt. StartStop is called only
// after the response has been written.
func (c *Lifecycle) Stop(drain bool) (Status, error) {
	c.mu.Lock()
	if !drain && c.inflight > 0 {
		c.mu.Unlock()
		return c.Status(), errors.New("ENGINE_BUSY")
	}
	c.instance.Phase = "closing"
	err := c.paths.Write("instance", c.instance)
	c.mu.Unlock()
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
		var err error
		// A cleanup request may enter while draining. Recheck the current counter
		// under the admission lock, then seal every domain request before closing
		// services; a previously closed drained channel is not a final barrier.
		for {
			c.mu.Lock()
			err = ctx.Err()
			if err == nil && c.inflight == 0 {
				c.finalizing = true
				c.mu.Unlock()
				break
			}
			drained := c.drained
			c.mu.Unlock()
			if err != nil {
				break
			}
			select {
			case <-drained:
			case <-ctx.Done():
			}
		}
		if err == nil && c.shutdown != nil {
			err = c.shutdown(ctx)
		}
		c.mu.Lock()
		c.stopping = false
		c.mu.Unlock()
		if err != nil {
			slog.Error("engine shutdown failed", "error", err)
		}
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
	if err := c.paths.Write("instance", next); err != nil {
		return err
	}
	c.instance = next
	return nil
}
