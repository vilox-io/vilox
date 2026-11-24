package vpncarrier

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"

	"dev.vilox/engine/internal/vpntunnel"
)

// A window owns a netstack and all its connections, but never owns the
// authenticated packet socket. A new stack cannot inherit an established TCP
// connection or a queued datagram from the preceding window.
type trafficWindows struct {
	mu      sync.Mutex
	packets *packetStream
	current *trafficWindow
	retired map[string]error
	ended   bool
}

type trafficWindow struct {
	id       string
	packets  *packetStream
	input    chan []byte
	done     chan struct{}
	close    sync.Once
	tunnel   *vpntunnel.Tunnel
	onEvent  func(vpntunnel.Event) error
	retiring bool
}

func (w *trafficWindow) Read(dst []byte) (int, error) {
	select {
	case <-w.done:
		return 0, net.ErrClosed
	case packet := <-w.input:
		if len(packet) > len(dst) {
			return 0, io.ErrShortBuffer
		}
		return copy(dst, packet), nil
	}
}

func (w *trafficWindow) Write(packet []byte) (int, error) {
	select {
	case <-w.done:
		return 0, net.ErrClosed
	default:
		return w.packets.Write(packet)
	}
}

func (w *trafficWindow) Close() error {
	w.close.Do(func() { close(w.done) })
	return nil
}

type WindowConfig struct {
	ID               string
	ProxyAddress     string
	ProxyDialContext func(context.Context, string, string) (net.Conn, error)
	OnEvent          func(vpntunnel.Event) error
}

func (c *Carrier) tunnelConfig(address string, dial func(context.Context, string, string) (net.Conn, error), event func(vpntunnel.Event) error) vpntunnel.Config {
	return vpntunnel.Config{
		MTU: c.config.PacketMTU, GatewayTCP: c.config.GatewayTCP,
		OpenTCP:     vpntunnel.ProxyConnector(address, dial),
		DialContext: (&net.Dialer{}).DialContext, // Host sockets are outside the device VPN.
		DNSAddress:  c.config.DNSAddress, VirtualDNSAddresses: vpntunnel.AdvertisedDNSAddresses(),
		OnEvent: event,
	}
}

func (c *Carrier) OpenWindow(ctx context.Context, config WindowConfig) error {
	if !c.config.RunScoped || config.ID == "" || config.ProxyDialContext == nil || config.OnEvent == nil {
		return errors.New("VPN_CARRIER_WINDOW_INVALID")
	}
	if err := c.Ready(ctx); err != nil {
		return err
	}
	windows := c.windows
	windows.mu.Lock()
	defer windows.mu.Unlock()
	if windows.ended || c.ctx.Err() != nil {
		return errors.New("VPN_CARRIER_WINDOW_TRANSPORT_CLOSED")
	}
	if _, retired := windows.retired[config.ID]; retired {
		return errors.New("VPN_CARRIER_WINDOW_RETIRED")
	}
	if previous := windows.current; previous != nil {
		if previous.id == config.ID && !previous.retiring && !previous.tunnel.Retired() {
			return nil
		}
		return errors.New("VPN_CARRIER_PREVIOUS_WINDOW_NOT_RETIRED")
	}
	window := &trafficWindow{id: config.ID, packets: windows.packets, input: make(chan []byte), done: make(chan struct{}), onEvent: config.OnEvent}
	tunnel, err := vpntunnel.New(c.ctx, window, c.tunnelConfig(config.ProxyAddress, config.ProxyDialContext, config.OnEvent))
	if err != nil {
		var failure *vpntunnel.ConstructionError
		if errors.As(err, &failure) && failure.PacketClosed && failure.ProducersRetired {
			windows.retired[config.ID] = nil
		} else {
			c.Stop()
		}
		return err
	}
	window.tunnel = tunnel
	windows.current = window
	return nil
}

// CloseWindow proves that the original stack, packet writer and protocol
// callbacks have all joined before a new window can be admitted.
func (c *Carrier) CloseWindow(ctx context.Context, id string) (bool, error) {
	c.mu.Lock()
	windows := c.windows
	c.mu.Unlock()
	if windows == nil {
		return false, errors.New("VPN_CARRIER_WINDOW_TRANSPORT_UNAVAILABLE")
	}
	windows.mu.Lock()
	if proof, retired := windows.retired[id]; retired {
		windows.mu.Unlock()
		return true, proof
	}
	window := windows.current
	if window == nil {
		// Closing an unopened intent also prevents a delayed OpenWindow from
		// consuming it after the caller has recorded closure.
		windows.retired[id] = nil
		windows.mu.Unlock()
		return true, nil
	}
	if window.id != id {
		windows.mu.Unlock()
		return false, errors.New("VPN_CARRIER_WINDOW_OWNER_CHANGED")
	}
	window.retiring = true
	windows.mu.Unlock()
	retired, err := retireWindow(ctx, windows, window)
	if !retired && ctx.Err() != nil {
		// A blocked packet writer can only be interrupted by closing the
		// shared stream. A partial frame cannot be reused by the next window.
		c.Stop()
	}
	return retired, err
}

func retireWindow(ctx context.Context, windows *trafficWindows, window *trafficWindow) (bool, error) {
	window.tunnel.Stop()
	err := window.tunnel.Wait(ctx)
	if !window.tunnel.Retired() {
		return false, errors.Join(err, errors.New("VPN_CARRIER_WINDOW_RETIREMENT_UNCONFIRMED"))
	}
	err = window.tunnel.Wait(context.Background())
	windows.mu.Lock()
	if windows.current == window {
		windows.retired[window.id] = err
		windows.current = nil
	}
	windows.mu.Unlock()
	return true, err
}

func (c *Carrier) serveWindows() error {
	windows := c.windows
	buffer := make([]byte, MTU)
	for {
		size, err := windows.packets.Read(buffer)
		if err != nil {
			windows.mu.Lock()
			windows.ended = true
			window := windows.current
			if c.ctx.Err() == nil {
				event := c.config.OnEvent
				if window != nil {
					event = window.onEvent
				}
				// Publish before CloseWindow can certify that this window's
				// last event has been recorded.
				err = errors.Join(err, event(vpntunnel.Event{Kind: "tun_io_failed", Error: err.Error()}))
			} else {
				err = nil
			}
			windows.mu.Unlock()
			// Closing the original socket wakes any in-flight packet writer.
			c.Stop()
			if window != nil {
				_, closeErr := retireWindow(context.Background(), windows, window)
				err = errors.Join(err, closeErr)
			}
			return err
		}
		windows.mu.Lock()
		window := windows.current
		if window != nil && window.retiring {
			window = nil
		}
		windows.mu.Unlock()
		if window != nil {
			select {
			case <-window.done:
			case <-c.ctx.Done():
			case window.input <- append([]byte(nil), buffer[:size]...):
			}
		}
	}
}
