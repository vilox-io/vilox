package appsource

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"dev.vilox/engine/internal/providers"
)

type commandInputGate struct {
	ctx   context.Context
	ready chan struct{}
}

func (g *commandInputGate) Read([]byte) (int, error) {
	close(g.ready)
	<-g.ctx.Done()
	return 0, io.EOF
}

func TestOriginalCommandJournalDistinguishesDeadlineAndCallerCancellation(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		t.Run(map[bool]string{false: "cancelled", true: "deadline"}[deadline], func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			want, code := context.Canceled, "PLATFORM_COMMAND_CANCELLED"
			if deadline {
				cancel()
				ctx, cancel = context.WithTimeout(context.Background(), time.Second)
				want, code = context.DeadlineExceeded, "PLATFORM_COMMAND_DEADLINE_EXCEEDED"
			}
			defer cancel()
			journal := Journal{Commands: []CommandResult{}}
			r := &recorder{dir: t.TempDir(), journal: &journal}
			input := &commandInputGate{ctx: ctx, ready: make(chan struct{})}
			finished := make(chan error, 1)
			go func() {
				_, err := r.run(ctx, providers.Command{Tool: "/bin/cat", Args: []string{}}, input)
				finished <- err
			}()
			select {
			case <-input.ready:
			case <-time.After(5 * time.Second):
				t.Fatal("local command did not start reading its original stream")
			}
			if !deadline {
				cancel()
			}
			select {
			case err := <-finished:
				if !errors.Is(err, want) || err.Error() != code {
					t.Fatal("lost the actual command cancellation reason", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("cancelled local command remained active")
			}
			var stored Journal
			if err := readJSON(r.dir, "journal.json", &stored); err != nil {
				t.Fatal(err)
			}
			if len(stored.Commands) != 1 || stored.Commands[0].ErrorCode != code || stored.Commands[0].FinishedAt == "" || !stored.Commands[0].ChildrenClosed {
				t.Fatal("journal cannot diagnose the original command", stored.Commands)
			}
		})
	}
}
