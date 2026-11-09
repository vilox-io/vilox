// Package iossimcapture owns the explicitly configured, signed macOS transparent
// proxy component. It never substitutes launch environment proxy variables or
// changes shared Mac proxy preferences.
package iossimcapture

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

//go:embed Sources/*.swift
var sources embed.FS

const ProviderID = "dev.vilox.simulatorcapture.provider"

// Installed by the standard plugin runtime installer as one managed companion.
const ManagedApplication = "/Applications/Vilox Simulator Capture.app"
const SetupRequired = "IOS_SIMULATOR_CAPTURE_COMPONENT_SETUP_REQUIRED"

type Target struct {
	SimulatorID string   `json:"simulatorID"`
	AppIDs      []string `json:"appIDs"`
}
type Configuration struct {
	IngressToken string   `json:"ingressToken,omitempty"`
	SessionID    string   `json:"sessionID"`
	CaptureID    string   `json:"captureID"`
	Generation   string   `json:"generation"`
	ProxyHost    string   `json:"proxyHost"`
	ProxyPort    uint16   `json:"proxyPort"`
	Targets      []Target `json:"targets"`
}
type Event struct {
	Sequence uint64 `json:"sequence"`
	Data     map[string]any
}

func (e *Event) UnmarshalJSON(raw []byte) error {
	if err := json.Unmarshal(raw, &e.Data); err != nil {
		return err
	}
	if v, ok := e.Data["sequence"].(float64); ok {
		e.Sequence = uint64(v)
	}
	return nil
}

type ProviderStatus struct {
	SessionID   string  `json:"sessionID"`
	CaptureID   string  `json:"captureID"`
	Generation  string  `json:"generation"`
	ActiveFlows int     `json:"activeFlows"`
	Sequence    uint64  `json:"sequence"`
	EventsLost  bool    `json:"eventsLost"`
	Events      []Event `json:"events"`
}
type Status struct {
	BuildIdentity          string          `json:"buildIdentity"`
	InstalledConfiguration bool            `json:"installedConfiguration"`
	Enabled                bool            `json:"enabled"`
	Status                 int             `json:"status"`
	Configuration          Configuration   `json:"configuration"`
	Provider               *ProviderStatus `json:"provider"`
	Properties             []struct {
		BundleID         string `json:"bundleID"`
		Enabled          bool   `json:"enabled"`
		AwaitingApproval bool   `json:"awaitingUserApproval"`
	} `json:"properties"`
	Result    string `json:"result"`
	Completed bool   `json:"completed"`
}
type Component struct {
	App        string
	Executable string
	Identity   string
}

func SourceIdentity() string {
	entries, _ := sources.ReadDir("Sources")
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, "Sources/"+e.Name())
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		data, _ := sources.ReadFile(name)
		hash := sha256.Sum256(data)
		fmt.Fprintf(&b, "%s:%x\n", name, hash)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// Resolve validates the exact signed source artifact before dispatch. Profile
// installation and platform approval remain independent of compilation.
func Resolve(ctx context.Context) (Component, error) {
	app := os.Getenv("VILOX_IOS_SIMULATOR_CAPTURE_APP")
	if app == "" {
		app = ManagedApplication
	}
	if !filepath.IsAbs(app) {
		return Component{}, errors.New(SetupRequired)
	}
	app = filepath.Clean(app)
	data, err := os.ReadFile(filepath.Join(app, "Contents/Resources/build.json"))
	if err != nil {
		return Component{}, fmt.Errorf("%s: %w", SetupRequired, err)
	}
	var manifest struct {
		BuildIdentity string `json:"buildIdentity"`
		Signed        bool   `json:"signedWithProvisioningProfiles"`
	}
	if err = json.Unmarshal(data, &manifest); err != nil {
		return Component{}, err
	}
	if !manifest.Signed {
		return Component{}, errors.New("IOS_SIMULATOR_CAPTURE_SIGNING_REQUIRED")
	}
	if manifest.BuildIdentity != SourceIdentity() {
		return Component{}, errors.New("IOS_SIMULATOR_CAPTURE_COMPONENT_BUILD_MISMATCH")
	}
	if err = exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", app).Run(); err != nil {
		return Component{}, fmt.Errorf("%s: signature verification: %w", SetupRequired, err)
	}
	for _, path := range []string{filepath.Join(app, "Contents/embedded.provisionprofile"), filepath.Join(app, "Contents/Library/SystemExtensions", ProviderID+".systemextension/Contents/embedded.provisionprofile")} {
		if _, err = os.Stat(path); err != nil {
			return Component{}, fmt.Errorf("%s: profile required: %w", SetupRequired, err)
		}
	}
	return Component{App: app, Executable: filepath.Join(app, "Contents/MacOS/ViloxSimulatorCapture"), Identity: manifest.BuildIdentity}, nil
}

// Run is one canonical invocation. Effectful callers persist their intent first;
// timeout/cancellation cannot be interpreted as no side effect or permission to
// replay the operation. The caller reconciles through read-only status.
func (c Component) Run(ctx context.Context, input *Configuration, args ...string) (Status, error) {
	if err := c.validate(ctx); err != nil {
		return Status{}, err
	}

	timeout, cancel := context.WithTimeout(context.WithoutCancel(ctx), 40*time.Second)
	defer cancel()
	command := exec.CommandContext(timeout, c.Executable, args...)
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return Status{}, err
		}
		command.Stdin = bytes.NewReader(data)
	}
	data, err := command.Output()
	var status Status
	lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
	if len(lines) > 0 && len(lines[len(lines)-1]) > 0 {
		if decodeErr := json.Unmarshal(lines[len(lines)-1], &status); decodeErr != nil {
			return status, errors.Join(err, decodeErr)
		}
	}
	if status.Result == "system_approval_required" {
		return status, errors.New("IOS_SIMULATOR_CAPTURE_SYSTEM_APPROVAL_REQUIRED")
	}
	if err != nil {
		return status, fmt.Errorf("IOS_SIMULATOR_CAPTURE_COMPONENT_OPERATION_UNCONFIRMED: %w", err)
	}
	if status.BuildIdentity != "" && status.BuildIdentity != c.Identity {
		return status, errors.New("IOS_SIMULATOR_CAPTURE_COMPONENT_BUILD_MISMATCH")
	}
	return status, nil
}

func (c Component) validate(ctx context.Context) error {
	manifestData, validateErr := os.ReadFile(filepath.Join(c.App, "Contents/Resources/build.json"))
	if validateErr != nil {
		return validateErr
	}
	var manifest struct {
		Identity string `json:"buildIdentity"`
		Signed   bool   `json:"signedWithProvisioningProfiles"`
	}
	if validateErr = json.Unmarshal(manifestData, &manifest); validateErr != nil {
		return validateErr
	}
	if !manifest.Signed || manifest.Identity != c.Identity {
		return errors.New("IOS_SIMULATOR_CAPTURE_COMPONENT_BUILD_MISMATCH")
	}
	if validateErr = exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", c.App).Run(); validateErr != nil {
		return validateErr
	}
	return nil
}
