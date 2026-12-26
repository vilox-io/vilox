package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

const (
	defaultVisualHealthStdDev        = 8.0
	defaultVisualHealthDominantRatio = 0.97
	defaultVisualHealthUniqueColors  = 8
	defaultVisualHealthContrast      = 15.0
)

type visualHealthSettings struct {
	Target           *visualTarget
	MinStdDev        float64
	MaxDominantRatio float64
	MinUniqueColors  int
	MinContrast      float64
	IgnoreRegions    []visualIgnoreRegion
}

type visualHealthMetrics struct {
	Valid         bool     `json:"valid"`
	Pass          bool     `json:"pass"`
	StdDev        float64  `json:"stdDev"`
	DominantRatio float64  `json:"dominantRatio"`
	UniqueColors  int      `json:"uniqueColors"`
	Contrast      float64  `json:"contrast"`
	PixelCount    int      `json:"pixelCount"`
	Reasons       []string `json:"reasons"`
	Error         string   `json:"error"`
}

type visualHealthOutcomeError struct {
	err    error
	result contracts.CheckResult
	facts  map[string]any
}

func (e visualHealthOutcomeError) Error() string { return e.err.Error() }
func (e visualHealthOutcomeError) Unwrap() error { return e.err }
func (e visualHealthOutcomeError) OutcomeData() any {
	return map[string]any{"check": e.result, "facts": e.facts}
}

func getVisualHealthOptions(params map[string]any) (visualHealthSettings, error) {
	settings := visualHealthSettings{
		MinStdDev: defaultVisualHealthStdDev, MaxDominantRatio: defaultVisualHealthDominantRatio,
		MinUniqueColors: defaultVisualHealthUniqueColors, MinContrast: defaultVisualHealthContrast,
	}
	raw, ok := params["options"]
	if !ok || raw == nil {
		return settings, nil
	}
	body, err := json.Marshal(raw)
	if err != nil {
		return settings, errors.New("VISUAL_HEALTH_OPTIONS_INVALID")
	}
	var parsed struct {
		MinStdDev        *float64             `json:"minStdDev"`
		MaxDominantRatio *float64             `json:"maxDominantRatio"`
		MinUniqueColors  *int                 `json:"minUniqueColors"`
		MinContrast      *float64             `json:"minContrast"`
		IgnoreRegions    []visualIgnoreRegion `json:"ignoreRegions"`
		Target           *visualTarget        `json:"target"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return settings, errors.New("VISUAL_HEALTH_OPTIONS_INVALID")
	}
	if parsed.MinStdDev != nil {
		if !layoutFinite(*parsed.MinStdDev) || *parsed.MinStdDev < 0 || *parsed.MinStdDev > 128 {
			return settings, errors.New("VISUAL_HEALTH_STDDEV_INVALID")
		}
		settings.MinStdDev = *parsed.MinStdDev
	}
	if parsed.MaxDominantRatio != nil {
		if !layoutFinite(*parsed.MaxDominantRatio) || *parsed.MaxDominantRatio < 0 || *parsed.MaxDominantRatio > 1 {
			return settings, errors.New("VISUAL_HEALTH_DOMINANT_RATIO_INVALID")
		}
		settings.MaxDominantRatio = *parsed.MaxDominantRatio
	}
	if parsed.MinUniqueColors != nil {
		if *parsed.MinUniqueColors < 0 || *parsed.MinUniqueColors > 4096 {
			return settings, errors.New("VISUAL_HEALTH_UNIQUE_COLORS_INVALID")
		}
		settings.MinUniqueColors = *parsed.MinUniqueColors
	}
	if parsed.MinContrast != nil {
		if !layoutFinite(*parsed.MinContrast) || *parsed.MinContrast < 0 || *parsed.MinContrast > 255 {
			return settings, errors.New("VISUAL_HEALTH_CONTRAST_INVALID")
		}
		settings.MinContrast = *parsed.MinContrast
	}
	for _, region := range parsed.IgnoreRegions {
		for _, value := range []float64{region.X1, region.Y1, region.X2, region.Y2} {
			if !layoutFinite(value) || value < 0 || value > 1 {
				return settings, errors.New("VISUAL_HEALTH_IGNORE_REGION_INVALID")
			}
		}
		if region.X2 <= region.X1 || region.Y2 <= region.Y1 {
			return settings, errors.New("VISUAL_HEALTH_IGNORE_REGION_INVALID")
		}
	}
	settings.IgnoreRegions = parsed.IgnoreRegions
	if parsed.Target != nil {
		if len(parsed.Target.Selector) == 0 || string(parsed.Target.Selector) == "null" {
			return settings, errors.New("VISUAL_HEALTH_TARGET_INVALID")
		}
		if len(parsed.Target.Expand) != 0 && (len(parsed.Target.Expand) != 4 || !validHealthExpand(parsed.Target.Expand)) {
			return settings, errors.New("VISUAL_HEALTH_TARGET_EXPAND_INVALID")
		}
		settings.Target = parsed.Target
	}
	return settings, nil
}

func validHealthExpand(expand []float64) bool {
	for _, margin := range expand {
		if !layoutFinite(margin) || margin < 0 || margin > 1 {
			return false
		}
	}
	return true
}

func mapVisualHealthTargetError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case strings.Contains(err.Error(), "VISUAL_TARGET_NOT_FOUND"):
		return errors.New("VISUAL_HEALTH_TARGET_NOT_FOUND")
	case strings.Contains(err.Error(), "VISUAL_TARGET_AMBIGUOUS"):
		return errors.New("VISUAL_HEALTH_TARGET_AMBIGUOUS")
	default:
		return err
	}
}

func visualHealthFacts(metrics visualHealthMetrics, settings visualHealthSettings, profile renderProfile) map[string]any {
	facts := map[string]any{
		"stdDev": metrics.StdDev, "dominantRatio": metrics.DominantRatio, "uniqueColors": metrics.UniqueColors,
		"contrast": metrics.Contrast, "pixelCount": metrics.PixelCount, "minStdDev": settings.MinStdDev,
		"maxDominantRatio": settings.MaxDominantRatio, "minUniqueColors": settings.MinUniqueColors,
		"minContrast": settings.MinContrast, "pass": metrics.Pass,
	}
	if len(metrics.Reasons) != 0 {
		facts["reasons"] = metrics.Reasons
	}
	mergeProfileFacts(facts, profile)
	return facts
}

func visualHealthAssertionError(metrics visualHealthMetrics) error {
	return fmt.Errorf("ASSERTION_FAILED: visual health check failed: stdDev=%.4f dominantRatio=%.6f uniqueColors=%d contrast=%.4f",
		metrics.StdDev, metrics.DominantRatio, metrics.UniqueColors, metrics.Contrast)
}

func runVisualHealthWorker(ctx context.Context, nodeBin, script string, png []byte, settings visualHealthSettings) (visualHealthMetrics, error) {
	var metrics visualHealthMetrics
	if nodeBin == "" || script == "" {
		return metrics, errors.New("VISUAL_HEALTH_WORKER_UNAVAILABLE")
	}
	dir, err := os.MkdirTemp("", "vilox-visual-health-")
	if err != nil {
		return metrics, err
	}
	defer os.RemoveAll(dir)
	imagePath := filepath.Join(dir, "actual.png")
	if err := os.WriteFile(imagePath, png, 0o600); err != nil {
		return metrics, err
	}
	payload := map[string]any{
		"minStdDev": settings.MinStdDev, "maxDominantRatio": settings.MaxDominantRatio,
		"minUniqueColors": settings.MinUniqueColors, "minContrast": settings.MinContrast,
	}
	if len(settings.IgnoreRegions) != 0 {
		payload["ignoreRegions"] = settings.IgnoreRegions
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return metrics, err
	}
	output, err := providers.Run(ctx, providers.Command{Tool: nodeBin, Args: []string{script, imagePath, string(encoded)}})
	if err != nil {
		return metrics, errors.New("VISUAL_HEALTH_WORKER_FAILED")
	}
	if json.Unmarshal(output, &metrics) != nil || !metrics.Valid {
		detail := metrics.Error
		if detail == "" {
			detail = "VISUAL_HEALTH_OUTPUT_INVALID"
		}
		return metrics, errors.New(detail)
	}
	return metrics, nil
}

func (o *Orchestrator) checkVisualHealth(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	id := getString(params, "obligationId")
	assertion := rundirAssertion(id, "visual-health", params["options"], "")
	target := "screen"
	fail := func(err error, facts map[string]any) stepOutcome {
		if facts == nil {
			facts = map[string]any{"error": err.Error()}
		}
		encoded, _ := json.Marshal(facts)
		assertion.Actual = string(encoded)
		result := typedCheckResult(c, id, "visual-health", "deterministic", "pixel-health", "fail")
		result.Message = err.Error()
		return stepOutcome{Target: target, Assertion: assertion, Value: facts, Err: visualHealthOutcomeError{err: err, result: result, facts: facts}}
	}
	if strings.TrimSpace(id) == "" {
		return fail(errors.New("VISUAL_HEALTH_PARAMETERS_INVALID:obligationId"), nil)
	}
	if o == nil || o.Workers == nil || o.Workers.Node == "" || o.Workers.Bootstrap == "" {
		return fail(errors.New("VISUAL_HEALTH_WORKER_UNAVAILABLE"), nil)
	}
	script := filepath.Join(filepath.Dir(o.Workers.Bootstrap), "visual-health.js")
	if _, err := os.Stat(script); err != nil {
		return fail(errors.New("VISUAL_HEALTH_WORKER_UNAVAILABLE"), nil)
	}
	settings, err := getVisualHealthOptions(params)
	if err != nil {
		return fail(err, nil)
	}
	if settings.Target != nil {
		target = string(settings.Target.Selector)
	}
	observation, raw, err := c.observeCombined(ctx)
	if err != nil {
		return fail(errors.New("SCREENSHOT_UNAVAILABLE: "+err.Error()), nil)
	}
	if len(raw.Screenshot) == 0 {
		return fail(errors.New("SCREENSHOT_UNAVAILABLE"), nil)
	}
	actual := raw.Screenshot
	var targetBounds *[4]int
	if settings.Target != nil {
		cropped, bounds, cropErr := cropVisualTarget(observation, raw.Screenshot, settings.Target)
		if cropErr != nil {
			return fail(mapVisualHealthTargetError(cropErr), nil)
		}
		actual = cropped
		targetBounds = &bounds
	}
	pngBytes, err := encodePNG8(actual)
	if err != nil {
		return fail(errors.New("VISUAL_HEALTH_IMAGE_INVALID"), nil)
	}
	metrics, err := runVisualHealthWorker(ctx, o.Workers.Node, script, pngBytes, settings)
	if err != nil {
		return fail(err, nil)
	}
	facts := visualHealthFacts(metrics, settings, profileFromObservation(string(c.device.Platform), raw.Viewport, raw.Screenshot))
	if targetBounds != nil {
		facts["targetBounds"] = []int{targetBounds[0], targetBounds[1], targetBounds[2], targetBounds[3]}
	}
	if !metrics.Pass {
		return fail(visualHealthAssertionError(metrics), facts)
	}
	encoded, _ := json.Marshal(facts)
	assertion.Actual = string(encoded)
	return stepOutcome{Target: target, Assertion: assertion, Value: typedCheckResult(c, id, "visual-health", "deterministic", "pixel-health", "pass")}
}
