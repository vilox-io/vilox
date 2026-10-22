// Package screentext recognizes an already captured image. It never captures a
// device or performs input; its caller owns the observation and evidence scope.
package screentext

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image/png"
	"math"
	"strings"
)

type Config struct {
	Languages          []string `json:"languages"`
	RecognitionLevel   string   `json:"recognitionLevel"`
	Revision           int      `json:"revision"`
	LanguageCorrection bool     `json:"languageCorrection"`
	MinimumTextHeight  float64  `json:"minimumTextHeight"`
}

type Line struct {
	Text       string    `json:"text"`
	Confidence float64   `json:"confidence"`
	Bounds     []float64 `json:"bounds"`
}

type Result struct {
	Source    string `json:"source"`
	ImageHash string `json:"imageHash"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Config    Config `json:"config"`
	Lines     []Line `json:"lines"`
}

func (c Config) Validate() error {
	if len(c.Languages) < 1 || len(c.Languages) > 16 || c.Revision < 1 || c.Revision > 100 ||
		(c.RecognitionLevel != "accurate" && c.RecognitionLevel != "fast") ||
		math.IsNaN(c.MinimumTextHeight) || math.IsInf(c.MinimumTextHeight, 0) || c.MinimumTextHeight < 0 || c.MinimumTextHeight > 1 {
		return errors.New("SCREEN_TEXT_CONFIG_INVALID")
	}
	seen := map[string]bool{}
	for _, language := range c.Languages {
		if len(language) < 2 || len(language) > 64 || seen[language] || strings.TrimSpace(language) != language || strings.ContainsAny(language, "\x00\r\n") {
			return errors.New("SCREEN_TEXT_CONFIG_INVALID")
		}
		seen[language] = true
	}
	return nil
}

// Recognize returns only a complete result. Cancellation waits for the local
// recognizer to retire, so its caller's operation drain owns all native work.
func Recognize(ctx context.Context, image []byte, config Config) (Result, error) {
	if err := config.Validate(); err != nil {
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if len(image) == 0 || len(image) > 32<<20 {
		return Result{}, errors.New("SCREEN_TEXT_IMAGE_BUDGET_EXCEEDED")
	}
	geometry, err := png.DecodeConfig(bytes.NewReader(image))
	if err != nil || geometry.Width < 1 || geometry.Height < 1 || geometry.Width > 16384 || geometry.Height > 16384 || int64(geometry.Width)*int64(geometry.Height) > 64<<20 {
		return Result{}, errors.New("SCREEN_TEXT_IMAGE_INVALID")
	}
	lines, err := recognize(ctx, image, config)
	if err != nil {
		return Result{}, err
	}
	if err = ctx.Err(); err != nil {
		return Result{}, err
	}
	if err = validateLines(lines, geometry.Width, geometry.Height); err != nil {
		return Result{}, err
	}
	if lines == nil {
		lines = []Line{}
	}
	digest := sha256.Sum256(image)
	return Result{Source: "apple-vision", ImageHash: hex.EncodeToString(digest[:]), Width: geometry.Width, Height: geometry.Height, Config: config, Lines: lines}, nil
}

func validateLines(lines []Line, width, height int) error {
	if len(lines) > 2000 {
		return errors.New("SCREEN_TEXT_OUTPUT_BUDGET_EXCEEDED")
	}
	bytes := 0
	for _, line := range lines {
		bytes += len(line.Text)
		if line.Text == "" || len(line.Text) > 8192 || bytes > 4<<20 || len(line.Bounds) != 4 || math.IsNaN(line.Confidence) || math.IsInf(line.Confidence, 0) || line.Confidence < 0 || line.Confidence > 1 {
			return errors.New("SCREEN_TEXT_RESULT_INVALID")
		}
		for _, value := range line.Bounds {
			if math.IsNaN(value) || math.IsInf(value, 0) {
				return errors.New("SCREEN_TEXT_RESULT_INVALID")
			}
		}
		if line.Bounds[0] < 0 || line.Bounds[1] < 0 || line.Bounds[2] > float64(width) || line.Bounds[3] > float64(height) || line.Bounds[2] <= line.Bounds[0] || line.Bounds[3] <= line.Bounds[1] {
			return errors.New("SCREEN_TEXT_RESULT_INVALID")
		}
	}
	return nil
}
