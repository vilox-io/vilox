package privacy

import (
	"strings"
	"testing"
)

func TestReportPlanningProvenancePreservesHashesWithoutExemptingBusinessData(t *testing.T) {
	const digest = "a9237bcdef"
	pc := &Context{known: map[string]string{"237": "[redacted]"}}
	report := map[string]any{
		"definition": map[string]any{"planningContext": map[string]any{
			"contextDigest": digest,
			"contextRefs": []any{map[string]any{"sha256": digest, "path": "source/237.ts"}},
			"expected": []any{"237 should be visible"},
			"userPath": []any{"type 237"},
		}},
		"business": map[string]any{"contextDigest": digest, "sha256": digest},
	}
	masked := pc.RedactReport(report)
	planning := masked["definition"].(map[string]any)["planningContext"].(map[string]any)
	ref := planning["contextRefs"].([]any)[0].(map[string]any)
	if planning["contextDigest"] != digest || ref["sha256"] != digest {
		t.Fatal("immutable planning identity was changed by content redaction", planning)
	}
	if strings.Contains(ref["path"].(string), "237") || strings.Contains(planning["expected"].([]any)[0].(string), "237") || strings.Contains(planning["userPath"].([]any)[0].(string), "237") {
		t.Fatal("business context text bypassed redaction", planning)
	}
	business := masked["business"].(map[string]any)
	if business["contextDigest"] == digest || business["sha256"] == digest {
		t.Fatal("arbitrary business hash names gained protocol privileges", business)
	}
}
