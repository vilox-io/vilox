# Task completion acceptance

Current Codex GPT implemented and reviewed this change. No Pi, no subagents, no Git delivery. Device validation used only Android emulator-5560 (ro.kernel.qemu=1); no physical device was operated.

## Reproduced defects and changes

1. `host.complete` accepted a completed result with no frozen checkpoint and returned passed. It also ignored a failed child check if cached case/run verdicts were passed. Both failures were reproduced before the repair in `work/vela-enterprise-goal/task-completion-before.log` (paths in this document are relative to the parent workspace).
2. Completing a run with only runIds overwrote its selected scenarioIds with an empty output array. This destroyed task input identity used by queue verification. The separate failing reproduction is in `task-completion-matrix-before.log`.
3. `src/task-result.ts` now validates task ownership, device/platform, contract hash, target App, frozen case/check definitions, and scene binding before accepting completed results. It requires every frozen checkpoint and automatically generated required-Mock-hit check, allows repeated checkpoints while preserving failures, and aggregates child verdicts and incomplete cleanup. Partial blocked results remain reportable without inventing a pass. A failed setup with no results remains blocked and cannot provide case coverage.
4. `src/service.ts` validates against the execution package when present, keeps selected input scenes for run tasks, and rejects completion requests that attempt to change them. Existing coverage checks and scoped-tool authorization remain in place.

## Upstream source review

Inspected local mobilewright snapshot `0b59dc25a466ba8539e54be8b9478f1d6ab734e4`: `packages/mobilewright/src/observer-reporter.ts` forwards Playwright result status, errors, and steps; observer notifications do not adjudicate a test. `e2e/src/conformance/specs/assertions-missing.spec.ts` tests normal assertion failure for absent value targets. This supports keeping execution/result authority separate from an agent's completion message. No claim that this snapshot is the newest remote release; no upstream runtime dependency was added.

## Final validation

- TypeScript/web check and TS/package build passed; `git diff --check` and harness syntax check passed.
- 106 related tests passed, no skips: task completion, server, sessions, execution packages, queue, workflows, work state, test work, intelligence, planning and task scope. Logs: `task-completion-final-tests.log`, `task-completion-check.log`, `task-completion-build.log`.
- Real production scoped APIs on an Android simulator: `task-completion/run-1790651634885/report.json`. Two fresh controlled Demo runs clicked the diagnostic entry and test button, then waited for the destination text. Correct expected text passed; intentionally absent text failed; task completion correctly aggregated to failed. Both runs recorded cleanup complete; service close succeeded. Positive screenshot was manually inspected and shows 点击成功.
- Harness: `scripts/test-task-completion.mjs emulator-5560`. It replaces only the model process with a controlled fixture executor, uses production session/check/completion methods, and explicitly verifies the emulator before action. It does not assert autonomous planning or Bilibili business behavior.
- Earlier harness failures retained: `run-1790651487261` used the wrong batch parameter; `run-1790651514662` assumed a fresh Demo entry while launch reused the current screen. Corrected the harness to use `steps` and an explicit frozen restart policy required by this controlled fixture. No blanket restart policy was added to the product.

## Review and remaining limits

Reviewed the final service integration and new validator against session contract creation/finalization, automatic required-hit checks, task scope, execution-package verification, mission consumers, and queue task identity. Existing dirty work was preserved. This is a bounded acceptance of completion integrity, not a full-product completion claim.

Still pending: actual model goal-to-plan-to-Mock-to-device execution, complete desktop UI result presentation, Bilibili advertising exposure/click oracles across placements, broader platform/device endurance and release acceptance. Existing installed desktop package is not updated by this change.
