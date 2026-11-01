Lab gRPC uses Apple's NIO HTTP/2 and NIOTransportServices over Network.framework.
The official libraries own HTTP/2 framing, HPACK, stream state and flow control.
This package implements the Lab Echo unary envelope/protobuf fields and collects
all final metadata, including repeated fields and binary metadata. Missing final
status, truncated transport or malformed unary payloads fail explicitly.

HTTPS advertises `h2` and keeps Network.framework's system certificate and
hostname verification. There is no trust override. HTTP endpoints use HTTP/2
prior knowledge; preparation must supply a matching gRPC endpoint. Each RPC
owns one connection with a ten-second deadline and closes it on cancellation.
REST, SSE and WebSocket calls remain in the app's URLSession client.

The exact Apple transport versions are in `Package.swift`. `Package.resolved`
also pins every transitive dependency. The same pins are tracked at Xcode's
standard workspace lock path; when intentionally updating dependencies, resolve
this package and copy its lock to
`../ViloxLab.xcodeproj/project.xcworkspace/xcshareddata/swiftpm/Package.resolved`.
`../tests/check-grpc.py` checks that the locks agree and forbids implicit updates.
`xcodegen generate` preserves the workspace lock; the rest of the generated
project remains ignored.

From the repository root, run:

```sh
python3 lab/app/ios/tests/check-grpc.py
```

This requires macOS, Swift, Node.js and OpenSSL. It starts ephemeral loopback
HTTP/2 peers and runs the production client through normal/nonzero/trailers-only
and reset-stream responses, missing status, malformed messages, large Unicode
messages, cancellation, and actual system rejection of an untrusted TLS peer.
The four response-shape cases use HTTP/2 cleartext; the certificate rejection
uses TLS. This is macOS protocol verification, not iOS device acceptance.

Generate the app with `xcodegen generate` in `lab/app/ios`, then build with
`-onlyUsePackageVersionsFromResolvedFile`. Both the app and this package retain
an iOS 16 deployment target; building with a newer SDK does not prove execution
on iOS 16.
