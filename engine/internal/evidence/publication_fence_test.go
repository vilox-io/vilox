package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"sync"
	"testing"
	"time"
)

func TestAcceptedStageHonorsAnIndependentStoreDurabilityFailure(t *testing.T) {
	ev, _, _ := policyStore(t)
	ctx := context.Background()
	entered, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(resume) }) }
	defer unblock()
	build := func([]contracts.EvidenceItem, *privacy.Context) ([]store.Doc, []store.EventData, error) {
		close(entered)
		<-resume
		return nil, nil, nil
	}
	result := make(chan error, 1)
	go func() {
		_, release, err := ev.PutStagePinned(ctx, "w", []StageWrite{{Kind: "response_body", Body: []byte("accepted before unrelated DB failure"), Sensitive: true, Mask: "unmasked"}}, build)
		if release != nil {
			release()
		}
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("stage never reached accepted preparation")
	}
	if _, err := ev.DB.DB.ExecContext(ctx, `CREATE TRIGGER fail_independent_write BEFORE INSERT ON events WHEN NEW.kind='independent.failure' BEGIN SELECT RAISE(ABORT,'injected independent database write failure'); END;`); err != nil {
		t.Fatal(err)
	}
	if err := ev.DB.Append(ctx, "w", "independent.failure", "test", nil); err == nil || ev.DB.DispatchError() == nil {
		t.Fatal("independent real SQL failure did not fence the store", err)
	}
	unblock()
	if err := <-result; err == nil {
		t.Fatal("already accepted stage published after shared durability failure")
	}
	rows, err := ev.DB.List(ctx, "evidence", "w")
	if err != nil || len(rows) != 0 {
		t.Fatal("fenced stage fabricated an available receipt", len(rows), err)
	}
	var objects int
	if err := ev.DB.DB.QueryRowContext(ctx, "SELECT count(*) FROM evidence_objects").Scan(&objects); err != nil || objects != 0 {
		t.Fatal("known store failure still started object IO", objects, err)
	}
}
