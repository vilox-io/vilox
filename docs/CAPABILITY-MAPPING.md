# Vilox capability mapping

这份文件把 master 中既有能力、上游调研和 clean-rebuild 的最终归属放在同一张表里。它记录的是当前代码边界；真机和发行状态仍以 `docs/requirements.json` 与 `.checks/verification/` 收据为准。

## 旧 Vilox 能力到新边界

| 来源能力 | 最终归属 | 当前实现 | 处理决定 |
|---|---|---|---|
| ViloxWright `test` / Flow / data / fixture | `@vilox/wright`（Worker 是内部 attempt 载体） | `worker/src/index.ts`, `worker/src/runner.ts` | 唯一公共作者包；不再建立第二个公共作者 API |
| Wright Locator / auto-wait / expect | `@vilox/wright` observation facade | `worker/src/index.ts`, `engine/internal/orchestrator/ops.go` | 等待只发生在观察层；原生输入仍以 inputId 单次准入 |
| Wright Agent / exploration / replay | Engine exploration + Worker op bridge | `engine/internal/orchestrator/explore.go`, `engine/internal/orchestrator/ops.go` | Planner 只能提出 intent；Engine 负责预算、准入、设备租约和 verdict |
| Wright report / evidence / verdict | Engine sealed report + Desktop view | `engine/internal/evidence/`, `engine/internal/orchestrator/results.go`, `desktop/src/features/Runs.tsx` | 业务结论不能由模型自述产生 |
| `@vilox/device` lease / observation / native input | Go Authority + platform Providers | `engine/internal/authority/`, `engine/internal/providers/` | 设备权威不下沉到 Worker；不保留第二份 lease/input journal |
| Android driver / WebView / wireless | Android Provider + `device/android` | `engine/internal/providers/android/`, `device/android/` | 官方 adb/UiAutomation 适配；无线身份必须重新核对 |
| iOS XCTest/WDA execution | iOS Provider + `device/ios` | `engine/internal/providers/ios/`, `device/ios/` | 官方 Xcode/devicectl 优先；不依赖独立状态 App 心跳 |
| Harmony driver / UiTest | Harmony Provider + `device/harmony` | `engine/internal/providers/harmony/`, `device/harmony/` | 官方 UiTest HAP；不复用来源不明 agent.so |
| Bilibili profile / placement / fixture / PB patch | Project-owned fixture/profile assets | `fixtures/cases/`, `fixtures/proto/`, `docs/research/` | 通用 Engine 不内置业务；搜索样例通过 Mock scope + network obligation 接入 |

## 调研来源到设计决策

| 来源 | 吸收机制 | 明确不吸收 | 落点 |
|---|---|---|---|
| DITING Planner/Worker/frontier | 有预算的 intent、探索图、人工介入、证据关系和复测链 | PostgreSQL、多租户、漏洞/资产模型、transcript 重放 | `explore.go`, `model`, `evidence`, `verification.submit` |
| gradation_air | 以 canonical case family、platform variant、Mock/fixture/oracle 版本迁移，不把 2265 个函数名当新 case | 运行旧 Python harness、旧全局 rules_store、旧代理 | `docs/research/`, `fixtures/cases/search.vilox.ts`, `docs/requirements.json` |
| proxypin-mcp-workbench | 一个工作台内管理流量、API 资产、场景和 MCP | 独立 Mock MCP、全局规则模式 | `desktop/src/features/Network.tsx`, `network.*` |
| bmitmproxy / Hassan | Flow→Mock 短路径、匹配解释、请求/响应编辑 | 把 addon 生命周期当宿主 authority | `engine/internal/netplane`, Network inspector |
| Goblin / HTTP2 代理 | 连接归属、HTTP/2 frame、Mock、设备维度和回放证据 | 未验证的全局代理切换 | `netplane.go`, `proxy.go`, `Flow` schema |
| MobileRun / Mobilewright / mobile-mcp | 前后 observation、Locator 派生、显式 device target、可见任务卡 | 云账号、模型 thought、隐式 current device、永久坐标兜底 | Worker Locator、Desktop device/task views、Engine task scope |
| iCTRL / MobileRun Portal | 控制、诊断、连接 generation 分离；迟到回调不能污染新连接 | 手机额外 pairing/heartbeat 产品入口、global revoke | Authority lifecycle、provider recovery、Desktop diagnostics |

## 当前验收状态

- `verified_local`：协议、Store/API/Authz、Authority、Netplane、Evidence/Privacy、Worker、Desktop、MCP 和 fake-only 三设备并发链路。
- `built_simulator`：Android、iOS、Harmony 的无签名/模拟器构建和 fixture 构建。
- `pending_physical`：真实设备的 native carrier、无线断线/重连、本地 Stop/Reset、三设备隔离和当前签名信任。
- `pending_release`：DMG 安装/升级/卸载、launchd、最终 SBOM/许可闭包、公证和生产发行收据。

模拟器、fake provider、静态 mapping 和模型边界测试不能提升 `pending_physical` 或 `pending_release` 状态。
