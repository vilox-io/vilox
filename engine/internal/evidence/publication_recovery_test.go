package evidence

import (
	"bufio"
	"bytes"
	"context"
	"database/sql/driver"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"fmt"
	sqlite "modernc.org/sqlite"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestEvidencePublisherProcessRecovery(t *testing.T) {
	if root := os.Getenv("VILOX_EVIDENCE_CRASH_CHILD"); root != "" {
		sqlite.MustRegisterScalarFunction("vilox_test_crash_gate", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
			fmt.Fprintln(os.Stdout, "VILOX_TEST_BLOB_TX_BEFORE_COMMIT")
			select {}
		})

		db, err := store.Open(root)
		if err != nil {
			t.Fatal(err)
		}
		if err = db.Put(context.Background(), "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Privacy: map[string]any{}}); err != nil {
			t.Fatal(err)
		}
		keys := privacy.NewMemoryKeys()
		ev, err := New(db, privacy.New(keys))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = ev.Put(context.Background(), "w", "author_note", []byte("published-before-crash"), false, "masked"); err != nil {
			t.Fatal(err)
		}
		if os.Getenv("VILOX_EVIDENCE_CRASH_PHASE") == "after" {
			if _, err := ev.Put(context.Background(), "w", "author_note", []byte("published-after-completion"), false, "masked"); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintln(os.Stdout, "VILOX_TEST_BLOB_TX_AFTER_COMMIT")
			select {}
		}
		if _, err := db.DB.Exec("CREATE TRIGGER crash_before_commit AFTER INSERT ON events WHEN NEW.kind='evidence.updated' BEGIN SELECT vilox_test_crash_gate(); END;"); err != nil {
			t.Fatal(err)
		}
		_, _, _ = ev.PutPinned(context.Background(), "w", "response_body", bytes.Repeat([]byte("uncommitted-blob"), 512<<10), true, "unmasked")
		t.Fatal("crash barrier unexpectedly returned")
	}
	for _, phase := range []string{"before", "after"} {
		t.Run(phase, func(t *testing.T) { checkCrashPhase(t, phase) })
	}
}

func checkCrashPhase(t *testing.T, phase string) {
	root := t.TempDir()
	command := exec.Command(os.Args[0], "-test.run=^TestEvidencePublisherProcessRecovery$", "-test.timeout=15s")
	command.Env = append(os.Environ(), "VILOX_EVIDENCE_CRASH_CHILD="+root, "VILOX_EVIDENCE_CRASH_PHASE="+phase)
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	command.Stderr = &stderr
	if err = command.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		if !waited {
			_ = command.Process.Kill()
			_ = command.Wait()
		}
	}()
	expectedMarker := "VILOX_TEST_BLOB_TX_BEFORE_COMMIT"
	expectedObjects := 1
	if phase == "after" {
		expectedMarker = "VILOX_TEST_BLOB_TX_AFTER_COMMIT"
		expectedObjects = 2
	}
	ready := make(chan bool, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			if scanner.Text() == expectedMarker {
				ready <- true
				return
			}
		}
		ready <- false
	}()
	select {
	case observed := <-ready:
		if !observed {
			t.Fatal("owned child exited before the real BLOB transaction barrier")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("owned child did not reach precommit crash boundary")
	}
	if err = command.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = command.Wait()
	waited = true
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ev, err := New(db, privacy.New(privacy.NewMemoryKeys()))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.List(context.Background(), "evidence", "w")
	if err != nil || len(rows) != expectedObjects {
		t.Fatal("restart fabricated a receipt for an uncommitted producer", len(rows), err)
	}
	var item contracts.EvidenceItem
	if err = contracts.DecodeJSON(rows[0], &item); err != nil {
		t.Fatal(err)
	}
	data, _, err := readTest(t, ev, context.Background(), item.EvidenceID, "w", "reader", false)
	if err != nil || string(data) != "published-before-crash" {
		t.Fatal("recovery lost prior durable evidence", string(data), err)
	}
	var objects int
	if err := db.DB.QueryRow("SELECT count(*) FROM evidence_objects").Scan(&objects); err != nil || objects != expectedObjects {
		t.Fatal("restart retained uncommitted BLOB", objects, err)
	}
	expectedBytes := int64(len("published-before-crash"))
	if phase == "after" {
		var after contracts.EvidenceItem
		if err := contracts.DecodeJSON(rows[1], &after); err != nil {
			t.Fatal(err)
		}
		body, _, err := readTest(t, ev, context.Background(), after.EvidenceID, "w", "reader", false)
		if err != nil || string(body) != "published-after-completion" {
			t.Fatal("a real completed commit did not survive", string(body), err)
		}
		expectedBytes += int64(len(body))
	}
	usage, err := db.EvidenceUsage(context.Background(), "w")
	if err != nil || usage != expectedBytes {
		t.Fatal(usage, err)
	}
}
