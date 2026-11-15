package netplane

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"html"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

type captureMaterialFile struct {
	body        []byte
	contentType string
}

// The session listener owns these public bytes. No API, key or network-setting
// writer is reachable through this page; the original socket admission applies.
type captureMaterialPage struct {
	session Session
	route   contracts.ProxyRoute
	ca      []byte
	address string
	prefix  string
	files   map[string]captureMaterialFile
}

func newCaptureMaterialPage(ctx context.Context, s Session, route contracts.ProxyRoute, material contracts.NetworkCaptureMaterials, qr func(context.Context, string) ([]byte, error)) (*captureMaterialPage, contracts.NetworkCaptureMaterials, error) {
	prefix := "/.vilox/materials/" + url.PathEscape(s.SessionID) + "/" + url.PathEscape(route.RouteID) + "/"
	// Initial CA delivery must work before this CA is trusted. Only public
	// certificate/setup bytes use HTTP; this is not an Engine API endpoint.
	address := "http://" + route.ProxyAddress + prefix
	der, err := base64.StdEncoding.DecodeString(material.CaDer)
	if err != nil {
		return nil, material, err
	}
	profile, err := base64.StdEncoding.DecodeString(material.Profile)
	if err != nil {
		return nil, material, err
	}
	guide := material.GuideHtml + "<section><h2>Download public capture materials</h2><p>This page is served by the selected Engine session. Closing that session closes this endpoint; Studio does not need to remain open.</p><p>Initial certificate delivery uses HTTP so it does not require this CA to be trusted already. Compare the CA SHA-256 with the Engine before installing. Downloading does not install or trust the CA and does not prove target-App TLS acceptance.</p><p><a href=\"" + html.EscapeString(address+"ca.cer") + "\">Download public CA</a></p>"
	if len(profile) != 0 {
		guide += "<p><a href=\"" + html.EscapeString(address+"capture.mobileconfig") + "\">Download CA installation profile</a></p>"
	}
	guide += "<p>CA SHA-256: <code>" + html.EscapeString(material.Sha256["ca.cer"]) + "</code></p></section>"
	png, err := qr(ctx, address)
	if err != nil {
		return nil, material, err
	}
	if len(png) == 0 {
		return nil, material, errors.New("NETWORK_CAPTURE_QR_EMPTY")
	}
	material.GuideHtml, material.QrURL, material.QrPng = guide, address, base64.StdEncoding.EncodeToString(png)
	material.Sha256["guide.html"], material.Sha256["qr.png"] = digest.Hash([]byte(guide)), digest.Hash(png)
	p := &captureMaterialPage{session: s, route: route, ca: der, address: route.ProxyAddress, prefix: prefix, files: map[string]captureMaterialFile{
		"": {[]byte(guide), "text/html; charset=utf-8"}, "guide.html": {[]byte(guide), "text/html; charset=utf-8"},
		"ca.cer": {der, "application/pkix-cert"}, "qr.png": {png, "image/png"},
	}}
	if len(profile) != 0 {
		p.files["capture.mobileconfig"] = captureMaterialFile{profile, "application/x-apple-aspen-config"}
	}
	return p, material, nil
}

func (p *captureMaterialPage) matches(r *http.Request) bool {
	return p != nil && r.Host == p.address && (r.URL.Host == "" || r.URL.Scheme == "http" && r.URL.Host == p.address) && strings.HasPrefix(r.URL.EscapedPath(), p.prefix)
}

func (p *captureMaterialPage) write(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Only public material reads are available", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(r.URL.EscapedPath(), p.prefix)
	file, ok := p.files[name]
	if !ok || r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", file.contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(file.body)))
	if name == "ca.cer" || name == "capture.mobileconfig" {
		w.Header().Set("Content-Disposition", "attachment; filename=\""+name+"\"")
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(file.body)
	}
}

func materialWithoutDevicePage(material contracts.NetworkCaptureMaterials, reason string) contracts.NetworkCaptureMaterials {
	material.GuideHtml += "<section><h2>Device material page unavailable for this route</h2><p>" + html.EscapeString(reason) + "</p></section>"
	material.Sha256["guide.html"] = digest.Hash([]byte(material.GuideHtml))
	return material
}

func (n *Netplane) publishCaptureMaterials(ctx context.Context, s Session, material contracts.NetworkCaptureMaterials) (contracts.NetworkCaptureMaterials, error) {
	// Some capture carriers are host-only (for example a simulator NE or an
	// owned service origin). Keep their CA export without inventing a URL.
	n.mu.Lock()
	l := n.listeners[s.SessionID]
	published := l != nil && l.materials != nil
	n.mu.Unlock()
	if s.RouteID == "" || isHostRouteCapture(s) {
		if published {
			return material, errors.New("NETWORK_CAPTURE_MATERIAL_ROUTE_CHANGED")
		}
		return materialWithoutDevicePage(material, "This capture has no device-browser proxy route. Use the exported public CA and the platform setup instructions; no device material URL or QR is published."), nil
	}
	if n.Routes == nil {
		return material, errors.New("NETWORK_CAPTURE_MATERIAL_ROUTE_REQUIRED")
	}
	route, err := n.Routes.GetReady(ctx, s.WorkspaceID, s.RouteID, s.DeviceID)
	if err != nil {
		return material, err
	}
	if route.SessionID != s.SessionID || route.HostAddress != s.Address || route.EndpointID != "" || route.CarrierID != "" {
		return material, errors.New("NETWORK_CAPTURE_MATERIAL_ROUTE_CHANGED")
	}
	host, _, _ := net.SplitHostPort(route.ProxyAddress)
	if route.Kind == "direct" && route.Platform == "harmony" && route.RuntimeKind == "simulator" && net.ParseIP(host).IsLoopback() {
		if published {
			return material, errors.New("NETWORK_CAPTURE_MATERIAL_ROUTE_CHANGED")
		}
		return materialWithoutDevicePage(material, "This HarmonyOS emulator capture uses an exact selected VM-process host source. Its Mac loopback listener is not reachable from the device browser, so no device material URL or QR is published. Use the exported public CA and the simulator setup instructions; downloading or installing it does not prove target-App HTTPS acceptance or TLS trust."), nil
	}
	if n.IOSPreparation == nil || n.IOSPreparation.qr == nil {
		return material, errors.New("NETWORK_CAPTURE_QR_COMPONENT_UNAVAILABLE")
	}
	page, material, err := newCaptureMaterialPage(ctx, s, route, material, n.IOSPreparation.qr)
	if err != nil {
		return material, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	l = n.listeners[s.SessionID]
	if n.shuttingDown || !listenerLive(l) || !sameSession(l.session, s) || l.current == nil || l.current.Info.OwnerScope != "manual" || l.current.Info.OwnerID != s.SessionID || l.CA == nil || !bytes.Equal(l.CA.Cert.Raw, page.ca) {
		return contracts.NetworkCaptureMaterials{}, errors.New("NETWORK_CAPTURE_MATERIAL_OWNER_CHANGED")
	}
	if !n.materialRouteLiveLocked(ctx, page) {
		return contracts.NetworkCaptureMaterials{}, errors.New("NETWORK_CAPTURE_MATERIAL_ROUTE_CHANGED")
	}
	l.materials = page
	return material, nil
}

func (n *Netplane) materialRouteLiveLocked(ctx context.Context, page *captureMaterialPage) bool {
	var route contracts.ProxyRoute
	if _, err := n.DB.GetInWorkspace(ctx, "proxy_route", page.route.RouteID, page.session.WorkspaceID, &route); err != nil {
		return false
	}
	if route.State != "ready" || route.ProofRef != page.route.ProofRef || route.SessionID != page.session.SessionID || route.DeviceID != page.session.DeviceID || route.HostAddress != page.session.Address || route.ProxyAddress != page.address || route.ResourceID != page.route.ResourceID {
		return false
	}
	var resource contracts.ResourceClosure
	_, err := n.DB.GetInWorkspace(ctx, "closure", route.ResourceID, page.session.WorkspaceID, &resource)
	return err == nil && resource.Status == "pending" && resource.Kind == "proxy_route" && resource.OwnerScope == "manual" && resource.OwnerID == page.session.SessionID && resource.DeviceID == page.session.DeviceID && resource.ProofRef == route.ProofRef
}

// Rule edits and capture readback do not retire a stable CA page. A different
// capture source, scope or controller does; its setup text belongs to that owner.
func materialSessionMatches(current, original Session) bool {
	return current.State == "active" && current.SessionID == original.SessionID && current.WorkspaceID == original.WorkspaceID && current.DeviceID == original.DeviceID && current.Address == original.Address && current.RouteID == original.RouteID && current.Owner == original.Owner &&
		current.Capture.ScopeHash == original.Capture.ScopeHash && current.Capture.Facts.NativeCaptureID == original.Capture.Facts.NativeCaptureID &&
		current.Capture.Facts.IosPlanID == original.Capture.Facts.IosPlanID && current.Capture.Facts.HostCaptureID == original.Capture.Facts.HostCaptureID
}

func (n *Netplane) serveCaptureMaterials(l *listener, w http.ResponseWriter, r *http.Request) bool {
	n.mu.Lock()
	page := l.materials
	if !page.matches(r) {
		n.mu.Unlock()
		return false
	}
	live := !n.shuttingDown && listenerLive(l) && materialSessionMatches(l.session, page.session) && l.current != nil && l.current.Info.OwnerScope == "manual" && l.current.Info.OwnerID == page.session.SessionID && l.CA != nil && bytes.Equal(l.CA.Cert.Raw, page.ca) && n.materialRouteLiveLocked(r.Context(), page)
	n.mu.Unlock()
	if !live {
		http.NotFound(w, r)
		return true
	}
	page.write(w, r)
	return true
}
