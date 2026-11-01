package providers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicestream"
	"dev.vilox/engine/internal/store"
)

type ownerSocketCarrier struct{ address string }

func (*ownerSocketCarrier) Plan(context.Context, contracts.Device, int, string) (devicestream.Plan, error) {
	return devicestream.Plan{Kind: "socket"}, nil
}
func (c *ownerSocketCarrier) Open(ctx context.Context, r devicestream.Record) (net.Conn, string, error) {
	if c.address == "" {
		return nil, "", errors.New("FIXTURE_MUST_NOT_REOPEN")
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", c.address)
	return conn, devicestream.Proof("fixture-owned-socket", r), err
}
func (*ownerSocketCarrier) Verify(context.Context, devicestream.Record) error { return nil }
func (*ownerSocketCarrier) Close(context.Context, devicestream.Record) (string, error) {
	return "", errors.New("FIXTURE_MUST_NOT_REMOVE")
}
func (*ownerSocketCarrier) ConfirmAbsent(context.Context, devicestream.Record) (string, error) {
	return "", errors.New("FIXTURE_MUST_NOT_GUESS_PORT_ABSENCE")
}

func ownerDeclaration(context.Context, string, string, string, string) (devicestream.Declaration, error) {
	return devicestream.Declaration{DevicePort: 12345, ManifestSHA256: strings.Repeat("a", 64)}, nil
}

// This helper is an owned test Engine, not a device tool or the shared runtime.
// It exits with a live production Manager socket, simulating lost Engine memory.
func TestDeviceStreamOwnerHelperProcess(t *testing.T) {
	if os.Getenv("VILOX_DEVICE_STREAM_OWNER_FIXTURE") != "1" {
		return
	}
	fail := func(err error) {
		if err != nil {
			os.Stderr.WriteString(err.Error())
			os.Exit(2)
		}
	}
	db, err := store.Open(os.Getenv("VILOX_DEVICE_STREAM_OWNER_STATE"))
	fail(err)
	d := contracts.Device{DeviceID: "fixture-device", Platform: "fixture", Kind: "physical", PlatformIdentityRef: "fixture:hardware",
		DebugTarget: "fixture-selected", Epoch: "1", SessionID: "native-session", ConnectionGeneration: "generation", HoldID: "owned-hold"}
	h := contracts.Hold{HoldID: d.HoldID, DeviceID: d.DeviceID, WorkspaceID: "w", OwnerKind: "manual", OwnerID: "manual-owner", Epoch: d.Epoch, SessionID: d.SessionID, State: "active"}
	for _, doc := range []store.Doc{
		{Kind: "workspace", ID: "w", Workspace: "w", Value: contracts.Workspace{WorkspaceID: "w"}},
		{Kind: "device", ID: d.DeviceID, Value: d}, {Kind: "hold", ID: h.HoldID, Workspace: "w", Value: h},
	} {
		fail(db.Put(context.Background(), doc.Kind, doc.ID, doc.Workspace, doc.Value))
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	fail(err)
	go func() {
		conn, err := l.Accept()
		if err == nil {
			defer conn.Close()
			_, _ = io.Copy(conn, conn)
		}
	}()
	m, err := devicestream.New(db, map[string]devicestream.Carrier{"fixture": &ownerSocketCarrier{address: l.Addr().String()}}, ownerDeclaration, "original-child-engine", DeviceStreamOwnerObserver{})
	fail(err)
	r, err := m.Open(context.Background(), "w", devicestream.Request{StreamID: "child-stream", DeviceID: d.DeviceID, PluginID: "fixture-extension", PluginVersion: "1", BridgeID: "sdk", AppID: "fixture.app", HoldID: h.HoldID})
	fail(err)
	fail(json.NewEncoder(os.Stdout).Encode(r))
	_, _ = io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

func TestDeviceStreamOwnerRealChildRetirementClosesOnlyOriginalSocketResource(t *testing.T) {
	observer := DeviceStreamOwnerObserver{}
	if _, err := observer.Current(context.Background()); err != nil {
		t.Skip("host process identity unavailable: " + err.Error())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	root := t.TempDir()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDeviceStreamOwnerHelperProcess$")
	cmd.Env = append(os.Environ(), "VILOX_DEVICE_STREAM_OWNER_FIXTURE=1", "VILOX_DEVICE_STREAM_OWNER_STATE="+root)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var diagnostics bytes.Buffer
	cmd.Stderr = &diagnostics
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stdin.Close()
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
	})
	var r devicestream.Record
	if err := json.NewDecoder(bufio.NewReader(stdout)).Decode(&r); err != nil {
		t.Fatal(err, diagnostics.String())
	}
	if r.HostOwner == nil || r.HostOwner.PID != cmd.Process.Pid || r.State != "ready" {
		t.Fatal("child did not persist actual original owner", r)
	}
	peer, err := net.Dial("tcp4", r.HostAddress)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	peer.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := peer.Write([]byte("live-child-socket")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len("live-child-socket"))
	if _, err := io.ReadFull(peer, got); err != nil || string(got) != "live-child-socket" {
		t.Fatal(got, err)
	}
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	later, err := devicestream.New(db, map[string]devicestream.Carrier{"fixture": &ownerSocketCarrier{}}, ownerDeclaration, "later-test-engine", observer)
	if err != nil {
		t.Fatal(err)
	}
	if err := later.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if current, err := later.Close(ctx, "w", r.StreamID); err == nil || current.State != "unresolved" {
		t.Fatal("live original process guessed retired", current, err)
	}
	stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err, diagnostics.String())
	}
	if _, err := peer.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatal("original process still retained socket", err)
	}
	closed, err := later.Close(ctx, "w", r.StreamID)
	if err != nil || closed.State != "closed" || closed.ProofRef == "" || closed.StudioInstance != "original-child-engine" {
		t.Fatal(closed, err)
	}
	var closure contracts.ResourceClosure
	if _, err := db.Get(ctx, "closure", closed.ResourceID, &closure); err != nil || closure.Status != "closed" || closure.ProofRef != closed.ProofRef {
		t.Fatal(closure, err)
	}
}

func TestDeviceStreamOwnerRealExecKeepsOriginalBirthAlive(t *testing.T) {
	observer := DeviceStreamOwnerObserver{}
	host, err := observer.Current(context.Background())
	if err != nil {
		t.Skip("host process identity unavailable: " + err.Error())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// The first acknowledgement comes from the shell before exec; the second
	// comes from cat, so both identity reads are synchronized with real processes.
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "printf 'ready\\n'; IFS= read -r marker; exec /bin/cat")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var diagnostics bytes.Buffer
	cmd.Stderr = &diagnostics
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stdin.Close()
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
	})
	reader := bufio.NewReader(stdout)
	if line, err := reader.ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatal("shell did not reach exec gate", line, err, diagnostics.String())
	}
	before, exists, err := ReadRuntimeProcess(cmd.Process.Pid)
	if err != nil || !exists {
		t.Fatal("original process identity unavailable", before, exists, err)
	}
	owner := devicestream.HostOwner{HostBoot: host.HostBoot, PID: before.PID, UID: before.UID,
		StartSeconds: before.Seconds, StartMicros: before.Microseconds, Executable: before.Executable}
	if _, err := io.WriteString(stdin, "exec\nalive-after-exec\n"); err != nil {
		t.Fatal(err)
	}
	if line, err := reader.ReadString('\n'); err != nil || line != "alive-after-exec\n" {
		t.Fatal("cat did not confirm exec", line, err, diagnostics.String())
	}
	after, exists, err := ReadRuntimeProcess(owner.PID)
	if err != nil || !exists {
		t.Fatal("exec process identity unavailable", after, exists, err)
	}
	if after.PID != owner.PID || after.UID != owner.UID || after.Seconds != owner.StartSeconds || after.Microseconds != owner.StartMicros {
		t.Fatal("fixture did not preserve original process birth", before, after)
	}
	if after.Executable == owner.Executable {
		t.Fatal("fixture did not replace executable", before, after)
	}
	t.Logf("exec preserved PID=%d UID=%d birth=%d.%06d; executable %q -> %q", owner.PID, owner.UID, owner.StartSeconds, owner.StartMicros, owner.Executable, after.Executable)
	if proof, err := observer.ConfirmRetired(ctx, owner); proof != "" || err == nil || err.Error() != "DEVICE_STREAM_HOST_OWNER_STILL_ALIVE" {
		t.Fatal("exec incorrectly proved retirement", proof, err, before, after)
	}
	stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err, diagnostics.String())
	}
	if proof, err := observer.ConfirmRetired(ctx, owner); proof == "" || err != nil {
		t.Fatal("actual exit did not prove retirement", proof, err)
	}
}
