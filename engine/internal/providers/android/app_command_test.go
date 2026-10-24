package android

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestAppCommandScriptPreservesLiteralArgumentsAndOriginalExit(t *testing.T) {
	directory := t.TempDir()
	script := filepath.Join(directory, "source.sh")
	if err := os.WriteFile(script, appCommandScript, 0600); err != nil {
		t.Fatal(err)
	}
	command := "#!/usr/bin/env python3\nimport json,os,sys\nwith open(os.environ['VILOX_ARGV_TEST'],'w') as f: json.dump(sys.argv[1:],f)\nprint('Status: ok')\nsys.exit(int(os.environ['VILOX_EXIT_TEST']))\n"
	if err := os.WriteFile(filepath.Join(directory, "am"), []byte(command), 0700); err != nil {
		t.Fatal(err)
	}
	args := []string{"am", "start", "-W", "--es", "literal", "quotes '\" $() `x` ; 雪\n\n", "--es", "empty", ""}
	for _, code := range []string{"0", "7"} {
		argv := []string{script, "31", "launch"}
		for _, arg := range args {
			argv = append(argv, "x"+base64.StdEncoding.EncodeToString([]byte(arg)))
		}
		cmd := exec.Command("/bin/sh", argv...)
		target := filepath.Join(directory, "argv.json")
		cmd.Env = append(os.Environ(), "PATH="+directory+":"+os.Getenv("PATH"), "VILOX_ARGV_TEST="+target, "VILOX_EXIT_TEST="+code)
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.HasSuffix(string(out), "\n__VILOX_APP_RESULT__31:launch:"+code+"\n") {
			t.Fatal(string(out), err)
		}
		raw, err := os.ReadFile(target)
		var got []string
		if err != nil || json.Unmarshal(raw, &got) != nil || !reflect.DeepEqual(got, args[1:]) {
			t.Fatal("literal argv changed", got, err)
		}
	}
}
