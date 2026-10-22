package contracts

import (
	"encoding/json"
	"testing"
)

func TestKnownEmptyNodeTextSurvivesWireEncoding(t *testing.T) {
	data, err := json.Marshal(UINode{NodeID: "node", Text: "", Bounds: []int64{0, 0, 10, 10}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err = DecodeJSON(data, &value); err != nil {
		t.Fatal(err)
	}
	text, present := value["text"]
	if !present || text != "" {
		t.Fatal("known empty text became an unavailable value", string(data))
	}
	if err = Validate("UINode", value); err != nil {
		t.Fatal(err)
	}
}

func TestDecodeJSONPreservesExactNumbersAndRejectsTrailingValues(t *testing.T) {
	var value map[string]any
	if err := DecodeJSON([]byte(`{"value":9007199254740993}`), &value); err != nil || value["value"] != json.Number("9007199254740993") {
		t.Fatal(value, err)
	}
	if err := DecodeJSON([]byte(`{"value":1} {"value":2}`), &value); err == nil {
		t.Fatal("accepted a partial JSON document")
	}
	for _, value := range []any{json.Number("2.5"), "3", json.Number("9223372036854775808")} {
		if _, ok := JSONInteger(value); ok {
			t.Fatal("invalid integer declaration accepted", value)
		}
	}
}
