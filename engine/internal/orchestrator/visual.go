package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/providers"
)

// checkVisual compares the current frame with a baseline file stored under
// cases/**/__baselines__. Baselines are ordinary files; there is no baseline
// registry or approval record.
func (o *Orchestrator) checkVisual(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	id, baseline := getString(params, "obligationId"), getString(params, "baseline")
	target := baseline
	assertion := rundirAssertion(id, "visual", baseline, "")
	path, err := baselinePath(c.inputsRoot, baseline)
	if err != nil {
		return stepOutcome{Target: target, Assertion: assertion, Err: err}
	}
	_, raw, err := c.observeCombined(ctx)
	if err != nil {
		return stepOutcome{Target: target, Assertion: assertion, Err: errors.New("SCREENSHOT_UNAVAILABLE: " + err.Error())}
	}
	if len(raw.Screenshot) == 0 {
		return stepOutcome{Target: target, Assertion: assertion, Err: errors.New("SCREENSHOT_UNAVAILABLE")}
	}
	expected, err := os.ReadFile(path)
	if err != nil {
		return stepOutcome{Target: target, Assertion: assertion, Err: err}
	}
	dir, err := os.MkdirTemp("", "vilox-visual-")
	if err != nil {
		return stepOutcome{Target: target, Assertion: assertion, Err: err}
	}
	defer os.RemoveAll(dir)
	expectedPath, actualPath := filepath.Join(dir, "baseline.png"), filepath.Join(dir, "actual.png")
	if err := os.WriteFile(expectedPath, expected, 0600); err != nil {
		return stepOutcome{Target: target, Assertion: assertion, Err: err}
	}
	if err := os.WriteFile(actualPath, raw.Screenshot, 0600); err != nil {
		return stepOutcome{Target: target, Assertion: assertion, Err: err}
	}
	output, err := providers.Run(ctx, providers.Command{Tool: o.Workers.Node, Args: []string{filepath.Join(filepath.Dir(o.Workers.Bootstrap), "visual.js"), expectedPath, actualPath}})
	if err != nil {
		return stepOutcome{Target: target, Assertion: assertion, Err: err}
	}
	var result struct {
		Equal bool `json:"equal"`
		Valid bool `json:"valid"`
	}
	if json.Unmarshal(output, &result) != nil || !result.Valid {
		return stepOutcome{Target: target, Assertion: assertion, Err: errors.New("VISUAL_COMPARISON_INVALID")}
	}
	assertion.Actual = fmt.Sprintf("equal=%v", result.Equal)
	if !result.Equal {
		return stepOutcome{Target: target, Assertion: assertion, Err: errors.New("ASSERTION_FAILED: screenshot differs from baseline")}
	}
	return stepOutcome{Target: target, Assertion: assertion, Value: typedCheckResult(c, id, "visual", "deterministic", "odiff", "pass")}
}

func baselinePath(root, baseline string) (string, error) {
	if baseline == "" {
		return "", errors.New("BASELINE_REQUIRED")
	}
	clean := filepath.Clean(filepath.FromSlash(baseline))
	if filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
		return "", errors.New("BASELINE_PATH_INVALID")
	}
	candidates := []string{filepath.Join(root, clean), filepath.Join(root, "cases", clean)}
	if !strings.Contains(clean, "__baselines__") {
		candidates = append(candidates, filepath.Join(root, "cases", "__baselines__", clean))
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	matches := []string{}
	_ = filepath.WalkDir(filepath.Join(root, "cases"), func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		if filepath.Base(path) == filepath.Base(clean) && strings.Contains(filepath.ToSlash(path), "__baselines__") {
			matches = append(matches, path)
		}
		return nil
	})
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return "", errors.New("BASELINE_AMBIGUOUS")
	}
	return "", errors.New("BASELINE_NOT_FOUND")
}
