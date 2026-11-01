package bilibili

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/netplane"
)

type ImportedScene struct {
	ID                     string                  `json:"id"`
	Title                  string                  `json:"title"`
	Enabled                bool                    `json:"enabled"`
	Source                 string                  `json:"source"`
	SHA256                 string                  `json:"sha256"`
	Rules                  []contracts.NetworkRule `json:"rules"`
	RequestHeaderOverrides map[string]string       `json:"requestHeaderOverrides,omitempty"`
	SourceRecord           json.RawMessage         `json:"sourceRecord,omitempty"`
	Error                  *DetailError            `json:"error,omitempty"`
}
type SceneImport struct {
	Status string          `json:"status"`
	Scenes []ImportedScene `json:"scenes"`
}

// HassanScenes converts each remote record independently. It never deletes,
// installs or activates a local scene, and keeps failures beside their source.
func (p *Protocol) HassanScenes(ctx context.Context, records []json.RawMessage) (SceneImport, error) {
	result := SceneImport{Status: "decoded", Scenes: []ImportedScene{}}
	for _, raw := range records {
		var item struct {
			ID      json.RawMessage `json:"id"`
			Comment string          `json:"comment"`
			Status  *int            `json:"status"`
			Path    string          `json:"path"`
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
		scene := ImportedScene{ID: "hassan-" + digest.Hash(raw)[:16], Source: "hassan", SHA256: digest.Hash(raw), Rules: []contracts.NetworkRule{}}
		err := json.Unmarshal(raw, &item)
		scene.Title = item.Comment
		if len(item.Modify.Header) > 0 {
			scene.RequestHeaderOverrides = map[string]string{}
			for name, value := range item.Modify.Header {
				if value == nil {
					err = errors.New("BILIBILI_HASSAN_HEADER_VALUE_INVALID")
					break
				}
				scene.RequestHeaderOverrides[name] = *value
			}
		}
		scene.SourceRecord = raw
		scene.Enabled = item.Status != nil && *item.Status == 0
		if err == nil && (item.Status == nil || item.Path == "" || item.SceneType != 0 && item.SceneType != 2 || item.SceneType == 0 && len(item.Modify.Header) > 0) {
			err = errors.New("BILIBILI_HASSAN_RULE_FIELDS_UNREPRESENTABLE")
		}
		if err == nil {
			rule := contracts.NetworkRule{ID: scene.ID, Host: item.Request.Host, Path: item.Path, Method: item.Request.Method}
			if item.SceneType == 2 {
				if item.Response != nil && (item.Response.Code != 0 || len(item.Response.Body) != 0 || len(item.Response.Header) != 0) {
					err = errors.New("BILIBILI_HASSAN_FILTER_RESPONSE_CONFLICT")
				} else {
					rule.Action = "requestHeaders"
					rule.RequestHeaderOverrides = map[string][]string{}
					for name, value := range item.Modify.Header {
						rule.RequestHeaderOverrides[name] = []string{*value}
					}
				}
			} else {
				rule.Action, rule.Status, rule.Headers = "mock", 200, map[string][]string{}
				var body json.RawMessage
				if item.Response != nil {
					body = item.Response.Body
					if item.Response.Code != 0 {
						rule.Status = item.Response.Code
					}
					for name, rawValues := range item.Response.Header {
						var text string
						var values []string
						if json.Unmarshal(rawValues, &text) == nil {
							values = []string{text}
						} else if json.Unmarshal(rawValues, &values) != nil {
							err = errors.New("BILIBILI_HASSAN_HEADER_INVALID")
							break
						}
						canonical := strings.ToLower(name)
						if _, exists := rule.Headers[canonical]; exists {
							err = errors.New("BILIBILI_HASSAN_HEADER_DUPLICATE")
							break
						}
						rule.Headers[canonical] = values
					}
				}
				var text string
				if json.Unmarshal(body, &text) == nil {
					body = []byte(text)
				}
				if err == nil {
					err = p.importBody(&rule, body)
				}
			}
			if strings.HasPrefix(rule.Path, "reg:") {
				rule.PathRegex = "^(?:" + strings.TrimPrefix(rule.Path, "reg:") + ")"
				rule.Path = ""
			}
			candidates := []contracts.NetworkRule{}
			hostsSeen := map[string]bool{}
			for index, host := range strings.Split(rule.Host, "|") {
				if host == "" && strings.Contains(rule.Host, "|") || hostsSeen[strings.ToLower(host)] {
					continue
				}
				hostsSeen[strings.ToLower(host)] = true
				candidate := rule
				candidate.Host = host
				if strings.Contains(rule.Host, "|") {
					candidate.ID = fmt.Sprintf("%s-%d", scene.ID, index)
				}
				candidates = append(candidates, candidate)
			}
			if err == nil && len(candidates) == 0 {
				err = errors.New("BILIBILI_HASSAN_HOSTS_EMPTY")
			}
			if err == nil {
				err = netplane.ValidateRules(ctx, candidates)
			}
			if err == nil {
				scene.Rules = candidates
			}

		}
		if err != nil {
			scene.Error = &DetailError{Code: "IMPORT_REVIEW_REQUIRED", Message: err.Error()}
			result.Status = "partial"
		}
		result.Scenes = append(result.Scenes, scene)
	}
	return result, nil
}
func (p *Protocol) importBody(rule *contracts.NetworkRule, body []byte) error {
	if !strings.HasPrefix(rule.Path, "/bilibili.") {
		rule.Body = string(body)
		return nil
	}
	if rule.Method != "" && rule.Method != "POST" || rule.Status != 200 {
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

// LegacyDirectory reads the product's historical <host>/<path> body layout.
// The source is opened as a confined root, never rewritten, linked or executed.
func (p *Protocol) LegacyDirectory(ctx context.Context, directory string) (SceneImport, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return SceneImport{}, err
	}
	defer root.Close()
	result := SceneImport{Status: "decoded", Scenes: []ImportedScene{}}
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
			return errors.New("BILIBILI_LEGACY_HOST_PATH_REQUIRED")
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
		scene := ImportedScene{ID: "legacy-" + digest.Hash([]byte(name))[:16], Title: name, Enabled: true, Source: name, SHA256: digest.Hash(body), Rules: []contracts.NetworkRule{}}
		rule := contracts.NetworkRule{ID: scene.ID, Host: host, Path: "/" + path.Clean(route), Action: "mock", Status: 200, Headers: map[string][]string{}}
		if bytes.HasPrefix(bytes.TrimSpace(body), []byte("{")) || bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
			rule.Headers["content-type"] = []string{"application/json"}
		}
		err = p.importBody(&rule, body)
		if err == nil {
			err = netplane.ValidateRules(ctx, []netplane.Rule{rule})
		}
		if err != nil {
			scene.Error = &DetailError{Code: "IMPORT_REVIEW_REQUIRED", Message: err.Error()}
			result.Status = "partial"
		} else {
			scene.Rules = append(scene.Rules, rule)
		}
		result.Scenes = append(result.Scenes, scene)
		return nil
	})
	return result, err
}
