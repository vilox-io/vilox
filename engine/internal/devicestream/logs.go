// Package devicestream provides live device log streaming.
package devicestream

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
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

var harmonyLogStamp = regexp.MustCompile(`^(\d{2})-(\d{2}) (\d{2}):(\d{2}):(\d{2})(?:\.(\d{3}))?`)

// harmonyLogTime reads hilog's year-less device-local stamp. Both the stream
// start and every line are read from the device clock, so host time zone and
// clock skew never enter the comparison. The year nearest the start is used,
// which keeps a December buffer from leaking in after New Year.
func harmonyLogTime(line string, started time.Time) (time.Time, bool) {
	fields := harmonyLogStamp.FindStringSubmatch(line)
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

// harmonyDeviceNow reads the device clock, because hilog has no "since"
// option and replays its whole buffer; line stamps are device-local too.
func (l *Logs) harmonyDeviceNow(ctx context.Context, target string) (time.Time, error) {
	out, err := exec.CommandContext(ctx, l.tools.Harmony, "-t", target, "shell", "date", "+%Y-%m-%d %H:%M:%S").Output()
	if err != nil {
		return time.Time{}, err
	}
	now, ok := harmonyClockValue(out)
	if !ok {
		return time.Time{}, errors.New("HARMONY_DEVICE_CLOCK_UNREADABLE")
	}
	return now, nil
}

// The hdc client writes its own warning lines to stdout, so the device
// command's answer is the one line carrying the exact date format.
func harmonyClockValue(out []byte) (time.Time, bool) {
	value := ""
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if _, err := time.Parse("2006-01-02 15:04:05", line); err != nil {
			continue
		}
		if value != "" {
			return time.Time{}, false
		}
		value = line
	}
	if value == "" {
		return time.Time{}, false
	}
	now, err := time.ParseInLocation("2006-01-02 15:04:05", value, time.UTC)
	return now, err == nil
}

// copyHarmonyLogs drops the replayed buffer: stamped lines before the device
// start time, and unstamped continuation lines that belong to them.
func copyHarmonyLogs(dst io.Writer, src io.Reader, started time.Time) error {
	scanner := bufio.NewScanner(src)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	live := false
	for scanner.Scan() {
		line := scanner.Text()
		if at, ok := harmonyLogTime(line, started); ok {
			live = !at.Before(started)
		}
		if !live {
			continue
		}
		if _, err := fmt.Fprintln(dst, line); err != nil {
			return err
		}
	}
	return scanner.Err()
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

// Record writes one device's log stream to path until stop is called.
func (l *Logs) Record(ctx context.Context, deviceID, path string) (func(), error) {
	d, err := l.resolve(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	streamCtx, cancel := context.WithCancel(ctx)
	cmd, err := l.command(streamCtx, d, "")
	if err != nil {
		cancel()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	file, err := os.Create(path)
	if err != nil {
		cancel()
		return nil, err
	}
	var started time.Time
	if d.Platform == "harmony" {
		if started, err = l.harmonyDeviceNow(streamCtx, d.DebugTarget); err != nil {
			cancel()
			file.Close()
			return nil, err
		}
	}
	if err = cmd.Start(); err != nil {
		cancel()
		file.Close()
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if d.Platform == "harmony" {
			_ = copyHarmonyLogs(file, stdout, started)
		} else {
			_, _ = io.Copy(file, stdout)
		}
		_ = cmd.Wait()
		_ = file.Close()
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			_ = stdout.Close()
		})
		<-done
	}, nil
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
