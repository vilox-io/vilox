package contracts

import "testing"

func TestVerificationDeviceSelectionBoundary(t *testing.T) {
	for _, test := range []struct {
		name   string
		params map[string]any
		valid  bool
	}{
		{"draft before connecting devices", map[string]any{"goal": "Verify search", "execute": false}, true},
		{"draft with empty device list", map[string]any{"goal": "Verify search", "execute": false, "deviceIds": []string{}}, true},
		{"empty case reference is not omission", map[string]any{"goal": "Verify search", "execute": false, "caseId": ""}, false},
		{"empty definition reference is not omission", map[string]any{"goal": "Verify search", "execute": false, "definitionHash": ""}, false},
		{"empty selection references are invalid", map[string]any{"goal": "Verify search", "execute": false, "caseId": "", "definitionHash": ""}, false},
		{"execute requires devices", map[string]any{"goal": "Verify search", "execute": true}, false},
		{"execute empty devices", map[string]any{"goal": "Verify search", "execute": true, "deviceIds": []string{}}, false},
		{"default execution requires devices", map[string]any{"goal": "Verify search"}, false},
		{"frozen definition plan requires devices", map[string]any{"goal": "Verify search", "definitionHash": "frozen", "execute": false}, false},
		{"case plan requires devices", map[string]any{"caseId": "case", "execute": false, "deviceIds": []string{}}, false},
		{"empty goal cannot bypass device requirement", map[string]any{"goal": "", "execute": false}, false},
		{"execution selection", map[string]any{"goal": "Verify search", "deviceIds": []string{"android"}}, true},
		{"frozen matrix selection", map[string]any{"definitionHash": "frozen", "execute": false, "deviceIds": []string{"ios"}}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := Validate("method:verification.submit", test.params)
			if (err == nil) != test.valid {
				t.Fatalf("valid=%v, error=%v", test.valid, err)
			}
		})
	}
}
