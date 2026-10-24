# Vilox Studio 0.0.1 独立设计（phase1）

证据范围见 research-evidence.json。本文区分：【事实】=读过的上游源码/规范；【推断】=由事实得出；【设计】=我的决定。没有做受控性能实验，任何"更快"只作为待测假设。

---

## 0. 结论先行

1. 一个宿主二进制 `vilox`（Go），既是 CLI、MCP stdio server，也是按需启动的本机引擎（engine）。不是常驻登录项 daemon：首个需要资源的客户端拉起它，所有"持有资源的活动"（运行中 Run、活动 Capture、Mock Attachment、手工设备会话）结束且无客户端 10 分钟后自退。资源归引擎，入口只是视图。
2. 设备与网络是两个对等能力域，共享一个对象模型与事件流，但都可以单独使用：不进 AI 向导、不建用例也能抓包/点按。
3. 用例是可编辑的 TypeScript 代码（`@vilox/test`），确定性回归只跑代码；AI 探索产出 Trace，"固化"把 Trace 变成代码+Mock 文件+期望出处，期望没有来源时标记为 `unconfirmed`，不能当作通过依据。
4. 设备上每个平台一个执行器（Android instrumentation server、iOS XCUITest runner、Harmony uitest 服务），所有改变状态的动作带 `actionId` 并在设备侧记日志，断线后按 `actionId` 查结果，不盲重放。
5. 网络数据面：引擎内一个代理实现，按"捕获源"分监听端口（端口不是进程）来做流量归属；Mock 规则集是版本化文件，应用到目标时生成独立 Attachment（状态默认隔离，显式 SharedState 才共享）。
6. Mac App = 原生壳（图标、菜单栏、启动/信任引导）+ 内嵌与本机 Web 完全相同的 UI；不维护两套 UI。
7. OOPS 知识不合并，作为可选的"知识提供者"显式配置；知识声明永远标注来源与对应代码版本，不能替代运行观察。

---

## 1. 用户心智与入口

### 1.1 五个顶层区（Mac/Web 同一导航）
| 区 | 用户问题 | 主要对象 |
|---|---|---|
| 设备 Devices | 我有哪些手机/模拟器，能做什么，正在被谁用 | Device, Capability, DeviceSession |
| 网络 Network | 谁的流量、哪些请求、改了什么 | CaptureSource, Exchange, MockSet, Attachment |
| 用例 Tests | 有哪些场景义务、代码在哪、上次结果 | TestFile, Case, Variant, Expectation |
| 运行 Runs | 正在跑/跑过什么，结果、证据、未确认项 | Run, CaseRun, StepRecord, Evidence |
| 设置 Settings | 引擎、证书、模型、知识源、存储 | — |

AI 不是独立区，而是 Tests/Runs 中的"让 AI 探索/固化/诊断"动作，以及 Codex 侧的 MCP 工具。基本操作永远直接可用。

### 1.2 入口一致性
- CLI 命令、MCP 工具、SDK 方法、Web API 由同一份命令目录（command catalog，JSON Schema）生成。名字一致：`device.tap` ⇔ `vilox device tap` ⇔ `device.tap()` ⇔ MCP `device_tap`。生成器在构建时校验四端覆盖，缺一端构建失败。
- 【事实】agent-device 用 command-registry 包把命令定义投影成 CLI 语法与 MCP outputSchema（`src/commands/capture/diff.ts` 中 `DIFF_COMMAND_OUTPUT_SCHEMAS`、`defineCommandFacet`）。【推断】单一目录生成多入口可行，且能避免历史上"CLI/MCP/SDK 名字和能力不一致"。

---

## 2. 核心对象与事实边界

| 对象 | 说明 | 事实来源 / 不是什么 |
|---|---|---|
| Device | 物理/虚拟设备：`{id, platform: android|ios|harmony, kind: real|emulator|simulator, osVersion, transport}` | 来自 adb/simctl/devicectl·usbmux/hdc 枚举；不是"配对票据" |
| Capability | 每设备逐项能力：`supported|unsupported|degraded{reason}`，例：iOS 真机 `pinch=degraded`、Harmony `text.append=emulated` | 由执行器 `capabilities` 查询+平台表；UI/CLI/MCP 都显示 |
| App | 设备上**真实安装**的包：bundleId/package、版本、来源（系统/用户） | 来自设备列出；不来自本地清单 |
| DeviceSession | 某客户端/Run 对设备的租约：`exclusive`（自动化）或 `observe`（只看） | 引擎持有；同一设备同时只能有一个 exclusive |
| CaptureSource | 一个流量来源：`device:<id>`、`process:<name>`、`client:<label>`，绑定一个代理监听端口 | 归属依据是"进入哪个端口"，不是猜 IP |
| Exchange | 一次请求/响应或一条流（WS/gRPC stream），含原始字节、解码视图、时间线、TLS 信息、命中的规则 | 原始字节是事实；解码是视图 |
| MockSet | 版本化规则文件 `mocks/*.mock.yaml`（git 管理） | 文件是唯一来源 |
| Attachment | MockSet@version 应用到一个或多个 CaptureSource 的实例，有自身计数/顺序状态 | 状态属于 Attachment |
| TestFile/Case/Variant | TS 源码中的 `test()`；Variant=数据行×平台 | 源码是唯一来源；索引仅缓存 |
| Expectation | 断言及其**出处**：`requirement:<doc#anchor>`、`user-confirmed`、`baseline:<runId>`、`observed-unconfirmed` | `observed-unconfirmed` 不计入通过 |
| Run/CaseRun/StepRecord | 执行记录；不可变；复测生成新 Run，`rerunOf` 关联 | 报告一旦 finalize 只追加注释 |
| Action | 改变状态的单个操作，带 `actionId`，结果 `done|failed|unknown` | 见 §6 |
| Evidence | 截图、控件树、Exchange 引用、日志片段、后端校验结果，均带采集时间与 actionSeq | 拒绝使用比上一动作更早的截图作断言 |

---

## 3. 模块、依赖与接口

```
vilox (Go 单二进制)
 ├─ cli/            命令行（由 catalog 生成参数解析）
 ├─ mcp/            MCP stdio 适配（tools + tasks）
 ├─ engine/
 │   ├─ api/        本机 API：Unix socket(JSON-RPC 2.0) + 127.0.0.1 HTTP/WS(给 Web/Mac)
 │   ├─ catalog/    命令目录与 schema（单一来源）
 │   ├─ device/     设备发现、租约、执行器客户端、能力表
 │   │   ├─ android/   adb 传输 + Vilox Mobile instrumentation server
 │   │   ├─ ios/       simctl / devicectl / usbmux(参考 go-ios) + XCUITest runner
 │   │   └─ harmony/   hdc 传输 + uitest 服务(参考 hmdriver2 协议)
 │   ├─ network/    代理(HTTP/1.1, HTTPS MITM, h2, WS, gRPC)、规则引擎、解码器、重放
 │   ├─ run/        调度器、lane、journal、取消/恢复
 │   ├─ store/      SQLite(WAL) 索引 + 内容寻址 blob 目录
 │   └─ ai/         可选：模型提供者、知识提供者适配、探索循环
 └─ web/ (内嵌静态资源)
packages/ (npm)
 ├─ @vilox/device   设备客户端(TS)，连接或拉起 vilox 引擎
 ├─ @vilox/network  网络客户端(TS)，同上
 └─ @vilox/test     测试运行库：test/expect/fixtures，依赖上面两个
mobile/
 ├─ android/  dev.vilox.mobile（instrumentation server APK）
 ├─ ios/      ViloxRunner（XCUITest bundle，用户 Apple Team 签名）
 └─ (harmony 无需自有 App：使用系统 uitest 服务；若后续证明需要再加)
apps/mac/     Vilox Studio.app（SwiftUI 壳 + WKWebView 加载本机 Web）
demo/         dev.vilox.demo 三端样例 App（验收样例，保留）
```

依赖方向：`cli/mcp/web → api → run → device|network → store`；device 与 network 互不依赖，run 编排两者；ai 只通过 api 调用（与外部 Codex 同权限、同接口），不得旁路。

### 3.1 协议
- 本机 API：JSON-RPC 2.0 over Unix socket（CLI/SDK/MCP），同一方法集经 HTTP+WebSocket 暴露给 Web UI。事件流 `events.subscribe{topics, sinceSeq}`，引擎单调 `seq`，客户端断线后从 `sinceSeq` 续读，避免丢事件。
- 大对象（body、截图）不走 JSON：返回 `blobRef`，按 `GET /blob/<sha256>` 取，支持 Range。
- 访问控制：Unix socket 0600 文件权限；HTTP 只绑 127.0.0.1，并要求引擎启动时生成的本机会话 token（写入 0600 的 `~/.vilox/engine.json`，Mac App/CLI 读取后打开 `http://127.0.0.1:<port>/#t=...`）。这是本机进程间访问控制，不是设备配对凭据；若不做，同机任意网页可通过 DNS rebinding 操作手机与代理。另校验 Host/Origin 头。
- 代理监听端口按需绑定在 LAN 接口时（真机必须能连到电脑），默认只接受已登记 CaptureSource 的端口，UI 明示"该端口在局域网可达"。

### 3.2 错误模型（四端相同）
`{code, message, hint, retryable: false|safe|after-verify, actionId?, evidence?}`。代码空间：`DEVICE_NOT_FOUND, DEVICE_BUSY(holder), CAPABILITY_UNSUPPORTED(platform, reason), ELEMENT_NOT_FOUND(locator, candidates[]), ELEMENT_AMBIGUOUS, TIMEOUT(waitedFor, lastObservation), OUTCOME_UNKNOWN(actionId), TRANSPORT_LOST, CA_NOT_TRUSTED, TLS_CLIENT_REJECTED(pinning?), DESCRIPTOR_MISSING, MOCK_CONFLICT, ENGINE_VERSION_MISMATCH, MODEL_UNAVAILABLE, KNOWLEDGE_UNAVAILABLE`。`retryable=after-verify` 表示必须先核对状态。

---

## 4. 进程、通信与安装

### 4.1 进程清单（目标值，需实测）
| 场景 | 宿主进程 | 设备侧 |
|---|---|---|
| 仅 CLI 列设备 | `vilox`（短命令也走引擎，无引擎时拉起） + adb server/hdc server（平台自带，共享） | 无 |
| 1 台 Android 自动化 | +0 | instrumentation server 1 个 |
| 1 台 iOS 模拟器 | + `xcodebuild test-without-building`（承载 runner）1 个 | runner 在模拟器内 |
| 1 台 iOS 真机 | 同上；iOS17+ 需要 tunnel（引擎内实现，参考 go-ios `ios/tunnel/*`）或 devicectl | runner |
| 抓包 3 个来源 | +0（同一引擎内 3 个监听端口） | 无 |
| 500 个 case | +0 | 每设备仍 1 个执行器 |

case 数量不增加进程或端口：lane=设备，case 在 lane 内串行，lane 之间并行。

### 4.2 为什么是"按需引擎"而不是"每命令直连"或"常驻 daemon"
- 必须有进程级持有者：iOS runner 冷启动、代理监听、Mock 计数、跨入口（Codex→Mac）看同一 Run，都需要跨命令存活的状态。【事实】mobilecli `cli/daemon.go` 说明其 daemon 用于"keeps discovered devices, iOS tunnels and on-device agents alive between commands"，设备命令自动拉起，并带 idle timeout 参数。【推断】这一取舍对冷启动成本高的 iOS 必要。
- 不做登录项/launchd 常驻：退出规则透明（§4.4），菜单栏显示"引擎运行中（原因：Capture B、Run #42）"。

### 4.3 安装
- Mac 用户：拖入 `Vilox Studio.app`（内含签名的 `vilox` 二进制、Android APK、iOS runner 源工程/预编译模拟器版）。首次引导分开四件事：①系统调试授权（adb 授权弹窗/iOS 信任此电脑/Harmony 开发者模式）②Apple 签名（真机 runner 用用户自己的 Team ID，一次性在设置里选）③HTTPS 解密 CA（生成一次，私钥存 `~/.vilox/ca/` 0600 文件，不进钥匙串，避免反复弹窗；信任到 Mac/设备由用户点按完成）④模型服务授权（可选）。四者在设置里分栏，不混称"证书"。
- 第三方/CI：`brew install vilox` 或 `npm i @vilox/device`（npm 通过 optionalDependencies 下载平台二进制，或检测 PATH 中已有 `vilox`）。
- 版本：SDK 与引擎握手 `engine.hello{protocolVersion}`，不匹配返回 `ENGINE_VERSION_MISMATCH`，不做兼容层（用户明确不要）。

### 4.4 生命周期规则
- 引擎持有：DeviceSession、Run、CaptureSource、Attachment。客户端只持有"订阅"。
- 关闭 Mac 窗口 / Web 标签 / MCP 会话：不影响 Run 与 Capture。例外：以 `attached:true` 启动的交互会话（如 Codex 中 `device.session.open` 未指定 `detach`）在客户端断开后进入 60s 宽限，到期释放 exclusive 租约（不卸载、不清数据）。
- 退出条件：无运行中 Run、无活动 Capture/Attachment、无 exclusive 租约、无连接客户端，持续 10 分钟。`vilox engine stop` 可显式停；若有活动资源先列出并要求 `--force`。
- 崩溃：引擎重启后从 store 读取 Run journal，把崩溃时未终结的 Action 标为 `unknown` 并进入恢复流程（§6.3）；代理端口重新绑定，CaptureSource 状态显示"中断于 T，期间流量未捕获"。

---

## 5. 设备控制：定位、等待、输入、三端执行

### 5.1 执行器策略（每平台一条主路径 + 声明的降级）
| 平台 | 主路径 | 理由/证据 | 降级 |
|---|---|---|---|
| Android 真机/模拟器 | dev.vilox.mobile instrumentation server（UiAutomation + 必要时 AccessibilityService），adb forward，JSON-RPC | 【事实】uiautomator2 `core.py` 用设备端 server（默认 9008）+ `/jsonrpc/0` 的 `_jsonrpc_call`；【推断】常驻设备端 server 避免每次 `uiautomator dump` 的秒级开销 | `adb shell input` 仅用于 server 不可用时的按键 |
| iOS 模拟器 | ViloxRunner（XCUITest）+ simctl 安装/启动/截图 | XCUITest 是唯一官方 UI 自动化通道 | simctl io screenshot |
| iOS 真机 | 同 runner，xcodebuild 或 devicectl 启动；安装/列 App 走 devicectl/usbmux | 【事实】WDA `XCUIElement+FBTyping.m` 先 `fb_clearTextWithSnapshot` 再 `FBTypeText(text, frequency)`，频率可配置；【推断】iOS 文本不稳的来源常在输入频率与清除逻辑，需"写后读值校验" | 无可靠降级；声明 unsupported |
| Harmony 真机/模拟器 | hdc + 系统 uitest 服务，端口转发后 JSON 调用 | 【事实】hmdriver2 `_client.py` 通过 `hdc fport` 转发到 uitest 服务端口，socket 发 JSON；`_gesture.py` 将手势按采样间隔生成 pointer matrix 注入；agent-device 有 `packages/platform-harmonyos`（hdc.ts、interactor.ts、input-actions.ts） | 手势以 pointer matrix 注入并读回位置；捏合在部分版本标 degraded |

不引入 Appium 作为运行时依赖：它增加 Node server + driver 进程层；我们只借鉴 WDA/UiAutomator2 server 的实现方式。代价：三端执行器需自维护（见 alternatives）。

### 5.2 定位
- Locator 优先级：`id`（resource-id/accessibilityIdentifier/Harmony id）> `role+label` > `text` > 相对定位（`within`, `near`）> 坐标（仅在显式 `at({x,y})`，并记录屏幕尺寸）。
- 解析结果必须唯一；多个匹配返回 `ELEMENT_AMBIGUOUS` 与候选列表，不默默取第一个（可显式 `.nth(i)`）。
- 快照引用 `@e12`：交互/AI 场景便利功能，绑定 `snapshotId`；下一个改变状态的动作后失效，用失效引用返回 `STALE_REF` 而不是点旧坐标。固化为代码时把 `@e12` 翻译为稳定 Locator，代码中禁止出现 ref。
- 快照 diff：保留，价值在 AI 与人工"刚才点了之后变了什么"；实现为树的结构化 diff（agent-device 有 `diff` 命令与 `snapshot-unchanged`）。
- deep link：保留 `app.open(url)`，它是低成本的导航捷径；能力表声明（iOS 真机需 App 注册 scheme）。

### 5.3 等待（不靠加长超时）
- 每个动作后：执行器返回 `actionSeq`；断言/定位使用 `>= actionSeq` 的观察。
- 自动等待：定位时轮询控件树直到"可见+可交互+两次快照稳定"，参考 Playwright actionability 与 Maestro `waitForAppToSettle()`（【事实】Orchestra.kt 在 eraseText 等命令后调用 `maestro.waitForAppToSettle()`）。
- 超时失败附带最后一次观察（树摘要+截图 blobRef+当时网络未完成请求列表），帮助区分"UI 没出现"与"请求没回来"。
- 可选网络静默等待：`await net.idle({source, quietMs:300})`，因为同一引擎知道该设备的 in-flight 请求，这是设备+网络同进程的直接收益。

### 5.4 输入
- `fill(text)`=替换，`append(text)`=追加，`clear()`。实现后**读回值校验**；不一致则返回 `INPUT_MISMATCH{expected, actual}`，不静默重试多次。iOS 先尝试 element `typeText`，失败再以较低频率重打一次（一次，且记录）；密码框不读回（不可读）标注 `unverifiable`。
- 中文/emoji：Android 走 instrumentation 的 setText 或剪贴板粘贴（能力表注明）；Harmony 走 uitest inputText。
- 手势：tap/doubleTap/longPress/swipe/drag/pinch，以统一 `PointerSequence` 表达，平台执行器转换；不支持的组合（如某平台 2 指）明示 unsupported。
- 物理按键与方向：`press(home|back|volumeUp|...)`、`orientation.set`；iOS 无 back，返回 `CAPABILITY_UNSUPPORTED`。

### 5.5 App 管理
`apps.list`（真实安装）、`install(path)`、`uninstall`、`launch(args, deeplink?)`、`terminate`、`clearData`（iOS 不支持清数据→卸载重装，明示）。

---

## 6. 运行、取消与恢复合同

### 6.1 Action Journal（双端）
1. 引擎在 store 写 `intent{actionId, runId, step, kind, params, ts}` 并 fsync（SQLite WAL 提交）。
2. 下发至执行器，执行器维护内存 journal：`accepted→started→completed|failed`，保留最近 N 条。【事实】agent-device runner `RunnerTests+CommandJournal.swift` 正是此模型（状态 notAccepted/accepted/started/completed/failed，保留 64 条，`status(commandId)` 查询）。
3. 引擎收到结果写 `outcome`。
4. 若传输丢失：重连后 `action.status(actionId)`：
   - `notAccepted` → 未发生，可安全重发一次（同一 actionId）。
   - `completed/failed` → 采用记录结果，不重发。
   - `started` 或执行器已重启（journal 丢失）→ `unknown`。
5. 网络侧同理：重放（replay）属于新请求，必须显式 `replay(exchangeId)`，从不自动重放；代理对上游连接断开的请求标记 `upstreamOutcome: unknown`（请求可能已到后端）。

### 6.2 取消
- `run.cancel` → 停止调度新 Action；当前 Action 发送执行器级 cancel（若支持，否则等待完成），状态 `cancelled`，已完成的 Action 不回滚。Attachment 按 Run 声明的 `cleanup` 撤除（`mocks: run-scoped` 的自动撤除）。
- MCP：长任务用 MCP tasks（2025-11-25 规范：`tasks/get`、`tasks/result`、`tasks/cancel`，任务化请求必须用 `tasks/cancel` 而非 `notifications/cancelled`）；客户端不支持 tasks 时，`test.run` 立即返回 `runId`，再用 `run.wait{runId, timeoutMs}`/`run.get` 查询。两种方式结果同源。

### 6.3 unknown 的处理
- Run 遇到 `unknown`：该 lane 暂停，Run 状态 `needs-verification`，报告列出：原 Action、发生时间、可核对的观察项（例：安装→查询包是否存在及版本；点击"提交"→查询 UI 状态与该时间窗内该设备是否发出对应请求）。
- 引擎自动执行**只读**核对；能判定则把 Action 结论改为 `done(verified-after-unknown)` 或 `not-done(verified)`，并保留原 unknown 记录。不能判定时等待用户/Codex 选择：`resume-from-next`、`retry-action`（新 actionId，报告中标注"人为确认重试"）、`abort`。

---

## 7. 网络调试

### 7.1 接入方式（按目标）
| 目标 | 接入 | 说明 |
|---|---|---|
| Android 模拟器 | `adb reverse` + 设备全局代理设置，或启动参数 http-proxy | CA：Android 7+ App 默认不信任用户 CA，需 App debug network-security-config（Demo 已可控）或系统 CA（root/可写系统镜像模拟器）；如实声明 |
| Android 真机 | Wi-Fi 代理指向电脑 LAN 端口，或 `adb reverse` + 代理设置 | 同上 |
| iOS 模拟器 | 模拟器使用 Mac 网络；按进程无法区分→给模拟器一个独立 CaptureSource：通过 Mac 系统代理或 App 启动环境变量；`simctl keychain add-root-cert` 安装 CA | 多模拟器同时抓包时归属依赖不同代理端口配置，若共享系统代理则只能按 UA/进程推断，UI 标"推断归属" |
| iOS 真机 | Wi-Fi 手动代理 → LAN 端口；描述文件安装并在"证书信任设置"启用 | |
| Harmony | 设备代理设置 + CA 安装（按系统版本说明） | 能力表逐项 |
| 电脑程序/API 客户端 | `HTTPS_PROXY=http://127.0.0.1:<port>` 或 `vilox net run -- <cmd>`（注入代理与 CA 环境变量，如 NODE_EXTRA_CA_CERTS、SSL_CERT_FILE） | 不要求有手机 |
| 不走代理的直连 | 不支持透明拦截（需 root/VPN 或 Network Extension）；0.0.1 声明 unsupported | 后续可选 macOS Network Extension |

### 7.2 协议能力矩阵（0.0.1 承诺）
| 协议 | 原始字节 | 解码 | 编辑后生效 | 重放 | 实时断点拦截 |
|---|---|---|---|---|---|
| HTTP/1.1, HTTPS | 是（解密后报文；TLS 记录层不存） | JSON/表单/文本/图片/多段 | Mock/改写规则对之后的请求生效 | 是（新请求） | 是 |
| HTTP/2 | 帧级元数据+合并后 body | 同上 | 同上 | 是 | 是（按 stream） |
| gRPC unary | 是（length-prefixed message） | 有 descriptor（.proto/descriptor set/服务端反射）时解码字段；无则显示 protobuf wire 结构（字段号+类型猜测），标"无 schema" | Mock 响应：有 descriptor 时 JSON 编辑；无则只能字节级替换 | 是 | 是 |
| gRPC server-stream | 是（逐消息） | 同上 | Mock：脚本化消息序列 | 否 | 观察 |
| gRPC client/bidi-stream | 是（逐消息，双向时间线） | 同上 | 0.0.1 仅透传+观察；不承诺修改 | 否 | 否 |
| WebSocket | 逐帧 | 文本/JSON/二进制 | 规则：替换/注入/丢弃帧（mockttp 有 websocket-rule）| 否 | 否（0.0.1） |
| SSE | 逐事件 | 文本 | 透传 | 否 | 否 |
| HTTP/3/QUIC | 否 | — | — | — | — 显示"目标可能使用 QUIC，未经过代理"；建议 App 侧关 QUIC。不宣称能拦截 |
| 证书固定 | 握手失败事件 `TLS_CLIENT_REJECTED`，提示可能是 pinning | — | 可把该域名设为"直通隧道"（只记 SNI/字节数） | — | — |

【事实】go-mitmproxy `proxy/attacker.go` 在客户端 ALPN 协商到 h2 时用 `http2.Server.ServeConn` 服务客户端、`http2.Transport` 复用上游 TLS 连接；`proxy/addon.go` 提供 Requestheaders/Request/Response、Stream*Modifier、WebSocket*、SSE* 钩子；`flow.go` 中 `Stream` 为 true 时不缓冲 body 且跳过 Request/Response 钩子。【推断】Go 标准 http2 足以构建 h2/gRPC MITM；"流式不缓冲"与"可编辑"互斥，需要在规则层显式区分。【事实】mitmproxy 有 HTTP/3/QUIC 层与 protobuf 解析（`contrib/kaitaistruct/google_protobuf.py`），说明 schema-less protobuf 解码是成熟做法。

### 7.3 Mock 规则模型
```yaml
# mocks/search-empty.mock.yaml
name: search-empty
rules:
  - id: empty-result
    match: { method: POST, host: api.example.com, path: /v1/search, body.json: { "$.q": "nothing" } }
    respond: { status: 200, headers: {content-type: application/json}, body: { file: ./search-empty.json } }
    times: always          # always | once | n:3 | sequence
    priority: 10
  - id: grpc-feed
    match: { grpc: { service: feed.v1.Feed, method: List } }
    respond: { grpc: { message: { items: [] }, status: OK } }
descriptors: [ ./protos/feed.desc ]
```
- 规则按 priority 分组，组内按顺序匹配第一个"未完成"的规则。【事实】mockttp `mockttp-server.ts` 按 priority 分组 `requestRuleSets`、`findMatchingRule`；`completion-checkers.ts` 有 Always/Once/Twice/Thrice/NTimes，`isComplete(seenRequestCount)`。【设计】采用该语义，计数挂在 Attachment 上。
- 未命中 → 透传（默认）或 `fallback: block`（Run 中可选，用于"所有请求都必须被 Mock"的确定性测试）。

### 7.4 同一 MockSet 多目标、状态与共存
- `mock.attach{mockSet, version?, sources:[A,B], state: isolated|shared:<group>, scope: run:<id>|manual}` → 生成 Attachment 列表，每个 source 一个。默认 `isolated`：A 的第一次 `once` 不消耗 B 的。`shared:<group>` 用于"两台手机共同完成一个流程、计数应合并"的场景，需显式声明。
- 一个 CaptureSource 上可叠加多个 Attachment：Run 临时附加的优先级高于手工日常附加的（`run` 层 > `manual` 层），同层冲突（相同 match 不同响应）在 attach 时返回 `MOCK_CONFLICT`，列出冲突规则，除非指定 `override`。Run 结束自动撤除 run 层，手工层保持。日常抓包不会被测试残留污染。
- 部分应用成功：attach 是逐 source 的；返回 `[{source:A, ok}, {source:B, error:SOURCE_OFFLINE}]`，UI 显示每目标状态，不做"全有或全无"假象。
- 旧连接：规则在每个请求上求值，所以 keep-alive/h2 连接上的**新请求**立即使用新版本；已建立的 WebSocket/gRPC 流的**已开始**的流保持开始时的版本（Exchange 中记录 `ruleVersion`）。UI 提示"有 2 条长连接仍在旧版本，可断开以重建"。
- 并发修改：MockSet 文件编辑保存为新版本（内容哈希）；Attachment 引用确定版本，`mock.update{attachment, toVersion}` 显式升级；编辑器检测文件被外部（git/AI）改动时提示合并，不覆盖。

### 7.5 性能机制（数据面）
- 每 Exchange 体：≤256KB 内存缓冲后溢写 blob；流式响应边转发边写 blob（tee），不因记录阻塞转发。
- 存储：body 内容寻址去重（同一 JSON 重复响应只存一次），SQLite 只存索引与头。保留策略：按大小（默认 2GB）与时间 LRU，被 Run 报告引用的 Exchange 固定（pinned）直到 Run 删除。
- UI：Web 列表虚拟滚动、按 `seq` 增量订阅；大 body 按需取。丢弃记录必须是显式状态（`capture.dropped{count, reason: disk-budget}`），永远不静默丢。

---

## 8. 测试：探索、固化、迭代、回归

### 8.1 三种职责
| 模式 | 是否确定 | 产物 | 用途 |
|---|---|---|---|
| 手工/录制 | 否 | Trace（动作+观察+流量） | 人示范路径 |
| AI 探索 | 否 | Trace + 发现清单 + 期望候选（全部 `observed-unconfirmed`） | 新需求理解、找路径 |
| 回归执行 | 是 | Run 报告 | 判断通过/失败 |

回归执行中**不调用模型做决策**。可选的 AI 只用于失败后诊断与修复建议，修复以代码 diff 形式提出，由用户/Codex 接受后进入源码。

### 8.2 用例代码形态（@vilox/test）
```ts
import { test, expect } from '@vilox/test';

test.describe('搜索', { mocks: ['mocks/search-empty.mock.yaml'], requirement: 'docs/req/search.md#empty' }, () => {
  test.each([{ q: 'nothing' }, { q: '   ' }])('空结果提示 $q', async ({ app, device, net }) => {
    await app.launch('dev.vilox.demo');
    await device.find({ id: 'search_input' }).fill(q);
    const req = net.waitFor({ path: '/v1/search' });          // 真实请求断言
    await device.find({ id: 'search_submit' }).tap();
    expect((await req).request.json()).toMatchObject({ q });
    await expect(device.find({ text: '没有找到结果' })).toBeVisible();
  });

  test.platform('ios', '空结果提示 nothing', async ({ device }) => {
    // 平台变体：只覆写差异步骤，由运行器合并
  });
});
```
- 后端效果验证：`backend.check(name, fn)` 是用户提供的 TS 函数（调用其测试环境 API/DB 只读接口），Vilox 只负责执行与记录，不内置业务。
- 场景义务清单：`tests/obligations.yaml` 列出每个需求的必须场景（id、来源、对应 case id）。迭代时删除或修改 case 必须同时修改义务条目，CI 检查"义务无对应 case"→失败。这样"历史大量步骤/断言/数据"以场景义务计数，不以函数个数计数。

### 8.3 从给定 Mock + 操作路径到代码（固化）
1. 输入：MockSet 文件 + 自然语言或步骤列表的路径 + （可选）需求文档。
2. `explore` 在一台设备执行：每步记录 Locator 候选（id/role/text 及其在当前树中的唯一性）、动作、动作后观察、期间该 source 流量。
3. `solidify{traceId}` 生成 TS：选唯一且最稳定的 Locator（无 id 时在报告提示"建议给 Demo 加 accessibilityIdentifier"）；断言来自：需求文档条目（引用 anchor）、用户在 Trace 审阅界面勾选确认的观察、Mock 契约（请求参数）。未确认观察以 `expect.unconfirmed(...)` 注释形式写入，不计入通过。
4. 生成的文件立即在第二台设备/另一平台跑一次确定性回归；只有跑通才标记"已固化"。

### 8.4 新需求闭环（情境 6）
用户在 Codex：“完成了搜索历史需求，预期见 docs/req/history.md，代码在 app/search/”。Codex（模型方）读取代码与需求（它本就能读 repo），通过 MCP 调用：`mock.create`（根据接口代码草拟）→`device.*`探索→`net.query` 检查真实请求→生成 case → `test.run`。Vilox 报告区分三类结论：满足需求条目（有出处）、与需求矛盾、无预期可判（列出待确认）。Vilox 不需要自带模型才能完成这个闭环；Mac App 内的"AI 探索"按钮才需要配置模型。

### 8.5 失败先复测再全量（情境 8）
- lane 规则：某 lane 中一个 case 失败 → 该 case 后续步骤停止（截图+树+流量留证），该 lane 默认继续下一个 case（case 互相独立）；若失败分类为 `ENVIRONMENT`（设备断线、执行器崩溃、unknown）则该 lane 停止后续 case，其他平台 lane 继续。`--stop-lane-on-fail` 可把任何失败都改成停 lane。
- 修复后：`vilox test --rerun-failed <runId>` → 新 Run（`rerunOf`），只跑失败+未执行集合；全部通过后提示"运行全量"`vilox test --all`。原 Run 报告不变；复测通过不会把原失败改成通过，汇总视图显示"Run#41 失败 3 → Run#42 复测通过 3 → Run#43 全量通过"。
- 期待值变更必须以源码 diff 出现（Expectation 在代码里），报告记录执行时的 git commit 与 dirty 状态；`baseline` 类期望（截图/响应快照）更新需显式 `--update-baselines`，并在报告中标记。
- flaky：不自动重试通过。`retries` 可配置但报告显示"第2次通过"为 `flaky`，不等同 `passed`。

### 8.6 版本变化
Run 记录 App 版本（来自设备真实安装）、OS、执行器版本、用例 commit。比较视图按"同 case 跨版本"展示首次失败版本。

---

## 9. 知识与 AI

### 9.1 OOPS 关系：独立协作（推荐）
- Vilox 定义 `KnowledgeProvider` 接口：`search(query, scope) → [{claim, source, codeRef, codeVersion, updatedAt}]`。实现：OOPS（通过其 MCP/CLI；需在 Settings 显式配置命令或地址），或"无"。不扫描 `.knowledge` 等目录，不自动发现。
- 谁读取：探索/固化/诊断时由 AI（Vilox 内置探索器或 Codex）调用；结果写入 Trace 的 `context` 字段，带 codeVersion。若 codeVersion 与当前 repo HEAD 不同，标"可能过期"。
- 知识永不作为断言出处，只能作为"候选预期"，需经需求文档或用户确认升级。
- 更新：由 OOPS 自己维护；Vilox 可把"运行观察到与知识不一致"作为反馈事件输出（`knowledge.discrepancy`），是否回写由 OOPS 决定。
- 无知识/模型时：AI 功能显示原因并降级为手工；其他功能不受影响。

### 9.2 发送给模型内容的处理
截图与控件树、流量摘要发给模型前做基础脱敏：Authorization/Cookie/Set-Cookie 头、常见 token 字段（`token|password|secret|session`）替换为 `«redacted:sha8»`；原始流量在本地保持完整可见。脱敏规则可在设置追加。

---

## 10. 并发隔离与流量归属：三手机推演（情境 4）
- A（Android 真机）：`test.run{lane: A}` → exclusive 租约 A；CaptureSource `device:A` 端口 18881；Run 层 Attachment 挂在 A。
- B（iOS 真机）：用户在 Web Network 区手工 attach `mocks/x.mock.yaml` 到 `device:B`（端口 18882），manual 层；可在 Devices 区手工点按，exclusive 租约归"Web 会话"。
- C（Harmony）：仅 `device:C`（端口 18883），无 Attachment、无租约（observe）。
- 隔离保证：端口区分来源；Attachment 状态按 source；租约阻止 A 被 Web 误操作（Web 上 A 的控制按钮灰显"被 Run#42 使用"，可只读看画面）。三者同一引擎内，CPU 主要花在 A 的截图/树与三路 TLS。

## 11. 其它情境推演
- 同 Mock 多目标（情境 5）：见 §7.4；A、B 同时 attach `search-empty`，isolated，各自 `once` 生效一次；B 离线返回逐目标状态。
- 无设备纯网络：`vilox net start --source client:postman` → 打印代理地址与 CA 路径；或 `vilox net run -- curl ...`。引擎因 Capture 活动保持运行；无设备模块初始化成本（设备发现懒加载）。
- 仅设备第三方：`npm i @vilox/device`，`const d = await connect().device('emulator-5554'); await d.find({id:'x'}).tap()`。依赖：Node ≥20 + `vilox` 二进制 + 平台工具（adb/Xcode/hdc）。SDK 若找不到引擎则以 `lifetime: 'client'` 拉起私有引擎（与客户端同生共死），不影响他人。只需网络的第三方同理用 `@vilox/network`，或直接用任何语言调 JSON-RPC（协议文档公开）。
- Codex→Mac/Web 可见：MCP `test.run` 返回 `runId` 与 `http://127.0.0.1:<port>/runs/<id>`；Mac App 打开时连接同一引擎（engine.json 发现），Runs 区实时显示。Codex 会话关闭，Run 继续；Mac 中可取消。
- 崩溃/取消/未知：§6。
- 几百 case：500 case × 3 平台 = 3 lane，进程数不变；内存增长来自证据：截图只在失败、显式断言或步骤 `trace: on-failure`（默认）时保存，成功步骤只存树哈希与动作；blob 去重；报告分页。

## 12. 性能：度量与预算（需实测，不是已证明）
指标（引擎 `/metrics` 与 `vilox doctor perf` 输出）：引擎 RSS/CPU（1s 采样）、设备执行器往返 p50/p95（tap、tree、screenshot 分开）、截图编码耗时与字节、代理每请求附加延迟 p95、吞吐、blob 写入速率、事件扇出延迟、UI 首屏与列表渲染。
初始预算（验收时实测校准）：空闲引擎 CPU <1%；3 设备 + 3 抓包稳定运行时引擎 CPU 持续 <60%（单核计）且峰值 <150%；tap 往返 p95 Android <150ms、iOS <300ms；代理附加延迟 p95 <5ms（小请求，本机）；500 case 期间 RSS 不线性增长（10 分钟窗口斜率≈0）。
主要成本解释：原生采集（截图编码，iOS 最大）、TLS 握手（每目标域名证书生成需缓存）、存储 fsync（批量提交）、UI 渲染（虚拟列表）、调度（可忽略）。

## 13. 目录与实施顺序
原仓库单分支，删除旧代码而不是并存。
```
engine/  mobile/android  mobile/ios  apps/mac  web/  packages/{device,network,test}  demo/  tests/(Vilox 自身验收)  docs/
```
实施依赖：
1. catalog + store + api + CLI 骨架（全部后续依赖）
2. network 数据面（HTTP/1.1/HTTPS/h2/WS → gRPC 解码 → Mock/Attachment）——不依赖设备，可最早交付"无设备抓包"
3. Android 执行器 → iOS 模拟器 → iOS 真机 → Harmony（每完成一个，用 dev.vilox.demo 跑设备验收子集）
4. run（lane/journal/unknown/rerun）+ @vilox/test
5. Web UI → Mac 壳 → MCP（MCP 只是 catalog 适配，可与 1 并行早出）
6. AI 探索/固化 + 知识提供者
7. gradation_air 迁移：用其历史搜索场景做义务清单映射（内部代码未提供，见缺口）

## 14. 删除项
另起的 next 项目/包；旧/新 runner 并存；请求 alias 与兼容层；自建设备配对票据/临时凭据；钥匙串存 CA 私钥；"校准 App"；在底座中硬编码业务（搜索等业务只出现在 demo 与用例中）；每 case 进程/端口；静默重试与无限延长超时。

## 15. 验收清单（每条可执行）
1. `vilox devices` 列出三平台真机+模拟器（6 环境），每台能力表与 UI 一致。
2. 在 dev.vilox.demo 上：安装/卸载/启动/终止；fill/append 中英文读回一致（iOS、Harmony 各 50 次无 mismatch）；tap/doubleTap/longPress/swipe/drag/pinch 有 demo 页面计数器确认；不支持项返回 `CAPABILITY_UNSUPPORTED`。
3. 无设备：`vilox net run -- curl https://...` 显示完整请求/响应；h2 与 gRPC（有/无 descriptor）显示符合矩阵；QUIC 场景提示未捕获。
4. 三手机混用推演实机执行，A 的 Run 结果与 B 的手工 Mock 互不出现在对方。
5. 同 MockSet attach 两台，isolated 与 shared 计数行为符合声明；一台离线时逐目标状态正确。
6. 在 iOS runner 执行"提交"期间杀掉 xcodebuild：Run 进入 `needs-verification`，不自动重发；只读核对后结论正确。
7. Codex 发起 run，关闭 MCP 会话后在 Mac 与 Web 看到同一 Run 完成；无活动后 10 分钟引擎退出。
8. 制造 3 个失败 → `--rerun-failed` 新 Run → 全量；原报告未变。
9. 500 case × 3 lane：进程数恒定；记录 CPU/RSS/耗时曲线入报告。
10. CLI/MCP/SDK/Web 命令覆盖检查脚本通过（由 catalog 生成）。
11. 仅安装 `@vilox/network` 的空项目能独立启动抓包并读取 Exchange。
12. Mac App 图标/名称为 Vilox Studio，首次引导四类授权分开，重复启动不再弹钥匙串。

## 16. 已知缺口
- 未读 gradation_air、OOPS、GoblinX、bmitmproxy 内部代码；迁移映射与知识接口需在拿到代码后确认。
- 未实测 Go vs Node 数据面性能；Go 选择基于单二进制分发、标准 http2、go-ios 生态与常驻内存可控性的推断。
- Harmony uitest 服务协议依赖第三方逆向实现（hmdriver2/agent-device）而非我读到的官方协议文档；arkxtest 官方源码已固定 SHA 但未深读调用链。
- iOS 17+ 真机 tunnel 是否自实现（go-ios 方式）还是依赖 devicectl，需要在目标 Xcode 版本上验证。
