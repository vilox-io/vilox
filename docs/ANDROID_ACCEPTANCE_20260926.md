# Android delivery checkpoint

Scope: Android first. iOS and Harmony delivery and business acceptance are deferred.

## Actual device result

Vivo V2183A, Bilibili `tv.danmaku.bili`; run `session_a42b17213c3f4c92` in `/tmp/mtest-android-acceptance-20260926`.

Frozen case `feed88-display` passed:
- Feed rule `rule_b9406748ab054bcb` hit once.
- Current semantic observation contained `MTest天马88验收`.
- The injected advertisement marker was correlated to exactly one `show` and one `strict_show` event.
- Required Mock hit check passed.

This is only the display/exposure subset of the legacy 88-card case. It does not establish click, reservation, external launch, pixel similarity or full legacy report-field parity. No account mutation was performed. The final device observation was `obs_2587df33f05f4f29`; injected response evidence was `83afffea8505ff7f2f524521`.

Session finished. ADB readback afterward showed global HTTP proxy `:0` and an empty reverse-tunnel list. Session data and original fixtures were kept separate.

## Android-focused packaging

`npm run package:mac` no longer builds or embeds the iOS Runner. Its independent source/build command remains available for future work. Android helper build explicitly uses `python3.12` from PATH.

Built candidate: `releases/android-focus-20260926/mac-arm64/MTest.app`.

The package includes the network executable and Android helper APK/manifest. Packaging is unsigned for internal development. This turn verified package construction/resources, not a fresh native UI acceptance of this candidate. The device acceptance above used the isolated current-source service and the previously installed revision-3 helper; it is not evidence of installing the newly rebuilt APK.

## Checks and review

- TypeScript/backend and web type checks passed.
- Node tests: 213 total, 212 passed, 1 skipped (external context repository requirement).
- Go tests passed with the pinned local placement descriptor supplied.
- Full Mac packaging passed using Python 3.12.
- Reviewed packaging changes and resulting resources; `git diff --check` passed. No commit or push.

## Android completion boundaries

Do not turn the 17 catalog entries or offline fixture construction into passed business-scene counts. Still required: device acceptance across supported placements, matching schema availability for other PB contracts, click/lifecycle/report-field checks where specified, full imported-source coverage, and AndroidWorld measured results. Screenshot baselines cannot be invented; timing/audio assertions require appropriate observable evidence. This checkpoint is not a claim that all Android work is complete.
