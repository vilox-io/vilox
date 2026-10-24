package localipc

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateSocketAuthenticatesKernelPeerAndNeverReplacesListener(t *testing.T) {
	base, err := os.MkdirTemp("/tmp", "vilox-ipc-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)
	path := filepath.Join(base, "control.sock")
	listener, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	peer, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if !SameUser(peer) {
		t.Fatal("kernel peer rejected current user")
	}
	if pid, err := PeerPID(peer); err != nil || pid != os.Getpid() {
		t.Fatal("kernel peer PID mismatch", pid, err)
	}
	if second, err := Listen(path); err == nil {
		second.Close()
		t.Fatal("replaced live socket")
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
}
func TestSocketDirectoryCannotBeAnAlias(t *testing.T) {
	base, err := os.MkdirTemp("/tmp", "vilox-ipc-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)
	alias := filepath.Join(base, "alias")
	if err = os.Symlink(base, alias); err != nil {
		t.Fatal(err)
	}
	if listener, err := Listen(filepath.Join(alias, "control.sock")); err == nil {
		listener.Close()
		t.Fatal("followed socket directory symlink")
	}
}
