package netplane

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// MockLibraryFromRecording converts one replay archive into the same rule and
// scene shape used by the Mock file library. Repeated method/host/path
// observations share one rule; their first complete replay response wins.
func MockLibraryFromRecording(archive contracts.NetworkReplayArchive, sceneName string) (contracts.MockLibrary, error) {
	if sceneName == "" {
		return contracts.MockLibrary{}, errors.New("MOCK_SCENE_NAME_REQUIRED")
	}
	if err := contracts.Validate("NetworkReplayArchive", archive); err != nil {
		return contracts.MockLibrary{}, err
	}
	scene := contracts.MockScene{SceneID: store.ID("mock_scene"), Name: sceneName, Selections: map[string]any{}}
	library := contracts.MockLibrary{Rules: []contracts.MockRule{}, Scenes: []contracts.MockScene{scene}, ActiveSceneID: scene.SceneID}
	seen := map[string]bool{}
	usedNames := map[string]bool{}
	for _, entry := range archive.Entries {
		parsed, err := url.Parse(entry.URL)
		if err != nil || parsed.Hostname() == "" || parsed.Path == "" || entry.Method == "" {
			return contracts.MockLibrary{}, errors.New("MOCK_RECORDING_URL_INVALID")
		}
		key := strings.ToUpper(entry.Method) + "\n" + strings.ToLower(parsed.Hostname()) + "\n" + parsed.Path
		if seen[key] {
			continue
		}
		seen[key] = true
		response, err := mockResponseFromReplay(entry.Response, sceneName)
		if err != nil {
			return contracts.MockLibrary{}, err
		}
		match := contracts.MockMatch{Method: strings.ToUpper(entry.Method), Host: parsed.Hostname(), Path: parsed.Path}
		rule := contracts.MockRule{
			RuleID:    store.ID("mock_rule"),
			Name:      uniqueMockRuleName(mockFlowName(entry.URL), match.Host, usedNames),
			Match:     match,
			Responses: []contracts.MockResponse{response},
		}
		library.Rules = append(library.Rules, rule)
		scene.Selections[rule.RuleID] = response.ResponseID
	}
	library.Scenes[0] = scene
	return library, nil
}

func mockResponseFromReplay(response contracts.NetworkMockResponse, name string) (contracts.MockResponse, error) {
	body, err := base64.StdEncoding.Strict().DecodeString(response.BodyBase64)
	if err != nil {
		return contracts.MockResponse{}, errors.New("MOCK_RECORDING_RESPONSE_BODY_INVALID")
	}
	headers := mockResponseHeaders(response.Headers)
	trailers := mockResponseTrailers(response.Trailers)
	result := contracts.MockResponse{
		Kind:       "replace",
		ResponseID: store.ID("mock_response"),
		Name:       name,
		Status:     response.Status,
		Headers:    headers,
	}
	contentType := firstHeaderValue(headers, "Content-Type")
	if response.Grpc || grpcMediaType(contentType) {
		result.Body = response.BodyBase64
		result.BodyKind = "binaryBase64"
		result.Trailers = trailers
		result.GrpcStatus = mockGRPCStatus(firstHeaderValue(trailers, "grpc-status"))
		result.Trailers["grpc-status"] = []string{strconv.FormatInt(result.GrpcStatus, 10)}
		for _, name := range []string{"grpc-status", "grpc-message", "grpc-status-details-bin"} {
			for key, values := range result.Headers {
				if strings.EqualFold(key, name) {
					result.Trailers[strings.ToLower(name)] = append([]string{}, values...)
					delete(result.Headers, key)
				}
			}
		}
		return result, nil
	}
	switch {
	case jsonMediaType(contentType) && (len(body) == 0 || json.Valid(body)):
		result.Body, result.BodyKind = string(body), "json"
	case strings.HasPrefix(strings.ToLower(contentType), "text/") && utf8.Valid(body):
		result.Body, result.BodyKind = string(body), "text"
	default:
		result.Body, result.BodyKind = base64.StdEncoding.EncodeToString(body), "binaryBase64"
	}
	return result, nil
}

func uniqueMockRuleName(name, host string, used map[string]bool) string {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		name = "recording"
	}
	base := name
	for index := 2; used[strings.ToLower(host)+"\x00"+name]; index++ {
		name = base + "-" + strconv.Itoa(index)
	}
	used[strings.ToLower(host)+"\x00"+name] = true
	return name
}
