package harmonysign

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// TokenInfo is the authenticated session material. The jwtToken is retained
// because refreshing an access token requires it; it never leaves the
// operator's machine.
type TokenInfo struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	UserID       string `json:"userId"`
	UserName     string `json:"userName"`
	NationalCode string `json:"nationalCode"`
	RealName     bool   `json:"realName"`
	JWTToken     string `json:"jwtToken"`
}

// exchangeTempToken trades the browser-callback tempToken for the jwtToken.
// The response body is the token string itself, not JSON.
func exchangeTempToken(ctx context.Context, tempToken, site string) (string, error) {
	query := url.Values{
		"tempToken": {tempToken},
		"site":      {site},
		"version":   {loginProtocolVersion},
		"appid":     {loginAppID},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		authBaseURL+"/"+tempTokenCheckPath+"?"+query.Encode(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK || len(raw) < 16 {
		return "", fmt.Errorf("HARMONY_AUTOSIGN_TEMP_TOKEN_REJECTED: status %d", resp.StatusCode)
	}
	token := string(raw)
	parts := 0
	for _, b := range []byte(token) {
		if b == '.' {
			parts++
		}
	}
	if parts != 2 {
		return "", errors.New("HARMONY_AUTOSIGN_JWT_MALFORMED")
	}
	return token, nil
}

// jwtUser decodes userId/userName out of the JWT payload segment. The tokens
// are only consumed by this machine, so signature verification is not the
// trust boundary here — the server already vouched for them at issuance.
func jwtUser(jwtToken string) (userID, userName string, err error) {
	parts := []byte(jwtToken)
	first := 0
	second := -1
	for i, b := range parts {
		if b == '.' {
			if first == 0 {
				first = i
			} else {
				second = i
				break
			}
		}
	}
	if first == 0 || second < 0 {
		return "", "", errors.New("HARMONY_AUTOSIGN_JWT_MALFORMED")
	}
	segment := string(parts[first+1 : second])
	raw, err := base64.RawURLEncoding.DecodeString(segment)
	if err != nil {
		raw, err = base64.URLEncoding.DecodeString(segment)
		if err != nil {
			return "", "", errors.New("HARMONY_AUTOSIGN_JWT_MALFORMED")
		}
	}
	var claims struct {
		UserID   string `json:"userId"`
		UserName string `json:"userName"`
	}
	if json.Unmarshal(raw, &claims) != nil {
		return "", "", errors.New("HARMONY_AUTOSIGN_JWT_MALFORMED")
	}
	return claims.UserID, claims.UserName, nil
}

// jwtCheck exchanges or refreshes the access token. refresh=false performs the
// initial exchange; refresh=true renews an expired access token.
func jwtCheck(ctx context.Context, jwtToken string, refresh bool) (*TokenInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, authBaseURL+"/"+jwtTokenCheckPath, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("jwtToken", jwtToken)
	if refresh {
		req.Header.Set("refresh", "true")
	} else {
		req.Header.Set("refresh", "false")
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HARMONY_AUTOSIGN_TOKEN_EXCHANGE_REJECTED: status %d", resp.StatusCode)
	}
	var body struct {
		Status   bool `json:"status"`
		UserInfo struct {
			AccessToken  string `json:"accessToken"`
			RefreshToken string `json:"refreshToken"`
			NationalCode string `json:"nationalCode"`
			RealName     bool   `json:"realName"`
		} `json:"userInfo"`
	}
	if json.Unmarshal(raw, &body) != nil || !body.Status {
		return nil, errors.New("HARMONY_AUTOSIGN_TOKEN_EXCHANGE_REJECTED")
	}
	userID, userName, err := jwtUser(jwtToken)
	if err != nil {
		return nil, err
	}
	return &TokenInfo{
		AccessToken:  body.UserInfo.AccessToken,
		RefreshToken: body.UserInfo.RefreshToken,
		UserID:       userID,
		UserName:     userName,
		NationalCode: body.UserInfo.NationalCode,
		RealName:     body.UserInfo.RealName,
		JWTToken:     jwtToken,
	}, nil
}
