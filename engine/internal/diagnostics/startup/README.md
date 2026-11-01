# Startup recovery diagnostics

Run from `engine/`:

```sh
go test ./internal/diagnostics/startup -count=1 -v
VILOX_STARTUP_HISTORY=13349 go test ./internal/diagnostics/startup -run '^TestStartupHistoryRecovery$' -count=1 -v
VILOX_STARTUP_NETWORK_HISTORY=3821 go test ./internal/diagnostics/startup -run '^TestStartupNetworkHistoryComparison$' -count=1 -v
```

The tests create private temporary state through the real Store. They do not
open user state, contact devices, recover inherited processes, start listeners,
or change the running Engine. Each worker history entry has a real temporary
directory, a proven-retired worker closure and a closed network flow. Three
constant unproven worker sources must retain their original scope and revision.

The JSON logs contain five samples and their median for Store.Open, Authority,
Netplane and Supervisor recovery, plus the recovery queries. Index installation
is timed separately by dropping only the fixture's derived indexes and opening
it through production Store.Open. Existing-schema Open timings exclude that
one-time migration. Performance assertions use exact query plans, index
membership and retained facts rather than wall-clock thresholds.

The network comparison creates paused sessions and sealed bindings. The larger
fixture has 53 sessions and 3,821 bindings. `VILOX_STARTUP_BASELINE_BINARY` may
point to a previous diagnostic test executable compiled with the old Netplane
recovery implementation (Go's `-overlay` can preserve the rest of the checkout).
Both executables then recover the **same** parent-owned database. The child
requires its parent's private fixture marker. Retired documents must keep the
same bytes, revisions and SHA-256; each path must publish exactly five recovery
events per paused session. It does not suppress required paused/unknown recovery
writes to improve the result.

These are warm local recovery measurements of the logged fixture size. They do
not establish the duration of an earlier user-state startup, cold-cache
performance, provider recovery with retained devices, or end-to-end ready time.
The running Engine is never restarted by these diagnostics. Startup phase logs
in the next built Engine provide those actual startup boundaries without logging
document bodies, state paths or error payloads.
