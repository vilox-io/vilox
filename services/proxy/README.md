# Scoped proxy worker

Python 3.12 with `requirements.txt`; the pinned mitmproxy transport runs as a managed process, without bmitmproxy/Hassan/Goblin services. Build the codec with `cd network && go build -o ../bin/mtest-codec ./cmd/mtest-codec`.

`src/traffic/managed-proxy.ts` starts one immutable device/run/attempt scope per process and loopback listener. It does not change host or phone proxy settings. Rule replacements require a new scope/worker, preventing existing HTTP/2 connections from acquiring another task's Mock. TLS CA files are product-owned in the configured private directory; creating them does not install trust on any device.

Rules match exact host, method, path and optional query values. Supported operations: local response, exact-number JSON patch, pinned-schema unary gRPC response patch. Multiple matching rules fail explicitly. Original/patched bytes are saved by hash, with request, response, trailers, mock hits, errors and capture completeness in an append-only log. Raw captures remain private and may contain account data; they are not source files or model inputs by default.

Bodies over 8 MiB are streamed or marked unavailable, never represented as complete evidence. Live streaming gRPC patching and HTTP/3 are not supported by this adapter. Stream completion/capture boundaries, TLS/HTTP2 parity, UI integration, managed dependency packaging and device-proxy restoration require separate acceptance before replacing the existing backend.

Local integration test:

`MTEST_PROXY_PYTHON=/absolute/python3.12 node --import ./scripts/test-env.mjs --test dist/tests/managed-proxy.test.js`

This test uses local origin servers and two real proxy processes. It is not Bilibili device acceptance.
