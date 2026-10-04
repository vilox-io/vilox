package network

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestUnsetJSONGuardIsCheckedBeforeMutation(t *testing.T) {
	raw := []byte(`{"data":{"owner":9223372036854775807,"ad":null,"other":{"keep":1}}}`)
	patches := []PBPatch{{Op: "assert_unset", Path: "/data/ad"}, {Op: "add", Path: "/data/ad", Value: json.RawMessage(`{"creative_id":9223372036854775806}`)}}
	out, err := patchJSON(raw, patches)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out, []byte(`"owner":9223372036854775807`)) || !bytes.Contains(out, []byte(`"other":{"keep":1}`)) {
		t.Fatalf("gateway changed: %s", out)
	}
	if _, err = patchJSON(out, patches); err == nil {
		t.Fatal("occupied field accepted")
	}
	if _, err = patchJSON(out, []PBPatch{{Op: "remove", Path: "/data/ad"}, {Op: "assert_unset", Path: "/data/ad"}}); err == nil {
		t.Fatal("guard ran after mutation")
	}
}

func TestExactNumberTagRemainsReadable(t *testing.T) {
	value := map[string]any{exactJSONNumberKey: "9223372036854775807"}
	restored, err := restoreExactJSONNumbers(value)
	if err != nil || restored.(json.Number).String() != "9223372036854775807" {
		t.Fatalf("historical numeric identity changed: %v %v", restored, err)
	}
	if value[exactJSONNumberKey] != "9223372036854775807" {
		t.Fatal("input was rewritten")
	}
	if _, err = restoreExactJSONNumbers(map[string]any{exactJSONNumberKey: "x"}); err == nil {
		t.Fatal("invalid numeric tag accepted")
	}
}
