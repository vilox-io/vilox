package orchestrator

import (
	"context"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
)

func TestTextReadingReusesCapturePreservesCropAndDoesNotDispatchInput(t *testing.T) {
	o, _, attempt := liveAgentAttempt(t)
	ctx := context.Background()
	observation, err := o.agentObservation(ctx, "w", attempt, contracts.ObservePixels)
	if err != nil {
		t.Fatal(err)
	}
	before, err := o.Store.List(ctx, "observation", "w")
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		file, _, err := r.FormFile("image_file")
		if err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		defer file.Close()
		shape, err := png.DecodeConfig(file)
		if err != nil || shape.Width != 110 || shape.Height != 40 {
			t.Error("wrong ROI", shape, err)
		}
		w.Write([]byte(`{"0":{"rec_txt":"账户 9007199254740993","dt_boxes":[[1,2],[108,2],[108,38],[1,38]],"score":0.88}}`))
	}))
	defer server.Close()
	_, err = configureModelConnection(ctx, o.Model, "w", model.Config{ConnectionID: "reader", Protocol: "rapidocr-api", Provider: "local", Endpoint: server.URL, Model: "deployed-ocr"}, model.ReadTextCapability)
	if err != nil {
		t.Fatal(err)
	}
	result, err := o.readText(ctx, "w", attempt, contracts.AttemptAgentReadTextParams{ObservationID: observation.ObsID, Bounds: []int64{10, 20, 120, 60}})
	if err != nil {
		t.Fatal(err)
	}
	if result.ObservationID != observation.ObsID || result.CaptureSeq != observation.CaptureSeq || result.Reader.Kind != "ocr" || result.Reader.ConfiguredModel != "deployed-ocr" || result.EvidenceID == "" || result.Lines[0].Polygon[0][0] != 11 || result.Lines[0].Polygon[0][1] != 22 {
		t.Fatal(result)
	}
	if err := contracts.Validate("TextReading", result); err != nil {
		t.Fatal(err)
	}
	after, err := o.Store.List(ctx, "observation", "w")
	if err != nil || len(after) != len(before) {
		t.Fatal("reused frame recaptured", len(before), len(after), err)
	}
	inputs, err := o.Store.List(ctx, "input", "w")
	if err != nil || len(inputs) != 0 {
		t.Fatal("reading dispatched input", len(inputs), err)
	}
	raw, _, release, err := o.Evidence.ReadOwned(ctx, result.EvidenceID, "w")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var saved contracts.TextReading
	if err := json.Unmarshal(raw, &saved); err != nil || saved.Lines[0].Text != "账户 9007199254740993" || saved.Frame.SourceScreenshotRef != observation.ScreenshotRef {
		t.Fatal(saved, err)
	}
	foreign := attempt
	foreign.DeviceID = "other-device"
	if _, err := o.readText(ctx, "w", foreign, contracts.AttemptAgentReadTextParams{ObservationID: observation.ObsID}); err == nil {
		t.Fatal("foreign capture accepted")
	}
	if calls.Load() != 1 {
		t.Fatal("invalid request reached reader", calls.Load())
	}
}

func TestTextReaderMissingPurposeDoesNotFallbackToVisionOrCapture(t *testing.T) {
	o, _, attempt := liveAgentAttempt(t)
	configureAgentModel(t, o, "vision", "http://127.0.0.1:1")
	if _, err := o.readText(context.Background(), "w", attempt, contracts.AttemptAgentReadTextParams{}); err == nil || err.Error() != "MODEL_CAPABILITY_NOT_CONFIGURED" {
		t.Fatal(err)
	}
	rows, err := o.Store.List(context.Background(), "observation", "w")
	if err != nil || len(rows) != 0 {
		t.Fatal("missing reader captured device", len(rows), err)
	}
}
