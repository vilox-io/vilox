# 完整方案实施与验收映射

本文件由当前方案场景和能力映射维护，不能单独作为完成证明。当前主流程为 Codex/ViloxWright（实现包 `@vilox/wright`）验证请求→Engine 生命周期→Worker→原生 Device Provider/Network→证据报告；额外手机状态配对、票据、审批和心跳已从目标合同删除。`@vilox/wright` 是唯一作者与智能测试 API；Go Engine/原生 Device 是唯一设备权威，Worker 是其内部 attempt 载体，不再另设第二个公共作者包。源码、构建、本机模拟、真机与最终独立审核分别留证。

| ID | 义务 | 源码 | 检查与边界 |
|---|---|---|---|
| WR01 | `@vilox/wright` 是唯一公共智能测试 API；Codex 默认通过 `verification.*`/MCP 调用，TS/Flow 仅作为同一运行时的可选作者入口 | `worker/src/index.ts; worker/src/runner.ts; engine/internal/orchestrator/verification.go` | Worker 只提供内部 attempt 运行物料，不建立第二个公共作者包 |
| WR02 | Wright Locator/auto-wait/expect/探索/回放/报告能力由 Worker 与 Engine 分层实现 | `worker/src/index.ts (Locator/expect/fixture); engine/internal/orchestrator/explore.go; engine/internal/orchestrator/results.go; desktop/src/features/` | 设备准入、探索预算、报告封存不由作者代码绕过 |
| WR03 | 三端 Driver、lease、observation、unknown settlement、cleanup 由 Go Authority/Provider 与 `device/` 原生程序共同提供 | `engine/internal/authority/; engine/internal/providers/; device/android/; device/ios/; device/harmony/` | Worker 只持有 attempt token，不创建第二份设备租约或输入日志 |
| WR04 | B 站/搜索样本以项目 fixture、MockSet、descriptor 与 oracle 资产存在，不进入通用 Engine | `fixtures/cases/; fixtures/proto/; outputs/vilox-complete-plan-20261019-6hpazt98/search-migration-inventory.json` | 业务适配按项目资产增量演进，不复制历史 Python harness |
| WR05 | RunCoordinator/CaseExecutor/RuntimeBinding 语义映射到 Go orchestrator + Worker + Authority/Netplane | `engine/internal/orchestrator/; engine/internal/workersup/; engine/internal/authority/; engine/internal/netplane/` | attempt token、输入回执、崩溃/清理和报告收据只能由 Engine 封存 |
| WR06 | Worker bridge has one attempt token and one device authority; no duplicate lease/input journal | `engine/internal/workersup/; engine/internal/authority/; worker/src/` | worker crash, unknown input, cleanup and idempotency checks |
| C01 | canonical schemas, method scopes, deterministic Go/TS/native generation | `contracts/schema.json; contracts/generate.py` | deterministic generation check |
| H01 | SQLite WAL/FULL, atomic mutation+event, crash/restart integrity | `engine/internal/store/` | WAL/FULL, CAS, idempotency and restart Go tests |
| H02 | UDS0600/UID singleton/scoped independent client credentials | `engine/internal/api/` | API auth, encrypted idempotency cache and atomic snapshot checks |
| H03 | workspace-owned authorization; no caller cwd trust | `engine/internal/authz/` | local client scopes, workspace MCP delegation and attempt worker boundaries |
| H04 | idempotency hash conflicts/24h immutable ID/7d tombstone/unresolved retention | `engine/internal/api/` | API auth, encrypted idempotency cache and atomic snapshot checks |
| H05 | persistent seq, snapshot asOf, SSE Last-Event-ID replay | `engine/internal/store/; engine/internal/api/snapshot.go` | same SQLite snapshot/asOf; SSE cursor; Rust fragmented UTF8 test |
| A01 | planned/dispatching committed before IO; no dispatch after disk failure | `engine/internal/authority/` | race/failure/dedupe/uncertain/fence/attestation/owner tests; fake3 cancellation |
| A02 | single device lane, independent fence/query, no lock across native IO | `engine/internal/authority/` | race/failure/dedupe/uncertain/fence/attestation/owner tests; fake3 cancellation |
| A03 | matching receipt identity/hash/epoch/instance and terminal basis | `engine/internal/authority/` | race/failure/dedupe/uncertain/fence/attestation/owner tests; fake3 cancellation |
| A04 | INPUT_UNCERTAIN original, INPUT_FENCED later, no auto native retries | `engine/internal/authority/` | race/failure/dedupe/uncertain/fence/attestation/owner tests; fake3 cancellation |
| A05 | closure ownerScope/critical/required flags, unresolved retains correct owner | `engine/internal/authority/` | race/failure/dedupe/uncertain/fence/attestation/owner tests; fake3 cancellation |
| A06 | P-a complete journal + fence, P-b changed boot + blocked old producer | `engine/internal/authority/` | race/failure/dedupe/uncertain/fence/attestation/owner tests; fake3 cancellation |
| A07 | P-c no unfence/green/manual override; late evidence immutable attempts | `engine/internal/authority/` | race/failure/dedupe/uncertain/fence/attestation/owner tests; fake3 cancellation |
| A08 | manual TTL/offline hold, unknown never released by TTL | `engine/internal/authority/` | race/failure/dedupe/uncertain/fence/attestation/owner tests; fake3 cancellation |
| D01 | fsync+fence admitted atomic core/10k cap/native terminal checks | `device/android/; engine/internal/providers/android/` | native helper and calibration APK; verify G1 against current build and physical receipts |
| D02 | same-process Compose+instrumentation, actual SDK local build | `device/android/; engine/internal/providers/android/` | native helper and calibration APK; verify G1 against current build and physical receipts |
| D03 | XCTest Runner durable native fence and verified local stop when supported; no mandatory independent iOS status App | `device/ios/; engine/internal/providers/ios/` | XCTest Runner and calibration; verify G2/G6 against signed build and physical receipts |
| D04 | official Xcode/devicectl discovery/start/query, real no-sign build | `device/ios/; engine/internal/providers/ios/` | XCTest Runner and calibration; verify G2/G6 against signed build and physical receipts |
| D05 | official SDK UiTest/main and test HAP with necessary local preparation; no independent status pairing | `device/harmony/; engine/internal/providers/harmony/` | official SDK main/test HAP; verify G3 against current build and physical receipts |
| D06 | encrypted native input carrier and automatic bootstrap identity; no companion credential or status listener | `engine/internal/providers/; engine/internal/lifecycle/; engine/internal/authority/preparation.go` | durable preparation and pinned native identity; actual carrier and native health facts; no companion pairing |
| D07 | task-oriented device readiness from verified carrier and native facts; internal diagnostic dimensions, no extra pairing flow | `engine/internal/providers/; engine/internal/lifecycle/; engine/internal/authority/preparation.go` | durable preparation and pinned native identity; actual carrier and native health facts; no companion pairing |
| D08 | honest wireless/local stop/reset gates, explicitly scoped native operations | `engine/internal/providers/; engine/internal/lifecycle/; engine/internal/authority/preparation.go` | durable preparation and pinned native identity; actual carrier and native health facts; no companion pairing |
| IM-W01 | TS author collection, test.each, test-only fixtures, fresh attempt processes | `worker/src/; engine/internal/workersup/` | SDK/Flow/data/fixture/no-retry tests and actual Node smoke |
| IM-W02 | source graph/data/Mock/descriptor/runtime immutable snapshots | `worker/src/; engine/internal/workersup/` | SDK/Flow/data/fixture/no-retry tests and actual Node smoke |
| IM-W03 | attempt manifest/runtime re-registration and asset mismatch fails | `worker/src/; engine/internal/workersup/` | SDK/Flow/data/fixture/no-retry tests and actual Node smoke |
| IM-W04 | opaque secrets/recorded backend unknown_effect/scoped closure | `worker/src/; engine/internal/workersup/` | SDK/Flow/data/fixture/no-retry tests and actual Node smoke |
| IM-W05 | Flow interpreted via same ops; one-way TS export; draft temporary snapshot | `worker/src/; engine/internal/workersup/` | SDK/Flow/data/fixture/no-retry tests and actual Node smoke |
| IM-W06 | eligible retry requires settlement/closure/reset receipt; flaky history | `engine/internal/orchestrator/` | verdict/retry tests; parallel fake3 run and local cancel |
| V01 | full truth table/source+method+strength/five dimensions+all exit codes | `engine/internal/orchestrator/verdict.go` | truth table, retry and aggregation tests |
| N01 | per-device listener, explicit interface/source filtering/proxy auth | `engine/internal/netplane/` | HTTP1/TLS/H2 switch/CAS/proto/unary/bounded capture integration tests |
| N02 | run transport owner+immutable attempt rules; accepted TCP binding pinned | `engine/internal/netplane/` | HTTP1/TLS/H2 switch/CAS/proto/unary/bounded capture integration tests |
| N03 | activation barrier H1 drain/H2 GOAWAY/WS close before next input | `engine/internal/netplane/` | HTTP1/TLS/H2 switch/CAS/proto/unary/bounded capture integration tests |
| N04 | manual busy/explicit borrow/latest revision CAS/restore after closure | `engine/internal/netplane/` | HTTP1/TLS/H2 switch/CAS/proto/unary/bounded capture integration tests |
| N05 | HTTP1/CONNECT TLS MITM/H2 actual integration/upstream validation/no env proxy | `engine/internal/netplane/` | HTTP1/TLS/H2 switch/CAS/proto/unary/bounded capture integration tests |
| N06 | gzip/deflate/br capture; full hash+length with bounded prefix | `engine/internal/netplane/` | HTTP1/TLS/H2 switch/CAS/proto/unary/bounded capture integration tests |
| N07 | gRPC unary framing/gzip/descriptors; reject unsupported stream rewrites | `engine/internal/netplane/` | HTTP1/TLS/H2 switch/CAS/proto/unary/bounded capture integration tests |
| N08 | proto descriptor import closure/workspace accessor/typed patch/unknown+presence+oneof | `engine/internal/netplane/` | HTTP1/TLS/H2 switch/CAS/proto/unary/bounded capture integration tests |
| N09 | L1-L5/App identity separated/failClosed vs passthrough policies | `engine/internal/netplane/` | HTTP1/TLS/H2 switch/CAS/proto/unary/bounded capture integration tests |
| E01 | captureSeq/geometry/app context/clocks/afterSettled explicit observation | `engine/internal/evidence/; engine/internal/authority/observe.go` | raw encryption/audit/tamper/lease/retention; export and offline checks |
| E02 | secret precise redaction/sensitive headers/mask sandwich unreliable fail-closed | `engine/internal/privacy/` | secret structural redaction, AES-GCM and mask sandwich tests |
| E03 | encrypted raw blobs/Keychain workspace key/0700/raw audit | `engine/internal/evidence/; engine/internal/authority/observe.go` | raw encryption/audit/tamper/lease/retention; export and offline checks |
| E04 | CAS blobs/sealed manifest/export re-redaction/static offline viewer | `engine/internal/evidence/; engine/internal/authority/observe.go` | raw encryption/audit/tamper/lease/retention; export and offline checks |
| E05 | retention/reference leases/expired artifacts do not rewrite original verdict | `engine/internal/evidence/; engine/internal/authority/observe.go` | raw encryption/audit/tamper/lease/retention; export and offline checks |
| M01 | OpenAI-compatible+Anthropic+local schema checked gateway/budgets | `engine/internal/model/; engine/internal/orchestrator/explore.go` | schema failure/retry/budget/egress tests; no live model account calls |
| M02 | exploration same admission/finish not pass/read-only review fail-closed | `engine/internal/model/; engine/internal/orchestrator/explore.go` | schema failure/retry/budget/egress tests; no live model account calls |
| M03 | egress policy/masked only/no raw body/no thought/settings persistence | `engine/internal/model/; engine/internal/orchestrator/explore.go` | schema failure/retry/budget/egress tests; no live model account calls |
| P01 | stdio vilox mcp same API/scopes/policy sensitive denials | `engine/cmd/vilox/; engine/internal/authz/delegate.go` | canonical schemas, narrow workspace delegation and policy checks |
| P02 | brief only .vilox/briefs with frozen run/evidence; no source repair | `engine/cmd/vilox/; engine/internal/authz/delegate.go` | canonical schemas, narrow workspace delegation and policy checks |
| U01 | Rust allowlisted UDS bridge/Keychain tokens not JS/minimal capabilities | `desktop/src/; desktop/src-tauri/` | TS/Vite, offline/contrast tests, Rust and real browser checks |
| U02 | engine-backed task workbench and connection→necessary preparation→observe/run→stop/recover→report workflow | `desktop/src/; desktop/src-tauri/` | TS/Vite, offline/contrast tests, Rust and real browser checks |
| U03 | device canvas manual/recording/recovery with clear readiness; no pairing tickets, approvals or status heartbeat | `desktop/src/; desktop/src-tauri/` | TS/Vite, offline/contrast tests, Rust and real browser checks |
| U04 | Flow/code authoring+checks+freeze+matrix+real mutation errors | `desktop/src/; desktop/src-tauri/` | TS/Vite, offline/contrast tests, Rust and real browser checks |
| U05 | report evidence timeline/five dimensions/brief/export and real pending stops | `desktop/src/; desktop/src-tauri/` | TS/Vite, offline/contrast tests, Rust and real browser checks |
| U06 | validated sealed offline cache, no raw offline or queued commands | `desktop/src/; desktop/src-tauri/` | TS/Vite, offline/contrast tests, Rust and real browser checks |
| U07 | light/dark tokens/responsiveness/keyboard/ARIA/status/contrast checks | `desktop/src/; desktop/src-tauri/` | TS/Vite, offline/contrast tests, Rust and real browser checks |
| U08 | preview-only scrcpy H264+WebCodecs vs screenshot, no fake frames as proof | `desktop/src/; desktop/src-tauri/` | TS/Vite, offline/contrast tests, Rust and real browser checks |
| F01 | real 3-platform calibration app/local backend/proto/CSV/examples | `fixtures/; device/android/fixture/; device/ios/Fixture/` | 3 platform clean fixture sources/builds; local backend/proto/CSV |
| R01 | standalone build/install/launchd/upgrade/uninstall preserves data | `packaging/; third_party/; scripts/prepare-node.py` | matching App/DMG/runtime manifests and observed dependency notices; separate local installation and production signing receipts |
| R02 | matching bundled Node+worker/npm+native templates/APK/scrcpy manifests | `packaging/; third_party/; scripts/prepare-node.py` | matching App/DMG/runtime manifests and observed dependency notices; separate local installation and production signing receipts |
| R03 | unsigned app+DMG checks and explicit signing/notarization commands | `packaging/; third_party/; scripts/prepare-node.py` | matching App/DMG/runtime manifests and observed dependency notices; separate local installation and production signing receipts |
| R04 | actual provenance/NOTICE/SBOM/license closure/assets hashes | `packaging/; third_party/; scripts/prepare-node.py` | matching App/DMG/runtime manifests and observed dependency notices; separate local installation and production signing receipts |
| R05 | no old paths/CA/runtime/8899/compat/migration with isolation check | `packaging/; third_party/; scripts/prepare-node.py` | matching App/DMG/runtime manifests and observed dependency notices; separate local installation and production signing receipts |
| Q01 | Go race+fault-injection/restart/owner/verdict meaningful checks | `scripts/; engine/internal/; .checks/` | actual local command receipts; physical and production gates separate |
| Q02 | actual host->CLI->worker->fake backend->sealed report smoke | `scripts/; engine/internal/; .checks/` | actual local command receipts; physical and production gates separate |
| Q03 | worker build/test/pack, UI build+Rust build+interaction checks | `scripts/; engine/internal/; .checks/` | actual local command receipts; physical and production gates separate |
| Q04 | G1-G7 per-capability evidence plus real unplug/Wi-Fi loss/driver loss/restart and three-device isolation checks; no fake promotion | `scripts/; engine/internal/; .checks/` | actual local command receipts; physical and production gates separate |

## 外部门 G1–G7

- G1 Android：真实输入、日志、围栏、停止、崩溃、无线拔线/断网/重连和 boot 证据分别验证。
- G2 iOS：真实 XCTest completion、日志、围栏、必要本地能力、无线与性能分别验证；无需独立状态 App 配对。
- G3 Harmony：当前签名主/测试 HAP、UiTest 真实终止、本地主程序生命周期、无线与 reset 分别验证。
- G4 网络：HTTP/TLS/H2/归属/CAS/Proto/gRPC；真实 App/LAN/平台代理与可选 Mock 分开验证，不能阻塞 UI-only 任务。
- G5 桌面：任务主流程、实际断线 UI、浏览器/WKWebView、H264、离线、键盘与读屏分别验证。
- G6 iOS 启动：实际官方工具、匹配签名产品图、启动与进程查询；不以模拟器构建替代真机。
- G7 安全：本机 UDS/MCP/worker 边界、自动 bootstrap 和实际原生 mTLS、Keychain、证据加密脱敏与模型外发。没有额外 companion listener 或凭证。

完整验收还须覆盖：三台未做额外配对即可 USB 观察/任务/报告；空闲拔线与断 Wi-Fi 的实测时间上界；枚举失败显示不确定；辅助 UI 退后台与原生 driver 死亡；双载体身份核验；派发前/派发中断线；已生效但回执丢失不重放；三台之一断线不干扰其余设备；Studio 重启和旧回调隔离；Mock 未开启不影响 UI 自动化。

模拟设备不能生成真实能力通过记录；人审核对不能解除未知输入隔离。每项实际结论以本轮源码哈希、构建和运行收据为准。

## 本机复核命令

```sh
python3 contracts/generate.py --check
cd engine && go vet ./... && go test -race ./...
cd ../worker && npm test
cd ../desktop && npm run build && npm test
```

另有 smoke、三设备并发取消、原生构建和签名、真实断线及恢复、Rust 检查与发行包检查。准确状态以本轮收据为准，不以旧日志或测试数量替代最终实现验收。

## 独立审核和发行

当前 Codex 编写产品代码并先审查实际最终源码；父级审查通过后交给 Pi Opus 5.5 xhigh 全量审核，发现项修复后再审。设计讨论、局部文件审核或 worker 自审均不等于最终整体通过。

真实安装、签名、账户写入和发行按已获得的具体授权执行。第三方来源与许可文本在内部保留实际依赖记录；个人本地主流程不增设额外许可审核操作，也不伪造法律清理结论。
