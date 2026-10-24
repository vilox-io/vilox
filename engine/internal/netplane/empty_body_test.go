package netplane

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"dev.vilox/engine/internal/digest"
	"fmt"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Both sides use verified TLS. Only the origin peer below decodes raw H2 frames;
// the request under test still traverses the actual NetworkCore listener,
// CONNECT/MITM, forwarding, capture and durable evidence publication.
func emptyBodyProxyClient(t *testing.T, n *Netplane, session Session, originCertificate *x509.Certificate, downstreamH2 bool) *http.Client {
	t.Helper()
	originRoots := x509.NewCertPool()
	originRoots.AddCert(originCertificate)
	n.mu.Lock()
	l := n.listeners[session.SessionID]
	l.current.Transport.TLSClientConfig = &tls.Config{RootCAs: originRoots, MinVersion: tls.VersionTLS12}
	l.current.Transport.ForceAttemptHTTP2 = true
	clientRoots := x509.NewCertPool()
	clientRoots.AppendCertsFromPEM(l.CA.PEM)
	n.mu.Unlock()
	proxy, err := url.Parse("http://" + session.Address)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy), ForceAttemptHTTP2: downstreamH2, TLSClientConfig: &tls.Config{RootCAs: clientRoots, MinVersion: tls.VersionTLS12}}
	if !downstreamH2 {
		transport.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: 5 * time.Second}
}

func TestKnownEmptyRequestPreservesHTTP2EndStream(t *testing.T) {
	n := setupNet(t)
	certificateSource := httptest.NewTLSServer(http.NotFoundHandler())
	certificate := certificateSource.TLS.Certificates[0]
	originCertificate := certificateSource.Certificate()
	certificateSource.Close()
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{certificate}, NextProtos: []string{"h2"}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() { cancel(); listener.Close(); <-done })
	type requestHead struct {
		endStream bool
		method    string
		path      string
	}
	heads := make(chan requestHead, 1)
	responseBody := []byte("complete origin response")
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		defer stop()
		preface := make([]byte, len(http2.ClientPreface))
		if _, err := io.ReadFull(conn, preface); err != nil || string(preface) != http2.ClientPreface {
			t.Error("origin did not receive H2 client preface", string(preface), err)
			return
		}
		framer := http2.NewFramer(conn, conn)
		framer.ReadMetaHeaders = hpack.NewDecoder(4096, nil)
		if err := framer.WriteSettings(); err != nil {
			t.Error(err)
			return
		}
		for {
			frame, err := framer.ReadFrame()
			if err != nil {
				return
			}
			switch frame := frame.(type) {
			case *http2.SettingsFrame:
				if !frame.IsAck() {
					if err := framer.WriteSettingsAck(); err != nil {
						return
					}
				}
			case *http2.MetaHeadersFrame:
				heads <- requestHead{frame.StreamEnded(), frame.PseudoValue("method"), frame.PseudoValue("path")}
				var block bytes.Buffer
				encoder := hpack.NewEncoder(&block)
				for _, field := range []hpack.HeaderField{{Name: ":status", Value: "200"}, {Name: "content-type", Value: "text/plain"}, {Name: "content-length", Value: strconv.Itoa(len(responseBody))}} {
					if err := encoder.WriteField(field); err != nil {
						t.Error(err)
						return
					}
				}
				if err := framer.WriteHeaders(http2.HeadersFrameParam{StreamID: frame.StreamID, EndHeaders: true, BlockFragment: block.Bytes()}); err != nil {
					return
				}
				if err := framer.WriteData(frame.StreamID, true, responseBody); err != nil {
					return
				}
				// A server may finish its response before a request upload. The
				// explicit wire assertion below must reject an invented upload;
				// an apparently successful response alone cannot pass this test.
				if !frame.StreamEnded() {
					if err := framer.WriteRSTStream(frame.StreamID, http2.ErrCodeNo); err != nil {
						return
					}
				}
			}
		}
	}()
	session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	client := emptyBodyProxyClient(t, n, session, originCertificate, true)
	response, err := client.Get("https://" + listener.Addr().String() + "/empty")
	if err != nil {
		t.Fatal(err)
	}
	actual, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != 200 || response.ProtoMajor != 2 || !bytes.Equal(actual, responseBody) {
		t.Fatal("actual H2 response changed", response.StatusCode, response.Proto, string(actual), err)
	}
	select {
	case head := <-heads:
		if !head.endStream || head.method != "GET" || head.path != "/empty" {
			t.Fatal("known empty request was forwarded as an open upload", head)
		}
	case <-time.After(time.Second):
		t.Fatal("origin did not observe the forwarded request")
	}
	flow := savedFlow(t, n, "w")
	if flow.Lifecycle != "closed" || flow.Incomplete || flow.RequestSize != "0" || flow.RequestHash != digest.Hash(nil) || flow.ResponseHash != digest.Hash(responseBody) {
		t.Fatal("known empty request lost complete durable capture", flow)
	}
	if !bytes.Equal(rawEvidence(t, n, flow.ResponseBodyRef), responseBody) {
		t.Fatal("durable original response differs from the actual client body")
	}
}

func TestForwardedUploadsRetainUnknownLengthAndTrailers(t *testing.T) {
	for _, sample := range []struct {
		name         string
		downstreamH2 bool
		body         string
		trailer      bool
	}{
		{"h2-unknown-length", true, "unknown request body", false},
		{"h2-trailer-upload", true, "body with terminal metadata", true},
		{"h2-empty-with-trailer", true, "", true},
		{"http1-chunked-to-h2", false, "chunked request body", false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			n := setupNet(t)
			type received struct {
				body, trailer string
				protocol      int
				contentLength int64
				err           error
			}
			requests := make(chan received, 1)
			origin := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				requests <- received{string(body), r.Trailer.Get("X-Upload-End"), r.ProtoMajor, r.ContentLength, err}
				io.WriteString(w, "response for "+string(body))
			}))
			origin.EnableHTTP2 = true
			origin.StartTLS()
			t.Cleanup(origin.Close)
			session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
			if err != nil {
				t.Fatal(err)
			}
			client := emptyBodyProxyClient(t, n, session, origin.Certificate(), sample.downstreamH2)
			request, err := http.NewRequest(http.MethodPost, origin.URL+"/upload", io.NopCloser(strings.NewReader(sample.body)))
			if err != nil {
				t.Fatal(err)
			}
			request.ContentLength = -1
			if !sample.downstreamH2 {
				request.TransferEncoding = []string{"chunked"}
			}
			if sample.trailer {
				request.Trailer = http.Header{"X-Upload-End": {"done"}}
			}
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			actual, err := io.ReadAll(response.Body)
			response.Body.Close()
			wantClientProtocol := 1
			if sample.downstreamH2 {
				wantClientProtocol = 2
			}
			if err != nil || response.StatusCode != 200 || response.ProtoMajor != wantClientProtocol || string(actual) != "response for "+sample.body {
				t.Fatal("upload response changed", response.StatusCode, string(actual), err)
			}
			got := <-requests
			wantTrailer := ""
			if sample.trailer {
				wantTrailer = "done"
			}
			if got.err != nil || got.body != sample.body || got.trailer != wantTrailer || got.protocol != 2 || got.contentLength != -1 {
				t.Fatal("upstream H2 upload lost body or trailers", got)
			}
			flow := savedFlow(t, n, "w")
			if flow.Lifecycle != "closed" || flow.Incomplete || flow.RequestHash != digest.Hash([]byte(sample.body)) || flow.RequestSize != fmt.Sprint(len(sample.body)) {
				t.Fatal("real upload was mistaken for an empty request", flow)
			}
			if sample.trailer && flow.RequestTrailers["X-Upload-End"] != "done" {
				t.Fatal("durable request trailer lost", flow.RequestTrailers)
			}
		})
	}
}
