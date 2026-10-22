package privacy

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"reflect"
	"regexp"
	"sort"
	"strings"
)

// Context is an immutable, workspace-scoped policy and freshly loaded secret
// snapshot. Do not reuse it across capture, persistence or egress boundaries.
type Context struct {
	workspace, fingerprint, egress string
	apps                           map[string]string
	allowed                        map[string][]string
	forbiddenApps                  []string
	sensitive, forbidden           []map[string]string
	publicInputs                   []publicInputPolicy
	headers                        map[string]bool
	known                          map[string]string
	secrets                        map[string][]byte
	numericKnown                   map[string]bool
}

var secretName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_./-]{0,127}$`)
var headerName = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

func ValidSecretRef(ref string) bool {
	name, ok := strings.CutPrefix(ref, "keychain:vilox/")
	if !ok || !secretName.MatchString(name) {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func stringsField(value any) ([]string, error) {
	if value == nil {
		return []string{}, nil
	}
	var result []string
	switch v := value.(type) {
	case []string:
		result = append([]string{}, v...)
	case []any:
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, errors.New("PRIVACY_STRING_LIST_REQUIRED")
			}
			result = append(result, s)
		}
	default:
		return nil, errors.New("PRIVACY_STRING_LIST_REQUIRED")
	}
	if len(result) > 256 {
		return nil, errors.New("PRIVACY_POLICY_LIST_BUDGET")
	}
	for _, s := range result {
		if s == "" {
			return nil, errors.New("PRIVACY_EMPTY_POLICY_VALUE")
		}
	}
	sort.Strings(result)
	return result, nil
}

func selectorsField(value any) ([]map[string]string, error) {
	if value == nil {
		return []map[string]string{}, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, errors.New("PRIVACY_SELECTOR_INVALID")
	}
	var selectors []map[string]string
	if err = json.Unmarshal(raw, &selectors); err != nil || selectors == nil || len(selectors) > 256 {
		return nil, errors.New("PRIVACY_SELECTOR_INVALID")
	}
	for _, selector := range selectors {
		if len(selector) == 0 {
			return nil, errors.New("PRIVACY_SELECTOR_INVALID")
		}
		for key, value := range selector {
			if (key != "id" && key != "text" && key != "nodeId") || value == "" {
				return nil, errors.New("PRIVACY_SELECTOR_INVALID")
			}
		}
	}
	return selectors, nil
}

func parseWorkspace(w contracts.Workspace) (*Context, []string, error) {
	if w.WorkspaceID == "" {
		return nil, nil, errors.New("WORKSPACE_REQUIRED")
	}
	c := &Context{workspace: w.WorkspaceID, egress: "masked-only", apps: map[string]string{}, allowed: map[string][]string{}, headers: map[string]bool{}, known: map[string]string{}}
	c.secrets = map[string][]byte{}
	if value, ok := w.Policy["modelEgress"]; ok {
		mode, valid := value.(string)
		if !valid || (mode != "masked-only" && mode != "local-only") {
			return nil, nil, errors.New("MODEL_EGRESS_POLICY_INVALID")
		}
		c.egress = mode
	}
	refs, err := stringsField(w.Policy["secretRefs"])
	if err != nil {
		return nil, nil, err
	}
	for _, ref := range refs {
		if !ValidSecretRef(ref) {
			return nil, nil, errors.New("SECRET_REF_INVALID")
		}
	}
	c.forbiddenApps, err = stringsField(w.Policy["forbiddenModelApps"])
	if err != nil {
		return nil, nil, err
	}
	c.sensitive, err = selectorsField(w.Privacy["sensitiveSelectors"])
	if err != nil {
		return nil, nil, err
	}
	c.forbidden, err = selectorsField(w.Privacy["forbiddenModelSelectors"])
	if err != nil {
		return nil, nil, err
	}
	c.publicInputs = []publicInputPolicy{}
	if value, declared := w.Privacy["publicInputs"]; declared {
		c.publicInputs, err = publicInputsField(value, w)
		if err != nil {
			return nil, nil, err
		}
	}
	headers, err := stringsField(w.Privacy["sensitiveHeaders"])
	if err != nil {
		return nil, nil, err
	}
	for _, name := range headers {
		if !headerName.MatchString(name) {
			return nil, nil, errors.New("PRIVACY_HEADER_NAME_INVALID")
		}
		c.headers[strings.ToLower(name)] = true
	}
	for platform, app := range w.Apps {
		c.apps[platform] = app
	}
	for platform, apps := range w.AllowedApps {
		c.allowed[platform] = append([]string{}, apps...)
		sort.Strings(c.allowed[platform])
	}
	return c, refs, nil
}

// ValidateWorkspace checks policy types before saving. Other Policy fields belong
// to their domain owners; Privacy has a closed set of supported declarations.
func ValidateWorkspace(w contracts.Workspace) error {
	if _, _, err := parseWorkspace(w); err != nil {
		return err
	}
	for key := range w.Privacy {
		switch key {
		case "sensitiveSelectors", "forbiddenModelSelectors", "sensitiveHeaders", "publicInputs", "rawRetentionDays", "redactedRetentionDays", "maxBytes":
		default:
			return errors.New("PRIVACY_POLICY_FIELD_UNKNOWN")
		}
	}
	return nil
}

func (p *Privacy) ForWorkspace(w contracts.Workspace) (*Context, error) {
	if p == nil || p.Keys == nil {
		return nil, errors.New("WORKSPACE_PRIVACY_KEY_UNAVAILABLE")
	}
	if err := ValidateWorkspace(w); err != nil {
		return nil, err
	}
	c, refs, err := parseWorkspace(w)
	if err != nil {
		return nil, err
	}
	// Resolve every current ref at every boundary; only this workspace's
	// current and previously registered values enter its redaction context.
	current := map[string]string{}
	for _, ref := range refs {
		value, err := p.Keys.Get("secret/" + strings.TrimPrefix(ref, "keychain:vilox/"))
		if err != nil || len(value) == 0 || len(value) > 64<<10 {
			return nil, errors.New("WORKSPACE_SECRET_UNAVAILABLE")
		}
		current[string(value)] = "[redacted]"
		c.secrets[ref] = bytes.Clone(value)
	}
	p.mu.Lock()
	if p.workspaceKnown[c.workspace] == nil {
		p.workspaceKnown[c.workspace] = map[string]string{}
	}
	for value, replacement := range current {
		p.workspaceKnown[c.workspace][value] = replacement
	}
	for value, replacement := range p.workspaceKnown[c.workspace] {
		c.known[value] = replacement
	}
	p.mu.Unlock()
	c.numericKnown = map[string]bool{}
	for value := range c.known {
		if numeric, ok := numericKey(value); ok {
			c.numericKnown[numeric] = true
		}
	}
	knownHashes := map[string]string{}
	for value, replacement := range c.known {
		knownHashes[Hash([]byte(value))] = replacement
	}
	policy, err := json.Marshal(map[string]any{"version": "workspace-privacy-v1", "workspace": c.workspace, "egress": c.egress, "apps": c.apps, "allowed": c.allowed, "forbiddenApps": c.forbiddenApps, "sensitive": c.sensitive, "forbidden": c.forbidden, "publicInputs": c.publicInputs, "headers": c.headers, "secretRefs": refs, "known": knownHashes})
	if err != nil {
		return nil, err
	}
	key, err := p.WorkspaceKey(c.workspace)
	if err != nil {
		return nil, errors.New("WORKSPACE_PRIVACY_KEY_UNAVAILABLE")
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(policy)
	c.fingerprint = hex.EncodeToString(mac.Sum(nil))
	return c, nil
}

func (c *Context) WorkspaceID() string { return c.workspace }
func (c *Context) Fingerprint() string { return c.fingerprint }
func (c *Context) Secret(ref string) ([]byte, error) {
	value, ok := c.secrets[ref]
	if !ok {
		return nil, errors.New("SECRET_REF_NOT_ALLOWED")
	}
	return bytes.Clone(value), nil
}
func (c *Context) LocalOnly() bool               { return c.egress == "local-only" }
func (c *Context) RedactText(text string) string { return c.redactString(text) }
func (c *Context) HasSecret(text string) bool {
	for secret := range c.known {
		if strings.Contains(text, secret) {
			return true
		}
	}
	return false
}
func (c *Context) redactString(text string) string {
	if len(c.known) == 0 {
		return text
	}
	// A boundary may receive already-masked evidence. Only these exact
	// reserved tokens are opaque; ordinary business words remain subject
	// to the dictionary. A longer secret spanning a token still wins.
	replacements := make(map[string]string, len(c.known)+2)
	for key, value := range c.known {
		replacements[key] = value
	}
	replacements["[redacted]"] = "[redacted]"
	replacements["[masked]"] = "[masked]"
	keys := make([]string, 0, len(replacements))
	for key := range replacements {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) > len(keys[j])
		}
		return keys[i] < keys[j]
	})
	pairs := make([]string, 0, len(keys)*2)
	for _, key := range keys {
		pairs = append(pairs, key, replacements[key])
	}
	// Replace scans the original input once. New placeholders never enter
	// another dictionary pass and therefore cannot grow recursively.
	return strings.NewReplacer(pairs...).Replace(text)
}
func (c *Context) RedactValue(value any) any {
	if result, ok := c.protocolValue(value); ok {
		return result
	}
	switch x := value.(type) {
	case nil:
		return nil
	case string:
		return c.redactString(x)
	case json.Number:
		return c.redactNumber(x.String(), x)
	case float64, float32, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		raw, err := json.Marshal(x)
		if err != nil {
			return "[unavailable]"
		}
		return c.redactNumber(string(raw), x)
	case bool:
		return x
	case map[string]any:
		out := map[string]any{}
		node := contracts.UINode{}
		node.ID, _ = x["id"].(string)
		node.Text, _ = x["text"].(string)
		node.NodeID, _ = x["nodeId"].(string)
		maskText, _ := x["sensitive"].(bool)
		for _, selector := range c.sensitive {
			if matchNode(node, selector) {
				maskText = true
			}
		}
		for key, v := range x {
			if key == "text" && maskText {
				out[key] = "[masked]"
				continue
			}
			if key == "requestHeaders" || key == "responseHeaders" || key == "headers" {
				var headers map[string]any
				if decodeProtocol(v, &headers) && headers != nil {
					masked := map[string]any{}
					for name, h := range headers {
						if text, ok := h.(string); ok {
							masked[name] = c.Header(name, text)
						} else if c.Header(name, "") == "[redacted]" {
							masked[name] = "[redacted]"
						} else {
							masked[name] = c.RedactValue(h)
						}
					}
					out[c.redactString(key)] = masked
					continue
				}
			}
			out[c.redactString(key)] = c.RedactValue(v)
		}
		return out
	}
	v := reflect.ValueOf(value)
	if v.IsValid() && (v.Kind() == reflect.Slice || v.Kind() == reflect.Array) {
		out := make([]any, v.Len())
		for i := range out {
			out[i] = c.RedactValue(v.Index(i).Interface())
		}
		return out
	}
	if v.IsValid() && v.Kind() == reflect.Map && v.Type().Key().Kind() == reflect.String {
		out := map[string]any{}
		iterator := v.MapRange()
		for iterator.Next() {
			out[iterator.Key().String()] = c.RedactValue(iterator.Value().Interface())
		}
		return c.RedactValue(out)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return "[unavailable]"
	}
	decoded, err := decodePrivacyJSON(raw)
	if err != nil {
		return "[unavailable]"
	}
	return c.RedactValue(decoded)
}

var jsonNumeric = regexp.MustCompile(`^-?[0-9]+(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?$`)

// Normalize decimal digits and scale without a float conversion or allocating an
// exponent-sized integer. Numerically equivalent OTP representations match.
func numericKey(raw string) (string, bool) {
	if !jsonNumeric.MatchString(raw) {
		return "", false
	}
	sign := ""
	if strings.HasPrefix(raw, "-") {
		sign = "-"
		raw = raw[1:]
	}
	exponent := new(big.Int)
	if index := strings.IndexAny(raw, "eE"); index >= 0 {
		suffix := raw[index+1:]
		if len(suffix) > 1024 {
			return "", false
		}
		if _, ok := exponent.SetString(suffix, 10); !ok {
			return "", false
		}
		raw = raw[:index]
	}
	fraction := 0
	if index := strings.IndexByte(raw, '.'); index >= 0 {
		fraction = len(raw) - index - 1
		raw = raw[:index] + raw[index+1:]
	}
	raw = strings.TrimLeft(raw, "0")
	if raw == "" {
		return "0", true
	}
	trimmed := strings.TrimRight(raw, "0")
	exponent.Add(exponent, big.NewInt(int64(len(raw)-len(trimmed)-fraction)))
	return sign + trimmed + ":" + exponent.String(), true
}
func (c *Context) redactNumber(raw string, original any) any {
	if c.HasSecret(raw) {
		return "[redacted]"
	}
	key, ok := numericKey(raw)
	if !ok {
		return "[unavailable-number]"
	}
	if c.numericKnown[key] {
		return "[redacted]"
	}
	return original
}
func decodePrivacyJSON(raw []byte) (any, error) {
	var v any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&v); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("TRAILING_JSON_DATA")
	}
	return v, nil
}

func (c *Context) Redact(raw []byte) []byte {
	value, decodeErr := decodePrivacyJSON(raw)
	if decodeErr == nil {
		if b, err := json.Marshal(c.RedactValue(value)); err == nil {
			return b
		}
	}
	return []byte(c.redactString(string(raw)))
}
func (c *Context) Header(name, value string) string {
	lower := strings.ToLower(name)
	if c.headers[lower] {
		return "[redacted]"
	}
	switch lower {
	case "authorization", "cookie", "set-cookie", "proxy-authorization":
		return "[redacted]"
	}
	return c.redactString(value)
}
func matchNode(n contracts.UINode, s map[string]string) bool {
	for key, value := range s {
		switch key {
		case "id":
			if n.ID != value {
				return false
			}
		case "text":
			if n.Text != value {
				return false
			}
		case "nodeId":
			if n.NodeID != value {
				return false
			}
		}
	}
	return true
}
func (c *Context) ModelAppAllowed(platform, app string) bool {
	if app == "" {
		return false
	}
	for _, forbidden := range c.forbiddenApps {
		if app == forbidden {
			return false
		}
	}
	if c.apps[platform] == app {
		return true
	}
	for _, allowed := range c.allowed[platform] {
		if app == allowed {
			return true
		}
	}
	return false
}
func (c *Context) ModelTextAllowed() bool { return len(c.forbiddenApps) == 0 && len(c.forbidden) == 0 }

// Capture can only be constructed by the masking mechanism. It binds the exact
// bytes, source App and privacy fingerprint; callers cannot assert masking.
type Capture struct {
	context                  *Context
	tree, image              []byte
	mask, platform, app, seq string
	allowed                  bool
}

func (c *Context) MaskCapture(first, second []contracts.UINode, image []byte, stable bool, platform, app, seq string) (*Capture, error) {
	clone := func(nodes []contracts.UINode) ([]contracts.UINode, error) {
		raw, err := json.Marshal(nodes)
		var out []contracts.UINode
		if err == nil {
			err = json.Unmarshal(raw, &out)
		}
		return out, err
	}
	a, err := clone(first)
	if err != nil {
		return nil, err
	}
	b, err := clone(second)
	if err != nil {
		return nil, err
	}
	allowed := c.ModelAppAllowed(platform, app)
	c.classifyPublicInputs(a, b, platform, app)
	var mark func([]contracts.UINode)
	mark = func(nodes []contracts.UINode) {
		for i := range nodes {
			n := &nodes[i]
			for _, s := range c.forbidden {
				if matchNode(*n, s) {
					allowed = false
				}
			}
			n.Sensitive = c.sensitiveNode(*n)
			mark(n.Children)
		}
	}
	mark(a)
	mark(b)
	rects := func(nodes []contracts.UINode) []Rect {
		out := []Rect{}
		var walk func([]contracts.UINode)
		walk = func(ns []contracts.UINode) {
			for _, n := range ns {
				if n.Sensitive && len(n.Bounds) == 4 {
					out = append(out, Rect{int(n.Bounds[0]), int(n.Bounds[1]), int(n.Bounds[2]), int(n.Bounds[3])})
				}
				walk(n.Children)
			}
		}
		walk(nodes)
		return out
	}
	masked, status := append([]byte{}, image...), "mask_unreliable"
	if stable {
		masked, status, err = Mask(image, rects(a), rects(b))
		if err != nil {
			status = "mask_unreliable"
			masked = append([]byte{}, image...)
		}
	}
	tree, err := json.Marshal(c.RedactValue(a))
	if err != nil {
		return nil, err
	}
	return &Capture{context: c, tree: tree, image: masked, mask: status, platform: platform, app: app, seq: seq, allowed: allowed && status == "masked"}, nil
}
func (c *Capture) Fingerprint() string {
	if c == nil || c.context == nil {
		return ""
	}
	return c.context.Fingerprint()
}
func (c *Capture) WorkspaceID() string {
	if c == nil || c.context == nil {
		return ""
	}
	return c.context.WorkspaceID()
}
func (c *Capture) AppContext() string { return c.app }
func (c *Capture) Platform() string   { return c.platform }
func (c *Capture) CaptureSeq() string { return c.seq }
func (c *Capture) Mask() string       { return c.mask }
func (c *Capture) ModelAllowed() bool { return c.allowed }
func (c *Capture) Bytes(kind string) ([]byte, error) {
	switch kind {
	case "tree":
		return bytes.Clone(c.tree), nil
	case "screenshot":
		return bytes.Clone(c.image), nil
	default:
		return nil, errors.New("CAPTURE_KIND_REQUIRED")
	}
}
func (c *Capture) Tree() []contracts.UINode {
	var tree []contracts.UINode
	_ = json.Unmarshal(c.tree, &tree)
	return tree
}
