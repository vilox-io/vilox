package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/vilox-io/vilox/engine/internal/harmonysign"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/toolchain"
)

// vilox device sign-setup is a local, desktop-interactive operator command.
// It never routes through the Engine RPC: the operator runs it before (or
// while repairing) signing material, and its interactive half is a system
// browser OAuth round against Huawei's own pages. Everything after that —
// keystore, certificate, device registration, profile — is unattended.
func signSetupCommand(root string, args []string) int {
	usage := "vilox device sign-setup --platform harmony [--bundle dev.vilox.mobile] [--udid HEX64 ...] [--no-discover]"
	platform := ""
	bundle := "dev.vilox.mobile"
	udids := []string{}
	skipDiscover := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if remainder, ok := strings.CutPrefix(arg, "--platform="); ok {
			platform = remainder
			continue
		} else if remainder, ok := strings.CutPrefix(arg, "--bundle="); ok {
			bundle = remainder
			continue
		} else if remainder, ok := strings.CutPrefix(arg, "--udid="); ok {
			udids = append(udids, remainder)
			continue
		}
		switch arg {
		case "--platform":
			if i+1 >= len(args) {
				return usageError(usage)
			}
			i++
			platform = args[i]
		case "--bundle":
			if i+1 >= len(args) {
				return usageError(usage)
			}
			i++
			bundle = args[i]
		case "--udid":
			if i+1 >= len(args) {
				return usageError(usage)
			}
			i++
			udids = append(udids, args[i])
		case "--no-discover":
			skipDiscover = true
		default:
			return usageError(usage)
		}
	}
	if platform != "harmony" {
		var err error
		if platform == "" {
			err = fmt.Errorf("INVALID_REQUEST: vilox device sign-setup currently supports --platform harmony only")
		} else {
			err = fmt.Errorf("INVALID_REQUEST: vilox device sign-setup platform %q is not supported yet; harmony is the only signing chain that requires server-side material", platform)
		}
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if !skipDiscover {
		discovered, err := discoverHarmonyUDIDs(ctx)
		if err != nil {
			fmt.Fprintf(os.Stderr, "vilox device sign-setup: connected-device discovery skipped: %s\n", err)
		} else {
			udids = mergeUDIDs(udids, discovered)
		}
	}
	if len(udids) == 0 {
		err := fmt.Errorf("INVALID_REQUEST: vilox device sign-setup found no harmony devices connected and no --udid given; connect a device over hdc or pass --udid HEX64 explicitly")
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}

	announce := func(loginURL string) {
		fmt.Fprintf(os.Stderr, "\nHuawei developer login required (once per account).\nA browser window should open automatically. If it does not, open this link on any machine whose browser can reach Huawei:\n\n  %s\n\n", loginURL)
	}

	result, err := harmonysign.EnsureMaterial(ctx, harmonysign.SetupRequest{
		Bundle: bundle,
		UDIDs:  udids,
	}, announce)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	view := map[string]any{
		"signSetup": map[string]any{
			"bundle":    result.Bundle,
			"udids":     result.UDIDs,
			"storeFile": result.StoreFile,
			"certPath":  result.CertPath,
			"profile":   result.Profile,
			"relogin":   result.Relogin,
			"config":    "written to ~/.vilox/device-signing.json",
		},
	}
	_ = json.NewEncoder(os.Stdout).Encode(view)
	fmt.Fprintln(os.Stderr, "Signing material ready. vilox device prepare will now sign and install without further interaction.")
	return 0
}

func mergeUDIDs(explicit, discovered []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, udid := range append(append([]string{}, explicit...), discovered...) {
		normalized := strings.ToUpper(strings.TrimSpace(udid))
		if normalized == "" || seen[normalized] {
			continue
		}
		seen[normalized] = true
		out = append(out, normalized)
	}
	return out
}

// discoverHarmonyUDIDs lists devices the managed hdc sees and reads each
// hardware UDID. The managed toolchain is used so this works on machines
// without a DevEco installation.
func discoverHarmonyUDIDs(ctx context.Context) ([]string, error) {
	hdc, err := toolchain.EnsureHDC(ctx, os.Stderr)
	if err != nil {
		return nil, err
	}
	listCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	raw, err := providers.Run(listCtx, providers.Command{Tool: hdc, Args: []string{"list", "targets"}, Timeout: 10 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("hdc list targets failed: %w", err)
	}
	targets := []string{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line == "[Empty]" {
			continue
		}
		targets = append(targets, line)
	}
	udids := []string{}
	for _, target := range targets {
		probeCtx, probeCancel := context.WithTimeout(ctx, 15*time.Second)
		out, err := providers.Run(probeCtx, providers.Command{Tool: hdc, Args: []string{"-t", target, "shell", "bm get --udid"}, Timeout: 10 * time.Second})
		probeCancel()
		if err != nil {
			continue
		}
		udids = append(udids, extractUDIDs(string(out))...)
	}
	return udids, nil
}

func extractUDIDs(output string) []string {
	udids := []string{}
	for _, token := range strings.FieldsFunc(output, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ' ' || r == '\t'
	}) {
		if len(token) == 64 {
			hex := true
			for _, r := range token {
				if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
					hex = false
					break
				}
			}
			if hex {
				udids = append(udids, strings.ToUpper(token))
			}
		}
	}
	return udids
}
