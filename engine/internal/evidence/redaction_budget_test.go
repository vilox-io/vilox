package evidence

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestPublicEvidenceRedactionAndReadStayWithinOneReplacementBound(t *testing.T) {
	ev, workspace, keys := policyStore(t)
	refs := []string{}
	for i, value := range []string{"a", "r", "e", "d"} {
		name := fmt.Sprintf("budget-letter-%d", i)
		if err := keys.Set("secret/"+name, []byte(value)); err != nil {
			t.Fatal(err)
		}
		refs = append(refs, "keychain:vilox/"+name)
	}
	workspace.Policy["secretRefs"] = refs
	ctx := context.Background()
	if err := ev.DB.Put(ctx, "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	source := strings.Repeat("a", 64<<10)
	item, release, err := ev.PutPinned(ctx, "w", "author_note", []byte(source), false, "masked")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for boundary := 0; boundary < 3; boundary++ {
		data, view, err := readTest(t, ev, ctx, item.EvidenceID, "w", "test-reader", false)
		if err != nil || string(data) != strings.Repeat("[redacted]", len(source)) || view.RedactedFrom != "" {
			t.Fatal("a later boundary expanded or changed the prepared replacement", boundary, len(data), view.RedactedFrom, err)
		}
	}
}
