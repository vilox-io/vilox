package orchestrator

import (
	"dev.vilox/engine/internal/contracts"
	"testing"
)

func TestWebAssertionCannotTurnAmbiguityProtectedValueOrPartialCaptureIntoANegativePass(t *testing.T) {
	for _, view := range []contracts.WebInspection{
		{Complete: true, Total: 2, Elements: []contracts.WebElement{{Enabled: false}, {Enabled: false}}},
		{Complete: false, Total: 1, Elements: []contracts.WebElement{{Enabled: false}}},
	} {
		if matched, known := webMatches(view, "enabled", true); matched || known {
			t.Fatal("cannot negate an unknown/ambiguous element", matched, known)
		}
	}
	empty := ""
	view := contracts.WebInspection{Complete: true, Total: 1, Elements: []contracts.WebElement{{Value: &empty, ValueAvailable: true, Sensitive: true}}}
	if matched, known := webMatches(view, "value", ""); matched || known {
		t.Fatal("protected empty value is not a public readback")
	}
	if matched, known := webMatches(contracts.WebInspection{Complete: true, Total: 0}, "count", 0); !matched || !known {
		t.Fatal("a complete empty query has a known count")
	}
}

func TestWebTextAssertionNormalizesLayoutWhitespaceWithoutChangingValues(t *testing.T) {
	for _, sample := range []struct {
		actual, expected string
		match            bool
	}{
		{"Submitted:", "Submitted: ", true},
		{"\n First\u00a0\tSecond \r\n", "First Second", true},
		{"First Second", "FirstSecond", false},
		{"Actual", "actual", false},
	} {
		view := contracts.WebInspection{Complete: true, Total: 1, Elements: []contracts.WebElement{{Text: sample.actual, TextComplete: true}}}
		if matched, known := webMatches(view, "text", sample.expected); !known || matched != sample.match {
			t.Fatalf("text comparison: matched=%v known=%v expected=%v", matched, known, sample.match)
		}
	}
	value := "First  Second "
	view := contracts.WebInspection{Complete: true, Total: 1, Elements: []contracts.WebElement{{Text: value, TextComplete: true, Value: &value, ValueAvailable: true}}}
	if matched, known := webMatches(view, "value", "First Second"); matched || !known {
		t.Fatal("input values must remain exact")
	}
	for _, element := range []contracts.WebElement{{Text: "Ready ", TextComplete: false}, {Text: "Ready ", TextComplete: true, Sensitive: true}} {
		view.Elements = []contracts.WebElement{element}
		if matched, known := webMatches(view, "text", "Ready"); matched || known {
			t.Fatal("normalization cannot establish missing or protected text")
		}
	}
}
