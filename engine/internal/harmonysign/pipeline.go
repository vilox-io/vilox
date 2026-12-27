package harmonysign

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox-device/providers"
)

// SetupRequest names what the operator wants signed. Bundle is the package
// the profile must authorize — dev.vilox.mobile for the vilox driver, or an
// application under test. UDIDs are the devices the debug profile must cover;
// additional devices can be added later by re-running with a longer list.
type SetupRequest struct {
	Bundle string
	UDIDs  []string
}

// SetupResult reports where the material landed. Passwords are intentionally
// absent from the result and CLI output.
type SetupResult struct {
	StoreFile string   `json:"storeFile"`
	CertPath  string   `json:"certPath"`
	Profile   string   `json:"profile"`
	Bundle    string   `json:"bundle"`
	UDIDs     []string `json:"udids"`
	Relogin   bool     `json:"relogin"`
}

func viloxHome() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("USER_HOME_UNAVAILABLE")
	}
	return filepath.Join(home, ".vilox"), nil
}

func stateDir() (string, error) {
	root, err := viloxHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "harmony-signing"), nil
}

type tokenCache struct {
	TokenInfo
}

func tokenCachePath() (string, error) {
	dir, err := stateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "token-cache.json"), nil
}

func loadTokenCache() (*TokenInfo, error) {
	path, err := tokenCachePath()
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cache tokenCache
	if json.Unmarshal(raw, &cache) != nil || cache.AccessToken == "" || cache.UserID == "" || cache.JWTToken == "" {
		return nil, errors.New("cache invalid")
	}
	return &cache.TokenInfo, nil
}

func saveTokenCache(info *TokenInfo) error {
	path, err := tokenCachePath()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(info)
	if err != nil {
		return err
	}
	return writePrivate(path, raw)
}

func randomPassword() (string, error) {
	raw := make([]byte, 18)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	// Device treats long all-hex strings as encrypted DevEco passwords.
	return "v-" + hex.EncodeToString(raw), nil
}

func validUDID(udid string) bool {
	if len(udid) != 64 {
		return false
	}
	for _, r := range udid {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
			return false
		}
	}
	return true
}

func validateRequest(request SetupRequest) error {
	if !providers.ValidAppID(request.Bundle) {
		return errors.New("HARMONY_AUTOSIGN_BUNDLE_INVALID")
	}
	if len(request.UDIDs) == 0 {
		return errors.New("HARMONY_AUTOSIGN_UDID_REQUIRED")
	}
	for _, udid := range request.UDIDs {
		if !validUDID(udid) {
			return fmt.Errorf("HARMONY_AUTOSIGN_UDID_INVALID: %s", udid)
		}
	}
	return nil
}

// loginAndClient performs (or reuses) authentication and returns an
// authenticated client plus whether an interactive login happened.
func loginAndClient(ctx context.Context, announce func(loginURL string)) (*agcClient, *TokenInfo, bool, error) {
	if cached, err := loadTokenCache(); err == nil {
		// The long-lived session fact is the JWT. The access token is a
		// short-lived derived credential, so restore means silently exchanging
		// the JWT again rather than trusting the previously cached access token.
		if restored, err := jwtCheck(ctx, cached.JWTToken, false); err == nil {
			if saveTokenCache(restored) == nil {
				return newAGCClient(restored.AccessToken, restored.UserID), restored, false, nil
			}
		}
	}
	callback, err := browserLogin(ctx, announce)
	if err != nil {
		return nil, nil, false, err
	}
	jwtToken, err := exchangeTempToken(ctx, callback.TempToken, siteForCallback(callback.SiteID))
	if err != nil {
		return nil, nil, false, err
	}
	info, err := jwtCheck(ctx, jwtToken, false)
	if err != nil {
		return nil, nil, false, err
	}
	if err := saveTokenCache(info); err != nil {
		return nil, nil, false, err
	}
	return newAGCClient(info.AccessToken, info.UserID), info, true, nil
}

// refreshClient rebuilds the client after an access-token refusal: first try
// the lightweight refresh, then fall back to interactive login. The fallback
// must bypass the token cache — the cache still holds the very token the
// server just refused, so consulting it would loop on the same dead session.
func refreshClient(ctx context.Context, info *TokenInfo, announce func(loginURL string)) (*agcClient, *TokenInfo, error) {
	if refreshed, err := jwtCheck(ctx, info.JWTToken, false); err == nil {
		if saveTokenCache(refreshed) == nil {
			return newAGCClient(refreshed.AccessToken, refreshed.UserID), refreshed, nil
		}
	}
	callback, err := browserLogin(ctx, announce)
	if err != nil {
		return nil, nil, err
	}
	jwtToken, err := exchangeTempToken(ctx, callback.TempToken, siteForCallback(callback.SiteID))
	if err != nil {
		return nil, nil, err
	}
	next, err := jwtCheck(ctx, jwtToken, false)
	if err != nil {
		return nil, nil, err
	}
	if err := saveTokenCache(next); err != nil {
		return nil, nil, err
	}
	return newAGCClient(next.AccessToken, next.UserID), next, nil
}

// siteForCallback maps the OAuth callback's numeric siteId to the site code
// DevEco sends when exchanging the temp token. Unknown or missing ids belong
// to Huawei's mainland console.
func siteForCallback(siteID string) string {
	switch siteID {
	case "5":
		return "SG"
	case "7":
		return "DE"
	case "8":
		return "RU"
	default:
		return "CN"
	}
}

var errAccountChanged = errors.New("HARMONY_AUTOSIGN_ACCOUNT_CHANGED")

// withTokenRetry runs one API operation, and on a token refusal performs a
// single refresh-and-retry. Anything more is a server-side defect, not a
// credential problem.
func withTokenRetry(ctx context.Context, client **agcClient, info **TokenInfo, announce func(string), operation func() error) error {
	err := operation()
	if !isTokenExpired(err) {
		return err
	}
	nextClient, nextInfo, refreshErr := refreshClient(ctx, *info, announce)
	if refreshErr != nil {
		return errors.Join(err, refreshErr)
	}
	if signingAccount(nextInfo) != signingAccount(*info) {
		return errAccountChanged
	}
	*client = nextClient
	*info = nextInfo
	return operation()
}

func signingAccount(info *TokenInfo) string {
	if info.UserID != "" {
		return info.UserID
	}
	return info.UserName
}

// EnsureMaterial is the full chain: authenticate (login once), mint or reuse
// the per-account keystore, ensure the debug certificate exists server-side,
// register the devices idempotently, issue a fresh debug profile covering
// them, download everything, and write the operator's device-signing.json so
// the existing signing engine consumes it unchanged.
//
// The certificate is the long-lived per-account object and is reused when a
// matching keystore already exists locally. The profile is cheap and
// device-bound, so it is re-issued whenever the requested UDID set differs —
// Huawei's rule is that a new device only becomes installable through a
// profile that names it.
func EnsureMaterial(ctx context.Context, request SetupRequest, announce func(loginURL string)) (SetupResult, error) {
	if err := validateRequest(request); err != nil {
		return SetupResult{}, err
	}
	// All accounts share the login cache and a single active selection.
	root, err := stateDir()
	if err != nil {
		return SetupResult{}, err
	}
	lock, err := lockSetup(ctx, root)
	if err != nil {
		return SetupResult{}, err
	}
	defer lock.Close()

	client, info, relogin, err := loginAndClient(ctx, announce)
	if err != nil {
		return SetupResult{}, err
	}

	var team string
	err = withTokenRetry(ctx, &client, &info, announce, func() error {
		var err error
		team, err = teamID(ctx, client)
		return err
	})
	if err != nil {
		return SetupResult{}, err
	}

	keytool, err := keyToolchain()
	if err != nil {
		return SetupResult{}, err
	}
	identity, err := ensureIdentity(ctx, keytool, root, signingAccount(info))
	if err != nil {
		return SetupResult{}, err
	}

	// A previous selection may still be in use while this request is issuing.
	// Only the final config rename makes the new files visible to readers.
	dir, err := os.MkdirTemp(filepath.Dir(identity.store), "issued-")
	if err != nil {
		return SetupResult{}, err
	}
	published := false
	defer func() {
		if !published {
			os.RemoveAll(dir)
		}
	}()
	certPath := filepath.Join(dir, "vilox-debug.cer")
	profilePath := filepath.Join(dir, "profile.p7b")
	csrPath := filepath.Join(dir, "vilox-debug.csr")
	defer os.Remove(csrPath)
	csr, err := generateCSR(ctx, keytool, identity.store, identity.passwordPath(), csrPath)
	if err != nil {
		return SetupResult{}, err
	}

	// Certificate identity is cryptographic, not filename-based. The cert name
	// carries the public-key hash so a re-minted keystore can never collide
	// with a stale server cert issued for a key the operator no longer has.
	keyHash := sha256.Sum256(identity.publicKey)
	certName := fmt.Sprintf("vilox_debug_%s_%s.cer", team, hex.EncodeToString(keyHash[:])[:8])
	var certID, certObjectID string
	err = withTokenRetry(ctx, &client, &info, announce, func() error {
		entries, err := certList(ctx, client, team)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.CertName == certName {
				certID, certObjectID = string(entry.ID), entry.CertObjectID
			}
		}
		if certID == "" {
			return nil
		}
		return nil
	})
	if err != nil {
		return SetupResult{}, err
	}
	if certID == "" {
		err = withTokenRetry(ctx, &client, &info, announce, func() error {
			return addCertificate(ctx, client, team, csr, certName)
		})
		if err != nil {
			return SetupResult{}, err
		}
		err = withTokenRetry(ctx, &client, &info, announce, func() error {
			entries, err := certList(ctx, client, team)
			if err != nil {
				return err
			}
			for _, entry := range entries {
				if entry.CertName == certName {
					certID, certObjectID = string(entry.ID), entry.CertObjectID
				}
			}
			return nil
		})
		if err != nil {
			return SetupResult{}, err
		}
	}
	if certObjectID == "" {
		certObjectID = certID
	}
	if certObjectID == "" {
		return SetupResult{}, errors.New("HARMONY_AUTOSIGN_CERT_NOT_FOUND")
	}
	// The server-side object is authoritative. Downloading it on every run is
	// deliberate: prepare-side validation compares exact certificate bytes, so
	// skipping the download merely because a local .cer happens to pair with
	// the keystore could preserve bytes from an older same-key certificate and
	// still fail the profile. The write is cheap, deterministic, and followed
	// immediately by the private-key pairing proof.
	err = withTokenRetry(ctx, &client, &info, announce, func() error {
		return downloadFile(ctx, client, team, certObjectID, certPath)
	})
	if err != nil {
		return SetupResult{}, err
	}
	certificate, err := validateDownloadedCertificate(identity.publicKey, certPath)
	if err != nil {
		return SetupResult{}, err
	}

	// Devices: register newly requested UDIDs idempotently, then issue the
	// profile for the account's full registered device set. Huawei profiles
	// are replaced rather than incrementally edited, so a run that only sees
	// one newly connected phone must still carry every previously registered
	// device forward.
	for _, udid := range request.UDIDs {
		udid := udid
		err := withTokenRetry(ctx, &client, &info, announce, func() error {
			return registerDevice(ctx, client, team, udid)
		})
		if err != nil {
			return SetupResult{}, err
		}
	}
	profileUDIDs := mergeStringSet(request.UDIDs, nil)
	err = withTokenRetry(ctx, &client, &info, announce, func() error {
		registered, err := registeredUDIDs(ctx, client, team)
		if err != nil {
			return err
		}
		profileUDIDs = mergeStringSet(profileUDIDs, registered)
		return nil
	})
	if err != nil {
		return SetupResult{}, err
	}
	deviceIDs := make([]string, 0, len(profileUDIDs))
	for _, udid := range profileUDIDs {
		udid := udid
		var id string
		err = withTokenRetry(ctx, &client, &info, announce, func() error {
			var err error
			id, err = findDeviceID(ctx, client, team, udid)
			return err
		})
		if err != nil {
			return SetupResult{}, err
		}
		deviceIDs = append(deviceIDs, id)
	}

	// Profile: issue fresh for the requested device set, download, clean the
	// remote record. Profiles are per-bundle and cheap; re-issuing is how a
	// newly registered device becomes installable.
	var provision provisionResult
	err = withTokenRetry(ctx, &client, &info, announce, func() error {
		var err error
		provision, err = addTestProvision(ctx, client, team, request.Bundle, []string{certID}, deviceIDs)
		return err
	})
	if err != nil {
		return SetupResult{}, err
	}
	err = withTokenRetry(ctx, &client, &info, announce, func() error {
		return downloadFile(ctx, client, team, provision.FileURL, profilePath)
	})
	if err != nil {
		return SetupResult{}, err
	}
	// Remote cleanup is best effort, but a new login must never publish
	// material prepared under the previous account.
	err = withTokenRetry(ctx, &client, &info, announce, func() error {
		return deleteProvision(ctx, client, team, provision.ID)
	})
	if errors.Is(err, errAccountChanged) {
		return SetupResult{}, err
	}

	if err := validateDownloadedProfile(profilePath, certificate, request.Bundle, profileUDIDs); err != nil {
		return SetupResult{}, err
	}
	if err := writeSigningConfig(ctx, root, identity, request.Bundle, certPath, profilePath); err != nil {
		return SetupResult{}, err
	}
	published = true

	return SetupResult{
		StoreFile: identity.store,
		CertPath:  certPath,
		Profile:   profilePath,
		Bundle:    request.Bundle,
		UDIDs:     profileUDIDs,
		Relogin:   relogin,
	}, nil
}

func mergeStringSet(groups ...[]string) []string {
	seen := map[string]bool{}
	merged := []string{}
	for _, group := range groups {
		for _, value := range group {
			normalized := strings.ToUpper(strings.TrimSpace(value))
			if normalized == "" || seen[normalized] {
				continue
			}
			seen[normalized] = true
			merged = append(merged, normalized)
		}
	}
	return merged
}
