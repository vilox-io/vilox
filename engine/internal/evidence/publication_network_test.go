package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func initialNetworkFixture(t *testing.T, ev *Store) store.InitialNetworkFlow {
	t.Helper()
	ctx := context.Background()
	head, err := ev.DB.EnsureMockState(ctx, contracts.NetworkMockState{StateRef: "state", WorkspaceID: "w", Scope: "binding", RuleRevision: "rules", ProgramHash: "program", OriginBindingID: "binding", OriginSessionID: "session", RuleID: "rule"})
	if err != nil {
		t.Fatal(err)
	}
	pin := contracts.NetworkMockStatePin{RuleID: "rule", StateRef: head.StateRef, Generation: head.HeadGeneration, ProgramHash: head.ProgramHash}
	if err = ev.DB.Put(ctx, "binding", "binding", "w", contracts.Binding{BindingID: "binding", SessionID: "session", RuleRevision: "rules", State: "active", Ready: true, MockStates: []contracts.NetworkMockStatePin{pin}}); err != nil {
		t.Fatal(err)
	}
	return store.InitialNetworkFlow{Flow: contracts.Flow{FlowID: "flow", BindingID: "binding", SessionID: "session", Generation: "1", Method: "GET", URL: "http://fixture.invalid/", SourceLevel: "L4", At: store.Now(), Lifecycle: "open", Incomplete: true, RuleID: "rule", RuleRevision: "rules"}, Mock: &store.MockAllocation{Workspace: "w", FlowID: "flow", BindingID: "binding", RuleRevision: "rules", Pin: pin, Counts: []int64{1}, Exhaustion: "failClosed"}}
}

func TestInitialNetworkPublicationAtomicallyPinsExchangeAndDecision(t *testing.T) {
	ev, _ := evidenceFixture(t)
	start := initialNetworkFixture(t, ev)
	ctx := context.Background()
	exchange := []byte(`{"original":"exchange"}`)
	receipt, release, err := ev.PutNetworkFlowStartPinned(ctx, "w", start, exchange)
	if err != nil {
		t.Fatal(err)
	}
	flow := receipt.Flow
	defer release()
	if flow.MockState == nil || flow.MockState.Ordinal != "1" || len(flow.ExchangeRef) != 35 {
		t.Fatal(flow)
	}
	body, item, err := readTest(t, ev, ctx, flow.ExchangeRef, "w")
	if err != nil || string(body) != string(exchange) || item.Kind != "network_exchange" {
		t.Fatal(string(body), item, err)
	}
	var original contracts.Flow
	if _, err = ev.DB.Get(ctx, "flow", flow.FlowID, &original); err != nil || *original.MockState != *flow.MockState || original.ExchangeRef != flow.ExchangeRef {
		t.Fatal(original, err)
	}
	if _, _, err = ev.PutNetworkFlowStartPinned(ctx, "w", start, exchange); !errors.Is(err, store.ErrConflict) {
		t.Fatal("duplicate initial publication accepted", err)
	}
	docs, err := ev.DB.List(ctx, "evidence", "w")
	if err != nil || len(docs) != 1 {
		t.Fatal("duplicate stage created evidence", len(docs), err)
	}
}

func TestInitialNetworkPublicationValidationAndBudgetFailBeforeAllocation(t *testing.T) {
	for _, mode := range []string{"invalid-flow", "metadata-budget", "oversized-program"} {
		t.Run(mode, func(t *testing.T) {
			ev, _ := evidenceFixture(t)
			start := initialNetworkFixture(t, ev)
			if mode == "invalid-flow" {
				start.Flow.Lifecycle = "invalid"
			} else if mode == "oversized-program" {
				start.Mock.Counts = make([]int64, 129)
			} else {
				start.Flow.RequestHeaders = map[string]string{"large": strings.Repeat("x", contracts.MaxWorkspaceEvidencePublishMemoryBytes/6+1)}
			}
			if _, release, err := ev.PutNetworkFlowStartPinned(context.Background(), "w", start, []byte("exchange")); err == nil || release != nil {
				t.Fatal("invalid publication accepted", err)
			}
			view, err := ev.DB.MockState(context.Background(), "w", "state", "1")
			if err != nil || view.Generation.Allocated != "0" {
				t.Fatal(view, err)
			}
			rows, err := ev.DB.List(context.Background(), "evidence", "w")
			if err != nil || len(rows) != 0 {
				t.Fatal(len(rows), err)
			}
			waitPublicationCounts(t, ev.publisher, 0, 0)
		})
	}
}

func TestInitialNetworkPublicationWaitingUsesSameBudgetAndCancellation(t *testing.T) {
	ev, _ := evidenceFixture(t)
	start := initialNetworkFixture(t, ev)
	unblock, accepted := fillPublicationSlots(t, ev)
	defer unblock()
	ev.publisher.mu.Lock()
	before := ev.publisher.bytes
	ev.publisher.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, release, err := ev.PutNetworkFlowStartPinned(ctx, "w", start, []byte("exchange"))
		if release != nil {
			release()
		}
		done <- err
	}()
	waitPublicationCounts(t, ev.publisher, contracts.MaxEvidencePublishJobs, 1)
	typed, err := initialNetworkFlowBudget(&start)
	if err != nil {
		t.Fatal(err)
	}
	exchange, err := publicationBudget([]publicationWrite{{StageWrite: StageWrite{Kind: "network_exchange", Body: []byte("exchange")}}})
	if err != nil {
		t.Fatal(err)
	}
	ev.publisher.mu.Lock()
	reserved := ev.publisher.bytes
	ev.publisher.mu.Unlock()
	if reserved != before+typed+exchange {
		t.Fatal("typed state escaped admission budget", reserved, before, typed, exchange)
	}
	cancel()
	if err = publicationResult(t, done); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	view, err := ev.DB.MockState(context.Background(), "w", "state", "1")
	if err != nil || view.Generation.Allocated != "0" {
		t.Fatal(view, err)
	}
	unblock()
	for range contracts.MaxEvidencePublishJobs {
		if err = publicationResult(t, accepted); err != nil {
			t.Fatal(err)
		}
	}
	waitPublicationCounts(t, ev.publisher, 0, 0)
}

func TestInitialNetworkPublicationAcceptedCommitWaitsDespiteCancelAndClose(t *testing.T) {
	ev, _ := evidenceFixture(t)
	start := initialNetworkFixture(t, ev)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tx, err := ev.DB.DB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	waits := ev.DB.DB.Stats().WaitCount
	done := make(chan error, 1)
	go func() {
		receipt, release, err := ev.PutNetworkFlowStartPinned(ctx, "w", start, []byte("exchange"))
		flow := receipt.Flow
		if release != nil {
			release()
		}
		if err == nil && flow.MockState == nil {
			err = errors.New("commit lost decision")
		}
		done <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for ev.DB.DB.Stats().WaitCount == waits {
		if time.Now().After(deadline) {
			t.Fatal("commit did not wait for real writer")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		t.Fatal("accepted producer returned before commit receipt", err)
	default:
	}
	closeCtx, closeCancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer closeCancel()
	if err = ev.Close(closeCtx); err == nil || ev.publisher.Drained() {
		t.Fatal("uncommitted publisher called drained", err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err = publicationResult(t, done); err != nil {
		t.Fatal("commit already started was discarded on cancel", err)
	}
	if err = ev.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	view, err := ev.DB.MockState(context.Background(), "w", "state", "1")
	if err != nil || view.Generation.Allocated != "1" {
		t.Fatal(view, err)
	}
	rows, err := ev.DB.List(context.Background(), "network_mock_allocation", "w")
	if err != nil || len(rows) != 1 {
		t.Fatal(len(rows), err)
	}
	var decision contracts.NetworkMockDecision
	if json.Unmarshal(rows[0], &decision) != nil || decision.Ordinal != "1" {
		t.Fatal(string(rows[0]))
	}
}

func TestInitialNetworkAdmittedDataOwnsMapsCountsPinAndExchange(t *testing.T) {
	ev, _ := evidenceFixture(t)
	start := initialNetworkFixture(t, ev)
	start.Flow.RequestHeaders = map[string]string{"Authorization": "original"}
	start.Flow.RequestTrailers = map[string]string{"Trailer": "original"}
	start.Mock.Counts = []int64{1}
	exchange := []byte("original exchange")
	// A committed first ordinal makes the next outcome depend on the exact
	// admitted count; changing the caller slice from 1 to 100 must not un-exhaust it.
	_, release, err := ev.PutNetworkFlowStartPinned(context.Background(), "w", start, []byte("first"))
	if err != nil {
		t.Fatal(err)
	}
	release()
	start.Flow.FlowID = "second"
	start.Mock.FlowID = "second"
	unblock, accepted := fillPublicationSlots(t, ev)
	defer unblock()
	done := make(chan error, 1)
	go func() {
		receipt, release, err := ev.PutNetworkFlowStartPinned(context.Background(), "w", start, exchange)
		flow := receipt.Flow
		if release != nil {
			defer release()
		}
		if err == nil {
			if flow.RequestHeaders["Authorization"] != "original" || flow.RequestTrailers["Trailer"] != "original" || flow.MockState == nil || flow.MockState.Outcome != "failClosed" || flow.MockState.Ordinal != "2" || flow.MockState.Generation != "1" {
				err = errors.New("admitted state followed mutable caller data")
			}
			body, _, readErr := readTest(t, ev, context.Background(), flow.ExchangeRef, "w")
			if readErr != nil || string(body) != "original exchange" {
				err = errors.New("admitted exchange followed caller bytes")
			}
		}
		done <- err
	}()
	waitPublicationCounts(t, ev.publisher, contracts.MaxEvidencePublishJobs, 1)
	start.Flow.RequestHeaders["Authorization"] = "changed"
	start.Flow.RequestTrailers["Trailer"] = "changed"
	start.Mock.Counts[0] = 100
	start.Mock.Pin.Generation = "other"
	copy(exchange, []byte("changed exchange!"))
	unblock()
	if err = publicationResult(t, done); err != nil {
		t.Fatal(err)
	}
	for range contracts.MaxEvidencePublishJobs {
		if err = publicationResult(t, accepted); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInitialNetworkDecisionBudgetIncludesLargestOrdinalAndRejectsOverflow(t *testing.T) {
	ev, _ := evidenceFixture(t)
	start := initialNetworkFixture(t, ev)
	ctx := context.Background()
	generation := contracts.NetworkMockStateGeneration{StateRef: "state", Generation: "1", Allocated: "9223372036854775806", CreatedAt: store.Now()}
	if err := ev.DB.Put(ctx, "network_mock_generation", "state/1", "w", generation); err != nil {
		t.Fatal(err)
	}
	receipt, release, err := ev.PutNetworkFlowStartPinned(ctx, "w", start, []byte("exchange"))
	if err != nil {
		t.Fatal(err)
	}
	flow := receipt.Flow
	release()
	if flow.MockState.Ordinal != "9223372036854775807" || len(flow.ExchangeRef) != 35 {
		t.Fatal(flow)
	}
	start.Flow.FlowID = "overflow"
	start.Mock.FlowID = "overflow"
	if _, release, err = ev.PutNetworkFlowStartPinned(ctx, "w", start, []byte("overflow")); !errors.Is(err, store.ErrConflict) || release != nil {
		t.Fatal("overflow consumed an ordinal", err)
	}
	view, err := ev.DB.MockState(ctx, "w", "state", "1")
	if err != nil || view.Generation.Allocated != "9223372036854775807" {
		t.Fatal(view, err)
	}
	var absent any
	if _, err = ev.DB.Get(ctx, "flow", "overflow", &absent); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(absent, err)
	}
}
