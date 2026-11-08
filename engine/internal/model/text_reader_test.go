package model

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func textImage(t *testing.T) []byte {
	t.Helper()
	var body bytes.Buffer
	if err := png.Encode(&body, image.NewNRGBA(image.Rect(0, 0, 100, 60))); err != nil {
		t.Fatal(err)
	}
	return body.Bytes()
}

func TestTextReaderPreservesOriginalImageTextAndProviderConfidence(t *testing.T) {
	for _, protocol := range []string{"rapidocr-api", "openai-responses", "chat-completions", "anthropic-messages"} {
		t.Run(protocol, func(t *testing.T) {
			g, workspace := setupModel(t)
			image := textImage(t)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && protocol == "anthropic-messages" {
					io.WriteString(w, `{"id":"configured","max_tokens":4096}`)
					return
				}
				calls.Add(1)
				if protocol == "rapidocr-api" {
					file, _, err := r.FormFile("image_file")
					if err != nil {
						t.Error(err)
						w.WriteHeader(400)
						return
					}
					defer file.Close()
					data, err := io.ReadAll(file)
					if err != nil || !bytes.Equal(data, image) {
						t.Error("original image changed", err)
					}
					io.WriteString(w, `{"0":{"rec_txt":" 账户 9007199254740993 ","dt_boxes":[[10,12],[80,12],[80,48],[10,48]],"score":0}}`)
					return
				}
				var body map[string]any
				if json.NewDecoder(r.Body).Decode(&body) != nil {
					t.Error("bad request")
				}
				raw, _ := json.Marshal(body)
				if !strings.Contains(string(raw), base64.StdEncoding.EncodeToString(image)) || body["questions"] != nil {
					t.Error("text reading used decision protocol or lost image")
				}
				answer := `{"status":"recognized","lines":[{"text":" 账户 9007199254740993 ","polygon":[[0.1,0.2],[0.8,0.2],[0.8,0.8],[0.1,0.8]]}]}`
				if protocol == "openai-responses" {
					json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{responseMessage(answer)}})
				} else if protocol == "chat-completions" {
					json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": answer}}}})
				} else {
					json.NewEncoder(w).Encode(map[string]any{"stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": answer}}})
				}
			}))
			defer server.Close()
			config := boundaryConfig(workspace, server.URL)
			config.Protocol = protocol
			if protocol == "anthropic-messages" {
				config.Model = "configured"
				config.Endpoint += "/v1/messages"
			}
			result, err := g.ReadText(context.Background(), workspace, "attempt", config, &Session{Started: time.Now()}, image)
			if err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 || result.Status != "recognized" || len(result.Lines) != 1 || result.Lines[0].Text != " 账户 9007199254740993 " || result.Lines[0].Polygon[2][0] != 80 || result.Lines[0].Polygon[2][1] != 48 {
				t.Fatal(result, calls.Load())
			}
			if protocol == "rapidocr-api" {
				if result.Lines[0].Confidence == nil || *result.Lines[0].Confidence != 0 {
					t.Fatal("actual zero confidence lost")
				}
			} else if result.Lines[0].Confidence != nil {
				t.Fatal("invented VLM confidence")
			}
		})
	}
}

func TestRapidTextRejectsErrorsAndInvalidGeometryWithoutTreatingThemAsAbsence(t *testing.T) {
	for _, body := range []string{`null`, `[]`, `{"error":"failed"}`, `{"1":{"rec_txt":"x","dt_boxes":[[1,1],[2,1],[2,2],[1,2]],"score":1}}`,
		`{"0":{"rec_txt":"x","dt_boxes":[[1,1],[101,1],[2,2],[1,2]],"score":1}}`,
		`{"0":{"rec_txt":"x","dt_boxes":[[1,1],[2,1],[2,2],[1,2]]}}`,
		`{"0":{"rec_txt":"x","dt_boxes":[[1,1],[2,1],[2,2],[1,2]],"score":1.1}}`} {
		if _, err := decodeRapidText([]byte(body), 100, 60); err == nil {
			t.Fatal("invalid response accepted", body)
		}
	}
	value, err := decodeRapidText([]byte(`{}`), 100, 60)
	if err != nil || value.Status != "empty" || len(value.Lines) != 0 {
		t.Fatal(value, err)
	}
}

func TestTextReadingIsCancelledNeverRetriedAndForbiddenDuringQualification(t *testing.T) {
	g, workspace := setupModel(t)
	entered := make(chan struct{})
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		close(entered)
		io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	defer server.Close()
	config := boundaryConfig(workspace, server.URL)
	config.Protocol = "rapidocr-api"
	if _, err := g.ReadText(WithoutInference(context.Background()), workspace, "attempt", config, &Session{}, textImage(t)); err == nil || err.Error() != "MODEL_CALLS_FORBIDDEN" || calls.Load() != 0 {
		t.Fatal(err, calls.Load())
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	image := textImage(t)
	go func() { _, err := g.ReadText(ctx, workspace, "attempt", config, &Session{}, image); done <- err }()
	<-entered
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
}

// Opt-in integration consumes the deployed service, never a replacement model.
func TestDeployedRapidTextReader(t *testing.T) {
	endpoint, path := os.Getenv("VILOX_TEST_OCR_ENDPOINT"), os.Getenv("VILOX_TEST_OCR_IMAGE")
	if endpoint == "" || path == "" {
		t.Skip("explicit local OCR service and image required")
	}
	image, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	g, workspace := setupModel(t)
	config := boundaryConfig(workspace, endpoint)
	config.Protocol = "rapidocr-api"
	result, err := g.ReadText(context.Background(), workspace, "integration", config, &Session{}, image)
	if err != nil || result.Status != "recognized" || len(result.Lines) == 0 {
		t.Fatal(result, err)
	}
	var text string
	for _, line := range result.Lines {
		text += line.Text
		if line.Confidence == nil {
			t.Fatal("actual OCR score missing")
		}
	}
	if !strings.Contains(text, "9007199254740993") {
		t.Fatal("exact numeric field missing", text)
	}
	t.Logf("actual service lines=%d durationMs=%d", len(result.Lines), result.DurationMs)
}
