// Package devicestream provides live device log streaming.
package devicestream

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
)

type LogTools struct {
	Android string
	Harmony string
	IOS     string
}

type Logs struct {
	resolve func(context.Context, string) (contracts.Device, error)
	tools   LogTools
	server  *http.Server
	address string
}

var deviceLogStamp = regexp.MustCompile(`^(\d{2})-(\d{2}) (\d{2}):(\d{2}):(\d{2})(?:\.(\d{3}))?`)

// deviceLogTime reads the year-less wall clock in hilog and logcat.
// The year nearest the device start time is used,
// which keeps a December buffer from leaking in after New Year.
func deviceLogTime(line string, started time.Time) (time.Time, bool) {
	fields := deviceLogStamp.FindStringSubmatch(line)
	if fields == nil {
		return time.Time{}, false
	}
	n := func(i int) int { v, _ := strconv.Atoi(fields[i]); return v }
	ms := 0
	if fields[6] != "" {
		ms = n(6)
	}
	value := time.Date(started.Year(), time.Month(n(1)), n(2), n(3), n(4), n(5), ms*int(time.Millisecond), time.UTC)
	if previous := value.AddDate(-1, 0, 0); value.Sub(started) > 180*24*time.Hour && started.Sub(previous) < 180*24*time.Hour {
		value = previous
	}
	return value, true
}

// Use the device's local wall clock for log attribution. Wireless devices and
// emulators may disagree with the host by tens of seconds and whole time zones.
func (l *Logs) logClockOffset(ctx context.Context, platform, target string) (time.Duration, error) {
	const format = "+%Y-%m-%dT%H:%M:%S.%3N"
	var cmd *exec.Cmd
	switch platform {
	case "android":
		cmd = exec.CommandContext(ctx, l.tools.Android, "-s", target, "shell", "date", format)
	case "harmony":
		cmd = exec.CommandContext(ctx, l.tools.Harmony, "-t", target, "shell", "date", format)
	default:
		return 0, nil
	}
	before := time.Now()
	out, err := cmd.Output()
	midpoint := before.Add(time.Since(before) / 2)
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(out), "\n") {
		if stamp, err := time.Parse("2006-01-02T15:04:05.000", strings.TrimSpace(line)); err == nil {
			return stamp.Sub(midpoint), nil
		}
	}
	return 0, errors.New("DEVICE_LOG_CLOCK_UNREADABLE")
}

func NewLogs(resolve func(context.Context, string) (contracts.Device, error), tools LogTools) (*Logs, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	l := &Logs{resolve: resolve, tools: tools, address: listener.Addr().String()}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /logs", l.stream)
	l.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 8192}
	go l.server.Serve(listener)
	return l, nil
}

func (l *Logs) Open(ctx context.Context, deviceID, since string, sameOrigin bool) (map[string]any, error) {
	d, err := l.resolve(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	if _, err = l.command(context.Background(), d, since); err != nil {
		return nil, err
	}
	values := url.Values{"deviceId": []string{deviceID}}
	if since != "" {
		values.Set("since", since)
	}
	base := "/v1/logs"
	if !sameOrigin {
		base = "http://" + l.address + "/logs"
	}
	return map[string]any{"url": base + "?" + values.Encode()}, nil
}

func (l *Logs) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l.stream(w, r)
}

func (l *Logs) stream(w http.ResponseWriter, r *http.Request) {
	deviceID := r.URL.Query().Get("deviceId")
	if deviceID == "" {
		http.Error(w, "deviceId required", http.StatusBadRequest)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	d, err := l.resolve(ctx, deviceID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	cmd, err := l.command(ctx, d, r.URL.Query().Get("since"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err = cmd.Start(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		line, ok := ParseLogLine(d.Platform, scanner.Text())
		if !ok {
			continue
		}
		data, marshalErr := json.Marshal(line)
		if marshalErr != nil {
			continue
		}
		if _, err = fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return
		}
		flusher.Flush()
	}
}

func (l *Logs) command(ctx context.Context, d contracts.Device, since string) (*exec.Cmd, error) {
	target := d.DebugTarget
	if target == "" {
		return nil, errors.New("DEVICE_LOGS_UNSUPPORTED")
	}
	switch d.Platform {
	case "android":
		if l.tools.Android == "" {
			return nil, errors.New("DEVICE_LOGS_UNSUPPORTED")
		}
		args := []string{"-s", target, "logcat", "-v", "threadtime"}
		// Without -T logcat replays the whole ring buffer since boot first.
		if since == "" {
			since = "1"
		}
		args = append(args, "-T", since)
		return exec.CommandContext(ctx, l.tools.Android, args...), nil
	case "harmony":
		if l.tools.Harmony == "" {
			return nil, errors.New("DEVICE_LOGS_UNSUPPORTED")
		}
		return exec.CommandContext(ctx, l.tools.Harmony, "-t", target, "shell", "hilog"), nil
	case "ios":
		if d.Kind != "simulator" || l.tools.IOS == "" {
			return nil, errors.New("DEVICE_LOGS_UNSUPPORTED")
		}
		args := []string{"simctl", "spawn", target, "log", "stream", "--style", "compact"}
		if since != "" {
			args = append(args, "--start", since)
		}
		return exec.CommandContext(ctx, l.tools.IOS, args...), nil
	default:
		return nil, errors.New("DEVICE_LOGS_UNSUPPORTED")
	}
}

func (l *Logs) Close() {
	l.server.Close()
}
