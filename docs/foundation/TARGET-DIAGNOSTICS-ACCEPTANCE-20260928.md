# Target diagnostics and final-check evidence acceptance

Scope: current Codex GPT implementation and review; Android emulator-5560 only. No Pi, delegated coding, physical device operations, native APK replacement, commit or deployment. Full Vela product goal remains incomplete.

## Source-backed findings

The real Bilibili search roundtrip in `work/vela-enterprise-goal/natural-task/run-1790655279754` passed all four frozen checks in 250006 ms, including model analysis, planning and execution. Service/browser cleanup completed. This is one navigation case, not advertisement, network, Mock or broad accuracy acceptance.

The executor spent two wait budgets on the search-page Back image, then attempted two rejected direct taps before using system Back. Archived observation `obs_d3eed81b8dfa445b` proves the target `tv.danmaku.bili:id/iv_back_arrow` at [26,162,84,220] was covered by `tv.danmaku.bili:id/float_icon_id` at [0,63,174,237]. This was a valid pre-dispatch rejection, not a reason to remove occlusion checks. The old generic timeout did not expose this distinction.

Pinned upstream comparison: local mobilewright commit `0b59dc25a466ba8539e54be8b9478f1d6ab734e4`, `packages/mobilewright-core/src/locator.ts` and `poll.ts`. It retains the latest missing/hidden/disabled reason with the locator strategy; Vela adopts actionable diagnostics rather than only a generic timeout. This upstream revision also resolves a first match and can accept without stability when its deadline expires. Vela deliberately retains uniqueness, clipping/occlusion and deadline rejection. This inspection is of the pinned checkout, not a claim about the newest remote revision or performance superiority.

## Implementation and review

- `viewport.ts`: one geometry policy returns both the hit region and diagnostic reasons. `targetRect` delegates to it; existing drivers keep the same guarded hit area.
- `locator.ts`: typed pre-dispatch `TargetWaitError` records the final observation, selector, bounded candidate/blocker IDs, tree completeness and failure category. Missing target on a partial tree does not become an absence assertion. Cancellation is rechecked after an in-flight read returns.
- `sessions.ts`: batch pause preserves structured diagnostics in the reply and event archive. Previously completed steps remain counted; `dispatched:false` applies to the failed target resolution, not the whole batch.
- `host-runner.ts`: use known-step batches, consume post-action observations, inspect specific pause evidence, and avoid repeating an unchanged blocked selector. System Back remains a task-dependent supported action; raw coordinate taps do not bypass occlusion.
- Final semantic checks now use a fresh tree without screenshot alignment. A later screenshot-only context does not replace check evidence IDs or affect visual assertions; final visual checks still request their aligned image observation. Failed/missing checks and cleanup failure retain their prior verdict rules.

Parent review traced finalization -> judge -> observation archive -> cleanup, target geometry -> wait -> batch pause -> executor prompt, and inspected actual source changes. No model-generated DONE claim is used as a test oracle.

## Evidence

Evidence paths are relative to the parent workspace `work/vela-enterprise-goal/`.

- `check-observation/navigation-1790655228296/report.json`: three deterministic real Bilibili simulator roundtrips, 4215.73 / 3318.79 / 4080.01 ms, all nine checks passed and cleanup complete. Excludes model planning; uses a previously frozen suite and observed selectors.
- `target-diagnostics/archived-search-back.json`: independent archived-observation replay identifies the floating control as the blocker.
- `target-diagnostics/geometry-parity.json`: original versus revised geometry on 71 archived observations and 11740 targets, zero differing hit regions. This is replay evidence, not fresh device performance.
- `target-diagnostics/tests-final.log`: 61 tests passed, including occlusion/disabled/hidden/clipped/ambiguous distinctions, disappearing occluders, cancellation during reads, batch evidence, final-check/image separation and device/Wright boundaries.
- `target-diagnostics/build.log`, `check.log`: TypeScript build and type checks passed.
- Initial added test failed because JSON serialization omits undefined optional fields; fixed the optional-field representation and made fixture cleanup run in finally. The failure log is retained as `tests.log`.

Fresh model-assisted post-diagnostic acceptance `natural-task/run-1790655939289` passed in 220111 ms. Three checks passed, two batches took 1318 / 976 ms; no rejected action or paused batch occurred. Model analysis/plan phases took approximately 63 / 79 seconds. The changed plan selected three checks rather than four, so these two model runs are not identical-suite latency benchmarks. Service/browser cleanup completed and no page errors occurred.

Further source review found every stage reading the full contract catalog (about 41649 characters in archived MCP response envelopes). `contracts` / `vela_contracts` now accept validated unique `sections`; each selected value is byte-for-byte the same schema/data as the full catalog. Default full reads remain available. The runner asks for phase-relevant sections. Empty, duplicate and unknown selections are rejected. This changes context volume, not field/requirement validation or task authorization. `target-diagnostics/contracts-size.json` measures serialized JSON: full 36114 bytes, analysis 1978, suite 8886, action 4217 before the evidence-ID descriptions; `contracts-size-final.json` records the later 37114 / 2978 / 8886 / 4217 bytes before the role enum. Different envelope/UTF-8 measurements must not be conflated.

Final build/check and 96 related tests passed (`build-final.log`, `check-final.log`, `all-tests.log`). The tests include HTTP API equality for every section and invalid selections, task authorization, result integrity and executor lifecycle. Final-source trial `natural-task/run-1790656258375` failed honestly in analysis: the model passed a source topic ID into code evidenceIds and the old validator emitted a raw ENOENT. No device run occurred. The new section tool was actually used with `["analysis"]`; smaller context alone did not establish task success.

The evidence reference contract now explicitly distinguishes quoted source topics from owned code-read records. AnalysisSchema describes all evidenceIds fields, and Research.save returns an actionable type/reference error without inventing records, stripping invalid IDs, weakening task ownership, or changing verbatim requirement checks. Tests reject source/document IDs in each evidence location, nonexistent IDs and foreign-task evidence; quoted requirements with no code evidence and actual task-owned code IDs remain valid. The harness now records terminal UI and reports the task failure before checking for device screenshots that cannot exist when preparation failed.

After this repair, final build/check and 97 related tests passed (`all-tests-final.log`); source diff and script syntax checks passed. Trial `natural-task/run-1790656476908` then exposed a separate planning failure: the model froze `{text:"For You",role:"tab"}` despite no adapter emitting `tab`. Both search-input checks passed and the device returned to the homepage, but the unmatched final selector correctly remained inconclusive; the mission was blocked. The failed frozen plan is preserved and was not changed to obtain a pass.

All three native adapters derive their roles through `roles.ts`. The supported vocabulary is now exported there and constrains SelectorSchema, including ancestor scopes; Wright getByRole uses the same inferred type. Unknown roles are rejected when authoring the suite instead of after device execution. Native normalization is unchanged; unknown native classes still have no invented role. Planner guidance distinguishes business labels such as tab/card/banner from observed native semantics. A source-required exact text can be used without adding an unsupported native restriction. This does not prove that every supported-role selector is grounded; broader selector provenance remains to improve.

Final build/type/diff checks and 125 tests passed, now including iOS/Harmony adapter unit tests and unsupported-role rejection. These are not new iOS/Harmony simulator runs. An additional 37 SDK/CLI/MCP/runtime tests passed (`public-entry-tests.log`), using LocalDriver fixtures and owned local daemons, not physical devices. Trial `natural-task/run-1790656908341` completed in 330640 ms with a failed verdict. Navigation occurred, but the planner authored ui_text expected:true for For You. The flat schema accepted a Boolean whereas the text oracle compares strings; actual evidence contains For You. This is an invalid test-definition failure, not established App behavior failure. The archived trial remains unchanged.

CheckSchema now rejects supplied non-string text/foreground expectations, non-text operators for those kinds and non-boolean element-state expectations. Field descriptions state the exact scalar contract. The oracle also blocks malformed historical text definitions and empty text comparisons rather than falsely passing or reporting an App defect. Valid matching and mismatching strings retain their passed/failed outcomes. Tests cover each distinction.

A concurrently run HostRunner test stalled at its fixture readiness promise after its child had already exited. Only that owned test run was interrupted after process inspection; no product/model/device run was restarted due to a polling timeout. The test fixture now rejects readiness on child error/close instead of hanging forever. Production shutdown behavior was not weakened. Final rebuild/typechecks and 134 targeted tests passed (`all-tests-final.log`), plus the earlier 37 public-entry tests cover the unchanged device layer. The final model acceptance handle is in NEXT.md; completion remains unproven.

## Remaining limits

Model analysis/planning still use separate processes and several read-only roundtrips. This change does not prove reduced full-task latency. Android navigation timing does not prove iOS/Harmony performance. Harmony currently ignores the `tree:false` hint and may still read twice for an auxiliary screenshot; it does not substitute that context into semantic verdicts, but the extra work remains to fix and verify. Installed Electron still needs rebuilding and user-facing acceptance. All remaining full-product ledger gates stay active.
