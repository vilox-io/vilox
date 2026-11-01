package evidence

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func observationEvent(id string) []store.EventData {
	return []store.EventData{{Workspace: "w", Kind: "step.fixture", Subject: id, Data: map[string]any{"value": id}}}
}

func observationEvents(t *testing.T, db *store.Store) []contracts.Event {
	t.Helper()
	rows, err := db.Events(context.Background(), 0, "w", contracts.MaxEvidencePublishJobs+10)
	if err != nil {
		t.Fatal(err)
	}
	events := []contracts.Event{}
	for _, event := range rows {
		if event.Kind == "step.fixture" {
			events = append(events, event)
		}
	}
	return events
}

// Count actual SQLite WAL commit frames, not observer notification counts or
// timing estimates. A nonzero database-size field terminates a transaction.
func observationWALCommits(t *testing.T, root string) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "state.sqlite-wal"))
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 {
		return 0
	}
	if len(raw) < 32 {
		t.Fatal("partial WAL header", len(raw))
	}
	magic := binary.BigEndian.Uint32(raw[:4])
	if magic != 0x377f0682 && magic != 0x377f0683 {
		t.Fatal("unexpected WAL header", magic)
	}
	page := int(binary.BigEndian.Uint32(raw[8:12]))
	if page < 512 || page > 65536 || page&(page-1) != 0 || (len(raw)-32)%(24+page) != 0 {
		t.Fatal("partial WAL frame", page, len(raw))
	}
	commits := 0
	for offset := 32; offset < len(raw); offset += 24 + page {
		if !bytes.Equal(raw[offset+8:offset+16], raw[16:24]) {
			t.Fatal("stale WAL frame in isolated truncated fixture")
		}
		if binary.BigEndian.Uint32(raw[offset+4:offset+8]) != 0 {
			commits++
		}
	}
	return commits
}

func TestObservationBoundedQueueUsesRealMergedFULLCommits(t *testing.T) {
	ev, _ := evidenceFixture(t)
	ctx := context.Background()
	var mode string
	var synchronous, fullfsync int
	if err := ev.DB.DB.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if err := ev.DB.DB.QueryRow("PRAGMA synchronous").Scan(&synchronous); err != nil {
		t.Fatal(err)
	}
	if err := ev.DB.DB.QueryRow("PRAGMA fullfsync").Scan(&fullfsync); err != nil || mode != "wal" || synchronous != 2 || fullfsync != 1 {
		t.Fatal("fixture lost production durability settings", mode, synchronous, fullfsync, err)
	}
	if _, err := ev.DB.DB.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	gate := &ev.DB.EvidenceState().Gate
	gate.Lock()
	var once sync.Once
	unblock := func() { once.Do(gate.Unlock) }
	defer unblock()
	receipts := make([]*ObservationReceipt, contracts.MaxEvidencePublishJobs)
	for i := range receipts {
		var err error
		receipts[i], err = ev.EnqueueObservation(ctx, "w", nil, observationEvent(fmt.Sprint(i)))
		if err != nil {
			t.Fatal("bounded admission waited for or lost a pending commit", i, err)
		}
		if complete, err := receipts[i].Result(); complete || err != nil {
			t.Fatal("acceptance pretended to be a durable receipt", i, complete, err)
		}
	}
	if receipt, err := ev.EnqueueObservation(ctx, "w", nil, observationEvent("overflow")); !errors.Is(err, ErrPublicationCapacity) || receipt != nil {
		t.Fatal("full metadata queue was not refused", receipt, err)
	}
	if commits := observationWALCommits(t, ev.DB.Root); commits != 0 {
		t.Fatal("admission wrote a synchronous barrier", commits)
	}
	unblock()
	if err := ev.Close(ctx); err != nil {
		t.Fatal(err)
	}
	for i, receipt := range receipts {
		if err := receipt.Wait(ctx); err != nil {
			t.Fatal(i, err)
		}
		select {
		case <-receipt.Done():
		default:
			t.Fatal("completed receipt has live Done channel")
		}
	}
	commits := observationWALCommits(t, ev.DB.Root)
	// At most the first batch can be partial while the Gate is blocked;
	// every later ready queue is already populated with the accepted jobs.
	maxCommits := (len(receipts)+contracts.MaxEvidenceCommitBatch-1)/contracts.MaxEvidenceCommitBatch + 1
	if commits < 2 || commits > maxCommits {
		t.Fatal("step publications did not use bounded merged transactions", commits, maxCommits)
	}
	events := observationEvents(t, ev.DB)
	if len(events) != len(receipts) {
		t.Fatal("real FULL commit lost accepted events", len(events))
	}
	var objects int
	if err := ev.DB.DB.QueryRow("SELECT count(*) FROM evidence_objects").Scan(&objects); err != nil || objects != 0 {
		t.Fatal("metadata publication created blobs", objects, err)
	}
	ev.publisher.mu.Lock()
	defer ev.publisher.mu.Unlock()
	if ev.publisher.active != 0 || ev.publisher.bytes != 0 || len(ev.publisher.workspaceBytes) != 0 {
		t.Fatal("completed observations retained admission capacity", ev.publisher.active, ev.publisher.bytes, ev.publisher.workspaceBytes)
	}
	t.Logf("%d accepted observations -> %d real FULL WAL commits; zero admission commits", len(receipts), commits)
}

func TestObservationCancellationDoesNotDiscardAcceptedAndCloseDrains(t *testing.T) {
	ev, _ := evidenceFixture(t)
	gate := &ev.DB.EvidenceState().Gate
	gate.Lock()
	var once sync.Once
	unblock := func() { once.Do(gate.Unlock) }
	defer unblock()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if receipt, err := ev.EnqueueObservation(cancelled, "w", nil, observationEvent("rejected")); !errors.Is(err, context.Canceled) || receipt != nil {
		t.Fatal("cancelled admission got ownership", receipt, err)
	}
	ctx, cancelAccepted := context.WithCancel(context.Background())
	receipt, err := ev.EnqueueObservation(ctx, "w", nil, observationEvent("accepted"))
	if err != nil {
		t.Fatal(err)
	}
	cancelAccepted()
	if err := receipt.Wait(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatal("wait did not remain caller cancellable", err)
	}
	if complete, err := receipt.Result(); complete || err != nil {
		t.Fatal("cancelled wait discarded the producer", complete, err)
	}
	if err := ev.Close(cancelled); err == nil || ev.publisher.Drained() {
		t.Fatal("Close fabricated a drain receipt", err)
	}
	closed := make(chan error, 1)
	go func() { closed <- ev.Close(context.Background()) }()
	if receipt, err := ev.EnqueueObservation(context.Background(), "w", nil, observationEvent("late")); err == nil || receipt != nil {
		t.Fatal("Close did not stop new admission", receipt, err)
	}
	select {
	case err := <-closed:
		t.Fatal("Close returned with accepted producer live", err)
	default:
	}
	unblock()
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if err := receipt.Wait(context.Background()); err != nil {
		t.Fatal("accepted context cancellation discarded the event", err)
	}
	// A cancelled wait after a real terminal receipt still reads the receipt.
	if err := receipt.Wait(cancelled); err != nil {
		t.Fatal("completed durability fact was replaced by wait cancellation", err)
	}
	events := observationEvents(t, ev.DB)
	if len(events) != 1 || events[0].SubjectID != "accepted" {
		t.Fatal(events)
	}
}

func TestObservationFreezesMetadataAndExpectedRevisionBeforeAcceptance(t *testing.T) {
	ev, _ := evidenceFixture(t)
	ctx := context.Background()
	if err := ev.DB.Put(ctx, "step_fixture", "owned", "w", map[string]any{"value": "before"}); err != nil {
		t.Fatal(err)
	}
	var original map[string]any
	revision, err := ev.DB.Get(ctx, "step_fixture", "owned", &original)
	if err != nil {
		t.Fatal(err)
	}
	gate := &ev.DB.EvidenceState().Gate
	gate.Lock()
	var once sync.Once
	unblock := func() { once.Do(gate.Unlock) }
	defer unblock()
	values := []any{"immutable"}
	raw := json.RawMessage(`{"html":"<x>","value":"before"}`)
	value := map[string]any{"values": values, "raw": raw}
	docs := []store.Doc{{Kind: "step_fixture", ID: "owned", Workspace: "w", Value: value, Expected: &revision}}
	events := []store.EventData{{Kind: "step.fixture", Subject: "owned", Workspace: "w", Data: value}}
	receipt, err := ev.EnqueueObservation(ctx, "w", docs, events)
	if err != nil {
		t.Fatal(err)
	}
	values[0], value["extra"], revision = "mutated", "caller only", 1000
	docs[0].ID, events[0].Subject = "mutated", "mutated"
	copy(raw, strings.Repeat("x", len(raw)))
	unblock()
	if err := receipt.Wait(ctx); err != nil {
		t.Fatal("expected revision was borrowed", err)
	}
	if err := ev.DB.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(ev.DB.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var owned map[string]any
	if _, err := reopened.Get(ctx, "step_fixture", "owned", &owned); err != nil {
		t.Fatal(err)
	}
	assertFrozen := func(value map[string]any) {
		t.Helper()
		if value["values"].([]any)[0] != "immutable" || value["extra"] != nil || value["raw"].(map[string]any)["value"] != "before" || value["raw"].(map[string]any)["html"] != "<x>" {
			t.Fatal("accepted metadata changed with caller memory", value)
		}
	}
	assertFrozen(owned)
	rows := observationEvents(t, reopened)
	if len(rows) != 1 || rows[0].SubjectID != "owned" {
		t.Fatal(rows)
	}
	assertFrozen(rows[0].Data.(map[string]any))
}

func TestObservationCommitConflictIsAtomicAndDoesNotFenceNeighbor(t *testing.T) {
	ev, _ := evidenceFixture(t)
	gate := &ev.DB.EvidenceState().Gate
	gate.Lock()
	var once sync.Once
	unblock := func() { once.Do(gate.Unlock) }
	defer unblock()
	expected := int64(99)
	bad, err := ev.EnqueueObservation(context.Background(), "w", []store.Doc{{Kind: "step_fixture", ID: "missing", Workspace: "w", Expected: &expected, ReadOnly: true}}, observationEvent("must-not-publish"))
	if err != nil {
		t.Fatal(err)
	}
	good, err := ev.EnqueueObservation(context.Background(), "w", []store.Doc{{Kind: "step_fixture", ID: "good", Workspace: "w", Value: map[string]any{"value": "good"}, CreateOnly: true}}, observationEvent("good"))
	if err != nil {
		t.Fatal(err)
	}
	unblock()
	if err := bad.Wait(context.Background()); !errors.Is(err, store.ErrConflict) {
		t.Fatal("failed CAS got a successful receipt", err)
	}
	if err := good.Wait(context.Background()); err != nil || ev.DB.DispatchError() != nil {
		t.Fatal("conflict fenced independent neighbor", err, ev.DB.DispatchError())
	}
	rows := observationEvents(t, ev.DB)
	if len(rows) != 1 || rows[0].SubjectID != "good" {
		t.Fatal("conflict partially published", rows)
	}
}

func TestObservationActualSQLiteFullFencesEveryAcceptedReceipt(t *testing.T) {
	ev, _ := evidenceFixture(t)
	var pages int
	if err := ev.DB.DB.QueryRow("PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatal(err)
	}
	if _, err := ev.DB.DB.Exec(fmt.Sprintf("PRAGMA max_page_count=%d", pages+1)); err != nil {
		t.Fatal(err)
	}
	gate := &ev.DB.EvidenceState().Gate
	gate.Lock()
	var once sync.Once
	unblock := func() { once.Do(gate.Unlock) }
	defer unblock()
	first, err := ev.EnqueueObservation(context.Background(), "w", nil, []store.EventData{{Workspace: "w", Kind: "step.fixture", Data: map[string]any{"value": strings.Repeat("x", 1<<20)}}})
	if err != nil {
		t.Fatal(err)
	}
	second, err := ev.EnqueueObservation(context.Background(), "w", nil, []store.EventData{{Workspace: "w", Kind: "step.fixture", Data: map[string]any{"value": strings.Repeat("y", 1<<20)}}})
	if err != nil {
		t.Fatal(err)
	}
	unblock()
	if err := first.Wait(context.Background()); err == nil {
		t.Fatal("SQLITE_FULL was acknowledged durable")
	}
	if err := second.Wait(context.Background()); err == nil || ev.DB.DispatchError() == nil {
		t.Fatal("storage failure did not fence accepted neighbor", err)
	}
	if receipt, err := ev.EnqueueObservation(context.Background(), "w", nil, observationEvent("later")); err == nil || receipt != nil {
		t.Fatal("fenced publisher admitted another observation", receipt, err)
	}
	if err := ev.Close(context.Background()); err == nil || !ev.publisher.Drained() {
		t.Fatal("failed producer was not drained with failure", err)
	}
	events := observationEvents(t, ev.DB)
	if len(events) != 0 {
		t.Fatal("storage failure fabricated partial metadata", events)
	}
}

var observationSerializerCalls atomic.Int32

type observationSerializer struct{ Value string }

func (o *observationSerializer) MarshalJSON() ([]byte, error) {
	observationSerializerCalls.Add(1)
	return []byte(`{"callback":true}`), nil
}

type observationEmbedded struct{ Value []observationSerializer }

type observationZeroer struct{ Value string }

func (*observationZeroer) IsZero() bool {
	observationSerializerCalls.Add(1)
	return false
}

func TestObservationRefusesCallbacksScopeAndUnreservedSnapshots(t *testing.T) {
	ev, _ := evidenceFixture(t)
	cases := []struct {
		name   string
		docs   []store.Doc
		events []store.EventData
		code   string
	}{
		{name: "empty", code: "EVIDENCE_OBSERVATION_EMPTY"},
		{name: "foreign document", docs: []store.Doc{{Kind: "step_fixture", Workspace: "other"}}, code: "EVIDENCE_STAGE_SCOPE_MISMATCH"},
		{name: "foreign event", events: []store.EventData{{Workspace: "other"}}, code: "EVIDENCE_STAGE_SCOPE_MISMATCH"},
		{name: "blob identity", docs: []store.Doc{{Kind: "evidence", Workspace: "w"}}, code: "EVIDENCE_STAGE_SCOPE_MISMATCH"},
		{name: "workspace mutation", docs: []store.Doc{{Kind: "workspace", Workspace: "w"}}, code: "EVIDENCE_STAGE_SCOPE_MISMATCH"},
		{name: "callback", events: []store.EventData{{Workspace: "w", Data: &observationSerializer{}}}, code: "EVIDENCE_STAGE_CUSTOM_SERIALIZER_REJECTED"},
		{name: "addressable callback", events: []store.EventData{{Workspace: "w", Data: []observationSerializer{{Value: "callback"}}}}, code: "EVIDENCE_STAGE_CUSTOM_SERIALIZER_REJECTED"},
		{name: "zero callback", events: []store.EventData{{Workspace: "w", Data: struct {
			Value observationZeroer `json:"value,omitzero"`
		}{}}}, code: "EVIDENCE_STAGE_CUSTOM_SERIALIZER_REJECTED"},
		{name: "embedded callback", events: []store.EventData{{Workspace: "w", Data: struct{ observationEmbedded }{observationEmbedded{Value: []observationSerializer{{Value: "callback"}}}}}}, code: "EVIDENCE_STAGE_CUSTOM_SERIALIZER_REJECTED"},
		{name: "invalid raw", events: []store.EventData{{Workspace: "w", Data: json.RawMessage(`{`)}}, code: "EVIDENCE_STAGE_INVALID_JSON"},
		{name: "snapshot memory", events: []store.EventData{{Workspace: "w", Data: strings.Repeat("x", 8<<20)}}, code: ErrPublicationCapacity.Error()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			receipt, err := ev.EnqueueObservation(context.Background(), "w", tc.docs, tc.events)
			if err == nil || err.Error() != tc.code || receipt != nil {
				t.Fatal("refused observation obtained a receipt", receipt, err)
			}
			ev.publisher.mu.Lock()
			defer ev.publisher.mu.Unlock()
			if ev.publisher.active != 0 || ev.publisher.bytes != 0 || len(ev.publisher.workspaceBytes) != 0 {
				t.Fatal("refusal retained unowned capacity", ev.publisher.active, ev.publisher.bytes, ev.publisher.workspaceBytes)
			}
		})
	}
	if observationSerializerCalls.Load() != 0 {
		t.Fatal("host callback was invoked", observationSerializerCalls.Load())
	}
}

func TestObservationConcurrentCloseAccountsForEveryAcceptedJob(t *testing.T) {
	ev, _ := evidenceFixture(t)
	gate := &ev.DB.EvidenceState().Gate
	gate.Lock()
	var once sync.Once
	unblock := func() { once.Do(gate.Unlock) }
	defer unblock()
	start := make(chan struct{})
	accepted := make(chan *ObservationReceipt, contracts.MaxEvidencePublishJobs)
	errorsFound := make(chan error, contracts.MaxEvidencePublishJobs)
	var producers sync.WaitGroup
	first := make(chan struct{})
	var firstOnce sync.Once
	for i := 0; i < contracts.MaxEvidencePublishJobs; i++ {
		producers.Add(1)
		go func(i int) {
			defer producers.Done()
			<-start
			receipt, err := ev.EnqueueObservation(context.Background(), "w", nil, observationEvent(fmt.Sprint(i)))
			if err == nil {
				accepted <- receipt
				firstOnce.Do(func() { close(first) })
			} else if receipt != nil || err.Error() != "EVIDENCE_PUBLISHER_CLOSED" {
				errorsFound <- err
			}
		}(i)
	}
	closed := make(chan error, 1)
	go func() {
		<-first
		closed <- ev.Close(context.Background())
	}()
	close(start)
	producers.Wait()
	close(accepted)
	close(errorsFound)
	for err := range errorsFound {
		t.Error("unexpected close/admission outcome", err)
	}
	unblock()
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	count := 0
	for receipt := range accepted {
		count++
		if err := receipt.Wait(context.Background()); err != nil {
			t.Fatal("accepted job lost in concurrent Close", err)
		}
	}
	rows := observationEvents(t, ev.DB)
	if count == 0 || len(rows) != count {
		t.Fatal("Close did not account for all accepted jobs", len(rows), count)
	}
}

func TestObservationLegalJSONShapesHaveOwnedWrapperBudgetAndRealReceipts(t *testing.T) {
	ev, _ := evidenceFixture(t)
	cases := []struct {
		name  string
		value any
	}{
		{"nil", nil},
		{"nil map", map[string]any(nil)},
		{"nil slice", []string(nil)},
		{"nil pointer", (*int)(nil)},
		{"nil raw", json.RawMessage(nil)},
		{"nil raw pointer", (*json.RawMessage)(nil)},
		{"false", false},
		{"true", true},
		{"empty string", ""},
		{"empty map", map[string]any{}},
		{"empty slice", []string{}},
		{"minimum integer", int64(-9223372036854775808)},
		{"maximum unsigned", uint64(18446744073709551615)},
		{"maximum float", 1.7976931348623157e+308},
		{"JSON number", json.Number("-123.456")},
		{"raw HTML", json.RawMessage(`{"html":"<x>"}`)},
	}
	gate := &ev.DB.EvidenceState().Gate
	gate.Lock()
	var once sync.Once
	unblock := func() { once.Do(gate.Unlock) }
	defer unblock()
	type owned struct {
		receipt *ObservationReceipt
		id      string
		doc     []byte
		event   []byte
	}
	accepted := []owned{}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := fmt.Sprintf("shape-%02d", i)
			doc, err := json.Marshal(tc.value)
			if err != nil {
				t.Fatal(err)
			}
			event := doc
			if tc.value == nil {
				event = []byte(`{}`) // the existing Store nil-event convention
			}
			receipt, err := ev.EnqueueObservation(context.Background(), "w", []store.Doc{{Kind: "step_fixture", ID: id, Workspace: "w", CreateOnly: true, Value: tc.value}}, []store.EventData{{Kind: "step.fixture", Subject: id, Workspace: "w", Data: tc.value}})
			if err != nil {
				t.Fatal("legal JSON metadata was refused", err)
			}
			accepted = append(accepted, owned{receipt: receipt, id: id, doc: doc, event: event})
		})
	}
	unblock()
	for _, value := range accepted {
		if err := value.receipt.Wait(context.Background()); err != nil {
			t.Fatal(value.id, err)
		}
		var doc, event []byte
		if err := ev.DB.DB.QueryRow("SELECT body FROM docs WHERE kind='step_fixture' AND id=? AND workspace='w'", value.id).Scan(&doc); err != nil {
			t.Fatal(err)
		}
		if err := ev.DB.DB.QueryRow("SELECT body FROM events WHERE kind='step.fixture' AND subject=? AND workspace='w'", value.id).Scan(&event); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(doc, value.doc) || !bytes.Equal(event, value.event) {
			t.Fatal("snapshot changed JSON semantics", value.id, string(doc), string(event), string(value.doc), string(value.event))
		}
	}
}
