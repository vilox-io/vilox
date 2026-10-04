---
name: vela-verify
description: 使用 Vela 在明确选择的 Android、iOS 或 HarmonyOS 设备上执行哔哩哔哩移动验证，保留包、设备、动作、网络与判定证据。
---

# Vela verification

Use the current coding conversation and the installed Vela CLI or MCP. Vela is a
Bilibili verification product. Source repair, Git delivery, account actions,
signing, and publishing retain their own authorization boundaries.

## Workflow

1. Read the exact project, App ID, platform, package identity, selected device,
   requirement sources, TestPlan, and optional Scenario.
2. Use `vela doctor` / `vela_doctor` and `vela devices` / `vela_devices` to
   establish current readiness. Never substitute a simulator for a requested
   physical device or another platform for a missing Driver.
3. Freeze `TestRequest → TestPlan` before actions. Explicit cases run without a
   model; prose planning requires the project’s configured ModelProvider.
4. Execute through `vela run` / `vela_run`. A Scenario requires explicit case
   bindings and Android network capture.
5. Keep every failed, blocked, inconclusive, and cleanup result. An unknown action
   outcome stops the case and is never replayed.
6. Read the resulting `TestReport` and `EvidenceBundle`. State separately what
   was statically checked, built, installed, run on a device, captured on the
   network, and accepted by a business oracle.

Run the owned offline Vela Demo first to verify each platform Driver. Demo success
does not prove Bilibili behavior. Real Bilibili acceptance uses the supplied build
on the same declared platform and device. Android currently supports network/Mock;
iOS and Harmony network checks remain unsupported and must stay inconclusive.

A package install, App launch, action receipt, Mock hit, screenshot change, empty
log, or successful HTTP response is evidence only. None of these alone is a
business pass.
