# Executor shutdown acceptance

Current Codex GPT implemented and reviewed this change directly. No Pi, delegated agents, Git delivery or physical-device actions. The full Vela product goal remains incomplete.

## Reproduction and implementation

`host-lifecycle-before.log` under the parent workspace's `work/vela-enterprise-goal` records the pre-fix failure: a real child process exited, its cleanup callback threw, but `HostRunner.wait` resolved and the task could remain running. Source inspection also found SIGTERM-only cancellation and a start/close race.

`src/host-runner.ts` now owns a dedicated POSIX process group for each executor, waits for child close, escalates SIGTERM to SIGKILL after a graceful budget, and reports failure when exit still cannot be confirmed. Defaults: 4 s grace, 1 s exit confirmation, existing 3 min idle and 30 min task budgets. It does not release device sessions merely because a signal was sent. An exited executor's descendants holding inherited pipes are terminated within the same owned group. No global process-name kill is used.

Startup is tracked through completion; close/cancel during startup prevents a later child spawn. Closing rejects new starts and shares one pending shutdown. Failed finalization remains retryable through close; wait surfaces its error even after child exit. Task records carry executorCleanup status; cleanup failures block the task while preserving an existing failed verdict. Synchronous spawn errors and asynchronous ENOENT are recorded as blocked.

`src/service.ts` attempts cleanup for every owned session and reports aggregate failures rather than swallowing exceptions. Existing session/proxy cleanup retains its own device ownership on failure. Successfully ended sessions are checked without trying to cancel an already removed session.

Event handling now preserves UTF-8 across stream chunks and consumes a final JSON event without a newline. Archive failure triggers bounded termination and remains visible in the task result. The agent task prompt and model selection are unchanged.

## Source references

Read the following pinned local upstream source, not claimed as latest remote releases:

- mobilewright `0b59dc25a466ba8539e54be8b9478f1d6ab734e4`, `packages/driver-mobilecli/src/server.ts`: graceful termination followed by force termination after 3 s. Its timer resolves immediately after sending SIGKILL; Vela additionally waits for actual close confirmation.
- agent-device `16e07572ab28227563fd76ab062cb375c4b7e1db`, `src/daemon/session-teardown.ts` and `session-teardown-budget.ts`: isolated cleanup steps, aggregation of failures, and resource-specific shutdown budgets. Vela retains failed finalizers and existing device leases; it does not copy upstream session-deletion policy.

## Final validation and review

- `npm run check`, `npm run build:ts`, harness syntax and `git diff --check` passed.
- `host-lifecycle-final-tests.log`: 131 related tests passed, no skips. New real-child tests cover ignored SIGTERM, idle deadline, overall deadline despite progress, close during startup, split UTF-8, missing final newline, cleanup errors/retry, persisted completed/failed results, descendants holding output pipes, ENOENT, synchronous spawn failure and archive failure. Service cleanup verifies subsequent owned sessions are attempted after an earlier failure.
- Actual production HostRunner/Service/scoped-session/proxy path on emulator-5560: `host-shutdown/run-1790652388279/report.json`. The fixture child deliberately ignores SIGTERM. An active Android Demo capture session changed the emulator proxy and installed an ADB reverse mapping; cancellation confirmed SIGKILL, ended the session, rejected subsequent task-scoped device calls, restored the previous proxy and reverse state, and closed the service. Both before/after states: proxy `null`, reverse empty. Earlier successful proof `run-1790652268226` is retained.
- The acceptance harness (`scripts/test-host-shutdown.mjs`) confirms ro.kernel.qemu=1 before actions. Its shortened 100 ms grace is a fault-test setting, not the production default or a model-performance benchmark.
- Final review covered process ownership, startup/cancel/close ordering, event writes before finalization, error retention/retry, the service cleanup callback, mission/workflow wait consumers and session/proxy cleanup. Existing dirty changes and staging were preserved.

## Limits

The fixture replaces the model subprocess; this does not prove autonomous natural-language planning, model quality or Bilibili business assertions. The simulator uses the diagnostic Demo, not an advertising flow. Descendant termination is verified for the owned POSIX group; a deliberately detached escaping descendant is outside this proof. No Windows process-tree validation, installed Electron update or whole-product completion is claimed. Durable crash recovery and all remaining acceptance-ledger requirements stay open.
