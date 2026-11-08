package iospreparation

import (
	"context"
	"fmt"
	"html"
	"net"
	"strings"

	"howett.net/plist"
)

type Materials struct {
	CADER         []byte            `json:"caDer"`
	Profile       []byte            `json:"profile"`
	GuideHTML     string            `json:"guideHtml"`
	QRPNG         []byte            `json:"qrPng,omitempty"`
	QRURL         string            `json:"qrUrl,omitempty"`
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
// The authority must serve QRURL from its approved short-lived material route.
func (m *Manager) Materials(ctx context.Context, id string) (out Materials, err error) {
	r, err := m.Get(ctx, id)
	if err != nil {
		return out, err
	}
	p := r.Plan
	// Certificate identity follows the stable host CA, not a preparation window.
	certID := "dev.vilox.capture.ca." + p.Binding.CASHA256
	content := map[string]any{
		"PayloadType": "Configuration", "PayloadVersion": 1, "PayloadIdentifier": "dev.vilox.capture." + p.ID,
		"PayloadUUID": profileUUID(p.ID + ":profile"), "PayloadDisplayName": "Vilox Capture Preparation",
		"PayloadDescription":       fmt.Sprintf("CA only. Device %s, App %s, session %s, proxy %s, CA SHA256 %s. Wi-Fi proxy and full trust require separate user action.", p.Binding.DebugTarget, p.Binding.AppID, p.Binding.SessionID, p.Binding.ProxyAddress, p.Binding.CASHA256),
		"PayloadRemovalDisallowed": false,
		"PayloadContent":           []any{map[string]any{"PayloadType": "com.apple.security.root", "PayloadVersion": 1, "PayloadIdentifier": certID, "PayloadUUID": profileUUID(certID), "PayloadDisplayName": "Vilox host capture CA", "PayloadCertificateFileName": "vilox-capture-ca.cer", "PayloadContent": p.CADER}},
	}
	profile, e := plist.Marshal(content, plist.XMLFormat)
	if e != nil {
		return out, e
	}
	out = Materials{CADER: append([]byte(nil), p.CADER...), Profile: profile, QRURL: p.DeliveryURL, SHA256: map[string]string{}}
	if p.DeliveryURL != "" {
		out.QRPNG, e = m.platform.QRCode(ctx, p.DeliveryURL)
		if e != nil {
			return out, e
		}
		if len(out.QRPNG) == 0 {
			return out, ErrInvalid
		}
	}
	host, port, _ := net.SplitHostPort(p.Binding.ProxyAddress)
	esc := html.EscapeString
	instructions := "Simulator: review the exact shared-Mac service UUIDs and original configuration in the plan. No proxy configuration or simulator keychain installation has been performed. Installing the CA would require separately approved simctl keychain add-root-cert on the pinned simulator."
	if p.Scope == "physical-manual" {
		instructions = fmt.Sprintf("On the selected iPhone, record the original Wi-Fi proxy settings before changing them. Settings → Wi-Fi → current network → Configure Proxy → Manual: server %s, port %s. Download this CA profile from the approved preparation page, review its SHA-256, then install it in Settings → General → VPN & Device Management. Enable full trust under Settings → General → About → Certificate Trust Settings. These are manual device actions; this page does not verify them. On close, restore the recorded Wi-Fi proxy settings and remove this profile only if this preparation installed it. Without independent device readback, restoration remains pending.", host, port)
	}
	out.GuideHTML = "<!doctype html><meta charset=utf-8><title>Vilox capture preparation</title><h1>Review capture preparation</h1><p>Plan " + esc(p.ID) + " SHA-256 " + esc(p.Hash) + "</p><p>Device " + esc(p.Binding.DebugTarget) + " · App " + esc(p.Binding.AppID) + " · Session " + esc(p.Binding.SessionID) + "</p><p>CA SHA-256: " + esc(p.Binding.CASHA256) + "</p><p>The local Engine store reuses this host CA across workspaces and capture windows. If this exact CA is already installed and trusted on the selected device, reuse that trust; a new preparation does not require reinstalling it.</p><p>" + esc(instructions) + "</p><p>This unsigned profile contains only a public root CA. No private key or Wi-Fi credentials are included. Profile installation is not proof of target-App TLS acceptance. A real request from the ordinary target App through this exact listener is still required; unrelated host traffic cannot establish App identity.</p>"
	for k, b := range map[string][]byte{"ca.cer": out.CADER, "capture.mobileconfig": out.Profile, "guide.html": []byte(out.GuideHTML), "qr.png": out.QRPNG} {
		if len(b) > 0 {
			out.SHA256[k] = hashBytes(b)
		}
	}
	return out, nil
}
