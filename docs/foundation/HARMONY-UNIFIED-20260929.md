# Harmony: one official path for phones and simulators

Vela exposes one `HarmonyDriver` for Harmony phones and simulators. Device discovery and transport use HDC; full layout, screenshots and input use the system UiTest commands. The standard SDK, CLI, MCP, desktop package and device package neither install nor require a Vela HAP. Bilibili cases, Mock rules, verdicts and reports stay on the Mac. Harmony has no Vela Run device app in this product path.

The earlier optional `harmonyControl: "testkit"` surface was removed. Its host and test HAP pair remains a research prototype, outside the product's device-session contract and native asset staging. A caller cannot choose a second Harmony control backend. `device.open` rejects an obsolete `harmonyControl` property and the CLI rejects `--harmony-control`. Do not silently switch backends after an uncertain action.

## Evidence behind the decision

On the connected Harmony phone running Bilibili, the official UiTest path captured a full tree in five samples of 1387–1533 ms; a Vela swipe took 2283 ms including its fresh pre-action tree. The signed TestKit probe queried one known Bilibili text in 128–188 ms after warm-up and swiped in 645 ms inside the HAP. Those timings measure different operations. The current public TestKit Driver does not provide a full-tree API, so the product TestKit prototype still calls UiTest for layout and screenshots. The signed physical product HAP pair, long sessions, dialogs, failure cleanup and real Bilibili cases have not passed acceptance.

On the simulator, one three-value Demo fill/tap/readback script took 35.89 seconds through UiTest CLI and 20.39 seconds through TestKit; another run took 34.34 and 20.30 seconds. Each step launched Vela CLI separately. These samples show a promising accelerator candidate, not a reliable end-to-end product speedup. Requiring two HAPs, signing and installation for every user would add cost without addressing the full-tree bottleneck. Reports are under `work/vela-enterprise-goal/harmony-input/` in the parent workspace. Physical evidence is `work/vela-enterprise-goal/harmony-physical-20260929/FASTPATH-RESULT.md`; the earlier simulator probe is `work/harmony-automation-audit/vela-runner-probe/RESULT-HAP-2026-09-29.md`.

## Product boundary and future gate

Keep the TestKit prototype isolated for measurement. Do not label its placeholder host page as a tester-facing app or put Bilibili cases inside the test HAP. If repeated signed-phone and simulator Bilibili workflows prove a sustained task-level gain without lower accuracy, uncertain action replay or extra manual setup, replace the implementation behind the same `HarmonyDriver` in a deliberate release. Do not expose two user-selectable modes. A device-side component can use the Vela Run name only when it becomes a supported installation with a meaningful status or permission surface; until then, Harmony installs no Vela-branded app.

Current limits: Harmony video and network capture are not implemented. Full-tree reads remain roughly 1.4–1.5 seconds in the measured phone sample; this is not enterprise-level speed acceptance. The next performance work is to measure end-to-end Bilibili tasks, avoid unnecessary full dumps without weakening fresh-target checks, and verify failure and cleanup behavior on simulators before repeating on signed phones.

## Product-path acceptance after the split

The Pura 90 simulator ran `scripts/test-harmony-input.mjs` through the public Vela CLI and the official UiTest path. It passed seven initial/input/readback/submission checkpoints with Unicode replacement and empty-text clearing, then closed its session and daemon. The report is `work/vela-enterprise-goal/harmony-input/run-1790717539574/report.json` in the parent workspace. This verifies the simulator Demo workflow, not Bilibili business cases.

The standard device package's `npm pack --dry-run` inventory has no TestKit bridge, experimental build directory, HAP or Harmony HAP asset. Native staging rejects the former HAP inclusion flag. The rebuilt Mac app passed the packaged asset and module checks plus its launch/navigation smoke test; the acceptance script rejects experimental source or bridge files inside `app.asar`. The main suite passed 504 of 507 checks, with three environment-dependent skips; the seven isolated TestKit protocol checks also passed. These checks do not establish production readiness for Harmony advertising flows or the full Vela product.


## Final simulator input efficiency and uncertainty repair

The standard official path now avoids clearing a native field proven empty and uses focus-only `uiInput text` when the reported UiTest version supports it. Older documented versions retain coordinate input selected before mutation; no failed input is replayed through another command. Missing native text remains unavailable, and post-focus/clear failures require recovery rather than claiming no dispatch. No HAP or second public backend was introduced.

Final public-CLI Demo input/clear/submission:7/7 checkpoints passed. Same-simulator ABBA driver trials: empty fill5112–5360ms before vs3498–3535ms after; nonempty replacement5257–5295ms before vs4542–4613ms after. Two samples per mode/condition, no CLI/model/reset time included. Broad latency, Bilibili and older-platform runtime acceptance remain pending. Current full unit suite527total/524pass/3environment skips, zero failures; final targeted Harmony/model output suite20/20. Exact reports, source decisions and package evidence are in [SIMULATOR-REACCEPTANCE-20260929.md](SIMULATOR-REACCEPTANCE-20260929.md).
