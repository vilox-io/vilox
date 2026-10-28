package harmony

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Run the embedded start path, including its device-side deadline validation.
// The launcher records its arguments without starting a worker or package tool.
func TestInstallationShellStartUsesOriginalDeadline(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	for _, remaining := range []int64{900, 1, 0, -1} {
		t.Run(strconv.FormatInt(remaining, 10), func(t *testing.T) {
			dir := t.TempDir()
			tool := filepath.Join(dir, "toybox")
			launch := filepath.Join(dir, "launch")
			shim := "#!" + python + `
import sys,os,hashlib,stat
c,*a=sys.argv[1:]
if c=='id': print(os.getuid())
elif c=='sha256sum': print(hashlib.sha256(open(a[0],'rb').read()).hexdigest()+'  '+a[0])
elif c=='stat':
 s=os.stat(a[-1]);print(a[1].replace('%d',str(s.st_dev)).replace('%i',str(s.st_ino)).replace('%u',str(s.st_uid)).replace('%g',str(s.st_gid)).replace('%a',oct(stat.S_IMODE(s.st_mode))[2:]))
elif c=='cat': sys.stdout.buffer.write(open(a[0],'rb').read())
elif c=='wc': print(len(sys.stdin.buffer.read()))
elif c=='mkdir': os.mkdir(a[-1],0o700)
elif c=='fsync': pass
elif c=='date': print(1800000000)
elif c=='nohup':
 p=os.environ['LAUNCH_RECORD'];temporary=p+'.tmp'
 with open(temporary,'w') as f: f.write('\n'.join(a))
 os.replace(temporary,p)
else: sys.exit('unsupported '+c)
`
			if err = os.WriteFile(tool, []byte(shim), 0700); err != nil {
				t.Fatal(err)
			}
			nonce := strings.Repeat("a", 64)
			root := filepath.Join(dir, "vilox-install-source-"+nonce)
			if err = os.Mkdir(root, 0700); err != nil {
				t.Fatal(err)
			}
			script := strings.ReplaceAll(installationScript, "/bin/toybox", tool)
			script = strings.ReplaceAll(script, "/data/local/tmp/vilox-install-source-", dir+"/vilox-install-source-")
			scriptHash := sourceHash([]byte(script))
			job := []byte(fmt.Sprintf("vilox-install-v1\n%s\n%s\n%s\n1\ninstall\nexample.app\n%d\n%s\n", nonce, strings.Repeat("b", 64), strings.Repeat("c", 64), 1800000000+remaining, scriptHash))
			for name, raw := range map[string][]byte{"source.sh": []byte(script), "job": job} {
				if err = os.WriteFile(filepath.Join(root, name), raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			info, err := exec.Command(tool, "stat", "-c", "%d:%i:%u:%g:%a", root).Output()
			if err != nil {
				t.Fatal(err)
			}
			prepared := fmt.Sprintf("prepared-v1\n%s\n%s\n%s\n", nonce, sourceHash(job), strings.TrimSpace(string(info)))
			if err = os.WriteFile(filepath.Join(root, "prepared"), []byte(prepared), 0600); err != nil {
				t.Fatal(err)
			}
			command := exec.Command("/bin/sh", filepath.Join(root, "source.sh"), "start", root, nonce, scriptHash, sourceHash(job))
			command.Env = append(os.Environ(), "LAUNCH_RECORD="+launch)
			out, err := command.CombinedOutput()
			if remaining <= 0 {
				if err == nil || !strings.Contains(string(out), "SOURCE_DEADLINE_INVALID") {
					t.Fatal("expired start accepted", err, string(out))
				}
				if _, err = os.Stat(launch); !os.IsNotExist(err) {
					t.Fatal("expired source launched", err)
				}
				return
			}
			if err != nil {
				t.Fatal("valid original deadline rejected", err, string(out))
			}
			var raw []byte
			until := time.Now().Add(3 * time.Second)
			for time.Now().Before(until) {
				raw, err = os.ReadFile(launch)
				if err == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if err != nil || !strings.Contains(string(raw), "\n"+strconv.FormatInt(remaining+3, 10)+"\n") {
				t.Fatal("launcher did not receive original deadline plus result grace", err, string(raw))
			}
		})
	}
}
