package netplane

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/store"

	_ "modernc.org/sqlite"
)

// CAReadiness reports whether the device trust store holds the Vilox CA.
//
// Two read paths exist. Android's user store is a plain directory once the adb
// carrier is already root, and the installed file then holds the same PEM the
// Engine wrote. The iOS Simulator keeps its trust settings in host-side
// TrustStore.sqlite3, keyed by the certificate's SHA-256. AndroidCAStore alias
// enumeration is undocumented and has been reported to expose user roots only
// on some releases, so "not found" there cannot justify blocking a run; iOS
// devices and HarmonyOS expose no read-only trust-store query. Every unreadable
// case stays unknown rather than guessing, and this probe never roots a device.
func (n *Netplane) CAReadiness(ctx context.Context, device contracts.Device) contracts.Readiness {
	readiness, err := n.CaptureReadiness(ctx, device, true)
	if err != nil {
		return caReadiness("unknown", "HOST_CA_UNAVAILABLE: "+err.Error())
	}
	return readiness
}

// CaptureReadiness separates host key failures from unobservable device trust.
// An HTTP-only proxy still needs the host key to open its endpoint.
func (n *Netplane) CaptureReadiness(ctx context.Context, device contracts.Device, tls bool) (contracts.Readiness, error) {
	ca, err := HostCA(n.DB)
	if err != nil || !tls {
		return contracts.Readiness{}, err
	}
	return n.deviceTrust(ctx, device, ca), nil
}

func (n *Netplane) deviceTrust(ctx context.Context, device contracts.Device, ca *CA) contracts.Readiness {
	switch device.Platform {
	case "android":
		probe, ok := n.proxyProvider(device.Platform).(interface {
			DeviceCAInstalled(context.Context, contracts.Device, []byte) (bool, error)
		})
		if !ok {
			return caReadiness("unknown", "ANDROID_CA_STORE_NOT_READABLE: platform probe unavailable")
		}
		installed, err := probe.DeviceCAInstalled(ctx, device, ca.PEM)
		if err != nil {
			return caReadiness("unknown", "ANDROID_CA_STORE_NOT_READABLE: "+err.Error())
		}
		if !installed {
			return caReadiness("needs_setup", "CA_NOT_INSTALLED: current Android user does not trust the Vilox CA")
		}
		return caReadiness("ready", "CA_INSTALLED: current Android user's store contains the Vilox CA")
	case "ios":
		if device.Kind == "simulator" {
			return iosSimulatorCAReadiness(ctx, device, ca)
		}
		return caReadiness("unknown", "IOS_TRUST_STORE_NOT_QUERYABLE: no read-only access to user-installed roots")
	case "harmony":
		return caReadiness("unknown", "HARMONY_TRUST_STORE_NOT_QUERYABLE: cert manager query is system-only")
	}
	return caReadiness("unknown", "PLATFORM_TRUST_STORE_NOT_QUERYABLE")
}

func iosSimulatorCAReadiness(ctx context.Context, device contracts.Device, ca *CA) contracts.Readiness {
	if device.DebugTarget == "" {
		return caReadiness("unknown", "IOS_SIMULATOR_TARGET_UNAVAILABLE")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return caReadiness("unknown", "IOS_SIMULATOR_TRUST_STORE_NOT_READABLE: "+err.Error())
	}
	path := filepath.Join(home, "Library", "Developer", "CoreSimulator", "Devices", device.DebugTarget,
		"data", "private", "var", "protected", "trustd", "private", "TrustStore.sqlite3")
	if _, err := os.Stat(path); err != nil {
		// The store is created by the first trusted root; without it there is
		// no trust setting this runtime exposes.
		return caReadiness("unknown", "IOS_SIMULATOR_TRUST_STORE_NOT_INITIALIZED")
	}
	query := url.Values{"mode": {"ro"}, "_pragma": {"query_only(ON)", "busy_timeout(5000)"}}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: query.Encode()}).String())
	if err != nil {
		return caReadiness("unknown", "IOS_SIMULATOR_TRUST_STORE_NOT_READABLE: "+err.Error())
	}
	defer db.Close()
	sum := sha256.Sum256(ca.Cert.Raw)
	var count int
	if err := db.QueryRowContext(ctx, "select count(*) from tsettings where sha256 = ?", sum[:]).Scan(&count); err != nil {
		return caReadiness("unknown", "IOS_SIMULATOR_TRUST_STORE_NOT_READABLE: "+err.Error())
	}
	if count == 0 {
		return caReadiness("needs_setup", "CA_NOT_INSTALLED: no trust setting for the Vilox CA")
	}
	return caReadiness("ready", "CA_INSTALLED: simulator trust store holds the Vilox CA")
}

func caReadiness(status, basis string) contracts.Readiness {
	return contracts.Readiness{Status: status, Basis: basis, CheckedAt: store.Now()}
}
