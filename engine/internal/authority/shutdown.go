package authority

import "errors"

// CheckShutdown is read-only. A durable hold or unknown result may be recovered
// by the next host, but a call still owned by this host must finish first.
func (a *Authority) CheckShutdown() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.preparations) != 0 {
		return errors.New("AUTHORITY_PREPARATION_STILL_ACTIVE")
	}
	for _, calls := range a.live {
		if len(calls) != 0 {
			return errors.New("STUDIO_INPUT_PRODUCER_STILL_ACTIVE")
		}
	}
	return nil
}
