// Package vpncarrier binds one native capture's framed IP socket to the shared
// VPN netstack. Session/route admission and native TUN ownership stay with their
// original owners; a carrier receipt proves only these host resources.
package vpncarrier

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"unicode/utf8"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/vpntunnel"
)

type Config struct {
	// RequireTLS rejects a non-TLS accepted socket before reading the token.
	RequireTLS bool
	GatewayTCP bool
	// RunScoped keeps the authenticated packet link open while the owner
	// admits and retires individual traffic windows.
	RunScoped bool
	// PacketMTU is explicit for the iOS plan; zero retains legacy MTU.
	PacketMTU int

	Listener net.Listener
	Owner    contracts.NativeNetworkCaptureOwner
	PlanHash string
	Token    string
	// This is the host's real Session/Attempt HTTP CONNECT endpoint. Raw IP
	// frames never enter that listener before the shared netstack decodes TCP.
	ProxyAddress string
	// Netplane supplies the authenticated, fixed-binding CONNECT endpoint.
	// Public listeners retain their original device-source filter.
	ProxyDialContext func(context.Context, string, string) (net.Conn, error)
	DNSAddress       string
	OnEvent          func(vpntunnel.Event) error
}

type Facts struct {
	Authenticated    bool `json:"authenticated"`
	ListenerClosed   bool `json:"listenerClosed"`
	SocketAccepted   bool `json:"socketAccepted"`
	SocketClosed     bool `json:"socketClosed"`
	TunnelStarted    bool `json:"tunnelStarted"`
	TunnelRetired    bool `json:"tunnelRetired"`
	ProducersRetired bool `json:"producersRetired"`
}

type handshake struct {
	Version  int                                 `json:"version"`
	Owner    contracts.NativeNetworkCaptureOwner `json:"owner"`
	PlanHash string                              `json:"planHash"`
	Token    string                              `json:"token"`
}

type acknowledgement struct {
	Version  int                                 `json:"version"`
	Accepted bool                                `json:"accepted"`
	Owner    contracts.NativeNetworkCaptureOwner `json:"owner"`
	PlanHash string                              `json:"planHash"`
	MTU      int                                 `json:"mtu"`
}

type Carrier struct {
	ctx                 context.Context
	cancel              context.CancelFunc
	config              Config
	mu                  sync.Mutex
	packets             *packetStream
	tunnel              *vpntunnel.Tunnel
	windows             *trafficWindows
	tunnelAttempted     bool
	constructionRetired bool
	authenticated       bool
	finished            bool
	err                 error
	listenerCloseOnce   sync.Once
	socketCloseRecorded sync.Once
	listenerClosed      bool
	ready               chan struct{}
	readyOnce           sync.Once
	done                chan struct{}
}

func NewToken() (string, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(secret[:]), nil
}

// Start adopts Listener only on success. ctx owns the resource lifetime;
// Ready and Wait accept independent caller budgets and never extend it.
func Start(ctx context.Context, config Config) (*Carrier, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if config.PacketMTU != 0 && (config.PacketMTU < 1280 || config.PacketMTU > MTU) {
		return nil, errors.New("VPN_CARRIER_MTU_UNSUPPORTED")
	}
	if config.GatewayTCP && !config.RequireTLS {
		return nil, errors.New("VPN_CARRIER_GATEWAY_TLS_REQUIRED")
	}
	if config.Listener == nil {
		return nil, errors.New("VPN_CARRIER_LISTENER_REQUIRED")
	}
	if config.RunScoped && (!config.GatewayTCP || !config.RequireTLS || config.OnEvent == nil) {
		return nil, errors.New("VPN_CARRIER_RUN_SCOPE_REQUIRES_AUTHENTICATED_GATEWAY")
	}
	if !config.RunScoped && config.ProxyDialContext == nil {
		return nil, errors.New("VPN_CARRIER_PROXY_DIAL_REQUIRED")
	}
	if _, ok := config.Listener.Addr().(*net.TCPAddr); !ok {
		return nil, errors.New("VPN_CARRIER_TCP_LISTENER_REQUIRED")
	}
	if contracts.Validate("NativeNetworkCaptureOwner", config.Owner) != nil || config.PlanHash == "" {
		return nil, errors.New("VPN_CARRIER_OWNER_PLAN_REQUIRED")
	}
	secret, err := hex.DecodeString(config.Token)
	if err != nil || len(secret) != 32 || hex.EncodeToString(secret) != config.Token {
		return nil, errors.New("VPN_CARRIER_TOKEN_INVALID")
	}
	for _, address := range []string{config.ProxyAddress, config.DNSAddress} {
		endpoint, err := netip.ParseAddrPort(address)
		if err != nil || endpoint.Port() == 0 || endpoint.Addr().Zone() != "" {
			return nil, errors.New("VPN_CARRIER_LITERAL_ENDPOINT_REQUIRED")
		}
	}
	lifetime, cancel := context.WithCancel(ctx)
	c := &Carrier{ctx: lifetime, cancel: cancel, config: config, ready: make(chan struct{}), done: make(chan struct{})}
	go c.serve()
	go func() {
		select {
		case <-lifetime.Done():
			c.Stop()
		case <-c.done:
		}
	}()
	return c, nil
}

func (c *Carrier) record(err error) {
	if err != nil {
		c.mu.Lock()
		c.err = errors.Join(c.err, err)
		c.mu.Unlock()
	}
}

func (c *Carrier) closeListener() {
	c.listenerCloseOnce.Do(func() {
		err := c.config.Listener.Close()
		c.mu.Lock()
		c.listenerClosed = err == nil
		c.err = errors.Join(c.err, err)
		c.mu.Unlock()
	})
}

func (c *Carrier) serve() {
	defer func() {
		c.Stop()
		c.mu.Lock()
		tunnel := c.tunnel
		c.mu.Unlock()
		if tunnel != nil {
			c.record(tunnel.Wait(context.Background()))
		}
		c.mu.Lock()
		c.finished = true
		c.mu.Unlock()
		c.readyOnce.Do(func() { close(c.ready) })
		close(c.done)
	}()
	raw, err := c.config.Listener.Accept()
	if err != nil {
		if c.ctx.Err() == nil {
			c.record(fmt.Errorf("VPN_CARRIER_ACCEPT_FAILED: %w", err))
		}
		return
	}
	packets := &packetStream{conn: raw, active: make(chan struct{})}
	c.mu.Lock()
	c.packets = packets
	c.mu.Unlock()
	c.closeListener() // One attempt, one connection; no reconnect or admission loop.
	c.mu.Lock()
	listenerClosed := c.listenerClosed
	c.mu.Unlock()
	if c.ctx.Err() != nil || !listenerClosed {
		return
	}
	if c.config.RequireTLS {
		secure, ok := raw.(*tls.Conn)
		if !ok {
			c.record(errors.New("VPN_CARRIER_TLS_REQUIRED"))
			return
		}
		if err := secure.HandshakeContext(c.ctx); err != nil {
			c.record(fmt.Errorf("VPN_CARRIER_TLS_HANDSHAKE_FAILED: %w", err))
			return
		}
		state := secure.ConnectionState()
		if state.Version != tls.VersionTLS13 || state.NegotiatedProtocol != "vilox-ip-v1" {
			c.record(errors.New("VPN_CARRIER_TLS_PROTOCOL_INVALID"))
			return
		}
	}
	buffer := make([]byte, MaxHandshakeSize)
	frame, err := readFrame(raw, buffer, MaxHandshakeSize)
	if err != nil {
		if c.ctx.Err() == nil {
			c.record(fmt.Errorf("VPN_CARRIER_HANDSHAKE_READ_FAILED: %w", err))
		}
		return
	}
	var hello handshake
	decoder := json.NewDecoder(bytes.NewReader(frame))
	decoder.DisallowUnknownFields()
	if !utf8.Valid(frame) || decoder.Decode(&hello) != nil || decoder.Decode(new(any)) != io.EOF {
		c.record(errors.New("VPN_CARRIER_HANDSHAKE_INVALID"))
		return
	}
	if hello.Version != Version || hello.Owner != c.config.Owner || hello.PlanHash != c.config.PlanHash || subtle.ConstantTimeCompare([]byte(hello.Token), []byte(c.config.Token)) != 1 {
		c.record(errors.New("VPN_CARRIER_AUTHENTICATION_FAILED"))
		return
	}
	var tunnel *vpntunnel.Tunnel
	if !c.config.RunScoped {
		c.mu.Lock()
		c.tunnelAttempted = true
		c.mu.Unlock()
		tunnel, err = vpntunnel.New(c.ctx, packets, c.tunnelConfig(c.config.ProxyAddress, c.config.ProxyDialContext, c.config.OnEvent))
		if err != nil {
			var failure *vpntunnel.ConstructionError
			if errors.As(err, &failure) {
				c.mu.Lock()
				c.constructionRetired = failure.ProducersRetired
				c.mu.Unlock()
			}
			c.record(fmt.Errorf("VPN_CARRIER_NETSTACK_START_FAILED: %w", err))
			return
		}
	}
	c.mu.Lock()
	c.tunnel = tunnel
	if c.config.RunScoped {
		c.windows = &trafficWindows{packets: packets, retired: make(map[string]error)}
	}
	c.mu.Unlock()
	if c.ctx.Err() != nil {
		return
	}
	mtu := c.config.PacketMTU
	if mtu == 0 {
		mtu = MTU
	}
	ack, err := json.Marshal(acknowledgement{Version: Version, Accepted: true, Owner: c.config.Owner, PlanHash: c.config.PlanHash, MTU: mtu})
	if err == nil {
		err = writeFrame(raw, ack)
	}
	if err != nil {
		if c.ctx.Err() == nil {
			c.record(fmt.Errorf("VPN_CARRIER_ACK_FAILED: %w", err))
		}
		return
	}
	c.mu.Lock()
	c.authenticated = true
	c.mu.Unlock()
	packets.activate.Do(func() { close(packets.active) })
	c.readyOnce.Do(func() { close(c.ready) })
	if c.config.RunScoped {
		c.record(c.serveWindows())
		return
	}
	// Packet I/O failure or owner Stop retires the same netstack. The deferred
	// join records its original result once, after closing the socket.
	_ = tunnel.Wait(context.Background())
}

func (c *Carrier) Stop() {
	c.cancel()
	c.closeListener()
	c.mu.Lock()
	packets, tunnel, adopted := c.packets, c.tunnel, c.tunnelAttempted
	c.mu.Unlock()
	if packets != nil && !adopted {
		err := packets.Close()
		c.socketCloseRecorded.Do(func() { c.record(err) })
	}
	if tunnel != nil {
		tunnel.Stop()
	}
}

func (c *Carrier) Ready(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.ready:
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.authenticated && !c.finished && c.ctx.Err() == nil {
		return nil
	}
	if c.err != nil {
		return c.err
	}
	return errors.New("VPN_CARRIER_CLOSED_BEFORE_READY")
}

func (c *Carrier) Snapshot() Facts {
	c.mu.Lock()
	defer c.mu.Unlock()
	facts := Facts{Authenticated: c.authenticated, ListenerClosed: c.listenerClosed, SocketAccepted: c.packets != nil, TunnelStarted: c.tunnel != nil}
	if c.config.RunScoped {
		facts.TunnelStarted = c.windows != nil && c.authenticated
	}
	facts.SocketClosed = c.packets != nil && c.packets.Closed() || c.finished && c.packets == nil
	// ConstructionError is returned only after the same link/stack have joined.
	facts.TunnelRetired = c.tunnel != nil && c.tunnel.Retired() || c.constructionRetired || c.finished && !c.tunnelAttempted
	if c.finished {
		facts.ProducersRetired = facts.ListenerClosed && facts.SocketClosed && facts.TunnelRetired
	}
	return facts
}

func (c *Carrier) Wait(ctx context.Context) (Facts, error) {
	select {
	case <-ctx.Done():
		return c.Snapshot(), ctx.Err()
	case <-c.done:
	}
	c.mu.Lock()
	err := c.err
	c.mu.Unlock()
	return c.Snapshot(), err
}
