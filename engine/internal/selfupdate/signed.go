package selfupdate

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
)

// A release is trusted by one signature, not by the feed's word. The feed is
// only a courier: whoever can change its answer — the site, a proxy — could
// swap the archive and the hash beside it. Release CI signs
// "vilox release <version>\n" followed by the SHA256SUMS text with a private
// key that lives only in the release pipeline; the feed carries the sums text
// and the signature (Release.Signed), and vilox checks it against signingKey,
// which is built into the binary. The archive's hash is then the one the
// signed list gives, and a feed hash that differs is refused.

// signingKey is the public half (base64, raw 32 bytes) of the release
// signing key. Empty until the first signed vilox release exists: an unsigned
// feed entry is refused outright then, and the key lands with the release
// pipeline, never in this repository as a private half.
var signingKey = ""

// Signed is a release's SHA256SUMS as published and its ed25519 signature
// (base64).
type Signed struct {
	Sums string `json:"sums"`
	Sig  string `json:"sig"`
}

// signedRequired reports whether a release must carry a valid signature.
// VILOX_UPDATE_FEED points updates at a server of one's own for testing,
// which cannot sign with the release key; a signature it does give is still
// checked. Without that override and without a published key there is no
// trust root at all, so the signature is mandatory.
func signedRequired() bool {
	return os.Getenv("VILOX_UPDATE_FEED") == "" || signingKey != ""
}

// verify checks the release against the embedded key and, when it is signed,
// replaces the asset's SHA256 with the signed list's. A release that must be
// signed and isn't, whose signature fails, or whose feed hash differs from
// the signed one is an error.
func (release *Release) verify() error {
	if release.Signed == nil {
		if signedRequired() {
			return fmt.Errorf("UPDATE_RELEASE_UNSIGNED: release %s carries no signature", release.Version)
		}
		return nil
	}
	pub, err := base64.StdEncoding.DecodeString(signingKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("UPDATE_SIGNING_KEY_INVALID")
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(release.Signed.Sig))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("UPDATE_SIGNATURE_INVALID: release %s", release.Version)
	}
	message := "vilox release " + release.Version + "\n" + release.Signed.Sums
	if !ed25519.Verify(pub, []byte(message), sig) {
		return fmt.Errorf("UPDATE_SIGNATURE_MISMATCH: release %s", release.Version)
	}
	sums := map[string]string{}
	for _, line := range strings.Split(release.Signed.Sums, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		if raw, err := hex.DecodeString(fields[0]); err != nil || len(raw) != 32 {
			continue
		}
		sums[strings.TrimPrefix(fields[1], "*")] = strings.ToLower(fields[0])
	}
	if len(sums) == 0 {
		return fmt.Errorf("UPDATE_SIGNED_SUMS_EMPTY: release %s", release.Version)
	}
	asset := release.Asset
	name := assetName(asset.URL)
	want, ok := sums[name]
	if !ok {
		return fmt.Errorf("UPDATE_ASSET_NOT_SIGNED: %s is absent from the signed checksums of release %s", name, release.Version)
	}
	if asset.SHA256 != "" && !strings.EqualFold(asset.SHA256, want) {
		return fmt.Errorf("UPDATE_FEED_HASH_CONFLICT: the feed's checksum for %s is not the signed one", name)
	}
	asset.SHA256 = want
	release.Asset = asset
	return nil
}

// assetName is the archive file name a SHA256SUMS line names: the trailing
// path segment of the asset URL.
func assetName(rawurl string) string {
	name := rawurl
	if index := strings.IndexAny(name, "?#"); index >= 0 {
		name = name[:index]
	}
	if index := strings.LastIndex(name, "/"); index >= 0 {
		name = name[index+1:]
	}
	return name
}
