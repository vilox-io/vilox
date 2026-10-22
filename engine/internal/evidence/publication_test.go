package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

type publicationBlockingKeys struct {
	privacy.KeyStore
	mu      sync.Mutex
	reads   int
	blockAt int
	entered chan struct{}
	release chan struct{}
}

func (k *publicationBlockingKeys) Get(name string) ([]byte, error) {
	k.mu.Lock()
	blocked := false
	if name == "workspace/w" {
		k.reads++
		blocked = k.reads == k.blockAt
	}
	k.mu.Unlock()
	if blocked {
		close(k.entered)
		<-k.release
	}
	return k.KeyStore.Get(name)
}

func TestAcceptedPublicationCancellationWaitsForReceiptAndCloseReportsPending(t *testing.T) {
	ev, _, keys := policyStore(t)
	hook := &publicationBlockingKeys{KeyStore: keys, blockAt: 2, entered: make(chan struct{}), release: make(chan struct{})}
	var unblockOnce sync.Once
	unblock := func() { unblockOnce.Do(func() { close(hook.release) }) }
	defer unblock()
	ev.Privacy = privacy.New(hook)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, release, err := ev.PutPinned(ctx, "w", "response_body", []byte("accepted but not published"), true, "unmasked")
		if release != nil {
			release()
		}
		result <- err
	}()
	select {
	case <-hook.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("publication did not reach accepted preparation")
	}
	cancel()
	select {
	case err := <-result:
		t.Fatal("cancel released a live producer", err)
	default:
	}
	closeCtx, closeCancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer closeCancel()
	if err := ev.Close(closeCtx); err == nil || ev.publisher.Drained() {
		t.Fatal("blocked producer was called drained", err)
	}
	unblock()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled prepublication did not return its actual rejection", err)
	}
	if err := ev.Close(context.Background()); err != nil || !ev.publisher.Drained() {
		t.Fatal(err)
	}
	rows, err := ev.DB.List(context.Background(), "evidence", "w")
	if err != nil || len(rows) != 0 {
		t.Fatal("cancelled stage fabricated available evidence", len(rows), err)
	}
	if _, _, err = ev.PutPinned(context.Background(), "w", "response_body", nil, true, "unmasked"); err == nil {
		t.Fatal("closed publisher admitted new work")
	}
}

func TestStoreCloseDrainsItsSharedPublisherBeforeClosingDatabase(t *testing.T) {
	ev, _, keys := policyStore(t)
	hook := &publicationBlockingKeys{KeyStore: keys, blockAt: 2, entered: make(chan struct{}), release: make(chan struct{})}
	ev.Privacy = privacy.New(hook)
	second, err := New(ev.DB, ev.Privacy)
	if err != nil || second.publisher != ev.publisher {
		t.Fatal("facades did not share one publication lifecycle", err)
	}
	var unblockOnce sync.Once
	unblock := func() { unblockOnce.Do(func() { close(hook.release) }) }
	defer unblock()
	result := make(chan error, 1)
	go func() {
		_, release, err := second.PutPinned(context.Background(), "w", "response_body", []byte("accepted before Store.Close"), true, "unmasked")
		if release != nil {
			release()
		}
		result <- err
	}()
	select {
	case <-hook.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("accepted preparation never reached the owned barrier")
	}
	closed := make(chan error, 1)
	go func() { closed <- ev.DB.Close() }()
	select {
	case err := <-closed:
		t.Fatal("Store.Close skipped a live accepted producer", err)
	case <-time.After(20 * time.Millisecond):
	}
	var workspace contracts.Workspace
	if _, err := ev.DB.Get(context.Background(), "workspace", "w", &workspace); err != nil {
		t.Fatal("database closed before producer drain", err)
	}
	unblock()
	if err := <-result; err != nil {
		t.Fatal("accepted pre-close job lost its actual receipt", err)
	}
	if err := <-closed; err != nil || !ev.publisher.Drained() {
		t.Fatal("store did not complete the shared drain", err)
	}
}

func TestConcurrentStagesKeepSharedObjectWhenOneMetadataGuardFails(t *testing.T) {
	ev, _, _ := policyStore(t)
	ctx := context.Background()
	body := []byte("shared immutable public object")
	missing := int64(1)
	buildBad := func(items []contracts.EvidenceItem, pc *privacy.Context) ([]store.Doc, []store.EventData, error) {
		return []store.Doc{{Kind: "missing", ID: "absent", Workspace: "w", Expected: &missing, ReadOnly: true}}, nil, nil
	}
	type receipt struct {
		items   []contracts.EvidenceItem
		release func()
		err     error
	}
	bad, good := make(chan receipt, 1), make(chan receipt, 1)
	go func() {
		items, release, err := ev.PutStagePinned(ctx, "w", []StageWrite{{Kind: "author_note", Body: body, Mask: "masked"}}, buildBad)
		bad <- receipt{items, release, err}
	}()
	go func() {
		items, release, err := ev.PutStagePinned(ctx, "w", []StageWrite{{Kind: "author_note", Body: body, Mask: "masked"}}, nil)
		good <- receipt{items, release, err}
	}()
	a, b := <-bad, <-good
	if !errors.Is(a.err, store.ErrConflict) || a.release != nil || b.err != nil || len(b.items) != 1 {
		t.Fatal(a.err, b.err)
	}
	defer b.release()
	data, _, err := readTest(t, ev, ctx, b.items[0].EvidenceID, "w", "reader", false)
	if err != nil || string(data) != string(body) {
		t.Fatal("failed stage unlinked another publisher's object", string(data), err)
	}
	usage, err := ev.DB.EvidenceUsage(ctx, "w")
	if err != nil || usage != int64(len(body)) || ev.DB.DispatchError() != nil {
		t.Fatal(usage, err, ev.DB.DispatchError())
	}
}

func TestStageBuilderCrossWorkspaceCollisionPublishesNothingAndDoesNotPoisonNeighbor(t *testing.T) {
	for _, useExpected := range []bool{false, true} {
		t.Run(fmt.Sprintf("expected=%t", useExpected), func(t *testing.T) {
			ev, _, _ := policyStore(t)
			ctx := context.Background()
			if err := ev.DB.Put(ctx, "flow", "foreign-flow", "other-project", map[string]any{"value": "owner"}); err != nil {
				t.Fatal(err)
			}
			var owner map[string]any
			revision, err := ev.DB.Get(ctx, "flow", "foreign-flow", &owner)
			if err != nil {
				t.Fatal(err)
			}
			build := func([]contracts.EvidenceItem, *privacy.Context) ([]store.Doc, []store.EventData, error) {
				doc := store.Doc{Kind: "flow", ID: "foreign-flow", Workspace: "w", Value: map[string]any{"value": "collision"}}
				if useExpected {
					doc.Expected = &revision
				}
				return []store.Doc{doc}, []store.EventData{{Workspace: "w", Kind: "must-not-notify"}}, nil
			}
			writes := []StageWrite{{Kind: "author_note", Body: []byte("not-owned-by-other-project"), Mask: "masked"}}
			if items, release, err := ev.PutStagePinned(ctx, "w", writes, build); !errors.Is(err, store.ErrConflict) || len(items) != 0 || release != nil {
				t.Fatal("scope collision got a partial success receipt", items, err)
			}
			rows, err := ev.DB.List(ctx, "evidence", "w")
			if err != nil || len(rows) != 0 || ev.DB.DispatchError() != nil {
				t.Fatal("rejected parent stage leaked evidence or fenced neighbors", len(rows), err, ev.DB.DispatchError())
			}
			if _, err := ev.DB.GetInWorkspace(ctx, "flow", "foreign-flow", "other-project", &owner); err != nil || owner["value"] != "owner" {
				t.Fatal(owner, err)
			}
			items, release, err := ev.PutStagePinned(ctx, "w", writes, nil)
			if err != nil || len(items) != 1 {
				t.Fatal("independent neighbor could not commit", items, err)
			}
			release()
		})
	}
}

func TestStagePublishesParentAndEvidenceAtomicallyAndPinsAfterCommit(t *testing.T) {
	ev, _, _ := policyStore(t)
	ctx := context.Background()
	build := func(items []contracts.EvidenceItem, pc *privacy.Context) ([]store.Doc, []store.EventData, error) {
		return []store.Doc{{Kind: "flow", ID: "stage-flow", Workspace: "w", Value: map[string]any{"bodyRef": items[0].EvidenceID, "lifecycle": "closed"}}}, []store.EventData{{Workspace: "w", Kind: "flow.updated", Subject: "stage-flow"}}, nil
	}
	items, release, err := ev.PutStagePinned(ctx, "w", []StageWrite{{Kind: "response_body", Body: []byte("raw"), Sensitive: true, Mask: "unmasked"}}, build)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var flow map[string]any
	if _, err = ev.DB.Get(ctx, "flow", "stage-flow", &flow); err != nil || flow["bodyRef"] != items[0].EvidenceID {
		t.Fatal(flow, err)
	}
	if err = ev.Collect(ctx, "w", time.Now().Add(8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err = readTest(t, ev, ctx, items[0].EvidenceID, "w", "reader", true); err != nil {
		t.Fatal("committed stage lacked its atomic pin", err)
	}
	release()
	if err = ev.Collect(ctx, "w", time.Now().Add(8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
}

func TestActualSQLiteFullNeverPublishesAndFencesLaterJobs(t *testing.T) {
	ev, _, _ := policyStore(t)
	ctx := context.Background()
	var pages int
	if err := ev.DB.DB.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatal(err)
	}
	if _, err := ev.DB.DB.ExecContext(ctx, fmt.Sprintf("PRAGMA max_page_count=%d", pages+1)); err != nil {
		t.Fatal(err)
	}
	_, release, err := ev.PutPinned(ctx, "w", "response_body", []byte(strings.Repeat("x", 1<<20)), true, "unmasked")
	if err == nil || release != nil || ev.DB.DispatchError() == nil {
		t.Fatal("actual SQLITE_FULL got a success receipt", err)
	}
	rows, err := ev.DB.List(ctx, "evidence", "w")
	if err != nil || len(rows) != 0 {
		t.Fatal(len(rows), err)
	}
	var objects int
	if err = ev.DB.DB.QueryRowContext(ctx, "SELECT count(*) FROM evidence_objects").Scan(&objects); err != nil || objects != 0 {
		t.Fatal(objects, err)
	}
	if _, _, err = ev.PutPinned(ctx, "w", "response_body", []byte("later"), true, "unmasked"); err == nil {
		t.Fatal("storage fence bypassed")
	}
}

func TestPendingUniqueQuotaAndMemoryBudgetsAreBounded(t *testing.T) {
	ev, w, _ := policyStore(t)
	ctx := context.Background()
	w.Privacy = map[string]any{"maxBytes": "1048576"}
	if err := ev.DB.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	body := []byte(strings.Repeat("x", 1<<20))
	results := make(chan error, 2)
	releases := make(chan func(), 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, release, err := ev.PutPinned(ctx, "w", "author_note", body, false, "masked")
			if release != nil {
				releases <- release
			}
			results <- err
		}()
	}
	for i := 0; i < 2; i++ {
		if err := <-results; err != nil {
			t.Fatal("pending identical hash charged twice", err)
		}
	}
	close(releases)
	for release := range releases {
		defer release()
	}
	usage, err := ev.DB.EvidenceUsage(ctx, "w")
	if err != nil || usage != 1<<20 {
		t.Fatal(usage, err)
	}
	state := ev.DB.EvidenceState()
	state.Gate.Lock()
	pending := len(state.PendingObjects) + len(state.PendingWorkspaceObjects)
	state.Gate.Unlock()
	if pending != 0 {
		t.Fatal("terminal producer left pending quota", pending)
	}
	if _, _, err = ev.PutPinned(ctx, "w", "response_body", make([]byte, contracts.MaxWorkspaceEvidencePublishMemoryBytes+1), true, "unmasked"); err == nil {
		t.Fatal("unbounded memory publication admitted")
	}
}

func TestStageEightWritesAreCompleteAndNinthIsRejectedWithoutTruncation(t *testing.T) {
	ev, _, _ := policyStore(t)
	ctx := context.Background()
	writes := []StageWrite{}
	for i := 0; i < contracts.MaxEvidenceStageWrites; i++ {
		writes = append(writes, StageWrite{Kind: "author_note", Body: []byte(fmt.Sprintf("stage item %d", i)), Mask: "masked"})
	}
	items, release, err := ev.PutStagePinned(ctx, "w", writes, nil)
	if err != nil || len(items) != contracts.MaxEvidenceStageWrites {
		t.Fatal(len(items), err)
	}
	defer release()
	for i, item := range items {
		data, _, err := readTest(t, ev, ctx, item.EvidenceID, "w", "reader", false)
		if err != nil || string(data) != fmt.Sprintf("stage item %d", i) {
			t.Fatal("stage silently omitted a write", i, err)
		}
	}
	writes = append(writes, StageWrite{Kind: "author_note", Body: []byte("ninth"), Mask: "masked"})
	if _, release, err := ev.PutStagePinned(ctx, "w", writes, nil); err == nil || release != nil {
		t.Fatal("oversized stage partially published", err)
	}
	rows, err := ev.DB.List(ctx, "evidence", "w")
	if err != nil || len(rows) != contracts.MaxEvidenceStageWrites {
		t.Fatal("rejected stage changed evidence count", len(rows), err)
	}
}

func TestStageBuilderCannotForgeEvidenceOrRetainUnboundedMetadata(t *testing.T) {
	for _, mode := range []string{"evidence", "evidence_policy", "workspace", "oversized", "cycle", "nan", "invalid-json", "invalid-number", "invalid-map"} {
		t.Run(mode, func(t *testing.T) {
			ev, _, _ := policyStore(t)
			ctx := context.Background()
			build := func(items []contracts.EvidenceItem, pc *privacy.Context) ([]store.Doc, []store.EventData, error) {
				kind := mode
				var value any = map[string]any{"madeBy": "builder"}
				if mode == "oversized" {
					kind = "flow"
					value = map[string]any{"oversized": strings.Repeat("x", contracts.MaxWorkspaceEvidencePublishMemoryBytes/6+1)}
				}
				if mode == "cycle" {
					kind = "flow"
					cycle := map[string]any{}
					cycle["cycle"] = cycle
					value = cycle
				}
				switch mode {
				case "nan":
					kind, value = "flow", math.NaN()
				case "invalid-json":
					kind, value = "flow", json.RawMessage(`{"broken":`)
				case "invalid-number":
					kind, value = "flow", json.Number("1 ")
				case "invalid-map":
					kind, value = "flow", map[bool]string{true: "unsupported JSON key"}
				}
				return []store.Doc{{Kind: kind, ID: "forged", Workspace: "w", Value: value}}, nil, nil
			}
			if _, release, err := ev.PutStagePinned(ctx, "w", []StageWrite{{Kind: "response_body", Body: []byte("owned"), Sensitive: true, Mask: "unmasked"}}, build); err == nil || release != nil {
				t.Fatal("unsafe stage builder was published", err)
			}
			for _, kind := range []string{"evidence", "flow"} {
				rows, err := ev.DB.List(ctx, kind, "w")
				if err != nil || len(rows) != 0 {
					t.Fatal(kind, len(rows), err)
				}
			}
			if ev.DB.DispatchError() != nil {
				t.Fatal("preparation rejection poisoned unrelated publishers", ev.DB.DispatchError())
			}
		})
	}
}

func TestPublicationMemoryCountsRetainedInputAndPreparedOutput(t *testing.T) {
	// Sensitive publication keeps the accepted input alive while the AEAD
	// output is prepared; neither half may disappear from the same budget.
	body := make([]byte, contracts.MaxWorkspaceEvidencePublishMemoryBytes/2)
	if _, err := publicationBudget([]publicationWrite{{StageWrite: StageWrite{Body: body, Sensitive: true}}}); err == nil {
		t.Fatal("input plus encrypted output exceeded the workspace budget")
	}
}

func TestPublicationCapacityCountsStagesIndependentlyOfEightWrites(t *testing.T) {
	ev, _, _ := policyStore(t)
	ctx := context.Background()
	writes := make([]StageWrite, contracts.MaxEvidenceStageWrites)
	for i := range writes {
		writes[i] = StageWrite{Kind: "author_note", Body: []byte(fmt.Sprintf("capacity-item-%d", i)), Mask: "masked"}
	}
	unblock := make(chan struct{})
	var once sync.Once
	releaseBuilders := func() { once.Do(func() { close(unblock) }) }
	defer releaseBuilders()
	build := func([]contracts.EvidenceItem, *privacy.Context) ([]store.Doc, []store.EventData, error) {
		<-unblock
		return nil, nil, nil
	}
	results := make(chan error, contracts.MaxEvidencePublishJobs)
	for i := 0; i < contracts.MaxEvidencePublishJobs; i++ {
		go func() {
			items, release, err := ev.PutStagePinned(ctx, "w", writes, build)
			if err == nil && len(items) != len(writes) {
				err = errors.New("stage lost an item")
			}
			if release != nil {
				release()
			}
			results <- err
		}()
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		ev.publisher.mu.Lock()
		active := ev.publisher.active
		ev.publisher.mu.Unlock()
		if active == contracts.MaxEvidencePublishJobs {
			break
		}
		select {
		case err := <-results:
			t.Fatal("stage limit was spent as individual writes", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("accepted stages did not fill bounded queue", active)
		}
		time.Sleep(time.Millisecond)
	}
	if _, _, err := ev.PutStagePinned(ctx, "w", writes, build); err == nil {
		t.Fatal("publisher admitted a sixty-fifth active stage")
	}
	releaseBuilders()
	for i := 0; i < contracts.MaxEvidencePublishJobs; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	rows, err := ev.DB.List(ctx, "evidence", "w")
	if err != nil || len(rows) != contracts.MaxEvidencePublishJobs*contracts.MaxEvidenceStageWrites {
		t.Fatal("bounded queue lost committed evidence", len(rows), err)
	}
}
