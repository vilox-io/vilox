package devicestream

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"os/exec"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

type LogTools struct {
	Android string
	Harmony string
	IOS     string
}

type logTicket struct {
	Actor, Workspace, Device string
	Expires                  time.Time
}

type logSession struct {
	cancel context.CancelFunc
}

type Logs struct {
	resolve func(context.Context, string) (contracts.Device, error)
	tools   LogTools
	mu      sync.Mutex
	tickets map[string]logTicket
	live    map[string]logSession
	server  *http.Server
	address string
	origins map[string]bool
}

func NewLogs(resolve func(context.Context, string) (contracts.Device, error), tools LogTools, origins []string) (*Logs, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	l := &Logs{resolve: resolve, tools: tools, tickets: map[string]logTicket{}, live: map[string]logSession{},
		address: listener.Addr().String(), origins: map[string]bool{}}
	for _, origin := range origins {
		l.origins[origin] = true
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /logs", l.stream)
	l.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 8192}
	go l.server.Serve(listener)
	return l, nil
}

func (l *Logs) Open(ctx context.Context, actor, workspace, deviceID string) (map[string]any, error) {
	d, err := l.resolve(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	if _, err = l.command(context.Background(), d); err != nil {
		return nil, err
	}
	raw := make([]byte, 32)
	if _, err = rand.Read(raw); err != nil {
		return nil, err
	}
	secret := hex.EncodeToString(raw)
	hash := sha256.Sum256(raw)
	key := hex.EncodeToString(hash[:])
	expires := time.Now().Add(30 * time.Second)
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, ticket := range l.tickets {
		if time.Now().After(ticket.Expires) {
			delete(l.tickets, k)
		}
	}
	if len(l.tickets) >= 64 {
		return nil, errors.New("DEVICE_LOGS_TICKET_BUDGET")
	}
	l.tickets[key] = logTicket{Actor: actor, Workspace: workspace, Device: deviceID, Expires: expires}
	return map[string]any{"url": "ws://" + l.address + "/logs?ticket=" + secret, "expiresAt": expires.UTC().Format(time.RFC3339Nano)}, nil
}

func (l *Logs) stream(w http.ResponseWriter, r *http.Request) {
	if !l.origins[r.Header.Get("Origin")] {
		http.Error(w, "origin denied", 403)
		return
	}
	raw, err := hex.DecodeString(r.URL.Query().Get("ticket"))
	if err != nil || len(raw) != 32 {
		http.Error(w, "ticket denied", 403)
		return
	}
	hash := sha256.Sum256(raw)
	key := hex.EncodeToString(hash[:])
	l.mu.Lock()
	ticket, ok := l.tickets[key]
	if ok {
		delete(l.tickets, key)
	}
	l.mu.Unlock()
	if !ok || time.Now().After(ticket.Expires) {
		http.Error(w, "ticket expired or consumed", 403)
		return
	}
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return l.origins[r.Header.Get("Origin")] }, HandshakeTimeout: 5 * time.Second}
	socket, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer socket.Close()
	socket.SetReadLimit(1024)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	id := store.ID("logs")
	l.mu.Lock()
	l.live[id] = logSession{cancel: cancel}
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(l.live, id)
		l.mu.Unlock()
	}()
	go func() {
		for {
			if _, _, err := socket.ReadMessage(); err != nil {
				cancel()
				return
			}
		}
	}()
	socket.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if err = socket.WriteJSON(map[string]any{"sessionId": id}); err != nil {
		return
	}
	d, err := l.resolve(ctx, ticket.Device)
	if err != nil {
		return
	}
	cmd, err := l.command(ctx, d)
	if err != nil {
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	if err = cmd.Start(); err != nil {
		return
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		line, ok := ParseLogLine(d.Platform, scanner.Text())
		if !ok {
			continue
		}
		socket.SetWriteDeadline(time.Now().Add(2 * time.Second))
		if err = socket.WriteJSON(line); err != nil {
			return
		}
	}
}

func (l *Logs) command(ctx context.Context, d contracts.Device) (*exec.Cmd, error) {
	target := d.DebugTarget
	if target == "" {
		return nil, errors.New("DEVICE_LOGS_UNSUPPORTED")
	}
	switch d.Platform {
	case "android":
		if l.tools.Android == "" {
			return nil, errors.New("DEVICE_LOGS_UNSUPPORTED")
		}
		return exec.CommandContext(ctx, l.tools.Android, "-s", target, "logcat", "-v", "threadtime"), nil
	case "harmony":
		if l.tools.Harmony == "" {
			return nil, errors.New("DEVICE_LOGS_UNSUPPORTED")
		}
		return exec.CommandContext(ctx, l.tools.Harmony, "-t", target, "shell", "hilog"), nil
	case "ios":
		if d.Kind != "simulator" || l.tools.IOS == "" {
			return nil, errors.New("DEVICE_LOGS_UNSUPPORTED")
		}
		return exec.CommandContext(ctx, l.tools.IOS, "simctl", "spawn", target, "log", "stream", "--style", "compact"), nil
	default:
		return nil, errors.New("DEVICE_LOGS_UNSUPPORTED")
	}
}

func (l *Logs) Close() {
	l.mu.Lock()
	for _, session := range l.live {
		session.cancel()
	}
	l.mu.Unlock()
	l.server.Close()
}
