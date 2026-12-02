package main

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxRecorded = 200

// Request is one recorded request, exposed by GET /qa/state.
type Request struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Query  string `json:"query,omitempty"`
	Proto  string `json:"proto"`
	Client string `json:"client,omitempty"`
	Run    string `json:"run,omitempty"`
	Status int    `json:"status"`
}

// Fault is a fault-injection rule matched by exact path.
type Fault struct {
	Path    string `json:"path"`
	DelayMs int    `json:"delayMs,omitempty"`
	Status  int    `json:"status,omitempty"`
	Drop    bool   `json:"drop,omitempty"`
	Times   int    `json:"times,omitempty"` // 0 = unlimited
	used    int
}

type Product struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	PriceCents int    `json:"priceCents"`
}

type OrderItem struct {
	ProductID string `json:"productId"`
	Qty       int    `json:"qty"`
}

type Order struct {
	ID         string      `json:"id"`
	TotalCents int         `json:"totalCents"`
	Items      []OrderItem `json:"items"`
	Run        string      `json:"-"`
}

// Lab holds all backend state. Everything is deterministic: the only inputs
// are requests, and POST /qa/reset returns to the initial state.
type Lab struct {
	mux           *http.ServeMux
	instance      string
	tlsFixture    *FixtureTLS
	lanInterface  string
	followPrimary bool
	products      []Product

	mu         sync.Mutex
	requests   []*Request
	faults     []*Fault
	flaky      map[string]int
	orders     []Order
	nextOrder  map[string]int
	logins     int
	wsMessages int
	sseStreams int
	grpcCalls  int
	accounts   map[string]map[string]*Account
	sessions   map[string]accountSession
}

func NewLab() *Lab {
	l := &Lab{mux: http.NewServeMux(), instance: rand.Text()}
	for i := 1; i <= 20; i++ {
		l.products = append(l.products, Product{ID: fmt.Sprintf("p%02d", i), Name: fmt.Sprintf("Product %d", i), PriceCents: 990 + 100*(i-1)})
	}
	l.reset()
	m := l.mux
	m.HandleFunc("GET /qa/preparation", func(w http.ResponseWriter, request *http.Request) {
		value := map[string]any{"instance": l.instance, "network": l.fixtureNetwork(request.Context()),
			"untrustedTlsOrigins": []string{}}
		if l.tlsFixture != nil {
			value["tlsFixture"] = l.tlsFixture
			value["untrustedTlsOrigins"] = append([]string{}, l.tlsFixture.UntrustedTLSOrigins...)
		}
		writeJSON(w, 200, value)
	})
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, map[string]bool{"ok": true}) })
	m.HandleFunc("POST /api/login", l.login)
	l.registerAccounts(m)
	m.HandleFunc("GET /api/items", l.items)
	m.HandleFunc("GET /api/products", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"products": l.products})
	})
	m.HandleFunc("GET /api/products/{id}", l.product)
	m.HandleFunc("POST /api/orders", l.createOrder)
	m.HandleFunc("GET /api/orders", l.listOrders)
	m.HandleFunc("GET /api/proto", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]string{"proto": r.Proto}) })
	m.HandleFunc("GET /api/slow", l.slow)
	m.HandleFunc("GET /api/flaky", l.flakyHandler)
	m.HandleFunc("GET /api/drop", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	m.HandleFunc("GET /api/body/ascii", asciiBodyFixture)
	m.HandleFunc("GET /api/body/binary", binaryBodyFixture)
	m.HandleFunc("GET /api/sse", l.sse)
	m.HandleFunc("GET /api/ws", l.websocket)
	m.HandleFunc("POST /vilox.lab.v1.Lab/Echo", l.grpcEcho)
	m.HandleFunc("GET /web/frame", frame)
	m.HandleFunc("GET /qa/state", l.state)
	m.HandleFunc("GET /qa/orders", func(w http.ResponseWriter, r *http.Request) {
		run := r.URL.Query().Get("run")
		if run == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "run required"})
			return
		}
		l.writeOrders(w, run)
	})
	m.HandleFunc("POST /qa/reset", func(w http.ResponseWriter, _ *http.Request) {
		l.reset()
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	m.HandleFunc("POST /qa/faults", l.addFault)
	m.HandleFunc("DELETE /qa/faults", func(w http.ResponseWriter, _ *http.Request) {
		l.mu.Lock()
		l.faults = nil
		l.mu.Unlock()
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	return l
}

func (l *Lab) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.requests, l.faults, l.orders = nil, nil, nil
	l.flaky = map[string]int{}
	l.nextOrder = map[string]int{}
	l.logins, l.wsMessages, l.sseStreams, l.grpcCalls = 0, 0, 0, 0
	l.accounts = map[string]map[string]*Account{}
	l.sessions = map[string]accountSession{}
}

// ServeHTTP records every non-/qa request, applies fault injection to /api
// paths, then dispatches.
func (l *Lab) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// App requests must reach the same instance the host preparation inspected.
	if r.Header.Get("X-Lab-Client") != "" && r.Header.Get("X-Lab-Server-Instance") != l.instance {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "LAB_PREPARATION_SERVER_MISMATCH"})
		return
	}
	if strings.HasPrefix(r.URL.Path, "/qa/") || r.URL.Path == "/healthz" {
		l.mux.ServeHTTP(w, r)
		return
	}
	rec := &Request{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Proto: r.Proto, Client: r.Header.Get("X-Lab-Client"), Run: r.Header.Get("X-Lab-Run")}
	l.mu.Lock()
	l.requests = append(l.requests, rec)
	if len(l.requests) > maxRecorded {
		l.requests = l.requests[len(l.requests)-maxRecorded:]
	}
	l.mu.Unlock()
	sw := &statusWriter{ResponseWriter: w}
	defer func() {
		l.mu.Lock()
		rec.Status = sw.code()
		l.mu.Unlock()
	}()
	if strings.HasPrefix(r.URL.Path, "/api/") && l.applyFaults(sw, r) {
		return
	}
	l.mux.ServeHTTP(sw, r)
}

// applyFaults returns true when the fault fully handled the request.
func (l *Lab) applyFaults(w http.ResponseWriter, r *http.Request) bool {
	q := r.URL.Query()
	delay, _ := strconv.Atoi(q.Get("labDelay"))
	status, _ := strconv.Atoi(q.Get("labStatus"))
	drop := q.Get("labDrop") == "1"
	l.mu.Lock()
	for _, f := range l.faults {
		if f.Path != r.URL.Path || (f.Times > 0 && f.used >= f.Times) {
			continue
		}
		f.used++
		delay = max(delay, f.DelayMs)
		if f.Status != 0 {
			status = f.Status
		}
		drop = drop || f.Drop
		break
	}
	l.mu.Unlock()
	if delay > 0 && !wait(r, time.Duration(min(delay, 30000))*time.Millisecond) {
		return true
	}
	if drop {
		panic(http.ErrAbortHandler)
	}
	if status != 0 {
		writeJSON(w, status, map[string]any{"error": "injected", "status": status})
		return true
	}
	return false
}

// wait blocks for d or until the client goes away; false means the client left.
func wait(r *http.Request, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-r.Context().Done():
		return false
	}
}

func (l *Lab) addFault(w http.ResponseWriter, r *http.Request) {
	var f Fault
	if err := json.NewDecoder(r.Body).Decode(&f); err != nil || !strings.HasPrefix(f.Path, "/") {
		writeJSON(w, 400, map[string]string{"error": "fault needs a path"})
		return
	}
	l.mu.Lock()
	l.faults = append(l.faults, &f)
	l.mu.Unlock()
	writeJSON(w, 201, f)
}

func (l *Lab) state(w http.ResponseWriter, r *http.Request) {
	run := r.URL.Query().Get("run")
	l.mu.Lock()
	defer l.mu.Unlock()
	counts := map[string]int{}
	requests := []Request{}
	for _, req := range l.requests {
		if run != "" && req.Run != run {
			continue
		}
		counts[req.Method+" "+req.Path]++
		requests = append(requests, *req)
	}
	faults := []Fault{}
	for _, f := range l.faults {
		faults = append(faults, *f)
	}
	orders := []Order{}
	for _, o := range l.orders {
		if run == "" || o.Run == run {
			orders = append(orders, o)
		}
	}
	writeJSON(w, 200, map[string]any{
		"counts": counts, "requests": requests, "logins": l.logins, "orders": orders,
		"wsMessages": l.wsMessages, "sseStreams": l.sseStreams, "grpcCalls": l.grpcCalls, "faults": faults,
	})
}

func (l *Lab) login(w http.ResponseWriter, r *http.Request) {
	var body struct{ Username, Password string }
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Username == "" {
		writeJSON(w, 400, map[string]string{"error": "username required"})
		return
	}
	run := r.Header.Get("X-Lab-Run")
	l.mu.Lock()
	defer l.mu.Unlock()
	// A new credential attempt replaces this client's prior authenticated session,
	// including when the new password is rejected.
	if prior, ok := l.sessions[bearer(r)]; ok && prior.Run == run {
		delete(l.sessions, bearer(r))
	}
	account := l.accounts[run][body.Username]
	if account == nil || account.Password != body.Password {
		writeJSON(w, 401, map[string]string{"error": "invalid credentials"})
		return
	}
	l.logins++
	account.Counts["login"]++
	token := rand.Text()
	l.sessions[token] = accountSession{Run: run, Username: body.Username}
	writeJSON(w, 200, map[string]string{"token": token, "username": body.Username,
		"displayName": account.DisplayName, "tier": account.Tier})
}

func (l *Lab) items(w http.ResponseWriter, r *http.Request) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	size, err := strconv.Atoi(r.URL.Query().Get("size"))
	if err != nil || size <= 0 || size > 1000 {
		size = 100
	}
	page = max(page, 0)
	items := []map[string]any{}
	for i := page * size; i < min((page+1)*size, 1000); i++ {
		items = append(items, map[string]any{"id": i, "title": "Item " + strconv.Itoa(i)})
	}
	writeJSON(w, 200, map[string]any{"items": items, "page": page, "size": size, "total": 1000})
}

func (l *Lab) productByID(id string) (Product, bool) {
	for _, p := range l.products {
		if p.ID == id {
			return p, true
		}
	}
	return Product{}, false
}

func (l *Lab) product(w http.ResponseWriter, r *http.Request) {
	p, ok := l.productByID(r.PathValue("id"))
	if !ok {
		writeJSON(w, 404, map[string]string{"error": "no such product"})
		return
	}
	writeJSON(w, 200, p)
}

func (l *Lab) createOrder(w http.ResponseWriter, r *http.Request) {
	var body struct{ Items []OrderItem }
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Items) == 0 {
		writeJSON(w, 400, map[string]string{"error": "order needs items"})
		return
	}
	total := 0
	for _, it := range body.Items {
		p, ok := l.productByID(it.ProductID)
		if !ok || it.Qty <= 0 {
			writeJSON(w, 400, map[string]string{"error": "bad item " + it.ProductID})
			return
		}
		total += p.PriceCents * it.Qty
	}
	l.mu.Lock()
	run := r.Header.Get("X-Lab-Run")
	// Each prepared run owns its order sequence as well as its order list.
	// Concurrent devices must not change one another's first-order identity.
	l.nextOrder[run]++
	o := Order{ID: fmt.Sprintf("O-%04d", l.nextOrder[run]), TotalCents: total, Items: body.Items, Run: run}
	l.orders = append(l.orders, o)
	l.mu.Unlock()
	writeJSON(w, 201, o)
}

func (l *Lab) listOrders(w http.ResponseWriter, r *http.Request) {
	l.writeOrders(w, r.Header.Get("X-Lab-Run"))
}

func (l *Lab) writeOrders(w http.ResponseWriter, run string) {
	l.mu.Lock()
	out := []Order{}
	for i := len(l.orders) - 1; i >= 0; i-- {
		if run == "" || l.orders[i].Run == run {
			out = append(out, l.orders[i])
		}
	}
	l.mu.Unlock()
	writeJSON(w, 200, map[string]any{"orders": out})
}

func (l *Lab) slow(w http.ResponseWriter, r *http.Request) {
	ms, err := strconv.Atoi(r.URL.Query().Get("ms"))
	if err != nil || ms < 0 {
		ms = 3000
	}
	if wait(r, time.Duration(min(ms, 30000))*time.Millisecond) {
		writeJSON(w, 200, map[string]any{"done": true, "ms": ms})
	}
}

func (l *Lab) flakyHandler(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("key")
	fails, err := strconv.Atoi(r.URL.Query().Get("fails"))
	if err != nil {
		fails = 1
	}
	l.mu.Lock()
	l.flaky[key]++
	n := l.flaky[key]
	l.mu.Unlock()
	if n <= fails {
		writeJSON(w, 503, map[string]any{"error": "flaky", "attempt": n})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "attempt": n})
}

func (l *Lab) sse(w http.ResponseWriter, r *http.Request) {
	count, err := strconv.Atoi(r.URL.Query().Get("count"))
	if err != nil || count <= 0 || count > 1000 {
		count = 3
	}
	interval, err := strconv.Atoi(r.URL.Query().Get("intervalMs"))
	if err != nil || interval < 0 {
		interval = 100
	}
	l.mu.Lock()
	l.sseStreams++
	l.mu.Unlock()
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(200)
	for i := 1; i <= count; i++ {
		if i > 1 && !wait(r, time.Duration(interval)*time.Millisecond) {
			return
		}
		fmt.Fprintf(w, "id: %d\nevent: tick\ndata: tick-%d\n\n", i, i)
		if rc.Flush() != nil {
			return
		}
	}
	fmt.Fprint(w, "event: done\ndata: done\n\n")
	_ = rc.Flush()
}

func frame(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<!doctype html><html><head><meta charset="utf-8"><title>Vilox Lab Frame</title></head><body>
<button id="lab-frame-button">Frame button</button>
<p id="lab-frame-result">Frame clicks: 0</p>
<script>let n=0;document.getElementById('lab-frame-button').onclick=()=>{n++;document.getElementById('lab-frame-result').textContent='Frame clicks: '+n;};</script>
</body></html>`)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// statusWriter captures the status code; Unwrap lets http.ResponseController
// reach Flush and Hijack on the real writer.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = 200
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func (s *statusWriter) code() int { return s.status }

// hijacked marks a request whose connection was taken over (WebSocket).
func (s *statusWriter) hijacked() { s.status = http.StatusSwitchingProtocols }
