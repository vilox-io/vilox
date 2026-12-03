package bilibili

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"dev.vilox/engine/extensions/bilibili/internal/netplane"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

const (
	mockDefaultSceneID   = "default"
	mockDefaultSceneName = "默认"
	mockLegacySceneID    = "legacy"
	mockLegacySceneName  = "legacy"
)

// MigrationSkip is one record the plugin did not turn into a Mock rule.
type MigrationSkip struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// MockLibraryDocument is the migrated library plus the records the plugin
// could not represent.
type MockLibraryDocument struct {
	Library contracts.MockLibrary `json:"library"`
	Skipped []MigrationSkip       `json:"skipped"`
}

type mockSelectionChoice struct {
	responseID string
	enabled    bool
	set        bool
}

type mockRuleBuild struct {
	rule    contracts.MockRule
	names   map[string]bool
	choices map[string]mockSelectionChoice
}

type mockLibraryBuilder struct {
	rules         map[string]*mockRuleBuild
	ruleOrder     []string
	scenes        map[string]bool
	usedRuleNames map[string]bool
	seenEnvs      map[string]bool
	skipped       []MigrationSkip
}

func newMockLibraryBuilder() *mockLibraryBuilder {
	return &mockLibraryBuilder{
		rules:         map[string]*mockRuleBuild{},
		scenes:        map[string]bool{mockDefaultSceneName: true},
		usedRuleNames: map[string]bool{},
		seenEnvs:      map[string]bool{},
		skipped:       []MigrationSkip{},
	}
}

func (b *mockLibraryBuilder) skip(name, reason string) {
	b.skipped = append(b.skipped, MigrationSkip{Name: name, Reason: reason})
}

func (b *mockLibraryBuilder) rule(method, host, route, name string) *mockRuleBuild {
	key := strings.ToUpper(method) + "\n" + strings.ToLower(host) + "\n" + route
	if existing := b.rules[key]; existing != nil {
		return existing
	}
	unique := b.ruleName(host, name)
	build := &mockRuleBuild{
		rule: contracts.MockRule{
			RuleID:    "hassan-" + digest.Hash([]byte(key))[:16],
			Name:      unique,
			Match:     contracts.MockMatch{Method: strings.ToUpper(method), Host: host, Path: route},
			Responses: []contracts.MockResponse{},
		},
		names:   map[string]bool{},
		choices: map[string]mockSelectionChoice{},
	}
	b.rules[key] = build
	b.ruleOrder = append(b.ruleOrder, key)
	return build
}

func (b *mockLibraryBuilder) ruleName(host, name string) string {
	name = safeMockName(name)
	key := strings.ToLower(host) + "\x00" + name
	for index := 2; b.usedRuleNames[key]; index++ {
		key = strings.ToLower(host) + "\x00" + name + " (" + strconv.Itoa(index) + ")"
	}
	b.usedRuleNames[key] = true
	return strings.TrimPrefix(key, strings.ToLower(host)+"\x00")
}

func (b *mockLibraryBuilder) addResponse(build *mockRuleBuild, response contracts.MockResponse) string {
	response.Name = uniqueMockResponseName(build, response.Name)
	base := response.ResponseID
	for index := 2; build.responsesID(response.ResponseID); index++ {
		response.ResponseID = base + "-" + strconv.Itoa(index)
	}
	build.rule.Responses = append(build.rule.Responses, response)
	return response.ResponseID
}

func uniqueMockResponseName(build *mockRuleBuild, name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "response"
	}
	candidate := name
	for index := 2; build.names[candidate]; index++ {
		candidate = name + " (" + strconv.Itoa(index) + ")"
	}
	build.names[candidate] = true
	return candidate
}

func (b *mockRuleBuild) responsesID(responseID string) bool {
	for _, response := range b.rule.Responses {
		if response.ResponseID == responseID {
			return true
		}
	}
	return false
}

func (b *mockLibraryBuilder) choose(routeKey, scene, responseID string, enabled bool) {
	build := b.rules[routeKey]
	if build == nil || responseID == "" {
		return
	}
	if scene == "" {
		scene = mockDefaultSceneName
	}
	b.scenes[scene] = true
	current, exists := build.choices[scene]
	if exists && (current.enabled || !enabled) {
		return
	}
	build.choices[scene] = mockSelectionChoice{responseID: responseID, enabled: enabled, set: true}
}

func (b *mockLibraryBuilder) export() MockLibraryDocument {
	library := contracts.MockLibrary{
		Rules:         []contracts.MockRule{},
		Scenes:        []contracts.MockScene{},
		ActiveSceneID: mockDefaultSceneID,
	}
	for _, key := range b.ruleOrder {
		build := b.rules[key]
		library.Rules = append(library.Rules, build.rule)
	}
	sceneNames := make([]string, 0, len(b.scenes))
	for name := range b.scenes {
		sceneNames = append(sceneNames, name)
	}
	sort.Slice(sceneNames, func(i, j int) bool {
		if (sceneNames[i] == mockDefaultSceneName) != (sceneNames[j] == mockDefaultSceneName) {
			return sceneNames[i] == mockDefaultSceneName
		}
		return sceneNames[i] < sceneNames[j]
	})
	for _, name := range sceneNames {
		scene := contracts.MockScene{SceneID: mockSceneID(name), Name: name, Selections: map[string]any{}}
		for index := range library.Rules {
			rule := &library.Rules[index]
			build := b.ruleByID(rule.RuleID)
			if build == nil {
				continue
			}
			choice, ok := build.choices[name]
			if ok && choice.set {
				scene.Selections[rule.RuleID] = choice.responseID
			}
		}
		library.Scenes = append(library.Scenes, scene)
	}
	return MockLibraryDocument{Library: library, Skipped: b.skipped}
}

func (b *mockLibraryBuilder) ruleByID(ruleID string) *mockRuleBuild {
	for _, build := range b.rules {
		if build.rule.RuleID == ruleID {
			return build
		}
	}
	return nil
}

func mockSceneID(name string) string {
	if name == mockDefaultSceneName {
		return mockDefaultSceneID
	}
	if name == mockLegacySceneName {
		return mockLegacySceneID
	}
	return "hassan-scene-" + digest.Hash([]byte(name))[:16]
}

// HassanLibrary converts Hassan's read-only rule records into one Mock library.
// Records for the same method, host and path share a rule; their distinct
// responses become the rule's response list.
func (p *Protocol) HassanLibrary(ctx context.Context, records []json.RawMessage) (MockLibraryDocument, error) {
	builder := newMockLibraryBuilder()
	for _, raw := range records {
		var item struct {
			ID      json.RawMessage `json:"id"`
			Comment string          `json:"comment"`
			Status  *int            `json:"status"`
			Path    string          `json:"path"`
			Scene   string          `json:"scene"`
			Env     string          `json:"env"`
			Request struct {
				Host   string `json:"host"`
				Method string `json:"method"`
			} `json:"request"`
			Response *struct {
				Code   int64                      `json:"code"`
				Body   json.RawMessage            `json:"body"`
				Header map[string]json.RawMessage `json:"header"`
			} `json:"response"`
			Modify struct {
				Header map[string]*string `json:"header"`
			} `json:"modify"`
			SceneType int `json:"scene_type"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			builder.skip(mockRecordID(raw), "BILIBILI_HASSAN_RECORD_INVALID")
			continue
		}
		if item.Env != "" && !builder.seenEnvs[item.Env] {
			builder.seenEnvs[item.Env] = true
			builder.skip(item.Env, "Hassan 代理环境不是 Mock 响应，请在网络环境中配置")
		}
		name := item.Comment
		if name == "" {
			name = mockRecordID(raw)
		}
		if item.SceneType != 0 {
			builder.skip(name, "Hassan 请求头规则不能表示为 Mock 响应")
			continue
		}
		if strings.HasPrefix(item.Path, "reg:") {
			builder.skip(name, "Mock 规则不支持 Hassan 的 path 正则")
			continue
		}
		if strings.TrimSpace(item.Path) == "" || strings.TrimSpace(item.Request.Method) == "" {
			builder.skip(name, "Hassan 规则缺少 path 或 method")
			continue
		}
		enabled := item.Status != nil && *item.Status == 0
		hosts := []string{}
		seen := map[string]bool{}
		for _, host := range strings.Split(item.Request.Host, "|") {
			host = strings.TrimSpace(host)
			if host == "" || seen[strings.ToLower(host)] {
				continue
			}
			seen[strings.ToLower(host)] = true
			hosts = append(hosts, host)
		}
		if len(hosts) == 0 {
			builder.skip(name, "Hassan 规则缺少 host")
			continue
		}
		response, err := p.mockResponse(item.Response, item.Request.Method, item.Path)
		if err != nil {
			builder.skip(name, err.Error())
			continue
		}
		response.Name = name
		for _, host := range hosts {
			build := builder.rule(item.Request.Method, host, item.Path, mockRuleName(item.Path))
			if len(build.rule.Responses) >= 128 {
				builder.skip(name, "Mock 规则最多保存 128 份响应")
				continue
			}
			response.ResponseID = "hassan-response-" + digest.Hash([]byte(host + "\n" + item.Path + "\n" + name))[:16]
			responseID := builder.addResponse(build, response)
			key := strings.ToUpper(item.Request.Method) + "\n" + strings.ToLower(host) + "\n" + item.Path
			builder.choose(key, item.Scene, responseID, enabled)
		}
	}
	return builder.export(), nil
}

func (p *Protocol) mockResponse(response *struct {
	Code   int64                      `json:"code"`
	Body   json.RawMessage            `json:"body"`
	Header map[string]json.RawMessage `json:"header"`
}, method, route string) (contracts.MockResponse, error) {
	rule := contracts.NetworkRule{ID: "import", Host: "import.test", Path: route, Method: strings.ToUpper(method), Action: "mock", Status: http.StatusOK, Headers: map[string][]string{}}
	var body json.RawMessage
	if response != nil {
		if response.Code != 0 {
			rule.Status = response.Code
		}
		body = response.Body
		for name, rawValues := range response.Header {
			var text string
			var values []string
			if json.Unmarshal(rawValues, &text) == nil {
				values = []string{text}
			} else if json.Unmarshal(rawValues, &values) != nil {
				return contracts.MockResponse{}, errors.New("Hassan 响应头格式不支持")
			}
			rule.Headers[http.CanonicalHeaderKey(name)] = values
		}
	}
	var text string
	if json.Unmarshal(body, &text) == nil {
		body = []byte(text)
	}
	if err := p.importBody(&rule, body); err != nil {
		return contracts.MockResponse{}, err
	}
	if rule.Status < 200 || rule.Status > 599 {
		return contracts.MockResponse{}, errors.New("Hassan 响应状态码不在 Mock 支持范围")
	}
	mock := contracts.MockResponse{
		Kind:       "replace",
		ResponseID: "import",
		Status:     rule.Status,
		Headers:    rule.Headers,
	}
	switch {
	case rule.BodyBase64 != "":
		mock.Body, mock.BodyKind = rule.BodyBase64, "binaryBase64"
	case json.Valid([]byte(rule.Body)) && strings.HasPrefix(strings.TrimSpace(rule.Body), "{"):
		mock.Body, mock.BodyKind = rule.Body, "json"
	case json.Valid([]byte(rule.Body)) && strings.HasPrefix(strings.TrimSpace(rule.Body), "["):
		mock.Body, mock.BodyKind = rule.Body, "json"
	case utf8.ValidString(rule.Body):
		mock.Body, mock.BodyKind = rule.Body, "text"
	default:
		mock.Body, mock.BodyKind = base64.StdEncoding.EncodeToString([]byte(rule.Body)), "binaryBase64"
	}
	if rule.Grpc || len(rule.Trailers) != 0 {
		mock.Trailers = rule.Trailers
		mock.GrpcStatus = mockTrailerStatus(rule.Trailers)
	}
	return mock, nil
}

func mockTrailerStatus(trailers map[string][]string) int64 {
	for name, values := range trailers {
		if !strings.EqualFold(name, "grpc-status") || len(values) == 0 {
			continue
		}
		var status int64
		if parsed, err := strconv.ParseInt(values[0], 10, 64); err == nil && parsed >= 0 && parsed <= 16 {
			status = parsed
			return status
		}
	}
	return 0
}

// importBody keeps the existing Hassan/legacy body conversion, including
// framed gRPC responses; only the surrounding export format changed.
func (p *Protocol) importBody(rule *contracts.NetworkRule, body []byte) error {
	if !strings.HasPrefix(rule.Path, "/bilibili.") {
		rule.Body = string(body)
		return nil
	}
	if rule.Method != "" && rule.Method != "POST" || rule.Status != http.StatusOK {
		return errors.New("BILIBILI_GRPC_MOCK_REQUIRES_POST_200")
	}
	messageType, err := p.MethodMessage(rule.Path, "response")
	if err != nil {
		return err
	}
	encoded, err := p.Encode(messageType, body)
	if err != nil {
		return err
	}
	frame, err := netplane.EncodeGRPC([]netplane.GRPCMessage{{Body: encoded}}, "identity")
	if err != nil {
		return err
	}
	flag := false
	rule.Method, rule.Grpc, rule.GrpcTrailersOnly = "POST", true, &flag
	rule.BodyBase64 = base64.StdEncoding.EncodeToString(frame)
	rule.Headers["content-type"] = []string{"application/grpc"}
	rule.Trailers = map[string][]string{"grpc-status": {"0"}}
	return nil
}

// LegacyLibrary reads the product's historical <host>/<path> body layout.
// The source is opened as a confined root, never rewritten, linked or executed.
func (p *Protocol) LegacyLibrary(ctx context.Context, directory string) (MockLibraryDocument, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return MockLibraryDocument{}, err
	}
	defer root.Close()
	builder := newMockLibraryBuilder()
	builder.scenes[mockLegacySceneName] = true
	var total int64
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			return errors.New("BILIBILI_LEGACY_REGULAR_FILE_REQUIRED")
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("BILIBILI_LEGACY_REGULAR_FILE_REQUIRED")
		}
		total += info.Size()
		if total > remoteLimit {
			return errors.New("BILIBILI_LEGACY_IMPORT_TOO_LARGE")
		}
		host, route, found := strings.Cut(name, "/")
		if !found || !hostName(host) || route == "" {
			builder.skip(name, "旧目录需要 <host>/<path> 布局")
			return nil
		}
		file, err := root.Open(name)
		if err != nil {
			return err
		}
		body, readErr := io.ReadAll(io.LimitReader(file, remoteLimit+1))
		err = errors.Join(readErr, file.Close())
		if err != nil {
			return err
		}
		if len(body) > remoteLimit {
			return errors.New("BILIBILI_LEGACY_IMPORT_TOO_LARGE")
		}
		route = "/" + path.Clean(route)
		rule := contracts.NetworkRule{ID: "import", Host: host, Path: route, Method: http.MethodGet, Action: "mock", Status: http.StatusOK, Headers: map[string][]string{}}
		if bytes.HasPrefix(bytes.TrimSpace(body), []byte("{")) || bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
			rule.Headers["content-type"] = []string{"application/json"}
		}
		if err := p.importBody(&rule, body); err != nil {
			builder.skip(name, err.Error())
			return nil
		}
		if rule.Status < 200 || rule.Status > 599 {
			builder.skip(name, "响应状态码不在 Mock 支持范围")
			return nil
		}
		response := contracts.MockResponse{Kind: "replace", ResponseID: "legacy-response-" + digest.Hash([]byte(name))[:16], Name: path.Base(route), Status: rule.Status, Headers: rule.Headers}
		switch {
		case rule.BodyBase64 != "":
			response.Body, response.BodyKind = rule.BodyBase64, "binaryBase64"
		case json.Valid([]byte(rule.Body)):
			response.Body, response.BodyKind = rule.Body, "json"
		case utf8.ValidString(rule.Body):
			response.Body, response.BodyKind = rule.Body, "text"
		default:
			response.Body, response.BodyKind = base64.StdEncoding.EncodeToString([]byte(rule.Body)), "binaryBase64"
		}
		if rule.Grpc {
			response.Trailers = rule.Trailers
			response.GrpcStatus = mockTrailerStatus(rule.Trailers)
		}
		build := builder.rule(rule.Method, host, route, mockRuleName(route))
		responseID := builder.addResponse(build, response)
		builder.choose(strings.ToUpper(rule.Method)+"\n"+strings.ToLower(host)+"\n"+route, mockLegacySceneName, responseID, true)
		return nil
	})
	if err != nil {
		return MockLibraryDocument{}, err
	}
	return builder.export(), nil
}

func mockRecordID(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	value := strings.TrimSpace(string(raw))
	value = strings.Trim(value, `"`)
	if value == "" || value == "null" {
		return digest.Hash(raw)[:16]
	}
	return value
}

func mockRuleName(route string) string {
	name := strings.Trim(route, "/")
	name = strings.ReplaceAll(name, "/", "_")
	name = strings.ReplaceAll(name, "\\", "_")
	if name == "" {
		return "root"
	}
	if len(name) > 120 {
		return name[:100] + "_" + digest.Hash([]byte(route))[:8]
	}
	return name
}

func safeMockName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.ReplaceAll(name, "/", "_")
	name = strings.ReplaceAll(name, "\\", "_")
	if name == "" || name == "." || name == ".." {
		return "rule"
	}
	return name
}
