package network

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/elazarl/goproxy"
	"io"
	"net/http"
)

// Object members merge recursively; arrays and scalars replace, matching default jsonmerge semantics.
func mergeJSON(base, patch any) any {
	p, ok := patch.(map[string]any)
	if !ok {
		return patch
	}
	b, ok := base.(map[string]any)
	if !ok {
		b = map[string]any{}
	}
	for k, v := range p {
		b[k] = mergeJSON(b[k], v)
	}
	return b
}
func (s *Service) overlayResponse(res *http.Response, tx *transaction, ctx *goproxy.ProxyCtx) *http.Response {
	var wire []byte
	var err error
	if res.Body == nil {
		err = fmt.Errorf("overlay requires upstream body")
	} else {
		wire, err = io.ReadAll(io.LimitReader(res.Body, MaxMessage+1))
		res.Body.Close()
		if len(wire) > MaxMessage {
			err = fmt.Errorf("upstream body too large for overlay")
		}
	}
	var original json.RawMessage
	if err == nil {
		original, err = decode(tx.registry, false, tx.method, wire, res.Header.Get("Content-Encoding"), false)
	}
	var merged []byte
	if err == nil {
		var base, patch any
		reader := json.NewDecoder(bytes.NewReader(original))
		reader.UseNumber()
		err = reader.Decode(&base)
		if err == nil {
			reader = json.NewDecoder(bytes.NewReader(tx.overlay.Body))
			reader.UseNumber()
			err = reader.Decode(&patch)
		}
		if err == nil {
			merged, err = json.Marshal(mergeJSON(base, patch))
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	hash := sha256.Sum256(wire)
	tx.flow.UpstreamSHA256 = hex.EncodeToString(hash[:])
	tx.flow.UpstreamJSON = original
	if err != nil {
		tx.flow.Error = "overlay not applied: " + err.Error()
		return goproxy.NewResponse(ctx.Req, "application/json", 502, `{"error":"MTest overlay could not be applied"}`)
	}
	tx.flow.RuleID = tx.overlay.ID
	res.Header.Del("Content-Encoding")
	res.Header.Del("ETag")
	res.Header.Del("Content-MD5")
	res.Header.Set("Content-Type", "application/json")
	res.Header.Set("Content-Length", fmt.Sprint(len(merged)))
	res.Body = io.NopCloser(bytes.NewReader(merged))
	res.ContentLength = int64(len(merged))
	return res
}
