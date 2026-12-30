package orchestrator

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"math"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	uiselect "github.com/vilox-io/vilox/engine/internal/selector"
)

type visualTarget struct {
	Selector         json.RawMessage   `json:"selector"`
	Include          []json.RawMessage `json:"include,omitempty"`
	Enclosing        json.RawMessage   `json:"enclosing,omitempty"`
	Expand           []float64         `json:"expand,omitempty"`
	ExpandRelativeTo string            `json:"expandRelativeTo,omitempty"`
}

func visualFinite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func (t *visualTarget) validate(prefix string) error {
	if len(t.Selector) == 0 || string(t.Selector) == "null" ||
		(t.Include != nil && (len(t.Include) == 0 || t.Enclosing != nil)) {
		return errors.New(prefix + "_INVALID")
	}
	if (t.ExpandRelativeTo != "" && t.ExpandRelativeTo != "target" && t.ExpandRelativeTo != "viewport") ||
		(len(t.Expand) != 0 && len(t.Expand) != 4) {
		return errors.New(prefix + "_EXPAND_INVALID")
	}
	for _, margin := range t.Expand {
		if !visualFinite(margin) || margin < 0 || margin > 1 {
			return errors.New(prefix + "_EXPAND_INVALID")
		}
	}
	return nil
}

type visualIgnoreRegion struct {
	X1 float64 `json:"x1"`
	Y1 float64 `json:"y1"`
	X2 float64 `json:"x2"`
	Y2 float64 `json:"y2"`
}

func visualNodes(observation contracts.Observation, raw json.RawMessage, visibleOnly bool) ([]contracts.UINode, error) {
	var selector any
	if err := json.Unmarshal(raw, &selector); err != nil || selector == nil {
		return nil, errors.New("VISUAL_TARGET_SELECTOR_INVALID")
	}
	if visibleOnly {
		selector = map[string]any{"kind": "and", "locators": []any{selector, map[string]any{"visible": true}}}
	}
	nodes, err := uiselect.ResolveComplete(observation, selector)
	if err != nil {
		return nil, fmt.Errorf("VISUAL_TARGET_UNRESOLVED: %w", err)
	}
	if len(nodes) == 0 {
		return nil, errors.New("VISUAL_TARGET_NOT_FOUND")
	}
	return nodes, nil
}

func visualBox(observation contracts.Observation, raw json.RawMessage, visibleOnly bool) (image.Rectangle, error) {
	nodes, err := visualNodes(observation, raw, visibleOnly)
	if err != nil {
		return image.Rectangle{}, err
	}
	if len(nodes) != 1 {
		return image.Rectangle{}, errors.New("VISUAL_TARGET_AMBIGUOUS")
	}
	box := nodes[0].Bounds
	if len(box) != 4 || box[2] <= box[0] || box[3] <= box[1] {
		return image.Rectangle{}, errors.New("VISUAL_TARGET_BOUNDS_INVALID")
	}
	return image.Rect(int(box[0]), int(box[1]), int(box[2]), int(box[3])), nil
}

func resolveVisualRegion(observation contracts.Observation, target *visualTarget) (image.Rectangle, error) {
	composite := len(target.Include) > 0 || target.Enclosing != nil
	box, err := visualBox(observation, target.Selector, composite)
	if err != nil {
		return image.Rectangle{}, err
	}
	for _, raw := range target.Include {
		next, err := visualBox(observation, raw, true)
		if err != nil {
			return image.Rectangle{}, err
		}
		box = box.Union(next)
	}
	if target.Enclosing == nil {
		return box, nil
	}
	// A virtualized cell can be a geometric container without being an AX ancestor.
	nodes, err := visualNodes(observation, target.Enclosing, true)
	if err != nil {
		return image.Rectangle{}, err
	}
	cx, cy := box.Min.X+box.Max.X, box.Min.Y+box.Max.Y
	var best image.Rectangle
	var tied bool
	for _, node := range nodes {
		b := node.Bounds
		if len(b) != 4 || b[2] <= b[0] || b[3] <= b[1] {
			return image.Rectangle{}, errors.New("VISUAL_TARGET_BOUNDS_INVALID")
		}
		rect := image.Rect(int(b[0]), int(b[1]), int(b[2]), int(b[3]))
		if cx < 2*rect.Min.X || cx > 2*rect.Max.X || cy < 2*rect.Min.Y || cy > 2*rect.Max.Y {
			continue
		}
		area, current := rect.Dx()*rect.Dy(), best.Dx()*best.Dy()
		if best.Empty() || area < current {
			best, tied = rect, false
		} else if area == current {
			tied = true
		}
	}
	if best.Empty() {
		return image.Rectangle{}, errors.New("VISUAL_TARGET_NOT_FOUND")
	}
	if tied {
		return image.Rectangle{}, errors.New("VISUAL_TARGET_AMBIGUOUS")
	}
	return best, nil
}

func cropVisualTarget(observation contracts.Observation, screenshot []byte, target *visualTarget) ([]byte, [4]int, error) {
	var bounds [4]int
	box, err := resolveVisualRegion(observation, target)
	if err != nil {
		return nil, bounds, err
	}
	full, _, err := image.Decode(bytes.NewReader(screenshot))
	if err != nil {
		return nil, bounds, errors.New("SCREENSHOT_UNAVAILABLE")
	}
	frame := full.Bounds()
	// Executor bounds are physical pixels in viewport.physicalSize space (see
	// Android getBoundsInScreen, iOS NativeCaptureTree projection and Harmony
	// display px). Map them onto the screenshot's own pixel grid so archived
	// screenshots that were downscaled still crop the right region.
	scaleX, scaleY := boundsScreenshotScale(observation.Viewport, frame.Dx(), frame.Dy())
	left := float64(box.Min.X) * scaleX
	top := float64(box.Min.Y) * scaleY
	right := float64(box.Max.X) * scaleX
	bottom := float64(box.Max.Y) * scaleY
	width, height := right-left, bottom-top
	if target.ExpandRelativeTo == "viewport" {
		width, height = float64(frame.Dx()), float64(frame.Dy())
	}
	if len(target.Expand) == 4 {
		left -= width * target.Expand[0]
		right += width * target.Expand[1]
		top -= height * target.Expand[2]
		bottom += height * target.Expand[3]
	}
	x1 := max(frame.Min.X, min(frame.Max.X, int(math.Round(left))))
	y1 := max(frame.Min.Y, min(frame.Max.Y, int(math.Round(top))))
	x2 := max(frame.Min.X, min(frame.Max.X, int(math.Round(right))))
	y2 := max(frame.Min.Y, min(frame.Max.Y, int(math.Round(bottom))))
	if x2 <= x1 || y2 <= y1 {
		return nil, bounds, errors.New("VISUAL_TARGET_OUTSIDE_FRAME")
	}
	crop := image.NewRGBA(image.Rect(0, 0, x2-x1, y2-y1))
	draw.Draw(crop, crop.Bounds(), full, image.Pt(x1, y1), draw.Src)
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, crop); err != nil {
		return nil, bounds, errors.New("SCREENSHOT_UNAVAILABLE")
	}
	bounds = [4]int{x1, y1, x2, y2}
	return encoded.Bytes(), bounds, nil
}

// boundsScreenshotScale maps physical-pixel viewport bounds to screenshot
// pixels. physicalSize is authoritative; absent it, logicalSize and transform
// reconstruct the physical grid before falling back to the screenshot itself.
func boundsScreenshotScale(viewport map[string]any, screenshotWidth, screenshotHeight int) (float64, float64) {
	physicalWidth, physicalHeight := viewportPair(viewport, "physicalSize")
	if physicalWidth <= 0 || physicalHeight <= 0 {
		logicalWidth, logicalHeight := viewportPair(viewport, "logicalSize")
		scaleX, scaleY, ok := viewportTransform(viewport)
		if logicalWidth > 0 && logicalHeight > 0 && ok && scaleX > 0 && scaleY > 0 {
			physicalWidth = int(math.Round(float64(logicalWidth) * scaleX))
			physicalHeight = int(math.Round(float64(logicalHeight) * scaleY))
		}
	}
	if physicalWidth <= 0 || physicalHeight <= 0 || screenshotWidth <= 0 || screenshotHeight <= 0 {
		return 1, 1
	}
	return float64(screenshotWidth) / float64(physicalWidth), float64(screenshotHeight) / float64(physicalHeight)
}

// renderProfile is the logical rendering configuration shared by devices.
// It is derived from executor viewport facts. Device IDs, models and OS
// versions never enter the profile; physical pixel size is kept only as
// provenance only and never enter the production profile key.
type renderProfile struct {
	Platform        string
	Orientation     string
	LogicalWidth    int
	LogicalHeight   int
	DensityBucket   float64
	FontScaleBucket float64
	Theme           string
	Locale          string

	PhysicalWidth  int
	PhysicalHeight int
	Sources        map[string]string
}

func (p renderProfile) platform() string {
	platform := sanitizeProfileToken(p.Platform)
	if platform == "" {
		return "unknown"
	}
	return platform
}

func (p renderProfile) orientation() string {
	orientation := strings.ToLower(strings.TrimSpace(p.Orientation))
	if orientation == "portrait" || orientation == "landscape" {
		return orientation
	}
	if p.LogicalWidth > p.LogicalHeight {
		return "landscape"
	}
	return "portrait"
}

func (p renderProfile) density() float64 {
	if p.DensityBucket > 0 {
		return roundDensityBucket(p.DensityBucket)
	}
	if p.PhysicalWidth > 0 && p.LogicalWidth > 0 {
		return roundDensityBucket(float64(p.PhysicalWidth) / float64(p.LogicalWidth))
	}
	if p.PhysicalHeight > 0 && p.LogicalHeight > 0 {
		return roundDensityBucket(float64(p.PhysicalHeight) / float64(p.LogicalHeight))
	}
	return 1
}

func (p renderProfile) fontScale() float64 {
	if p.FontScaleBucket > 0 {
		return roundFontScaleBucket(p.FontScaleBucket)
	}
	return 1
}

func (p renderProfile) logicalSize() (int, int) {
	width, height := p.LogicalWidth, p.LogicalHeight
	if width <= 0 {
		width = p.PhysicalWidth
	}
	if height <= 0 {
		height = p.PhysicalHeight
	}
	if width <= 0 {
		width = 1
	}
	if height <= 0 {
		height = 1
	}
	return width, height
}

func (p renderProfile) theme() string {
	if strings.EqualFold(p.Theme, "dark") {
		return "dark"
	}
	return "light"
}

func (p renderProfile) locale() string {
	locale := sanitizeProfileToken(strings.ReplaceAll(p.Locale, "_", "-"))
	if locale == "" || locale == "unknown" || locale == "default" {
		return "default"
	}
	return locale
}

func (p renderProfile) densityLabel() string {
	return "d" + formatBucket(p.density())
}

// key returns the stable, path-safe production profile key. Physical pixel
// dimensions are intentionally absent: two screens with the same logical
// viewport and the same 0.5-step density bucket share one key.
func (p renderProfile) key() string {
	width, height := p.logicalSize()
	return fmt.Sprintf("%s-%s-%dx%ddp-d%s-font%s-%s-locale.%s",
		p.platform(), p.orientation(), width, height,
		formatBucket(p.density()), formatBucket(p.fontScale()), p.theme(), p.locale())

}

func formatBucket(value float64) string {
	rounded := math.Round(value*100) / 100
	if math.Abs(rounded-math.Round(rounded)) < 1e-9 {
		return fmt.Sprintf("%.0f", math.Round(rounded))
	}
	return fmt.Sprintf("%g", rounded)
}

func sanitizeProfileToken(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var builder strings.Builder
	lastDash := false
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			builder.WriteRune(r)
			lastDash = false
		case r == '.', r == '_', r == '-', r == ' ', r == '/':
			if builder.Len() > 0 && !lastDash {
				builder.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.Trim(builder.String(), "-")
}

func roundDensityBucket(value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
		return 1
	}
	bucket := math.Round(value*2) / 2
	if bucket < 0.5 {
		bucket = 0.5
	}
	return bucket
}

func roundFontScaleBucket(value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
		return 1
	}
	bucket := math.Round(value*10) / 10
	if bucket < 0.5 {
		bucket = 0.5
	}
	return bucket
}

func (p renderProfile) provenance() map[string]any {
	sources := map[string]any{}
	for _, key := range []string{"physicalSize", "logicalViewport", "orientation", "density", "fontScale", "theme", "locale"} {
		if value := p.Sources[key]; value != "" {
			sources[key+"Source"] = value
		}
	}
	if p.PhysicalWidth > 0 && p.PhysicalHeight > 0 {
		sources["physicalSize"] = []int{p.PhysicalWidth, p.PhysicalHeight}
	}
	if len(sources) == 0 {
		sources["logicalViewportSource"] = "default"
		sources["densitySource"] = "default"
		sources["fontScaleSource"] = "default"
		sources["themeSource"] = "default"
		sources["localeSource"] = "default"
	}
	return sources
}

// facts returns the render profile facts recorded in step assertion JSON.
func (p renderProfile) facts() map[string]any {
	width, height := p.logicalSize()
	return map[string]any{
		"platform":       p.platform(),
		"orientation":    p.orientation(),
		"logicalSize":    []int{width, height},
		"density":        p.densityLabel(),
		"fontScale":      p.fontScale(),
		"theme":          p.theme(),
		"locale":         p.locale(),
		"profileKey":     p.key(),
		"profileSources": p.provenance(),
	}
}

func mergeProfileFacts(dst map[string]any, profile renderProfile) {
	for key, value := range profile.facts() {
		dst[key] = value
	}
	dst["profile"] = profile.key()
}

// encodePNG8 normalizes JPEG or 16-bit PNG sources into 8-bit PNG for the worker
// comparator, which expects standard PNG pixel data.
func encodePNG8(data []byte) ([]byte, error) {
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := png.Encode(&out, decoded); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func viewportPair(viewport map[string]any, key string) (int, int) {
	if viewport == nil {
		return 0, 0
	}
	switch list := viewport[key].(type) {
	case []any:
		if len(list) < 2 {
			return 0, 0
		}
		return numericInt(list[0]), numericInt(list[1])
	case []int:
		if len(list) < 2 {
			return 0, 0
		}
		return list[0], list[1]
	case []int64:
		if len(list) < 2 {
			return 0, 0
		}
		return int(list[0]), int(list[1])
	case []float64:
		if len(list) < 2 {
			return 0, 0
		}
		return int(math.Round(list[0])), int(math.Round(list[1]))
	}
	return 0, 0
}

func viewportTransform(viewport map[string]any) (float64, float64, bool) {
	if viewport == nil {
		return 0, 0, false
	}
	list, ok := viewport["transform"].([]any)
	if !ok {
		switch typed := viewport["transform"].(type) {
		case []float64:
			if len(typed) >= 4 && typed[0] > 0 && typed[3] > 0 {
				return typed[0], typed[3], true
			}
		case []int:
			if len(typed) >= 4 && typed[0] > 0 && typed[3] > 0 {
				return float64(typed[0]), float64(typed[3]), true
			}
		}
		return 0, 0, false
	}
	if len(list) < 4 {
		return 0, 0, false
	}
	scaleX, okX := numericFloat(list[0])
	scaleY, okY := numericFloat(list[3])
	if !okX || !okY || scaleX <= 0 || scaleY <= 0 {
		return 0, 0, false
	}
	return scaleX, scaleY, true
}

func viewportFloat(viewport map[string]any, key string) (float64, bool) {
	if viewport == nil {
		return 0, false
	}
	return numericFloat(viewport[key])
}

func viewportString(viewport map[string]any, key string) string {
	if viewport == nil {
		return ""
	}
	value, _ := viewport[key].(string)
	return value
}

func numericInt(value any) int {
	number, ok := numericFloat(value)
	if !ok {
		return 0
	}
	return int(math.Round(number))
}

func numericFloat(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, !math.IsNaN(typed) && !math.IsInf(typed, 0)
	case float32:
		return float64(typed), !math.IsNaN(float64(typed)) && !math.IsInf(float64(typed), 0)
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		parsed, err := typed.Float64()
		return parsed, err == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0)
	}
	return 0, false
}

func decodeImageSize(screenshot []byte) (int, int, bool) {
	if len(screenshot) == 0 {
		return 0, 0, false
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(screenshot))
	if err != nil || config.Width <= 0 || config.Height <= 0 {
		return 0, 0, false
	}
	return config.Width, config.Height, true
}

func normalizeLocaleFact(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" || strings.EqualFold(value, "unknown") || strings.EqualFold(value, "default") {
		return "default", false
	}
	normalized := sanitizeProfileToken(strings.ReplaceAll(value, "_", "-"))
	if normalized == "" || normalized == "unknown" || normalized == "default" {
		return "default", false
	}
	return normalized, true
}

func profileFromObservation(platform string, viewport map[string]any, screenshot []byte) renderProfile {
	if viewport == nil {
		viewport = map[string]any{}
	}
	sources := map[string]string{}
	platform = sanitizeProfileToken(platform)
	if platform == "" {
		platform = "unknown"
	}
	physicalWidth, physicalHeight := viewportPair(viewport, "physicalSize")
	if physicalWidth <= 0 || physicalHeight <= 0 {
		if width, height, ok := decodeImageSize(screenshot); ok {
			physicalWidth, physicalHeight = width, height
			sources["physicalSize"] = "screenshot"
		} else {
			physicalWidth, physicalHeight = 0, 0
			sources["physicalSize"] = "default"
		}
	} else {
		sources["physicalSize"] = "viewport.physicalSize"
	}
	logicalWidth, logicalHeight := viewportPair(viewport, "logicalSize")
	switch {
	case logicalWidth > 0 && logicalHeight > 0:
		sources["logicalViewport"] = "logicalSize"
	default:
		if scaleX, scaleY, ok := viewportTransform(viewport); ok && physicalWidth > 0 && physicalHeight > 0 {
			logicalWidth = int(math.Round(float64(physicalWidth) / scaleX))
			logicalHeight = int(math.Round(float64(physicalHeight) / scaleY))
			sources["logicalViewport"] = "transform"
		} else if physicalWidth > 0 && physicalHeight > 0 {
			logicalWidth, logicalHeight = physicalWidth, physicalHeight
			sources["logicalViewport"] = "physicalSize"
		} else {
			logicalWidth, logicalHeight = 1, 1
			sources["logicalViewport"] = "default"
		}
	}
	if logicalWidth <= 0 {
		logicalWidth = max(1, physicalWidth)
	}
	if logicalHeight <= 0 {
		logicalHeight = max(1, physicalHeight)
	}
	density := 1.0
	sources["density"] = "default"
	if physicalWidth > 0 && logicalWidth > 0 {
		density = roundDensityBucket(float64(physicalWidth) / float64(logicalWidth))
		sources["density"] = "physical/logical"
	} else if physicalHeight > 0 && logicalHeight > 0 {
		density = roundDensityBucket(float64(physicalHeight) / float64(logicalHeight))
		sources["density"] = "physical/logical"
	}
	fontScale := 1.0
	sources["fontScale"] = "default"
	for _, key := range []string{"fontScale", "font_scale", "appFontScale"} {
		if value, ok := viewportFloat(viewport, key); ok && value > 0 {
			fontScale = roundFontScaleBucket(value)
			sources["fontScale"] = "viewport." + key
			break
		}
	}
	theme := "light"
	sources["theme"] = "default"
	if value := strings.ToLower(strings.TrimSpace(viewportString(viewport, "theme"))); value == "dark" || value == "light" {
		theme = value
		sources["theme"] = "viewport.theme"
	}
	locale := "default"
	sources["locale"] = "default"
	for _, key := range []string{"locale", "appLocale", "language"} {
		if value := viewportString(viewport, key); value != "" {
			if normalized, ok := normalizeLocaleFact(value); ok {
				locale = normalized
				sources["locale"] = "viewport." + key
				break
			}
		}
	}
	orientation := strings.ToLower(strings.TrimSpace(viewportString(viewport, "orientation")))
	if orientation == "portrait" || orientation == "landscape" {
		sources["orientation"] = "viewport.orientation"
	} else {
		if logicalWidth > logicalHeight {
			orientation = "landscape"
		} else {
			orientation = "portrait"
		}
		sources["orientation"] = "derived"
	}
	return renderProfile{
		Platform:        platform,
		Orientation:     orientation,
		LogicalWidth:    logicalWidth,
		LogicalHeight:   logicalHeight,
		DensityBucket:   density,
		FontScaleBucket: fontScale,
		Theme:           theme,
		Locale:          locale,
		PhysicalWidth:   physicalWidth,
		PhysicalHeight:  physicalHeight,
		Sources:         sources,
	}
}
