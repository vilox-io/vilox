# Full-source planning and continuous collection follow-up

## Full-source planning

The workbench now has a separate “全量设计” action. It examines every source topic in deterministic groups of 12 and saves each batch before continuing. Each topic must be declared covered, genuinely not applicable, or deferred with a reason. A batch can contain up to 24 cases; deferred functional requirements remain visible and are not counted as tested. Empty batches are allowed only with explicit non-covered classifications. This removes the single 24-case total cap without treating arbitrary large output as complete coverage.

Batches retain the original source hash, project and assigned topic identities. Cases/checks retain original source references and ancestry can still be read from the entire source. Aggregation rejects missing/foreign batches and namespaces local case IDs. Only the final combined suite appears as a selectable regression suite. Interrupted planning can continue from saved batches, with old scoped executors revoked. It never launches a phone session, creates Mock data, or turns planned requirements into a pass.

The task detail shows processed/total source counts, continuation for interrupted planning, and “已设计，未执行” with “尚未执行” case counts. Planning still needs model-supported source interpretation; this feature does not guarantee requirement quality or automatically resolve deferred business questions.

## Actual acceptance

- `npm test`: 194 passed, 1 skipped, 195 total. Added tests cover >24 aggregate cases, missing/foreign scope rejection, metadata-only batches, persisted continuation, old-task rejection, actual Service import/completion ownership and planned-vs-not-run reporting.
- Type checks, device-kit build, production web build, package creation and `git diff --check` passed.
- Actual original XMind partition: 474 topics -> 40 groups, 474 unique assigned IDs, last group 6. This is a partition check, not 474 completed model plans or executed business cases.
- Actual configured Codex entry point was invoked through the native candidate App, not a fake worker: `mission_f97609d4041e4973` in `/tmp/mtest-product-candidate-20260926`, analyze `task_d0b550ddcfa447bd`, plan `task_cbf95debdc2a4d06`. The clearly labelled product smoke input had 2 topics (test request and project constraint); both were processed and 1 source-backed case was saved. No device was assigned or operated. Final state is planned/inconclusive, zero passes.
- During native testing, an existing task-detail bug was reproduced: when both contract and selected item were absent, `undefined === undefined` selected `contract.case` and crashed rendering. Fixed with explicit object guards, plus a page-local error boundary. Also fixed resumed-task progress refresh and the incorrect classification of a designed-but-not-executed case as blocked.
- Final native package `releases/full-planning-reviewed-20260926/mac-arm64/MTest.app` was reopened against the same isolated workspace. Actual UI showed 2/2 processed, 1 尚未执行, 0 blocked, 0 passed. The candidate window was then closed. The user's existing workspace/App was not migrated.

## Android collector revision 3 — not yet device accepted

The helper now removes FLAG_INCLUDE_NOT_IMPORTANT_VIEWS and uses depth-first, uninterruptible platform prefetch on API 33+. Captures remain active-window-only, with explicit scope and existing freshness/action checks. Per-phase timings distinguish root, traversal, window metadata and final validation; health records the last failure phase. No cached/partial tree is promoted to a complete screen, and the 1500 ms freshness contract was not relaxed.

APK built successfully using Python 3.12. Installation was initiated on the same authorized Vivo, but Vivo's installation confirmation remained pending. Last readback showed installed hash did not yet match revision 3. The user was asked to confirm installation and accessibility on the phone; no reply was received during this acceptance pass. Thus no revision-3 speed/stability claim is made. The previous revision's continuous-swipe timeout remains an open device acceptance issue.

## Remaining scope

Full-source design is now available; actual 474-topic model generation, multi-device execution of that plan, remaining advertising recipe contracts, continuous-motion device acceptance and the complete product/UI redesign are not claimed complete. No Git commit or push was made.
