package network

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/elazarl/goproxy"
)

func (s *Service) patchPBResponse(res *http.Response, tx *transaction, ctx *goproxy.ProxyCtx) *http.Response {
	// The original body remains our responsibility on every rejection path.
	// Defer the captured body, since success replaces res.Body with new bytes.
	if res != nil && res.Body != nil {
		defer res.Body.Close()
	}
	fail := func(err error) *http.Response {
		s.mu.Lock()
		tx.flow.Error = "PB patch not applied: " + err.Error()
		s.mu.Unlock()
		return goproxy.NewResponse(ctx.Req, "application/json", http.StatusBadGateway, `{"error":"Vilox PB patch could not be applied"}`)
	}
	if res == nil || res.Body == nil || res.StatusCode != http.StatusOK || !strings.Contains(res.Header.Get("Content-Type"), "application/grpc") {
		return fail(fmt.Errorf("upstream is not a successful gRPC response"))
	}
	if res.Header.Get("Content-Encoding") != "" && !strings.EqualFold(res.Header.Get("Content-Encoding"), "identity") {
		return fail(fmt.Errorf("outer HTTP content encoding is unsupported for PB patches"))
	}
	wire, err := io.ReadAll(io.LimitReader(res.Body, MaxMessage+6))
	if err != nil || len(wire) > MaxMessage+5 {
		return fail(fmt.Errorf("upstream frame is incomplete or too large"))
	}
	if status := res.Trailer.Get("grpc-status"); status == "" {
		status = res.Header.Get("grpc-status")
		if status != "0" {
			return fail(fmt.Errorf("upstream gRPC completion status is unavailable or nonzero"))
		}
	} else if status != "0" {
		return fail(fmt.Errorf("upstream gRPC status is nonzero"))
	}
	if tx.registry == nil || tx.overlay.SchemaHash != tx.registry.Hash {
		return fail(fmt.Errorf("descriptor snapshot changed"))
	}
	encoding := res.Header.Get("grpc-encoding")
	original, err := tx.registry.Decode(tx.method, wire, encoding, false)
	if err != nil {
		return fail(fmt.Errorf("upstream PB cannot be decoded: %w", err))
	}
	// Preserve the upstream response even when a typed precondition rejects this
	// particular ad. A rejected patch is not a mock hit.
	hash := sha256.Sum256(wire)
	s.mu.Lock()
	tx.flow.UpstreamSHA256 = hex.EncodeToString(hash[:])
	tx.flow.UpstreamJSON = original
	tx.flow.UpstreamBytes = append([]byte(nil), wire...)
	s.mu.Unlock()
	patched, err := tx.registry.PatchUnaryWithProfile(tx.method, wire, encoding, tx.overlay.Patches, tx.profile)
	if err != nil {
		if errors.Is(err, ErrPBSelectorNoMatch) {
			s.mu.Lock()
			tx.flow.PatchSkipped = err.Error()
			s.mu.Unlock()
			res.Body = io.NopCloser(bytes.NewReader(wire))
			res.ContentLength = int64(len(wire))
			res.Header.Set("Content-Length", fmt.Sprint(len(wire)))
			return res
		}
		return fail(err)
	}
	s.mu.Lock()
	tx.flow.AppliedPatches = append([]PBPatch(nil), tx.overlay.Patches...)
	tx.flow.RuleID = tx.overlay.ID
	s.mu.Unlock()
	res.Header.Del("ETag")
	res.Header.Del("Content-MD5")
	res.Header.Set("Content-Length", fmt.Sprint(len(patched)))
	res.Body = io.NopCloser(bytes.NewReader(patched))
	res.ContentLength = int64(len(patched))
	return res
}
