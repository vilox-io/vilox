//go:build darwin && cgo

package orchestrator

// These tests run the real local Apple Vision recognizer over synthetic PNGs
// through Authority, SQLite and evidence publication. They do not certify a
// native device. Other hosts cannot run this Apple-framework integration.
import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/testsupport/device"
	"encoding/json"
	"errors"
	"image/png"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

type screenTextCaptureProvider struct {
	*testdevice.Provider
	image        []byte
	sensitive    bool
	unstableMask bool
	reads        atomic.Int32
	afterCapture func(int32) error
}

// Project each independently materialized raw bookend into this OCR fixture's
// image coordinates. Only the first region is sensitive, so moving its peer
// changes the actual mask region rather than being hidden by overlapping masks.
func screenTextFixtureTree(nodes []contracts.UINode, sensitive bool) []contracts.UINode {
	result := make([]contracts.UINode, len(nodes))
	for index, node := range nodes {
		visible := true
		node.Text = "PLATFORM TREE HAS DIFFERENT TEXT"
		node.Package = "dev.vilox.fixture"
		node.Bounds = []int64{0, 0, 700, 180}
		node.Sensitive = sensitive && index == 0
		node.Enabled, node.Visible = true, &visible
		node.Children = screenTextFixtureTree(node.Children, false)
		result[index] = node
	}
	return result
}

func (p *screenTextCaptureProvider) Observe(ctx context.Context, d contracts.Device) (providers.RawObservation, error) {
	observation, err := p.Provider.Observe(ctx, d)
	if err != nil {
		return observation, err
	}
	read := p.reads.Add(1)
	var capture contracts.NativeCaptureEvidence
	if err := contracts.DecodeJSON(observation.Capture, &capture); err != nil {
		return observation, err
	}
	observation.Screenshot = p.image
	observation.Viewport = map[string]any{"physicalSize": []int{700, 180}, "logicalSize": []int{700, 180}, "orientation": "landscape", "transform": []int{1, 0, 0, 1, 0, 0}}
	observation.Tree = screenTextFixtureTree(observation.Tree, p.sensitive)
	capture.PeerTree = screenTextFixtureTree(capture.PeerTree, p.sensitive)
	if p.unstableMask {
		capture.PeerTree[0].Bounds[0] = 1
	}
	observation.Capture, err = json.Marshal(capture)
	if err != nil {
		return observation, err
	}
	if p.afterCapture != nil {
		if err := p.afterCapture(read); err != nil {
			return observation, err
		}
	}
	return observation, nil
}

func screenTextAttempt(t *testing.T) (*Orchestrator, *boundaryKeys, *screenTextCaptureProvider, contracts.Attempt) {
	t.Helper()
	o, keys, workspace := boundaryOrchestrator(t)
	base, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { base.Close() })
	image, err := os.ReadFile("../screentext/testdata/text.png")
	if err != nil {
		t.Fatal(err)
	}
	p := &screenTextCaptureProvider{Provider: base, image: image}
	o.Authority = authority.New(o.Store, o.Evidence, o.Privacy, []providers.Provider{p})
	ctx := context.Background()
	if _, err = o.Authority.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = o.Authority.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	hold, err := o.Authority.Acquire(ctx, "w", "fake-device", "r", "run")
	if err != nil {
		t.Fatal(err)
	}
	attempt := contracts.Attempt{AttemptID: "a", RunID: "r", DeviceID: hold.DeviceID, HoldID: hold.HoldID, DefinitionHash: "d", Lifecycle: "running", EvidenceComplete: true}
	for _, doc := range []struct {
		kind, id string
		value    any
	}{
		{"run", "r", contracts.Run{RunID: "r", WorkspaceID: "w", Kind: "exploration", DefinitionHash: "d"}},
		{"exploration_definition", "d", ExplorationDefinition{Workspace: workspace}},
		{"attempt", "a", attempt},
	} {
		if err := o.Store.Put(ctx, doc.kind, doc.id, "w", doc.value); err != nil {
			t.Fatal(err)
		}
	}
	return o, keys, p, attempt
}

func screenTextParams() map[string]any {
	return map[string]any{"config": map[string]any{"languages": []string{"en-US"}, "revision": 3, "recognitionLevel": "accurate", "languageCorrection": false, "minimumTextHeight": 0}, "timeoutMs": 30000}
}

func screenTextOp(ctx context.Context, o *Orchestrator, attempt contracts.Attempt, params map[string]any) (any, error) {
	principal := authz.Principal{Kind: "worker", AttemptID: attempt.AttemptID, Scopes: []string{"attempt"}, Workspaces: []string{"w"}}
	return o.Op(ctx, principal, "w", attempt.AttemptID, "screen.read", params)
}

func assertScreenTextReservationsReleased(t *testing.T, o *Orchestrator) {
	t.Helper()
	state := o.Store.EvidenceState()
	state.ReadGate.Lock()
	defer state.ReadGate.Unlock()
	if state.ReadBytes != 0 || len(state.WorkspaceReadBytes) != 0 {
		t.Fatal("screen.read retained its screenshot read reservation", state.ReadBytes, state.WorkspaceReadBytes)
	}
}

func TestScreenTextOpRecognizesExactMaskedCaptureAndLinksAttemptEvidence(t *testing.T) {
	for _, sensitive := range []bool{false, true} {
		name := "visible-text"
		if sensitive {
			name = "fully-masked-text"
		}
		t.Run(name, func(t *testing.T) {
			o, keys, provider, attempt := screenTextAttempt(t)
			provider.sensitive = sensitive
			var original contracts.Observation
			observed := afterScreenTextObservation(t, o, keys, func() error {
				rows, err := o.Store.List(context.Background(), "observation", "w")
				if err != nil {
					return err
				}
				if len(rows) != 1 {
					return errors.New("fixture did not retain exactly one capture")
				}
				return contracts.DecodeJSON(rows[0], &original)
			})
			value, err := screenTextOp(context.Background(), o, attempt, screenTextParams())
			observed()
			if err != nil {
				t.Fatal(err)
			}
			assertScreenTextReservationsReleased(t, o)
			if err := contracts.Validate("ScreenTextReadResult", value); err != nil {
				t.Fatal("public response violates canonical schema", err)
			}
			raw, err := json.Marshal(value)
			var result contracts.ScreenTextReadResult
			if err != nil || json.Unmarshal(raw, &result) != nil {
				t.Fatal("invalid response", err)
			}
			var observation contracts.Observation
			if _, err := o.Store.GetInWorkspace(context.Background(), "observation", result.ObservationID, "w", &observation); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(observation, original) || result.ObservationID != original.ObsID {
				t.Fatal("OCR refreshed or replaced its original observation identity or capture interval", observation, original)
			}
			if provider.reads.Load() != 1 || result.CaptureSeq != observation.CaptureSeq || result.DeviceID != attempt.DeviceID || result.DeviceID != observation.DeviceID || result.AppContext != observation.AppContext || result.ScreenshotRef != observation.ScreenshotRef || observation.Mask != "masked" || !observation.AfterSettled || result.Width != 700 || result.Height != 180 || result.Source != "apple-vision" {
				t.Fatal("OCR result is detached from its real settled capture", result, observation)
			}
			shot, item, release, err := o.Evidence.ReadOwned(context.Background(), result.ScreenshotRef, "w", "test", false)
			if err != nil {
				t.Fatal(err)
			}
			release()
			if result.ImageHash != privacy.Hash(shot) || result.ImageHash != item.Hash || result.ImageHash != observation.ContentHash {
				t.Fatal("OCR was not bound to the exact stored screenshot bytes")
			}
			text := ""
			for _, line := range result.Lines {
				text += line.Text
				if len(line.Bounds) != 4 || line.Bounds[0] < 0 || line.Bounds[1] < 0 || line.Bounds[2] > 700 || line.Bounds[3] > 180 || line.Bounds[2] <= line.Bounds[0] || line.Bounds[3] <= line.Bounds[1] {
					t.Fatal("OCR target has invalid screenshot geometry", line)
				}
			}
			if sensitive {
				if len(result.Lines) != 0 || bytes.Equal(provider.image, shot) {
					t.Fatal("OCR read sensitive source pixels instead of the actual masked screenshot", text)
				}
				image, err := png.Decode(bytes.NewReader(shot))
				if err != nil {
					t.Fatal(err)
				}
				r, g, b, _ := image.At(350, 90).RGBA()
				if r != 0 || g != 0 || b != 0 {
					t.Fatal("sensitive screenshot region was not masked")
				}
			} else if !strings.Contains(text, "VILOX SEARCH") || strings.Contains(text, "PLATFORM TREE") {
				t.Fatal("OCR did not recognize the actual image independently of the native tree", text)
			}
			if _, err := o.Store.Get(context.Background(), "attempt", attempt.AttemptID, &attempt); err != nil {
				t.Fatal(err)
			}
			if len(attempt.EvidenceRefs) != 3 || !contains(attempt.EvidenceRefs, observation.TreeRef) || !contains(attempt.EvidenceRefs, result.ScreenshotRef) || !contains(attempt.EvidenceRefs, result.EvidenceID) {
				t.Fatal("attempt lost its screenshot, tree or OCR evidence", attempt.EvidenceRefs)
			}
			stored, proof, release, err := o.Evidence.ReadOwned(context.Background(), result.EvidenceID, "w", "test", false)
			if err != nil {
				t.Fatal(err)
			}
			release()
			var saved contracts.ScreenTextReadResult
			if json.Unmarshal(stored, &saved) != nil || proof.Kind != "screen_text" || proof.WorkspaceID != "w" || proof.Mask != "masked" || privacy.Hash(stored) != proof.Hash {
				t.Fatal("durable OCR evidence disagrees with public identity", string(stored), proof)
			}
			// Evidence cannot contain its own eventual ID. Every recognition
			// fact, including config and lines, must otherwise be identical.
			saved.EvidenceID = result.EvidenceID
			if !reflect.DeepEqual(saved, result) {
				t.Fatal("public OCR response differs from the durable recognition", saved, result)
			}
			otherWorkspace, err := o.Workspace(context.Background(), "w")
			if err != nil {
				t.Fatal(err)
			}
			otherWorkspace.WorkspaceID = "other"
			if err := o.Store.Put(context.Background(), "workspace", "other", "other", otherWorkspace); err != nil {
				t.Fatal(err)
			}
			if _, _, release, err := o.Evidence.ReadOwned(context.Background(), result.EvidenceID, "other", "test", false); err == nil || err.Error() != "FORBIDDEN" {
				if release != nil {
					release()
				}
				t.Fatal("OCR evidence crossed workspace ownership", err)
			}
			assertScreenTextReservationsReleased(t, o)
		})
	}
}

// The existing memory-key fixture marks a real privacy boundary after the
// observation has committed. This avoids sleeps and never replaces OCR or the
// evidence implementation with a test seam.
func afterScreenTextObservation(t *testing.T, o *Orchestrator, keys *boundaryKeys, action func() error) func() {
	t.Helper()
	done := make(chan error, 1)
	var boundary func()
	boundary = func() {
		rows, err := o.Store.List(context.Background(), "observation", "w")
		if err != nil {
			done <- err
			return
		}
		if len(rows) != 0 {
			done <- action()
			return
		}
		keys.mu.Lock()
		keys.afterSecret = boundary
		keys.mu.Unlock()
	}
	keys.mu.Lock()
	keys.afterSecret = boundary
	keys.mu.Unlock()
	return func() {
		t.Helper()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal("capture boundary action failed", err)
			}
		default:
			t.Fatal("screen.read did not reach the persisted observation boundary")
		}
	}
}

func assertNoScreenTextResult(t *testing.T, o *Orchestrator, value any, err error) {
	t.Helper()
	raw, marshalErr := json.Marshal(value)
	if err == nil || marshalErr != nil || string(raw) != "null" {
		t.Fatal("failed OCR published a usable result", value, err, marshalErr)
	}
	rows, listErr := o.Store.List(context.Background(), "evidence", "w")
	if listErr != nil {
		t.Fatal(listErr)
	}
	for _, row := range rows {
		var item contracts.EvidenceItem
		if err := json.Unmarshal(row, &item); err != nil {
			t.Fatal(err)
		}
		if item.Kind == "screen_text" {
			t.Fatal("failed OCR published a usable text artifact", item)
		}
	}
	assertScreenTextReservationsReleased(t, o)
}

func TestScreenTextOpRejectsCancelledInvalidAndUnverifiedCaptures(t *testing.T) {
	for _, condition := range []string{"invalid-config", "caller-cancelled", "run-cancelled", "unsupported-revision", "unstable-mask", "unsettled-capture"} {
		t.Run(condition, func(t *testing.T) {
			o, _, provider, attempt := screenTextAttempt(t)
			ctx := context.Background()
			params := screenTextParams()
			wantReads := int32(0)
			switch condition {
			case "invalid-config":
				delete(params["config"].(map[string]any), "revision")
			case "caller-cancelled":
				cancelled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = cancelled
			case "run-cancelled":
				var run contracts.Run
				if _, err := o.Store.Get(ctx, "run", attempt.RunID, &run); err != nil {
					t.Fatal(err)
				}
				run.CancelRequested = true
				if err := o.Store.Put(ctx, "run", run.RunID, "w", run); err != nil {
					t.Fatal(err)
				}
			case "unsupported-revision":
				params["config"].(map[string]any)["revision"] = 100
				wantReads = 1
			case "unstable-mask":
				provider.sensitive, provider.unstableMask = true, true
				wantReads = 1
			case "unsettled-capture":
				provider.afterCapture = func(read int32) error {
					if read != 1 {
						return nil
					}
					hold, err := o.Authority.Hold(ctx, attempt.HoldID, "w")
					if err != nil {
						return err
					}
					return o.Authority.StopOwned(ctx, "w", hold)
				}
				wantReads = 1
			}
			value, err := screenTextOp(ctx, o, attempt, params)
			assertNoScreenTextResult(t, o, value, err)
			if provider.reads.Load() != wantReads {
				t.Fatal("rejected operation captured or retried unexpectedly", provider.reads.Load(), wantReads)
			}
			if condition == "unsupported-revision" && !strings.Contains(err.Error(), "UNSUPPORTED") || condition == "unstable-mask" && err.Error() != "OBSERVATION_NATIVE_VALIDATION_FAILED" || condition == "unsettled-capture" && err.Error() != "AGENT_OBSERVATION_UNVERIFIED" || condition == "run-cancelled" && err.Error() != "ATTEMPT_CANCELLED" || condition == "caller-cancelled" && !errors.Is(err, context.Canceled) {
				t.Fatal("operation did not fail at the intended boundary", err)
			}
			if condition == "unstable-mask" {
				if cause := errors.Unwrap(err); cause == nil || cause.Error() != "NATIVE_CAPTURE_PEER_MISMATCH" {
					t.Fatal("different raw sensitive regions did not fail at native peer validation", err)
				}
				rows, err := o.Store.List(ctx, "observation", "w")
				if err != nil || len(rows) != 0 {
					t.Fatal("mismatched bookends published an observation", len(rows), err)
				}
			}
		})
	}
}

func TestScreenTextOpDoesNotPublishAfterCaptureInvalidationCancellationOrEvidenceFailure(t *testing.T) {
	for _, condition := range []string{"control-invalidated", "privacy-invalidated", "caller-cancelled", "publisher-closed"} {
		t.Run(condition, func(t *testing.T) {
			o, keys, provider, attempt := screenTextAttempt(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			observed := afterScreenTextObservation(t, o, keys, func() error {
				switch condition {
				case "control-invalidated":
					hold, err := o.Authority.Hold(context.Background(), attempt.HoldID, "w")
					if err != nil {
						return err
					}
					return o.Authority.StopOwned(context.Background(), "w", hold)
				case "caller-cancelled":
					cancel()
				case "privacy-invalidated":
					workspace, err := o.Workspace(context.Background(), "w")
					if err != nil {
						return err
					}
					workspace.Privacy["sensitiveHeaders"] = []string{"X-Changed-Privacy"}
					return o.Store.Put(context.Background(), "workspace", "w", "w", workspace)
				case "publisher-closed":
					return o.Evidence.Close(context.Background())
				}
				return nil
			})
			value, err := screenTextOp(ctx, o, attempt, screenTextParams())
			observed()
			assertNoScreenTextResult(t, o, value, err)
			if provider.reads.Load() != 1 {
				t.Fatal("failed OCR recaptured a different image", provider.reads.Load())
			}
			if condition == "control-invalidated" && err.Error() != "STALE_OBSERVATION" || condition == "privacy-invalidated" && err.Error() != "EVIDENCE_PRIVACY_POLICY_CHANGED" || condition == "caller-cancelled" && !errors.Is(err, context.Canceled) || condition == "publisher-closed" && err.Error() != "EVIDENCE_PUBLISHER_CLOSED" {
				t.Fatal("OCR error was swallowed or changed", err)
			}
			if _, err := o.Store.Get(context.Background(), "attempt", attempt.AttemptID, &attempt); err != nil {
				t.Fatal(err)
			}
			if len(attempt.EvidenceRefs) != 2 {
				t.Fatal("failed OCR discarded the actual source observation evidence", attempt.EvidenceRefs)
			}
		})
	}
}
