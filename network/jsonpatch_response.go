package network

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/elazarl/goproxy"
)

func (s *Service) patchJSONResponse(res *http.Response, tx *transaction, ctx *goproxy.ProxyCtx) *http.Response {
	// The original body remains our responsibility on every rejection path.
	// Defer the captured body, since success replaces res.Body with new bytes.
	if res != nil && res.Body != nil {
		defer res.Body.Close()
	}
	fail := func(err error) *http.Response {
		s.mu.Lock()
		tx.flow.Error = "JSON patch not applied: " + err.Error()
		s.mu.Unlock()
		return goproxy.NewResponse(ctx.Req, "application/json", http.StatusBadGateway, `{"error":"Vilox JSON patch could not be applied"}`)
	}
	if res == nil || res.Body == nil || res.StatusCode != http.StatusOK || !strings.Contains(res.Header.Get("Content-Type"), "json") {
		return fail(fmt.Errorf("upstream is not successful JSON"))
	}
	wire, err := io.ReadAll(io.LimitReader(res.Body, MaxMessage+1))
	if err != nil || len(wire) > MaxMessage {
		return fail(fmt.Errorf("upstream body is incomplete or too large"))
	}
	original, err := decode(tx.registry, false, tx.method, wire, res.Header.Get("Content-Encoding"), false)
	if err != nil {
		return fail(err)
	}
	hash := sha256.Sum256(wire)
	s.mu.Lock()
	tx.flow.UpstreamSHA256 = hex.EncodeToString(hash[:])
	tx.flow.UpstreamJSON = original
	tx.flow.UpstreamBytes = append([]byte(nil), wire...)
	s.mu.Unlock()
	patched, err := PatchJSONWithProfile(original, tx.overlay.Patches, tx.profile)
	if err != nil {
		return fail(err)
	}
	s.mu.Lock()
	tx.flow.RuleID = tx.overlay.ID
	tx.flow.AppliedPatches = append([]PBPatch(nil), tx.overlay.Patches...)
	s.mu.Unlock()
	res.Header.Del("Content-Encoding")
	res.Header.Del("ETag")
	res.Header.Del("Content-MD5")
	res.Header.Set("Content-Type", "application/json")
	res.Header.Set("Content-Length", fmt.Sprint(len(patched)))
	res.Body = io.NopCloser(bytes.NewReader(patched))
	res.ContentLength = int64(len(patched))
	return res
}
