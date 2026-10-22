package privacy

import (
	"strings"
	"testing"
)

func TestKnownSecretReplacementNeverReprocessesGeneratedPlaceholders(t *testing.T) {
	pc := &Context{known: map[string]string{"a": "[redacted]", "e": "[redacted]", "r": "[redacted]", "d": "[redacted]"}}
	source := strings.Repeat("aerd", 1024)
	expected := strings.Repeat("[redacted]", len(source))
	redacted := pc.RedactText(source)
	if redacted != expected {
		t.Fatal("a later dictionary entry rewrote a generated replacement", len(redacted), len(expected))
	}
	for i := 0; i < 100; i++ {
		redacted = pc.RedactText(redacted)
		if redacted != expected {
			t.Fatal("a repeated boundary expanded standard placeholders", i, len(redacted))
		}
	}
}

func TestRedactionUsesLongestMatchAndOnlyExactStandardTokensAreOpaque(t *testing.T) {
	pc := &Context{known: map[string]string{"aba": "[redacted]", "ab": "[redacted]", "b": "[redacted]"}}
	if got := pc.RedactText("ababa"); got != "[redacted][redacted]a" {
		t.Fatal("overlapping secrets did not use longest match", got)
	}
	pc = &Context{known: map[string]string{"masked": "[redacted]", "redacted": "[redacted]", "a": "[redacted]", "[redacted]tail": "[redacted]"}}
	if got := pc.RedactText("[masked] masked [redacted] redacted [redacted]tail"); got != "[masked] [redacted] [redacted] [redacted] [redacted]" {
		t.Fatal("token protection skipped an ordinary or spanning secret", got)
	}
	for i := 0; i < 100; i++ {
		if got := pc.RedactText("[masked] [redacted]"); got != "[masked] [redacted]" {
			t.Fatal("exact standard tokens changed across boundaries", got)
		}
	}
}
