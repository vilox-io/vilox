package harmonysign

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// TokenExpiredError marks the server-side refusal of a cached access token,
// either as HTTP 401 or as a business code 4000 inside a 200 response. It is
// the single signal that drives the refresh-or-relogin decision upstream.
type TokenExpiredError struct{ Detail string }

func (e *TokenExpiredError) Error() string {
	return "HARMONY_AUTOSIGN_TOKEN_EXPIRED: " + e.Detail
}

func isTokenExpired(err error) bool {
	var expired *TokenExpiredError
	return errors.As(err, &expired)
}

// agcClient is the authenticated HTTPS client for the signing APIs. It carries
// exactly the headers DevEco presents: oauth2Token + uid (+ teamId).
type agcClient struct {
	accessToken string
	uid         string
	http        *http.Client
}

func newAGCClient(accessToken, uid string) *agcClient {
	return &agcClient{
		accessToken: accessToken,
		uid:         uid,
		http:        &http.Client{Timeout: 30 * time.Second},
	}
}

func (c *agcClient) headers(teamID string) map[string]string {
	headers := map[string]string{
		"oauth2Token":     c.accessToken,
		"uid":             c.uid,
		"User-Agent":      userAgent,
		"Accept-Language": acceptLanguage,
	}
	if teamID != "" {
		headers["teamId"] = teamID
	}
	return headers
}

// wireURL routes a path to its owning host: /authrouter/ paths belong to the
// authentication domain, everything else to the signing cloud.
func wireURL(path string) (string, error) {
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return "", errors.New("HARMONY_AUTOSIGN_URL_ABSOLUTE_REJECTED")
	}
	if strings.HasPrefix(path, "/authrouter/") {
		return authBaseURL + path, nil
	}
	return cloudBaseURL + path, nil
}

func checkTokenRefusal(status int, reason string, body []byte) error {
	if status == http.StatusUnauthorized {
		return &TokenExpiredError{Detail: fmt.Sprintf("http 401 %s", reason)}
	}
	var decoded struct {
		Code int `json:"code"`
		Ret  struct {
			Code int `json:"code"`
		} `json:"ret"`
	}
	if json.Unmarshal(body, &decoded) == nil {
		if decoded.Code == errTokenInvalidCode || decoded.Ret.Code == errTokenInvalidCode {
			return &TokenExpiredError{Detail: "business code 4000"}
		}
	}
	return nil
}

func (c *agcClient) do(ctx context.Context, method, path string, teamID string, body io.Reader, contentType string, query url.Values) ([]byte, error) {
	full, err := wireURL(path)
	if err != nil {
		return nil, err
	}
	if len(query) > 0 {
		full += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, full, body)
	if err != nil {
		return nil, err
	}
	for key, value := range c.headers(teamID) {
		req.Header.Set(key, value)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if refusal := checkTokenRefusal(resp.StatusCode, resp.Status, raw); refusal != nil {
		return nil, refusal
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HARMONY_AUTOSIGN_HTTP_%d", resp.StatusCode)
	}
	return raw, nil
}

func (c *agcClient) get(ctx context.Context, path, teamID string, query url.Values) (json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodGet, path, teamID, nil, "", query)
	return json.RawMessage(raw), err
}

func (c *agcClient) postForm(ctx context.Context, path, teamID string, form url.Values) ([]byte, error) {
	return c.do(ctx, http.MethodPost, path, teamID, strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", nil)
}

func (c *agcClient) postJSON(ctx context.Context, path, teamID string, payload any) ([]byte, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return c.do(ctx, http.MethodPost, path, teamID, bytes.NewReader(encoded), "application/json", nil)
}

func (c *agcClient) deleteJSON(ctx context.Context, path, teamID string, payload any) ([]byte, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return c.do(ctx, http.MethodDelete, path, teamID, bytes.NewReader(encoded), "application/json", nil)
}

// responseOK mirrors DevEco's success check for certificate and profile write
// operations: the business code lives nested under ret, and the Java client
// literally substring-matches `"code":0` in the raw response text.
func responseOK(raw []byte) bool {
	return bytes.Contains(raw, []byte(`"code":0`))
}
