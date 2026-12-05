# Lab backend TLS material

`lab-server` is the deterministic backend used only by Vilox Lab. It is not a
product entry point and does not configure devices, system trust, proxies,
routes or the host network.

Each `--addr` listener serves HTTP/1.1 plus HTTP/2 prior knowledge. Harmony's
system HTTP/2 client may use HTTP/1.1 `Upgrade: h2c`, so the same handler is
wrapped with `golang.org/x/net/http2/h2c`. `--tls-cert` and `--tls-key` apply
one external certificate to every ordinary listener; they cannot be combined
with fixture TLS.

## Generated TLS material

Fixture mode creates a process-local ECDSA P-256 CA and server leaf for the
backend listener only. The CA key never leaves process memory. The material
directory must not already exist; its parent must exist. Files and directories
use private permissions, and existing material is never overwritten. These
local files are the Vilox-side upstream trust input; they are not installed
into a device and are not sent to the Lab App.

Automatic loopback plus current-LAN selection:

```sh
go -C lab/server build -o /absolute/new-output/lab-server .
/absolute/new-output/lab-server \
  --fixture-tls-directory /absolute/new-output/fresh-tls-material
```

HTTP and TLS default to ports 8787 and 9443. `--http-port` and `--https-port`
select other ports, including `0` for ephemeral ports. `--lan-interface en0`
selects a specific Darwin interface instead of the current primary interface.

Explicit listener selection requires matching HTTP, TLS and certificate IP
sets:

```sh
go -C lab/server build -o /absolute/new-output/lab-server .
/absolute/new-output/lab-server \
  --addr 127.0.0.1:0 --addr CURRENT_LAN_IP:0 \
  --fixture-tls-addr 127.0.0.1:0 --fixture-tls-addr CURRENT_LAN_IP:0 \
  --fixture-tls-directory /absolute/new-output/fresh-tls-material \
  --fixture-tls-ip 127.0.0.1 --fixture-tls-ip CURRENT_LAN_IP
```

Every listener must bind and the TLS material must load before startup JSON is
printed. A startup or serve failure closes the whole listener group.

The generated `receipt.json` records the instance, advertised HTTP/TLS origins,
expiry, public CA DER, CA SHA-256 and leaf SHA-256 for Vilox-side audit and
upstream configuration. `GET /qa/preparation` intentionally does not return
CA or leaf material; it exposes only `instance`, the untrusted TLS probe
origins, `network.state`, `network.lanOrigins` and
`network.unavailableOrigins` so callers can decide whether a selected LAN
origin is still usable.

## Use from Lab tests

`lab/run.py` runs the ordinary Vilox CLI and can register generated CA files
in the workspace:

```sh
python3 lab/run.py \
  --workspace EXACT_WORKSPACE_ID \
  --upstream-ca /absolute/new-output/fresh-tls-material/ca.pem \
  --device EXACT_DEVICE_ID \
  --output /absolute/new-output/new-run.json \
  --case tests/network.vilox.ts
```

Only Vilox trusts the generated lab-server CA as an upstream CA through the
workspace environment. The Lab App behaves like an ordinary App: it receives
no CA in launch arguments, contains no fixture anchor or custom TLS validation,
and relies on the platform system store plus any capture CA the tester
installed as a user certificate.

Local checks without a device or shared backend:

```sh
go -C lab/server test ./...
python3 lab/app/ios/tests/check-grpc.py
node lab/check.mjs
```

These are protocol and type checks, not iOS/Android/HarmonyOS device or
business acceptance.
