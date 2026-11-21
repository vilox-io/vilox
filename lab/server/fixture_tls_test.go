package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFixtureCertificatesScopeAndFreshMaterial(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "material")
	receipt, err := fixtureCertificates(directory, "fixture-instance", []string{"127.0.0.1"}, "50100", "50101")
	if err != nil {
		t.Fatal(err)
	}
	caDER, err := base64.StdEncoding.DecodeString(receipt.CADERBase64)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.LoadX509KeyPair(filepath.Join(directory, "server.pem"), filepath.Join(directory, "server-key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(ca.SubjectKeyId) == 0 || !bytes.Equal(leaf.AuthorityKeyId, ca.SubjectKeyId) {
		t.Fatalf("leaf is not bound to the actual signed issuer: CA SKI=%x, leaf AKI=%x", ca.SubjectKeyId, leaf.AuthorityKeyId)
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "127.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "localhost"}); err == nil {
		t.Fatal("wrong hostname accepted")
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: x509.NewCertPool(), DNSName: "127.0.0.1"}); err == nil {
		t.Fatal("untrusted fixture accepted")
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "127.0.0.1", CurrentTime: time.Now().Add(366 * 24 * time.Hour)}); err == nil {
		t.Fatal("expired fixture accepted")
	}
	if _, err := fixtureCertificates(directory, "new-instance", []string{"127.0.0.1"}, "50100", "50101"); err == nil {
		t.Fatal("existing material overwritten")
	}
	if info, err := os.Stat(filepath.Join(directory, "server-key.pem")); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("private key mode: %v %v", info, err)
	}
	for _, ips := range [][]string{{}, {"0.0.0.0"}, {"localhost"}, {"127.0.0.1", "127.0.0.1"}} {
		if _, err := fixtureCertificates(filepath.Join(t.TempDir(), "bad"), "fixture", ips, "50100", "50101"); err == nil {
			t.Fatalf("invalid IPs accepted: %v", ips)
		}
	}
}

func TestFixtureRealTLSHTTP2InstanceAndTrailers(t *testing.T) {
	lab := NewLab()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	directory := filepath.Join(t.TempDir(), "material")
	receipt, err := fixtureCertificates(directory, lab.instance, []string{"127.0.0.1"}, "50100", port)
	if err != nil {
		listener.Close()
		t.Fatal(err)
	}
	lab.tlsFixture = receipt
	server := newServer("", lab)
	go server.ServeTLS(listener, filepath.Join(directory, "server.pem"), filepath.Join(directory, "server-key.pem"))
	t.Cleanup(func() { server.Close(); listener.Close() })
	ca, err := os.ReadFile(filepath.Join(directory, "ca.pem"))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		t.Fatal("fixture CA unavailable")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, ForceAttemptHTTP2: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
	origin := receipt.TLSOrigins[0]
	response, err := client.Get(origin + "/qa/preparation")
	if err != nil {
		t.Fatal(err)
	}
	var preparation struct {
		Instance string      `json:"instance"`
		Fixture  *FixtureTLS `json:"tlsFixture"`
	}
	err = json.NewDecoder(response.Body).Decode(&preparation)
	response.Body.Close()
	if err != nil || response.ProtoMajor != 2 || preparation.Instance != lab.instance || preparation.Fixture.CASHA256 != receipt.CASHA256 {
		t.Fatalf("TLS preparation mismatch: %+v %v", preparation, err)
	}
	for _, size := range []int{8, 250000} {
		message := bytes.Repeat([]byte("x"), size)
		payload := frameGRPC(appendStringField(nil, 1, string(message)))
		request, _ := http.NewRequest("POST", origin+"/vilox.lab.v1.Lab/Echo", bytes.NewReader(payload))
		request.Header.Set("Content-Type", "application/grpc")
		request.Header.Set("X-Lab-Client", "ios")
		request.Header.Set("X-Lab-Server-Instance", lab.instance)
		response, err = client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.ProtoMajor != 2 || response.Trailer.Get("Grpc-Status") != "0" {
			t.Fatalf("HTTP2/final status lost: %v %+v", err, response)
		}
		decoded, err := readGRPCMessage(bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		actual, err := decodeStringField1(decoded)
		if err != nil || actual != string(message) {
			t.Fatalf("echo mismatch: %v", err)
		}
	}
}
