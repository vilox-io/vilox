// Isolated simulator acceptance client. It trusts only the explicitly supplied CA.
package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"
)

func run() error {
	proxy := flag.String("proxy", "", "explicit loopback proxy")
	caFile := flag.String("ca", "", "fixture-scoped CA file")
	target := flag.String("url", "", "fixture URL")
	aid := flag.Uint64("aid", 42, "fixture request identity")
	flag.Parse()
	p, err := url.Parse(*proxy)
	if err != nil || p.Hostname() != "127.0.0.1" || p.Scheme != "http" {
		return fmt.Errorf("loopback proxy required")
	}
	u, err := url.Parse(*target)
	if err != nil || u.Host != "fixture.invalid" || u.Path != "/fixture.View/Get" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("fixture target required")
	}
	pem, err := os.ReadFile(*caFile)
	if err != nil {
		return err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return fmt.Errorf("invalid CA")
	}
	transport := &http.Transport{Proxy: http.ProxyURL(p), ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return fmt.Errorf("redirect refused") }}
	var encoded [10]byte
	n := binary.PutUvarint(encoded[:], *aid)
	payload := append([]byte{8}, encoded[:n]...)
	frame := make([]byte, 5)
	binary.BigEndian.PutUint32(frame[1:], uint32(len(payload)))
	frame = append(frame, payload...)
	req, err := http.NewRequest("POST", u.String(), bytes.NewReader(frame))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	if len(body) >= 1<<20 {
		return fmt.Errorf("fixture response exceeds budget")
	}
	trailers := map[string]string{}
	for key := range res.Trailer {
		trailers[http.CanonicalHeaderKey(key)] = res.Trailer.Get(key)
	}
	verified := res.TLS != nil && len(res.TLS.VerifiedChains) > 0
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"body": base64.StdEncoding.EncodeToString(body), "status": res.StatusCode, "trailers": trailers, "proto": res.Proto, "certificateVerified": verified})
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
