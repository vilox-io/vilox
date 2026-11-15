package netplane

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

type androidCaptureReaderKey struct{}
type androidCaptureCleanupKey struct{}
type androidCaptureObservation struct {
	workspace, captureID string
	cancel               context.CancelFunc
	done                 chan struct{}
	err                  error // protected by Netplane.mu
}

func (s *AndroidCaptureService) captureReader(ctx context.Context) providers.NetworkCaptureReader {
	if reader, ok := ctx.Value(androidCaptureReaderKey{}).(providers.NetworkCaptureReader); ok {
		return reader
	}
	return s.config.Adapter
}

// One status and its finite journal drain share one qualified carrier. Direct
// events reads own the same lexical scope. A failed live call is never retried.
func (s *AndroidCaptureService) sourceObservation(ctx context.Context, r androidCaptureRecord) (context.Context, func() error, error) {
	noop := func() error { return nil }
	if _, ok := ctx.Value(androidCaptureReaderKey{}).(providers.NetworkCaptureReader); ok {
		return ctx, noop, nil
	}
	var prep contracts.PreparationRecord
	if _, err := s.n.DB.GetInWorkspace(ctx, "preparation", r.Device.PreparationID, r.Capture.WorkspaceID, &prep); err != nil {
		return ctx, noop, err
	}
	hostClosed := false
	for _, resource := range prep.Resources {
		if resource.Kind == "native_transport" && resource.OwnerID == prep.PreparationID && resource.DeviceID == r.Device.DeviceID && resource.Status == "closed" && resource.ProofRef == "host-transport-closed:"+prep.PreparationID {
			hostClosed = true
		}
	}
	s.n.mu.Lock()
	current, _, admissionErr := s.record(ctx, r.Capture.WorkspaceID, r.Capture.CaptureID)
	if admissionErr == nil && current.SourceRetirement != nil {
		admissionErr = errors.New("NETWORK_CAPTURE_SOURCE_RETIREMENT_ADMISSION_CLOSED")
	}
	s.n.mu.Unlock()
	if admissionErr != nil {
		return ctx, noop, admissionErr
	}
	if !hostClosed {
		device, err := s.n.captureControlDevice(ctx, r.Device)
		if err != nil {
			if errors.Is(err, errCaptureControlSourceIdentityChanged) || errors.Is(err, errCaptureControlSourceUnavailable) {
				return ctx, noop, &androidCaptureNativeReadError{cause: err}
			}
			return ctx, noop, err
		}
		return context.WithValue(ctx, captureControlDeviceKey{}, device), noop, nil
	}
	opener, ok := s.config.Adapter.(providers.NetworkCaptureSourceObserverProvider)
	if !ok {
		return ctx, noop, errors.New("ANDROID_CAPTURE_SOURCE_OBSERVER_UNAVAILABLE")
	}
	n := s.n
	n.mu.Lock()
	var owner androidCaptureOwner
	_, err := n.DB.Get(ctx, "android_capture_owner", r.Device.DeviceID, &owner)
	if err == nil && (owner.DeviceID != r.Device.DeviceID || owner.WorkspaceID != r.Capture.WorkspaceID || owner.CaptureID != r.Capture.CaptureID) {
		err = errors.New("ANDROID_CAPTURE_DEVICE_OWNER_CHANGED")
	}
	if err == nil {
		current, _, readErr := s.record(ctx, r.Capture.WorkspaceID, r.Capture.CaptureID)
		err = readErr
		if err == nil && current.SourceRetirement != nil {
			err = errors.New("NETWORK_CAPTURE_SOURCE_RETIREMENT_ADMISSION_CLOSED")
		}
	}
	cleanup, _ := ctx.Value(androidCaptureCleanupKey{}).(bool)
	if err == nil && (n.captureObserversDraining || n.shuttingDown && !cleanup) {
		err = errors.New("NETWORK_CAPTURE_OBSERVER_ADMISSION_CLOSED")
	}
	if err != nil {
		n.mu.Unlock()
		return ctx, noop, err
	}
	scoped, cancel := context.WithCancel(ctx)
	observation := &androidCaptureObservation{workspace: r.Capture.WorkspaceID, captureID: r.Capture.CaptureID, cancel: cancel, done: make(chan struct{})}
	if n.captureObservers == nil {
		n.captureObservers = make(map[*androidCaptureObservation]struct{})
	}
	n.captureObservers[observation] = struct{}{}
	n.mu.Unlock()
	finish := func(closeErr error) error {
		cancel()
		n.mu.Lock()
		observation.err = closeErr
		if closeErr == nil {
			delete(n.captureObservers, observation)
		}
		close(observation.done)
		n.mu.Unlock()
		return closeErr
	}
	source, _, err := n.captureNativeSource(scoped, r.Capture.WorkspaceID, r.Device)
	if err == nil && source.PreparationID != r.Plan.Owner.PreparationID {
		err = errors.New("ANDROID_CAPTURE_SOURCE_PREPARATION_MISMATCH")
	}
	if err != nil {
		return ctx, noop, errors.Join(err, finish(nil))
	}
	reader, err := opener.OpenNetworkCaptureSourceObserver(scoped, r.Device, source, r.Plan)
	if err != nil {
		// Open owns native qualification and joins any acquired carrier before
		// returning an error. Keep only this native-read failure isolated; the
		// DB/index/owner/admission failures above remain ordinary errors.
		return ctx, noop, &androidCaptureNativeReadError{cause: errors.Join(err, finish(nil))}
	}
	return context.WithValue(scoped, androidCaptureReaderKey{}, reader), func() error { return finish(reader.Close()) }, nil
}
func (n *Netplane) closeCaptureObservers(ctx context.Context) error {
	n.mu.Lock()
	n.captureObserversDraining = true
	pending := make([]*androidCaptureObservation, 0, len(n.captureObservers))
	for observer := range n.captureObservers {
		observer.cancel()
		pending = append(pending, observer)
	}
	n.mu.Unlock()
	var result error
	for _, observer := range pending {
		select {
		case <-observer.done:
			n.mu.Lock()
			result = errors.Join(result, observer.err)
			n.mu.Unlock()
		case <-ctx.Done():
			result = errors.Join(result, ctx.Err())
		}
	}
	n.mu.Lock()
	n.captureObserversDraining = false
	n.mu.Unlock()
	return result
}

// The durable source intent has already sealed admission for this exact source.
// Other devices/captures keep their observers and current shutdown ownership.
func (n *Netplane) closeAndroidCaptureObservers(ctx context.Context, workspace, captureID string) error {
	n.mu.Lock()
	pending := []*androidCaptureObservation{}
	for observation := range n.captureObservers {
		if observation.workspace == workspace && observation.captureID == captureID {
			observation.cancel()
			pending = append(pending, observation)
		}
	}
	n.mu.Unlock()
	var result error
	for _, observation := range pending {
		select {
		case <-observation.done:
			n.mu.Lock()
			result = errors.Join(result, observation.err)
			n.mu.Unlock()
		case <-ctx.Done():
			return errors.Join(result, ctx.Err())
		}
	}
	return result
}
