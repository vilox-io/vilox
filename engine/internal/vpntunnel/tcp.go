package vpntunnel

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/xjasonlyu/tun2socks/v2/core/adapter"
)

type TCPDestination struct {
	Source              string   `json:"source"`
	OriginalDestination string   `json:"originalDestination"`
	Protocol            string   `json:"protocol"`
	Host                string   `json:"host,omitempty"`
	ServerName          string   `json:"serverName,omitempty"`
	ALPN                []string `json:"alpn,omitempty"`
}

func closeTCPWrite(conn net.Conn) error {
	writer, ok := conn.(interface{ CloseWrite() error })
	if !ok {
		return errors.New("TCP_HALF_CLOSE_UNSUPPORTED")
	}
	return writer.CloseWrite()
}

type Event struct {
	Kind              string         `json:"kind"`
	Destination       TCPDestination `json:"destination"`
	ActualDestination string         `json:"actualDestination,omitempty"`
	Error             string         `json:"error,omitempty"`
}

func (t *Tunnel) publish(event Event) error {
	if t.config.OnEvent == nil {
		return nil
	}
	if err := t.config.OnEvent(event); err != nil {
		t.mu.Lock()
		t.errors = append(t.errors, err)
		t.mu.Unlock()
		t.Stop()
		return err
	}
	return nil
}

type prefixBuffer struct{ bytes.Buffer }

func (b *prefixBuffer) Write(raw []byte) (int, error) {
	if len(raw) > http.DefaultMaxHeaderBytes-b.Len() {
		return 0, errors.New("TCP_PROTOCOL_PREFIX_TOO_LARGE")
	}
	return b.Buffer.Write(raw)
}

// TLS parsing uses the standard library's actual ClientHello parser. The
// inspection connection never writes its synthetic server alerts to the App.
// Every consumed byte is replayed unchanged to the selected upstream stream.
type helloProbe struct {
	net.Conn
	reader io.Reader
}

func (p *helloProbe) Read(raw []byte) (int, error)  { return p.reader.Read(raw) }
func (p *helloProbe) Write(raw []byte) (int, error) { return len(raw), nil }
func (p *helloProbe) SetDeadline(time.Time) error   { return nil }

func inspectTCP(ctx context.Context, conn adapter.TCPConn) (TCPDestination, io.Reader, error) {
	id := conn.ID()
	destination := TCPDestination{Source: net.JoinHostPort(id.RemoteAddress.String(), strconv.Itoa(int(id.RemotePort))), OriginalDestination: net.JoinHostPort(id.LocalAddress.String(), strconv.Itoa(int(id.LocalPort))), Protocol: "opaque"}
	var prefix prefixBuffer
	reader := bufio.NewReader(io.TeeReader(conn, &prefix))
	first, err := reader.Peek(1)
	if err != nil {
		return destination, nil, err
	}
	if first[0] == 0x16 {
		observed := errors.New("CLIENT_HELLO_OBSERVED")
		probe := tls.Server(&helloProbe{Conn: conn, reader: reader}, &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			destination.Protocol = "tls"
			destination.ServerName = hello.ServerName
			destination.ALPN = append([]string{}, hello.SupportedProtos...)
			return nil, observed
		}})
		if err := probe.HandshakeContext(ctx); !errors.Is(err, observed) {
			return destination, nil, err
		}
	} else if isHTTPPrefix(reader) {
		request, err := http.ReadRequest(reader)
		if err != nil {
			return destination, nil, err
		}
		destination.Protocol, destination.Host = "http", request.Host
		if request.ProtoMajor == 2 {
			destination.Protocol = "h2c"
		}
	}
	return destination, io.MultiReader(bytes.NewReader(prefix.Bytes()), conn), nil
}

// Unknown and extension-method prefixes stay opaque. An uppercase byte alone
// is not evidence of HTTP (for example SSH's client identification string).
func isHTTPPrefix(reader *bufio.Reader) bool {
	methods := []string{"GET ", "HEAD ", "POST ", "PUT ", "DELETE ", "OPTIONS ", "TRACE ", "CONNECT ", "PATCH ", "PRI "}
	for length := 1; ; length++ {
		prefix, err := reader.Peek(length)
		if err != nil {
			return false
		}
		candidate := false
		for _, method := range methods {
			if strings.HasPrefix(method, string(prefix)) {
				if len(method) == length {
					return true
				}
				candidate = true
			}
		}
		if !candidate {
			return false
		}
	}
}

// Retired becomes true only after packet I/O, netstack and all admitted
// transports have exited. A Wait deadline is not a retirement receipt.
func (t *Tunnel) Retired() bool {
	select {
	case <-t.done:
		return true
	default:
		return false
	}
}
