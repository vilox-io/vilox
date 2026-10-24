package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type previewConn struct {
	net.Conn
	closeExtra func() error
	closed     chan struct{}
	once       sync.Once
	closeErr   error
}

func (c *previewConn) Close() error {
	c.once.Do(func() {
		c.closeErr = errors.Join(c.Conn.Close(), c.closeExtra())
		close(c.closed)
	})
	return c.closeErr
}

func (p *Provider) Video(ctx context.Context, d contracts.Device, artifact string) (result *providers.VideoReader, resultErr error) {
	info, err := os.Stat(artifact)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("preview server artifact is not a regular file")
	}
	transport, err := p.pinLifecycleTransport(ctx, d)
	if err != nil {
		return nil, err
	}
	scid := fmt.Sprintf("%08x", rand.Uint32()&0x7fffffff)
	socket := "localabstract:scrcpy_" + scid
	remote := "/data/local/tmp/dev.vilox.mobile.scrcpy-" + scid
	processKey := "preview/" + d.DeviceID + "/" + scid
	port := 0
	cleanup := func() error {
		stop, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		closeErr := p.Registry.Processes.StopAndWait(stop, processKey)
		if err := transport.verify(stop); err != nil {
			return errors.Join(closeErr, err)
		}
		closeForward := func() error {
			if port == 0 {
				// Without a valid allocation receipt, never guess which port to remove.
				return nil
			}
			local := "tcp:" + strconv.Itoa(port)
			raw, err := transport.run(stop, []string{"forward", "--list"}, 3*time.Second)
			if err != nil {
				return err
			}
			present, err := androidForwardPresent(raw, d.DebugTarget, local, socket)
			if err != nil || !present {
				return err
			}
			if _, err = transport.run(stop, []string{"forward", "--remove", local}, 3*time.Second); err != nil {
				return err
			}
			raw, err = transport.run(stop, []string{"forward", "--list"}, 3*time.Second)
			if err != nil {
				return err
			}
			present, err = androidForwardPresent(raw, d.DebugTarget, local, socket)
			if err != nil || present {
				return errors.New("preview forward closure unconfirmed")
			}
			return nil
		}
		if err := closeForward(); err != nil {
			closeErr = errors.Join(closeErr, fmt.Errorf("preview forward cleanup: %w", err))
		}
		_, err := transport.shell(stop, []string{"rm", "-f", remote})
		return errors.Join(closeErr, err)
	}
	closeOnFailure := cleanup
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, closeOnFailure())
		}
	}()
	if _, err = transport.run(ctx, []string{"push", artifact, remote}, 30*time.Second); err != nil {
		return nil, err
	}
	if err = transport.verify(ctx); err != nil {
		return nil, err
	}
	portBytes, err := transport.run(ctx, []string{"forward", "tcp:0", socket}, 30*time.Second)
	if err != nil {
		return nil, err
	}
	allocated, err := strconv.Atoi(strings.TrimSpace(string(portBytes)))
	if err != nil || allocated < 1024 || allocated > 65535 || allocated == 8899 {
		return nil, errors.New("invalid owned preview forward receipt")
	}
	port = allocated
	args := []string{"-t", transport.id, "shell", "CLASSPATH=" + remote, "app_process", "/", "com.genymobile.scrcpy.Server", "5.0.1", "scid=" + scid, "tunnel_forward=true", "video=true", "video_codec=h264", "audio=false", "control=false", "power_on=false", "show_touches=false", "stay_awake=false", "clipboard_autosync=false", "cleanup=false", "max_size=1280", "max_fps=30", "send_device_meta=true", "send_stream_meta=true", "send_frame_meta=true", "send_dummy_byte=true"}
	if err = transport.verify(ctx); err != nil {
		return nil, err
	}
	if err = p.Registry.Processes.Start(processKey, p.Tool, args); err != nil {
		return nil, err
	}
	var conn net.Conn
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, err = (&net.Dialer{Timeout: 300 * time.Millisecond}).DialContext(ctx, "tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	if conn == nil {
		return nil, errors.New("preview connection unavailable")
	}
	owned := &previewConn{Conn: conn, closeExtra: cleanup, closed: make(chan struct{})}
	closeOnFailure = owned.Close
	// Closing the preview also ends this watcher when its caller owns a longer
	// lived context. Cancellation must interrupt the initial stream handshake too.
	go func() {
		select {
		case <-ctx.Done():
			_ = owned.Close()
		case <-owned.closed:
		}
	}()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	reader, err := providers.NewVideoReader(owned)
	if err != nil {
		return nil, err
	}
	_ = conn.SetReadDeadline(time.Time{})
	return reader, nil
}
