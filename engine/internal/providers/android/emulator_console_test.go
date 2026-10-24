package android

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPinnedAVDConsoleUsesExactSerialAndRejectsRebinding(t *testing.T) {
	for _, mode := range []string{"stable", "serial-changed", "boot-changed", "console-failed"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			marker := filepath.Join(root, "queried")
			log := filepath.Join(root, "commands")
			tool := androidFakeTool(t, `printf '%s\n' "$*" >> `+shellWord(log)+`
if [ "$1" = '-s' ]; then
 [ "$2" = 'emulator-5556' ] && [ "$3" = emu ] && [ "$4" = avd ] && [ "$5" = path ] || exit 17
 : > `+shellWord(marker)+`
 [ `+shellWord(mode)+` != console-failed ] || exit 18
 printf '/tmp/selected.avd\r\nOK\r\n'; exit
fi
[ "$1" = '-t' ] && [ "$2" = 7 ] || exit 19
case "$3" in
 get-serialno)
  if [ -f `+shellWord(marker)+` ] && [ `+shellWord(mode)+` = serial-changed ]; then printf 'emulator-5558\n'; else printf 'emulator-5556\n'; fi;;
 shell) case "$4" in
  *ro.kernel.qemu*) printf '1\n';;
  *boot_id*) if [ -f `+shellWord(marker)+` ] && [ `+shellWord(mode)+` = boot-changed ]; then printf 'bbbbbbbb-1111-2222-3333-444444444444\n'; else printf 'aaaaaaaa-1111-2222-3333-444444444444\n'; fi;;
  *) exit 20;; esac;;
 *) exit 21;; esac
`)
			identity, kind, err := New(tool, nil).runtimeIdentity(context.Background(), "-t", "7")
			if mode == "stable" {
				if err != nil || identity != "android:simulator:/tmp/selected.avd" || kind != "simulator" {
					t.Fatal(identity, kind, err)
				}
			} else if err == nil || identity != "" || kind != "" {
				t.Fatal("changed or unconfirmed console bound to a transport", identity, kind, err)
			}
			raw, _ := os.ReadFile(log)
			if strings.Contains(string(raw), "-t 7 emu") || strings.Contains(string(raw), "-s emulator-5556 shell") || strings.Contains(string(raw), "ro.serialno") {
				t.Fatal("console correction changed shell ownership or used image serial", string(raw))
			}
		})
	}
}
