package harmony

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

// HarmonyOS keeps the trusted-certificate store inside a system-only
// partition: the shell runs as a confined uid with no write access to
// /data/misc/certmanager, and there is no param or bm command that imports a
// CA. The only write path is the Certificate Manager system application, and
// the same UiTest capability that drives the WLAN settings can drive it. This
// file automates that path so capture TLS interception works on an unmodified
// third-party App: the Vilox host CA is imported through the system UI,
// transparent to the App under test.
//
// Navigation mirrors the proxy flow — semantic, not coordinate-fixed. Every
// step reads the live UI tree and locates nodes by text, deriving coordinates
// only from a located node's own bounds. The import page is a deterministic
// state machine: the privacy file picker only exposes the documents the user
// (or this flow) explicitly selects, so the CA is first delivered into the
// shared Download folder the picker can reach, then picked by name.

const (
	certManagerAppID   = "com.ohos.certmanager"
	caDownloadName     = "vilox-ca.pem"
	caRemotePath       = "/storage/media/100/local/files/Docs/Download/" + caDownloadName
	installFromStorage = "Install from storage"
	caCertificatesText = "CA certificates"
	installText        = "Install"
	browseText         = "Browse"
	myPhoneText        = "My phone"
	downloadText       = "Download"
	installedOKText    = "Installed successfully"
	caScanTimeout      = 20 * time.Second
)

// InstallDeviceCA pushes the host CA into the shared Download folder and
// drives Certificate Manager to import it. Returns true once the system
// confirms the install. When the flow cannot complete — the picker layout
// differs, or a dialog never appears — it returns false with the navigation
// error so the caller can surface the manual step instead of pretending the
// CA is trusted.
func (p *Provider) InstallDeviceCA(ctx context.Context, d contracts.Device, caPath string) (bool, error) {
	if d.Platform != "harmony" {
		return false, errors.New("HARMONY_DEVICE_REQUIRED")
	}
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
	}
	if _, err := providers.Run(ctx, providers.Command{
		Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "file", "send", caPath, caRemotePath}, Timeout: 30 * time.Second,
	}); err != nil {
		return false, err
	}
	slog.InfoContext(ctx, "harmony ca pushed, opening certificate manager")
	if err := p.launchCertManager(ctx, d); err != nil {
		return false, err
	}
	if err := p.driveCAImport(ctx, d); err != nil {
		slog.WarnContext(ctx, "harmony ca import navigation failed", "error", err)
		return false, err
	}
	slog.InfoContext(ctx, "harmony ca import confirmed")
	return true, nil
}

func (p *Provider) launchCertManager(ctx context.Context, d contracts.Device) error {
	raw, err := p.shell(ctx, d, []string{"aa", "start", "-a", "MainAbility", "-b", certManagerAppID})
	if err != nil {
		return err
	}
	if !strings.Contains(string(raw), "start ability successfully") {
		return errors.New("HARMONY_CERTMANAGER_LAUNCH_FAILED")
	}
	return sleepCtx(ctx, 1500)
}

// certTree reads the foreground UI tree with the offline warning dismissed.
// The capture proxy may already be active when the CA is (re)installed, so the
// modal can overlay Certificate Manager exactly as it overlays Settings.
func (p *Provider) certTree(ctx context.Context, d contracts.Device) ([]wlanNode, error) {
	return p.settingsTreeClean(ctx, d)
}

// tapText taps the center of the first node carrying the exact text. When a
// clickable ancestor is required the text node itself is often a label inside
// a clickable container; tapping the label center still lands inside the
// container's hit region, so the tap activates it.
func (p *Provider) tapText(ctx context.Context, d contracts.Device, nodes []wlanNode, text string) error {
	for _, n := range findByText(nodes, text) {
		if len(n.bounds) == 4 {
			return p.settingsTapNode(ctx, d, n)
		}
	}
	return errors.New("HARMONY_CERT_NODE_MISSING: " + text)
}

func (p *Provider) awaitCertNodes(ctx context.Context, d contracts.Device, match func([]wlanNode) bool) ([]wlanNode, error) {
	deadline := time.Now().Add(caScanTimeout)
	for {
		nodes, err := p.certTree(ctx, d)
		if err == nil && match(nodes) {
			return nodes, nil
		}
		if time.Now().After(deadline) {
			return nil, errors.New("HARMONY_CERT_NAVIGATION_FAILED")
		}
		if err := sleepCtx(ctx, 700); err != nil {
			return nil, err
		}
	}
}

func hasText(text string) func([]wlanNode) bool {
	return func(ns []wlanNode) bool {
		return len(findByText(ns, text)) > 0
	}
}

// driveCAImport walks Certificate Manager from its landing page to the
// confirmed install. Each stage waits for the page that proves the previous
// tap landed before acting, so a slow render never produces a tap on the
// wrong window.
func (p *Provider) driveCAImport(ctx context.Context, d contracts.Device) error {
	// Landing page → "Install from storage".
	nodes, err := p.awaitCertNodes(ctx, d, hasText(installFromStorage))
	if err != nil {
		return err
	}
	if err := p.tapText(ctx, d, nodes, installFromStorage); err != nil {
		return err
	}
	if err := sleepCtx(ctx, 1200); err != nil {
		return err
	}

	// Storage page → "CA certificates" row.
	nodes, err = p.awaitCertNodes(ctx, d, hasText(caCertificatesText))
	if err != nil {
		return err
	}
	if err := p.tapText(ctx, d, nodes, caCertificatesText); err != nil {
		return err
	}
	if err := sleepCtx(ctx, 1000); err != nil {
		return err
	}

	// Confirm dialog → "Install".
	nodes, err = p.awaitCertNodes(ctx, d, hasText(installText))
	if err != nil {
		return err
	}
	if err := p.tapInstallButton(ctx, d, nodes); err != nil {
		return err
	}
	if err := sleepCtx(ctx, 1500); err != nil {
		return err
	}

	// Privacy file picker: Browse tab → My phone → Download → the CA file.
	if err := p.pickCAFile(ctx, d); err != nil {
		return err
	}

	// Terminal confirmation: the install-success dialog carries an OK button.
	nodes, err = p.awaitCertNodes(ctx, d, hasText(installedOKText))
	if err != nil {
		return err
	}
	for _, n := range nodes {
		if n.class == "Button" && n.text == "OK" && n.clickable {
			return p.settingsTapNode(ctx, d, n)
		}
	}
	// The CA is installed even if the OK button is not located; the install is
	// confirmed by the success text itself.
	return nil
}

// tapInstallButton taps the "Install" action in the confirm dialog. The word
// also appears in page titles, so the tap targets the clickable Button node.
func (p *Provider) tapInstallButton(ctx context.Context, d contracts.Device, nodes []wlanNode) error {
	for _, n := range nodes {
		if n.class == "Button" && n.text == installText && n.clickable {
			return p.settingsTapNode(ctx, d, n)
		}
	}
	// Fall back to any node carrying the text when the button exposes no class.
	return p.tapText(ctx, d, nodes, installText)
}

// pickCAFile navigates the privacy file picker to the CA in Download. The
// picker only surfaces items the user explicitly selects, so the flow moves
// through Browse → My phone → Download → the file name. Each step re-reads the
// tree because the picker re-renders its grid on every drill-in.
func (p *Provider) pickCAFile(ctx context.Context, d contracts.Device) error {
	for _, step := range []string{browseText, myPhoneText, downloadText, caDownloadName} {
		nodes, err := p.awaitCertNodes(ctx, d, hasText(step))
		if err != nil {
			return errors.New("HARMONY_CERT_PICKER_STEP_MISSING: " + step)
		}
		if err := p.tapText(ctx, d, nodes, step); err != nil {
			return err
		}
		if err := sleepCtx(ctx, 1200); err != nil {
			return err
		}
	}
	return nil
}
