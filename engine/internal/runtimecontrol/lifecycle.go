package runtimecontrol

import (
	"context"
	"errors"
	"sync"
	"time"
)

type Resource struct {
	Kind        string `json:"kind"`
	ID          string `json:"id"`
	WorkspaceID string `json:"workspaceId,omitempty"`
}
type Instance struct {
	RuntimeID                 string     `json:"runtimeId"`
	StoreID                   string     `json:"storeId"`
	StateRoot                 string     `json:"stateRoot"`
	Socket                    string     `json:"socket"`
	OperatorSocket            string     `json:"operatorSocket"`
	PID                       int        `json:"pid"`
	StartedAt                 string     `json:"startedAt"`
	ProtocolVersion           string     `json:"protocolVersion"`
	SchemaHash                string     `json:"schemaHash"`
	PayloadID                 string     `json:"payloadId"`
	Phase                     string     `json:"phase"`
	ShutdownID                string     `json:"shutdownId,omitempty"`
	Reason                    string     `json:"reason,omitempty"`
	WebURL                    string     `json:"webURL,omitempty"`
	PendingResources          []Resource `json:"pendingResources,omitempty"`
	PendingResourcesTruncated bool       `json:"pendingResourcesTruncated,omitempty"`
}
type Status struct {
	Instance
	Resources []Resource `json:"resources"`
	InFlight  int        `json:"inFlight"`
}
type Lifecycle struct {
	mu         sync.Mutex
	paths      Paths
	instance   Instance
	inflight   int
	drained    chan struct{}
	resources  func(context.Context) ([]Resource, error)
	shutdown   func(context.Context) error
	exit       func()
	stopping   bool
	finalizing bool
	// ShutdownTimeout is configured by the composition root before serving.
	// It bounds this observation, never the lifetime of a domain shutdown owner.
	ShutdownTimeout time.Duration
}

func NewLifecycle(paths Paths, instance Instance, resources func(context.Context) ([]Resource, error)) (*Lifecycle, error) {
	instance.Phase = "ready"
	drained := make(chan struct{})
	close(drained)
	c := &Lifecycle{paths: paths, instance: instance, drained: drained, resources: resources, ShutdownTimeout: 2 * time.Minute}
	return c, c.paths.Write("instance", instance)
}
func (c *Lifecycle) SetShutdown(shutdown func(context.Context) error, exit func()) {
	c.shutdown = shutdown
	c.exit = exit
}

// Begin and the transition to closing share one admission lock. The returned
// release includes response serialization and byte transfer, not just dispatch.
func (c *Lifecycle) Begin(closure bool) (func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.finalizing || c.instance.Phase != "ready" && !closure {
		return nil, errors.New("ENGINE_CLOSING")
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
func (c *Lifecycle) inventory(ctx context.Context) ([]Resource, error) {
	if c.resources == nil {
		return []Resource{}, nil
	}
	resources, err := c.resources(ctx)
	if err != nil {
		return nil, errors.New("RUNTIME_RESOURCES_UNCONFIRMED")
	}
	return resources, nil
}
func (c *Lifecycle) Status(ctx context.Context) (Status, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	resources, err := c.inventory(ctx)
	return Status{Instance: c.instance, Resources: resources, InFlight: c.inflight}, err
}

// Stop marks the exact instance before returning a receipt. StartStop is called
// only after the response has been written. Retrying this shutdown never creates
// another cancellation owner and cannot turn an unknown operation into success.
func (c *Lifecycle) Stop(ctx context.Context, expected string, drain bool) (Status, error) {
	c.mu.Lock()
	if expected != c.instance.RuntimeID {
		c.mu.Unlock()
		return Status{}, errors.New("RUNTIME_ID_MISMATCH")
	}
	resources, err := c.inventory(ctx)
	if err != nil {
		c.mu.Unlock()
		return Status{}, err
	}
	if !drain && (len(resources) > 0 || c.inflight > 0) {
		c.mu.Unlock()
		status, _ := c.Status(ctx)
		return status, errors.New("ENGINE_BUSY")
	}
	if c.instance.Phase == "ready" {
		c.instance.ShutdownID = ID("shutdown")
	}
	c.instance.Phase = "closing"
	c.instance.Reason = "explicit_stop"
	err = c.paths.Write("instance", c.instance)
	c.mu.Unlock()
	if err != nil {
		return Status{}, err
	}
	return c.Status(ctx)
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
		if err == nil {
			var resources []Resource
			resources, err = c.inventory(ctx)
			if err == nil {
				err = c.RecordPendingResources(resources)
			}
		}
		c.mu.Lock()
		c.stopping = false
		if err != nil {
			c.finalizing = false
			c.instance.Phase = "needs_attention"
			c.instance.Reason = "RESOURCE_CLOSURE_UNCONFIRMED"
			_ = c.paths.Write("instance", c.instance)
			c.mu.Unlock()
			return
		}
		c.mu.Unlock()
		if c.exit != nil {
			c.exit()
		}
	}()
}

// RecordPendingResources preserves recovery obligations after local producers
// have closed. They are not proof of an operation's outcome or resource release.
func (c *Lifecycle) RecordPendingResources(resources []Resource) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := c.instance
	const limit = 1000
	next.PendingResourcesTruncated = len(resources) > limit
	if len(resources) > limit {
		resources = resources[:limit]
	}
	next.PendingResources = append([]Resource(nil), resources...)
	if err := c.paths.Write("instance", next); err != nil {
		return err
	}
	c.instance = next
	return nil
}

func (c *Lifecycle) Stopped(result error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := c.instance
	if result != nil {
		next.Phase = "interrupted"
		next.Reason = "SHUTDOWN_UNCONFIRMED"
	} else {
		next.Phase = "stopped"
		next.Reason = ""
	}
	if err := c.paths.Write("instance", next); err != nil {
		c.instance.Phase = "interrupted"
		c.instance.Reason = "SHUTDOWN_RECEIPT_UNCONFIRMED"
		return err
	}
	c.instance = next
	return nil
}
