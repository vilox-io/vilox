package runtimecontrol

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/localipc"
)

func TestLaunchdDefinitionKeepsArgumentsAndNeverRestarts(t *testing.T) {
	t.Setenv("ANDROID_HOME", "/SDK with spaces/<android>&")
	raw := launchdDefinition("dev.vilox.engine.test", "/Registry & space", "/App <new>/vilox-engine", []string{"--state", "/State with spaces"})
	decoder := xml.NewDecoder(strings.NewReader(string(raw)))
	values := map[string][]string{}
	key := ""
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "key", "string":
			var value string
			if err := decoder.DecodeElement(&value, &start); err != nil {
				t.Fatal(err)
			}
			if start.Name.Local == "key" {
				key = value
			} else {
				values[key] = append(values[key], value)
			}
		case "true", "false":
			values[key] = []string{start.Name.Local}
		}
	}
	if strings.Join(values["ProgramArguments"], "|") != "/App <new>/vilox-engine|--state|/State with spaces" || values["ANDROID_HOME"][0] != "/SDK with spaces/<android>&" {
		t.Fatal("argument or environment corruption", values)
	}
	for key, want := range map[string]string{"RunAtLoad": "true", "KeepAlive": "false", "LaunchOnlyOnce": "true"} {
		if strings.Join(values[key], "") != want {
			t.Fatal(key, values[key])
		}
	}
}

// This is a launchd/process integration test, not native-device acceptance.
func TestManagedProcessSurvivesItsLauncherAndDoesNotRestart(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "vilox-service-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	ready := filepath.Join(root, "ready.sock")
	listener, err := localipc.Listen(ready)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_ = listener.(*net.UnixListener).SetDeadline(time.Now().Add(10 * time.Second))
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	label := "dev.vilox.engine.test." + ID("process")
	defer exec.Command("/bin/launchctl", "bootout", "gui/"+strconv.Itoa(os.Getuid())+"/"+label).Run()
	launcher := exec.Command(binary, "-test.run=^TestManagedProcessHelper$", "--", "launcher", label, root)
	if output, err := launcher.CombinedOutput(); err != nil {
		t.Fatal("launcher", err, string(output))
	}
	connection, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(5 * time.Second))
	var instance Instance
	pid, err := localipc.PeerPID(connection)
	if err != nil || json.NewDecoder(connection).Decode(&instance) != nil || instance.PID != pid || pid == launcher.Process.Pid {
		t.Fatal("startup receipt did not come from the independent process", instance, pid, err)
	}
	if _, err := connection.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	control := filepath.Join(root, "control.sock")
	client, err := net.DialTimeout("unix", control, time.Second)
	if err != nil {
		t.Fatal("launcher exited but service did not survive", err)
	}
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	var parent int
	if err := json.NewDecoder(client).Decode(&parent); err != nil || parent != 1 {
		t.Fatal("service still belongs to its launcher", parent, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := startManaged(ctx, label, root, binary, []string{"-test.run=^TestManagedProcessHelper$", "--", "service", label, root}); err == nil {
		t.Fatal("duplicate live service was launched")
	}
	_, _ = client.Write([]byte("exit\n"))
	_, _ = io.Copy(io.Discard, client)
	client.Close()
	// LaunchOnlyOnce removes the completed job. Checking existence uses only
	// launchctl's exit status, never its diagnostic output as a private API.
	deadline := time.Now().Add(5 * time.Second)
	for exec.Command("/bin/launchctl", "print", "gui/"+strconv.Itoa(os.Getuid())+"/"+label).Run() == nil {
		if time.Now().After(deadline) {
			t.Fatal("completed one-shot job remained loaded")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestManagedProcessHelper(t *testing.T) {
	index := -1
	for n, arg := range os.Args {
		if arg == "--" {
			index = n
			break
		}
	}
	if index < 0 {
		t.Skip("helper process")
	}
	args := os.Args[index+1:]
	if len(args) != 3 {
		t.Fatal("invalid helper arguments")
	}
	mode, label, root := args[0], args[1], args[2]
	if mode == "launcher" {
		binary, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := startManaged(ctx, label, root, binary, []string{"-test.run=^TestManagedProcessHelper$", "--", "service", label, root}); err != nil {
			t.Fatal(err)
		}
		return
	}
	listener, err := localipc.Listen(filepath.Join(root, "control.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := NotifyReady(ctx, filepath.Join(root, "ready.sock"), Instance{PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	connection, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(5 * time.Second))
	_ = json.NewEncoder(connection).Encode(os.Getppid())
	var signal [5]byte
	if _, err := io.ReadFull(connection, signal[:]); err != nil || string(signal[:]) != "exit\n" {
		t.Fatal("explicit test shutdown missing", err)
	}
}
