# Go Engine source organization

The Engine is the independent host module `github.com/vilox-io/vilox/engine`
used by CLI, MCP and Studio. It consumes the repository-root module
`github.com/vilox-io/vilox` from the same source snapshot; Go plugin authors
build against that root module through the [Go plugin SDK](../sdk/plugin/README.md).
Product methods are generated from `../contracts/schema.json`; this document
only describes source layout and does not certify device or business acceptance.

| Code | Responsibility |
| --- | --- |
| `cmd/vilox-engine` | Local service entry point, dependency assembly and process lifetime. |
| `cmd/vilox` | Terminal commands, MCP stdio transport, Engine install/start/status/stop and delegated program execution. |
| `internal/api` | HTTP/RPC transport, workspace parameter handling, method routing, responses and the SSE event endpoint. |
| `internal/authority` | Device operations and foreground/native orchestration used by direct actions. |
| `internal/occupy` | Per-process read and write holds backed by the cross-process device lock in `vilox-device/lock`. |
| `github.com/vilox-io/vilox-device/providers` | Android, iOS and HarmonyOS adapters plus the common executor connection logic. |
| `internal/devicestream` | Per-device live screen and log streams. |
| `internal/rundir` | Authoritative run records under `runs/<runId>/`: `run.json`, `result.json`, `steps.jsonl`, screenshots, trees, logs and flow summaries. |
| `internal/orchestrator` | Run scheduling and step execution. Each device has one ordered execution queue. |
| `internal/workersup` | Built-in TypeScript worker processes; `attempt.op` is the internal Worker-to-Engine step operation. |
| `internal/recording` | Case recording into ordinary `.vilox.ts` files. |
| `internal/task` | Natural-language task plans and their handoff to case generation and runs. |
| `internal/netplane` | Device proxy ports, capture CA, HTTP/TLS/gRPC decoding, flows and Mock application. |
| `internal/flowdecode`, `internal/payload` | Flow decoding and bounded body handling. |
| `internal/extensions`, `internal/protocolsource` | Plugin manifests, declared commands and protocol descriptor resolution. |
| `internal/model` | Model connections, capability probes, authoring, live decisions and visual reviews. |
| `internal/mcpserver` | Resource-grouped MCP tool definitions. |
| `internal/webui`, `internal/localipc` | Shared local frontend transport and process IPC support. |
| `internal/webview` | WebView DOM transport over the platform debugging channel. |
| `internal/store` | Derived indexes and rebuildable caches. Workspace files are authoritative. |

## Boundaries

- Engine is the host for devices, sessions, capture and Mock, extension
  resolution, process lifecycle, cancellation, runs, and evidence. Plugin
  executables are independent processes built from the
  [Go plugin SDK](../sdk/plugin/README.md) in the repository-root module
  `github.com/vilox-io/vilox`, resolved from the single product release tag
  `vX.Y.Z`.
- `engine/go.mod` is a product-internal module that imports the root module from
  the same source snapshot. The [extension model](../docs/extension-model.md)
  defines extension sources, dependency planning, and resource lifecycle.
- Device discovery is live: `device.list` reads adb, hdc, simctl and devicectl
  results rather than maintaining a durable device inventory.
- Capture uses system proxy configuration and the Vilox CA. Device-side code is
  only the platform executor. `device.list` reports the planned fixed proxy
  address and setup hint. Engine configures WLAN proxies on HarmonyOS and physical iPhones during capture.
- Mock data lives in workspace files under `mocks/`; the active scene is read
  from `mocks/scenes.json` and reloaded as files change.
- Runs are complete files. Deleting `runs/` removes history; deleting the
  derived index only costs rebuild time.
- Case files are ordinary TypeScript. Studio and CLI save the same source;
  there is no separate draft database or derived case artifact.
- Remote dispatch is represented by the portable `.vilox.zip` run package. The
  Engine does not contain a separate team server or cross-host coordinator.

Install Worker and Studio dependencies with `npm ci` in each package. Run
`make regression` from the repository root to build Worker before the Engine
integration suite. For additional Go checks, run from this directory:

```sh
export GOWORK=off
go test -race -p=2 ./...
go vet -p=2 ./...
go mod tidy -diff
```

These checks do not prove real-device action timing, capture, installation,
signing or business behavior; those require their own runtime evidence.
