# Verified replay acceptance — 2026-09-28

Current Codex only; simulator emulator-5560 guarded by qemu=1. No physical device operation, commit, package installation or proxy configuration.

## Observed result
The actual scoped-MCP model acceptance run natural-task/run-1790657935695 passed in 259875.54 ms and closed its service. This is navigation only, not an advertisement acceptance or speed benchmark.

New scripts/test-verified-replay.mjs copies a completed source store, records a replay through public Service calls and requires fresh passed checks and complete cleanup. It does not rewrite source evidence or call a model. The original input is natural-task/run-1790655939289.

First real replay FAILED acceptance: verified-replay/run-1790658330101/report.json. Duration 9715.80 ms, cancelled/blocked, cleanup complete. Both search input checks passed with fresh observations. After one system back, the search controls remained present throughout the 8-second wait; home For You never appeared. Final home check correctly remained blocked. Do not claim a fast successful replay.

The stored path flattened two original batches into one sequence and contains only one back action. It preserves semantic selectors and check IDs, but not a verified page/keyboard precondition for that back action. Current evidence does not distinguish keyboard dismissal, transition timing or a stale tree conclusively. Tree scope is active-window-and-ime-with-occluders, treeComplete=false, no treeError. Do not diagnose keyboard from speculation or auto-repeat back to hide the failure.

## Review and next work
Reviewed recordReplay/runReplay, frozen execution verification and service invocation. No product behavior was changed in this continuation; only an acceptance harness added. git diff --check passed. Existing scoped-tool code was inspected, but full final review remains pending.

Next: compare original versus replay pre/post-back raw window/IME trees and image evidence, then design explicit state guards and a safe replan handoff. Preserve replay failure; do not change original frozen checks or add arbitrary sleeps. Remaining full-product acceptance gates remain open.

## Follow-up: structured interruption and state evidence

Compared archived raw windows: original pre-back observation obs_5b4b436843bc40d6 included a type-2 IME window; replay pre-back obs_6aa58b67b631490d did not. Replay post-back root geometry changed from x=0 to x=80 before later observations, indicating a transition. These differences prove non-equivalent preconditions, not the sole cause of failure.

Read pinned mobilewright 0b59dc25a466ba8539e54be8b9478f1d6ab734e4 packages/mobilewright-core/src/locator.ts resolveActionable. It samples enabled/visible bounds across polls; its deadline branch can accept without stability. Do not copy that deadline relaxation. Locator stability alone is not a page/keyboard precondition.

Production change: runReplay now writes replay_paused with source replay/run IDs, absolute completed-step count, total steps, original reason, failed-resolution diagnostic and current observation ID before cleanup. A failure in batch two cannot reset the cursor to zero. This adds evidence only, not automatic continuation or permission to repeat an uncertain action.

TypeScript build and 3 replay tests passed, including a second-batch failure after 13 completed steps with exactly two batch calls, one cancel and no finish/retry. Final diff reviewed with frozen-package verification, HostSessions.batch and cleanup paths. Syntax and git diff --check passed.

Actual simulator rerun verified diagnostic output: verified-replay/run-1790658584511/report.json. Blocked in 3715 ms before any action because the simulator remained on search and the frozen case requested reuse; initial home selector was absent. replay_paused reports completedSteps=0, TARGET_NOT_READY, dispatched=false and fresh observation ID. Cleanup complete. This is a negative acceptance result, not a performance success. The preceding failed run intentionally did not reset the App; replay must establish explicit start-state conditions and hand off safely when absent, rather than silently cold-start every case.

Remaining: start-state preparation, transition-aware replay, safe replan handoff and successful repeated real navigation are NOT complete.

## Workbench handoff reservation fix

Source inspection found replay.run checked the execution queue but was absent from Service.call's workbench handoff reservation guard. Added it to the same guard used by session.case and mission.replay. Test supplies a reserved-device boundary and verifies rejection before session creation, with no replay artifacts. This is a service contract test, not a multi-device runtime acceptance.

Final changed routing and TestWorks.reserve/release reviewed. TypeScript build, 10 replay/work tests, and git diff --check passed. Evidence: verified-replay/reservation-build.log and reservation-tests.log. No simulator or physical-device operation needed for this boundary repair. Full replay state preparation and desktop user journeys remain incomplete.

## Shared prerequisite enforcement

Moved the existing unresolved/preconditions rejection from Service session.case to HostSessions.create, before driver construction, locks, run artifacts or network setup. This retains ordinary case behavior and covers direct replay/version-run callers that previously bypassed the service-only check. It does not interpret free text or claim to prepare a starting page.

Reviewed the actual create call sites, runReplay and service error retention. Build and 18 session/replay tests passed, including both prerequisite fields rejecting with zero driver creation and no runs published. git diff --check passed. Logs: verified-replay/prerequisites-build.log, prerequisites-tests.log. No device operation this continuation. Start-page preparation and transition-aware replay remain open.

## Fast regression outcome semantics

VersionRuns previously marked a returned cancelled/blocked replay as a completed child mission, with the original startup summary. Added replayOutcome and wired it to the normal fast-path result aggregation: all terminal tested cases can complete, incomplete/blocked cases produce blocked, explicit user cancellation remains cancelled, and any known failed verdict is retained. Zero expected executions cannot pass. A normal completed assertion failure remains completed/failed rather than an execution blocker. No run history was rewritten.

Final diff and compareMissionRuns examined: missing case/check evidence remains inconclusive. Build, 7 replay/reference tests, and diff check passed; logs outcome-build.log and outcome-tests.log. This is result-contract validation; no new rendered desktop or simulator success claim.

## Safe initial-state planner handoff

VersionRuns can now hand off its first fast replay to the existing frozen Missions.replay exactly once when: cancelled/blocked run, cleanup complete, exactly one replay_paused event at absolute step zero, TARGET_NOT_READY with dispatched=false, and no action/intention/error event. Any previous action, unknown dispatch, incomplete cleanup, later replay or cancellation keeps the conservative stop. Frozen cases, scenario data, source verification and account permissions remain in Missions.replay. It does not recursively retry a fast path.

Build and 7 tests passed, including real VersionRuns orchestration with stubbed sessions/model boundary: one blocked untouched run produces exactly one frozen-mission handoff and preserves incomplete evidence. Historical actual device reports classify first failure as ineligible and zero-action second failure as eligible. Final code reviewed against Missions.replay and version result comparison. Actual model+Android simulator acceptance now running via scripts/test-replay-handoff.mjs, session 95056, replay-handoff/run-1790659166639; do not claim success until its report is terminal.

Actual handoff run terminated (session 95056): 75488.58 ms, backend closed. Initial fast path blocked, then actual Codex task independently returned from search to homepage, executed the unchanged 3-check case and passed all checks. The full harness remains FAILED because version comparison is not_comparable: both reference and candidate runtimeContext have font="null" and locale="". Values are identical but incomplete, so rejecting comparability is correct. Do not overwrite old reports or weaken the comparison. Next inspect Android runtimeContext producers and obtain effective values from authoritative device configuration; new evidence must then be generated. Report: replay-handoff/run-1790659166639/report.json.

## Effective Android environment collection

AndroidDriver.runtimeContext now obtains font and ordered locales from WindowManager mGlobalConfiguration, instead of optional settings overrides/persist.sys.locale. Missing/failed outputs remain null, including literal null from other shell commands; no default values are invented. The existing display/density/theme/system evidence remains unchanged.

Build and 8 targeted environment/comparison tests passed. Actual API33 emulator read: font 1.0, locale en_US; five read commands total, 29.40 ms in this one sample (not a latency benchmark). Controlled simulator font change to 1.2 was observed and effective font returned to 1.0. First cleanup delete was normalized by Android to explicit 1.0, causing the exact-override restoration assertion to fail; this report is retained. A second delete and independent read restored the original absent override (null), while effective configuration stayed 1.0/en_US. Evidence context-simulator.json, context-font-restore.json, context-restoration-readback.json. No physical devices operated.

Reviewed final runtimeContext diff and comparison consumers; git diff --check passed. Historical reports remain unchanged/incomparable; new full reference/candidate runs are still required. Per-App locale overrides are not represented by global system locale and remain a comparability limitation to investigate.

## App locale follow-up in progress

Read-only emulator command cmd locale get-app-locales tv.danmaku.bili returned [en], differing from system en_US. cmd locale help confirms per-App query and current-user behavior. Pinned mobilecli 03be42d41fb8173203498222f24325073fcdf04a devices/android.go LaunchApp uses the corresponding set-app-locales option; no claim this upstream collects environment evidence. Added optional target App argument to runtimeContext and per-App override field plus source tests, but deliberately did not rebuild while acceptance session 91588 uses shared dist. Source edits are pending build/test/review. Natural-task run-1790659509581 remains live, slow analyze stage; no result claim.

App locale follow-up is now built and reviewed: session 91588 ended successfully, natural-task/run-1790659509581 passed at ~353729 ms and closed normally (this run used only system environment changes). Then session 96575 built the App-aware driver/session changes; 21 runtime-context/session/checkpoint tests passed. Independent simulator query after build confirms system locale en_US, App override en, font 1.0; no locale mutation. Evidence app-locale-build.log, app-locale-tests.log, app-locale-simulator.json. Unknown/unsupported locale-manager output remains null. New full reference/candidate runs with App-locale evidence still pending. No historical evidence upgraded.

## Fresh frozen comparison completed

Session 91668 terminal0: frozen-comparison/run-1790659980554/report.json passed; two actual model runs reused the same frozen case without analysis/planning, 61877.95 ms and 68856.25 ms, total130811.23ms. Both current contracts include system and App locale, all fresh checks passed and cleanup complete. Comparison returned passed. No version install, Mock or ad-flow acceptance implied.

Coverage caveat found during final review: the newly generated source suite contains only check_search_input_editable and check_for_you_visible. It omitted a separate visible-input assertion despite the original request. Current oracle editable reads the editable property and does not imply visibility. Thus this proves comparison of those two frozen checks, not complete natural-language requirement coverage. Do not rewrite the successful reports; strengthen future acceptance and planning coverage.

Independent packaging hygiene: electron-builder output now release/desktop; package checker defaults there, supports explicit App path and VELA_DESKTOP_PACKAGE_REPORT, creates report directory; README updated. Reviewed targeted diff, YAML parsing, JS syntax and diff check passed. No new package built; old artifacts untouched.

## Independent navigation requirement coverage

Added scripts/navigation-coverage.mjs and wired it into test-natural-task before accepting a green work verdict. The acceptance checks distinct visible-input, editable-input and returned-home assertions. Existing supported semantic home forms (visible element or exact requested UI text) are accepted. Offline audit of two actual frozen suites accepts the complete older three-check suite and identifies only missing input visibility in run-1790659509581. No old report was edited. Evidence coverage-audit.json.

Analysis contract describes one independently falsifiable outcome per requirement, and planner instructions prohibit substituting editable/enabled/visible/clickable for each other. These instructions improve generation but do not prove arbitrary NLP coverage; the new detector is explicitly for this known acceptance request, not a production general-purpose coverage oracle. Build, 13 host/research tests, JS syntax and diff check passed. No new model generation run performed for this prompt change yet. Reviewed final changes against recorded checks and current oracle semantics.

## Product requirement/check mapping

New plans with an analysis now require suite.requirementCoverage for every specified analysis requirement (batch plans limit to their assigned source topics). Each row either names real case/check pairs with matching source topic or records a deferred reason with no checks. Unknown/missing/duplicate references and empty covered rows are rejected before persistence. Deferred rows become mission gaps in ordinary and full planning. Batch combination renames check-reference case IDs; subset execution/replay converts omitted covered references to explicit deferrals rather than dangling pointers. Legacy source documents/suites are not rewritten.

New source: src/requirement-coverage.ts; integration contracts/service/planning/missions and planner instructions. Final build, 28 requirement/planning/task-completion tests and diff check passed (requirement-map logs). Final producer/consumer review included plan import, merged batches, executable subsets, frozen replay and gap reporting. First test command had an unmatched mission test glob and executed no tests; corrected command results above are authoritative. No model acceptance yet for this schema extension.

Limit: this proves structural traceability and visible omissions, not semantic entailment of arbitrary natural-language requirements. A model could still cite an inadequate check; independent scenario assertions/review remain necessary. Full product acceptance remains open.

## Actual analyzed-coverage acceptance and replay gap inheritance

Session89230 completed0: natural-task/run-1790660629680 passed at374670.25ms, requirementCoverage searchInputVisible/searchInputEditable/returnedHome all true, 6 frozen checks passed, pageErrors empty, backend closed. Completed-work screenshot visually inspected: actual homepage evidence and final result displayed. Model generated three visual checks; this acceptance does not prove fast execution. Occluded Back was rejected, then system Back used; summary also records a later device-tree timeout recovered by observation, not blind action retry.

Final source repair: frozen Missions.replay inherits original gaps and merges deferred requirement rows; even green executed checks stay partial/inconclusive when requirements remain unmet. The data-ready subset also projects requirement references, avoiding covered links to omitted cases. Added actual Missions orchestration regression with stubbed executor proving green subtask cannot erase missing requirements. Session94582 build and29tests passed; diff checked. No new model run for this gap-inheritance-only repair.

Remaining product observations from screenshot: overview count uses a case count under a checks label; visual rationale/actual output still exposes English/raw structure. These are usability gaps, not accepted polish. Full goal remains incomplete.

## Desktop result filtering acceptance

WorkChecks now labels case/scenario rows 测试项 instead of 全部检查. Unfinished filter and count both include blocked/inconclusive/not_run/running, exclude completed failed rows. Selected detail resolves only within filtered rows; empty filters show a message rather than an unrelated prior result. Existing backend verdicts untouched.

Reviewed MissionReview ItemState/count producer and final component changes. npm check, web build, diff check passed. New scripts/test-result-filters.mjs rendered real React component through Vite/headless Chrome with controlled passed/failed/blocked/running rows. Failed/unfinished/passed switches, counts and detail selection all passed, no pageerrors, owned browser/server/temp fixture cleaned. First harness selector matched both case and empty-evidence headings; corrected to case-heading, original error log retained. Logs result-ui-check/build/interaction. No physical or simulator operations; no installed Electron update claim.

## Requirement mapping in result UI

MissionReview now exposes saved requirementCoverage and WorkChecks renders specified analysis requirements, expected text, mapped case/check descriptions, deferred reasons and absent mappings. Wording distinguishes design coverage from execution success; no new verdict is inferred from mapping. Historical records remain unchanged.

Reviewed review contract/producer and UI consumer. npm check, TS/web builds and diff check pass. Real React/Vite/Chrome test covers mapped/deferred/missing rows alongside result filters, no pageerrors. Read-only actual archived mission review returns all six mapping rows. Logs coverage-ui-check/build/web/interaction. No device operation, installed Electron update or full-product completion claimed.
