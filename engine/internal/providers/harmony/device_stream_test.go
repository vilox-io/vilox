package harmony

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicestream"
	"dev.vilox/engine/internal/store"
)

// The official-command fixture owns real loopback listeners. Production code
// still executes the exact HDC argv and consumes its complete mapping inventory.
type streamHDC struct {
	mu                         sync.Mutex
	listener                   net.Listener
	connections                []net.Conn
	local, remote, target      string
	appAddress, neighbor       string
	creates, removes           atomic.Int32
	bootReads                  atomic.Int32
	loseCreate, loseRemoveRead atomic.Bool
	inventoryUnavailable       atomic.Bool
}

func streamHDCFixture(t *testing.T) (*streamHDC, string, int) {
	t.Helper()
	app, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	neighbor, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &streamHDC{appAddress: app.Addr().String(), neighbor: "neighbor tcp:" + strconv.Itoa(neighbor.Addr().(*net.TCPAddr).Port) + " tcp:5555 [Forward]\n"}
	go func() {
		for {
			c, err := app.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	server := httptest.NewServer(http.HandlerFunc(f.command))
	t.Cleanup(func() { server.Close(); f.retire(); app.Close(); neighbor.Close() })
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	tool := filepath.Join(t.TempDir(), "hdc")
	body := "#!" + python + "\nimport json,sys,urllib.request,urllib.error\n" +
		"req=urllib.request.Request(" + strconv.Quote(server.URL) + ",data=json.dumps(sys.argv[1:]).encode(),method='POST')\n" +
		"try:\n r=urllib.request.urlopen(req,timeout=4); sys.stdout.buffer.write(r.read())\n" +
		"except urllib.error.HTTPError as e:\n sys.stdout.buffer.write(e.read()); sys.exit(1)\n"
	if err := os.WriteFile(tool, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	return f, tool, app.Addr().(*net.TCPAddr).Port
}

func (f *streamHDC) retire() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listener != nil {
		f.listener.Close()
		f.listener = nil
	}
	for _, c := range f.connections {
		c.Close()
	}
	f.connections = nil
}

func (f *streamHDC) command(w http.ResponseWriter, r *http.Request) {
	var args []string
	if json.NewDecoder(r.Body).Decode(&args) != nil || len(args) < 4 || args[0] != "-t" || args[1] != "selected" {
		http.Error(w, "unexpected argv", 400)
		return
	}
	if args[2] == "shell" {
		switch args[3] {
		case "'bm' 'get' '--udid'":
			fmt.Fprintln(w, testUDID)
		case "'cat' '/proc/sys/kernel/random/boot_id'":
			f.bootReads.Add(1)
			fmt.Fprintln(w, proxyTestBoot)
		default:
			http.Error(w, "unexpected shell", 400)
		}
		return
	}
	if args[2] != "fport" {
		http.Error(w, "unexpected command", 400)
		return
	}
	if args[3] == "ls" && len(args) == 4 {
		if f.inventoryUnavailable.Load() {
			http.Error(w, "inventory response lost", 500)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		io.WriteString(w, f.neighbor)
		if f.listener != nil {
			fmt.Fprintf(w, "%s %s %s [Forward]\n", f.target, f.local, f.remote)
		}
		return
	}
	if args[3] == "rm" && len(args) == 6 {
		f.mu.Lock()
		match := f.listener != nil && args[4] == f.local && args[5] == f.remote && f.target == "selected"
		f.mu.Unlock()
		if !match {
			http.Error(w, "cannot remove another owner", 409)
			return
		}
		f.removes.Add(1)
		f.retire()
		if f.loseRemoveRead.Load() {
			f.inventoryUnavailable.Store(true)
		}
		io.WriteString(w, "[Success]Remove forward task success\n")
		return
	}
	if len(args) != 5 || !strings.HasPrefix(args[3], "tcp:") || args[4] != "tcp:"+strings.Split(f.appAddress, ":")[1] {
		http.Error(w, "unexpected endpoint", 400)
		return
	}
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strings.TrimPrefix(args[3], "tcp:")))
	if err != nil {
		http.Error(w, "port busy", 409)
		return
	}
	f.mu.Lock()
	f.listener, f.local, f.remote, f.target = l, args[3], args[4], "selected"
	f.mu.Unlock()
	f.creates.Add(1)
	go func() {
		for {
			down, err := l.Accept()
			if err != nil {
				return
			}
			up, err := net.Dial("tcp4", f.appAddress)
			if err != nil {
				down.Close()
				return
			}
			f.mu.Lock()
			f.connections = append(f.connections, up, down)
			f.mu.Unlock()
			go func() {
				defer up.Close()
				defer down.Close()
				copied := make(chan struct{}, 2)
				go func() { _, _ = io.Copy(up, down); copied <- struct{}{} }()
				go func() { _, _ = io.Copy(down, up); copied <- struct{}{} }()
				<-copied
				up.Close()
				down.Close()
				<-copied
			}()
		}
	}()
	if f.loseCreate.Load() {
		http.Error(w, "create response lost", 500)
		return
	}
	io.WriteString(w, "[Forward]Forwardport result:OK\n")
}

func streamManager(t *testing.T, tool string, port int) (*devicestream.Manager, *store.Store, devicestream.Request) {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	d := contracts.Device{DeviceID: "selected-device", Platform: "harmony", Kind: "physical", PlatformIdentityRef: "harmony:" + testUDID,
		DebugTarget: "selected", ConnectionGeneration: "generation", Epoch: "1", SessionID: "native-session", HoldID: "owned-hold"}
	for _, doc := range []store.Doc{
		{Kind: "workspace", ID: "w", Workspace: "w", Value: contracts.Workspace{WorkspaceID: "w"}},
		{Kind: "device", ID: d.DeviceID, Value: d},
		{Kind: "hold", ID: d.HoldID, Workspace: "w", Value: contracts.Hold{HoldID: d.HoldID, DeviceID: d.DeviceID, WorkspaceID: "w", OwnerID: "manual-owner", OwnerKind: "manual", Epoch: d.Epoch, SessionID: d.SessionID, State: "active"}},
	} {
		if err := db.Put(context.Background(), doc.Kind, doc.ID, doc.Workspace, doc.Value); err != nil {
			t.Fatal(err)
		}
	}
	resolve := devicestream.Resolver(func(context.Context, string, string, string, string) (devicestream.Declaration, error) {
		return devicestream.Declaration{DevicePort: port, ManifestSHA256: strings.Repeat("a", 64)}, nil
	})
	m, err := devicestream.New(db, map[string]devicestream.Carrier{"harmony": New(tool, nil).DeviceStreamCarrier()}, resolve, "fixture-engine", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.CloseOwned(context.Background()) })
	return m, db, devicestream.Request{StreamID: "sdk-stream", DeviceID: d.DeviceID, PluginID: "extension", PluginVersion: "1", BridgeID: "sdk", AppID: "example.app", HoldID: d.HoldID}
}

func TestDeviceStreamHDCRealForwardBytesAndExactDurableClosure(t *testing.T) {
	f, tool, port := streamHDCFixture(t)
	m, db, q := streamManager(t, tool, port)
	r, err := m.Open(context.Background(), "w", q)
	if err != nil || r.State != "ready" || r.Kind != "forward" || r.BootIdentity != "" || f.bootReads.Load() != 0 {
		t.Fatal(r, err)
	}
	peer, err := net.Dial("tcp4", r.HostAddress)
	if err != nil {
		t.Fatal(err)
	}
	peer.SetDeadline(time.Now().Add(3 * time.Second))
	want := []byte{0, 0, 0, 6, 'S', 'D', 'K', 0, 0xff, 0x80}
	if _, err := peer.Write(want); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(peer, got); err != nil || !bytes.Equal(got, want) {
		t.Fatal(got, err)
	}
	peer.Close()
	if _, err := m.Verify(context.Background(), "w", q.StreamID); err != nil {
		t.Fatal(err)
	}
	r, err = m.Close(context.Background(), "w", q.StreamID)
	var closure contracts.ResourceClosure
	_, readErr := db.Get(context.Background(), "closure", r.ResourceID, &closure)
	if err != nil || readErr != nil || r.State != "closed" || closure.Status != "closed" || f.creates.Load() != 1 || f.removes.Load() != 1 || f.neighbor == "" {
		t.Fatal(r, closure, err, readErr, f.creates.Load(), f.removes.Load())
	}
}

func TestDeviceStreamHDCUnknownCreateAndRemoveAreNeverReplayed(t *testing.T) {
	f, tool, port := streamHDCFixture(t)
	f.loseCreate.Store(true)
	m, _, q := streamManager(t, tool, port)
	r, err := m.Open(context.Background(), "w", q)
	if err == nil || r.State != "unresolved" {
		t.Fatal(r, err)
	}
	if _, err := m.Open(context.Background(), "w", q); err != nil || f.creates.Load() != 1 {
		t.Fatal("create replayed", err, f.creates.Load())
	}
	f.loseRemoveRead.Store(true)
	r, err = m.Close(context.Background(), "w", q.StreamID)
	if err == nil || r.State != "unresolved" || r.Operation != "close" || f.removes.Load() != 1 {
		t.Fatal(r, err, f.removes.Load())
	}
	if _, err := m.Close(context.Background(), "w", q.StreamID); err == nil || f.removes.Load() != 1 {
		t.Fatal("unknown remove replayed", err, f.removes.Load())
	}
	f.inventoryUnavailable.Store(false)
	r, err = m.Close(context.Background(), "w", q.StreamID)
	if err != nil || r.State != "closed" || f.creates.Load() != 1 || f.removes.Load() != 1 {
		t.Fatal(r, err)
	}
}

func TestDeviceStreamHDCForeignHostPortOwnerIsNeverRemoved(t *testing.T) {
	f, tool, port := streamHDCFixture(t)
	m, _, q := streamManager(t, tool, port)
	r, err := m.Open(context.Background(), "w", q)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.target = "different-device"
	f.mu.Unlock()
	r, err = m.Close(context.Background(), "w", q.StreamID)
	if err == nil || r.State != "unresolved" || f.removes.Load() != 0 {
		t.Fatal("foreign host port was removed", r, err, f.removes.Load())
	}
}

func TestDeviceStreamHDCKnownBootIsActuallyCheckedBeforeCreate(t *testing.T) {
	f, tool, port := streamHDCFixture(t)
	m, db, q := streamManager(t, tool, port)
	var d contracts.Device
	if _, err := db.Get(context.Background(), "device", q.DeviceID, &d); err != nil {
		t.Fatal(err)
	}
	d.BootIdentity = "11111111-2222-3333-4444-555555555555"
	if err := db.Put(context.Background(), "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Open(context.Background(), "w", q); err == nil || f.creates.Load() != 0 || f.bootReads.Load() == 0 {
		t.Fatal("known changed boot was ignored", err, f.creates.Load(), f.bootReads.Load())
	}
}
