package harmony

import (
	"context"
	"strings"
	"testing"
)

func TestRetiredInstallationWithoutDoneRequiresActualProducerClosure(t *testing.T) {
	closureProof := ""
	for _, test := range []struct {
		name, decision, process string
		closed                  bool
	}{
		{"retired dead producer", "retire", "absent\n", true},
		{"retired live producer", "retire", "123 (worker) S " + strings.Repeat("0 ", 18) + "456\n", false},
		{"dispatched dead producer", "dispatch", "absent\n", false},
		{"retired reused PID", "retire", "123 (another-process) S " + strings.Repeat("1 ", 18) + "789\n", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			binding, records := sourceFixture(t, "install")
			addSourceDecision(binding, records, test.decision)
			marker := "\n__VILOX_INSTALL_SOURCE_EXIT__0\n"
			identity := strings.TrimPrefix(binding.Plan.Device.PlatformIdentityRef, "harmony:")
			script := "case \"$3\" in shell) case \"$4\" in\n" +
				"\"'bm' 'get' '--udid'\") printf '%s\\n' " + word(identity) + ";;\n" +
				"*inspect*) printf %s " + word(encodedSourceRecords(records)+marker) + ";;\n" +
				"*\"/proc/123\"*) printf %s " + word(test.process+marker) + ";;\n" +
				"*) exit 91;;\nesac;;\n*) exit 92;;\nesac\n"
			provider := New(fakeTool(t, script), nil)
			snapshot, err := provider.inspectInstallation(context.Background(), binding)
			if err != nil {
				t.Fatal(err)
			}
			if snapshot.ProducerClosed != test.closed {
				t.Fatalf("producer closure = %v, want %v", snapshot.ProducerClosed, test.closed)
			}
			if test.closed {
				if snapshot.Outcome != "retired_before_effect" || snapshot.Proof == "" || len(snapshot.Evidence["producer.closed"]) == 0 {
					t.Fatal("closed retirement gate and ended producer did not terminate the source", snapshot)
				}
				if snapshot.DoneHash != "" || snapshot.Evidence["done"] != nil || len(snapshot.Phases) != 0 {
					t.Fatal("retirement fabricated an original completion or platform command", snapshot)
				}
				if closureProof != "" && snapshot.Proof != closureProof {
					t.Fatal("original producer closure changed with an unrelated reused PID", snapshot.Proof, closureProof)
				}
				closureProof = snapshot.Proof
			} else if snapshot.Outcome != "unknown" || snapshot.Proof != "" {
				t.Fatal("a live or dispatched source was released without a result", snapshot)
			}
		})
	}
}
