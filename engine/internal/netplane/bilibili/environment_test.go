package bilibili

import (
	"strings"
	"testing"
)

func TestEnvironmentPlanUsesTextCacheAndLocalOverridesWithoutRemoteFallback(t *testing.T) {
	text := "# exported snapshot\n192.0.2.1 app.example api.example\n2001:db8::1 ipv6.example # alias\n192.0.2.2 app.example\n"
	input := EnvironmentInput{Environment: "uat", HostsText: &text, Overrides: map[string]string{"app.example": "192.0.2.3"}, Color: "test-blue"}
	plan, err := PlanEnvironment(input)
	if err != nil || plan.Hosts["app.example"] != "192.0.2.3" || plan.Hosts["api.example"] != "192.0.2.1" || plan.Hosts["ipv6.example"] != "2001:db8::1" || plan.RequestHeaders["x1-bilispy-color"] != "test-blue" || plan.Source != "hostsText" {
		t.Fatalf("plan=%+v err=%v", plan, err)
	}
	cached, err := PlanEnvironment(EnvironmentInput{Environment: "uat", Cached: plan.Cache})
	if err != nil || cached.Source != "cache" || cached.Hosts["app.example"] != "192.0.2.1" {
		t.Fatalf("cached=%+v err=%v", cached, err)
	}
	plan.Cache.HostsText += "# changed"
	if _, err := PlanEnvironment(EnvironmentInput{Environment: "uat", Cached: plan.Cache}); err == nil || !strings.Contains(err.Error(), "CACHE_IDENTITY") {
		t.Fatalf("changed snapshot accepted: %v", err)
	}
	for _, env := range []string{"fat1", "uat", "pre"} {
		if _, err := PlanEnvironment(EnvironmentInput{Environment: env}); err == nil {
			t.Fatalf("missing %s hosts became successful environment switch", env)
		}
	}
	if prod, err := PlanEnvironment(EnvironmentInput{Environment: "prod"}); err != nil || len(prod.Hosts) != 0 {
		t.Fatalf("prod=%+v err=%v", prod, err)
	}
}

func TestEnvironmentPlanRejectsInvalidSourcesAndHeaderInjection(t *testing.T) {
	text := "192.0.2.1 example.test\n"
	for _, input := range []EnvironmentInput{
		{Environment: "unknown"},
		{Environment: "uat", HostsText: &text, Cached: &HostSnapshot{}},
		{Environment: "uat", Cached: &HostSnapshot{Environment: "pre"}},
		{Environment: "uat", Overrides: map[string]string{"bad/host": "192.0.2.1"}},
		{Environment: "uat", HostsText: &text, Color: "value\r\nInjected: header"},
	} {
		if _, err := PlanEnvironment(input); err == nil {
			t.Fatalf("invalid plan accepted=%+v", input)
		}
	}
	broken := "not-an-ip example.test\n"
	if _, err := PlanEnvironment(EnvironmentInput{Environment: "pre", HostsText: &broken}); err == nil {
		t.Fatal("malformed hosts silently ignored")
	}
}
