package network

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func readMockResponse(t *testing.T, client *http.Client, address string) []byte {
	t.Helper()
	response, err := client.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestJSONReplacementPreservesWireOrderAndOnlyRestoresNumbers(t *testing.T) {
	s, client := testService(t)
	body := []byte("{\n  \"shapes\": [{\"ty\":\"rc\",\"s\":{\"k\":[16,16]},\"p\":{\"k\":[0,0]}}],\n  \"creative\":{\"__vilox_exact_json_number__\":\"9223372036854775807\"},\"text\":\"<V>&\",\"n\":1e+2\n}")
	if err := s.Activate(Scene{ID: "lottie", ProfileID: "core", Rules: []Rule{{ID: "lottie", Host: "fixture.invalid", Path: "/lottie", Method: "GET", Protocol: "json", Body: body}}}); err != nil {
		t.Fatal(err)
	}
	want := bytes.Replace(body, []byte(`{"__vilox_exact_json_number__":"9223372036854775807"}`), []byte(`9223372036854775807`), 1)
	if actual := readMockResponse(t, client, "https://fixture.invalid/lottie"); !bytes.Equal(actual, want) {
		t.Fatalf("Mock changed wire bytes:\n%s\nwant:\n%s", actual, want)
	}
	for _, invalid := range []string{`{"__vilox_exact_json_number__":"NaN"}`, `{"__vilox_exact_json_number__":"1","extra":true}`, `{"__vilox_exact_json_number__":"1","__vilox_exact_json_number__":"2"}`} {
		if _, err := exactJSONBytes([]byte(invalid)); err == nil {
			t.Fatalf("invalid number marker accepted: %s", invalid)
		}
	}
	plain := []byte(`{"z":{"ty":"rc","a":1},"text":"__vilox_exact_json_number__","n":9007199254740993}`)
	if actual, err := exactJSONBytes(plain); err != nil || !bytes.Equal(actual, plain) {
		t.Fatalf("ordinary JSON was rewritten: %s %v", actual, err)
	}
}

func TestRuleSwitchDoesNotCancelInflightRequestOrLoseHistory(t *testing.T) {
	s, client := testService(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"upstream":true}`) }))
	defer upstream.Close()
	u, _ := url.Parse(upstream.URL)
	scene := Scene{ID: "search", ProfileID: "core", Rules: []Rule{{ID: "search", Host: u.Hostname(), Path: "/search", Method: "GET", Protocol: "json", Body: json.RawMessage(`{"mock":"old"}`), DelayMS: 200}}}
	if err := s.Activate(scene); err != nil {
		t.Fatal(err)
	}
	request := make(chan []byte, 1)
	go func() {
		response, err := client.Get(upstream.URL + "/search")
		if err != nil {
			request <- []byte(err.Error())
			return
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		request <- body
	}()
	deadline := time.Now().Add(2 * time.Second)
	for s.Snapshot()["inflight"].(int) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("request never started")
		}
		time.Sleep(time.Millisecond)
	}
	if err := s.SetRuleEnabled("search", false, ""); err != nil {
		t.Fatal(err)
	}
	if s.Snapshot()["inflight"].(int) != 1 {
		t.Fatal("rule toggle lost the current in-flight record")
	}
	if actual := readMockResponse(t, client, upstream.URL+"/search"); string(actual) != `{"upstream":true}` {
		t.Fatal(string(actual))
	}
	if actual := <-request; string(actual) != `{"mock":"old"}` {
		t.Fatalf("in-flight rule changed: %s", actual)
	}
	if err := s.SetRuleEnabled("search", true, ""); err != nil {
		t.Fatal(err)
	}
	readMockResponse(t, client, upstream.URL+"/search")
	history, err := s.SnapshotHistory("")
	if err != nil {
		t.Fatal(err)
	}
	flows := history["flows"].([]Flow)
	if len(flows) != 3 || !flows[0].Complete || flows[0].ConfigurationRevision == flows[1].ConfigurationRevision || flows[1].ConfigurationRevision == flows[2].ConfigurationRevision || history["inflight"].(int) != 0 {
		t.Fatalf("request history lost or relabelled: %#v", history)
	}
	if current := s.Snapshot()["flows"].([]Flow); len(current) != 3 || current[2].ID != flows[2].ID {
		t.Fatalf("rule toggles cleared current capture evidence: %#v", current)
	}
}

func TestFiftyPreparedRulesToggleIndependentlyForTwoPeers(t *testing.T) {
	s, original := testService(t)
	scene := Scene{ID: "prepared", ProfileID: "core"}
	for i := 0; i < 50; i++ {
		scene.Rules = append(scene.Rules, Rule{ID: fmt.Sprintf("rule_%d", i), Host: "fixture.invalid", Path: fmt.Sprintf("/card/%d", i), Method: "GET", Protocol: "json", Body: json.RawMessage(fmt.Sprintf(`{"card":%d}`, i))})
	}
	if err := s.Activate(scene); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Fatal(err)
	}
	ipv6 := httptest.NewUnstartedServer(s.Proxy)
	ipv6.Listener = listener
	ipv6.Start()
	t.Cleanup(ipv6.Close)
	transport := original.Transport.(*http.Transport).Clone()
	proxyURL, _ := url.Parse(ipv6.URL)
	transport.Proxy = http.ProxyURL(proxyURL)
	t.Cleanup(transport.CloseIdleConnections)
	a, b := "127.0.0.1", "::1"
	android, ios := original, &http.Client{Transport: transport, Timeout: 2 * time.Second}

	if err := s.ActivateForClient(a, scene); err != nil {
		t.Fatal(err)
	}
	other := scene
	other.ID = "ios"
	other.Rules = append([]Rule(nil), scene.Rules...)
	other.Rules[49].Body = json.RawMessage(`{"card":"ios"}`)
	if err := s.ActivateForClient(b, other); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRuleEnabled("rule_0", false, a); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRuleEnabled("rule_0", true, a); err != nil {
		t.Fatal(err)
	}
	if actual := readMockResponse(t, android, "https://fixture.invalid/card/49"); string(actual) != `{"card":49}` {
		t.Fatal(string(actual))
	}
	if actual := readMockResponse(t, ios, "https://fixture.invalid/card/49"); string(actual) != `{"card":"ios"}` {
		t.Fatal(string(actual))
	}
	for _, peer := range []string{a, b} {
		snapshot, err := s.SnapshotForClient(peer, true)
		if err != nil {
			t.Fatal(err)
		}
		flows := snapshot["flows"].([]Flow)
		if len(flows) != 1 || flows[0].ClientAddress != peer || len(snapshot["ruleEndpoints"].(map[string]map[string]any)) != 50 || !snapshot["observedRequestsComplete"].(bool) {
			t.Fatalf("peer evidence mixed or prepared rules lost: %#v", snapshot)
		}
	}
	before := s.configurationRevision
	if err := s.SetRuleEnabled("missing", true, ""); err == nil {
		t.Fatal("unknown rule accepted")
	}
	if s.configurationRevision != before {
		t.Fatal("failed rule toggle changed capture window")
	}
}

func TestDisablingMockPreservesExplicitStrictHostPolicy(t *testing.T) {
	s, client := testService(t)
	if err := s.Activate(Scene{ID: "strict", ProfileID: "core", StrictHosts: []string{"fixture.invalid"}, Rules: []Rule{{ID: "rule", Host: "fixture.invalid", Path: "/search", Method: "GET", Protocol: "json", Body: json.RawMessage(`{"mock":true}`)}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRuleEnabled("rule", false, ""); err != nil {
		t.Fatal(err)
	}
	response, err := client.Get("https://fixture.invalid/search")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != http.StatusBadGateway || string(body) != `{"error":"required_mock_not_matched"}` {
		t.Fatalf("disabled rule bypassed explicit strict host policy: status=%d body=%s error=%v", response.StatusCode, body, err)
	}
}

func TestGlobalSnapshotCannotMisattributeConflictingDeviceRuleIDs(t *testing.T) {
	s, client := testService(t)
	scene := Scene{ID: "default", ProfileID: "core", Rules: []Rule{{ID: "search", Host: "default.invalid", Path: "/search", Method: "GET", Protocol: "json", Body: json.RawMessage(`{"source":"default"}`)}}}
	if err := s.Activate(scene); err != nil {
		t.Fatal(err)
	}
	other := Scene{ID: "device", ProfileID: "core", Rules: []Rule{{ID: "search", Host: "device.invalid", Path: "/search", Method: "GET", Protocol: "json", Body: json.RawMessage(`{"source":"device"}`)}}}
	if err := s.ActivateForClient("127.0.0.1", other); err != nil {
		t.Fatal(err)
	}
	if actual := readMockResponse(t, client, "https://device.invalid/search"); string(actual) != `{"source":"device"}` {
		t.Fatal(string(actual))
	}
	s.recordInterceptionFailure("device.invalid:443", "certificate_rejected", "127.0.0.1")
	global := s.SnapshotFull()
	if _, exists := global["ruleEndpoints"].(map[string]map[string]any)["search"]; exists || len(global["interceptionFailures"].([]InterceptionFailure)) != 1 {
		t.Fatalf("global view invented one host for conflicting rule identities: %#v", global)
	}
	scoped, err := s.SnapshotForClient("127.0.0.1", true)
	if err != nil || scoped["ruleEndpoints"].(map[string]map[string]any)["search"]["host"] != "device.invalid" {
		t.Fatalf("scoped view lost its authoritative endpoint: %#v %v", scoped, err)
	}
}

func TestPreparedPresetsForOneEndpointSwitchAtomically(t *testing.T) {
	s, client := testService(t)
	falseValue, trueValue := false, true
	scene := Scene{ID: "presets", ProfileID: "core"}
	for i := 0; i < 50; i++ {
		enabled := falseValue
		if i == 0 {
			enabled = trueValue
		}
		scene.Rules = append(scene.Rules, Rule{ID: fmt.Sprintf("preset_%d", i), Enabled: &enabled, Host: "fixture.invalid", Path: "/search", Method: "GET", Protocol: "json", Body: json.RawMessage(fmt.Sprintf(`{"preset":%d}`, i))})
	}
	if err := s.Activate(scene); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRuleEnabled("preset_49", true, ""); err == nil {
		t.Fatal("two conflicting presets became active")
	}
	if actual := readMockResponse(t, client, "https://fixture.invalid/search"); string(actual) != `{"preset":0}` {
		t.Fatal(string(actual))
	}
	if err := s.SetRulesEnabled([]RuleSwitch{{RuleID: "preset_0", Enabled: &falseValue}, {RuleID: "preset_49", Enabled: &trueValue}}, ""); err != nil {
		t.Fatal(err)
	}
	if actual := readMockResponse(t, client, "https://fixture.invalid/search"); string(actual) != `{"preset":49}` {
		t.Fatal(string(actual))
	}
	if err := s.SetRulesEnabled([]RuleSwitch{{RuleID: "preset_49", Enabled: &falseValue}, {RuleID: "missing", Enabled: &trueValue}}, ""); err == nil {
		t.Fatal("partially valid batch accepted")
	}
	if actual := readMockResponse(t, client, "https://fixture.invalid/search"); string(actual) != `{"preset":49}` {
		t.Fatal("failed batch changed active rules")
	}
}
