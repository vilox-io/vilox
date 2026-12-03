package bilibili

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const fawkesMCP = "https://mcp.bilibili.co/fawkes-mcp/mcp"

type fawkesClient struct {
	url      string
	headers  map[string]string
	session  string
	protocol string
	sequence int
}

func newFawkesClient(ctx context.Context) (*fawkesClient, error) {
	config, err := loadConfig()
	if err != nil {
		return nil, err
	}
	connection := connection(config, "fawkes", fawkesMCP)
	client := &fawkesClient{
		url:     connection.URL,
		headers: map[string]string{"fawkes-mcp-token": os.Getenv("FAWKES_MCP_TOKEN"), "fawkes-mcp-user": os.Getenv("FAWKES_MCP_USER")},
	}
	for name, value := range connection.Headers {
		if resolved := headerValue(value); resolved != "" {
			client.headers[name] = resolved
		}
	}
	if client.headers["fawkes-mcp-token"] == "" || client.headers["fawkes-mcp-user"] == "" {
		return nil, errors.New("FAWKES_MCP_CREDENTIALS_REQUIRED")
	}
	if err := client.initialize(ctx); err != nil {
		return nil, err
	}
	return client, nil
}

func (c *fawkesClient) initialize(ctx context.Context) error {
	result, header, err := c.request(ctx, "initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "vilox-bilibili", "version": "1.2.0"},
	})
	if err != nil {
		return err
	}
	c.protocol, _ = result["protocolVersion"].(string)
	if c.protocol != "2025-06-18" {
		return errors.New("FAWKES_MCP_VERSION_UNSUPPORTED")
	}
	if value := header.Get("Mcp-Session-Id"); value != "" {
		c.session = value
	}
	_, _, err = c.request(ctx, "notifications/initialized", nil)
	return err
}

func (c *fawkesClient) request(ctx context.Context, method string, params any) (map[string]any, http.Header, error) {
	c.sequence++
	payload := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		payload["params"] = params
	}
	if !strings.HasPrefix(method, "notifications/") {
		payload["id"] = c.sequence
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(raw))
	if err != nil {
		return nil, nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	if c.protocol != "" {
		request.Header.Set("MCP-Protocol-Version", c.protocol)
	}
	if c.session != "" {
		request.Header.Set("Mcp-Session-Id", c.session)
	}
	for name, value := range c.headers {
		if value != "" {
			request.Header.Set(name, value)
		}
	}
	response, err := httpClient.Do(request)
	if err != nil {
		return nil, nil, err
	}
	defer response.Body.Close()
	if strings.HasPrefix(method, "notifications/") {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
		if response.StatusCode >= 300 {
			return nil, nil, fmt.Errorf("FAWKES_MCP_STATUS_%d", response.StatusCode)
		}
		return nil, response.Header, nil
	}
	reader := bufio.NewReader(io.LimitReader(response.Body, 8<<20+1))
	contentType := response.Header.Get("Content-Type")
	var message map[string]any
	if strings.Contains(contentType, "text/event-stream") {
		message, err = readEvent(reader, c.sequence)
	} else {
		var value map[string]any
		if err = json.NewDecoder(reader).Decode(&value); err == nil {
			message = value
		}
	}
	if err != nil {
		return nil, nil, err
	}
	if message == nil {
		return nil, nil, errors.New("FAWKES_MCP_RESPONSE_MISSING")
	}
	if value, ok := message["error"].(map[string]any); ok {
		return nil, nil, fmt.Errorf("FAWKES_MCP_ERROR: %v", value["message"])
	}
	result, _ := message["result"].(map[string]any)
	if result == nil {
		return nil, nil, errors.New("FAWKES_MCP_RESPONSE_INVALID")
	}
	if isError, _ := result["isError"].(bool); isError {
		return nil, nil, errors.New("FAWKES_MCP_TOOL_ERROR")
	}
	return result, response.Header, nil
}

func readEvent(reader *bufio.Reader, id int) (map[string]any, error) {
	data := []string{}
	for {
		line, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		} else if line == "" && len(data) != 0 {
			var message map[string]any
			if err := json.Unmarshal([]byte(strings.Join(data, "\n")), &message); err != nil {
				return nil, err
			}
			if value, ok := message["id"].(float64); ok && int(value) == id {
				return message, nil
			}
			data = nil
		}
		if err == io.EOF {
			return nil, nil
		}
	}
}

func fawkesToolResult(result map[string]any) (map[string]any, error) {
	if structured, ok := result["structuredContent"].(map[string]any); ok {
		return structured, nil
	}
	content, _ := result["content"].([]any)
	if len(content) != 1 {
		return nil, errors.New("FAWKES_TOOL_RESPONSE_INVALID")
	}
	item, _ := content[0].(map[string]any)
	text, _ := item["text"].(string)
	var value map[string]any
	if text == "" || json.Unmarshal([]byte(text), &value) != nil {
		return nil, errors.New("FAWKES_TOOL_RESPONSE_INVALID")
	}
	return value, nil
}

func fawkesApp(platform string) (string, error) {
	if value := os.Getenv("VILOX_FAWKES_APP"); value != "" {
		return value, nil
	}
	config, err := loadConfig()
	if err != nil {
		return "", err
	}
	if config.FawkesApp != "" {
		return config.FawkesApp, nil
	}
	if platform == "android" {
		return "android64", nil
	}
	return "", errors.New("FAWKES_APP_REQUIRED")
}

func fawkesBuild(ctx context.Context, platform, app, build string) (map[string]any, error) {
	id, err := strconv.ParseUint(build, 10, 64)
	if err != nil || id == 0 {
		return nil, errors.New("FAWKES_BUILD_INVALID")
	}
	if app == "" {
		app, err = fawkesApp(platform)
		if err != nil {
			return nil, err
		}
	}
	client, err := newFawkesClient(ctx)
	if err != nil {
		return nil, err
	}
	result, _, err := client.request(ctx, "tools/call", map[string]any{"name": "ci_get", "arguments": map[string]any{"app_key": app, "build_id": id}})
	if err != nil {
		return nil, err
	}
	return fawkesToolResult(result)
}

func fawkesBuildCommit(ctx context.Context, platform, build string) (string, error) {
	value, err := fawkesBuild(ctx, platform, "", build)
	if err != nil {
		return "", err
	}
	commit, _ := value["commit"].(string)
	if commit == "" {
		return "", nil
	}
	if !commitPattern.MatchString(commit) {
		return "", errors.New("FAWKES_COMMIT_INVALID")
	}
	return commit, nil
}

type FawkesDownloadInput struct {
	App      string `json:"app,omitempty"`
	Build    string `json:"build"`
	Out      string `json:"out"`
	Platform string `json:"platform,omitempty"`
}

func FawkesDownload(ctx context.Context, input FawkesDownloadInput) (map[string]any, error) {
	if input.Out == "" {
		return nil, errors.New("FAWKES_DOWNLOAD_OUT_REQUIRED")
	}
	value, err := fawkesBuild(ctx, input.Platform, input.App, input.Build)
	if err != nil {
		return nil, err
	}
	candidates := fawkesArtifacts(value)
	if len(candidates) != 1 {
		return nil, fmt.Errorf("FAWKES_ARTIFACT_COUNT_%d", len(candidates))
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, candidates[0], nil)
	if err != nil {
		return nil, err
	}
	response, err := (&http.Client{Timeout: 30 * time.Minute}).Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("FAWKES_DOWNLOAD_STATUS_%d", response.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(input.Out), 0o700); err != nil {
		return nil, err
	}
	file, err := os.Create(input.Out)
	if err != nil {
		return nil, err
	}
	written, writeErr := io.Copy(file, response.Body)
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return nil, err
	}
	return map[string]any{"file": input.Out, "size": written, "url": candidates[0]}, nil
}

func fawkesArtifacts(value map[string]any) []string {
	urls := map[string]bool{}
	var walk func(map[string]any)
	walk = func(record map[string]any) {
		for name, item := range record {
			switch child := item.(type) {
			case string:
				lower := strings.ToLower(name)
				if strings.HasPrefix(child, "http://") || strings.HasPrefix(child, "https://") {
					parsed, _ := url.Parse(child)
					extension := strings.ToLower(filepath.Ext(parsed.Path))
					artifactKey := strings.Contains(lower, "apk") || strings.Contains(lower, "ipa") || strings.Contains(lower, "package") || strings.Contains(lower, "artifact") || strings.Contains(lower, "download")
					if extension == ".apk" || extension == ".ipa" || artifactKey {
						urls[child] = true
					}
				}
			case map[string]any:
				walk(child)
			case []any:
				for _, entry := range child {
					if object, ok := entry.(map[string]any); ok {
						walk(object)
					}
				}
			}
		}
	}
	walk(value)
	result := make([]string, 0, len(urls))
	for address := range urls {
		result = append(result, address)
	}
	sort.Strings(result)
	return result
}
