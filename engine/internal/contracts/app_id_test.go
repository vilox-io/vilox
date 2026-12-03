package contracts

import "testing"

func TestAppID(t *testing.T) {
	for _, test := range []struct {
		name     string
		apps     map[string]string
		platform string
		kind     string
		want     string
	}{
		{name: "kind wins", apps: map[string]string{"ios": "com.example.all", "ios:simulator": "tv.example.simulator"}, platform: "ios", kind: "simulator", want: "tv.example.simulator"},
		{name: "platform fallback", apps: map[string]string{"ios": "com.example.all", "ios:physical": "com.example.phone"}, platform: "ios", kind: "simulator", want: "com.example.all"},
		{name: "empty kind falls back", apps: map[string]string{"ios": "com.example.all", "ios:simulator": ""}, platform: "ios", kind: "simulator", want: "com.example.all"},
		{name: "missing", apps: map[string]string{"android": "com.example.android"}, platform: "ios", kind: "physical", want: ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := AppID(test.apps, test.platform, test.kind); got != test.want {
				t.Fatalf("AppID() = %q, want %q", got, test.want)
			}
		})
	}
}
