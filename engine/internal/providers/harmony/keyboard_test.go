package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const keyboardHeader = "WindowName DisplayId Pid WinId Type Mode Flag ZOrd Orientation [ x y w h ]"
const appWindow = "Vilox Demo 0 500 41 1 1 0 2 0 [ 0 0 1224 2700 ]"
const shownKeyboardWindow = "Input Panel 0 700 52 2105 1 0 8 0 [ 0 1700 1224 1000 ]"

func windowDump(rows ...string) string {
	return "----------------ScreenGroup 0----------------\n" + keyboardHeader + "\n" +
		strings.Join(rows, "\n") + "\nFocus window: 41\nAll Focus window:\nDisplayId: 0 WindowId: 41\n" +
		"SingleHand: X[0] Y[0] scale[1]\nTotal window num: 8\nHighlighted windows: 41\n"
}

func TestKeyboardWindowInventoryRequiresVisibleOfficialType(t *testing.T) {
	for name, fixture := range map[string]struct {
		output string
		want   bool
	}{
		"shown":                             {windowDump(appWindow, shownKeyboardWindow), true},
		"absent":                            {windowDump(appWindow), false},
		"background":                        {windowDump(appWindow, strings.Replace(shownKeyboardWindow, "0 8 0 [", "0 -1 0 [", 1)), false},
		"zero geometry":                     {windowDump(appWindow, strings.Replace(shownKeyboardWindow, "1224 1000", "1224 0", 1)), false},
		"name is not proof":                 {windowDump(appWindow, strings.Replace(shownKeyboardWindow, "52 2105", "52 2106", 1)), false},
		"CRLF":                              {strings.ReplaceAll(windowDump(appWindow, shownKeyboardWindow), "\n", "\r\n"), true},
		"map count may exceed printed rows": {windowDump(appWindow), false},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := keyboardStateFromWindowDump([]byte(fixture.output))
			if err != nil || got != fixture.want {
				t.Fatalf("state=%v err=%v", got, err)
			}
		})
	}
}

func TestKeyboardWindowInventoryProjectsTheCapturedDisplay(t *testing.T) {
	hiddenMain := strings.Replace(shownKeyboardWindow, "0 8 0 [", "0 -1 0 [", 1)
	shownOther := strings.Replace(shownKeyboardWindow, "Input Panel 0 700 52", "Other Input Panel 1 701 53", 1)
	hiddenOther := strings.Replace(shownOther, "0 8 0 [", "0 -1 0 [", 1)
	for name, fixture := range map[string]struct {
		rows []string
		want bool
	}{
		"main hidden other shown":     {[]string{appWindow, hiddenMain, shownOther}, false},
		"main shown other hidden":     {[]string{appWindow, shownKeyboardWindow, hiddenOther}, true},
		"only other display keyboard": {[]string{appWindow, shownOther}, false},
		"both shown":                  {[]string{appWindow, shownKeyboardWindow, shownOther}, true},
	} {
		t.Run(name, func(t *testing.T) {
			visible, err := keyboardStateFromWindowDump([]byte(windowDump(fixture.rows...)))
			if err != nil || visible != fixture.want {
				t.Fatalf("captured display state=%v want=%v err=%v", visible, fixture.want, err)
			}
		})
	}
}

func TestKeyboardWindowInventoryValidatesCurrentTransformColumns(t *testing.T) {
	output := strings.Replace(windowDump(appWindow, shownKeyboardWindow), keyboardHeader,
		keyboardHeader+" [ OffsetX OffsetY ] [ ScaleX ScaleY PivotX PivotY ]", 1)
	columns := fmt.Sprintf(" [ %-8s%-8s] [ %-8s%-8s%-8s%-8s]", "-1.25", "0", "1", "1", "0.5", "0.5")
	for _, row := range []string{appWindow, shownKeyboardWindow} {
		output = strings.Replace(output, row, row+columns, 1)
	}
	if visible, err := keyboardStateFromWindowDump([]byte(output)); err != nil || !visible {
		t.Fatal(visible, err)
	}
	for _, invalid := range []string{
		strings.Replace(output, columns, "", 1),
		strings.Replace(output, "0.5     0.5     ]", "NaN     0.5     ]", 1),
		strings.Replace(output, "0.5     0.5     ]", "0.5     0.5", 1),
	} {
		if _, err := keyboardStateFromWindowDump([]byte(invalid)); err == nil {
			t.Fatal("accepted incomplete transform row")
		}
	}
}

func TestKeyboardWindowInventoryNeverTurnsIncompleteOrAmbiguousDataIntoFalse(t *testing.T) {
	complete := windowDump(appWindow, shownKeyboardWindow)
	cases := map[string]string{
		"header only":             keyboardHeader,
		"missing header":          strings.Replace(complete, keyboardHeader+"\n", "", 1),
		"wrong header":            strings.Replace(complete, "WinId Type", "Type WinId", 1),
		"missing end":             strings.Split(complete, "Focus window:")[0],
		"missing total":           strings.Replace(complete, "Total window num: 8\n", "", 1),
		"missing completion":      strings.Split(complete, "Highlighted windows:")[0],
		"smaller total":           strings.Replace(complete, "Total window num: 8", "Total window num: 1", 1),
		"duplicate ids":           windowDump(appWindow, strings.Replace(shownKeyboardWindow, "700 52", "700 41", 1)),
		"canonical duplicate ids": windowDump(appWindow, strings.Replace(shownKeyboardWindow, "700 52", "700 041", 1)),
		"invalid row":             windowDump(appWindow, "Error: window dump not available"),
		"truncated row":           windowDump(appWindow, strings.TrimSuffix(shownKeyboardWindow, "1000 ]")),
		"trailing row text":       windowDump(appWindow, shownKeyboardWindow+" truncated"),
		"invalid z order":         windowDump(appWindow, strings.Replace(shownKeyboardWindow, "0 8 0 [", "0 -2 0 [", 1)),
		"invalid width":           windowDump(appWindow, strings.Replace(shownKeyboardWindow, "1224 1000", "-1 1000", 1)),
		"overflow coordinate":     windowDump(appWindow, strings.Replace(shownKeyboardWindow, "0 1700", "2147483648 1700", 1)),
		"overflow id":             windowDump(appWindow, strings.Replace(shownKeyboardWindow, "700 52", "700 4294967296", 1)),
		"duplicate header":        strings.Replace(complete, keyboardHeader, keyboardHeader+"\n"+keyboardHeader, 1),
		"duplicate focus":         complete + "Focus window: 41\n",
		"duplicate total":         complete + "Total window num: 8\n",
		"duplicate completion":    complete + "Highlighted windows: 41\n",
		"prefix failure":          "[Fail] permission denied\n" + complete,
		"suffix failure":          complete + "Error: partial dump\n",
		"unrecognized footer":     strings.Replace(complete, "SingleHand: X[0] Y[0] scale[1]", "unknown footer format", 1),
		"empty table":             windowDump(),
		"nul":                     complete + "\x00",
	}
	for name, output := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := keyboardStateFromWindowDump([]byte(output)); err == nil {
				t.Fatal("inventory uncertainty became a known state")
			}
		})
	}
}

const keyboardBoot = "d210da3d-5ef9-452e-8a04-a659e8fd42f5"

type keyboardToolFixture struct {
	tool, log, hardware, boot, inventory string
}

func keyboardReadTool(t *testing.T, dump string) keyboardToolFixture {
	t.Helper()
	root := t.TempDir()
	f := keyboardToolFixture{log: filepath.Join(root, "commands"), hardware: filepath.Join(root, "hardware"), boot: filepath.Join(root, "boot"), inventory: filepath.Join(root, "inventory")}
	for path, value := range map[string]string{f.hardware: testUDID, f.boot: keyboardBoot, f.inventory: dump} {
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	command := word("sh") + " " + word("-c") + " " + word(keyboardInventoryCommand)
	body := "set -eu\nprintf '%s\\n' \"$*\" >> " + word(f.log) + "\n[ \"$1\" = '-t' ] && [ \"$2\" = 'usb-key' ] && [ \"$3\" = shell ] && [ \"$#\" = 4 ] || exit 12\n" +
		"[ \"$4\" = " + word(command) + " ] || exit 13\ncat " + word(f.hardware) + "; printf " + word(keyboardInventorySeparator) + "; cat " + word(f.inventory) + "\n"
	f.tool = fakeTool(t, body)
	return f
}

func keyboardDevice() contracts.Device {
	return contracts.Device{Platform: "harmony", DeviceID: "phone", DebugTarget: "usb-key", PlatformIdentityRef: "harmony:" + testUDID,
		PreparationID: "prepare_keyboard", SessionID: "session", Epoch: "1"}
}

func nativeKeyboardRegistry(t *testing.T, d contracts.Device, observation providers.RawObservation, log string,
	mutate func(*http.Request, int, any)) *providers.AgentRegistry {
	t.Helper()
	var mu sync.Mutex
	counts := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		counts[r.URL.Path]++
		count := counts[r.URL.Path]
		mu.Unlock()
		file, err := os.OpenFile(log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Error(err)
			return
		}
		_, err = file.WriteString(r.URL.Path + "\n")
		if err != nil {
			t.Error(err)
		}
		_ = file.Close()
		var value any
		switch r.URL.Path {
		case "/v2/hello":
			if request["deviceId"] != d.DeviceID {
				t.Error("hello lost device identity")
			}
			value = &contracts.NativeHello{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: d.DeviceID, Platform: d.Platform, Session: contracts.NativeExecutionStatus{SessionID: d.SessionID, State: "idle"}, Capabilities: map[string]contracts.Capability{}}
		case "/v2/journal":
			t.Error("optional keyboard metadata read historical journal")
			w.WriteHeader(http.StatusInternalServerError)
			return
		case "/v2/observe":
			if request["sessionId"] != d.SessionID {
				t.Error("observe lost native binding")
			}
			copy := observation
			value = &copy
		case "/v2/candidate":
			if request["sessionId"] != d.SessionID {
				t.Error("candidate lost native binding")
			}
			unproven := false
			value = &contracts.NativeCandidate{CaptureSeq: "1", SessionID: d.SessionID,
				AppContext: "dev.vilox.demo", Tree: []contracts.UINode{}, TreeStructure: "hierarchical", TreeComplete: true,
				Viewport:        map[string]any{"physicalSize": []int{1224, 2700}, "logicalSize": []int{1224, 2700}, "orientation": "portrait", "transform": []int{1, 0, 0, 1, 0, 0}},
				KeyboardVisible: &unproven}
		default:
			t.Error("unexpected native operation", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if mutate != nil {
			mutate(r, count, value)
		}
		_ = json.NewEncoder(w).Encode(value)
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		if counts["/v2/journal"] != 0 {
			t.Fatal("keyboard metadata accessed historical journal", counts["/v2/journal"])
		}
	})
	agent, err := providers.NewAgent(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	registry := providers.NewRegistry()
	if err = registry.Bind(d, agent); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = registry.CloseBinding(context.Background(), d) })
	return registry
}

func TestKeyboardCandidateUsesItsOwnCompleteWindowBracket(t *testing.T) {
	for _, scenario := range []string{"shown", "absent", "unavailable", "changed inventory", "changed focus", "changed identity", "cancelled"} {
		t.Run(scenario, func(t *testing.T) {
			d := keyboardDevice()
			dump := windowDump(appWindow, shownKeyboardWindow)
			if scenario == "absent" {
				dump = windowDump(appWindow)
			} else if scenario == "unavailable" {
				dump = "permission denied\n"
			}
			f := keyboardReadTool(t, dump)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			mutate := func(r *http.Request, _ int, _ any) {
				if r.URL.Path != "/v2/candidate" {
					return
				}
				switch scenario {
				case "changed inventory":
					if err := os.WriteFile(f.inventory, []byte(windowDump(appWindow)), 0600); err != nil {
						t.Error(err)
					}
				case "changed focus":
					changed := strings.ReplaceAll(dump, "window: 41", "window: 52")
					if err := os.WriteFile(f.inventory, []byte(changed), 0600); err != nil {
						t.Error(err)
					}
				case "changed identity":
					if err := os.WriteFile(f.hardware, []byte(strings.Repeat("A", 64)), 0600); err != nil {
						t.Error(err)
					}
				case "cancelled":
					cancel()
				}
			}
			got, err := New(f.tool, nativeKeyboardRegistry(t, d, nativeKeyboardCapture(d), f.log, mutate)).ObserveCandidate(ctx, d, providers.CaptureOptions{Keyboard: true})
			switch scenario {
			case "changed inventory", "changed focus":
				if providers.NativeReadFailureCode(err) != "NATIVE_OBSERVATION_CAPTURE_CHANGED" {
					t.Fatal("proven window transition became permanent missing metadata", err)
				}
			case "changed identity":
				if !errors.Is(err, errKeyboardSourceChanged) {
					t.Fatal("candidate adopted another keyboard source", err)
				}
			case "cancelled":
				if !errors.Is(err, context.Canceled) {
					t.Fatal("candidate lost cancellation", err)
				}
			default:
				if err != nil || got.CaptureSeq != "1" || got.AppContext != "dev.vilox.demo" {
					t.Fatal("keyboard read replaced the actual candidate", got, err)
				}
			}
			if scenario == "shown" || scenario == "absent" {
				if got.KeyboardVisible == nil || *got.KeyboardVisible != (scenario == "shown") {
					t.Fatal("candidate omitted known keyboard state", got.KeyboardVisible)
				}
			} else if got.KeyboardVisible != nil {
				t.Fatal("unavailable/different bracket became a known keyboard state", got.KeyboardVisible)
			}
			commands := keyboardCommands(t, f.log)
			if strings.Count(commands, "/v2/candidate") != 1 || strings.Contains(commands, "/v2/observe") {
				t.Fatal("candidate fell back to a screenshot/capture or retried", commands)
			}
			if scenario == "shown" || scenario == "absent" {
				position := 0
				for _, step := range []string{"bm get --udid", "hidumper -s", "/v2/hello", "/v2/candidate", "bm get --udid", "hidumper -s", "/v2/hello"} {
					next := strings.Index(commands[position:], step)
					if next < 0 {
						t.Fatal("candidate omitted its ordered window/identity boundary", step, commands)
					}
					position += next + len(step)
				}
			}
		})
	}
}

func nativeKeyboardCapture(d contracts.Device) providers.RawObservation {
	// Optional unproven metadata must not survive even when the raw producer
	// includes a value. Only the host's complete bracket may publish this field.
	unproven := false
	capture, _ := json.Marshal(map[string]any{"method": "harmony-uitest-bookends-v1", "source": contracts.NativeCaptureSource{SessionID: d.SessionID}, "peerTree": []contracts.UINode{}})
	return providers.RawObservation{AppContext: "dev.vilox.demo", SessionID: d.SessionID,
		CaptureSeq: "1", Screenshot: []byte("native-image"), KeyboardVisible: &unproven, Capture: capture, Projection: "combined"}
}

func requireKeyboardCapture(t *testing.T, got providers.RawObservation, err error) {
	t.Helper()
	if err != nil || got.AppContext != "dev.vilox.demo" || got.CaptureSeq != "1" || string(got.Screenshot) != "native-image" {
		t.Fatal("optional keyboard proof invalidated native capture", err)
	}
}

func keyboardCommands(t *testing.T, log string) string {
	t.Helper()
	commands, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return string(commands)
}

func TestSemanticTreeAndValueReadsDoNotCollectKeyboardInventories(t *testing.T) {
	for _, mode := range []string{"tree", "candidate"} {
		t.Run(mode, func(t *testing.T) {
			d := keyboardDevice()
			// Metadata is deliberately unreadable. It is not a prerequisite for
			// native layout facts, nor may an unproven producer bit survive.
			f := keyboardReadTool(t, "unavailable keyboard inventory")
			observation := nativeKeyboardCapture(d)
			observation.Projection = contracts.ObserveTree
			observation.Screenshot = nil
			observation.Capture, _ = json.Marshal(contracts.NativeCaptureEvidence{Method: "tree-only-v1", Source: contracts.NativeCaptureSource{SessionID: d.SessionID}})
			p := New(f.tool, nativeKeyboardRegistry(t, d, observation, f.log, nil))
			var keyboard *bool
			var err error
			if mode == "tree" {
				var got providers.RawObservation
				got, err = p.Observe(context.Background(), d, contracts.ObserveTree, providers.CaptureOptions{})
				keyboard = got.KeyboardVisible
				if got.CaptureSeq != "1" || got.SessionID != d.SessionID || got.Projection != contracts.ObserveTree {
					t.Fatal("native tree binding changed", got, err)
				}
			} else {
				var got contracts.NativeCandidate
				got, err = p.ObserveCandidate(context.Background(), d, providers.CaptureOptions{})
				keyboard = got.KeyboardVisible
				if got.CaptureSeq != "1" || got.SessionID != d.SessionID || !got.TreeComplete {
					t.Fatal("native value binding changed", got, err)
				}
			}
			if err != nil || keyboard != nil {
				t.Fatal("unrequested keyboard metadata changed semantic read", keyboard, err)
			}
			expected := "/v2/observe\n"
			if mode == "candidate" {
				expected = "/v2/candidate\n"
			}
			if got := keyboardCommands(t, f.log); got != expected {
				t.Fatal("semantic read opened an auxiliary tool or retried native I/O", got)
			}
		})
	}
}

func TestKeyboardObservePinsExactHardwareSessionAndCarrier(t *testing.T) {
	for name, fixture := range map[string]struct {
		dump string
		want bool
	}{"shown": {windowDump(appWindow, shownKeyboardWindow), true}, "absent": {windowDump(appWindow), false}} {
		t.Run(name, func(t *testing.T) {
			d := keyboardDevice()
			f := keyboardReadTool(t, fixture.dump)
			got, err := New(f.tool, nativeKeyboardRegistry(t, d, nativeKeyboardCapture(d), f.log, nil)).Observe(context.Background(), d, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
			requireKeyboardCapture(t, got, err)
			if got.KeyboardVisible == nil || *got.KeyboardVisible != fixture.want {
				t.Fatal("complete bracket lost actual state", got.KeyboardVisible)
			}
			commands := keyboardCommands(t, f.log)
			for needle, count := range map[string]int{"bm get --udid": 2, "'cat'": 0, "hidumper -s": 2, "/v2/hello": 2, "/v2/journal": 0, "/v2/observe": 1} {
				if strings.Count(commands, needle) != count {
					t.Fatalf("read retried or proof omitted: %s\n%s", needle, commands)
				}
			}
			position := 0
			for _, step := range []string{"bm get --udid", "hidumper -s", "/v2/hello", "/v2/observe", "bm get --udid", "hidumper -s", "/v2/hello"} {
				next := strings.Index(commands[position:], step)
				if next < 0 {
					t.Fatalf("missing ordered boundary %s\n%s", step, commands)
				}
				position += next + len(step)
			}
		})
	}
}

func TestKeyboardObserveSeparatesChangedSourceFromUnavailableIdentity(t *testing.T) {
	for _, phase := range []string{"before", "after"} {
		for _, invalid := range []string{"hardware"} {
			t.Run(phase+"/"+invalid, func(t *testing.T) {
				d := keyboardDevice()
				f := keyboardReadTool(t, windowDump(appWindow, shownKeyboardWindow))
				change := func() {
					path, value := f.boot, "014b8ce6-1ba8-4d28-a005-936dbaef6826"
					switch invalid {
					case "hardware":
						path, value = f.hardware, strings.Repeat("A", 64)
					case "missing boot":
						value = ""
					case "malformed boot":
						value = "not-a-boot-id"
					}
					if err := os.WriteFile(path, []byte(value), 0600); err != nil {
						t.Error(err)
					}
				}
				if phase == "before" {
					change()
				}
				mutate := func(r *http.Request, _ int, _ any) {
					if phase == "after" && r.URL.Path == "/v2/observe" {
						change()
					}
				}
				got, err := New(f.tool, nativeKeyboardRegistry(t, d, nativeKeyboardCapture(d), f.log, mutate)).Observe(context.Background(), d, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
				if invalid == "hardware" || invalid == "boot" {
					if !errors.Is(err, errKeyboardSourceChanged) {
						t.Fatal("confirmed change became optional metadata failure", err)
					}
					if phase == "before" && strings.Contains(keyboardCommands(t, f.log), "/v2/observe") {
						t.Fatal("captured from an already changed source")
					}
				} else {
					requireKeyboardCapture(t, got, err)
				}
				if got.KeyboardVisible != nil {
					t.Fatal("unconfirmed boundary became known keyboard state")
				}
			})
		}
	}
	for _, field := range []string{"platformIdentityRef", "debugTarget"} {
		t.Run("missing device field/"+field, func(t *testing.T) {
			d := keyboardDevice()
			switch field {
			case "platformIdentityRef":
				d.PlatformIdentityRef = ""
			case "debugTarget":
				d.DebugTarget = ""
			}
			f := keyboardReadTool(t, windowDump(appWindow, shownKeyboardWindow))
			got, err := New(f.tool, nativeKeyboardRegistry(t, d, nativeKeyboardCapture(d), f.log, nil)).Observe(context.Background(), d, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
			requireKeyboardCapture(t, got, err)
			if got.KeyboardVisible != nil {
				t.Fatal("missing device identity accepted")
			}
		})
	}
}

func TestKeyboardObserveRequiresBothNativeIdentityProofs(t *testing.T) {
	for _, boundary := range []int{1, 2} {
		for name, change := range map[string]func(any){
			"hello device":   func(v any) { v.(*contracts.NativeHello).DeviceID = "other" },
			"hello session":  func(v any) { v.(*contracts.NativeHello).Session.SessionID = "changed" },
			"hello protocol": func(v any) { v.(*contracts.NativeHello).ProtocolVersion = "" },
		} {
			phase := "before"
			if boundary == 2 {
				phase = "after"
			}
			t.Run(phase+"/"+name, func(t *testing.T) {
				d := keyboardDevice()
				f := keyboardReadTool(t, windowDump(appWindow, shownKeyboardWindow))
				mutate := func(r *http.Request, count int, value any) {
					if count == boundary && strings.HasPrefix(name, strings.TrimPrefix(r.URL.Path, "/v2/")+" ") {
						change(value)
					}
				}
				got, err := New(f.tool, nativeKeyboardRegistry(t, d, nativeKeyboardCapture(d), f.log, mutate)).Observe(context.Background(), d, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
				if !errors.Is(err, errKeyboardSourceChanged) || got.KeyboardVisible != nil {
					t.Fatal("mismatching native identity became optional metadata", err)
				}
				if boundary == 1 && strings.Contains(keyboardCommands(t, f.log), "/v2/observe") {
					t.Fatal("captured after failed initial native proof")
				}
			})
		}
	}
}

func TestKeyboardObserveWithoutKernelBootRequiresHardwareAndNativeBookends(t *testing.T) {
	for _, scenario := range []string{"shown", "absent", "before hardware", "after hardware", "before native", "after native"} {
		t.Run(scenario, func(t *testing.T) {
			d := keyboardDevice()
			d.BootIdentity = ""
			dump := windowDump(appWindow, shownKeyboardWindow)
			if scenario == "absent" {
				dump = windowDump(appWindow)
			}
			f := keyboardReadTool(t, dump)
			// Stock devices may deny the kernel read. It must not be attempted
			// or replaced by an invented boot nonce for optional UI metadata.
			if err := os.WriteFile(f.boot, []byte("permission denied"), 0600); err != nil {
				t.Fatal(err)
			}
			changeHardware := func() {
				if err := os.WriteFile(f.hardware, []byte(strings.Repeat("A", 64)), 0600); err != nil {
					t.Error(err)
				}
			}
			if scenario == "before hardware" {
				changeHardware()
			}
			mutate := func(r *http.Request, count int, value any) {
				if scenario == "after hardware" && r.URL.Path == "/v2/observe" {
					changeHardware()
				}
				if r.URL.Path == "/v2/hello" && ((scenario == "before native" && count == 1) || (scenario == "after native" && count == 2)) {
					value.(*contracts.NativeHello).Session.SessionID = "other"
				}
			}
			got, err := New(f.tool, nativeKeyboardRegistry(t, d, nativeKeyboardCapture(d), f.log, mutate)).Observe(context.Background(), d, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
			commands := keyboardCommands(t, f.log)
			if strings.Contains(commands, "'cat'") || d.BootIdentity != "" {
				t.Fatal("optional metadata queried or fabricated a boot identity")
			}
			if scenario == "shown" || scenario == "absent" {
				requireKeyboardCapture(t, got, err)
				if got.KeyboardVisible == nil || *got.KeyboardVisible != (scenario == "shown") {
					t.Fatal("complete live identity bracket lost actual keyboard state", got.KeyboardVisible)
				}
				for needle, count := range map[string]int{"bm get --udid": 2, "hidumper -s": 2, "/v2/hello": 2, "/v2/journal": 0, "/v2/observe": 1} {
					if strings.Count(commands, needle) != count {
						t.Fatalf("missing boundary or read retried: %s\n%s", needle, commands)
					}
				}
			} else if !errors.Is(err, errKeyboardSourceChanged) || got.KeyboardVisible != nil {
				t.Fatal("confirmed change became optional metadata", err)
			}
			if strings.HasPrefix(scenario, "before ") && strings.Contains(commands, "/v2/observe") {
				t.Fatal("captured after initial identity failed")
			}
		})
	}
}

func TestKeyboardMetadataDoesNotInvalidateNativeCaptureWhenUnavailable(t *testing.T) {
	for _, dump := range []string{"permission denied\n", keyboardHeader} {
		t.Run(strings.Split(dump, "\n")[0], func(t *testing.T) {
			d := keyboardDevice()
			f := keyboardReadTool(t, dump)
			got, err := New(f.tool, nativeKeyboardRegistry(t, d, nativeKeyboardCapture(d), f.log, nil)).Observe(context.Background(), d, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
			requireKeyboardCapture(t, got, err)
			if got.KeyboardVisible != nil {
				t.Fatal("unavailable metadata became false")
			}
		})
	}
}

func TestKeyboardReadCancellationDrainsAtEachIdentityBoundary(t *testing.T) {
	for name, boundary := range map[string]int{"before": 1, "after": 2} {
		t.Run(name, func(t *testing.T) {
			d := keyboardDevice()
			f := keyboardReadTool(t, windowDump(appWindow, shownKeyboardWindow))
			entered := make(chan struct{})
			mutate := func(r *http.Request, count int, _ any) {
				if r.URL.Path == "/v2/hello" && count == boundary {
					close(entered)
					<-r.Context().Done()
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			provider := New(f.tool, nativeKeyboardRegistry(t, d, nativeKeyboardCapture(d), f.log, mutate))
			type result struct {
				observation providers.RawObservation
				err         error
			}
			returned := make(chan result, 1)
			go func() {
				got, err := provider.Observe(ctx, d, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
				returned <- result{got, err}
			}()
			// Cancel only after the requested native boundary is actually
			// blocked. Subprocess startup time must not select the test phase.
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("read did not reach its controlled identity boundary")
			}
			cancel()
			select {
			case got := <-returned:
				if !errors.Is(got.err, context.Canceled) || got.observation.KeyboardVisible != nil {
					t.Fatal("cancelled read published a keyboard fact or lost cancellation", got.err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("cancelled native read did not drain")
			}
			commands := keyboardCommands(t, f.log)
			if strings.Count(commands, "/v2/hello") != boundary || strings.Count(commands, "/v2/observe") != boundary-1 || strings.Count(commands, "hidumper -s") != boundary {
				t.Fatal("cancelled read continued querying or retried its metadata", commands)
			}
		})
	}
}

func TestKeyboardWindowReadSharesTheNativeReadDeadline(t *testing.T) {
	d := keyboardDevice()
	f := keyboardReadTool(t, windowDump(appWindow, shownKeyboardWindow))
	body, err := os.ReadFile(f.tool)
	if err != nil {
		t.Fatal(err)
	}
	// Each real tool reply takes longer than the removed independent 3s cap,
	// but both bookends and the native capture fit the original 10s read limit.
	body = []byte(strings.ReplaceAll(string(body), "cat "+word(f.inventory), "sleep 3.1; cat "+word(f.inventory)))
	if err := os.WriteFile(f.tool, body, 0700); err != nil {
		t.Fatal(err)
	}
	got, err := New(f.tool, nativeKeyboardRegistry(t, d, nativeKeyboardCapture(d), f.log, nil)).Observe(context.Background(), d, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	requireKeyboardCapture(t, got, err)
	if got.KeyboardVisible == nil || !*got.KeyboardVisible {
		t.Fatal("complete in-budget window evidence became unknown", got.KeyboardVisible)
	}
	commands := keyboardCommands(t, f.log)
	if strings.Count(commands, "hidumper -s") != 2 || strings.Count(commands, "/v2/observe") != 1 {
		t.Fatal("read retried instead of completing its one capture", commands)
	}
}

func TestKeyboardObserveCannotAttachMetadataToChangedNativeCapture(t *testing.T) {
	for _, identity := range []string{"session", "capture-session"} {
		t.Run(identity, func(t *testing.T) {
			d := keyboardDevice()
			f := keyboardReadTool(t, windowDump(appWindow, shownKeyboardWindow))
			mutate := func(r *http.Request, _ int, value any) {
				if r.URL.Path != "/v2/observe" {
					return
				}
				capture := value.(*providers.RawObservation)
				if identity == "session" {
					capture.SessionID = "other"
				} else {
					var evidence contracts.NativeCaptureEvidence
					_ = contracts.DecodeJSON(capture.Capture, &evidence)
					evidence.Source.SessionID = "other"
					capture.Capture, _ = json.Marshal(evidence)
				}
			}
			got, err := New(f.tool, nativeKeyboardRegistry(t, d, nativeKeyboardCapture(d), f.log, mutate)).Observe(context.Background(), d, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
			if !errors.Is(err, errKeyboardSourceChanged) || got.KeyboardVisible != nil || strings.Count(keyboardCommands(t, f.log), "hidumper -s") != 1 {
				t.Fatal("changed native identity accepted keyboard metadata")
			}
		})
	}
}

func TestKeyboardObserveRequiresIdenticalCompleteWindowBookends(t *testing.T) {
	shown := windowDump(appWindow, shownKeyboardWindow)
	for name, after := range map[string]string{
		"keyboard disappeared":            windowDump(appWindow),
		"same boolean different IME":      strings.Replace(shown, "700 52", "700 53", 1),
		"same boolean different geometry": strings.Replace(shown, "0 1700", "0 1600", 1),
		"same boolean different focus":    strings.Replace(shown, "Focus window: 41", "Focus window: 52", 1),
		"incomplete after":                keyboardHeader,
		"denied after":                    "permission denied\n",
		"CRLF normalized":                 strings.ReplaceAll(shown, "\n", "\r\n"),
	} {
		t.Run(name, func(t *testing.T) {
			d := keyboardDevice()
			f := keyboardReadTool(t, shown)
			mutate := func(r *http.Request, _ int, _ any) {
				if r.URL.Path == "/v2/observe" {
					if err := os.WriteFile(f.inventory, []byte(after), 0600); err != nil {
						t.Error(err)
					}
				}
			}
			got, err := New(f.tool, nativeKeyboardRegistry(t, d, nativeKeyboardCapture(d), f.log, mutate)).Observe(context.Background(), d, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
			changed := name == "keyboard disappeared" || strings.HasPrefix(name, "same boolean")
			if changed {
				if providers.NativeReadFailureCode(err) != "NATIVE_OBSERVATION_CAPTURE_CHANGED" {
					t.Fatal("proven window transition became permanent missing metadata", err)
				}
			} else {
				requireKeyboardCapture(t, got, err)
			}
			if name == "CRLF normalized" {
				if got.KeyboardVisible == nil || !*got.KeyboardVisible {
					t.Fatal("line-ending normalization lost complete matching inventories")
				}
			} else if got.KeyboardVisible != nil {
				t.Fatal("different supported inventories collapsed into the same known bool")
			}
			commands := keyboardCommands(t, f.log)
			if strings.Count(commands, "hidumper -s") != 2 || strings.Count(commands, "/v2/observe") != 1 || strings.Count(commands, "/v2/hello") != 2 {
				t.Fatal("inventory read was skipped or retried", commands)
			}
		})
	}
}

func TestKeyboardObserveRetainsConfirmedSourceChangeWhenMetadataIsUnavailable(t *testing.T) {
	d := keyboardDevice()
	f := keyboardReadTool(t, "permission denied\n")
	mutate := func(r *http.Request, _ int, _ any) {
		if r.URL.Path == "/v2/observe" {
			if err := os.WriteFile(f.hardware, []byte(strings.Repeat("A", 64)), 0600); err != nil {
				t.Error(err)
			}
		}
	}
	_, err := New(f.tool, nativeKeyboardRegistry(t, d, nativeKeyboardCapture(d), f.log, mutate)).Observe(context.Background(), d, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if !errors.Is(err, errKeyboardSourceChanged) {
		t.Fatal("failed metadata swallowed positively observed source change", err)
	}
}

func TestKeyboardCombinedInventoryRequiresCompleteFramingAndSuccessfulCommands(t *testing.T) {
	for _, scenario := range []string{"failed WM", "wrong hardware and failed WM", "missing separator", "duplicate separator", "duplicate identity"} {
		t.Run(scenario, func(t *testing.T) {
			d := keyboardDevice()
			f := keyboardReadTool(t, windowDump(appWindow, shownKeyboardWindow))
			body, err := os.ReadFile(f.tool)
			if err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "failed WM", "wrong hardware and failed WM":
				body = append(body, []byte("exit 9\n")...)
				if scenario == "wrong hardware and failed WM" {
					if err := os.WriteFile(f.hardware, []byte(strings.Repeat("A", 64)), 0600); err != nil {
						t.Fatal(err)
					}
				}
			case "missing separator":
				body = []byte(strings.Replace(string(body), "printf "+word(keyboardInventorySeparator), "printf '\\n'", 1))
			case "duplicate separator":
				body = append(body, []byte("printf "+word(keyboardInventorySeparator)+"\n")...)
			case "duplicate identity":
				if err := os.WriteFile(f.hardware, []byte(testUDID+"\n"+testUDID), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(f.tool, body, 0700); err != nil {
				t.Fatal(err)
			}
			got, err := New(f.tool, nativeKeyboardRegistry(t, d, nativeKeyboardCapture(d), f.log, nil)).Observe(context.Background(), d, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
			if scenario == "wrong hardware and failed WM" {
				if !errors.Is(err, errKeyboardSourceChanged) || strings.Contains(keyboardCommands(t, f.log), "/v2/observe") {
					t.Fatal("failed WM hid a positive source change", err)
				}
			} else {
				requireKeyboardCapture(t, got, err)
			}
			if got.KeyboardVisible != nil {
				t.Fatal("failed or unframed command established keyboard state")
			}
		})
	}
}

func TestKeyboardObserveCancellationStartsNoLaterRead(t *testing.T) {
	for _, phase := range []string{"before", "hello", "native"} {
		t.Run(phase, func(t *testing.T) {
			d := keyboardDevice()
			f := keyboardReadTool(t, windowDump(appWindow, shownKeyboardWindow))
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			if phase == "before" {
				cancel()
			}
			mutate := func(r *http.Request, _ int, _ any) {
				if phase == "hello" && r.URL.Path == "/v2/hello" || phase == "native" && r.URL.Path == "/v2/observe" {
					cancel()
				}
			}
			_, err := New(f.tool, nativeKeyboardRegistry(t, d, nativeKeyboardCapture(d), f.log, mutate)).Observe(ctx, d, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
			if !errors.Is(err, context.Canceled) {
				t.Fatal("canceled observation did not preserve cancellation", err)
			}
			commands := ""
			if raw, readErr := os.ReadFile(f.log); readErr == nil {
				commands = string(raw)
			}
			wantNative, wantWM := 0, 0
			if phase != "before" {
				wantWM = 1
			}
			if phase == "native" {
				wantNative = 1
			}
			if strings.Count(commands, "/v2/observe") != wantNative || strings.Count(commands, "hidumper -s") != wantWM || strings.Count(commands, "/v2/hello") > 1 {
				t.Fatal("cancellation started a subsequent capture or WM/identity probe", commands)
			}
		})
	}
}

func TestKeyboardWindowInventoryDecodesActualFullWidthScaleColumns(t *testing.T) {
	// Actual API26 WMS formatting from ALN-AL80: neither scale value leaves a
	// separator. A background App's animation must not erase keyboard metadata.
	transforms := " [ 0       0       ] [ 0.6253970.6246320.5     0.5     ]"
	for _, shown := range []bool{false, true} {
		keyboard := shownKeyboardWindow
		if !shown {
			keyboard = strings.Replace(keyboard, "0 8 0 [", "0 -1 0 [", 1)
		}
		raw := strings.Replace(windowDump(appWindow, keyboard), keyboardHeader, keyboardHeader+" [ OffsetX OffsetY ] [ ScaleX ScaleY PivotX PivotY ]", 1)
		for _, row := range []string{appWindow, keyboard} {
			raw = strings.Replace(raw, row, row+transforms, 1)
		}
		got, err := keyboardStateFromWindowDump([]byte(raw))
		if err != nil || got != shown {
			t.Fatal(shown, got, err)
		}
		for _, bad := range []string{
			strings.Replace(raw, "0.6253970.624632", "0.625390.624632", 1),
			strings.Replace(raw, "0.6253970.624632", "0.625397NaN     ", 1),
			strings.Replace(raw, "0.6253970.624632", "0.6253 70.624632", 1),
		} {
			if _, err := keyboardStateFromWindowDump([]byte(bad)); err == nil {
				t.Fatal("malformed fixed-width columns accepted")
			}
		}
	}
}

func TestKeyboardWindowInventoryReadsCompleteAPI26PhysicalDump(t *testing.T) {
	raw, err := os.ReadFile("testdata/window_manager_api26_hidden.txt")
	if err != nil {
		t.Fatal(err)
	}
	visible, err := keyboardStateFromWindowDump(raw)
	if err != nil || visible {
		t.Fatal("actual background input-method window was not recognized as hidden", visible, err)
	}
}
