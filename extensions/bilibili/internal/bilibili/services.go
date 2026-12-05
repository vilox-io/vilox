package bilibili

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type pluginConfig struct {
	Connections   map[string]pluginConnection `json:"connections"`
	ZhiliaoSpace  string                      `json:"zhiliaoSpace,omitempty"`
	ZhiliaoFolder string                      `json:"zhiliaoFolder,omitempty"`
	FawkesApp     string                      `json:"fawkesApp,omitempty"`
	FawkesToken   string                      `json:"fawkesToken,omitempty"`
	FawkesUser    string                      `json:"fawkesUser,omitempty"`
	ZhiliaoKey    string                      `json:"zhiliaoKey,omitempty"`
}

type pluginConnection struct {
	URL     string         `json:"url"`
	Headers map[string]any `json:"headers"`
}

func loadConfig() (pluginConfig, error) {
	name, err := configPath()
	if err != nil {
		return pluginConfig{}, err
	}
	raw, err := os.ReadFile(name)
	if errors.Is(err, os.ErrNotExist) {
		return pluginConfig{Connections: map[string]pluginConnection{}}, nil
	}
	if err != nil {
		return pluginConfig{}, err
	}
	var config pluginConfig
	if err := json.Unmarshal(raw, &config); err != nil {
		return pluginConfig{}, errors.New("BILIBILI_CONFIG_INVALID")
	}
	if config.Connections == nil {
		config.Connections = map[string]pluginConnection{}
	}
	return config, nil
}

func connection(config pluginConfig, name, fallbackURL string) pluginConnection {
	value := config.Connections[name]
	if value.URL == "" {
		value.URL = fallbackURL
	}
	return value
}

func headerValue(value any) string {
	switch item := value.(type) {
	case string:
		return item
	case map[string]any:
		if name, ok := item["env"].(string); ok {
			return os.Getenv(name)
		}
		if name, ok := item["value"].(string); ok {
			return name
		}
	}
	return ""
}

var httpClient = &http.Client{Timeout: 60 * time.Second}

func httpJSON(ctx context.Context, method, address string, headers map[string]string, body any) (map[string]any, error) {
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		payload = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, address, payload)
	if err != nil {
		return nil, err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	for name, value := range headers {
		if value != "" {
			request.Header.Set(name, value)
		}
	}
	response, err := httpClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 8<<20+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > 8<<20 {
		return nil, errors.New("BILIBILI_RESPONSE_TOO_LARGE")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("BILIBILI_HTTP_STATUS_%d", response.StatusCode)
	}
	var value map[string]any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, errors.New("BILIBILI_RESPONSE_INVALID")
	}
	return value, nil
}

func zhiliaoConnection() (pluginConfig, pluginConnection, error) {
	config, err := loadConfig()
	if err != nil {
		return config, pluginConnection{}, err
	}
	connection := connection(config, "zhiliao", "https://aistudio.bilibili.co/api/v1/openapi")
	if connection.Headers == nil {
		connection.Headers = map[string]any{}
	}
	if _, ok := connection.Headers["Authorization"]; !ok && config.ZhiliaoKey != "" {
		connection.Headers["Authorization"] = config.ZhiliaoKey
	}
	return config, connection, nil
}

func zhiliaoHeaders(connection pluginConnection) map[string]string {
	headers := map[string]string{}
	for name, value := range connection.Headers {
		resolved := headerValue(value)
		if name == "Authorization" && resolved != "" && !strings.Contains(resolved, " ") {
			resolved = "Bearer " + resolved
		}
		headers[name] = resolved
	}
	return headers
}

func zhiliaoData(value map[string]any) (any, error) {
	if code, ok := value["code"]; ok {
		if number, ok := code.(float64); !ok || number != 0 {
			return nil, fmt.Errorf("BILIBILI_ZHILIAO_CODE_%v", code)
		}
	}
	return value["data"], nil
}

func zhiliaoSearch(ctx context.Context, query string, limit int) ([]SearchResult, error) {
	_, connection, err := zhiliaoConnection()
	if err != nil {
		return nil, err
	}
	if headerValue(connection.Headers["Authorization"]) == "" {
		return []SearchResult{}, nil
	}
	value, err := httpJSON(ctx, http.MethodPost, strings.TrimSuffix(connection.URL, "/")+"/knowledge/search", zhiliaoHeaders(connection), map[string]any{"query": query, "limit": limit})
	if err != nil {
		return nil, err
	}
	data, err := zhiliaoData(value)
	if err != nil {
		return nil, err
	}
	return zhiliaoResults(data), nil
}

func zhiliaoResults(data any) []SearchResult {
	results := []SearchResult{}
	items := []any{}
	switch value := data.(type) {
	case []any:
		items = value
	case map[string]any:
		for _, key := range []string{"documents", "items", "results"} {
			if values, ok := value[key].([]any); ok {
				items = values
				break
			}
		}
	}
	for _, item := range items {
		record, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id, _ := record["sourceId"].(string)
		if id == "" {
			id, _ = record["documentId"].(string)
		}
		if id == "" {
			id, _ = record["id"].(string)
		}
		if id == "" {
			continue
		}
		title, _ := record["title"].(string)
		snippet, _ := record["chunk"].(string)
		if snippet == "" {
			snippet, _ = record["summary"].(string)
			if snippet == "" {
				snippet, _ = record["content"].(string)
			}
		}
		if len(snippet) > 1200 {
			snippet = snippet[:1200]
		}
		source, _ := record["source"].(string)
		ref := "zhiliao:" + id
		if source != "" {
			ref = "zhiliao:" + source + ":" + id
		}
		results = append(results, SearchResult{Source: "zhiliao", Ref: ref, Title: title, Snippet: snippet})
	}
	return results
}

func zhiliaoRead(ctx context.Context, id string) (ReadOutput, error) {
	if id == "" {
		return ReadOutput{}, errors.New("BILIBILI_REF_INVALID")
	}
	source, sourceId := id, ""
	if index := strings.Index(id, ":"); index > 0 {
		source, sourceId = id[:index], id[index+1:]
	} else if strings.HasPrefix(id, "doc_") {
		source, sourceId = "doc", id
	} else {
		return ReadOutput{}, errors.New("BILIBILI_ZHILIAO_SOURCE_REQUIRED: ref carries no source type; use a fresh zhiliao:<source>:<id> ref from context.search")
	}
	if sourceId == "" {
		return ReadOutput{}, errors.New("BILIBILI_REF_INVALID")
	}
	_, connection, err := zhiliaoConnection()
	if err != nil {
		return ReadOutput{}, err
	}
	value, err := httpJSON(ctx, http.MethodPost, strings.TrimSuffix(connection.URL, "/")+"/knowledge/source", zhiliaoHeaders(connection), map[string]any{"source": source, "sourceId": sourceId})
	if err != nil {
		return ReadOutput{}, err
	}
	data, err := zhiliaoData(value)
	if err != nil {
		return ReadOutput{}, err
	}
	record, _ := data.(map[string]any)
	body, _ := record["content"].(string)
	if body == "" {
		body, _ = record["markdown"].(string)
	}
	return ReadOutput{Ref: "zhiliao:" + id, Body: body}, nil
}

type PublishInput struct {
	Title  string   `json:"title"`
	Body   string   `json:"body"`
	Source string   `json:"source"`
	Ref    string   `json:"ref"`
	Tags   []string `json:"tags"`
}

func PublishKnowledge(ctx context.Context, input PublishInput) (map[string]any, error) {
	if strings.TrimSpace(input.Title) == "" || strings.TrimSpace(input.Body) == "" {
		return nil, errors.New("BILIBILI_PUBLISH_CONTENT_REQUIRED")
	}
	if input.Source != "requirement" && input.Source != "test" && input.Source != "code" {
		return nil, errors.New("BILIBILI_PUBLISH_SOURCE_INVALID")
	}
	config, connection, err := zhiliaoConnection()
	if err != nil {
		return nil, err
	}
	space := config.ZhiliaoSpace
	if space == "" {
		space = os.Getenv("VILOX_ZHILIAO_SPACE")
	}
	if space == "" {
		return nil, errors.New("BILIBILI_ZHILIAO_SPACE_REQUIRED")
	}
	content := input.Body + "\n\n---\n\n" +
		"- source: " + input.Source + "\n" +
		"- ref: " + input.Ref + "\n" +
		"- tags: " + strings.Join(input.Tags, ", ") + "\n"
	request := map[string]any{"title": input.Title, "content": content, "type": "markdown", "spaceId": space}
	if config.ZhiliaoFolder != "" {
		request["folderId"] = config.ZhiliaoFolder
	}
	value, err := httpJSON(ctx, http.MethodPost, strings.TrimSuffix(connection.URL, "/")+"/document/create", zhiliaoHeaders(connection), request)
	if err != nil {
		return nil, err
	}
	data, err := zhiliaoData(value)
	if err != nil {
		return nil, err
	}
	record, _ := data.(map[string]any)
	id, _ := record["id"].(string)
	if id == "" {
		return nil, errors.New("BILIBILI_ZHILIAO_DOCUMENT_ID_REQUIRED")
	}
	address, _ := record["url"].(string)
	if address == "" {
		address = strings.TrimSuffix(connection.URL, "/") + "/document/" + id
	}
	return map[string]any{"url": address, "id": id}, nil
}

type TapdInput struct {
	Type    string `json:"type"`
	Project string `json:"project"`
	ID      string `json:"id"`
}

func TapdRead(ctx context.Context, input TapdInput) (map[string]any, error) {
	endpoints := map[string]string{"bug": "bugs", "story": "stories", "tcase": "tcases"}
	entities := map[string]string{"bug": "Bug", "story": "Story", "tcase": "Tcase"}
	endpoint, ok := endpoints[input.Type]
	if !ok || input.Project == "" || input.ID == "" {
		return nil, errors.New("BILIBILI_TAPD_TARGET_INVALID")
	}
	config, err := loadConfig()
	if err != nil {
		return nil, err
	}
	connection := connection(config, "tapd", "https://api.tapd.cn")
	if connection.Headers == nil {
		connection.Headers = map[string]any{}
	}
	if _, ok := connection.Headers["Authorization"]; !ok {
		connection.Headers["Authorization"] = map[string]any{"env": "TAPD_ACCESS_TOKEN"}
	}
	headers := map[string]string{}
	for name, value := range connection.Headers {
		resolved := headerValue(value)
		if name == "Authorization" && resolved != "" && !strings.Contains(resolved, " ") {
			resolved = "Bearer " + resolved
		}
		headers[name] = resolved
	}
	query := url.Values{"workspace_id": {input.Project}, "id": {input.ID}, "limit": {"1"}}
	value, err := httpJSON(ctx, http.MethodGet, strings.TrimSuffix(connection.URL, "/")+"/"+endpoint+"?"+query.Encode(), headers, nil)
	if err != nil {
		return nil, err
	}
	if status, ok := value["status"].(float64); !ok || status != 1 {
		return nil, errors.New("BILIBILI_TAPD_RESPONSE_INVALID")
	}
	items, _ := value["data"].([]any)
	for _, item := range items {
		record, ok := item.(map[string]any)
		if !ok {
			continue
		}
		result, ok := record[entities[input.Type]].(map[string]any)
		if ok {
			return result, nil
		}
	}
	return nil, errors.New("BILIBILI_TAPD_TARGET_NOT_FOUND")
}
