package devicestream

import (
	"context"
	"errors"
	"sync"
)

type Manager struct {
	carriers map[string]Carrier
	resolve  Resolver
	devices  DeviceResolver
	mu       sync.Mutex
	locks    sync.Map
	live     map[string]*relay
	records  map[string]Record
	closing  bool
}

func New(carriers map[string]Carrier, resolve Resolver, devices DeviceResolver) *Manager {
	return &Manager{carriers: carriers, resolve: resolve, devices: devices,
		live: map[string]*relay{}, records: map[string]Record{}}
}

func (m *Manager) drop(id string) {
	m.mu.Lock()
	delete(m.records, id)
	delete(m.live, id)
	m.mu.Unlock()
}

func (m *Manager) CloseAll(ctx context.Context) error {
	m.mu.Lock()
	m.closing = true
	records := make([]Record, 0, len(m.records))
	for _, r := range m.records {
		records = append(records, r)
	}
	m.mu.Unlock()
	var result error
	for _, r := range records {
		result = errors.Join(result, m.closeRecord(ctx, r))
	}
	return result
}

func (m *Manager) closeRecord(ctx context.Context, r Record) error {
	if r.Kind == "forward" {
		carrier := m.carriers[r.Platform]
		if carrier == nil {
			return Reject("DEVICE_STREAM_PLATFORM_UNSUPPORTED")
		}
		if err := carrier.(ForwardCarrier).Close(ctx, r); err != nil {
			return err
		}
	} else {
		m.mu.Lock()
		live := m.live[r.StreamID]
		m.mu.Unlock()
		if live != nil {
			if err := live.close(); err != nil {
				return err
			}
		}
	}
	m.drop(r.StreamID)
	return nil
}
