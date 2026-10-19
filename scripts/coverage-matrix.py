#!/usr/bin/env python3
"""Render the pinned parent acceptance list into an honest source/check coverage ledger."""
from pathlib import Path
import json
ROOT=Path(__file__).resolve().parent.parent
source=ROOT/'docs/requirements.json'
if not source.is_file():raise SystemExit('Parent acceptance list required; do not invent completion evidence')
items=json.loads(source.read_text())['requirements']
entries={
'contracts':('contracts/schema.json; contracts/generate.py','deterministic generation check'),
'engine/store':('engine/internal/store/','WAL/FULL, CAS, idempotency and restart Go tests'),
'engine/api':('engine/internal/api/','API auth, encrypted idempotency cache and atomic snapshot checks'),
'engine/authz':('engine/internal/authz/','local client scopes, workspace MCP delegation and attempt worker boundaries'),
'engine/events':('engine/internal/store/; engine/internal/api/snapshot.go','same SQLite snapshot/asOf; SSE cursor; Rust fragmented UTF8 test'),
'authority':('engine/internal/authority/','race/failure/dedupe/uncertain/fence/attestation/owner tests; fake3 cancellation'),
'device/android':('device/android/; engine/internal/providers/android/','native helper and calibration APK; verify G1 against current build and physical receipts'),
'device/ios':('device/ios/; engine/internal/providers/ios/','XCTest Runner and calibration; verify G2/G6 against signed build and physical receipts'),
'device/harmony':('device/harmony/; engine/internal/providers/harmony/','official SDK main/test HAP; verify G3 against current build and physical receipts'),
'device/common':('engine/internal/providers/; engine/internal/lifecycle/; engine/internal/authority/preparation.go','durable preparation and pinned native identity; actual carrier and native health facts; no companion pairing'),
'worker':('worker/src/; engine/internal/workersup/','SDK/Flow/data/fixture/no-retry tests and actual Node smoke'),
'orchestrator':('engine/internal/orchestrator/','verdict/retry tests; parallel fake3 run and local cancel'),
'verdict':('engine/internal/orchestrator/verdict.go','truth table, retry and aggregation tests'),
'netplane':('engine/internal/netplane/','HTTP1/TLS/H2 switch/CAS/proto/unary/bounded capture integration tests'),
'evidence':('engine/internal/evidence/; engine/internal/authority/observe.go','raw encryption/audit/tamper/lease/retention; export and offline checks'),
'privacy':('engine/internal/privacy/','secret structural redaction, AES-GCM and mask sandwich tests'),
'model':('engine/internal/model/; engine/internal/orchestrator/explore.go','schema failure/retry/budget/egress tests; no live model account calls'),
'mcp':('engine/cmd/vilox/; engine/internal/authz/delegate.go','canonical schemas, narrow workspace delegation and policy checks'),
'desktop':('desktop/src/; desktop/src-tauri/','TS/Vite, offline/contrast tests, Rust and real browser checks'),
'fixtures':('fixtures/; device/android/fixture/; device/ios/Fixture/','3 platform clean fixture sources/builds; local backend/proto/CSV'),
'release':('packaging/; third_party/; scripts/prepare-node.py','matching App/DMG/runtime manifests and observed dependency notices; separate local installation and production signing receipts'),
'validation':('scripts/; engine/internal/; .checks/','actual local command receipts; physical and production gates separate')}
lines=['# 完整方案实施与验收映射','', '本文件由当前 66 项需求和源码映射生成，不能作为完成证明。当前主流程为连接设备→必要系统准备→观察/任务→停止/恢复→报告；额外手机状态配对、票据、审批和心跳已从目标合同删除，不兼容旧接口。源码、构建、本机模拟、真机与最终独立审核分别留证。','', '| ID | 义务 | 源码 | 检查与边界 |','|---|---|---|---|']
for item in items:
 files,checks=entries[item['area']]
 lines.append(f"| {item['id']} | {item['requirement']} | `{files}` | {checks} |")
lines += [
 '', '## 外部门 G1–G7', '',
 '- G1 Android：真实输入、日志、围栏、停止、崩溃、无线拔线/断网/重连和 boot 证据分别验证。',
 '- G2 iOS：真实 XCTest completion、日志、围栏、必要本地能力、无线与性能分别验证；无需独立状态 App 配对。',
 '- G3 Harmony：当前签名主/测试 HAP、UiTest 真实终止、本地主程序生命周期、无线与 reset 分别验证。',
 '- G4 网络：HTTP/TLS/H2/归属/CAS/Proto/gRPC；真实 App/LAN/平台代理与可选 Mock 分开验证，不能阻塞 UI-only 任务。',
 '- G5 桌面：任务主流程、实际断线 UI、浏览器/WKWebView、H264、离线、键盘与读屏分别验证。',
 '- G6 iOS 启动：实际官方工具、匹配签名产品图、启动与进程查询；不以模拟器构建替代真机。',
 '- G7 安全：本机 UDS/MCP/worker 边界、自动 bootstrap 和实际原生 mTLS、Keychain、证据加密脱敏与模型外发。没有额外 companion listener 或凭证。',
 '', '完整验收还须覆盖：三台未做额外配对即可 USB 观察/任务/报告；空闲拔线与断 Wi-Fi 的实测时间上界；枚举失败显示不确定；辅助 UI 退后台与原生 driver 死亡；双载体身份核验；派发前/派发中断线；已生效但回执丢失不重放；三台之一断线不干扰其余设备；Studio 重启和旧回调隔离；Mock 未开启不影响 UI 自动化。',
 '', '模拟设备不能生成真实能力通过记录；人审核对不能解除未知输入隔离。每项实际结论以本轮源码哈希、构建和运行收据为准。',
 '', '## 本机复核命令', '', '```sh',
 'python3 contracts/generate.py --check',
 'cd engine && go vet ./... && go test -race ./...',
 'cd ../worker && npm test',
 'cd ../desktop && npm run build && npm test', '```',
 '', '另有 smoke、三设备并发取消、原生构建和签名、真实断线及恢复、Rust 检查与发行包检查。准确状态以本轮收据为准，不以旧日志或测试数量替代最终实现验收。',
 '', '## 独立审核和发行', '',
 '当前 Codex 编写产品代码并先审查实际最终源码；父级审查通过后交给 Pi Opus 5.5 xhigh 全量审核，发现项修复后再审。设计讨论、局部文件审核或 worker 自审均不等于最终整体通过。',
 '', '真实安装、签名、账户写入和发行按已获得的具体授权执行。第三方来源与许可文本在内部保留实际依赖记录；个人本地主流程不增设额外许可审核操作，也不伪造法律清理结论。'
]
(ROOT/'docs/IMPLEMENTATION-MATRIX.md').write_text('\n'.join(lines)+'\n')
print('Mapped',len(items),'full-plan obligations; final acceptance not asserted')
