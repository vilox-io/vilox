package android

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestWebViewTransportPinsCurrentRuntimeAroundHardwareProof(t *testing.T) {
	for _, mode := range []string{"healthy", "runtime-changed", "hardware-changed"} {
		t.Run(mode, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "reassigned")
			tool := androidFakeTool(t, `
if [ "$1" = devices ]; then printf 'List of devices attached\n192.0.2.44:5555 device transport_id:42\n'; exit; fi
[ "$1" = '-t' ] && [ "$2" = 42 ] && [ "$3" = shell ] || exit 11
case "$4" in
 *"'getprop' 'ro.kernel.qemu'"*) printf '0\n';;
 *"'getprop' 'ro.serialno'"*)
  if [ -f `+shellWord(marker)+` ]; then printf 'OTHER_HARDWARE\n'; else printf '`+testSerial+`\n'; fi;;
 *) exit 13;;
esac
`)
			var reads atomic.Int32
			address := serveADBShell(t, func(script string, conn net.Conn) {
				if script != "cat /proc/sys/kernel/random/boot_id" {
					t.Error("unexpected read", script)
				}
				count := reads.Add(1)
				boot := testBoot
				if mode == "runtime-changed" && count == 2 {
					boot = nextBoot
				}
				if mode == "hardware-changed" {
					if err := os.WriteFile(marker, nil, 0600); err != nil {
						t.Error(err)
					}
				}
				_, _ = conn.Write(shellPacket(1, []byte(boot+"\n")))
				_, _ = conn.Write(shellPacket(3, []byte{0}))
			})
			t.Setenv("ADB_SERVER_SOCKET", "tcp:"+address)
			d := lifecycleDevice()
			d.BootIdentity = nextBoot // Device history does not guard a new browser.
			reader, err := New(tool, nil).pinWebViewTransport(context.Background(), d)
			if mode == "healthy" {
				if err != nil || reader.runtimeBoot != testBoot || reader.id != "42" || reads.Load() != 2 {
					t.Fatal("current runtime not pinned", reader, err, reads.Load())
				}
			} else if reader != nil || err == nil {
				t.Fatal("changed hardware/runtime was bound", reader, err)
			} else if mode == "runtime-changed" && !strings.Contains(err.Error(), "RUNTIME_CHANGED") {
				t.Fatal("lost runtime-change diagnosis", err)
			} else if mode == "hardware-changed" && !strings.Contains(err.Error(), "IDENTITY_CHANGED") {
				t.Fatal("lost hardware-change diagnosis", err)
			}
		})
	}
}
