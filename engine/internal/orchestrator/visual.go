package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
)

// checkVisual compares the current frame with a baseline asset. Logical
// baselines live in directories named <key>/ carrying baseline.json with
// profile variants recorded in a reviewed baseline.json manifest. Baselines
// are never auto-created or self-compared: a missing manifest or profile
// variant is an explicit error.

type visualOptions struct {
	Comparator    string
	Threshold     *float64
	Antialiasing  *bool
	MaxDiffRatio  *float64
	CropMargins   []float64
	IgnoreRegions []visualIgnoreRegion
	Target        *visualTarget
	// CanonicalProfiles lists render profile keys or platform shorthands
	// (android, ios, harmony) that must execute pixel comparison.
	CanonicalProfiles []string
	// AllowProfileSkip defaults to true when nil. False keeps a non-canonical
	// profile on the normal baseline path.
	AllowProfileSkip *bool
}

type visualTarget struct {
	Selector         json.RawMessage   `json:"selector"`
	Include          []json.RawMessage `json:"include,omitempty"`
	Enclosing        json.RawMessage   `json:"enclosing,omitempty"`
	Expand           []float64         `json:"expand,omitempty"`
	ExpandRelativeTo string            `json:"expandRelativeTo,omitempty"`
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
		if !layoutFinite(margin) || margin < 0 || margin > 1 {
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

func getVisualOptions(params map[string]any) (visualOptions, error) {
	out := visualOptions{Comparator: "pixel"}
	raw, ok := params["options"]
	if !ok || raw == nil {
		return out, nil
	}
	body, err := json.Marshal(raw)
	if err != nil {
		return out, errors.New("VISUAL_OPTIONS_INVALID")
	}
	var parsed struct {
		Comparator        string               `json:"comparator"`
		Threshold         *float64             `json:"threshold"`
		Antialiasing      *bool                `json:"antialiasing"`
		MaxDiffRatio      *float64             `json:"maxDiffRatio"`
		CropMargins       []float64            `json:"cropMargins"`
		IgnoreRegions     []visualIgnoreRegion `json:"ignoreRegions"`
		Target            *visualTarget        `json:"target"`
		CanonicalProfiles []string             `json:"canonicalProfiles"`
		AllowProfileSkip  *bool                `json:"allowProfileSkip"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return out, errors.New("VISUAL_OPTIONS_INVALID")
	}
	if parsed.Comparator != "" {
		if parsed.Comparator != "pixel" && parsed.Comparator != "exact" && parsed.Comparator != "perceptual" {
			return out, errors.New("VISUAL_COMPARATOR_UNSUPPORTED:" + parsed.Comparator)
		}
		out.Comparator = parsed.Comparator
	}
	if parsed.Threshold != nil {
		if math.IsNaN(*parsed.Threshold) || math.IsInf(*parsed.Threshold, 0) || *parsed.Threshold < 0 || *parsed.Threshold > 1 {
			return out, errors.New("VISUAL_THRESHOLD_INVALID")
		}
	}
	if parsed.MaxDiffRatio != nil {
		if math.IsNaN(*parsed.MaxDiffRatio) || math.IsInf(*parsed.MaxDiffRatio, 0) || *parsed.MaxDiffRatio < 0 || *parsed.MaxDiffRatio > 1 {
			return out, errors.New("VISUAL_MAX_DIFF_RATIO_INVALID")
		}
	}
	out.Threshold = parsed.Threshold
	out.Antialiasing = parsed.Antialiasing
	out.MaxDiffRatio = parsed.MaxDiffRatio
	if out.Comparator == "perceptual" && out.MaxDiffRatio == nil {
		defaultRatio := 0.02
		out.MaxDiffRatio = &defaultRatio
	}
	if !validCropMargins(parsed.CropMargins) {
		return out, errors.New("VISUAL_CROP_MARGINS_INVALID")
	}
	out.CropMargins = parsed.CropMargins
	for _, region := range parsed.IgnoreRegions {
		values := []float64{region.X1, region.Y1, region.X2, region.Y2}
		for _, value := range values {
			if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 1 {
				return out, errors.New("VISUAL_IGNORE_REGION_INVALID")
			}
		}
		if region.X2 <= region.X1 || region.Y2 <= region.Y1 {
			return out, errors.New("VISUAL_IGNORE_REGION_INVALID")
		}
	}
	out.IgnoreRegions = parsed.IgnoreRegions
	for _, entry := range parsed.CanonicalProfiles {
		if strings.TrimSpace(entry) == "" {
			return out, errors.New("VISUAL_CANONICAL_PROFILES_INVALID")
		}
	}
	out.CanonicalProfiles = parsed.CanonicalProfiles
	out.AllowProfileSkip = parsed.AllowProfileSkip
	if parsed.Target != nil {
		if err := parsed.Target.validate("VISUAL_TARGET"); err != nil {
			return out, err
		}
		out.Target = parsed.Target
	}
	return out, nil
}

func canonicalProfileMatches(profile renderProfile, entries []string) bool {
	key := profile.key()
	platform := profile.platform()
	for _, entry := range entries {
		token := strings.TrimSpace(entry)
		if token == key {
			return true
		}
		shorthand := sanitizeProfileToken(token)
		if shorthand == platform && (shorthand == "android" || shorthand == "ios" || shorthand == "harmony") {
			return true
		}
	}
	return false
}

// canonicalProfileSkip reports a pass that did not read or compare a baseline.
// A non-empty canonical list skips only when the current profile is outside it
// and allowProfileSkip is not explicitly false.
func canonicalProfileSkip(options visualOptions, profile renderProfile) (map[string]any, bool) {
	if len(options.CanonicalProfiles) == 0 {
		return nil, false
	}
	if options.AllowProfileSkip != nil && !*options.AllowProfileSkip {
		return nil, false
	}
	if canonicalProfileMatches(profile, options.CanonicalProfiles) {
		return nil, false
	}
	facts := map[string]any{
		"skippedProfile":          true,
		"pixelComparisonExecuted": false,
		"reason":                  "NON_CANONICAL_PROFILE",
		"currentProfile":          profile.key(),
		"canonicalProfiles":       append([]string(nil), options.CanonicalProfiles...),
	}
	mergeProfileFacts(facts, profile)
	return facts, true
}

func validCropMargins(margins []float64) bool {
	if len(margins) == 0 {
		return true
	}
	if len(margins) != 4 {
		return false
	}
	for _, margin := range margins {
		if margin < 0 || margin >= 1 {
			return false
		}
	}
	return margins[0]+margins[1] < 1 && margins[2]+margins[3] < 1
}

func visualComponentBaseline(baseline string) bool {
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(baseline)))
	return strings.HasPrefix(clean, "components/") &&
		!strings.HasPrefix(clean, "../") &&
		!strings.Contains(clean, "/../")
}

func visualNodes(observation contracts.Observation, raw json.RawMessage, visibleOnly bool) ([]contracts.UINode, error) {
	var selector any
	if err := json.Unmarshal(raw, &selector); err != nil || selector == nil {
		return nil, errors.New("VISUAL_TARGET_SELECTOR_INVALID")
	}
	if visibleOnly {
		selector = map[string]any{"kind": "and", "locators": []any{selector, map[string]any{"visible": true}}}
	}
	nodes, err := resolveCapturedSelector(observation, selector)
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

// renderProfile is the logical rendering configuration shared by devices.
// It is derived from executor viewport facts. Device IDs, models and OS
// versions never enter the profile; physical pixel size is kept only as
// provenance only and never enter the production profile key.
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

// manifest returns the persisted profile description stored under
// baseline.json profiles[profileKey].
func (p renderProfile) manifest() map[string]any {
	width, height := p.logicalSize()
	return map[string]any{
		"platform":        p.platform(),
		"orientation":     p.orientation(),
		"logicalViewport": map[string]any{"width": width, "height": height},
		"densityBucket":   p.densityLabel(),
		"fontScaleBucket": p.fontScale(),
		"theme":           p.theme(),
		"locale":          p.locale(),
		"key":             p.key(),
		"facts":           p.provenance(),
	}
}

// facts returns the render profile facts recorded in step and checkVisual
// assertion JSON.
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

type baselineManifest struct {
	SchemaVersion int                  `json:"schemaVersion,omitempty"`
	Status        string               `json:"status,omitempty"`
	IgnoreRegions []visualIgnoreRegion `json:"ignoreRegions,omitempty"`
	Variants      map[string]string    `json:"variants"`
	Profiles      map[string]any       `json:"profiles,omitempty"`
	Provenance    map[string]any       `json:"provenance,omitempty"`
}

type baselineResolution struct {
	ImagePath  string
	Variant    string
	Manifest   *baselineManifest
	ProfileKey string
}

func hasPathSegment(value, segment string) bool {
	clean := "/" + strings.Trim(filepath.ToSlash(filepath.Clean(value)), "/") + "/"
	return strings.Contains(clean, "/"+segment+"/")
}

func hasBaselineCandidateSegment(value string) bool {
	return hasPathSegment(value, "__baseline-candidates__")
}

// resolveBaseline locates the read-only formal baseline image for this run.
// It reads only inside root (the frozen inputsRoot in checkVisual). Candidate
// directories are never readable as formal baselines.
func resolveBaseline(root, baseline string, profile renderProfile) (baselineResolution, error) {
	fail := baselineResolution{}
	clean := filepath.Clean(filepath.FromSlash(baseline))
	if filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") || hasBaselineCandidateSegment(clean) {
		return fail, errors.New("BASELINE_PATH_INVALID")
	}
	key := profile.key()
	nonManifestError := func(resolved string) error {
		return errors.New("BASELINE_MANIFEST_REQUIRED:" + filepath.Base(resolved))
	}
	candidates := []string{filepath.Join(root, clean), filepath.Join(root, "cases", clean)}
	if !strings.Contains(clean, "__baselines__") {
		candidates = append(candidates, filepath.Join(root, "cases", "__baselines__", clean))
	}
	var resolved string
	for _, candidate := range candidates {
		if hasBaselineCandidateSegment(candidate) {
			continue
		}
		if info, statErr := os.Stat(candidate); statErr == nil {
			resolved = candidate
			if !info.IsDir() {
				return fail, nonManifestError(resolved)
			}
			break
		}
	}
	if resolved == "" {
		if visualComponentBaseline(baseline) || strings.Contains(filepath.ToSlash(clean), "/__baselines__/components/") {
			return fail, errors.New("BASELINE_NOT_FOUND")
		}
		matches := []string{}
		_ = filepath.WalkDir(filepath.Join(root, "cases"), func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if entry.IsDir() && entry.Name() == "__baseline-candidates__" {
				return filepath.SkipDir
			}
			if hasBaselineCandidateSegment(path) || !hasPathSegment(path, "__baselines__") {
				return nil
			}
			if entry.IsDir() && filepath.Base(path) == filepath.Base(clean) {
				matches = append(matches, path)
				return filepath.SkipDir
			}
			if !entry.IsDir() && filepath.Base(path) == filepath.Base(clean) {
				matches = append(matches, path)
			}
			return nil
		})
		if len(matches) == 1 {
			resolved = matches[0]
			if info, statErr := os.Stat(resolved); statErr == nil && !info.IsDir() {
				return fail, nonManifestError(resolved)
			}
		} else if len(matches) > 1 {
			return fail, errors.New("BASELINE_AMBIGUOUS")
		} else {
			return fail, errors.New("BASELINE_NOT_FOUND")
		}
	}
	relative, relErr := filepath.Rel(root, resolved)
	if relErr != nil {
		return fail, errors.New("BASELINE_PATH_INVALID")
	}
	relative = filepath.ToSlash(relative)
	if hasBaselineCandidateSegment(relative) {
		return fail, errors.New("BASELINE_MANIFEST_UNPUBLISHED:" + filepath.Base(resolved))
	}
	formal := hasPathSegment(relative, "__baselines__") ||
		strings.HasPrefix(relative, "components/") ||
		strings.HasPrefix(relative, "cases/components/")
	if !formal {
		return fail, errors.New("BASELINE_MANIFEST_UNPUBLISHED:" + filepath.Base(resolved))
	}
	manifestBytes, err := os.ReadFile(filepath.Join(resolved, "baseline.json"))
	if err != nil {
		return fail, errors.New("BASELINE_MANIFEST_MISSING:" + filepath.Base(resolved))
	}
	var parsed baselineManifest
	if err := json.Unmarshal(manifestBytes, &parsed); err != nil {
		return fail, errors.New("BASELINE_MANIFEST_INVALID:" + filepath.Base(resolved))
	}
	status := strings.ToLower(strings.TrimSpace(parsed.Status))
	if status != "" && status != "approved" {
		return fail, errors.New("BASELINE_MANIFEST_UNPUBLISHED:" + filepath.Base(resolved))
	}
	if len(parsed.Variants) == 0 {
		return fail, errors.New("BASELINE_VARIANTS_EMPTY:" + filepath.Base(resolved))
	}
	parseVariant := func(variantKey, file string) (baselineResolution, error) {
		cleanFile := filepath.Clean(filepath.FromSlash(file))
		if cleanFile == "." || cleanFile == ".." || filepath.IsAbs(cleanFile) ||
			strings.HasPrefix(cleanFile, "..") || hasBaselineCandidateSegment(cleanFile) {
			return fail, errors.New("BASELINE_VARIANT_FILE_INVALID:" + file)
		}
		imagePath := filepath.Join(resolved, cleanFile)
		if info, statErr := os.Stat(imagePath); statErr != nil || info.IsDir() {
			return fail, errors.New("BASELINE_NOT_FOUND:variant-file=" + file)
		}
		return baselineResolution{
			ImagePath:  imagePath,
			Variant:    variantKey,
			Manifest:   &parsed,
			ProfileKey: key,
		}, nil
	}
	if file, ok := parsed.Variants[key]; ok {
		return parseVariant(key, file)
	}
	available := make([]string, 0, len(parsed.Variants))
	for name := range parsed.Variants {
		available = append(available, name)
	}
	sort.Strings(available)
	return fail, fmt.Errorf("BASELINE_PROFILE_NOT_FOUND:%s:available=%s", key, strings.Join(available, ","))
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

func (o *Orchestrator) checkVisual(ctx context.Context, c *cellRun, params map[string]any) (outcome stepOutcome) {
	id, baseline := getString(params, "obligationId"), getString(params, "baseline")
	target := baseline
	assertion := rundirAssertion(id, "visual", baseline, "")
	if baseline == "" {
		return stepOutcome{Target: target, Assertion: assertion, Err: errors.New("BASELINE_REQUIRED")}
	}
	options, err := getVisualOptions(params)
	if err != nil {
		return stepOutcome{Target: target, Assertion: assertion, Err: err}
	}
	observation, raw, err := c.observeCombined(ctx)
	if err != nil {
		return stepOutcome{Target: target, Assertion: assertion, Err: errors.New("SCREENSHOT_UNAVAILABLE: " + err.Error())}
	}
	if len(raw.Screenshot) == 0 {
		return stepOutcome{Target: target, Assertion: assertion, Err: errors.New("SCREENSHOT_UNAVAILABLE")}
	}
	// Archive the exact frame used by the assertion, including failure evidence.
	defer func() { outcome.RawObservation = &raw }()
	profile := profileFromObservation(string(c.device.Platform), raw.Viewport, raw.Screenshot)
	facts := map[string]any{}
	mergeProfileFacts(facts, profile)
	if options.Target != nil {
		facts["visualTarget"] = options.Target
	}
	if len(options.CropMargins) != 0 {
		facts["cropMargins"] = options.CropMargins
	}
	updateFacts := func() {
		encoded, _ := json.Marshal(facts)
		assertion.Actual = string(encoded)
	}
	updateFacts()
	if skipFacts, skip := canonicalProfileSkip(options, profile); skip {
		for key, value := range skipFacts {
			facts[key] = value
		}
		updateFacts()
		return stepOutcome{Target: target, Assertion: assertion, Value: typedCheckResult(c, id, "visual", "deterministic", "profile-skipped", "pass")}
	}
	input := casepkg.ComponentBaselineInput(c.inputsRoot, c.casePath, baseline)
	resolution, err := resolveBaseline(c.inputsRoot, input, profile)
	if err != nil {
		facts["error"] = err.Error()
		updateFacts()
		return stepOutcome{Target: target, Assertion: assertion, Err: err}
	}
	manifest := resolution.Manifest
	facts["variant"] = resolution.Variant
	updateFacts()
	actualBytes := raw.Screenshot
	// Approved run candidates are cropped from archived step JPEGs. Project
	// the same frame to that pixel grid before resolving the target bounds.
	provenance, _ := manifest.Provenance[resolution.Variant].(map[string]any)
	if source, _ := provenance["sourceCandidate"].(string); source != "" {
		actualBytes, err = screenshotJPEG(raw.Screenshot)
		if err != nil {
			return stepOutcome{Target: target, Assertion: assertion, Err: err}
		}
		facts["comparisonSource"] = "step-jpeg"
	}
	var targetBounds *[4]int
	if options.Target != nil {
		if !visualComponentBaseline(baseline) {
			facts["error"] = "COMPONENT_BASELINE_PATH_REQUIRED"
			updateFacts()
			return stepOutcome{Target: target, Assertion: assertion, Err: errors.New("COMPONENT_BASELINE_PATH_REQUIRED")}
		}
		if manifest == nil {
			facts["error"] = "COMPONENT_BASELINE_MANIFEST_REQUIRED"
			updateFacts()
			return stepOutcome{Target: target, Assertion: assertion, Err: errors.New("COMPONENT_BASELINE_MANIFEST_REQUIRED")}
		}
		cropped, bounds, err := cropVisualTarget(observation, actualBytes, options.Target)
		if err != nil {
			facts["error"] = err.Error()
			updateFacts()
			return stepOutcome{Target: target, Assertion: assertion, Err: err}
		}
		actualBytes = cropped
		targetBounds = &bounds
		facts["targetBounds"] = bounds[:]
		updateFacts()
	}
	// Manifest-declared dynamic regions apply on top of assertion options.
	if manifest != nil && len(manifest.IgnoreRegions) != 0 && len(options.IgnoreRegions) == 0 {
		options.IgnoreRegions = manifest.IgnoreRegions
	}
	// Baselines are read-only inputs. Only the expected file below is read from
	// c.inputsRoot; the current frame is written to an OS temp directory.
	expected, err := os.ReadFile(resolution.ImagePath)
	if err != nil {
		return stepOutcome{Target: target, Assertion: assertion, Err: err}
	}
	dir, err := os.MkdirTemp("", "vilox-visual-")
	if err != nil {
		return stepOutcome{Target: target, Assertion: assertion, Err: err}
	}
	defer os.RemoveAll(dir)
	expectedPath, actualPath, diffPath := filepath.Join(dir, "baseline.png"), filepath.Join(dir, "actual.png"), filepath.Join(dir, "diff.png")
	expectedPNG, err := encodePNG8(expected)
	if err != nil {
		facts["error"] = "BASELINE_IMAGE_DECODE_FAILED"
		updateFacts()
		return stepOutcome{Target: target, Assertion: assertion, Err: errors.New("BASELINE_IMAGE_DECODE_FAILED")}
	}
	actualPNG, err := encodePNG8(actualBytes)
	if err != nil {
		facts["error"] = "ACTUAL_IMAGE_DECODE_FAILED"
		updateFacts()
		return stepOutcome{Target: target, Assertion: assertion, Err: errors.New("ACTUAL_IMAGE_DECODE_FAILED")}
	}
	if err := os.WriteFile(expectedPath, expectedPNG, 0600); err != nil {
		return stepOutcome{Target: target, Assertion: assertion, Err: err}
	}
	if err := os.WriteFile(actualPath, actualPNG, 0600); err != nil {
		return stepOutcome{Target: target, Assertion: assertion, Err: err}
	}
	wire := map[string]any{"comparator": options.Comparator}
	if options.Threshold != nil {
		wire["threshold"] = *options.Threshold
	}
	if options.Antialiasing != nil {
		wire["antialiasing"] = *options.Antialiasing
	}
	if options.MaxDiffRatio != nil {
		wire["maxDiffRatio"] = *options.MaxDiffRatio
	}
	if len(options.CropMargins) != 0 {
		wire["cropMargins"] = options.CropMargins
	}
	if len(options.IgnoreRegions) != 0 {
		wire["ignoreRegions"] = options.IgnoreRegions
	}
	optionsJSON, err := json.Marshal(wire)
	if err != nil {
		return stepOutcome{Target: target, Assertion: assertion, Err: err}
	}
	output, err := providers.Run(ctx, providers.Command{Tool: o.Workers.Node, Args: []string{filepath.Join(filepath.Dir(o.Workers.Bootstrap), "visual.js"), expectedPath, actualPath, diffPath, string(optionsJSON)}})
	if err != nil {
		return stepOutcome{Target: target, Assertion: assertion, Err: err}
	}
	var result struct {
		Equal          bool     `json:"equal"`
		Valid          bool     `json:"valid"`
		Comparator     string   `json:"comparator"`
		DiffCount      *int     `json:"diffCount"`
		DiffPercentage *float64 `json:"diffPercentage"`
		PixelDiffRatio *float64 `json:"pixelDiffRatio"`
		MaxDiffRatio   *float64 `json:"maxDiffRatio"`
		Score          *float64 `json:"score"`
		Reason         string   `json:"reason"`
		Error          string   `json:"error"`
	}
	if json.Unmarshal(output, &result) != nil || !result.Valid {
		detail := result.Error
		if detail == "" {
			detail = "unparseable comparator output"
		}
		facts["error"] = detail
		updateFacts()
		return stepOutcome{Target: target, Assertion: assertion, Err: errors.New("VISUAL_COMPARISON_INVALID:" + detail)}
	}
	facts["pixelComparisonExecuted"] = true
	facts["comparator"] = result.Comparator
	if targetBounds != nil {
		facts["targetBounds"] = targetBounds[:]
	}
	if options.MaxDiffRatio != nil {
		facts["maxDiffRatio"] = *options.MaxDiffRatio
	}
	if result.MaxDiffRatio != nil {
		facts["maxDiffRatio"] = *result.MaxDiffRatio
	}
	if result.DiffCount != nil {
		facts["diffCount"] = *result.DiffCount
	}
	if result.DiffPercentage != nil {
		facts["diffPercentage"] = *result.DiffPercentage
	}
	if result.PixelDiffRatio != nil {
		facts["pixelDiffRatio"] = *result.PixelDiffRatio
	}
	if result.Score != nil {
		facts["score"] = *result.Score
	}
	if result.Reason != "" {
		facts["reason"] = result.Reason
	}
	if encoded, readErr := os.ReadFile(diffPath); readErr == nil && len(encoded) != 0 {
		if item, putErr := c.putEvidence("visual-diff", encoded); putErr == nil {
			facts["diffEvidenceId"] = item.EvidenceID
		}
	}
	updateFacts()
	if !result.Equal {
		summary := "ASSERTION_FAILED: screenshot differs from baseline"
		if result.DiffPercentage != nil {
			summary = fmt.Sprintf("ASSERTION_FAILED: screenshot differs from baseline by %.2f%%", *result.DiffPercentage)
		}
		return stepOutcome{Target: target, Assertion: assertion, Err: errors.New(summary)}
	}
	strength := "odiff"
	if result.Comparator == "exact" {
		strength = "exact"
	} else if result.Comparator == "perceptual" {
		strength = "perceptual"
	}
	return stepOutcome{Target: target, Assertion: assertion, Value: typedCheckResult(c, id, "visual", "deterministic", strength, "pass")}
}

func viewportInt(viewport map[string]any, key string, index int) int {
	width, height := viewportPair(viewport, key)
	if index == 0 {
		return width
	}
	if index == 1 {
		return height
	}
	return 0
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
