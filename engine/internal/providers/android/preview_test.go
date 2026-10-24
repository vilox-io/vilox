package android

import (
	"context"
	"dev.vilox/engine/internal/providers"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type previewFixture struct {
	provider                                              *Provider
	artifact, commands, effects, forward, remote, retired string
	started                                               string
}

func newPreviewFixture(t *testing.T, mode string, port int) previewFixture {
	t.Helper()
	root := t.TempDir()
	f := previewFixture{
		artifact: filepath.Join(root, "scrcpy.jar"), commands: filepath.Join(root, "commands"),
		effects: filepath.Join(root, "effects"), forward: filepath.Join(root, "forward"),
		remote: filepath.Join(root, "remote"), retired: filepath.Join(root, "retired"), started: filepath.Join(root, "started"),
	}
	if err := os.WriteFile(f.artifact, []byte("isolated preview artifact"), 0600); err != nil {
		t.Fatal(err)
	}
	body := `root=ROOT
mode=MODE
port=PORT
printf '%s\n' "$*" >> "$root/commands"
if [ "$1" = devices ]; then
 printf 'List of devices attached\n192.0.2.44:5555 device transport_id:42\n'; exit
fi
[ "$1" = -t ] && [ "$2" = 42 ] || exit 11
[ "$mode" != retired ] && [ ! -f "$root/retired" ] || exit 12
case "$3" in
 push)
  printf '%s\n' "$5" > "$root/remote"
  printf 'push\n' >> "$root/effects"
  case "$mode" in
   changed-after-push) touch "$root/changed";;
   retired-after-push) touch "$root/retired";;
   push-error) exit 13;;
  esac;;
 forward)
  case "$4" in
   tcp:0)
    printf 'forward\n' >> "$root/effects"
    printf '192.0.2.44:5555 tcp:%s %s\n' "$port" "$5" > "$root/forward"
    case "$mode" in
     changed-after-forward) touch "$root/changed";;
     invalid-receipt) printf 'not-a-port\n'; exit;;
    esac
    printf '%s\n' "$port";;
   --list)
    printf 'other-device tcp:9999 localabstract:keep\n'
    if [ -f "$root/forward" ]; then cat "$root/forward"; fi;;
   --remove)
    printf 'remove %s\n' "$5" >> "$root/effects"
    [ "$5" = "tcp:$port" ] || exit 14
    if [ "$mode" = remove-unconfirmed ]; then exit; fi
    rm -f "$root/forward";;
   *) exit 15;;
  esac;;
 shell)
  case "$4" in
   *"'getprop' 'ro.kernel.qemu'"*) printf '0\n';;
   *"'getprop' 'ro.serialno'"*)
    if [ "$mode" = wrong-hardware ] || [ -f "$root/changed" ]; then printf 'OTHER_DEVICE\n'; else printf 'ANDROID123456\n'; fi;;
   *"'cat' '/proc/sys/kernel/random/boot_id'"*) printf '694229a4-f7cb-4da6-a088-ec698982d232\n';;
   CLASSPATH=*)
    printf 'start\n' >> "$root/effects"
    printf '%s\n' "$$" > "$root/started"
    exec sleep 30;;
   *"'rm' '-f'"*)
    [ "$4" = "'rm' '-f' '$(cat "$root/remote")'" ] || exit 16
    printf 'delete-remote\n' >> "$root/effects"
    rm -f "$root/remote";;
   *) exit 17;;
  esac;;
 *) exit 18;;
esac
`
	body = strings.NewReplacer("ROOT", shellWord(root), "MODE", shellWord(mode), "PORT", strconv.Itoa(port)).Replace(body)
	f.provider = New(androidFakeTool(t, body), providers.NewRegistry())
	return f
}

func (f previewFixture) read(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(raw)
}

func (f previewFixture) assertPinned(t *testing.T) {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSpace(f.read(t, f.commands)), "\n") {
		if line != "devices -l" && !strings.HasPrefix(line, "-t 42 ") {
			t.Fatal("preview used an unpinned carrier", line)
		}
	}
}

// The listener supplies only the pinned scrcpy header; no ADB or device exists.
func previewStream(t *testing.T, valid bool) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		header := make([]byte, 69)
		if valid {
			binary.BigEndian.PutUint32(header[65:], 0x68323634)
		}
		_, _ = conn.Write(header)
		<-stop
	}()
	t.Cleanup(func() { close(stop); _ = listener.Close(); <-done })
	return listener.Addr().(*net.TCPAddr).Port
}

func awaitPreviewProcess(t *testing.T, f previewFixture) int {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		raw := f.read(t, f.started)
		if pid, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && pid > 0 {
			return pid
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("owned preview child did not start")
	return 0
}

func TestPreviewRejectsRetiredOrChangedTransportBeforeFurtherWrites(t *testing.T) {
	for _, tc := range []struct{ mode, effects string }{
		{"retired", ""}, {"wrong-hardware", ""},
		{"changed-after-push", "push\n"}, {"retired-after-push", "push\n"},
		{"changed-after-forward", "push\nforward\n"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			f := newPreviewFixture(t, tc.mode, 23456)
			reader, err := f.provider.Video(context.Background(), lifecycleDevice(), f.artifact)
			if err == nil || reader != nil {
				t.Fatal("unconfirmed preview identity accepted", reader, err)
			}
			if got := f.read(t, f.effects); got != tc.effects {
				t.Fatal("preview crossed the identity boundary", got)
			}
			f.assertPinned(t)
		})
	}
}

func TestPreviewClosesOnlyItsPinnedForwardRemoteAndHostChild(t *testing.T) {
	port := previewStream(t, true)
	f := newPreviewFixture(t, "healthy", port)
	reader, err := f.provider.Video(context.Background(), lifecycleDevice(), f.artifact)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	pid := awaitPreviewProcess(t, f)
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal("repeat close changed its terminal result", err)
	}
	select {
	case <-reader.Reader.(*previewConn).closed:
	default:
		t.Fatal("active close left its context watcher waiting")
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatal("owned host child was not reaped", err)
	}
	want := fmt.Sprintf("push\nforward\nstart\nremove tcp:%d\ndelete-remote\n", port)
	if got := f.read(t, f.effects); got != want {
		t.Fatal("preview did not close exactly its owned resources", got)
	}
	if f.read(t, f.forward) != "" || f.read(t, f.remote) != "" {
		t.Fatal("closed preview retained its confirmed resources")
	}
	f.assertPinned(t)
}

func TestPreviewFailureClosesKnownResourcesWithoutGuessingPort(t *testing.T) {
	for _, mode := range []string{"push-error", "invalid-receipt", "invalid-header"} {
		t.Run(mode, func(t *testing.T) {
			port := 23456
			if mode == "invalid-header" {
				port = previewStream(t, false)
			}
			f := newPreviewFixture(t, mode, port)
			reader, err := f.provider.Video(context.Background(), lifecycleDevice(), f.artifact)
			if err == nil || reader != nil {
				t.Fatal("preview failure not returned", reader, err)
			}
			effects := f.read(t, f.effects)
			if strings.Count(effects, "delete-remote\n") != 1 || f.read(t, f.remote) != "" {
				t.Fatal("partial startup did not clean its upload exactly once", effects)
			}
			if mode == "invalid-header" {
				if strings.Count(effects, "remove tcp:") != 1 || f.read(t, f.forward) != "" {
					t.Fatal("failed stream retained its known forwarding rule", effects)
				}
			} else if strings.Contains(effects, "remove tcp:") {
				t.Fatal("cleanup guessed a forwarding port", effects)
			}
			if mode == "invalid-receipt" && f.read(t, f.forward) == "" {
				t.Fatal("fixture did not preserve the unconfirmed allocation")
			}
			f.assertPinned(t)
		})
	}
}

func TestPreviewCloseReturnsResourceUncertaintyWithoutTouchingAnotherOwner(t *testing.T) {
	for _, mode := range []string{"retired-on-close", "replaced-forward", "remove-unconfirmed"} {
		t.Run(mode, func(t *testing.T) {
			port := previewStream(t, true)
			f := newPreviewFixture(t, mode, port)
			reader, err := f.provider.Video(context.Background(), lifecycleDevice(), f.artifact)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = reader.Close() })
			pid := awaitPreviewProcess(t, f)
			if mode == "retired-on-close" {
				if err := os.WriteFile(f.retired, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "replaced-forward" {
				if err := os.WriteFile(f.forward, []byte(fmt.Sprintf("192.0.2.44:5555 tcp:%d localabstract:other-owner\n", port)), 0600); err != nil {
					t.Fatal(err)
				}
			}
			closeErr := reader.Close()
			if closeErr == nil || reader.Close() != closeErr {
				t.Fatal("resource uncertainty was lost or close was repeated", closeErr)
			}
			if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
				t.Fatal("identity loss prevented exact host child closure", err)
			}
			if f.read(t, f.forward) == "" {
				t.Fatal("unconfirmed or replaced forward was removed")
			}
			effects := f.read(t, f.effects)
			if mode != "remove-unconfirmed" && strings.Contains(effects, "remove tcp:") {
				t.Fatal("another owner's forward was mutated", effects)
			}
			if mode == "retired-on-close" && strings.Contains(effects, "delete-remote") {
				t.Fatal("cleanup wrote to a retired transport", effects)
			}
			f.assertPinned(t)
		})
	}
}

func TestPreviewCancellationInterruptsTheInitialHeaderRead(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	f := newPreviewFixture(t, "healthy", listener.Addr().(*net.TCPAddr).Port)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		reader, err := f.provider.Video(ctx, lifecycleDevice(), f.artifact)
		if reader != nil {
			_ = reader.Close()
		}
		finished <- err
	}()
	_ = listener.(*net.TCPListener).SetDeadline(time.Now().Add(2 * time.Second))
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal("preview did not reach its stream handshake", err)
	}
	defer conn.Close()
	cancel()
	select {
	case err := <-finished:
		if err == nil {
			t.Fatal("cancelled header read returned a usable preview")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("header read ignored context cancellation")
	}
	if got := f.read(t, f.effects); strings.Count(got, "remove tcp:") != 1 || strings.Count(got, "delete-remote\n") != 1 {
		t.Fatal("cancelled handshake did not close its resources exactly once", got)
	}
	f.assertPinned(t)
}

func TestPreviewConnConcurrentCloseRetainsOneCleanupResult(t *testing.T) {
	left, right := net.Pipe()
	defer right.Close()
	failure := errors.New("owned resource closure unconfirmed")
	calls := 0
	conn := &previewConn{Conn: left, closed: make(chan struct{}), closeExtra: func() error { calls++; return failure }}
	var group sync.WaitGroup
	for i := 0; i < 8; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			if err := conn.Close(); !errors.Is(err, failure) {
				t.Error("cleanup failure not returned", err)
			}
		}()
	}
	group.Wait()
	if calls != 1 {
		t.Fatal("resource cleanup repeated", calls)
	}
	select {
	case <-conn.closed:
	default:
		t.Fatal("close completion was not published")
	}
}
