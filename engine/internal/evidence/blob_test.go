package evidence

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"fmt"
	"sync"
	"testing"
)

func TestMaximumCapturedBodyRoundTripsBesideSmallStages(t *testing.T) {
	ev, _, _ := policyStore(t)
	ctx := context.Background()
	body := bytes.Repeat([]byte("x"), contracts.MaxCapturedBodyBytes)
	var workers sync.WaitGroup
	errors := make(chan error, 16)
	for i := 0; i < cap(errors); i++ {
		workers.Add(1)
		go func(index int) {
			defer workers.Done()
			_, release, err := ev.PutPinned(ctx, "w", "response_body", []byte(fmt.Sprintf("small-%d", index)), true, "unmasked")
			if release != nil {
				release()
			}
			errors <- err
		}(i)
	}
	item, release, err := ev.PutPinned(ctx, "w", "response_body", body, true, "unmasked")
	if err != nil {
		t.Fatal("canonical maximum body was silently unsupported", len(body), err)
	}
	defer release()
	workers.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal("small traffic failed beside maximum object", err)
		}
	}
	actual, _, releaseRead, err := ev.ReadOwned(ctx, item.EvidenceID, "w", "test-reader", true)
	if err != nil || !bytes.Equal(actual, body) {
		t.Fatal("maximum object did not survive SQL/AES/read-copy path", len(actual), err)
	}
	releaseRead()
	if _, err := ev.Verify(ctx, item.EvidenceID, "w"); err != nil {
		t.Fatal(err)
	}
}

func TestReadCopyReservationsAreSharedBoundedAndReleasedOnce(t *testing.T) {
	ev, _, _ := policyStore(t)
	size := int64(contracts.MaxCapturedBodyBytes + 28)
	first, err := ev.reserveRead("w", size, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer first()
	if release, err := ev.reserveRead("w", size, 3); err == nil || release != nil {
		t.Fatal("same-workspace large reads exceeded their aggregate bound")
	}
	second, err := ev.reserveRead("second", size, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer second()
	if release, err := ev.reserveRead("third", size, 3); err == nil || release != nil {
		t.Fatal("global large reads exceeded their aggregate bound")
	}
	first()
	first()
	second()
	state := ev.DB.EvidenceState()
	state.ReadGate.Lock()
	defer state.ReadGate.Unlock()
	if state.ReadBytes != 0 || len(state.WorkspaceReadBytes) != 0 {
		t.Fatal("terminal read leaked its copy reservation", state.ReadBytes, state.WorkspaceReadBytes)
	}
}

func TestReusedHashVerifiesFullStoredContentBeforeNewReceipt(t *testing.T) {
	ev, _, _ := policyStore(t)
	ctx := context.Background()
	body := []byte("shared public object")
	item, err := ev.Put(ctx, "w", "author_note", body, false, "masked")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ev.DB.DB.ExecContext(ctx, "DROP TRIGGER evidence_object_immutable"); err != nil {
		t.Fatal(err)
	}
	corrupt := append([]byte(nil), body...)
	corrupt[0] ^= 1
	if _, err := ev.DB.DB.ExecContext(ctx, "UPDATE evidence_objects SET data=? WHERE hash=?", corrupt, item.Hash); err != nil {
		t.Fatal(err)
	}
	if _, release, err := ev.PutPinned(ctx, "w", "author_note", body, false, "masked"); err == nil || release != nil {
		t.Fatal("same hash/size hid corrupt shared bytes")
	}
	rows, err := ev.DB.List(ctx, "evidence", "w")
	if err != nil || len(rows) != 1 || ev.DB.DispatchError() == nil {
		t.Fatal("corrupt object obtained a new available receipt", len(rows), err)
	}
}
