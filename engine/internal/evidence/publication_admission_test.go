package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func waitPublicationCounts(t *testing.T, p *publisher, active, waiting int) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		p.mu.Lock()
		a, w := p.active, p.waiting
		p.mu.Unlock()
		if a == active && w == waiting {
			return
		}
		select {
		case <-deadline.C:
			t.Fatalf("publisher active/waiting = %d/%d; want %d/%d", a, w, active, waiting)
		case <-tick.C:
		}
	}
}

func fillPublicationSlots(t *testing.T, ev *Store) (func(), <-chan error) {
	t.Helper()
	resume := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(resume) }) }
	t.Cleanup(unblock)
	results := make(chan error, contracts.MaxEvidencePublishJobs)
	for i := 0; i < contracts.MaxEvidencePublishJobs; i++ {
		go func(i int) {
			_, release, err := ev.PutStagePinned(context.Background(), "w", []StageWrite{{Kind: "author_note", Body: []byte(fmt.Sprintf("original-%d", i))}}, func([]contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
				<-resume
				return nil, nil, nil
			})
			if release != nil {
				release()
			}
			results <- err
		}(i)
	}
	waitPublicationCounts(t, ev.publisher, contracts.MaxEvidencePublishJobs, 0)
	return unblock, results
}

func publicationResult(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("publication did not terminate")
		return nil
	}
}

func TestPublicationAdmissionWaitsWithReservedBytesThenPublishesOriginal(t *testing.T) {
	ev, _ := evidenceFixture(t)
	unblock, accepted := fillPublicationSlots(t, ev)
	defer unblock()
	body := []byte("original Token=abc Cookie=xyz must remain unchanged")
	budget, err := publicationBudget([]publicationWrite{{StageWrite: StageWrite{Kind: "author_note", Body: body}}})
	if err != nil {
		t.Fatal(err)
	}
	ev.publisher.mu.Lock()
	before := ev.publisher.bytes
	ev.publisher.mu.Unlock()
	result := make(chan error, 1)
	go func() {
		items, release, err := ev.PutStagePinned(context.Background(), "w", []StageWrite{{Kind: "author_note", Body: body}}, nil)
		if release != nil {
			defer release()
		}
		if err == nil {
			data, _, readErr := readTest(t, ev, context.Background(), items[0].EvidenceID, "w")
			if readErr != nil || string(data) != string(body) {
				err = fmt.Errorf("waiting original body changed: %q: %v", data, readErr)
			}
		}
		result <- err
	}()
	waitPublicationCounts(t, ev.publisher, contracts.MaxEvidencePublishJobs, 1)
	ev.publisher.mu.Lock()
	reserved, workspaceReserved := ev.publisher.bytes, ev.publisher.workspaceBytes["w"]
	ev.publisher.mu.Unlock()
	if reserved != before+budget || workspaceReserved != reserved {
		t.Fatal("waiting body escaped shared memory budget", before, budget, reserved, workspaceReserved)
	}
	select {
	case err := <-result:
		t.Fatal("ordinary saturation rejected or admitted the waiting stage", err)
	default:
	}
	unblock()
	if err := publicationResult(t, result); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < contracts.MaxEvidencePublishJobs; i++ {
		if err := publicationResult(t, accepted); err != nil {
			t.Fatal(err)
		}
	}
	waitPublicationCounts(t, ev.publisher, 0, 0)
}

func TestPublicationWaitingAdmissionCancellationAndFencesReleaseReservation(t *testing.T) {
	for _, mode := range []string{"cancel", "close", "fatal", "quarantine", "independent-write-failure"} {
		t.Run(mode, func(t *testing.T) {
			ev, _ := evidenceFixture(t)
			unblock, accepted := fillPublicationSlots(t, ev)
			defer unblock()
			ev.publisher.mu.Lock()
			before := ev.publisher.bytes
			ev.publisher.mu.Unlock()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var built atomic.Bool
			result := make(chan error, 1)
			go func() {
				_, release, err := ev.PutStagePinned(ctx, "w", []StageWrite{{Kind: "author_note", Body: []byte("waiting original")}}, func([]contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
					built.Store(true)
					return nil, nil, nil
				})
				if release != nil {
					release()
				}
				result <- err
			}()
			waitPublicationCounts(t, ev.publisher, contracts.MaxEvidencePublishJobs, 1)
			switch mode {
			case "cancel":
				cancel()
			case "close":
				ev.publisher.StopAdmission()
			case "fatal":
				ev.publisher.fail(errors.New("injected fatal preparation"))
			case "quarantine":
				ev.DB.QuarantineWrites(errors.New("injected store quarantine"))
			case "independent-write-failure":
				if _, err := ev.DB.DB.Exec(`CREATE TRIGGER fail_admission_signal BEFORE INSERT ON events WHEN NEW.kind='admission.failure' BEGIN SELECT RAISE(ABORT,'injected write failure'); END;`); err != nil {
					t.Fatal(err)
				}
				if err := ev.DB.Append(context.Background(), "w", "admission.failure", "test", nil); err == nil {
					t.Fatal("real write failure was not triggered")
				}
			}
			err := publicationResult(t, result)
			if err == nil || mode == "cancel" && !errors.Is(err, context.Canceled) || built.Load() {
				t.Fatal("waiting stage bypassed cancellation/fence", err, built.Load())
			}
			waitPublicationCounts(t, ev.publisher, contracts.MaxEvidencePublishJobs, 0)
			ev.publisher.mu.Lock()
			after := ev.publisher.bytes
			ev.publisher.mu.Unlock()
			if after != before {
				t.Fatal("unadmitted body reservation leaked", before, after)
			}
			unblock()
			for i := 0; i < contracts.MaxEvidencePublishJobs; i++ {
				err := publicationResult(t, accepted)
				if (mode == "cancel" || mode == "close") && err != nil {
					t.Fatal("admitted stage lost real completion", err)
				}
			}
			waitPublicationCounts(t, ev.publisher, 0, 0)
		})
	}
}

func TestPublicationWaitingQueueHasBoundedCountAndCancellation(t *testing.T) {
	ev, _ := evidenceFixture(t)
	unblock, accepted := fillPublicationSlots(t, ev)
	defer unblock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	waiting := make(chan error, contracts.MaxEvidencePublishJobs)
	for i := 0; i < contracts.MaxEvidencePublishJobs; i++ {
		go func() {
			_, release, err := ev.PutPinned(ctx, "w", "author_note", []byte("bounded waiting input"))
			if release != nil {
				release()
			}
			waiting <- err
		}()
	}
	waitPublicationCounts(t, ev.publisher, contracts.MaxEvidencePublishJobs, contracts.MaxEvidencePublishJobs)
	if _, _, err := ev.PutPinned(context.Background(), "w", "author_note", []byte("one too many")); !errors.Is(err, ErrPublicationCapacity) {
		t.Fatal("waiting queue grew past the bounded count", err)
	}
	if ev.DB.DispatchError() != nil {
		t.Fatal("capacity refusal quarantined durable state", ev.DB.DispatchError())
	}
	cancel()
	for i := 0; i < contracts.MaxEvidencePublishJobs; i++ {
		if err := publicationResult(t, waiting); !errors.Is(err, context.Canceled) {
			t.Fatal("waiting cancellation was lost", err)
		}
	}
	unblock()
	for i := 0; i < contracts.MaxEvidencePublishJobs; i++ {
		if err := publicationResult(t, accepted); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPublicationWaitingMemoryUsesTheSameWorkspaceAndGlobalHardCaps(t *testing.T) {
	for _, scope := range []string{"workspace", "global"} {
		t.Run(scope, func(t *testing.T) {
			ev, workspace := evidenceFixture(t)
			if scope == "global" {
				for _, id := range []string{"other1", "other2", "other3"} {
					workspace.WorkspaceID = id
					if err := ev.DB.Put(context.Background(), "workspace", id, id, workspace); err != nil {
						t.Fatal(err)
					}
				}
			}
			unblock, accepted := fillPublicationSlots(t, ev)
			defer unblock()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			body := make([]byte, 32<<20)
			count := 1
			if scope == "global" {
				count = 2
			}
			waiting := make(chan error, count)
			for i := 0; i < count; i++ {
				id := "w"
				if scope == "global" {
					id = fmt.Sprintf("other%d", i+1)
				}
				go func(id string) {
					_, release, err := ev.PutPinned(ctx, id, "response_body", body)
					if release != nil {
						release()
					}
					waiting <- err
				}(id)
			}
			waitPublicationCounts(t, ev.publisher, contracts.MaxEvidencePublishJobs, count)
			id := "w"
			if scope == "global" {
				id = "other3"
			}
			if _, _, err := ev.PutPinned(context.Background(), id, "response_body", body); !errors.Is(err, ErrPublicationCapacity) {
				t.Fatal("waiting input exceeded the original hard byte cap", err)
			}
			ev.publisher.mu.Lock()
			global := ev.publisher.bytes
			for id, bytes := range ev.publisher.workspaceBytes {
				if bytes > contracts.MaxWorkspaceEvidencePublishMemoryBytes {
					t.Errorf("workspace %s reserved %d bytes", id, bytes)
				}
			}
			ev.publisher.mu.Unlock()
			if global > contracts.MaxEvidencePublishMemoryBytes {
				t.Fatal("global waiting bytes exceeded the hard cap", global)
			}
			cancel()
			for i := 0; i < count; i++ {
				if err := publicationResult(t, waiting); !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			}
			unblock()
			for i := 0; i < contracts.MaxEvidencePublishJobs; i++ {
				if err := publicationResult(t, accepted); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
