package netplane

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
)

// The capture listener speaks plain HTTP and SOCKS5 on the same port: macOS
// has separate HTTP/HTTPS/SOCKS system proxy slots, and the SOCKS slot carries
// clients that do not speak HTTP CONNECT. The first byte decides: 0x05 is a
// SOCKS5 greeting, anything else is an HTTP request line.
const socksVersion5 = 0x05

// The iOS simulator capture system extension prepends one \n-terminated JSON
// line to every flow it relays, declaring which simulator and upstream target
// the bytes belong to. A first byte of '{' distinguishes that header from both
// a SOCKS5 greeting (0x05) and an HTTP request line (uppercase method).
const sysextHeaderByte = '{'

const (
	socksAuthNone       = 0x00
	socksAuthNoAccepted = 0xff
	socksCmdConnect     = 0x01
	socksReplySuccess   = 0x00
	socksReplyCmd       = 0x07
	socksReplyAddress   = 0x08
)

// serveCaptureConn handles one accepted capture connection. Non-SOCKS traffic
// takes the exact pre-SOCKS path: one connection served by the capture HTTP
// handler. SOCKS5 traffic completes its handshake and joins the same tunnel
// pipeline an HTTP CONNECT would have built.
func (n *Netplane) serveCaptureConn(ep *captureEndpoint, conn net.Conn) {
	defer conn.Close()
	defer ep.forgetConn(conn)
	reader := bufio.NewReader(conn)
	first, err := reader.Peek(1)
	if err != nil {
		return
	}
	if first[0] == sysextHeaderByte {
		n.serveSysextFlow(ep, &bufferedConn{Conn: conn, reader: reader})
		return
	}
	if first[0] != socksVersion5 {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n.serveCapture(ep, w, r)
		})
		serveOneConn(&bufferedConn{Conn: conn, reader: reader}, handler)
		return
	}
	target, err := socksHandshake(reader, conn)
	if err != nil {
		return
	}
	host, _, splitErr := net.SplitHostPort(target)
	if splitErr != nil {
		host = target
	}
	// The HTTP CONNECT path passes its request context here; SOCKS has no
	// request object, and the tunnel is fully synchronous on this connection,
	// so a background context has exactly the same lifetime.
	n.tunnelCapture(ep, &bufferedConn{Conn: conn, reader: reader}, target, host, context.Background())
}

// sysextFlowHeader is the JSON line the simulator capture system extension
// writes ahead of each relayed connection. udid/deviceID identify the source
// simulator for validation; target is the upstream host:port the flow bytes
// are destined for, in the same form a SOCKS CONNECT would carry.
type sysextFlowHeader struct {
	UDID   string `json:"udid"`
	Device string `json:"device"`
	Target string `json:"target"`
}

// serveSysextFlow consumes the one-line JSON header the system extension
// prepends, then joins the same tunnel pipeline an HTTP CONNECT or SOCKS5
// handshake would have built. The simulator's flows already carry their true
// upstream target, so no client negotiation is needed beyond the header.
func (n *Netplane) serveSysextFlow(ep *captureEndpoint, conn *bufferedConn) {
	line, err := conn.reader.ReadString('\n')
	if err != nil {
		return
	}
	var header sysextFlowHeader
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &header); err != nil {
		return
	}
	if header.Target == "" {
		return
	}
	host, _, splitErr := net.SplitHostPort(header.Target)
	if splitErr != nil {
		host = header.Target
	}
	n.tunnelCapture(ep, conn, header.Target, host, context.Background())
}

// socksHandshake completes the RFC 1928 greeting and a CONNECT request. Only
// the no-auth method is offered; UDP ASSOCIATE and unknown commands are
// refused with command-not-supported, and unknown address types with
// address-type-not-supported, as the specification requires.
func socksHandshake(reader *bufio.Reader, conn net.Conn) (string, error) {
	greeting := make([]byte, 2)
	if _, err := io.ReadFull(reader, greeting); err != nil {
		return "", err
	}
	if greeting[0] != socksVersion5 {
		return "", errors.New("SOCKS_VERSION_UNSUPPORTED")
	}
	methods := make([]byte, int(greeting[1]))
	if _, err := io.ReadFull(reader, methods); err != nil {
		return "", err
	}
	accepted := false
	for _, method := range methods {
		if method == socksAuthNone {
			accepted = true
			break
		}
	}
	if !accepted {
		_, _ = conn.Write([]byte{socksVersion5, socksAuthNoAccepted})
		return "", errors.New("SOCKS_AUTH_UNAVAILABLE")
	}
	if _, err := conn.Write([]byte{socksVersion5, socksAuthNone}); err != nil {
		return "", err
	}

	head := make([]byte, 4)
	if _, err := io.ReadFull(reader, head); err != nil {
		return "", err
	}
	if head[0] != socksVersion5 {
		return "", errors.New("SOCKS_VERSION_UNSUPPORTED")
	}
	refuse := func(reply byte, cause error) (string, error) {
		_ = socksReply(conn, reply)
		return "", cause
	}
	if head[1] != socksCmdConnect {
		return refuse(socksReplyCmd, errors.New("SOCKS_COMMAND_UNSUPPORTED: "+strconv.Itoa(int(head[1]))))
	}
	var host string
	switch head[3] {
	case 0x01:
		raw := make([]byte, 4)
		if _, err := io.ReadFull(reader, raw); err != nil {
			return "", err
		}
		host = net.IP(raw).String()
	case 0x04:
		raw := make([]byte, 16)
		if _, err := io.ReadFull(reader, raw); err != nil {
			return "", err
		}
		host = net.IP(raw).String()
	case 0x03:
		length, err := reader.ReadByte()
		if err != nil {
			return "", err
		}
		raw := make([]byte, int(length))
		if _, err := io.ReadFull(reader, raw); err != nil {
			return "", err
		}
		host = string(raw)
	default:
		return refuse(socksReplyAddress, errors.New("SOCKS_ADDRESS_UNSUPPORTED: "+strconv.Itoa(int(head[3]))))
	}
	portRaw := make([]byte, 2)
	if _, err := io.ReadFull(reader, portRaw); err != nil {
		return "", err
	}
	target := net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(portRaw))))
	if err := socksReply(conn, socksReplySuccess); err != nil {
		return "", err
	}
	return target, nil
}

// socksReply writes a success or failure reply with a zeroed IPv4 bind
// address: the tunnel is not bound to a fixed local endpoint, and RFC 1928
// permits the relay's own address in a field clients ignore for CONNECT.
func socksReply(conn net.Conn, reply byte) error {
	_, err := conn.Write([]byte{socksVersion5, reply, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	return err
}
