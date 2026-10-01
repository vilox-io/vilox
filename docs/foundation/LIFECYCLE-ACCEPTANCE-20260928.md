# Lifecycle repair evidence — 2026-09-28

This note records narrow lifecycle guarantees repaired in the host/device runtime. It is not a claim that all device integrations or production workflows are complete.

## Implemented behavior (pending parent acceptance)

- Go-worker readiness accepts only bounded loopback addresses and a safe CA path. macOS proxy parsing restores regex-literal escaping and preserves system exception entries. A worker remains owned until its child confirms closure; the graceful termination budget exceeds the Go HTTP shutdown window, while a bounded force-kill remains available for hung children.
- Host sessions retain their frozen scenario through creation, traffic observation, and final results. They enter cleanup-only mode before asynchronous finalization, reject new device work while cleaning up, and retain run/resource ownership after cleanup failure. A later finish/cancel retries only unfinished cleanup; cleanup failures reject at the public boundary.
- Check results and verdicts are recorded in the run before their event evidence is appended. Evidence-write failures remain visible and cannot turn a known failed assertion into a pass.
- Electron prevents every window close until `quitAllowed`, shares the in-flight backend close, and allows quit only after successful cleanup. Repeated window-close events during cleanup retain the window and do not dispatch another quit/close; a failed close restores the recovery UI and a later normal close retries.
- Task-scoped `run.cancel` remains constrained to the task's owned run IDs and routes host-session IDs to `HostSessions`, engine-run IDs to `Engine`. TestWorks retries failed cleanup runs retained by mission `runIds`, `discoveryRunIds`, and the current active task's authoritative `ownedRunIds`. Unresolved cleanup blocks finish, takeover, and rerun without replaying actions.
- `requestDrainTimeoutMs` is validated before Store initialization or service-lease acquisition. HTTP shutdown drains active requests with a finite budget. A drain timeout rejects close while preserving the listener and workspace lease; requests are not forcibly discarded, and a later close can retry.

## Regression evidence

Focused regressions use temporary stores, synthetic drivers/proxy transport, local child processes, and loopback HTTP. The Electron regression executes the actual window-close handler in a VM fixture; it does not launch Electron or verify the real GUI/window-event binding. No device or GUI acceptance is claimed. Parent lifecycle/network harnesses are independent and were not edited; unchanged parent harnesses were not rerun for this repair.

Validation completed by this repair worker: `npm run check`, `npm run build:ts`, `node --check electron/main.cjs`, `node --import ./scripts/test-env.mjs --test-timeout=10000 --test dist/tests/lifecycle-regressions.test.js dist/tests/sessions.test.js dist/tests/proxy-lease.test.js dist/tests/test-work.test.js dist/tests/service-lease.test.js dist/tests/network-proxy.test.js` (37 passed, 0 failed), and `git diff --check`. Parent acceptance remains pending; this evidence is not a claim that the full Vela goal is complete.
