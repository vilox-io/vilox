package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type previewConn struct {
	net.Conn
	closeExtra func()
	once       sync.Once
}

func (c *previewConn) Close() error { e := c.Conn.Close(); c.once.Do(c.closeExtra); return e }
func (p *Provider) Video(ctx context.Context, d contracts.Device, artifact string) (*providers.VideoReader, error) {
	if _, e := os.Stat(artifact); e != nil {
		return nil, e
	}
	serial := providers.DebugTarget(d)
	scid := sha([]byte(d.DeviceID + time.Now().String()))[:8]
	scid = "1" + scid[1:]
	socket := "localabstract:scrcpy_" + scid
	remote := "/data/local/tmp/dev.vilox.mobile.scrcpy-" + scid
	if _, e := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-s", serial, "push", artifact, remote}}); e != nil {
		return nil, e
	}
	portBytes, e := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-s", serial, "forward", "tcp:0", socket}})
	if e != nil {
		return nil, e
	}
	port, e := strconv.Atoi(strings.TrimSpace(string(portBytes)))
	if e != nil || port < 1024 || port == 8899 {
		return nil, errors.New("invalid owned preview forward receipt")
	}
	processKey := "preview/" + d.DeviceID + "/" + scid
	args := []string{"-s", serial, "shell", "CLASSPATH=" + remote, "app_process", "/", "com.genymobile.scrcpy.Server", "5.0.1", "scid=" + scid, "tunnel_forward=true", "video=true", "video_codec=h264", "audio=false", "control=false", "power_on=false", "show_touches=false", "stay_awake=false", "clipboard_autosync=false", "cleanup=false", "max_size=1280", "max_fps=30", "send_device_meta=true", "send_stream_meta=true", "send_frame_meta=true", "send_dummy_byte=true"}
	if e = p.Registry.Processes.Start(processKey, p.Tool, args); e != nil {
		return nil, e
	}
	cleanup := func() {
		stop, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = p.Registry.Processes.StopAndWait(stop, processKey)
		list, err := providers.Run(stop, providers.Command{Tool: p.Tool, Args: []string{"forward", "--list"}})
		if err == nil {
			for _, line := range strings.Split(string(list), "\n") {
				fields := strings.Fields(line)
				if len(fields) == 3 && fields[0] == serial && fields[1] == "tcp:"+strconv.Itoa(port) && fields[2] == socket {
					_, _ = providers.Run(stop, providers.Command{Tool: p.Tool, Args: []string{"-s", serial, "forward", "--remove", "tcp:" + strconv.Itoa(port)}})
				}
			}
		}
	}
	var conn net.Conn
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, e = (&net.Dialer{Timeout: 300 * time.Millisecond}).DialContext(ctx, "tcp", "127.0.0.1:"+strconv.Itoa(port))
		if e == nil {
			break
		}
		select {
		case <-ctx.Done():
			cleanup()
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	if conn == nil {
		cleanup()
		return nil, errors.New("preview connection unavailable")
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	reader, e := providers.NewVideoReader(&previewConn{Conn: conn, closeExtra: cleanup})
	if e != nil {
		conn.Close()
		cleanup()
		return nil, e
	}
	_ = conn.SetReadDeadline(time.Time{})
	go func() { <-ctx.Done(); reader.Close() }()
	return reader, nil
}
