package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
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

func TestAcceptedPublicationCancellationWaitsForReceiptAndCloseReportsPending(t *testing.T) {
	ev, _ := evidenceFixture(t)
	entered, proceed := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(proceed) }) }
	defer unblock()
	build := func([]contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
		close(entered)
		<-proceed
		return nil, nil, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, release, err := ev.PutStagePinned(ctx, "w", []StageWrite{{Kind: "response_body", Body: []byte("accepted but not published")}}, build)
		if release != nil {
			release()
		}
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("publication did not reach preparation")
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
		t.Fatal("missing actual rejection", err)
	}
	if err := ev.Close(context.Background()); err != nil || !ev.publisher.Drained() {
		t.Fatal(err)
	}
	rows, err := ev.DB.List(context.Background(), "evidence", "w")
	if err != nil || len(rows) != 0 {
		t.Fatal("cancelled stage published evidence", len(rows), err)
	}
	if _, _, err = ev.PutPinned(context.Background(), "w", "response_body", nil); err == nil {
		t.Fatal("closed publisher admitted new work")
	}
}

func TestStoreCloseDrainsItsSharedPublisherBeforeClosingDatabase(t *testing.T) {
	ev, _ := evidenceFixture(t)
	second, err := New(ev.DB)
	if err != nil || second.publisher != ev.publisher {
		t.Fatal("facades do not share publisher", err)
	}
	entered, proceed := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(proceed) }) }
	defer unblock()
	build := func([]contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
		close(entered)
		<-proceed
		return nil, nil, nil
	}
	result := make(chan error, 1)
	go func() {
		_, release, err := second.PutStagePinned(context.Background(), "w", []StageWrite{{Kind: "response_body", Body: []byte("accepted before Store.Close")}}, build)
		if release != nil {
			release()
		}
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("preparation barrier not reached")
	}
	closed := make(chan error, 1)
	go func() { closed <- ev.DB.Close() }()
	select {
	case err := <-closed:
		t.Fatal("Store.Close skipped producer", err)
	case <-time.After(20 * time.Millisecond):
	}
	var workspace contracts.Workspace
	if _, err := ev.DB.Get(context.Background(), "workspace", "w", &workspace); err != nil {
		t.Fatal("database closed before drain", err)
	}
	unblock()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if err := <-closed; err != nil || !ev.publisher.Drained() {
		t.Fatal(err)
	}
}

func TestConcurrentStagesKeepSharedObjectWhenOneMetadataGuardFails(t *testing.T) {
	ev, _ := evidenceFixture(t)
	ctx := context.Background()
	body := []byte("shared immutable public object")
	missing := int64(1)
	buildBad := func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
		return []store.Doc{{Kind: "missing", ID: "absent", Workspace: "w", Expected: &missing, ReadOnly: true}}, nil, nil
	}
	type receipt struct {
		items   []contracts.EvidenceItem
		release func()
		err     error
	}
	bad, good := make(chan receipt, 1), make(chan receipt, 1)
	go func() {
		items, release, err := ev.PutStagePinned(ctx, "w", []StageWrite{{Kind: "author_note", Body: body}}, buildBad)
		bad <- receipt{items, release, err}
	}()
	go func() {
		items, release, err := ev.PutStagePinned(ctx, "w", []StageWrite{{Kind: "author_note", Body: body}}, nil)
		good <- receipt{items, release, err}
	}()
	a, b := <-bad, <-good
	if !errors.Is(a.err, store.ErrConflict) || a.release != nil || b.err != nil || len(b.items) != 1 {
		t.Fatal(a.err, b.err)
	}
	defer b.release()
	data, _, err := readTest(t, ev, ctx, b.items[0].EvidenceID, "w")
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
			ev, _ := evidenceFixture(t)
			ctx := context.Background()
			if err := ev.DB.Put(ctx, "flow", "foreign-flow", "other-project", map[string]any{"value": "owner"}); err != nil {
				t.Fatal(err)
			}
			var owner map[string]any
			revision, err := ev.DB.Get(ctx, "flow", "foreign-flow", &owner)
			if err != nil {
				t.Fatal(err)
			}
			build := func([]contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
				doc := store.Doc{Kind: "flow", ID: "foreign-flow", Workspace: "w", Value: map[string]any{"value": "collision"}}
				if useExpected {
					doc.Expected = &revision
				}
				return []store.Doc{doc}, []store.EventData{{Workspace: "w", Kind: "must-not-notify"}}, nil
			}
			writes := []StageWrite{{Kind: "author_note", Body: []byte("not-owned-by-other-project")}}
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
	ev, _ := evidenceFixture(t)
	ctx := context.Background()
	build := func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
		return []store.Doc{{Kind: "flow", ID: "stage-flow", Workspace: "w", Value: map[string]any{"bodyRef": items[0].EvidenceID, "lifecycle": "closed"}}}, []store.EventData{{Workspace: "w", Kind: "flow.updated", Subject: "stage-flow"}}, nil
	}
	items, release, err := ev.PutStagePinned(ctx, "w", []StageWrite{{Kind: "response_body", Body: []byte("raw")}}, build)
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
	if _, _, err = readTest(t, ev, ctx, items[0].EvidenceID, "w"); err != nil {
		t.Fatal("committed stage lacked its atomic pin", err)
	}
	release()
	if err = ev.Collect(ctx, "w", time.Now().Add(8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
}

func TestActualSQLiteFullNeverPublishesAndFencesLaterJobs(t *testing.T) {
	ev, _ := evidenceFixture(t)
	ctx := context.Background()
	var pages int
	if err := ev.DB.DB.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatal(err)
	}
	if _, err := ev.DB.DB.ExecContext(ctx, fmt.Sprintf("PRAGMA max_page_count=%d", pages+1)); err != nil {
		t.Fatal(err)
	}
	_, release, err := ev.PutPinned(ctx, "w", "response_body", []byte(strings.Repeat("x", 1<<20)))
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
	if _, _, err = ev.PutPinned(ctx, "w", "response_body", []byte("later")); err == nil {
		t.Fatal("storage fence bypassed")
	}
}

func TestPendingUniqueQuotaAndMemoryBudgetsAreBounded(t *testing.T) {
	ev, w := evidenceFixture(t)
	ctx := context.Background()
	w.Evidence = map[string]any{"maxBytes": "1048576"}
	if err := ev.DB.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	body := []byte(strings.Repeat("x", 1<<20))
	results := make(chan error, 2)
	releases := make(chan func(), 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, release, err := ev.PutPinned(ctx, "w", "author_note", body)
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
	if _, _, err = ev.PutPinned(ctx, "w", "response_body", make([]byte, contracts.MaxWorkspaceEvidencePublishMemoryBytes+1)); err == nil {
		t.Fatal("unbounded memory publication admitted")
	}
}

func TestStageEightWritesAreCompleteAndNinthIsRejectedWithoutTruncation(t *testing.T) {
	ev, _ := evidenceFixture(t)
	ctx := context.Background()
	writes := []StageWrite{}
	for i := 0; i < contracts.MaxEvidenceStageWrites; i++ {
		writes = append(writes, StageWrite{Kind: "author_note", Body: []byte(fmt.Sprintf("stage item %d", i))})
	}
	items, release, err := ev.PutStagePinned(ctx, "w", writes, nil)
	if err != nil || len(items) != contracts.MaxEvidenceStageWrites {
		t.Fatal(len(items), err)
	}
	defer release()
	for i, item := range items {
		data, _, err := readTest(t, ev, ctx, item.EvidenceID, "w")
		if err != nil || string(data) != fmt.Sprintf("stage item %d", i) {
			t.Fatal("stage silently omitted a write", i, err)
		}
	}
	writes = append(writes, StageWrite{Kind: "author_note", Body: []byte("ninth")})
	if _, release, err := ev.PutStagePinned(ctx, "w", writes, nil); err == nil || release != nil {
		t.Fatal("oversized stage partially published", err)
	}
	rows, err := ev.DB.List(ctx, "evidence", "w")
	if err != nil || len(rows) != contracts.MaxEvidenceStageWrites {
		t.Fatal("rejected stage changed evidence count", len(rows), err)
	}
}

func TestStageBuilderCannotForgeEvidenceOrRetainUnboundedMetadata(t *testing.T) {
	for _, mode := range []string{"evidence", "evidence_capture", "workspace", "oversized", "cycle", "nan", "invalid-json", "invalid-number", "invalid-map"} {
		t.Run(mode, func(t *testing.T) {
			ev, _ := evidenceFixture(t)
			ctx := context.Background()
			build := func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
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
			if _, release, err := ev.PutStagePinned(ctx, "w", []StageWrite{{Kind: "response_body", Body: []byte("owned")}}, build); err == nil || release != nil {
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
	// Publication accounts for retained source and driver copies together.
	body := make([]byte, contracts.MaxWorkspaceEvidencePublishMemoryBytes/2)
	if _, err := publicationBudget([]publicationWrite{{StageWrite: StageWrite{Body: body}}}); !errors.Is(err, ErrPublicationCapacity) {
		t.Fatal("input plus prepared output exceeded the workspace budget without a capacity refusal", err)
	}
}

func TestPublicationCapacityCountsStagesIndependentlyOfEightWrites(t *testing.T) {
	ev, _ := evidenceFixture(t)
	ctx := context.Background()
	writes := make([]StageWrite, contracts.MaxEvidenceStageWrites)
	for i := range writes {
		writes[i] = StageWrite{Kind: "author_note", Body: []byte(fmt.Sprintf("capacity-item-%d", i))}
	}
	unblock := make(chan struct{})
	var once sync.Once
	releaseBuilders := func() { once.Do(func() { close(unblock) }) }
	defer releaseBuilders()
	build := func([]contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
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
	extra := make(chan error, 1)
	go func() {
		_, release, err := ev.PutStagePinned(ctx, "w", writes, build)
		if release != nil {
			release()
		}
		extra <- err
	}()
	waitPublicationCounts(t, ev.publisher, contracts.MaxEvidencePublishJobs, 1)
	releaseBuilders()
	for i := 0; i < contracts.MaxEvidencePublishJobs; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if err := publicationResult(t, extra); err != nil {
		t.Fatal("bounded waiting stage failed after capacity release", err)
	}
	rows, err := ev.DB.List(ctx, "evidence", "w")
	if err != nil || len(rows) != (contracts.MaxEvidencePublishJobs+1)*contracts.MaxEvidenceStageWrites {
		t.Fatal("bounded queue lost committed evidence", len(rows), err)
	}
}
