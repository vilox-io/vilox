package providers

import "testing"

func TestInstallationTerminalReceiptIsIndependentOfDevicePublication(t *testing.T) {
	for _, outcome := range []string{"settled_ok", "settled_error"} {
		c := AppInstallationCheckpoint{Outcome: outcome, Proof: "bound-original-command", ProducerClosed: true,
			Evidence: map[string][]byte{"job": []byte("job"), "ready": []byte("ready"), "done": []byte("device frame")}}
		if c.HasTerminalEvidence() {
			t.Fatal("unverified device publication became a terminal receipt", outcome)
		}
		delete(c.Evidence, "done")
		c.TerminalReceipt = []byte("original host command frame verified by its adapter")
		if !c.HasTerminalEvidence() {
			t.Fatal("verified command completion required a fabricated device done", outcome)
		}
		for _, missing := range []string{"producer", "proof", "job", "ready", "receipt"} {
			other := c
			other.Evidence = map[string][]byte{"job": c.Evidence["job"], "ready": c.Evidence["ready"]}
			switch missing {
			case "producer":
				other.ProducerClosed = false
			case "proof":
				other.Proof = ""
			case "job", "ready":
				delete(other.Evidence, missing)
			case "receipt":
				other.TerminalReceipt = nil
			}
			if other.HasTerminalEvidence() {
				t.Fatal("incomplete terminal evidence accepted", outcome, missing)
			}
		}
		c.Outcome = "unknown"
		if c.HasTerminalEvidence() {
			t.Fatal("unknown was promoted by a command frame")
		}
	}
}
