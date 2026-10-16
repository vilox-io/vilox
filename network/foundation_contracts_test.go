package network

import (
	"bytes"
	"encoding/json"
	"fmt"
	bolt "go.etcd.io/bbolt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func durableFixture(t *testing.T) (*Service, string) {
	t.Helper()
	ca, err := LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := NewService(ca)
	file := filepath.Join(t.TempDir(), "evidence.db")
	if err = s.SetEvidence(file); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.CloseEvidence() })
	return s, file
}
func sessionFixture(peer, id string) SessionIdentity {
	return SessionIdentity{ID: "network_session_" + id, Owner: "batch_fixture", Client: peer, Token: strings.Repeat(id[:1], 64)}
}
func mockFixture(id, value string) Scene {
	return Scene{ID: id, ProfileID: "core", Rules: []Rule{{ID: "search", Host: "fixture.invalid", Path: "/search", Method: "GET", Protocol: "json", Body: json.RawMessage(fmt.Sprintf(`{"value":%q}`, value))}}}
}
func peerHTTP(t *testing.T, s *Service, peer string) *http.Client {
	t.Helper()
	proxy := httptest.NewServer(s.Proxy)
	t.Cleanup(proxy.Close)
	address, _ := url.Parse(proxy.URL)
	tr := &http.Transport{Proxy: http.ProxyURL(address), DialContext: (&net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(peer)}}).DialContext}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, Timeout: 5 * time.Second}
}

func TestFoundationSessionIsolationRestorationAndReleaseProof(t *testing.T) {
	s, file := durableFixture(t)
	a := sessionFixture("127.0.0.1", "aaaaaaaa")
	b := sessionFixture("127.0.0.2", "bbbbbbbb")
	baseline := mockFixture("baseline", "original")
	if _, err := s.ActivateForClientWithReceipt(a.Client, baseline); err != nil {
		t.Fatal(err)
	}
	before, err := s.AcquireSession(a)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := s.AcquireSession(a)
	if err != nil || retry != before {
		t.Fatalf("lost acquire ACK: %+v %v", retry, err)
	}
	if _, err = s.AcquireSession(b); err != nil {
		t.Fatal(err)
	}
	// Identical preset IDs belong to separate peer libraries.
	if err = s.PrepareSession(a, mockFixture("search", "a")); err != nil {
		t.Fatal(err)
	}
	if err = s.PrepareSession(a, mockFixture("search", "a")); err != nil {
		t.Fatalf("lost prepare ACK retry: %v", err)
	}
	if err = s.PrepareSession(b, mockFixture("search", "b")); err != nil {
		t.Fatal(err)
	}
	if err = s.PrepareSession(a, mockFixture("search", "changed")); err == nil {
		t.Fatal("private identity mutated")
	}
	for _, id := range []SessionIdentity{a, b} {
		if _, err = s.ActivateSession(id, "search"); err != nil {
			t.Fatal(err)
		}
	}
	ca := peerHTTP(t, s, a.Client)
	if got := readMockResponse(t, ca, "http://fixture.invalid/search"); string(got) != `{"value":"a"}` {
		t.Fatal(string(got))
	}
	if got := directPeerResponse(s, b.Client); string(got) != `{"value":"b"}` {
		t.Fatal(string(got))
	}
	if err = s.Activate(baseline); err == nil {
		t.Fatal("global mutation displaced a session")
	}
	if _, err = s.ActivateForClientWithReceipt(a.Client, baseline); err == nil {
		t.Fatal("legacy peer mutation displaced session")
	}
	if err = s.SetRulesEnabled([]RuleSwitch{{RuleID: "search", Enabled: boolPointer(false)}}, a.Client); err == nil {
		t.Fatal("legacy rule switch displaced session")
	}
	wrong := a
	wrong.Token = strings.Repeat("c", 64)
	if _, err = s.ReleaseSession(wrong); err == nil {
		t.Fatal("foreign release accepted")
	}
	proof, err := s.ReleaseSession(a)
	if err != nil || proof.RestoredHash != before.BaselineHash {
		t.Fatalf("restoration proof %+v %v", proof, err)
	}
	if got := readMockResponse(t, ca, "http://fixture.invalid/search"); string(got) != `{"value":"original"}` {
		t.Fatal(string(got))
	}
	if got := directPeerResponse(s, b.Client); string(got) != `{"value":"b"}` {
		t.Fatal(string(got))
	}
	lost, err := s.ReleaseSession(a)
	if err != nil || lost != proof {
		t.Fatalf("lost release ACK %+v %v", lost, err)
	}
	if _, err = s.AcquireSession(a); err == nil {
		t.Fatal("released identity reused")
	}
	if _, err = s.ReleaseSession(b); err != nil {
		t.Fatal(err)
	}
	if err = s.CloseEvidence(); err != nil {
		t.Fatal(err)
	}
	certificate, caErr := LoadCA(t.TempDir())
	if caErr != nil {
		t.Fatal(caErr)
	}
	reopened := NewService(certificate)
	if err = reopened.SetEvidence(file); err != nil {
		t.Fatal(err)
	}
	defer reopened.CloseEvidence()
	persisted, err := reopened.ReleaseSession(a)
	if err != nil || persisted != proof {
		t.Fatalf("restart lost release proof %+v %v", persisted, err)
	}
	wrong = a
	wrong.Owner = "other"
	if _, err = reopened.ReleaseSession(wrong); err == nil {
		t.Fatal("persisted proof accepted foreign owner")
	}
}

func TestFoundationDurableUnboundedHistoryAndImmutablePages(t *testing.T) {
	s, file := durableFixture(t)
	id := sessionFixture("127.0.0.1", "aaaaaaaa")
	client := peerHTTP(t, s, id.Client)
	if _, err := s.AcquireSession(id); err != nil {
		t.Fatal(err)
	}
	if err := s.PrepareSession(id, mockFixture("first", "one")); err != nil {
		t.Fatal(err)
	}
	first, err := s.ActivateSession(id, "first")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 320; i++ {
		readMockResponse(t, client, "http://fixture.invalid/search")
	}
	if len(s.flows) != 0 {
		t.Fatalf("completed bodies retained in memory: %d", len(s.flows))
	}
	page, err := s.SessionSnapshot(id, true, 0, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	if page["totalFlows"].(int) != 320 || page["observedRequestsComplete"] != true || len(page["flows"].([]Flow)) != 100 {
		t.Fatalf("window incomplete: %v", page["totalFlows"])
	}
	// A read spanning multiple HTTP pages must not delay writes or change its
	// pinned membership, even when DB growth requires a remap.
	done := make(chan struct{})
	go func() {
		for i := 0; i < 20; i++ {
			readMockResponse(t, client, "http://fixture.invalid/search")
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("snapshot pinned the write/remap lock")
	}
	seen := map[string]bool{}
	for _, flow := range page["flows"].([]Flow) {
		seen[flow.ID] = true
	}
	snapshot := page["snapshotId"].(string)
	for offset := 100; offset < 320; offset += 100 {
		next, err := s.SessionSnapshot(id, true, offset, 100, snapshot)
		if err != nil {
			t.Fatal(err)
		}
		if next["totalFlows"] != 320 {
			t.Fatal("membership changed between pages")
		}
		for _, flow := range next["flows"].([]Flow) {
			if seen[flow.ID] {
				t.Fatal("duplicate page member")
			}
			seen[flow.ID] = true
		}
	}
	if len(seen) != 320 {
		t.Fatal("paged evidence missing")
	}
	if _, err = s.SessionSnapshot(id, true, 100, 100, snapshot); err == nil {
		t.Fatal("expired snapshot accepted")
	}
	if err = s.PrepareSession(id, mockFixture("next", "two")); err != nil {
		t.Fatal(err)
	}
	next, err := s.ActivateSession(id, "next")
	if err != nil || next.ScopeGeneration <= first.ScopeGeneration {
		t.Fatal("window did not advance", err)
	}
	readMockResponse(t, client, "http://fixture.invalid/search")
	current, err := s.SessionSnapshot(id, false, 0, 200, "")
	if err != nil || current["totalFlows"] != 1 {
		t.Fatal("history leaked into current window", err)
	}
	meta := current["flows"].([]Flow)[0]
	if meta.ResponseBytes != nil || meta.ResponseJSON != nil || meta.RequestHeaders != nil {
		t.Fatal("metadata cloned bodies")
	}
	history, err := s.SnapshotHistory(id.Client)
	if err != nil || len(history["flows"].([]Flow)) != 341 {
		t.Fatal("unbounded history lost", err)
	}
	oldGeneration := s.generation
	if _, err = s.ReleaseSession(id); err != nil {
		t.Fatal(err)
	}
	if err = s.CloseEvidence(); err != nil {
		t.Fatal(err)
	}
	ca, caErr := LoadCA(t.TempDir())
	if caErr != nil {
		t.Fatal(caErr)
	}
	reopened := NewService(ca)
	if err = reopened.SetEvidence(file); err != nil {
		t.Fatal(err)
	}
	defer reopened.CloseEvidence()
	if reopened.generation <= oldGeneration {
		t.Fatal("reopened evidence epoch collided")
	}
	history, err = reopened.SnapshotHistory(id.Client)
	if err != nil || len(history["flows"].([]Flow)) != 341 {
		t.Fatal("reopen lost persisted history", err)
	}
}

func TestFoundationSnapshotPinsFlowRevisionWithoutBodyReadsForMetadata(t *testing.T) {
	s, _ := durableFixture(t)
	id := sessionFixture("127.0.0.1", "aaaaaaaa")
	if _, err := s.AcquireSession(id); err != nil {
		t.Fatal(err)
	}
	if err := s.PrepareSession(id, mockFixture("search", "a")); err != nil {
		t.Fatal(err)
	}
	ack, err := s.ActivateSession(id, "search")
	if err != nil {
		t.Fatal(err)
	}
	flow := Flow{ID: "flow_fixture", ClientAddress: id.Client, CaptureGeneration: ack.CaptureGeneration, ScopeGeneration: ack.ScopeGeneration, ScenarioID: "search", ResponseBytes: bytes.Repeat([]byte("x"), 2<<20), active: true}
	commit := s.evidence.reserve(flow, "")
	commit()
	view, err := s.evidence.beginRead(s.generation, ack.ScopeGeneration, id.Client, map[string]uint64{id.Client: ack.ScopeGeneration}, map[string]bool{id.Client: true})
	if err != nil {
		t.Fatal(err)
	}
	defer view.close()
	flow.ResponseBytes = []byte("completed")
	flow.active = false
	s.evidence.reserve(flow, "")()
	pinned, err := view.page(0, 1, true)
	if err != nil || len(pinned[0].ResponseBytes) != 2<<20 || !pinned[0].active {
		t.Fatal("snapshot flow revision changed", err)
	}
	meta, err := view.page(0, 1, false)
	if err != nil || meta[0].ResponseBytes != nil {
		t.Fatal("metadata read copied body", err)
	}
	if err = s.evidence.db.Update(func(tx *bolt.Tx) error {
		var record storedFlow
		if err := json.Unmarshal(tx.Bucket(flowBucket).Get([]byte(flow.ID)), &record); err != nil {
			return err
		}
		return tx.Bucket(bodyBucket).Put(evidenceBodyKey(flow.ID, record.Revision), []byte("corrupt body"))
	}); err != nil {
		t.Fatal(err)
	}
	if status := s.Snapshot(); status["archiveError"] != "" || status["flows"].([]Flow)[0].ResponseBytes != nil {
		t.Fatal("metadata snapshot read a body", status["archiveError"])
	}
	if full := s.SnapshotFull(); full["archiveError"] == "" || full["observedRequestsComplete"] == true {
		t.Fatal("corrupt body proved full evidence")
	}
}

func TestFoundationConfigurationLockDoesNotContainDiskCommit(t *testing.T) {
	s, _ := durableFixture(t)
	id := sessionFixture("127.0.0.1", "aaaaaaaa")
	if _, err := s.AcquireSession(id); err != nil {
		t.Fatal(err)
	}
	if err := s.PrepareSession(id, mockFixture("search", "a")); err != nil {
		t.Fatal(err)
	}
	held, release := make(chan struct{}), make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		finished <- s.evidence.db.Update(func(tx *bolt.Tx) error { close(held); <-release; return nil })
	}()
	<-held
	s.mu.Lock()
	commit := s.stageFlow(&Flow{ID: "pending", CaptureGeneration: s.generation, ClientAddress: id.Client})
	s.mu.Unlock()
	committing := make(chan struct{})
	go func() { commit(); close(committing) }()
	activated := make(chan error, 1)
	go func() { _, err := s.ActivateSession(id, "search"); activated <- err }()
	select {
	case err := <-activated:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		close(release)
		t.Fatal("disk commit held configuration lock")
	}
	close(release)
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	<-committing
}

func TestFoundationEvidenceFailureCannotProveCompleteness(t *testing.T) {
	s, _ := durableFixture(t)
	id := sessionFixture("127.0.0.1", "aaaaaaaa")
	if _, err := s.AcquireSession(id); err != nil {
		t.Fatal(err)
	}
	if err := s.evidence.db.Close(); err != nil {
		t.Fatal(err)
	}
	s.evidence.reserve(Flow{ID: "failed", ClientAddress: id.Client, CaptureGeneration: s.generation, ScopeGeneration: s.clientGenerations[id.Client]}, "")()
	observation, err := s.SnapshotForClient(id.Client, true)
	if err != nil {
		t.Fatal(err)
	}
	if observation["observedRequestsComplete"] == true || observation["archiveError"] == "" {
		t.Fatal("storage failure proved exact evidence")
	}
}

func boolPointer(value bool) *bool { return &value }
func directPeerResponse(s *Service, peer string) []byte {
	req := httptest.NewRequest("GET", "http://fixture.invalid/search", nil)
	req.RemoteAddr = peer + ":42101"
	rec := httptest.NewRecorder()
	s.Proxy.ServeHTTP(rec, req)
	return rec.Body.Bytes()
}

func TestFoundationPendingReleaseAllowsOnlyAuthenticatedRetry(t *testing.T) {
	s, _ := durableFixture(t)
	id := sessionFixture("127.0.0.1", "aaaaaaaa")
	if _, err := s.AcquireSession(id); err != nil {
		t.Fatal(err)
	}
	if err := s.PrepareSession(id, mockFixture("one", "original")); err != nil {
		t.Fatal(err)
	}
	if err := s.evidence.db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReleaseSession(id); err == nil {
		t.Fatal("missing durable release proof accepted")
	}
	if err := s.PrepareSession(id, mockFixture("two", "changed")); err == nil {
		t.Fatal("released peer preparation accepted")
	}
	if _, err := s.ActivateSession(id, "one"); err == nil {
		t.Fatal("released peer activation accepted")
	}
	if err := s.SwitchSession(id, []RuleSwitch{{RuleID: "search", Enabled: boolPointer(false)}}); err == nil {
		t.Fatal("released peer rules changed")
	}
	if _, err := s.SessionSnapshot(id, true, 0, 200, ""); err == nil {
		t.Fatal("released peer read accepted")
	}
	if _, err := s.ActivateForClientWithReceipt(id.Client, mockFixture("legacy", "changed")); err == nil {
		t.Fatal("unconfirmed ownership displaced")
	}
}

func TestFoundationInflightRetainsDispatchWindowAcrossSessionActivationAndRelease(t *testing.T) {
	s, _ := durableFixture(t)
	entered, finish := make(chan struct{}), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-finish
		fmt.Fprint(w, `{"value":"old"}`)
	}))
	defer upstream.Close()
	released := false
	defer func() {
		if !released {
			close(finish)
		}
	}()
	id := sessionFixture("127.0.0.1", "aaaaaaaa")
	if _, err := s.AcquireSession(id); err != nil {
		t.Fatal(err)
	}
	old := Scene{ID: "old", ProfileID: "core", Rules: []Rule{}}
	if err := s.PrepareSession(id, old); err != nil {
		t.Fatal(err)
	}
	first, err := s.ActivateSession(id, old.ID)
	if err != nil {
		t.Fatal(err)
	}
	client := peerHTTP(t, s, id.Client)
	result := make(chan error, 1)
	go func() {
		response, err := client.Get(upstream.URL)
		if err == nil {
			_, err = io.Copy(io.Discard, response.Body)
			response.Body.Close()
		}
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("request never dispatched")
	}
	if err := s.PrepareSession(id, mockFixture("next", "new")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ActivateSession(id, "next"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReleaseSession(id); err != nil {
		t.Fatal(err)
	}
	close(finish)
	released = true
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	history, err := s.SnapshotHistory(id.Client)
	if err != nil {
		t.Fatal(err)
	}
	flows := history["flows"].([]Flow)
	if len(flows) != 1 || flows[0].ScenarioID != old.ID || flows[0].ScopeGeneration != first.ScopeGeneration || flows[0].CaptureGeneration != first.CaptureGeneration || !flows[0].Complete {
		t.Fatalf("inflight dispatch proof changed: %+v", flows)
	}
}

func TestFoundationLegacyImportIsStreamingExclusiveAndPreservesHistory(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "history.json")
	destination := filepath.Join(root, "evidence.db")
	flows := make([]Flow, 330)
	for i := range flows {
		flows[i] = Flow{ID: fmt.Sprintf("flow_%d", i), StartedAt: "2026-10-11T00:00:00Z", EndedAt: "2026-10-11T00:00:01Z", Complete: true, CaptureGeneration: 900, ScopeGeneration: 2, ClientAddress: "127.0.0.1", ResponseJSON: json.RawMessage(`{"value":"retained"}`)}
	}
	flows[0].EndedAt = ""
	flows[0].Complete = false
	failure := InterceptionFailure{ID: "intercept_legacy", Host: "fixture.invalid", Kind: "tls", Reason: "certificate_rejected", Count: 1, ClientAddress: "127.0.0.1", CaptureGeneration: 900, ScopeGeneration: 2}
	raw, err := json.Marshal(map[string]any{"flows": flows, "interceptionFailures": []InterceptionFailure{failure}, "droppedFlows": 17, "inflight": 1, "observedRequestsComplete": false})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(source, raw, 0600); err != nil {
		t.Fatal(err)
	}
	receipt, err := ImportEvidenceHistory(source, destination)
	if err != nil || receipt["flows"] != len(flows) || receipt["interceptionFailures"] != 1 {
		t.Fatalf("import: %+v %v", receipt, err)
	}
	if _, err = ImportEvidenceHistory(source, destination); err == nil {
		t.Fatal("existing evidence overwritten")
	}
	store, epoch, err := OpenEvidenceStore(destination)
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	if epoch <= 900 {
		t.Fatal("new epoch aliases imported history")
	}
	result, err := store.read(0, nil, "127.0.0.1", true, true)
	if err != nil || len(result) != len(flows) || string(result[0].ResponseJSON) != `{"value":"retained"}` {
		t.Fatalf("history not retained: %d %v", len(result), err)
	}
	if result[0].Complete || result[0].EndedAt != "" {
		t.Fatal("unfinished legacy flow was promoted to completed evidence")
	}
	failures, err := store.readFailures("127.0.0.1")
	if err != nil || len(failures) != 1 || failures[0] != failure {
		t.Fatal("legacy interception evidence changed")
	}
	if err = store.db.View(func(tx *bolt.Tx) error {
		if string(tx.Bucket([]byte("control")).Get([]byte("legacy-history/droppedFlows"))) != "17" {
			t.Fatal("legacy evidence loss erased")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	duplicate := append(flows[:1], flows[0])
	raw, _ = json.Marshal(map[string]any{"flows": duplicate})
	os.WriteFile(source, raw, 0600)
	rejected := filepath.Join(root, "rejected.db")
	if _, err = ImportEvidenceHistory(source, rejected); err == nil {
		t.Fatal("duplicate identity accepted")
	}
	if _, err = os.Lstat(rejected); !os.IsNotExist(err) {
		t.Fatal("partial import published")
	}
	// A later transaction must also reject an identity already committed to
	// the private database, without publishing earlier successful batches.
	flows[1].ID = "unique_second"
	duplicate = append(append([]Flow(nil), flows...), flows[0])
	raw, _ = json.Marshal(map[string]any{"flows": duplicate})
	os.WriteFile(source, raw, 0600)
	if _, err = ImportEvidenceHistory(source, rejected); err == nil {
		t.Fatal("cross-transaction duplicate identity accepted")
	}
	if _, err = os.Lstat(rejected); !os.IsNotExist(err) {
		t.Fatal("earlier import transactions were published after a later failure")
	}
}
