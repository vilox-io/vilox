# Harmony r14 bounded acceptance evidence

> Historical acceptance evidence from 2026-10-21. The original run, result and
> evidence files are preserved below, but terms such as seal, fence, hold,
> closure and epoch describe removed defensive mechanisms and do not represent
> the current product. Current architecture and usage are documented in the
> [root README](../../README.md).

Run `run_df9084757815d7cf1cc3ac41e5bef2e1` is **undetermined**. Of 13 applicable original cases, 4 passed, 4 text cases ended with known native errors, 1 swipe remains unknown, and 4 did not start. No expectations, retries, timeouts, source code, or contracts were edited. No freeze occurred.

The collected definition is `c693410dd5df79c53450d3325a750c13c23a9cb27bc9987e1df7e54658aaca92`, snapshot `b39bab3e79211debdb6ce5bcd358df11d8744348d9d407ac493660453e54e342`. Its manifest is deeply equal to r13 definition `fe80265e2fb3f4ccef5a0f283e1b814fdfeae82c9e518d5a192a2487a8a38745`. Only the author run target paths were changed to r14; generated frozen artifact hashes consequently describe the actual r14 packages. The original 43 applicable required assertions remain: 12 passed, 20 were recorded not_run in started attempts, and 11 belong to cases never started.

## Binding

Only device `device_89d4e33df1f2fc43e3c8286943c4d275`, official VM `Vilox Final 20261021`, UUID `034ca51d-47ff-48e1-8e40-3264fdaa07fe`, HDC `127.0.0.1:13582` was operated. Hardware identity is in scope.json. Engine PID66027 was not restarted. Runtime package source is `c40ac0af6b52e2f333691e73e0c0e7329327b2e7c4d895050817b658d7cbff31`; the later source-check snapshot is a different artifact and is not runtime acceptance.

[10-source-and-material.json](10-source-and-material.json) binds exact CLI, HAP, demo, schema and author files. Main HAP SHA256 `5eb7010fc8bcb87fa3914940aff4036c26b643a49d4b6de6ee657b0086ff6acd`; test HAP `4cec6cf8949e00fc8a07f18e6fcb6fb072f5dca720c9a079d7e26ab8aca37cf4`; demo HAP `704491c436b199272dff226733a5a23965a717ddce96197c4728a47144c8c254`. Preparation `prepare_08a12880ece539ef257897fdfed445f1` initially completed with real native/control ready.

## Original case outcomes

| Case | Actual result |
|---|---|
| 输入、提交并读取结果 | NATIVE_INPUT_ERROR |
| 计数器可交互 | pass |
| 输入可替换和清空 | NATIVE_INPUT_ERROR |
| 列表末项可滚动定位 | pass |
| 嵌套双列列表按作用域滚动且互不干扰 | pass |
| 弹窗确认后回读结果与底层页面状态 | pass |
| 输入按键和 Locator 读取 | NATIVE_INPUT_ERROR |
| 鸿蒙键盘状态与收起 | NATIVE_INPUT_ERROR |
| 横向容器可往返定位 | INPUT_UNCERTAIN |
| 拖动绑定源与目标元素 | not started |
| 勾选设置可重复执行且原生状态准确 | not started |
| 后台切回保留 App 状态 | not started |
| 输入保留占位文本同值、完整长值和追加语义 | not started |

[67-acceptance-summary.json](67-acceptance-summary.json) enumerates all case IDs, original assertion obligations, actual checks and input IDs. [32-final-report.json](32-final-report.json) retains all actual inputs and cleanup rows. Of 46 native inputs, 41 settled_ok, 4 settled_error, 1 unknown_maybe_dispatched.

## Unknown input and cleanup

Input `cbbd9d30-2dd2-452b-adea-4b18edc73aa1` is the original swipe from `[962.8,1774]` to `[293.20000000000005,1774]`, payload hash `cc28cc930e885ea9d641c4fc20f886c28af79f92e09e5a0105823ccb96767e81`, old provider `3e20ba16-094b-48cf-bfdd-a07f1ea9e6df`, journal `1f8236a6-b578-464c-ae89-81abbd9c7e26`, epoch1. No terminal receipt was fabricated, no replay occurred, and no further input was dispatched after canonical INPUT_UNCERTAIN. Its entire canonical JSON in 33, 46 and 56 is equal.

At seal, the run producer had real closure proof `producer_closed_cb7a82d2749ceccbe52038c8871e6909`; its device hold remained unresolved. Recovery later closed the old preparation resources, but has not created a runtime boundary/release proof or a new preparation. Current device remains fenced with old hold and active unknown; pinned control is offline. The sealed run report remains the original undetermined result.

## Authorized canonical recovery

Intent `runtime_recovery_7821a144aac7ff6c0bd92408c6a3e062`, round `runtime_round_b44659b37263aee50329cb443659e627` captured a trusted live host tuple before shutdown. Only the explicitly user-approved VM was stopped and started, through canonical Human CLI with actual PTY YES; no tool-level manual stop/start/kill, wipe, new VM or old-device actions occurred.

The first recover call actually stopped the VM but immediately returned RUNTIME_RECOVERY_SHUTDOWN_UNCONFIRMED. Canonical plan52 confirmed shutdown_dispatching; the authorized same-intent Inspect-only branch then returned shutdown_confirmed/ready in53 without repeating stop. The next canonical call dispatched one coldboot and reached boot_confirmed, then returned HARMONY_BOOT_IDENTITY_UNCONFIRMED. Ledger68 records each exact response and dispatch boundary.

Before: host boot `2E6619CF-8D42-47DC-9EC5-C1B6C478195D`, PID6887, process birth `1792583477.488034`. After: same host boot/VM UUID/path/port, PID2481, birth `1792585646.827319`. The old identity/input/hold snapshots are unchanged. Canonical plan55 retains this real new host identity at boot_confirmed/needs_attention.

Direct read-only official HDC evidence63 says `/proc/sys/kernel/random/boot_id: Permission denied`. HDC exit0 does not make that error text a boot nonce. `confirmRuntimeBoundary` requires VerifyRuntimePublication, which calls the hardware-verified Boot reader before generating the boundary proof and preparing the new binding. This correctly blocks unsupported proof; it does not mean that boot never occurred. The original capability already reported boot.identity unsupported.

Smallest future repair: preflight the required Harmony publication/boot-identity capability before admitting a destructive runtime recovery. Completing recovery on stock images that deny this read needs an approved trusted source or a separately reviewed publication contract; do not invent a nonce, reuse an old PID/birth tuple, treat a new provider UUID as old-producer closure, or remove this proof gate during acceptance. No such product change was made here.

## Text / focus / IME evidence

The four type receipts are device-journal native_settled_error / text_input_precondition_failed with activeContact=false. Their captured target is editable, enabled, visible, id vilox-input, class TextInput, empty text, focused=false. The 8 saved tree frames are before type dispatch; there is no persisted post-click failure frame. Evidence64 preserves the exact targets and hashes from the sealed share archive.

Source65 proves the reviewed NativeExecutor, NativeUiTest and Journal bytes equal the packaged r14 templates. Relative to the preceding launch terminal seq, type terminal seq deltas are 6,4,6,4. With serial ownership and unchanged epoch, admit+finish consume two transitions and each completed text step consumes two. This supports the inference that the first/third inputs completed click and Ctrl+A, and the second/fourth completed click; all failed a later pure precondition before DEL or Driver.inputText insertion. This is an inference from journal accounting, not a persisted per-step failure reason.

The guard combines target identity, enabled/editable state, text/bounds agreement, focus, app, viewport, rotation and epoch reads. Its terminal basis discards the precise failed branch/API exception. The current evidence therefore cannot separate focus loss, changing IME/window/layout, or UiTest read failure. No SDK insertion failure is demonstrated.

Read-only WindowManager evidence37 (after the run, before recovery) showed demo focused and IME/panel/dialog windows at ZOrd -1. Hilog43 starts later than the first text failure; privacyStatementPage router registration does not establish visible Celia consent. No privacy agreement was accepted. Query40 was rejected by hilog itself; it is retained as a failed read and is not treated as evidence of absence. The first screenshot and tree are retained in24; sealed original screenshots/trees are all in35.

The next bounded diagnostic should preserve the exact text guard stage/API error plus the same-target post-click focus/window/viewport facts before considering a code repair. Recovery must first establish its real release and fresh binding. This task did not broaden into a new input run or product instrumentation.

## Evidence integrity and limits

Share archive35 contains 156 masked evidence objects (78 trees +78 screenshots) and report metadata. SHA256 `1f41aad9ab5cbdf34f21634db3b632ab9ce5154f7fcfb69520f6b3f7e6861312`. Verification44 checked archive entry hashes/CRC, masked share profile, the exact collected definition and sealed payload manifest hash `685b3c00dece6b06daf7c978a669d23a8dbe5977aa3efb010ee974db45a5508b`. Evidence issues in the sealed report are empty.

All evidence file sizes and SHA256 values are in evidence-index.json. Nonempty JSON documents were parsed, identity/config assertions were checked, material hashes were rechecked and scoped diff whitespace was checked. No new SDK build, Engine restart, source edit, commit, replay or full rerun was performed. Acceptance remains incomplete and parent independent review is pending.

Source anchors (their equality to frozen r14 is recorded in65/66):

- `device/harmony/entry/src/main/ets/native/NativeExecutor.ets:182` guard; `:215` classification/step; `:248` ordered text path.
- `device/harmony/entry/src/main/ets/native/Journal.ets:150` dispatch and `:160` progress; `:169` finish.
- `engine/internal/authority/runtime_recovery.go:167` existing-plan read; `:347` Inspect-only reconciliation; `:426` canonical next boot stage.
- `engine/internal/authority/runtime_recovery_preparation.go:275` publication gate before boundary proof.
- `engine/internal/providers/harmony/runtime_recovery.go:501` publication barrier and `engine/internal/providers/harmony/discovery.go:122` hardware-verified kernel nonce read.
