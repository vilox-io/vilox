package android

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/vilox-io/vilox/engine/internal/providers"
)

var emulatorCarrier = regexp.MustCompile(`^emulator-[1-9][0-9]*$`)

// The emulator console accepts one connection at a time. Console commands for
// the same emulator are serialized here; distinct emulators still run
// concurrently.
func (p *Provider) emulatorConsole(ctx context.Context, serial string, timeout time.Duration, args ...string) ([]byte, error) {
	lock, _ := p.consoleLocks.LoadOrStore(serial, new(sync.Mutex))
	lock.(*sync.Mutex).Lock()
	defer lock.(*sync.Mutex).Unlock()
	return providers.Run(ctx, providers.Command{Tool: p.Tool, Args: append([]string{"-s", serial}, args...), Timeout: timeout})
}

// ADB's emulator console does not accept a transport ID. Resolve only that
// read-only query through the pinned transport's own serial.
func (p *Provider) pinnedAVDPath(ctx context.Context, transport string) ([]byte, error) {
	read := func(args ...string) (string, error) {
		raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: append([]string{"-t", transport}, args...), Timeout: 5 * time.Second})
		return strings.TrimSpace(string(raw)), err
	}
	serial, err := read("get-serialno")
	if err != nil {
		return nil, err
	}
	if !emulatorCarrier.MatchString(serial) {
		return nil, errors.New("invalid Android emulator serial")
	}
	return p.emulatorConsole(ctx, serial, 5*time.Second, "emu", "avd", "path")
}
