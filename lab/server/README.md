# Lab backend with fixture TLS

Each `--addr` listener supports HTTP/1.1, HTTP/2 prior knowledge and
HTTP/1.1 `Upgrade: h2c`. Harmony's system `HttpProtocol.HTTP2` selects libcurl
`CURL_HTTP_VERSION_2_0`, which negotiates cleartext HTTP/2 through Upgrade.
A prior-knowledge-only listener lets that client remain on HTTP/1.1; it cannot
satisfy either the actual-protocol assertion or the gRPC endpoint.
`--addr` and `--fixture-tls-addr` accept repeated listen addresses.
Ordinary mode retains its `:8787` default and normal hostname/wildcard binding.
Fixture mode can select the current primary LAN interface automatically. Supplying
explicit listener flags instead retains explicit IP:port selection for every HTTP
and TLS listener. Fixture mode also requires `--engine-operator-socket`, the
same-user private socket of the Engine whose capture CA signs the leaf.
`--tls-cert` and `--tls-key` apply the same external certificate to all ordinary
listeners and cannot be mixed with fixture TLS.
Neither path installs certificates or changes a host/device trust store.

The Upgrade handler uses official `golang.org/x/net/http2/h2c` at the same pinned
version as Engine. Its deprecation recommends standard `net/http` unencrypted
HTTP/2, which this server continues to use for prior knowledge. Go 1.26 does not
provide the equivalent Upgrade entry point, so this local Lab fixture still
needs that handler. This dependency is confined to the test backend; it adds no
protocol fallback to Engine or the device client. `h2c_upgrade_test.go` exercises
normal curl `--http2`, prior knowledge and HTTP/1.1 on one actual listener, and
checks application request counts, the received protocol and final gRPC status.
The upstream [Harmony version mapping](https://github.com/openharmony/communication_netstack/blob/master/frameworks/js/napi/http/options/src/http_request_options.cpp)
and [libcurl protocol option](https://curl.se/libcurl/c/CURLOPT_HTTP_VERSION.html)
explain the client negotiation; the [h2c package](https://pkg.go.dev/golang.org/x/net/http2/h2c)
documents its deprecation and the standard-library prior-knowledge replacement.

The optional fixture mode starts HTTP and TLS listener groups in **one new
process**, sharing the exact same Lab instance, request journal and state.
Each protocol has one canonical port across its selected IPs. All configured
ports for one protocol must agree, including `0`: the first `:0` bind chooses
the system-assigned port and the remaining IPs bind exactly that port. A later
bind failure closes all already opened listeners; it does not choose a new port.
The HTTP and TLS IP sets must each exactly match `--fixture-tls-ip`. Lab generates
only an ECDSA P-256 leaf key and CSR. Through the private operator socket it asks
Engine `network.labCertificate` to sign a one-year server leaf with SANs limited
to the selected listener IPs. Engine retains the Vilox CA private key. Any
signing, chain, scope, hostname or validity failure aborts startup; no fixture CA
fallback exists. It never changes an already running backend.

The normal fixture command selects loopback plus the current primary LAN address:

```sh
go -C lab/server build -o /absolute/new-output/lab-server .
/absolute/new-output/lab-server \
  --engine-operator-socket /absolute/path/engine.sock.operator \
  --fixture-tls-directory /absolute/new-output/fresh-tls-material
```

HTTP and TLS default to ports 8787 and 9443. `--http-port` and `--https-port`
select other ports, including `0` for ephemeral ports. `--lan-interface en0`
selects that interface explicitly; otherwise Darwin reads the current primary
network service. Selection requires one usable address, preferring IPv4. Ambiguous
or unavailable interfaces fail instead of choosing an arbitrary address. Interface
selection cannot be mixed with explicit listener flags.

Explicit-address recipe, to be run only by the owner coordinating the backend:

```sh
go -C lab/server build -o /absolute/new-output/lab-server .
/absolute/new-output/lab-server \
  --engine-operator-socket /absolute/path/engine.sock.operator \
  --addr 127.0.0.1:0 --addr CURRENT_LAN_IP:0 \
  --fixture-tls-addr 127.0.0.1:0 --fixture-tls-addr CURRENT_LAN_IP:0 \
  --fixture-tls-directory /absolute/new-output/fresh-tls-material \
  --fixture-tls-ip 127.0.0.1 --fixture-tls-ip CURRENT_LAN_IP
```

The material directory must not exist; its parent must exist. Existing material
is never overwritten. Directory mode is `0700`, files `0600`. The CA private key
never enters the Lab process or material directory. The server private key stays
in `server-key.pem`. `ca.der`/`ca.pem` and `server.pem` are public certificate
material. No system keychain commands are used.

On Darwin, each non-loopback listener resolves its IP to exactly one current
host interface and sets and reads back `IP_BOUND_IF`/`IPV6_BOUND_IF` before bind.
Loopback listeners remain independent of the LAN interface. Non-Darwin hosts
retain address binding and do not claim interface scope. No system VPN, route,
proxy or firewall setting is changed.

All listeners must bind and TLS material must load before the startup JSON is
published. Any startup or Serve failure closes the whole group. SIGINT/SIGTERM
closes HTTP/TLS servers and listeners, including raw connections retained across
WebSocket and h2c hijacking, and waits for every Serve call to return. Closure
errors are returned to the process owner.

The startup JSON and `receipt.json` record the actual bound ports, explicitly
advertised HTTP/TLS IP origins, process PID, random Lab instance, expiry, CA DER,
CA DER SHA256 and leaf DER SHA256. Receipt version `vilox-lab-fixture-tls-2`
identifies this provenance. All listeners expose the same public `tlsFixture`
declaration at `GET /qa/preparation`. That declaration contains no private key.
`untrustedTlsOrigins` lists an additional ephemeral HTTPS listener per fixture IP.
It uses a generated self-signed leaf certificate that no device trusts and is
only for the `tls-preapplication` rejection case; it is not a product CA and the
Engine creates no route to it.

The endpoint also exposes `network.state`, `network.lanOrigins` and
`network.unavailableOrigins`. Automatic fixture mode checks whether its selected
LAN address is still assigned and its primary interface is still current. An
explicit `--lan-interface` follows only that interface. A changed or unavailable
binding is reported before a new preparation can create device routes. The owner
must start a fresh fixture and collect a new definition; neither the backend nor
the preparation client silently moves an existing run or regenerates its CA.
Ordinary server mode retains explicit-address preparation; automatic per-device
LAN selection requires fixture TLS mode.

Authorize the selected actual HTTP and HTTPS origins in a dedicated workspace.
Use the HTTP origin for Engine backend assertions and formal `device.route`
preparation. For example:

```sh
python3 lab/prepare.py \
  --engine-socket ACTUAL_OPERATOR_SOCKET --workspace EXACT_WORKSPACE_ID \
  --host-origin ACTUAL_HTTP_LOOPBACK_ORIGIN --device EXACT_IOS_DEVICE_ID \
  --tls-fixture-receipt /absolute/new-output/fresh-tls-material/receipt.json \
  --output /absolute/new-output/new-preparation-receipt.json \
  --entry-point flows.vilox.ts
```

Physical iOS automatically selects the unique current HTTP LAN origin advertised
by this fixture. Android/Harmony use `--lan-origin DEVICE_ID=auto` to deliberately
select direct LAN routing; their default remains the pinned reverse carrier. An
explicit `--lan-origin DEVICE_ID=ACTUAL_HTTP_LAN_ORIGIN` remains an explicit
selection and is not replaced automatically. Use a workspace rooted at `lab/tests`
for these entries. Authorize the selected LAN origins in that workspace. The
receipt must advertise the corresponding LAN TLS origin and its certificate SAN
must include that IP.

Preparation compares the local v2 fixture receipt with the live HTTP instance,
queries Engine `network.ca`, and requires byte-for-byte the same public CA DER.
It then probes the exact advertised HTTPS origin with **only that CA**, normal
hostname/chain verification and the expected leaf hash. The same CA DER becomes
the Engine upstream route trust. Unauthorized origins fail before route effects.
It freezes an independent `tlsFixture` with the exact selected device/route
binding. The HTTP route remains HTTP; its receipt does not claim to establish
TLS or target-App connectivity.

The shared Lab launch helper validates instance, explicit device, route/proof,
authorized origins, DER CA bytes/hash and certificate validity. It sends only the
selected `labFixtureTLS` origin/CA to the iOS Lab App. Native REST/SSE/WebSocket
and gRPC use that TLS origin; the existing WebView HTTP setup remains separate.
This App-specific fixture trust is not arbitrary-App proxy/CA preparation.

Local checks, with no device/shared backend interaction:

```sh
go -C lab/server test ./...
python3 lab/app/ios/tests/check-grpc.py
node lab/check.mjs
```

The protocol checker owns fresh ephemeral loopback processes and their files,
builds the actual Go backend, and runs production Swift NIO/URLSession clients.
It checks TLS HTTP/2 unary and large body flow control, final and nonzero trailers,
trailers-only, truncation, wrong/missing CA and wrong hostname, URLSession HTTP/2,
SSE and WSS, plus frozen preparation/launch identity rejection. These are macOS
protocol checks, not iOS device acceptance or a generic gRPC streaming SDK claim.
