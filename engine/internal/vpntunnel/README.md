# VPN packet transport and native boundary

This module supplies the packet transport used by the Android VPN library in
`device/android/vpntunnel` and the Engine's Harmony packet carrier. Its native
and host owners install the same explicit virtual DNS service contract.
Builds and historical host checks do not prove consent, target UID traffic
capture, App trust, or device restoration.

## Protocol contract

`Config.OpenTCP` receives an original numeric IP:port separately from observed
HTTP Host or TLS ClientHello SNI/ALPN. Standard HTTP method prefixes and real
TLS ClientHello parsing select `http` or `tls`; other client-first bytes remain
`opaque`. Extension HTTP methods remain opaque. No port selects a protocol.
All consumed prefix bytes are forwarded unchanged.

`ProxyConnector` sends CONNECT to the original numeric IP:port and the single
`Vilox-Tunnel-Protocol: http|tls|opaque` header. It requires an exact single 200
echo; an ordinary HTTP proxy is rejected. Host/SNI is carried in the inner
payload and never used for implicit DNS or to replace the original target.
The Netplane owner applies any explicit frozen hosts override, records both
original and actual destinations, and owns the resulting binding facts.

Server-first TCP is **not supported** by this pre-CONNECT classification
contract: it waits for the first client byte. No implicit sniff timeout,
port guess, destination DNS fallback or claimed universal capture is added.
Cleartext HTTP/2 uses the same HTTP carrier and its original preface. Opaque
forwarding is a capture gap, not an HTTP Flow or proof of absence.

`Config.VirtualDNSAddresses` explicitly installs the resolver addresses
advertised by the native VPN owner. Only those addresses map DNS over UDP or
TCP on port 53 to `Config.DNSAddress`, through the protected dialer, with the
original application bytes and both destinations retained. Other services on
these virtual addresses are refused locally; TCP refusal rejects the SYN
before creating an endpoint or dispatching a proxy connection. In particular,
the virtual resolver does not impersonate a TLS resolver during system probes.
Its `dns_service_refused` fact is distinct from an unknown application stream.

External UDP DNS keeps its original destination. Outside the virtual resolver,
UDP 443 is blocked and emits a tuple fact before any socket is opened; other
UDP emits unsupported and is rejected. QUIC and arbitrary UDP are not decoded.
The stack supports IPv4/IPv6; current device acceptance is recorded separately.

## Socket and lifetime ownership

`ProtectedDialer` refuses hostnames before a Go resolver can create an
unprotected DNS socket. Its callback runs on every original TCP/UDP socket
before connect; a rejection produces an error and zero dispatch. Android
protects it from the VPN and binds it to the frozen underlying network.
There is no automatic retry or following a different network.

`New(ctx, packets, config)` adopts `packets` on successful construction.
`AdoptFD` instead adopts the integer FD on entry, including construction
failure; its boolean reports confirmed FD closure on failure. Java detaches
exactly once. No Go pointer crosses JNI; an integer registry handle retains a
C-allocated bridge and Java global callback ref until actual retirement.
JNI callbacks attach/detach their calling threads and convert Java exceptions
or rejected evidence publication into explicit failures.

`Stop` fences admission, cancels pending CONNECT and active relay work, and
closes the exact packet source and transports. Unexpected TUN read/write/short
write errors also stop capture. `Wait(ctx)` joins transport handlers, packet
I/O and the netstack; `Retired()` is true only after this join. Close errors
remain distinct from traffic errors. A deadline is not a retirement receipt,
and native `release` rejects a live handle. No business timeout is introduced.

The Android controller additionally waits for actual Service.onDestroy and
any owned consent Activity.onDestroy before reporting producers retired.
Unknown dispatch, adoption, close or observer cleanup retains the same owner
as unresolved. Explicit later Stop can reconcile that owner; it never creates
a replacement TUN or repeats traffic.

## Reproduction and measured evidence

The pinned packet stack is [tun2socks v2.6.0](https://github.com/xjasonlyu/tun2socks/tree/v2.6.0)
(`4127937ea7c450a5230b273f406c9410acec2be7`) and gVisor
`v0.0.0-20250523182742-eede7a881b20`; both declare Go 1.23.1 upstream.
This module declares Go 1.26 and was built with the existing Go 1.27.3.
It does not change the Engine's dependency closure or toolchain.

```sh
# Production compilation from this directory.
go build .
go list -deps .
```

Two independent gVisor stacks produce and consume real IP/TCP/UDP packets.
HTTP, TLS HTTP/1, and TLS HTTP/2 on three nonstandard ports reach a real
Netplane listener. Its configured mock response is deliberate; assertions
check durable Flow, raw request hash, delivered response/exchange refs,
actual SNI, and original IP:port. This does not claim a real upstream response.
Netplane's separate transparent tests prove upstream IP/SNI validation.
A real UDP fixture verifies DNS; silent CONNECT, protection rejection,
protocol-echo rejection, FD closure, and TUN read failure cover shutdown.

Build/JVM/AAR commands and actual binary-size/hash receipts are documented in
`device/android/vpntunnel/README.md`. CA preparation and target-App trust are
separate operations, and no system proxy, trust store, device, or shared
Engine is modified by these checks.
