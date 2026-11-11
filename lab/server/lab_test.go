package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func start(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := newServer("", NewLab())
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return "http://" + ln.Addr().String()
}

func do(t *testing.T, method, url, run string, body any) (int, map[string]any) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, url, r)
	req.Header.Set("X-Lab-Run", run)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

// Backend state proves the app's requests arrived, filtered per run.
func TestStateRecordsRequestsPerRun(t *testing.T) {
	base := start(t)
	if code, _ := do(t, "POST", base+"/qa/accounts", "", map[string]string{"run": "a", "username": "小明🙂", "password": "vilox123", "displayName": "小明", "tier": "basic"}); code != 201 {
		t.Fatalf("create account = %d", code)
	}
	if code, _ := do(t, "POST", base+"/api/login", "a", map[string]string{"username": "小明🙂", "password": "vilox123"}); code != 200 {
		t.Fatalf("login = %d", code)
	}
	if code, _ := do(t, "POST", base+"/api/login", "b", map[string]string{"username": "x", "password": "nope"}); code != 401 {
		t.Fatalf("bad login = %d", code)
	}
	_, items := do(t, "GET", base+"/api/items?page=9&size=100", "a", nil)
	list := items["items"].([]any)
	if len(list) != 100 || list[99].(map[string]any)["title"] != "Item 999" {
		t.Fatalf("items page 9 = %v", list[len(list)-1])
	}
	_, state := do(t, "GET", base+"/qa/state?run=a", "", nil)
	counts := state["counts"].(map[string]any)
	if counts["POST /api/login"] != 1.0 || counts["GET /api/items"] != 1.0 || state["logins"] != 1.0 {
		t.Fatalf("state = %v", state)
	}
}

// Fault injection: rule with a budget, query status, flaky retry, drop.
func TestFaultInjection(t *testing.T) {
	base := start(t)
	do(t, "POST", base+"/qa/faults", "", map[string]any{"path": "/api/products", "status": 500, "times": 1})
	if code, _ := do(t, "GET", base+"/api/products", "", nil); code != 500 {
		t.Fatalf("first products = %d", code)
	}
	if code, _ := do(t, "GET", base+"/api/products", "", nil); code != 200 {
		t.Fatalf("second products = %d", code)
	}
	if code, _ := do(t, "GET", base+"/api/items?labStatus=418", "", nil); code != 418 {
		t.Fatalf("labStatus = %d", code)
	}
	for i, want := range []int{503, 200} {
		if code, _ := do(t, "GET", base+"/api/flaky?key=k&fails=1", "", nil); code != want {
			t.Fatalf("flaky #%d = %d", i, code)
		}
	}
	if res, err := http.Get(base + "/api/drop"); err == nil {
		res.Body.Close()
		t.Fatalf("drop returned %d", res.StatusCode)
	}
}

func TestOrderFlow(t *testing.T) {
	base := start(t)
	code, order := do(t, "POST", base+"/api/orders", "r", map[string]any{"items": []map[string]any{{"productId": "p01", "qty": 2}, {"productId": "p03", "qty": 1}}})
	if code != 201 || order["id"] != "O-0001" || order["totalCents"] != 990.0*2+1190 {
		t.Fatalf("order = %d %v", code, order)
	}
	_, orders := do(t, "GET", base+"/api/orders", "r", nil)
	if n := len(orders["orders"].([]any)); n != 1 {
		t.Fatalf("orders = %d", n)
	}
	do(t, "POST", base+"/qa/reset", "", nil)
	_, orders = do(t, "GET", base+"/api/orders", "r", nil)
	if n := len(orders["orders"].([]any)); n != 0 {
		t.Fatalf("orders after reset = %d", n)
	}
}

func TestSSE(t *testing.T) {
	base := start(t)
	res, err := http.Get(base + "/api/sse?count=3&intervalMs=0")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var data []string
	sc := bufio.NewScanner(res.Body)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
			data = append(data, v)
		}
	}
	if strings.Join(data, ",") != "tick-1,tick-2,tick-3,done" {
		t.Fatalf("sse data = %v", data)
	}
}

func TestWebSocketEcho(t *testing.T) {
	base := start(t)
	conn, err := net.Dial("tcp", strings.TrimPrefix(base, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	key := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
	io.WriteString(conn, "GET /api/ws HTTP/1.1\r\nHost: lab\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: "+key+"\r\nSec-WebSocket-Version: 13\r\n\r\n")
	br := bufio.NewReader(conn)
	res, err := http.ReadResponse(br, nil)
	if err != nil || res.StatusCode != 101 || res.Header.Get("Sec-WebSocket-Accept") != wsAccept(key) {
		t.Fatalf("handshake = %v %v", res, err)
	}
	mask := [4]byte{1, 2, 3, 4}
	frame := []byte{0x81, 0x80 | 4, mask[0], mask[1], mask[2], mask[3]}
	for i, c := range []byte("ping") {
		frame = append(frame, c^mask[i%4])
	}
	conn.Write(frame)
	head := make([]byte, 2)
	io.ReadFull(br, head)
	payload := make([]byte, head[1]&0x7F)
	io.ReadFull(br, payload)
	if head[0] != 0x81 || string(payload) != "echo:ping" {
		t.Fatalf("ws reply = %x %q", head, payload)
	}
}

// gRPC unary and HTTP/2 prior knowledge over the same cleartext port.
func TestGRPCOverH2C(t *testing.T) {
	base := start(t)
	var p http.Protocols
	p.SetUnencryptedHTTP2(true)
	client := &http.Client{Transport: &http.Transport{Protocols: &p}}
	res, err := client.Get(base + "/api/proto")
	if err != nil {
		t.Fatal(err)
	}
	var proto map[string]string
	json.NewDecoder(res.Body).Decode(&proto)
	res.Body.Close()
	if proto["proto"] != "HTTP/2.0" {
		t.Fatalf("proto = %v", proto)
	}
	req, _ := http.NewRequest("POST", base+"/vilox.lab.v1.Lab/Echo", bytes.NewReader(frameGRPC(appendStringField(nil, 1, "hello"))))
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	msg, err := readGRPCMessage(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	text, _ := decodeStringField1(msg)
	if text != "hello" || res.Trailer.Get("Grpc-Status") != "0" {
		t.Fatalf("grpc = %q status=%q", text, res.Trailer.Get("Grpc-Status"))
	}
	if count, _ := binary.Uvarint(msg[len(msg)-1:]); count != 1 {
		t.Fatalf("count = %d", count)
	}
}

// A stale route must not silently send the app to another Lab server.
func TestPreparationPinsServerInstance(t *testing.T) {
	base := start(t)
	_, preparation := do(t, "GET", base+"/qa/preparation", "", nil)
	instance, ok := preparation["instance"].(string)
	if !ok || instance == "" {
		t.Fatal("missing server instance")
	}
	for _, identity := range []string{"", "another-server", instance} {
		req, _ := http.NewRequest("GET", base+"/api/proto", nil)
		req.Header.Set("X-Lab-Client", "ios")
		req.Header.Set("X-Lab-Server-Instance", identity)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		want := http.StatusConflict
		if identity == instance {
			want = http.StatusOK
		}
		if res.StatusCode != want {
			t.Fatalf("instance %q: got %d, want %d", identity, res.StatusCode, want)
		}
	}
}

// TLS clients must negotiate real h2; HTTP/1 success cannot satisfy the Lab case.
func TestTLSReportsHTTP2(t *testing.T) {
	server := httptest.NewUnstartedServer(NewLab())
	server.Config = newServer("", server.Config.Handler.(*Lab))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	response, err := server.Client().Get(server.URL + "/api/proto")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body map[string]string
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if response.ProtoMajor != 2 || body["proto"] != "HTTP/2.0" {
		t.Fatalf("transport=%s backend=%v", response.Proto, body)
	}
}
