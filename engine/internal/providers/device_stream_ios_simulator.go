package providers

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dev.vilox/engine/internal/devicestream"
	"howett.net/plist"
)

func (c *IOSDeviceStreamCarrier) openSimulatorAppSocket(ctx context.Context, r devicestream.Record) (net.Conn, string, error) {
	app, err := c.simulatorSocketApp(ctx, r)
	if err != nil {
		return nil, "", &devicestream.Error{Code: "IOS_SIMULATOR_SDK_APP_UNCONFIRMED", BeforeEffect: true, Cause: err}
	}
	port := strconv.Itoa(r.DevicePort)
	addr := r.Metadata["sdkAddress"]
	listeners, err := simulatorSocketOwners(ctx, port, "LISTEN", addr, "*:"+port)
	if err != nil || len(listeners) != 1 || listeners[0] != app.PID {
		return nil, "", &devicestream.Error{Code: "IOS_SIMULATOR_SDK_LISTENER_OWNER_UNCONFIRMED", BeforeEffect: true, Cause: err}
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
	if err == nil {
		// lsof must identify the App's accepted socket, in the server-to-client
		// direction, before any SDK request is placed onto this connection.
		err = verifySimulatorAcceptedSocket(ctx, port, addr+"->"+conn.LocalAddr().String(), app)
	}
	if err != nil {
		if conn != nil {
			if closeErr := conn.Close(); closeErr != nil {
				return conn, "", errors.Join(err, closeErr)
			}
		}
		return nil, "", &devicestream.Error{Code: "IOS_SIMULATOR_SDK_SOCKET_UNCONFIRMED", ClosedProof: devicestream.Proof("simulator-sdk-socket-closed", r), Cause: err}
	}
	return conn, devicestream.Proof(fmt.Sprintf("simulator-sdk-app-socket-%d-%d-%d", app.PID, app.Seconds, app.Microseconds), r), nil
}

func (c *IOSDeviceStreamCarrier) simulatorSocketApp(ctx context.Context, r devicestream.Record) (RuntimeProcessIdentity, error) {
	raw, err := Run(ctx, Command{Tool: c.Tool, Args: []string{"simctl", "spawn", r.DebugTarget, "launchctl", "list"}, Timeout: 5 * time.Second})
	if err != nil {
		return RuntimeProcessIdentity{}, err
	}
	pid := 0
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || !strings.HasPrefix(fields[2], "UIKitApplication:"+r.AppID+"[") || fields[0] == "-" {
			continue
		}
		n, err := strconv.Atoi(fields[0])
		if err != nil || n < 1 || pid != 0 {
			return RuntimeProcessIdentity{}, errors.New("IOS_SIMULATOR_SDK_PROCESS_AMBIGUOUS")
		}
		pid = n
	}
	if pid == 0 {
		return RuntimeProcessIdentity{}, errors.New("IOS_SIMULATOR_SDK_APP_NOT_RUNNING")
	}
	raw, err = Run(ctx, Command{Tool: c.Tool, Args: []string{"simctl", "get_app_container", r.DebugTarget, r.AppID, "app"}, Timeout: 5 * time.Second})
	if err != nil {
		return RuntimeProcessIdentity{}, err
	}
	path := strings.TrimSpace(string(raw))
	if !filepath.IsAbs(path) {
		return RuntimeProcessIdentity{}, errors.New("IOS_SIMULATOR_SDK_APP_PATH_UNCONFIRMED")
	}
	info, err := os.ReadFile(filepath.Join(path, "Info.plist"))
	if err != nil {
		return RuntimeProcessIdentity{}, err
	}
	var application struct {
		ID         string `plist:"CFBundleIdentifier"`
		Executable string `plist:"CFBundleExecutable"`
	}
	if _, err := plist.Unmarshal(info, &application); err != nil || application.ID != r.AppID ||
		application.Executable == "" || filepath.Base(application.Executable) != application.Executable {
		return RuntimeProcessIdentity{}, errors.New("IOS_SIMULATOR_SDK_APP_BUNDLE_UNCONFIRMED")
	}
	executable, err := filepath.EvalSymlinks(filepath.Join(path, application.Executable))
	if err != nil {
		return RuntimeProcessIdentity{}, err
	}
	process, exists, err := ReadRuntimeProcess(pid)
	if err != nil || !exists || process.Executable != executable || process.UID != os.Getuid() {
		return RuntimeProcessIdentity{}, errors.Join(errors.New("IOS_SIMULATOR_SDK_PROCESS_IDENTITY_CHANGED"), err)
	}
	return process, nil
}

func simulatorSocketOwners(ctx context.Context, port, state string, names ...string) ([]int, error) {
	raw, err := Run(ctx, Command{
		Tool:               "/usr/sbin/lsof",
		Args:               []string{"-nP", "-a", "-i4TCP:" + port, "-sTCP:" + state, "-Fpn"},
		Timeout:            2 * time.Second,
		RequireEmptyStderr: true,
	})
	if err != nil {
		var failure *CommandError
		// With no matching socket lsof exits 1. During accept, an empty
		// result is an observation to poll, never evidence of ownership.
		if state == "ESTABLISHED" && errors.As(err, &failure) && failure.ExitCode == 1 &&
			failure.ContextErr == nil && failure.Signal == nil && failure.OutputComplete &&
			len(failure.Stdout) == 0 && len(failure.Stderr) == 0 {
			return nil, nil
		}
		return nil, err
	}
	var owners []int
	pid := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if value, ok := strings.CutPrefix(line, "p"); ok {
			pid, err = strconv.Atoi(value)
			if err != nil || pid < 1 {
				return nil, errors.New("IOS_SIMULATOR_SDK_SOCKET_INVENTORY_INVALID")
			}
		}
		for _, name := range names {
			if line == "n"+name {
				if pid == 0 {
					return nil, errors.New("IOS_SIMULATOR_SDK_SOCKET_INVENTORY_INVALID")
				}
				owners = append(owners, pid)
			}
		}
	}
	return owners, nil
}

func verifySimulatorAcceptedSocket(ctx context.Context, port, endpoint string, app RuntimeProcessIdentity) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for {
		owners, err := simulatorSocketOwners(ctx, port, "ESTABLISHED", endpoint)
		if err != nil {
			return err
		}
		if len(owners) != 0 {
			current, exists, err := ReadRuntimeProcess(app.PID)
			if len(owners) != 1 || owners[0] != app.PID || err != nil || !exists || current != app {
				return errors.Join(errors.New("IOS_SIMULATOR_SDK_SOCKET_OWNER_CHANGED"), err)
			}
			return ctx.Err()
		}
		// TCP connect can finish before the server accepts its socket.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}
