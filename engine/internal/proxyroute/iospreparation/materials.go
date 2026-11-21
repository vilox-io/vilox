package iospreparation

import (
	"context"
	"fmt"
	"html"
	"strings"

	"howett.net/plist"
)

type Materials struct {
	CADER         []byte            `json:"caDer"`
	Profile       []byte            `json:"profile"`
	GuideHTML     string            `json:"guideHtml"`
	SHA256        map[string]string `json:"sha256"`
	ProfileSigned bool              `json:"profileSigned"`
	Installed     bool              `json:"installed"`
	TrustVerified bool              `json:"trustVerified"`
}

func profileUUID(seed string) string {
	h := hashBytes([]byte(seed))
	return strings.ToUpper(h[:8] + "-" + h[8:12] + "-4" + h[13:16] + "-8" + h[17:20] + "-" + h[20:32])
}

// Materials contains public CA bytes only. It neither publishes a server nor
// installs a profile, modifies any keychain, or claims user/full-TLS trust.
// The Engine session listener publishes these bytes through its owned material route.
func (m *Manager) Materials(ctx context.Context, id string) (out Materials, err error) {
	r, err := m.Get(ctx, id)
	if err != nil {
		return out, err
	}
	return MaterialsForRecord(r)
}

func MaterialsForRecord(r Record) (out Materials, err error) {
	p := r.Plan
	if p.Scope != "shared-mac-host" && p.Scope != PhysicalSettingsScope {
		return out, ErrInvalid
	}
	if hashBytes(p.CADER) != p.Binding.CASHA256 {
		return out, ErrInvalid
	}
	profile, e := CertificateProfile(p.CADER)
	if e != nil {
		return out, e
	}
	out = Materials{CADER: append([]byte(nil), p.CADER...), Profile: profile, SHA256: map[string]string{}}
	esc := html.EscapeString
	instructions := "Simulator: review the exact shared-Mac service UUIDs and original configuration in the plan. No proxy configuration or simulator keychain installation has been performed. Installing the CA would require separately approved simctl keychain add-root-cert on the pinned simulator."
	if p.Scope == PhysicalSettingsScope {
		instructions = "Vilox configures and restores the selected iPhone Wi-Fi HTTP proxy and reads the saved settings back from the device. If this exact host CA has not already been installed and trusted, install the reviewed CA profile and enable its full trust explicitly in Settings. Downloading these materials does not install or trust a certificate. Saved proxy settings, certificate trust and the target App accepting HTTPS are separate checks."
	}
	out.GuideHTML = "<!doctype html><meta charset=utf-8><title>Vilox capture preparation</title><h1>Review capture preparation</h1><p>Plan " + esc(p.ID) + " SHA-256 " + esc(p.Hash) + "</p><p>Device " + esc(p.Binding.DebugTarget) + " · App " + esc(p.Binding.AppID) + " · Session " + esc(p.Binding.SessionID) + "</p><p>CA SHA-256: " + esc(p.Binding.CASHA256) + "</p><p>The local Engine store reuses this host CA across workspaces and capture windows. If this exact CA is already installed and trusted on the selected device, reuse that trust; a new preparation does not require reinstalling it.</p><p>" + esc(instructions) + "</p><p>This unsigned profile contains only a public root CA. No private key or Wi-Fi credentials are included. Profile installation is not proof of target-App TLS acceptance. A real request from the ordinary target App through this exact listener is still required; unrelated host traffic cannot establish App identity.</p>"
	for k, b := range map[string][]byte{"ca.cer": out.CADER, "capture.mobileconfig": out.Profile, "guide.html": []byte(out.GuideHTML)} {
		if len(b) > 0 {
			out.SHA256[k] = hashBytes(b)
		}
	}
	return out, nil
}

// CertificateProfile publishes the public CA without configuring VPN or trust.
func CertificateProfile(der []byte) ([]byte, error) {
	// A product has one stable CA profile identity. Replacing the certificate
	// updates that profile instead of leaving another Vilox CA installed.
	profileID := "dev.vilox.ca"
	certID := profileID + ".certificate"
	content := map[string]any{
		"PayloadType": "Configuration", "PayloadVersion": 1, "PayloadIdentifier": profileID,
		"PayloadUUID": profileUUID(profileID), "PayloadDisplayName": "Vilox CA",
		"PayloadDescription":       fmt.Sprintf("Vilox HTTPS testing root certificate. CA SHA256 %s. Installation and full trust require separate user action.", hashBytes(der)),
		"PayloadRemovalDisallowed": false,
		"PayloadContent":           []any{map[string]any{"PayloadType": "com.apple.security.root", "PayloadVersion": 1, "PayloadIdentifier": certID, "PayloadUUID": profileUUID(certID), "PayloadDisplayName": "Vilox CA", "PayloadCertificateFileName": "vilox-ca.cer", "PayloadContent": der}},
	}
	return plist.Marshal(content, plist.XMLFormat)
}
