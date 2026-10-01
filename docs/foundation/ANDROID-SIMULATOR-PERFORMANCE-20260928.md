# Android simulator performance baseline — 2026-09-28

## Scope and result

This is a **baseline only**. It is not a before/after comparison, contains no post-change run, and justifies no collector or driver optimization. The accepted run completed 20 alternating Vela Demo scroll gestures on **`emulator-5560` / `AndroidWorldAvd`** (Android 13, API 33). No physical device was selected or operated.

The harness was invoked as:

```sh
node scripts/accept-android-simulator.mjs baseline --device emulator-5560 --install
```

The initial run below installed the two verified APKs. After resolving a rejected, undispatched setup tap with a fresh dashboard observation, the accepted baseline was run without reinstalling:

```sh
node scripts/accept-android-simulator.mjs baseline --device emulator-5560
```

The harness requires an explicit `--device emulator-N`, and still checks `ro.kernel.qemu=1` and the exact `AndroidWorldAvd` identity. It uses the selected serial for ADB, runtime selection, and the exclusive lease label. The start precondition is the Vela Demo dashboard with “滚动诊断面板”; if it is not visible, navigate back to that screen **within Vela Demo only** and rerun. The harness does not guess how to leave an unexpected screen.

## APK provenance and settings

The harness verified APK bytes and source manifests before installation. The installed helper reported collector revision 14.

| APK | Package | SHA-256 |
| --- | --- | --- |
| Vela Run helper | `dev.mtest.helper` | `ca9b2c9e567d7df04fc90e5789ba4bc15b3a948185d19f72720b165355b39f3f` |
| Vela Demo | `dev.vela.demo` | `25f9df05d0faad369cae72d1dc88c4ba5b41d88c710670142c9f4a55e204520a` |

The accessibility service was already enabled. Before and after the accepted run, `accessibility_enabled` was `1` and `enabled_accessibility_services` was exactly `dev.mtest.helper/.TreeService`. The harness made no settings writes and did not append, replace, or restore service settings.

## Measurement protocol

The run used the existing harness and runtime unchanged: 20 alternating finger-up/content-forward and finger-down/content-backward swipes, at x=0.5, between y=0.78 and y=0.32, duration 300 ms. There was no action retry. A sample counted only when the runtime operation completed and was dispatched, the after-observation had no `treeError`, visible numbered-row evidence existed before and after, and row labels or bounds changed in the expected direction.

All 20 operations met those checks. The first forward sample changed visible labels from `0–8` to `8–16` (adding `9–16`, removing `0–7`, and moving row `8`); the next backward sample moved back from `8–16` to `1–8`. The full per-operation observations and deltas are retained in the evidence JSON.

### Timings

Percentiles below are from the 20 accepted samples, as calculated and stored by the harness.

| Measurement | p50 | p95 |
| --- | ---: | ---: |
| Whole runtime operation (`wholeOperationMs`) | 1,181.0 ms | 1,277.3 ms |
| Post-action device read (`postActionDeviceReadMs`) | 822 ms | 855 ms |
| Post-action runtime observe (`postActionRuntimeObserveMs`) | 825.6 ms | 856.1 ms |

These are baseline measurements, not evidence of improvement.

## Observation limitation

All 20 accepted after-observations had no `treeError`, and contained the row changes required by the harness, but all 20 reported `treeComplete: false` with scope `active-window-and-ime-with-occluders`. Thus this run demonstrates the measured visible-row movement and timing under the harness contract; it does **not** establish a complete accessibility hierarchy. The cause was not investigated or “fixed” in this baseline run, and the acceptance filter was not relaxed or altered.

## Preserved failures and recovery

Failed evidence was retained rather than overwritten:

- The parent-reviewed attempt targeting hardcoded `emulator-5554` stopped because that device was absent. Evidence: [`baseline-2026-09-28T184503-387Z.json`](../../../work/vela-enterprise-goal/android/baseline-2026-09-28T184503-387Z.json).
- The first focused `emulator-5560` run installed the verified APKs and reached the correct dashboard, but its initial tap was rejected as “Target moved or is ambiguous, disabled or hidden” (`dispatched: false`) while the newly launched screen’s bounds settled. It produced no gesture samples and left accessibility settings unchanged. Evidence: [`baseline-2026-09-28T185248-336Z.json`](../../../work/vela-enterprise-goal/android/baseline-2026-09-28T185248-336Z.json).
- The harness now takes one read-only runtime snapshot to establish a fresh start-page precondition before its single setup tap. The accepted run completed without any setup or measurement errors. Evidence: [`baseline-2026-09-28T185502-413Z.json`](../../../work/vela-enterprise-goal/android/baseline-2026-09-28T185502-413Z.json).

## Validation and changes

`node --check scripts/accept-android-simulator.mjs` and `git diff --check` passed. No production collector, driver, or build source was changed; no post-change optimization or before/after claim is made.
