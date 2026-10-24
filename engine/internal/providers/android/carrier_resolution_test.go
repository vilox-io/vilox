package android

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCarrierResolutionUsesStableHardwareAfterAddressAndTransportReplacement(t *testing.T) {
	for _, oldPresent := range []bool{false, true} {
		t.Run(map[bool]string{false: "address-gone", true: "address-reassigned"}[oldPresent], func(t *testing.T) {
			root := t.TempDir()
			log := filepath.Join(root, "calls")
			inventory := "List of devices attached\n192.0.2.55:5555 device transport_id:43\n"
			if oldPresent {
				inventory += "192.0.2.44:5555 device transport_id:42\n"
			}
			script := "printf '%s\\n' \"$*\" >> " + shellWord(log) + "\n" +
				"if [ \"$1\" = devices ]; then printf %s " + shellWord(inventory) + ";exit;fi\n" +
				"[ \"$1\" = -t ] || exit 10\n" +
				"case \"$4\" in\n" +
				" *\"'getprop' 'ro.kernel.qemu'\"*) printf '0\\n';;\n" +
				" *\"'getprop' 'ro.serialno'\"*) if [ \"$2\" = 43 ];then printf '" + testSerial + "\\n';else printf 'ANOTHER_PHONE\\n';fi;;\n" +
				" *\"'/proc/sys/kernel/random/boot_id'\"*) printf '" + testBoot + "\\n';;\n" +
				" *) exit 11;;\nesac\n"
			provider := New(androidFakeTool(t, script), nil)
			transport, err := provider.pinLifecycleTransport(context.Background(), lifecycleDevice())
			if err != nil || transport.id != "43" || transport.target != "192.0.2.55:5555" {
				t.Fatal(transport, err)
			}
			raw, _ := os.ReadFile(log)
			if strings.Contains(string(raw), "force-stop") || strings.Contains(string(raw), "forward") {
				t.Fatal("carrier resolution mutated a phone", string(raw))
			}
		})
	}
}
