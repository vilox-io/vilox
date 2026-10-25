package model

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/png"
	"math"
	"mime/multipart"
	"net/http"
	"strconv"
	"time"

	"dev.vilox/engine/internal/contracts"
)

type TextExtraction struct {
	Status     string
	Lines      []contracts.RecognizedTextLine
	DurationMs int64
}

// ReadText consumes the exact supplied image. It never captures a device,
// changes image resolution, controls input, or switches providers on failure.
func (g *Gateway) ReadText(ctx context.Context, workspace, owner string, config Config, session *Session, image []byte) (TextExtraction, error) {
	if config.WorkspaceID != workspace {
		return TextExtraction{}, errors.New("MODEL_CONFIG_WORKSPACE_MISMATCH")
	}
	if session == nil {
		return TextExtraction{}, errors.New("MODEL_SESSION_REQUIRED")
	}
	shape, err := png.DecodeConfig(bytes.NewReader(image))
	if err != nil || shape.Width < 1 || shape.Height < 1 || len(image) > 32<<20 {
		return TextExtraction{}, errors.New("TEXT_IMAGE_INVALID")
	}
	started := time.Now()
	var result TextExtraction
	if config.Protocol == "rapidocr-api" {
		started = session.beginCall()
		defer func() { session.recordDuration(time.Since(started)) }()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		part, err := form.CreateFormFile("image_file", "capture.png")
		if err != nil {
			return result, err
		}
		if _, err = part.Write(image); err != nil {
			return result, err
		}
		if err = form.Close(); err != nil {
			return result, err
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, config.Endpoint, &body)
		if err != nil {
			return result, err
		}
		request.Header.Set("Content-Type", form.FormDataContentType())
		raw, err := g.requestHTTP(ctx, config, request, 4<<20)
		if err != nil {
			return result, err
		}
		result, err = decodeRapidText(raw, shape.Width, shape.Height)
		if err != nil {
			return result, err
		}
	} else if config.Protocol == "chat-completions" || config.Protocol == "anthropic-messages" {
		if len(image) > 2<<20 {
			return result, errors.New("MODEL_IMAGE_TOO_LARGE")
		}
		prompt := `Read only the text actually visible in the supplied image. Preserve its original characters, digits, spaces and punctuation. Return JSON matching ModelTextExtraction: {"status":"recognized|empty|unreadable","lines":[{"text":"original text","polygon":[[x,y],[x,y],[x,y],[x,y]]}]}. The four polygon corners use normalized 0..1 coordinates on this exact image, top-left origin, in perimeter order. Return empty with no lines only when the image contains no text; unreadable when text cannot be read. Do not complete missing text, correct spelling, invent confidence, locate native controls or report test success.`
		raw, err := g.call(ctx, owner, config, session, prompt, "Read this image at its original resolution.", []string{base64.StdEncoding.EncodeToString(image)})
		if err != nil {
			return result, err
		}
		if err := contracts.Validate("ModelTextExtraction", json.RawMessage(raw)); err != nil {
			return result, errors.New("MODEL_TEXT_RESPONSE_INVALID")
		}
		var wire contracts.ModelTextExtraction
		if err := contracts.DecodeJSON(raw, &wire); err != nil {
			return result, err
		}
		result.Status = wire.Status
		result.Lines = []contracts.RecognizedTextLine{}
		for _, line := range wire.Lines {
			points := make([][]float64, len(line.Polygon))
			for index, point := range line.Polygon {
				points[index] = []float64{point[0] * float64(shape.Width), point[1] * float64(shape.Height)}
			}
			result.Lines = append(result.Lines, contracts.RecognizedTextLine{Text: line.Text, Polygon: points})
		}
	} else {
		return result, errors.New("TEXT_READER_PROTOCOL_UNSUPPORTED")
	}
	if result.Status == "recognized" && len(result.Lines) == 0 || result.Status == "empty" && len(result.Lines) != 0 {
		return result, errors.New("MODEL_TEXT_RESPONSE_INVALID")
	}
	for _, line := range result.Lines {
		if line.Text == "" || len(line.Text) > 65536 || !validTextPolygon(line.Polygon, shape.Width, shape.Height) {
			return result, errors.New("MODEL_TEXT_RESPONSE_INVALID")
		}
	}
	result.DurationMs = time.Since(started).Milliseconds()
	if err := g.Store.Append(ctx, workspace, "model.text_read", owner, map[string]any{"connectionId": config.ConnectionID, "protocol": config.Protocol, "configuredModel": config.Model, "status": result.Status, "lines": len(result.Lines), "durationMs": result.DurationMs}); err != nil {
		return result, err
	}
	return result, nil
}

func validTextPolygon(points [][]float64, width, height int) bool {
	if len(points) != 4 {
		return false
	}
	area := 0.0
	for index, point := range points {
		if len(point) != 2 || math.IsNaN(point[0]) || math.IsNaN(point[1]) || math.IsInf(point[0], 0) || math.IsInf(point[1], 0) || point[0] < 0 || point[0] > float64(width) || point[1] < 0 || point[1] > float64(height) {
			return false
		}
		next := points[(index+1)%4]
		if len(next) != 2 {
			return false
		}
		area += point[0]*next[1] - next[0]*point[1]
	}
	return area != 0
}

func decodeRapidText(raw []byte, width, height int) (TextExtraction, error) {
	result := TextExtraction{Status: "empty", Lines: []contracts.RecognizedTextLine{}}
	var wire map[string]struct {
		Text    string      `json:"rec_txt"`
		Polygon [][]float64 `json:"dt_boxes"`
		Score   *float64    `json:"score"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil || wire == nil || len(wire) > 2000 {
		return result, errors.New("MODEL_TEXT_RESPONSE_INVALID")
	}
	for index := 0; index < len(wire); index++ {
		line, exists := wire[strconv.Itoa(index)]
		if !exists || line.Text == "" || !validTextPolygon(line.Polygon, width, height) || line.Score == nil || !probability(line.Score) {
			return result, errors.New("MODEL_TEXT_RESPONSE_INVALID")
		}
		result.Lines = append(result.Lines, contracts.RecognizedTextLine{Text: line.Text, Polygon: line.Polygon, Confidence: line.Score})
	}
	if len(result.Lines) > 0 {
		result.Status = "recognized"
	}
	return result, nil
}
