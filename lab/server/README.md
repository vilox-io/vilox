# Lab backend TLS material

`lab-server` is the deterministic backend used only by Vilox Lab. It is not a
product entry point and does not configure devices, system trust, proxies,
routes or the host network.

Each `--addr` listener serves HTTP/1.1 plus HTTP/2 prior knowledge. Harmony's
system HTTP/2 client may use HTTP/1.1 `Upgrade: h2c`, so the same handler is
wrapped with `golang.org/x/net/http2/h2c`. `--tls-cert` and `--tls-key` apply
one external certificate to every ordinary listener; they cannot be combined
with fixture TLS.

## Fixture TLS

`lab/run.py` starts the backend for its test run. The control listener binds
to `127.0.0.1:8787`. The trusted and intentionally untrusted HTTPS listeners
also bind to loopback. Both use `lab.vilox.test` as the hostname. The trusted
port defaults to `9443`. The untrusted listener uses an ephemeral port.

The backend emits its origin and public CA path after all listeners bind.
`GET /qa/preparation` provides the instance and the two HTTPS origins to the
test helpers. The runner maps `lab.vilox.test` to `127.0.0.1` in the Lab
workspace and registers the backend CA there. The host control requests use
the control listener directly. Device App traffic goes through its system
proxy to Vilox.

The material directory contains `authority.pem` (the CA and its private key,
owner-only) and `ca.pem` (the public CA used by Engine for upstream validation).
The backend reuses this CA on restart, issues the server leaf in memory, and
uses a separate self-signed leaf for the TLS rejection case. Devices only
need the existing Vilox capture CA.

Local checks without a device or shared backend:

```sh
go -C lab/server test ./...
python3 lab/app/ios/tests/check-grpc.py
node lab/check.mjs
```

These are protocol and type checks, not iOS/Android/HarmonyOS device or
business acceptance.
