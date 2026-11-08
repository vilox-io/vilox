package iospreparation

import "reflect"

// Authorization owns proxy fields on these UUIDs, not every network service or
// the future global effective proxy. Cleanup preserves unrelated host changes.
func ownedConfigurationEqual(actual, want Snapshot, changes []Change) bool {
	if actual.HostID != want.HostID || actual.UID != want.UID {
		return false
	}
	for _, change := range changes {
		var a, b *Service
		for i := range actual.Services {
			if actual.Services[i].ID == change.ServiceID {
				a = &actual.Services[i]
			}
		}
		for i := range want.Services {
			if want.Services[i].ID == change.ServiceID {
				b = &want.Services[i]
			}
		}
		if a == nil || b == nil || a.ProxiesEnabled != b.ProxiesEnabled || !equalJSON(a.Proxies, b.Proxies) {
			return false
		}
	}
	return true
}

func ownedRestorationVerified(actual Snapshot, p Plan) bool {
	return ownedConfigurationEqual(actual, p.Original, p.Changes) && appliedEqual(actual, p.Changes, true)
}

func liveSessionEqual(actual, want Snapshot, changes []Change) bool {
	return actual.SetID == want.SetID && reflect.DeepEqual(actual.PrimaryRoutes, want.PrimaryRoutes) && reflect.DeepEqual(actual.PrimaryServices, want.PrimaryServices) && ownedConfigurationEqual(actual, want, changes)
}
