//go:build darwin || linux

package handoff

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Offer introduces the successor to the serving Engine.
type Offer struct {
	dir     string
	pointer string
	ln      *net.UnixListener
}

// sockRoom is the longest path a unix socket here may have: sun_path has 104
// bytes on a Mac, with room kept for the socket's own name.
const sockRoom = 100

// sockDir makes the folder, only this user's, the handover socket goes in:
// in the temporary folder, or in /tmp where that one's path leaves a socket
// no room.
func sockDir() (string, error) {
	var tmp string
	var err error
	for _, root := range []string{"", "/tmp"} {
		if tmp, err = os.MkdirTemp(root, "vilox-ho-"); err != nil {
			continue
		}
		if len(filepath.Join(tmp, "s")) <= sockRoom {
			break
		}
		os.RemoveAll(tmp)
		tmp, err = "", fmt.Errorf("no folder with room for a socket's path (%s)", os.TempDir())
	}
	if err != nil {
		return "", err
	}
	if err := os.Chmod(tmp, 0700); err != nil {
		os.RemoveAll(tmp)
		return "", err
	}
	return tmp, nil
}

// Open offers the Engine's sockets to the next vilox-engine to run exe on
// the registry folder dir.
func Open(dir, exe string) (*Offer, error) {
	tmp, err := sockDir()
	if err != nil {
		return nil, err
	}
	sock := filepath.Join(tmp, "s")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		os.RemoveAll(tmp)
		return nil, err
	}
	o := &Offer{dir: tmp, pointer: filepath.Join(dir, pointerName), ln: ln}
	raw, _ := json.Marshal(pointer{PID: os.Getpid(), Sock: sock, Exe: exe, At: time.Now()})
	part := o.pointer + ".tmp"
	if err := os.WriteFile(part, raw, 0600); err != nil {
		o.Close()
		return nil, err
	}
	if err := os.Rename(part, o.pointer); err != nil {
		os.Remove(part)
		o.Close()
		return nil, err
	}
	return o, nil
}

// Close takes the Offer back: its pointer and sockets are removed.
func (o *Offer) Close() {
	if o == nil {
		return
	}
	// the pointer only while it is still this one's
	if raw, err := os.ReadFile(o.pointer); err == nil {
		var p pointer
		if json.Unmarshal(raw, &p) == nil && p.PID == os.Getpid() {
			os.Remove(o.pointer)
		}
	}
	o.ln.Close()
	os.RemoveAll(o.dir)
}

// Withdraw removes the pointer, so no later process takes the Offer, and
// stops taking connections.
func (o *Offer) Withdraw() {
	if raw, err := os.ReadFile(o.pointer); err == nil {
		var p pointer
		if json.Unmarshal(raw, &p) == nil && p.PID == os.Getpid() {
			os.Remove(o.pointer)
		}
	}
	o.ln.Close()
}

// Conn is the new process, connected to an Offer.
type Conn struct {
	c     *net.UnixConn
	r     *bufio.Reader
	Hello Hello
}

// Accept waits for the new process to connect and say hello, until ctx ends.
func (o *Offer) Accept(ctx context.Context) (*Conn, error) {
	stop := context.AfterFunc(ctx, func() { o.ln.SetDeadline(time.Now()) })
	defer func() {
		stop()
		// The deadline is a one-shot disarm of this accept wait, never a
		// property of the offer: a listener whose deadline fired once would
		// refuse every later accept, and the offer socket serves exactly one
		// handover attempt — clearing it keeps a retried Accept honest.
		o.ln.SetDeadline(time.Time{})
	}()
	for {
		c, err := o.ln.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, err
		}
		if !ownUser(c) {
			c.Close()
			continue
		}
		c.SetReadDeadline(time.Now().Add(10 * time.Second))
		r := bufio.NewReader(c)
		line, err := r.ReadBytes('\n')
		var h Hello
		if err != nil || json.Unmarshal(line, &h) != nil || h.PID <= 0 {
			c.Close()
			continue
		}
		c.SetReadDeadline(time.Time{})
		return &Conn{c: c, r: r, Hello: h}, nil
	}
}

// Give sends the two RPC listeners and, when enabled, the Studio listener in
// one SCM_RIGHTS message. SyscallConn preserves their shared nonblocking mode.
func (c *Conn) Give(restricted, operator, studio *os.File, meta Meta) error {
	raw, _ := json.Marshal(meta)
	raw = append(raw, '\n')
	files := []*os.File{restricted, operator}
	if studio != nil {
		files = append(files, studio)
	}
	fds := make([]int, 0, len(files))
	for _, f := range files {
		rc, err := f.SyscallConn()
		if err != nil {
			return err
		}
		var fd int
		if err := rc.Control(func(p uintptr) { fd = int(p) }); err != nil {
			return err
		}
		fds = append(fds, fd)
	}
	n, oobn, err := c.c.WriteMsgUnix(raw, unix.UnixRights(fds...), nil)
	if err != nil {
		return err
	}
	if n != len(raw) || oobn == 0 {
		return fmt.Errorf("handing the sockets over: short write")
	}
	return nil
}

// AwaitAck waits, timeout at most, for the new process to say it serves on
// the sockets given. An error is the new one gone or not ready in time: the
// sockets are then still this one's to serve, which is the whole point of the
// ack — a failed handover loses nothing.
func (c *Conn) AwaitAck(timeout time.Duration) error {
	c.c.SetReadDeadline(time.Now().Add(timeout))
	line, err := c.r.ReadString('\n')
	if err != nil {
		return fmt.Errorf("the new engine didn't say it serves: %w", err)
	}
	if line != ackLine {
		return fmt.Errorf("the new engine said %q", strings.TrimSpace(line))
	}
	return nil
}

// Close ends the connection; the new process reads it as the one before gone.
func (c *Conn) Close() { c.c.Close() }

// Taken is the sockets handed over, with their Meta.
type Taken struct {
	// Restricted serves the Engine's client socket.
	Restricted *net.UnixListener
	// Operator serves the operator socket.
	Operator *net.UnixListener
	Studio   *net.TCPListener
	Meta     Meta
	c        *net.UnixConn
}

// Take takes the sockets the process before this one offers on dir: nil,
// nil when none does. It waits timeout at most. Cross-version updates mean
// the executable path cannot prove identity; the offering parent verifies
// PID and payload version before giving up its listeners.
func Take(dir string, hello Hello, withStudio bool, timeout time.Duration) (*Taken, error) {
	p, ok := readPointer(dir)
	if !ok {
		return nil, nil
	}
	deadline := time.Now().Add(timeout)
	c, err := net.DialTimeout("unix", p.Sock, timeout)
	if err != nil {
		return nil, err
	}
	uc := c.(*net.UnixConn)
	fail := func(err error) (*Taken, error) {
		uc.Close()
		return nil, err
	}
	uc.SetDeadline(deadline)
	raw, _ := json.Marshal(hello)
	if _, err := uc.Write(append(raw, '\n')); err != nil {
		return fail(err)
	}
	// Receive the rights with the first byte. SOCK_STREAM can split the JSON
	// across reads even when sendmsg wrote all of it.
	var first [1]byte
	oob := make([]byte, unix.CmsgSpace(4*3))
	n, oobn, flags, _, err := uc.ReadMsgUnix(first[:], oob)
	if err != nil {
		return fail(err)
	}
	msgs, err := unix.ParseSocketControlMessage(oob[:oobn])
	if err != nil {
		return fail(err)
	}
	var fds []int
	defer func() {
		for _, fd := range fds {
			unix.Close(fd)
		}
	}()
	for _, msg := range msgs {
		rights, err := unix.ParseUnixRights(&msg)
		if err != nil {
			return fail(err)
		}
		for _, fd := range rights {
			unix.CloseOnExec(fd)
		}
		fds = append(fds, rights...)
	}
	count := 2
	if withStudio {
		count++
	}
	if flags&unix.MSG_CTRUNC != 0 || len(fds) != count {
		return fail(fmt.Errorf("handover expected %d listener descriptors, received %d (flags %#x)", count, len(fds), flags))
	}
	var meta Meta
	if err := json.NewDecoder(io.LimitReader(io.MultiReader(bytes.NewReader(first[:n]), uc), 4096)).Decode(&meta); err != nil {
		return fail(err)
	}
	taken := &Taken{Meta: meta, c: uc}
	for i := 0; len(fds) > 0; i++ {
		f := os.NewFile(uintptr(fds[0]), "handover-listener")
		fds = fds[1:]
		ln, err := net.FileListener(f)
		f.Close()
		if err != nil {
			taken.Close()
			return nil, err
		}
		var ok bool
		switch i {
		case 0:
			taken.Restricted, ok = ln.(*net.UnixListener)
		case 1:
			taken.Operator, ok = ln.(*net.UnixListener)
		case 2:
			taken.Studio, ok = ln.(*net.TCPListener)
		}
		if !ok {
			ln.Close()
			taken.Close()
			return nil, fmt.Errorf("unexpected handover listener %d: %T", i, ln)
		}
	}
	uc.SetDeadline(time.Time{})
	return taken, nil
}

// Ack tells the process before that this one serves on the sockets.
func (t *Taken) Ack() error {
	t.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := t.c.Write([]byte(ackLine))
	t.c.Close()
	return err
}

// Close releases the received descriptors and the offer connection.
func (t *Taken) Close() {
	if t == nil {
		return
	}
	t.c.Close()
	if t.Restricted != nil {
		t.Restricted.Close()
	}
	if t.Operator != nil {
		t.Operator.Close()
	}
	if t.Studio != nil {
		t.Studio.Close()
	}
}

// ownUser is whether the process at the other end of c runs as this user.
// The folder the socket is in already keeps others out; this is a second look.
func ownUser(c *net.UnixConn) bool {
	raw, err := c.SyscallConn()
	if err != nil {
		return false
	}
	uid := -1
	raw.Control(func(fd uintptr) { uid = peerUID(int(fd)) })
	return uid == os.Getuid()
}
