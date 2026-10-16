package network

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDelayedTLSRejectionIsObservedAtFailureTimeAcrossActivation(t *testing.T) {
	s, trusted := testService(t)
	if err := s.Activate(Scene{ProfileID: "core", ID: "before-handshake"}); err != nil {
		t.Fatal(err)
	}
	transport := trusted.Transport.(*http.Transport)
	proxy, err := transport.Proxy(&http.Request{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.DialTimeout("tcp", proxy.Host, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err = fmt.Fprint(conn, "CONNECT fixture.invalid:443 HTTP/1.1\r\nHost: fixture.invalid:443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT failed: %v %#v", err, response)
	}
	verified, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	config := transport.TLSClientConfig.Clone()
	config.ServerName = "fixture.invalid"
	// Native root/hostname verification succeeds first; an additional client
	// certificate policy waits until activation changes and then rejects.
	config.VerifyConnection = func(tls.ConnectionState) error {
		close(verified)
		<-release
		return fmt.Errorf("controlled certificate policy rejection")
	}
	client := tls.Client(conn, config)
	go func() { done <- client.Handshake() }()
	select {
	case <-verified:
	case err := <-done:
		t.Fatalf("TLS did not reach verified policy gate: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("TLS did not reach policy gate")
	}
	if err := s.Activate(Scene{ProfileID: "core", ID: "after-handshake-start"}); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err == nil {
		t.Fatal("client certificate policy rejection was ignored")
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		failures := s.SnapshotFull()["interceptionFailures"].([]InterceptionFailure)
		if len(failures) != 0 {
			if len(failures) != 1 || failures[0].ScenarioID != "after-handshake-start" || failures[0].Reason != "certificate_rejected" || failures[0].Attribution != "failure_time_only" || failures[0].ClientAddress != "127.0.0.1" {
				t.Fatalf("failure observation has wrong time attribution: %#v", failures)
			}
			scoped, scopeErr := s.SnapshotForClient("127.0.0.1", true)
			if scopeErr != nil || len(scoped["interceptionFailures"].([]InterceptionFailure)) != 1 {
				t.Fatalf("failure observation lost client scope: %#v %v", scoped, scopeErr)
			}
			if len(s.SnapshotFull()["flows"].([]Flow)) != 0 {
				t.Fatal("TLS policy rejection became an HTTP request")
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("delayed TLS policy rejection was not recorded")
}

func TestRejectedTLSIsArchivedBeforeAnyHTTPFlow(t *testing.T) {
	s, trusted := testService(t)
	// The native worker always enables indexed evidence before serving traffic.
	// Its completion barrier also certifies the archive write under test.
	if err := s.SetEvidence(filepath.Join(t.TempDir(), "evidence.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.CloseEvidence() })
	dir := t.TempDir()
	if err := s.SetArchive(dir); err != nil {
		t.Fatal(err)
	}
	if err := s.Activate(Scene{ProfileID: "core", ID: "tls-rejected", Rules: []Rule{{ID: "mock", Host: "fixture.invalid", Path: "/items", Method: "GET", Protocol: "json", Body: json.RawMessage(`{}`), Status: 200}}}); err != nil {
		t.Fatal(err)
	}
	transport := trusted.Transport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{RootCAs: x509.NewCertPool()}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 2 * time.Second}
	if response, err := client.Get("https://fixture.invalid/items?secret=not-to-retain"); err == nil {
		response.Body.Close()
		t.Fatal("untrusted CA was accepted")
	}
	deadline := time.Now().Add(time.Second)
	var failures []InterceptionFailure
	for time.Now().Before(deadline) {
		failures = s.SnapshotFull()["interceptionFailures"].([]InterceptionFailure)
		if len(failures) != 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(failures) != 1 || failures[0].Count != 1 || failures[0].Reason != "certificate_rejected" || failures[0].Host != "fixture.invalid:443" || failures[0].Attribution != "failure_time_only" {
		t.Fatalf("TLS rejection diagnostic missing: %#v", failures)
	}
	if len(s.SnapshotFull()["flows"].([]Flow)) != 0 {
		t.Fatal("a failed handshake became a fabricated HTTP request")
	}
	b, err := os.ReadFile(filepath.Join(dir, "intercept_"+failures[0].ID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "secret") || strings.Contains(string(b), "/items") || strings.Contains(string(b), "remote error") {
		t.Fatal("raw TLS error or request detail leaked into diagnostic")
	}
	var archived InterceptionFailure
	if err := json.Unmarshal(b, &archived); err != nil || archived != failures[0] {
		t.Fatalf("archive did not preserve diagnostic: %s", b)
	}
	copy := s.SnapshotFull()["interceptionFailures"].([]InterceptionFailure)
	copy[0].Count = 999
	if s.SnapshotFull()["interceptionFailures"].([]InterceptionFailure)[0].Count != 1 {
		t.Fatal("snapshot aliases mutable service state")
	}
	if err := s.Activate(Scene{ProfileID: "core", ID: "next"}); err != nil {
		t.Fatal(err)
	}
	if len(s.Snapshot()["interceptionFailures"].([]InterceptionFailure)) != 0 {
		t.Fatal("old activation failure tainted new activation")
	}
	if _, err := os.Stat(filepath.Join(dir, "intercept_"+archived.ID+".json")); err != nil {
		t.Fatal("activation erased historical failure evidence")
	}
}

func TestInterceptionDiagnosticsAggregateAndRetainOverflow(t *testing.T) {
	s, _ := testService(t)
	dir := t.TempDir()
	if err := s.SetArchive(dir); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 128; i++ {
		s.recordInterceptionFailure(fmt.Sprintf("h%d.invalid:443", i), "handshake_failed", "")
	}
	s.recordInterceptionFailure("h0.invalid:443", "handshake_failed", "")
	s.recordInterceptionFailure("overflow1.invalid:443", "handshake_failed", "")
	s.recordInterceptionFailure("overflow2.invalid:443", "certificate_rejected", "")
	failures := s.SnapshotFull()["interceptionFailures"].([]InterceptionFailure)
	if len(failures) != 129 || failures[0].Count != 2 || failures[128].Reason != "diagnostic_limit" || failures[128].Host != "" || failures[128].Count != 2 {
		t.Fatalf("unbounded or silently dropped diagnostic: %#v", failures)
	}
	b, err := os.ReadFile(filepath.Join(dir, "intercept_"+failures[128].ID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var overflow InterceptionFailure
	if err = json.Unmarshal(b, &overflow); err != nil || overflow.Count != 2 {
		t.Fatal("overflow not durably retained")
	}
	for _, raw := range []string{"user:password@host.invalid", "host.invalid/path?token=secret", "host.invalid#secret", "host.invalid\nsecret"} {
		if interceptionHost(raw) != "" {
			t.Fatalf("unsafe host retained: %q", raw)
		}
	}
}

func TestMaskedProxySessionCollisionNeverGuessesADevice(t *testing.T) {
	s, _ := testService(t)
	s.rememberConnectClient(1, "192.168.1.7:1000")
	s.rememberConnectClient(65537, "192.168.1.13:2000")
	if client := s.connectClient(1); client != "" {
		t.Fatalf("masked session collision attributed to %q", client)
	}
}

func TestScopedInterceptionOverflowKeepsKnownPeersSeparate(t *testing.T) {
	s, _ := testService(t)
	android, ios := "192.168.1.13", "192.168.1.7"
	for peer, scene := range map[string]string{android: "android-scene", ios: "ios-scene"} {
		if err := s.SetClientScenario(peer, scene); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 129; i++ {
		s.recordInterceptionFailure(fmt.Sprintf("h%d.invalid:443", i), "handshake_failed", android)
	}
	a, err := s.SnapshotForClient(android, true)
	if err != nil {
		t.Fatal(err)
	}
	i, err := s.SnapshotForClient(ios, true)
	if err != nil {
		t.Fatal(err)
	}
	failures := a["interceptionFailures"].([]InterceptionFailure)
	if a["droppedInterceptionFailures"] != 1 || len(failures) != 129 || failures[128].ClientAddress != android || failures[128].ScenarioID != "android-scene" || i["droppedInterceptionFailures"] != 0 || !i["observedRequestsComplete"].(bool) {
		t.Fatalf("known noisy peer contaminated another client: android=%#v ios=%#v", a, i)
	}
	s.recordInterceptionFailure("ios.invalid:443", "certificate_rejected", ios)
	s.recordInterceptionFailure("unregistered.invalid:443", "handshake_failed", "192.168.1.20")
	i, _ = s.SnapshotForClient(ios, true)
	if i["droppedInterceptionFailures"] != 1 || len(i["interceptionFailures"].([]InterceptionFailure)) != 1 || i["interceptionFailures"].([]InterceptionFailure)[0].Reason != "certificate_rejected" {
		t.Fatalf("one peer must not exhaust another peer's diagnostic budget: %#v", i)
	}
	if err := s.SetClientScenario(android, "next-android"); err != nil {
		t.Fatal(err)
	}
	a, _ = s.SnapshotForClient(android, true)
	i, _ = s.SnapshotForClient(ios, true)
	if a["droppedInterceptionFailures"] != 1 || len(a["interceptionFailures"].([]InterceptionFailure)) != 0 || i["droppedInterceptionFailures"] != 1 || s.SnapshotFull()["droppedInterceptionFailures"] != 0 {
		t.Fatalf("scope reset erased another peer or retained old overflow: android=%#v ios=%#v", a, i)
	}
}

func TestScopedArchiveFailuresKeepKnownPeerAttribution(t *testing.T) {
	s, _ := testService(t)
	android, ios := "192.168.1.13", "192.168.1.7"
	for peer, scene := range map[string]string{android: "android-scene", ios: "ios-scene"} {
		if err := s.SetClientScenario(peer, scene); err != nil {
			t.Fatal(err)
		}
	}
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocked, []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	s.archiveDir = blocked
	s.recordInterceptionFailure("android.invalid:443", "handshake_failed", android)
	a, _ := s.SnapshotForClient(android, true)
	i, _ := s.SnapshotForClient(ios, true)
	if a["archiveError"] == "" || a["observedRequestsComplete"].(bool) || i["archiveError"] != "" || !i["observedRequestsComplete"].(bool) {
		t.Fatalf("attributed archive failure leaked across clients: android=%#v ios=%#v", a, i)
	}
	if err := s.SetClientScenario(android, "next-android"); err != nil {
		t.Fatal(err)
	}
	a, _ = s.SnapshotForClient(android, true)
	if a["archiveError"] != "" || !a["observedRequestsComplete"].(bool) {
		t.Fatalf("prior scope's archive failure tainted new scope: %#v", a)
	}
	s.mu.Lock()
	s.persist(&Flow{ID: randomID(), ClientAddress: android})
	s.mu.Unlock()
	i, _ = s.SnapshotForClient(ios, true)
	if i["archiveError"] != "" || !i["observedRequestsComplete"].(bool) {
		t.Fatalf("another peer's flow archive failure tainted iOS: %#v", i)
	}
	s.recordInterceptionFailure("unknown.invalid:443", "handshake_failed", "192.168.1.20")
	i, _ = s.SnapshotForClient(ios, true)
	if i["archiveError"] == "" || i["observedRequestsComplete"].(bool) || i["droppedInterceptionFailures"] != 1 {
		t.Fatalf("unknown-source failure was silently ignored: %#v", i)
	}
}
