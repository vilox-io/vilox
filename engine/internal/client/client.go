package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

func DefaultRoot() string {
	home, e := os.UserHomeDir()
	if e != nil {
		return ""
	}
	return filepath.Join(home, "Library", "Application Support", "dev.vilox.studio")
}
func RootID(root string) string {
	root, _ = filepath.Abs(root)
	b := sha256.Sum256([]byte(root))
	return hex.EncodeToString(b[:8])
}
func ClientID(root, kind string) string { return kind + "@" + RootID(root) }
func Socket(root string) string {
	return filepath.Join("/tmp", "dev.vilox.studio-"+strconv.Itoa(os.Getuid()), RootID(root)+".sock")
}

type Client struct {
	Socket string
	Token  string
	HTTP   *http.Client
}

func New(socket, token string) *Client {
	return &Client{Socket: socket, Token: token, HTTP: &http.Client{Transport: &http.Transport{Proxy: nil, ResponseHeaderTimeout: 2 * time.Minute, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", socket)
	}}, Timeout: 2 * time.Minute}}
}
func Credentials(root, kind string, testMode bool) (string, error) {
	var k privacy.KeyStore = privacy.Keychain{}
	if testMode {
		keys, e := privacy.NewTestKeys(root)
		if e != nil {
			return "", e
		}
		k = keys
	}
	b, e := k.Get("client/" + ClientID(root, kind))
	return string(b), e
}
func RequestID() string {
	return strconv.FormatInt(time.Now().UnixMilli(), 10) + ":" + store.ID("request")
}
func (c *Client) Call(ctx context.Context, method, workspace string, params map[string]any) (json.RawMessage, error) {
	id := ""
	if info, ok := contracts.Methods[method]; ok && info.Mutates {
		id = RequestID()
	}
	req := contracts.APIRequest{Method: method, WorkspaceID: workspace, RequestID: id, Params: params}
	raw, e := json.Marshal(req)
	if e != nil {
		return nil, e
	}
	r, e := http.NewRequestWithContext(ctx, http.MethodPost, "http://vilox/rpc", bytes.NewReader(raw))
	if e != nil {
		return nil, e
	}
	r.Header.Set("Authorization", "Bearer "+c.Token)
	r.Header.Set("Content-Type", "application/json")
	resp, e := c.HTTP.Do(r)
	if e != nil {
		return nil, errors.New("STUDIO_UNREACHABLE")
	}
	defer resp.Body.Close()
	body, e := io.ReadAll(io.LimitReader(resp.Body, 32<<20+1))
	if e != nil || len(body) > 32<<20 {
		return nil, errors.New("STUDIO_RESPONSE_INVALID")
	}
	var result struct {
		Result json.RawMessage    `json:"result"`
		Error  contracts.APIError `json:"error"`
	}
	if e = json.Unmarshal(body, &result); e != nil {
		return nil, e
	}
	if result.Error.Code != "" {
		return nil, fmt.Errorf("%s: %s", result.Error.Code, result.Error.Message)
	}
	return result.Result, nil
}

// OpenEvents owns an open stream until its caller closes the body or cancels ctx.
// RPC's total request budget must never become the lifetime of an event channel.
func (c *Client) OpenEvents(ctx context.Context, query, lastID string) (*http.Response, error) {
	values, err := url.ParseQuery(query)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://vilox/events?"+values.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	stream := &http.Client{Transport: c.HTTP.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := stream.Do(req)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("EVENT_CHANNEL_REJECTED: %d", response.StatusCode)
	}
	return response, nil
}
