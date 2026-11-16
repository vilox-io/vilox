package netplane

import (
	"errors"

	"dev.vilox/engine/internal/proxyroute/iossimcapture"
)

// A journal reader has no live component, operation dispatcher or lease. The
// configuration hash is explicit: native public readback intentionally omits
// the ingress secret, so historical readers cannot recompute it from that view.
type hostCaptureReadOwner struct {
	ID, WorkspaceID, SessionID, DeviceID, SourceOperationID string
	Configuration                                           iossimcapture.Configuration
	ConfigurationHash                                       string
	Registry                                                iossimcapture.RegistryIdentity
	BuildIdentity                                           string
	SourceCursor                                            *hostCaptureSourceCursor
	LostEvents                                              bool
}

func hostCaptureLiveReadOwner(r *hostCaptureRecord) hostCaptureReadOwner {
	return hostCaptureReadOwner{ID: r.ID, WorkspaceID: r.WorkspaceID, SessionID: r.SessionID, DeviceID: r.DeviceID,
		SourceOperationID: r.SourceOperationID, Configuration: r.Configuration, ConfigurationHash: iossimcapture.ConfigurationIdentity(r.Configuration),
		Registry: r.Registry, BuildIdentity: r.Component.Identity, SourceCursor: r.SourceCursor, LostEvents: r.LostEvents}
}

func (r hostCaptureReadOwner) cursorID() string {
	return r.ID + ":" + r.Configuration.Generation + ":" + r.SourceOperationID
}

func hostCaptureReadStatusOwner(r hostCaptureReadOwner, status iossimcapture.Status) error {
	if status.Registry.RegistryID != r.Registry.RegistryID || status.Registry.RegistryEpoch != r.Registry.RegistryEpoch ||
		r.Registry.ProviderEpoch != "" && status.Registry.ProviderEpoch != r.Registry.ProviderEpoch ||
		status.ConfigurationHash != r.ConfigurationHash || !sameHostCapturePublicConfiguration(status.Configuration, r.Configuration) {
		return errors.New("HOST_CAPTURE_SOURCE_READBACK_CHANGED")
	}
	if !status.EntryPresent && !status.Removed {
		return errors.New("HOST_CAPTURE_ENTRY_MISSING")
	}
	return nil
}
