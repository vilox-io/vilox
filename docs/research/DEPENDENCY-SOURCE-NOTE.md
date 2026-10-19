# go-ios dependency evidence (parent source read)

The intake text-suffix selection omitted go.mod/go.sum; both were added from the identical SHA256-verified archive, recorded in enrichments/danielpaulus__go-ios.json.

At fixed commit ca2c56d2c294ff702cadf4821edd30b069d3a264, go.mod:1–57 declares Go1.26.0 / toolchain1.26.5 and platform/network/crypto dependencies including wintun, gvisor, go-codesign, netlink, QUIC, goproxy and protobuf. That declaration is NOT proof that all dependencies link into a selected macOS transport slice, nor proof of every transitive license. Before adoption, phase0 must identify the actual target build graph, build tags/CGO/native runtime, SBOM and dependency/binary notices, and pin the toolchain. Root MIT alone is not clearance. No go mod download/build or third-party code execution occurred.

Source: https://github.com/danielpaulus/go-ios/blob/ca2c56d2c294ff702cadf4821edd30b069d3a264/go.mod#L1-L57
File SHA256:6c3e42d03536ddd0ca95aec986cdd3e5b00548809ed8653ac6e08205fc59b46e
