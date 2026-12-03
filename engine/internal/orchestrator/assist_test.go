package orchestrator

import (
	"reflect"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
)

func TestParseIntentKeywords(t *testing.T) {
	tests := []struct {
		name string
		text string
		want contracts.AssistIntent
	}{
		{
			name: "harmony simulator run",
			text: "在模拟器上跑鸿蒙",
			want: contracts.AssistIntent{Action: "run", Platforms: []string{"harmony"}, RuntimeKinds: []string{"simulator"}},
		},
		{
			name: "search cases on android and ios",
			text: "跑一下搜索相关的用例，安卓和 iOS 都要",
			want: contracts.AssistIntent{Action: "run", Platforms: []string{"android", "ios"}, CaseQuery: "搜索"},
		},
		{
			name: "rerun failures",
			text: "重跑昨天失败的",
			want: contracts.AssistIntent{Action: "rerun"},
		},
		{
			name: "capture iphone",
			text: "抓一下 iPhone 的包",
			want: contracts.AssistIntent{Action: "capture", Platforms: []string{"ios"}},
		},
		{
			name: "mock feed",
			text: "把首页 feed 接口 mock 成空",
			want: contracts.AssistIntent{Action: "mock", CaseQuery: "首页 feed"},
		},
		{
			name: "triage latest failure",
			text: "刚才那个为什么失败",
			want: contracts.AssistIntent{Action: "triage"},
		},
		{
			name: "explore login on pixel",
			text: "在 Pixel 上探索一下登录流程",
			want: contracts.AssistIntent{Action: "explore", CaseQuery: "Pixel 登录"},
		},
		{
			name: "unknown greeting",
			text: "你好",
			want: contracts.AssistIntent{Action: "search", CaseQuery: "你好"},
		},
		{
			name: "unknown weather",
			text: "今天天气怎么样",
			want: contracts.AssistIntent{Action: "search", CaseQuery: "今天天气怎么样"},
		},
		{
			name: "unknown token",
			text: "asdfgh",
			want: contracts.AssistIntent{Action: "search", CaseQuery: "asdfgh"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := parseIntentKeywords(test.text); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("parseIntentKeywords(%q) = %#v, want %#v", test.text, got, test.want)
			}
		})
	}
}

func assistTestDevice(id, label, platform, kind string) contracts.Device {
	return contracts.Device{DeviceID: id, Alias: label, Platform: platform, Kind: kind, Presence: contracts.DevicePresence{Status: "present"}}
}

func assistTestCase(caseID, title, hash, file string, platforms, runtimeKinds []string, tags string) assistCase {
	test := workersup.ManifestTest{TestID: "test-" + caseID, Title: title + " case", File: file}
	test.Options.Platforms = platforms
	test.Options.RuntimeKinds = runtimeKinds
	if tags != "" {
		test.Row = map[string]string{"tags": tags}
	}
	return assistCase{CaseID: caseID, Title: title, DefinitionHash: hash, Tests: []workersup.ManifestTest{test}}
}

func TestResolveRunTargetsHarmonySimulator(t *testing.T) {
	devices := []contracts.Device{
		assistTestDevice("android-pixel", "Pixel 8", "android", "physical"),
		assistTestDevice("harmony-physical", "Mate 60", "harmony", "physical"),
		assistTestDevice("harmony-simulator", "Mate 60", "harmony", "simulator"),
	}
	cases := []assistCase{
		assistTestCase("search", "搜索页面", "def-search", "cases/search.vilox.ts", []string{"android", "ios"}, nil, ""),
		assistTestCase("harmony", "鸿蒙首页", "def-harmony", "cases/harmony/home.vilox.ts", []string{"harmony"}, []string{"simulator"}, ""),
	}
	intent := contracts.AssistIntent{Action: "run", Platforms: []string{"harmony"}, RuntimeKinds: []string{"simulator"}}
	gotDevices, gotCases := resolveRunTargets(intent, devices, cases)
	if len(gotDevices) != 1 || gotDevices[0].DeviceID != "harmony-simulator" {
		t.Fatalf("resolved devices = %#v", gotDevices)
	}
	if len(gotCases) != 1 || gotCases[0].CaseID != "harmony" {
		t.Fatalf("resolved cases = %#v", gotCases)
	}
	if gotCases[0].Platforms[0] != "harmony" {
		t.Fatalf("resolved platforms = %#v", gotCases[0].Platforms)
	}
	plan := contracts.AssistPlan{Action: "run", Intent: intent, Resolved: contracts.AssistResolved{Cases: gotCases, Devices: gotDevices}}
	if summary := assistSummary(plan, ""); summary != "在 Mate 60 模拟器上运行 1 个用例" {
		t.Fatalf("summary = %q", summary)
	}
}

func TestResolveRunTargetsCaseQuery(t *testing.T) {
	devices := []contracts.Device{assistTestDevice("android-pixel", "Pixel 8", "android", "physical")}
	cases := []assistCase{
		assistTestCase("search", "搜索页面", "def-search", "cases/search.vilox.ts", nil, nil, ""),
		assistTestCase("login", "登录页面", "def-login", "cases/login.vilox.ts", nil, nil, ""),
	}
	intent := contracts.AssistIntent{Action: "run", CaseQuery: "搜索"}
	_, gotCases := resolveRunTargets(intent, devices, cases)
	if len(gotCases) != 1 || gotCases[0].CaseID != "search" {
		t.Fatalf("title query resolved cases = %#v", gotCases)
	}
	for _, query := range []string{"cases/search", "search"} {
		intent.CaseQuery = query
		_, gotCases = resolveRunTargets(intent, devices, cases)
		if len(gotCases) != 1 || gotCases[0].CaseID != "search" {
			t.Fatalf("metadata query %q resolved cases = %#v", query, gotCases)
		}
	}
	tagged := []assistCase{assistTestCase("smoke", "首页", "def-smoke", "cases/home.vilox.ts", nil, nil, "冒烟")}
	intent.CaseQuery = "冒烟"
	_, gotCases = resolveRunTargets(intent, devices, tagged)
	if len(gotCases) != 1 || gotCases[0].CaseID != "smoke" {
		t.Fatalf("tag query resolved cases = %#v", gotCases)
	}
}

func TestResolveRunTargetsFallsBackToDeviceQuery(t *testing.T) {
	devices := []contracts.Device{
		assistTestDevice("android-pixel", "Pixel 8", "android", "physical"),
		assistTestDevice("ios-phone", "iPhone 16 Pro", "ios", "physical"),
	}
	cases := []assistCase{
		assistTestCase("login", "登录页面", "def-login", "cases/login.vilox.ts", nil, nil, ""),
		assistTestCase("search", "搜索页面", "def-search", "cases/search.vilox.ts", nil, nil, ""),
	}
	intent := contracts.AssistIntent{Action: "run", CaseQuery: "Pixel 登录"}
	gotDevices, gotCases := resolveRunTargets(intent, devices, cases)
	if len(gotDevices) != 1 || gotDevices[0].DeviceID != "android-pixel" {
		t.Fatalf("fallback devices = %#v", gotDevices)
	}
	if len(gotCases) != 2 {
		t.Fatalf("fallback cases = %#v", gotCases)
	}
}

func TestAssistSummaryWithoutMatches(t *testing.T) {
	noDevice := contracts.AssistPlan{
		Action: "run",
		Intent: contracts.AssistIntent{Action: "run", Platforms: []string{"harmony"}, RuntimeKinds: []string{"simulator"}},
		Resolved: contracts.AssistResolved{
			Cases:   []contracts.AssistResolvedCase{{CaseID: "harmony", Title: "鸿蒙首页", Platforms: []string{"harmony"}}},
			Devices: []contracts.AssistResolvedDevice{},
		},
	}
	if summary := assistSummary(noDevice, ""); summary != "没有在线的鸿蒙模拟器" {
		t.Fatalf("no device summary = %q", summary)
	}
	noCase := contracts.AssistPlan{
		Action:   "run",
		Intent:   contracts.AssistIntent{Action: "run", CaseQuery: "不存在"},
		Resolved: contracts.AssistResolved{Cases: []contracts.AssistResolvedCase{}, Devices: []contracts.AssistResolvedDevice{}},
	}
	if summary := assistSummary(noCase, ""); summary != "没有匹配“不存在”的用例" {
		t.Fatalf("no case summary = %q", summary)
	}
	capture := contracts.AssistPlan{
		Action: "capture",
		Intent: contracts.AssistIntent{Action: "capture", Platforms: []string{"ios"}},
		Resolved: contracts.AssistResolved{
			Cases:   []contracts.AssistResolvedCase{},
			Devices: []contracts.AssistResolvedDevice{{DeviceID: "ios-phone", Label: "iPhone 16 Pro", Platform: "ios", Kind: "physical"}},
		},
	}
	if summary := assistSummary(capture, ""); summary != "开始抓 iPhone 16 Pro 的包" {
		t.Fatalf("capture summary = %q", summary)
	}
	explore := contracts.AssistPlan{
		Action: "explore",
		Intent: contracts.AssistIntent{Action: "explore", CaseQuery: "Pixel 登录"},
		Resolved: contracts.AssistResolved{
			Cases:   []contracts.AssistResolvedCase{},
			Devices: []contracts.AssistResolvedDevice{{DeviceID: "android-pixel", Label: "Pixel 8", Platform: "android", Kind: "physical"}},
		},
	}
	if summary := assistSummary(explore, ""); summary != "在 Pixel 8 上探索登录" {
		t.Fatalf("explore summary = %q", summary)
	}
}
