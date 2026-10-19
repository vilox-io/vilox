package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
)

type cachedResult struct {
	Encrypted  bool   `json:"encrypted"`
	Ciphertext string `json:"ciphertext"`
}

func requestAAD(principal authz.Principal, request contracts.APIRequest) []byte {
	data, _ := json.Marshal([]string{principal.ID, request.WorkspaceID, request.Method, request.RequestID})
	return data
}
func (s *Server) requestKey(workspace string) ([]byte, error) {
	return s.Privacy.WorkspaceKey("request-results/" + workspace)
}
func (s *Server) payloadDigest(workspace string, payload []byte) (string, error) {
	key, e := s.requestKey(workspace)
	if e != nil {
		return "", e
	}
	hash := hmac.New(sha256.New, key)
	hash.Write(payload)
	return hex.EncodeToString(hash.Sum(nil)), nil
}
func (s *Server) sealResult(principal authz.Principal, request contracts.APIRequest, response any) (cachedResult, error) {
	key, e := s.requestKey(request.WorkspaceID)
	if e != nil {
		return cachedResult{}, e
	}
	raw, e := json.Marshal(response)
	if e != nil {
		return cachedResult{}, e
	}
	sealed, e := privacy.Encrypt(key, raw, requestAAD(principal, request))
	if e != nil {
		return cachedResult{}, e
	}
	return cachedResult{Encrypted: true, Ciphertext: base64.StdEncoding.EncodeToString(sealed)}, nil
}
func (s *Server) openResult(principal authz.Principal, request contracts.APIRequest, raw []byte) ([]byte, error) {
	var result cachedResult
	if json.Unmarshal(raw, &result) != nil || !result.Encrypted {
		return nil, errors.New("CACHED_RESULT_IDENTITY_INVALID")
	}
	key, e := s.requestKey(request.WorkspaceID)
	if e != nil {
		return nil, e
	}
	sealed, e := base64.StdEncoding.DecodeString(result.Ciphertext)
	if e != nil {
		return nil, e
	}
	return privacy.Decrypt(key, sealed, requestAAD(principal, request))
}
