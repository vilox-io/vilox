# Go Engine source organization

Product behavior and public interfaces are defined by [the final architecture](../docs/FINAL-VILOX-ARCHITECTURE.md) and `contracts/schema.json`. This file describes code ownership; it does not certify product or device acceptance.

| Code | Responsibility |
| --- | --- |
| `cmd/vilox-engine/main.go`, `config.go` | Process entry, signals and configuration validation. Invalid transport configuration fails before opening state or recovering domains. |
| `cmd/vilox-engine/engine.go` | Explicit dependency assembly and process resource lifetime. No service locator or interface layer around each concrete component. |
| `cmd/vilox-engine/studio.go`, `maintenance.go` | Loopback Web transport and historical-data maintenance. The process joins owned background work before releasing its dependencies. |
| `cmd/vilox` | Terminal commands, MCP stdio transport and delegated program execution. MCP framing stays in `mcp.go`; terminal error presentation stays in `errors.go`. |
| `internal/runtimecontrol` | Shared installed Runtime, per-user singleton locks, discovery/startup, idle settings, request admission and shutdown receipt. It does not execute device or network operations. |
| `internal/api` | Transport, authorization, idempotency, response lifetime and domain routing. Domain handlers live together by responsibility; one namespace dispatcher routes to them without a second method catalogue or fallback aliases. |
| `internal/authority`, `internal/providers` | Device ownership, input settlement and native execution adapters. |
| `internal/selector` | Bounded selector parsing and evaluation against immutable captured facts. It depends only on contracts; collection does not import device ownership or execute native queries. |
| `internal/netplane`, `internal/proxyroute` | Traffic, Mock and owned device-to-proxy routing. |
| `internal/orchestrator`, `internal/workersup` | Test/run coordination and the built-in author worker. Ordinary workspace configuration and manual input do not use the test orchestrator to read project configuration. |
| `internal/store`, `internal/evidence`, `internal/privacy` | Durable records, evidence ownership and sensitive material. These are shared facts, not a second execution owner. |

Keep public method metadata in the contract generator. New operations belong to their domain handler; do not add a compatibility dispatcher, a second execution path, or a wrapper that only relays the same arguments. Cross-domain test recovery still belongs to the test coordinator when it must reconcile a run, seal its report or restore a borrowed network session.

Installation and startup share the bootstrap lock. Lock contention honors the caller's context. A running, matching Engine can be reused without a bundled payload; starting a new one requires the common installed Runtime or an explicitly supplied development binary. An App/plugin-cache executable is not an implicit fallback.

Shutdown first closes ordinary admission, retires admitted response ownership, then closes domain services. Live resource records remain authoritative; unknown native effects and failed closures cannot be changed to success by a transport failure or a timeout. API listener loops and process background work are joined before the store closes. Offline and live idle settings use the same validation and persistence path.

Observation admission reads one indexed input-state snapshot: a per-owner/device generation, pending effects and latest input. SQLite triggers advance the generation in the same transaction as each canonical input change, including deletion, so restoring old content cannot revive an old observation. History remains available for actual recovery/reporting; it is not decoded and hashed before every capture or input. Endpoint admission and address reservation similarly query scoped and unretired indexes. A closed endpoint counts as retired only with a reclaimable status and retirement proof; current-run addresses remain reserved until run retirement.

`scripts/check-layout.py` checks selected Go dependency boundaries as well as product identities. `selector` and `store` cannot depend on execution owners; `workersup` may validate selectors without importing `authority`. Domain ownership is not duplicated in wrapper packages.

Run checks from this directory:

```sh
go test -race -p=2 ./...
go vet -p=2 ./...
go mod tidy -diff
```

Device/native behavior, actual CPU/latency and packaged Mac/Web startup require their own runtime verification. Passing Go checks does not establish those results.

The installed main process is displayed as **Vilox Engine**, launched from the
real stable file `<runtime-root>/Vilox Engine`. Its source and payload binary are
`cmd/vilox-engine` and `bin/vilox-engine`. Versioned resources and AppSource
executables remain in their immutable payload directories. The bootstrap and
engine locks exclude replacement during execution. A stable path does not grant
macOS file permissions; initial consent and upgrade retention require host checks.
