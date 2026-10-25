> **历史设计材料（2026-10-22 归档）**：当前总体架构以 [FINAL-VILOX-ARCHITECTURE.md](FINAL-VILOX-ARCHITECTURE.md) 为唯一目标来源。下文保留当时的方案、推演与记录，其中“唯一公共包”、全局单例、网络按设备绑定和验收状态等不再作为当前目标或现状声明；执行/证据的有效细则另见 [EXECUTION-CONTRACTS.md](EXECUTION-CONTRACTS.md)。旧方案没有被视为已实现，当前完成状态仍需核对源码与同源收据。

> 当前交付修订（2026-10-20）：以一台 Mac、Android/iOS/HarmonyOS 真机和模拟器的个人本地使用为边界。在同一仓库落地唯一工程；电脑端 Vilox Studio（dev.vilox.studio），内部 Go 模块 dev.vilox/engine，手机端 Vilox Mobile（dev.vilox.mobile）。Mac Tauri App 与本机浏览器共用 React 界面和同一个 Engine。主流程固定为连接设备→必要系统准备→观察/任务→停止/恢复→报告。删除额外手机状态配对、票据、审批、独立状态心跳及其接口，不做旧请求兼容。原生控制使用已授权的平台调试载体，不再建立设备自有 mTLS 或每次接入的 Keychain 设备凭据。Mock/抓包按需独立启用。设备 App 可以重新打包签名，不要求复用旧身份。实际完成状态以当前源码、IMPLEMENTATION-MATRIX.md 和本轮检查收据为准。
> 原始批准方案 SHA-256：`5fe2f3758a88af87ccfa4902c14e65bc862902b573f2223749f8f66bfb7d554b`。此哈希只记录方案来源；本文件按用户后续决定修订当前产品、布局和验收合同。

> 当前实现与验收以[生成的实施矩阵](IMPLEMENTATION-MATRIX.md)和[权威需求源](requirements.json)为准；本文仍包含目标合同、设计推演和未完成能力，不能整体读作已实现。生产运行只包含 Android、iOS、HarmonyOS；内部 Go test double 不进入 Engine / CLI / Studio 启动路径，也不计为真机验收。DOM/WebView 端口、JSON 请求／响应 patch 及 hooks / Agent.check 的最终状态分别记录在矩阵中。
> 本次隐私范围是密码、Token、Cookie 的普通日志与模型外发基础脱敏，保留用户查看原始流量的能力；不新增隐私治理平台、审批或配置层。已有控制身份、输入哈希、观察绑定和权限正确性仍必须成立。
> 当前原生 Demo 14 项跨端模拟器矩阵尚未全部通过。Android 首次输入 preflight、iOS 观察与后台结算修复须在新包复验；旧 iOS 未知输入继续隔离，当前没有独立可信的 iOS 启动世代证明，不能用模拟器重启或 Runner 退出解除。Harmony、Hybrid、业务网络、无线／断线恢复以及 Mac／浏览器最终交互和发行收据仍分别验收，源码与构建不能替代这些限制。

# Vilox 新一代：完整重建方案（FINAL-REBUILD-PLAN）

这份方案来自 Codex 与 Pi Opus 5.5 xhigh 的设计讨论，并按用户后续决定修订。设计讨论不能替代当前完整实现的父级审查、真机验收和最终独立代码审核。

这份方案的定位：
- 本文定义当前目标合同，不以接口设计、构建成功或定向测试宣告整体完成。
- 上游源码事实来自固定 SHA 的指定调用链，不等于全仓审计。
- 当前主场景是一台 Mac 加三台手机。远程服务、多人设备农场、账号与额外手机状态授权不进入当前产品。
- 真机、无线、拔线、原生操作回执和故障恢复分别记录实际运行证据；未完成的检查保留未完成。

标记约定：
- 【源】上游源码事实
- 【决】本方案的设计决定
- 【推】推断
- 【门】必须先由可行性验证（Phase 0 gate）证实的前提

---

## 0. 一页结论

1. **产品**：一台 Mac 同时测 Android、iOS、HarmonyOS 三台真机上的同一个 App。
   - 人工观察和控制、自然语言探索、录制、显式检查项、冻结用例、程序化和数据矩阵执行、网络 Mock，最后都汇到同一份可复核的证据报告。
   - 无线是正式交付目标：通过平台无线准入的设备，首次准备后可拔线使用；未通过时明确显示仅 USB 或不可用，不能算三端无线目标已完成。不要求额外的手机状态配对；系统调试前提和实际执行能力分别验证。
2. **底座**：
   - 每个登录用户一个受管 Go 执行引擎进程 `vilox-engine`，网络面（netplane）在进程内，不拆分布式服务。
   - 三端各有一个自研的窄协议设备端程序：Android instrumentation helper、iOS XCTest Runner、Harmony 测试 HAP。
   - 每次 attempt 起一个 Node 作者 worker。
   - 桌面壳用 Tauri 加 React；同一份 React 构建也由 Engine 提供本机浏览器入口。CLI 和 MCP 是同一个二进制 `vilox`。
3. **确定性**：受管原生输入采用宿主意图日志、设备持久日志和本地围栏。解除输入阻断只接受两条有前提的路线：可信日志结算 P-a，或已关闭旧生产者并核验新设备启动世代 P-b。人工核对 P-c 只保存记录和发起准备操作，不是终止证明，不解锁受管输入，也不使 CI 转绿。

   没有"静默窗口"这条路，也没有 exactly-once 的承诺。
4. **判定**：五个维度分开记录：生命周期、检查项、输入确定性、证据完整、清理。界面只给一个标题，按固定优先级算出来，和 CLI 退出码一一对应。
   - "通过"必须有至少一项可判定来源的业务检查。
   - 探索永远不显示"通过"。
5. **网络**：
   - 每台设备一个监听端口，这只是路由隔离。运行持有传输绑定，每个 attempt 持有一份不可变的规则范围。
   - 切换绑定时，旧连接和流钉在旧归属上，排空或终止，并有回执。
   - 手工会话独立存在，被借用后经 CAS 恢复，不会被静默覆盖。
6. **断代**：同一仓库唯一构建根、统一的 `vilox` 与 `dev.vilox.mobile` 命名、新数据目录、新端口与端点身份；不接管既有 8899。不读旧系统的任何数据、锁、CA 或报告，没有迁移器，也没有兼容层。
7. **完整交付**：三端执行、无线、Mock、界面、报告、模型、MCP 与发行按同一方案收尾。内部可并行分工，不能把某个模块或构建成功当成整体交付；最终源码由当前 Codex 整体审查后，再交 Pi Opus 5.5 xhigh 独立审核，修复后复核。

---

## 1. 产品重新规划

### 1.1 目标与边界

**真正要解决的问题**：同一个 App 在三端真机上的行为，要能被看见、被操作、被检查、被复现，而且结论可信。设计要覆盖的使用困难与失败风险：
- 三端能力、准备步骤和证据难以统一；
- "看起来点了"不等于真的执行了；
- 抓包和 Mock 跟自动化测试互相干扰；
- 模型说"完成"就被当成通过；
- 必须一直插线。

**用户类型**：

| 用户 | 主要任务 | 主要入口 |
|---|---|---|
| 移动 QA / 测试开发（主用户） | 三端接入、复现、编写和维护回归、看报告 | 桌面 |
| App 开发者 | 本地复现缺陷、Mock 接口看 UI、提 PR 前回归 | 桌面、CLI |
| Codex / 其他 Agent | 在项目策略允许的范围内读报告、发起运行或探索、生成修复提案 | MCP |
| CI（演进方向） | 无人值守回归，按退出码门禁 | CLI |
| 团队查看者（演进方向） | 只读报告 | 局域网只读界面或导出包 |

**明确不承诺**：
- 原生输入 exactly-once；
- 检测其他电脑、工具或人手的输入；
- 未接入埋点时证明"这条流量来自目标 App"；
- 清除所有未知 PII；
- 三端能力、延迟、稳定性一致；
- 抓取证书固定（pinning）或走 QUIC 的 App 流量；
- 普通 iOS App 获得像 Android 那样跨 App 控制的权限；
- 自动改源码修 bug；
- 宿主离线时远程排队执行命令。

**当前主情境**：一台 Mac 加三台真机加局域网。远程宿主、CI、设备农场是演进方向，协议上预留，v1 不交付。

### 1.2 核心概念与命名（用户可见 / 内部）

| 用户看到 | 含义 | 内部名 |
|---|---|---|
| 工作区 | 一个被测产品及三端主 App 身份、允许的协作 App、用例、数据、Mock 和策略；跨 App 操作须显式列入范围 | Workspace |
| 这台 Mac | 运行 vilox-engine 的执行引擎 | Engine |
| 设备 / 设备准备 | 一台真机，以及它分层的准备状态 | Device / Readiness |
| 手工控制 | 人通过画布操作设备 | ManualSession + Hold |
| 用例（草稿 / 已冻结 vN） | 可编辑的草稿，以及不可变的版本 | Case / CaseVersion |
| 检查项 | 冻结在定义里的必选或可选义务 | Obligation |
| 运行（回归 / 探索） | 一次提交 | Run |
| 尝试 | 某个用例在某台设备上的一次执行 | Attempt |
| 结果 | 标题加五个维度 | Verdict |
| 证据 | 截图、树、请求、回执，按内容寻址 | Evidence |
| 网络会话 / Mock 集 | 手工抓包、调试会话，以及版本化规则 | ManualNetSession / MockSet |
| 需要处理 | 设备存在未确认操作 | Attention（fenced / needs_attention） |

普通界面里不出现 epoch、Hold、ledger、IPC 这些词。只有"诊断详情"抽屉里才展示。

### 1.3 完整流转

```
连接设备 → 必要系统准备 → 观察/手工控制 ─┬→ 录制 ──────┐
                              └→ 自然语言探索 ┤→ 草稿用例 → 补检查项 → 冻结 vN
                                                                     ↓
           报告/回归 ← 停止/恢复与诊断 ← 执行（Flow / 代码 / 数据矩阵 × 三设备）
```

- 录制和探索只产出**草稿**和**发现**，不产出结论。
- 冻结时校验定义、检查策略、能力要求和 schema 导入闭包是否完整可解析；不要求设备此刻在线。运行准入再核对所选设备的实际能力、权限和原生探针，不满足就拒绝对应执行。
- 回归只能执行已冻结的版本。改了就产生 vN+1，历史结果不会被改写。

### 1.4 三种入口与同一事实源

vilox-engine 是唯一的事实源。三种客户端通过 API 改变状态，不保存权威状态。桌面可以缓存已封存、校验且脱敏的报告版本，离线规则见 §5.5。

| | Studio（Mac App／本机浏览器） | CLI `vilox` | MCP（`vilox mcp`，stdio） |
|---|---|---|---|
| 主要职责 | 接入向导、画布、手工控制、编写、报告、恢复、策略 | run/collect/report/export、CI、脚本 | Agent 读报告和证据、在策略内发起运行或探索、生成草稿和修复提案 |
| 只能由人现场做 | 必要的系统调试信任和开发签名、记录人工核对、基线接受、冻结（默认）、修改隐私和外发策略 | 同左（需要交互式 TTY 确认） | 都不能做 |
| 需要事先策略 | — | 无人值守时借用手工网络会话 | 发起运行或探索、读取原始证据、冻结用例（默认关） |

**哪些可以自动、哪些不能**：

| 类别 | 内容 |
|---|---|
| 自动 | 观察；已声明的 reset；按策略重试；短暂断线后的结算查询 |
| 必须事先写进策略 | 无人值守借用网络；模型外发范围；MCP 的权限；人工核对与待处理资源的显示策略 |
| 永远不自动 | 重发未知输入；把"未知"改写成"未发送"；用模型的完成自述当作通过；接受视觉基线 |

### 1.5 设备接入、无线与断线：正式流程

**主流程只有一条**：连接设备→必要系统准备→观察或执行任务→停止或恢复→报告。USB 与 Wi‑Fi 是同一设备执行链的不同载体，用户不需要再为 Vilox Mobile 建立一条独立状态连接。二维码、粘贴一次性票据、电脑额外批准、手机状态心跳及 `mobile.connect` / `pairing.*` 接口全部删除；不以扫码、自动投递或旧接口兼容替代删除。

设备页默认显示“未接入、准备中、可测试、离线、暂时无法确认、需要处理”以及一个明确下一步。以下技术事实留在诊断详情，不能扩成要求用户逐条连接、逐条审批的产品流程：

| 内部事实 | 证明与用途 |
|---|---|
| 系统调试信任 | Android 的 adb 授权/无线调试，iOS 的信任电脑/开发者模式/Xcode 网络连接，Harmony 的 hdc 授权/网络鉴权。保留平台必需步骤。 |
| 设备程序与原生控制 | 精确构建/签名来源、当前 provider/journal/controller 身份、取树与截图、获准的 Vilox Demo 的真实输入探针。设备独占、inputId 去重和未知输入围栏保持有效。 |
| 载体可达性 | USB 枚举与已验证 Wi‑Fi 分别记录，实际原生控制链另行核验。App 状态页在前台、画面仍可播放、进程仍在都不证明可控制。 |
| 媒体 | 画面与进度是内部实时传输；其失败只影响对应展示能力，不能产生输入成功证明。 |
| 可选业务网络 | 用户开启抓包/Mock 或用例明确要求时，才准备代理、CA 和相应网络证据。未开启不能阻塞纯 UI 自动化。 |

**自动接入边界**：引擎发现已完成系统授权的设备后，核对实际硬件或模拟器身份与准备状态。已授权范围内的安装、启动、连接配置和转发由接入流程管理，不要求手机输入 deviceId、电脑 IP 或 Vilox 票据。Android/Harmony 只经 ADB/HDC 转发访问设备 loopback；iOS 模拟器使用本机 loopback，真机使用官方 CoreDevice 对精确 UDID 返回的已配对 tunnel。配置只含设备、App 范围、监听地址及 controller binding，不包含自建 mTLS 密钥；binding 标识日志归属，不充当认证凭证。平台确实要求用户操作时，只展示该必要步骤；本机 Engine 的 UDS 客户端权限另行核对。

**断线事实链**：平台枚举/原生探针→设备事实存储→工作区事件→Studio 卡片必须贯通，并以最终包实测断线识别时间上界。成功枚举后缺席的载体不能继续保持在线；枚举命令失败是“暂时无法确认”，不能判全部离线。实际控制程序不可达时禁止新输入；手机辅助 UI 退到后台不能单独判定控制不可用。

USB 拔除但同一设备已有验证过的 Wi‑Fi 控制链时，按各载体事实显示；不能盲切任意地址，不能把别台设备接成原设备，也不能把 USB 缺席等同整台设备离线。重连建立新连接世代，旧回调不能恢复旧控制权，未知动作不得自动重发；应查询原 inputId 的真实日志并按 §3 恢复。

**本地停止**：只在各平台相应能力已经验证后展示本设备的停止按钮。Android/Harmony 的本地围栏与 iOS App Group 等实现按 G1–G3 分别验收；按钮只请求拦截新输入，已执行动作仍需终止回执。不可为了状态展示强制安装一个独立配对 App；iOS 辅助 App 只有承载经验证的必要能力时才有保留价值，Runner 控制不依赖其心跳。

**无线与长连接**：无线保留为正式目标，逐平台验证同一设备的网络载体、拔线、断网和重连。Studio 的画面/进度流和被测 App 的 WebSocket/gRPC 是不同用途；后者是可选测试对象。移除独立 Mobile 心跳不会移除这些必要传输。代理和 Mock 只关闭本次拥有的资源，既有 8899 等服务不接管。

### 1.6 代码修复交接（Codex）

- MCP 提供的只读资源：运行列表、报告、失败摘要、证据引用（默认只有脱敏版本）。
- MCP 工具 `vilox_report_brief(runId, attemptId)`：在工作区生成 `.vilox/briefs/<id>.md`，内容是复现步骤、冻结用例版本、相关请求摘要、截图引用和失败检查项。**只写这一个文件，不碰源码。**
- 改代码由 Codex 在用户仓库里，用它自己的工具和用户授权完成。之后用户（或经策略允许的 MCP）发起新的运行来验证。
- 系统里**没有**自动闭环。修复提案也不会改变任何历史结论。

---

## 2. 整体技术路线

### 2.1 三条路线对比（保留取舍）

团队假设：3–4 人，其中至少 1 人熟悉移动原生开发；每端一台真机；本机为主。这是估算前提，不是用户给定的人力。

| | A 直接复用框架 | **B 自有宿主 + 窄协议设备端（推荐）** | C 设备农场 / 远程优先 |
|---|---|---|---|
| 底座 | Appium 及 XCUITest/UIA2/Harmony driver（具体兼容版本在 G6 固定）+ mitmproxy + 现成 runner + Electron | Go `vilox-engine`；三端自研窄协议设备端，可选择性复用 BSD/Apache 许可的独立组件；Node worker；Tauri | 中心协调器、每台主机一个 agent、设备池 |
| 输入回执 | 外层 W3C 回执不含本方案要求的持久 inputId/epoch；WDA 的已读事件路径实际等待原生 completion（见 §9），不能概括为只有传输 ACK（B05，[FBTouchActionCommands.m#L20-L38](https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Commands/FBTouchActionCommands.m#L20-L38)）；要更强的语义得在上游加扩展，长期维护 fork | 协议里定义 inputId、两份日志、设备本地围栏 | 与 B 相同，再加跨主机的租约 |
| 准入 | 可以在外层 broker 强制独占（Appium 的 claim 是尽力而为：C01，[session-claim-handler.ts#L63-L131](https://github.com/appium/appium-xcuitest-driver/blob/0aa0cccd36568e1bff65a62f68db9ce85fccd8db/lib/session-claim-handler.ts#L63-L131)，但外层可以弥补） | vilox-engine 是唯一受管入口 | 协调器 |
| Harmony | 核心在外部包 hypium-driver，本仓不可审（C15） | 官方 `@ohos.UiTest` 跑在测试 HAP 里 | 同 B |
| 依赖规模 | Node、Python、各驱动子进程 | Go 单进程、Node、三个设备端工程 | 最大 |
| 原型速度 | 最快（约 2–3 个月） | 中 | 最慢 |
| 推翻条件 | 团队不到 2 人，或交期不到 3 个月 → 选 A，逐能力明示回执强度，保留未知操作与停止限制；不能因换框架而假装得到更强保证 | — | 需要 10 台以上设备、多主机共享，或 CI 农场成为主线 → 在 B 的 API 上加协调层（B 的宿主 API 已按可远程设计） |

**为什么选 B，而不是"自写所以更确定"**：选 B 的理由是确定性语义要放进协议里（两份日志、设备本地围栏、终止回执的含义）。路线 A 同样可能用外层权威、扩展或窄 fork 达到部分合同；其实际维护面须在 G1–G4/G6 对照，不能先验断言一定比自研更大。B 的推荐基于窄协议和生命周期边界的可控性，原生查询/合成原语优先评估复用。

自研本身不带来任何确定性，所有保证都要通过 G1–G3 和故障注入验收来证明。

B 并不排斥复用：WDA（BSD）里可以独立出来的元素快照和查询辅助代码，可以按许可 vendoring 进 ViloxAutomation（保留许可声明），但不采用它的 HTTP 路由和 W3C 接口面。

### 2.2 关键技术选型

| 层 | 选择 | 理由 | 复用方式 |
|---|---|---|---|
| 宿主语言 | Go | 单宿主可执行文件（CGO/平台依赖由门验证）；网络和并发强；protobuf-go、protocompile 原生可用（B27、B30）；go-ios 可以作为备选库 | 自研 |
| iOS 启动与进程 | **默认用官方 Xcode 工具链**：`xcodebuild test-without-building` 启动预签名的 Runner，`devicectl` 查询设备和进程【门 G6】；go-ios（MIT）作为 G6 的备选 | Mac 本来就要求装 Xcode 才能签名；首选不自行构建 TUN/特权隧道控制，Apple 工具内部行为与各 OS 条件仍由 G6 实测；不据此声称无任何系统服务依赖。go-ios 的 go.mod 直接依赖包括 gvisor、quic-go、wintun、water、netlink、goproxy、go-codesign 等（[go.mod](https://github.com/danielpaulus/go-ios/blob/ca2c56d2c294ff702cadf4821edd30b069d3a264/go.mod)），要采用就得在 G6 用 `go list -deps` 核对 darwin 构建的完整依赖闭包和许可；本轮只读了 go.mod，没有核对 | 调用官方工具；go-ios 作为条件依赖 |
| iOS 设备端 | ViloxAutomation（Swift，XCTest） | 窄协议、设备端日志、本地围栏 | 自研；可 vendoring WDA 部分组件；参考 Argent 的命令状态机（B15） |
| Android 设备端 | Kotlin instrumentation，直接用 `UiAutomation`（平台 API） | 不透明重发（反例 C07）；手势作为单条命令执行 | 自研；参考 appium-uiautomator2-server 的会话校验（B23） |
| Android 画面 | scrcpy server（Apache-2.0，固定版本从源码构建） | 编解码和 PTS 跟控制分离（B24） | 直接用 |
| Harmony 设备端 | ArkTS ohosTest HAP，调用官方 `@ohos.UiTest`，经 hdc 启动 | 不依赖来源不明的 agent.so（C13、C14） | 自研；只借鉴 hmdriver 的机制（无根 LICENSE，不复用） |
| 网络面 | Go 标准库 `net/http`、`crypto/tls`、`x/net/http2`，自写 CONNECT/MITM 和连接归属层；go-mitmproxy（MIT）在 G4 作为对照 | 核心合同是"连接按接入时刻钉在归属和修订上、按绑定排空、证据计账"，需要直接控制 accept 和 H2 连接层。goproxy 的默认值不安全（B32）只是附带原因，不是理由；如果 G4 证明 go-mitmproxy 的 addon 和 stream 钩子（B10）能干净承载这些合同，就改用它的薄包装 | 自研为主，G4 复核 |
| Protobuf / gRPC | protobuf-go dynamicpb、protocompile | 保留 unknown、oneof、presence 信息（B30）；导入图冻结（B27） | 直接用 |
| 存储 | SQLite WAL/FULL；内容寻址的不可变证据 BLOB、元数据和事件在同一事务发布 | 单 Engine 写入；客户端通过 API 读取或缓存已封存报告，不直读数据库 | 当前驱动与版本见 `engine/go.mod` |
| 作者语言 | TypeScript（Node LTS，随包分发，实现时固定版本） | 类型能约束 op 协议；Codex 和前端生态；worker 进程隔离简单。比较过 Python：原生侧全部自研，所以 u2 和 Airtest 生态带来的优势不存在 | 自研 `@vilox/wright` |
| Studio 界面 | Tauri 2（WKWebView）加 React/TS；同一 React 构建的本机浏览器入口 | Mac App 经 Rust bridge；浏览器经同一个 Engine 的 loopback Web 入口代理 RPC/SSE，不取得 Engine token。远程 LAN 客户端不在当前入口范围；H.264、焦点与交互仍按 G5 验收 | 共用界面和 Engine |
| 手机辅助界面 | Android Compose、必要的 iOS 本地辅助能力、ArkUI | 权限准备、本地诊断及已验证停止；无独立配对 | 自研 |
| 视觉比较 | odiff（MIT）为默认比较器，looks-same（MIT）可选 | 比较策略显式，冻结在定义里（B19、B34） | 直接用 |
| 模型调用 | 宿主 `model` 模块统一网关，按 OpenAI 兼容和 Anthropic 两类 HTTP 接口加本地模型端点；结构化输出用 JSON Schema 校验 | 外发策略集中在一处 | 自研薄层 |

### 2.3 四种边界（一致清单）

**① 代码模块**（Go 包，单向依赖；事件经过叶子包 `events`，没有反向依赖）：

```
api → authz, orchestrator, authority, netplane, evidence, store, events
orchestrator → authority, netplane, evidence, model, workersup, store, events
authority → providers/{android,ios,harmony}, store, events
netplane → evidence, privacy, store, events
model → privacy, evidence(只读接口), store
evidence → privacy, store
workersup → store, events
providers/* → (外部工具适配：adb、hdc、xcodebuild/devicectl)
privacy, store, events → (无内部依赖)
```

**② OS 进程**：
- `vilox-engine`：每个 UID 一份，launchd 用户级 agent，OS 级单例锁。
- `vilox`：CLI，以及 `vilox mcp` stdio 桥接。
- `Vilox Studio.app`：Tauri 桌面壳。
- 本机浏览器：访问 `vilox-engine` 显式启用的 loopback Web 入口，不启动第二个 Engine；页面、RPC 和事件共用精确 origin。
- `vilox-worker`（Node）：每个 attempt 一个，收集阶段另起一个。
- 设备端：Android Vilox Mobile（辅助界面和 instrumentation）以及 scrcpy-server；iOS XCTest Runner；Harmony Vilox Mobile 与 ohosTest。仅保留执行、系统准备和已验证本地能力所必需的程序，不建立独立状态配对服务。

**③ 发布包**：只有一个 npm 包 `@vilox/wright`，内含作者 API、worker 运行时和 Flow 解释器，项目里以 devDependency 方式安装。Go 宿主不作为作者库发布。DMG 内只含一份 worker bootstrap；项目安装的 `@vilox/wright`、bootstrap 协议版本及内容哈希进入 RunDefinition，准入拒绝不匹配的组合，不在两个副本之间隐式回退。

**④ 用户安装交付**：

| 交付物 | 内容 | 签名 |
|---|---|---|
| `Vilox.dmg` | App，内含 vilox-engine、vilox、Node 运行时、worker bootstrap、匹配的 npm 安装包、`vilox-device.apk`、scrcpy-server、iOS 和 Harmony 设备端工程模板；adb/hdc/Xcode 由向导核对用户已安装的正式工具 | 当前本地候选使用显式选择的 Apple Development 签名；对外分发另需 Developer ID 和公证，尚未交付 |
| `vilox-device.apk` | 随 App 分发，向导经 adb 安装 | 我们的 Android 签名 |
| iOS XCTest Runner / 必要辅助模板 | 用户选自己的 Team 构建签名；不为手机状态配对强制增加 App | 用户的 Apple Team |
| Harmony HAP 组 | ArkTS 工程模板；向导引导用户用自己的证书和 profile 签名 | 用户的签名【门 G3】 |
| `@vilox/wright` | npm | — |

这里只有一种口径：内部 Go 模块是 ①，进程是 ②，npm 只有 1 个包，用户安装就是上表 5 项。

### 2.4 运行时图（流程，不是模块依赖）

```mermaid
flowchart LR
  subgraph Mac
    UI[React UI] -->|受限 command bridge| R[Tauri Rust]
    R -->|UDS + token| D
    CLI[vilox / vilox mcp] -->|UDS + token| D
    WEB[本机浏览器 / 共享 React 构建] -->|same-origin RPC / SSE| B[vilox-engine 本机 Web 入口]
    B -->|UDS + desktop token| D
    D[vilox-engine<br/>api·orchestrator·authority·netplane·evidence·model·store]
    D -. 监管 .-> W[vilox-worker 每 attempt 一个]
    W -->|op 端口 UDS + attempt token| D
  end
  D -->|已授权 ADB 转发 / 设备 loopback| A[Android Vilox Mobile]
  D -->|官方 Xcode / sim loopback 或精确 CoreDevice tunnel| I[iOS XCTest Runner]
  D -->|已授权 HDC 转发 / 设备 loopback| H[Harmony Vilox Mobile / ohosTest]
  A & I & H -->|仅按需启用的系统代理 HTTP/S| N[(vilox-engine netplane<br/>每设备一个端口)]
  N --> UP[(上游服务，显式出站，默认校验 TLS)]
  D -->|模型网关，按外发策略| M[(模型端点)]
```

**媒体路径**（预览不等于回执）：
- Android：scrcpy server 固定为视频预览模式，`control=false`、`audio=false`，不启动控制通道/剪贴板同步或自动改屏幕设置；所有输入仍经有日志的设备执行器。其 H.264 经 adb forward 到 vilox-engine，再通过一次性票据 WebSocket 推到桌面，用 WebCodecs 解码。
- iOS：Runner 截图流，帧率【门 G2】。
- Harmony：测试 HAP 截屏流，帧率【门 G3】。

三端帧率和延迟不同，界面上如实标出。scrcpy 当前源码只有 control=true 才创建 Controller，参数可明确关闭：[Server.java](https://github.com/Genymobile/scrcpy/blob/a60891aea193d92e7e5c3942700eca63f9d19a5f/server/src/main/java/com/genymobile/scrcpy/Server.java#L94-L117)、[Options.java](https://github.com/Genymobile/scrcpy/blob/a60891aea193d92e7e5c3942700eca63f9d19a5f/server/src/main/java/com/genymobile/scrcpy/Options.java#L422-L424)。G1 还要核对视频启动/退出没有未记账的设置或输入副作用。

### 2.5 权威与凭证边界

| 主体 | 凭证 | 范围 |
|---|---|---|
| 本机客户端（桌面、CLI、MCP 各自独立） | UDS（0600），加每个客户端一个 token，存在 Keychain | 按 scope：`view`、`control.manual`、`run`、`network.manual`、`evidence.raw`、`policy.admin`；MCP 的默认 scope 由项目策略决定 |
| worker | 每个 attempt 一个 token，经 UDS | 只能操作本 attempt 持有的设备和绑定；attempt 结束即失效 |
| 设备端 Runner / helper | 已授权的平台调试载体、精确设备/端点与协议/源码身份；不建立自有设备 mTLS，不创建每次接入的 Keychain 设备凭据 | controller binding、provider/journal、epoch 和连接世代共同约束归属；binding 不是认证口令 |
| 工作区 | 宿主数据库里的一个项目；token 可以限定在某些工作区 | 不用调用方自报的 cwd 判定归属（反例 AD17） |

**桌面桥**：WKWebView 不直连 UDS。Rust 侧仅暴露 allowlist 的异步命令，保存 Keychain/token 并连接 UDS，JS 不拿宿主凭据；媒体另用短期一次性票据。[Tauri 官方 command 文档](https://v2.tauri.app/develop/calling-rust/)提供这一桥接原语，具体权限边界仍需 G5/G7 验收。

**浏览器入口**：生产 Engine 同时配置 `--web-listen` 和 `--web-assets`，在显式 loopback 地址提供 `desktop/dist` 构建资源，以及同源 `/__vilox/rpc` 和 `/__vilox/events`。服务端核对 Host/Origin 并持有 desktop 客户端 token，页面不接收该 token。开发脚本 `scripts/ui-stack.py` 另起开发桥和 Vite，连接已运行的 Engine；它不代替生产入口，不启动第二个设备宿主。

**独立机制**：平台信任/调试授权与开发签名决定设备载体和程序是否可用；可选 HTTPS 抓包 CA 只服务 MITM；本机 Engine 客户端 token 与工作区证据加密密钥仍由 Keychain 管理。它们不属于设备配对，也不因设备自建 mTLS 移除而被删除。当前不提供任意 LAN 控制/状态 API；原生通道经平台适配器固定的调试端点，代理数据面按需绑定具体接口，见 §5。

### 2.6 统一 API 方法与最小责任面

所有客户端映射到同一份 `contracts/` 方法表，本机传输使用 UDS HTTP/JSON；非原生变更带请求幂等键，native 输入使用独立 inputId。权限在宿主执行，不相信 UI 隐藏按钮。

| 方法组 | 输入与产物 | 权限/限制 |
|---|---|---|
| device.list / readiness | 已观测库存和逐能力依据；不因查询而启动 Runner | view |
| device.prepare | 明确设备/产物/签名/权限范围，返回准备资源回执 | run 或 control.manual；不接管未知外部资源 |
| case.collect / freeze | 源码/数据/检查要求 → manifest 与不可变版本 | 可信作者代码；结构校验不伪装当前设备已就绪 |
| verification.submit / status / report | 需求、预期、设备、Mock、路径与上下文 → verificationId；状态和报告沿同一任务读取 | run/view；MCP 唯一智能验证入口 |
| run.start / cancel / status | Studio/CLI 对已冻结定义的底层执行与停止 | run；不作为 MCP 智能编排入口 |
| manual.open / stop / close | 明确 Hold、App 范围和观察 → 同一输入准入/审计 | control.manual；未知输入仍禁止后续输入 |
| input.reconcile | 原 inputId/实例/日志 → 追加核对事实 | 原资源主体；不重派、不复活 attempt |
| network.snapshot / activate / resume | schema/规则/归属修订 → activation/CAS 回执 | network.manual 或 run scope；等待切换 barrier |
| report.get / export / brief | 已封存报告、证据引用、诊断提案 | view；原始内容另需 evidence.raw |
| policy.update / baseline.accept | 具体策略/基线版本，保留操作者及摘要 | policy.admin；首版不交给模型自行批准 |

### 2.7 租约、世代、请求 ID、锁与重启

- **设备占用（Hold）**：`holdId` 加 `epoch`（设备权威世代，单调递增，持久化）。
  - 运行占用由宿主持有，不需要客户端续约。
  - 手工占用需要客户端每 10 秒续约，TTL 60 秒。客户端断开后进入"离线保持"5 分钟。到期时，如果没有未结算输入就释放；如果有，就转为宿主持有的"需要处理"，**永不因超时而释放**。
- **请求 ID**：非原生 API 变更用 `(principalId, workspaceId, method, clientRequestId)` 加 payloadHash。相同键/不同载荷返回 `409 IDEMPOTENCY_CONFLICT`；相同载荷只返回原结果，不重做变更。首版使用含不可变创建时间的 requestId，提交窗口 24h；过期返回 `410 REQUEST_EXPIRED`，查询返回结果或明确 expired。终态结果保留 7 天并可压缩为 tombstone，不能把已过期/已回收的 ID 当成新请求。未来时间超出允许时钟偏差也拒绝；未结算意图/关键资源记录不随结果期限回收。过期禁止的是重新提交变更，仍留存的未决记录可继续查询。原生 inputId 只有查询/核对，绝不重派。
- **调度与锁**：每台设备只有一个变更执行 lane；控制/fence/日志查询/诊断 lane 独立，不能排在卡住的 native 调用后。准入、注册在途及写盘有明确串行点；不得跨 native I/O、模型调用或网络排空持有全局锁/SQLite 写事务。多资源准入按 deviceId 的稳定顺序预订；资源不能同时取得时撤回已确认可撤回的预订并返回忙，未决资源继续保留。

- **事件**：宿主级单调 `seq`，持久化。SSE 支持 `Last-Event-ID` 续传，客户端重连时先取快照，再从 asOf 继续。
- **管辖范围**：只覆盖经过 vilox-engine、并携带当前 epoch 的输入。其他电脑、其他工具、人手直接点屏幕，都不在保证范围内，也不承诺能检测到。
  - 准备阶段会把观察到的冲突报为准备失败，例如端口被占用、Harmony UiTest 的 singleness 已被占用、Runner 启动失败。
  - 安装向导里会写明："接管设备前，请停止其他自动化工具。"不会去识别旧系统。

---

## 3. 原生确定性、错误与恢复合同

### 3.1 数据形状与责任

时间字段必须声明时钟与单位；单调序号、纳秒时间和业务 Protobuf 64 位整数使用十进制字符串或明确安全整数范围，不由 JS Number 静默舍入。不同设备的时钟不直接比较作因果证明。

以下是待实现的合同形状，最终由 `contracts/` 中的 JSON Schema 生成绑定和校验器；不是既有 SDK。

```ts
Device { deviceId, platformIdentityRef, platform, model, osVersion, alias,
         controllerBinding, bootIdentity?, readiness /*逐项状态/时间/证据*/ }
Capability { deviceId, operation, status, basis, probedAt, protocolVersion,
             certaintyMode:'device_journal'|'verified_tool_receipt'|'provider_ack_only' }
Observation { obsId, captureSeq, deviceId, epoch, providerInstance, appContext,
              viewport:{physicalSize,logicalSize,orientation,transform},
              window:{studioStart,studioEnd}, deviceTime?, afterInput?, afterSettled,
              contentHash, mask:'masked'|'unmasked'|'mask_unreliable' }
NativeInput { inputId, ownerId, deviceId, epoch, providerInstance, payloadHash,
              host:'planned'|'dispatching', journalInstanceId?, settlement, partial? }
Receipt { inputId, payloadHash, epoch, providerInstance, journalInstanceId?, seq?,
          outcome:'rejected_before_effect'|'native_settled_ok'|'native_settled_error'|
                  'in_flight'|'unknown', source, terminalBasis?, at }
CheckResult { obligationId, required, source:'ui'|'network'|'visual'|'backend'|'value',
              method:'deterministic'|'model_review', sourceStrength, evidenceRefs,
              status:'pass'|'fail'|'unverified'|'not_run', notRunReason?, afterUnknownInput,
              assertion? /*执行时的实际预期、来源要求和策略指纹*/ }
ResourceClosure { resourceId, kind, ownerScope, critical, requiredForVerdict, status:'pending'|'closed'|'failed'|'unresolved'|
                  'superseded', proofRef? }
Attempt { attemptId, runId, testId, deviceId, index, holdId, epochAtStart, bindingId,
          lifecycle, checks, certainty, evidence, cleanup:ResourceClosure[], headline }
```

每个 closure 标注 ownerScope（attempt/run/manual/studio）、control-critical 与 requiredForVerdict。Attempt 只等待自身范围；Run 最终还要核对运行持有的 Hold/传输绑定。释放本 Hold 的回执是释放结果，不反向成为它释放前的自依赖。敏感输入的 payloadHash 使用带密钥摘要或不含明文的固定 SecretVersionRef，公开报告不保存裸密码摘要，避免低熵秘密可被离线猜测；平台调试载体、端点绑定与本机密钥处理由 G7 验收。

### 3.2 日志、注入与终止语义

**宿主**先持久化 planned，再提交 dispatching，最后才允许任何设备 I/O。关键数据库写连接使用 FULL/WAL；提交失败不派发。该证明仅覆盖这一受管路径，不能约束作者绕开 SDK 或其他工具。

**设备端**的准入与日志是一组明确不变式：
1. 在同一短临界区内校验 controller binding、epoch、inputId/payloadHash，注册 admitted/in-flight 并 fsync；fence 更新也经过这组原子状态。完成注册后释放日志锁，再由唯一变更执行器调用平台 API。fence/查询有独立 lane，不能被 native await 长期堵住。
2. fence ack 只在其新世代持久化、所有前序已准入工作均已登记后发出。后续旧世代请求拒绝；已登记工作仍可能在途，ack 本身不表示它已结束。
3. 日志实例、连续序号与校验信息可核对；未确认条目不回收。达到 10,000 条上限就拒绝新输入，不通过淘汰未决项腾位置。损坏、缺页、实例变化或完整性不明时，查不到必须仍视为 unknown。
4. 写盘失败不得调用注入 API；回复明确的未注入拒绝。重复 inputId 只查询已有状态；载荷冲突拒绝。实例丢失后不把 unknown 当成新命令。
5. finished 仅在已验证的 native 终止条件成立后写入。超时、异常和 watchdog 不能自动写 finished；触摸序列还须满足该类型的终止/接触关闭合同，不能遗留活动接触再宣告结束；部分手势保留已发事件与接触状态，不能把手势称为原子/可回滚事务。

【源】Argent 的日志只有 64 条内存记录，缺失项会返回 notAccepted，不能作为跨重启的未发送证明（B15）。WDA 的一条事件路径会等待 `synthesizeEvent:completion`，其 class spinner 没有本地超时；这可以复用和验证，但不等于持久 inputId/epoch 或业务完成：
[原生 completion 路径](https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Utilities/FBXCTestDaemonsProxy.m#L106-L131)，[等待实现](https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Utilities/FBRunLoopSpinner.m#L25-L34)。

| 平台 | 待验证的终止依据 | 不推导出的结论 |
|---|---|---|
| Android | 每个事件的同步注入返回及完整手势的终止/接触状态；[官方 UiAutomation 文档](https://developer.android.com/reference/android/app/UiAutomation#injectInputEvent(android.view.InputEvent,%20boolean))描述同步选项和窗口容器动画/Surface 等待，G1 仍须验证实际版本与故障路径 | App 任意动画、异步业务和网络完成 |
| iOS | XCTest 真实事件 completion 及其错误/部分执行边界，G2 验证 | 通用 HTTP OK、进程死亡或超时不能代替它 |
| Harmony | UiTest resolve 的实际终止含义与部分输入语义，G3 验证 | resolve 不能未经验证就升格为完整 native 停止 |

每种 launch/terminate/reset/gesture 都要有“调用生产者→设备执行者→终止依据→资源关闭”表。只能由宿主工具执行且不经过设备日志的操作，采用专门 tool receipt/恢复合同，**不得**套用设备日志 missing 的 P-a 推论。未通过终止语义门的能力只能标为 provider ACK，不交付宣称可靠结算的自动执行；重选或限制该能力。

| 事实 | 可用依据 | 当前认知 |
|---|---|---|
| F0 从未派发 | 完整、未回滚的当前权威日志只有 planned，没有已提交 dispatching；损坏/旧备份恢复不适用 | not_sent |
| F1 可能派发 | dispatching，设备状态无法确认 | unknown_maybe_dispatched |
| F2 确认未注入 | 明确拒绝；或严格满足 P-a 的缺失项证明 | rejected_before_effect |
| F3 原生在途/终止未知 | admitted/injecting，没有可信 finished | unknown_in_flight |
| F4 原生终止、效果未观察 | 同实例的可信 terminal receipt | settled_ok / settled_error（错误不表示没有部分效果） |
| F5 已观察结果 | F4 后的新观察，或无前序输入的明确初始观察 | 独立记录观察/检查，不自动等于业务通过 |

### 3.3 停止、取消、清理和解除归属

| 事项 | 即时行为 | 完成依据 |
|---|---|---|
| 请求取消 | 宿主拒绝该运行的新输入，abort worker，要求设备持久化 fence | 请求已记账；尚未声称 native 已停止 |
| 取消活动手势 | 仅限 capability 已验证、能关联原 inputId 的 cancelActive，在原执行上下文计账；没有该能力则不盲发 up/cancel | 该特定取消原语的真实终止回执；不保证撤销业务效果 |
| 超时 | 已可能派发的原请求记 INPUT_UNCERTAIN；明确未准入或完整日志证明 F0 的请求保持 not_sent/拒绝；停止后续准入。默认再等 20 秒结算窗口，过后保留未决 | 迟到终止证据可核对，等待时长本身不是证明 |
| critical closure | 旧输入生产者、在途命令、仍能发出受管输入/流量的绑定、forward、stream 等资源分别关闭或核验 superseded | closed，或有具体 fence/新启动世代等有效替代证据；failed/unresolved 保留归属和处理入口 |
| noncritical closure | 预览缓存、临时导出等失败独立报告 | 控制关键事实均满足时可释放设备，失败记录不抹除；requiredForVerdict=true 的失败仍影响标题，可选项只附注 |
| 解除 Hold | 所有未知输入已得到允许重新准入的依据，且关键资源均闭合/有效替代 | 独立 release receipt；不能用“失败也结束”代替 |

fenceSeq 只能替代其已证明失效的准入/生产者资源，不能作为仍在途 native 命令的终止证明。

界面依次显示执行中→停止中→已停止，或“运行已结束·设备需要处理”。终止、效果、证据与资源状态分别保留，失败/取消不互相覆盖。

### 3.4 恢复状态机

```text
空闲 → 占用 → 收尾 → 关键 closure 闭合 → 空闲
           ↓ F1/F3 或关键 closure 未决
         已隔离（拒绝所有受管输入，允许有限诊断/观察）
           ↓ 持久化 fence + 核对日志/资源
         核对中 ──P-a 成立且关键 closure 闭合──→ 新 epoch 空闲
           ↓ 仍在途/日志不完整/不可达
         需要处理 ──重新连接──→ 核对中
           ├─P-b 成立且关键 closure 闭合──→ 新 epoch 空闲
           └─P-c 人工核对记录──→ attested_fenced（仍禁止受管输入）
```

**P-a**：同一完整持久日志、唯一受管注入路径及上述原子 fence 不变式均成立；所有已登记命令有可信终止依据，关键资源已闭合。只有在此基础上，缺失的 inputId 才能证明围栏前未注入、围栏后不能再准入。日志实例变化/缺页/损坏、tool-only 操作或任何仍在 injecting 的条目都使此路线不可用。fence ack 或普通 barrier 不单独证明 native 停止。

**能力未过的处理**：某平台只得到 provider ACK 时，不把每次正常输入都假装 settled 再让用户重启恢复。该能力不能进入本方案的可靠自动化模式；Phase 0 必须重选原语/底座或明确降为观察能力。三端控制/无线目标是否达成按实际门结果判断，缺失的平台仍记未完成。

**P-b**：先阻止旧宿主/worker/转发生产者再发输入，清点其归属，再核验可信 bootIdentity 确实改变并建立新绑定。设备重启清除旧系统队列，不清除尚在外部宿主排队的生产者，也不撤销后端业务副作用。Android boot_id、iOS/Harmony 对应信号分别由 G1–G3 验证；没有可靠信号就不声称本路线可用。原 attempt 的未知效果不反向改成未发送。

**P-c**：只保存 `AttestationRecord{who,at,choices,note}`，可申请明确的重启/准备操作；不改变 epoch、不解除 fence、不用于自动运行/探索/MCP或人工画布输入准入，不使 CI 变成 0。首版不提供弱保证的 manual-maintenance 输入模式；这样避免把人工声明误作技术证明。以后若增加，须作为显式独立能力重新设计，不属于当前方案。

**迟到证据**：可信的同 providerInstance/journalInstanceId/inputId/payloadHash 回执可追加 reconciliation，更新当前结算认知，并在关键资源闭合后解除隔离；已关闭 attempt 和原 unknown 事件不改写，不复活旧运行。新的设备世代允许新计划，绝不自动重放旧输入。

### 3.5 恢复事件示例（T3 场景的简化版）

```
12:02:10 i3 planned → dispatching(落盘) → 写入 adb forward
12:02:11 adb 无线断开；20s 结算窗口开始
12:02:31 窗口到期 → i3 unknown_maybe_dispatched，原调用返回 INPUT_UNCERTAIN；设备→已隔离；W4 后续输入返回 INPUT_FENCED
12:02:40 同一身份的原生控制载体重新核验可达；只查询原 inputId 并请求 fence(e2→e3)
12:02:41 设备日志回执 fence@seq 812；日志里 i3 = finished ok @seq 811
12:02:41 i3 → settled_ok（来源 device_journal, reconcile）；关键资源核对也闭合后设备→空闲 e3
         T3 attempt 结论保持"未决"（它在 12:02:31 已因未知结束），报告追加核对记录
```

如果原生控制载体仍不可达：设备停在"需要处理"。用户可以重连（回到核对中）、申请重启并核验（P-b），或记录人工核对（P-c，仍隔离）。

### 3.6 能力与准备分别证明，不静默降级

每一级准备都有独立探针和证据，诊断详情逐项可查；默认设备卡片显示面向任务的状态：
1. 调试信任：adb 显示 `device`，hdc 已授权，iOS 已配对且开启开发者模式。
2. 设备端程序：已安装，签名有效，版本与宿主匹配。
3. Runner 可执行：启动成功；诊断 ping 不注入，取树/截图分别确认。输入能力在明确获准的 Vilox Demo 上验证，不能用“no-op 输入”冒充无副作用或验证全部手势。
4. 无障碍或系统开关已开，但 3 不成立时，显示"设置已开启，但测试程序没有响应"。
5. 可选网络：仅在开启抓包/Mock 或用例需要时核对 CA：已安装；"完全信任"由用户自查；"目标 App 完成过 TLS"要看 §5 的 L3 证据。三者分开显示。

平台不支持的能力（比如 iOS 没有 `reset.appData`）在定义校验时检查静态支持范围，并在运行**准入**阶段核实实际能力后拒绝，或者走用例里**事先声明**的替代方案，例如 `reset: { ios: "reinstall" }`，并在报告中写明"iOS 重装不清除钥匙串"【推，平台常识，需 G2 验证】。

IDB 源码就是这样做的：已知会静默失效的通道，在能力层直接拒绝（C10，[SimulatorIndigoHIDTransport.swift#L113-L127](https://github.com/facebook/idb/blob/ae6f25256f48bfa48a0f302801cbc682914c2c4b/FBSimulatorControl/HID/SimulatorIndigoHIDTransport.swift#L113-L127)）。

---

## 4. 作者模型、执行引擎与判定

定位与画面还需固定 app/window、captureSeq、方向及物理/逻辑坐标变换。坐标输入在注入前检查来源观察的新鲜度和几何上下文；不匹配则拒绝并重新观察。纯内容 hash 不等于新采集身份，泛化的 stale/not-hittable 异常可能发生在自动滚动或部分动作之后，不能直接归为未生效。

### 4.1 代码与 Flow

- **Flow（YAML）**：录制和探索的产物，适合人工编辑。由 worker 里内置的解释器执行，发出的 op 和代码完全相同。可以单向导出为 TS。
- **智能验证入口**：Codex/MCP 直接调用 `verification.submit`，Engine 保存请求与目标，复用冻结定义或生成可复核草稿；`verification.status` 和 `verification.report` 读取同一任务。用户不需要把这些内部步骤拼成第二套编排语言。
- **上下文来源**：请求可以带 `mock`、`userPath`、`expected` 和明确的 `documentRefs` 需求/协议资料。Test 不解释被测 App 源码或隐式知识目录；源码与研发知识由 Dev 使用，Test 消费其生成的测试资产。原始测试资料按实际内容保留，不引入脱敏快照。当前产品分工以 FINAL-VILOX-ARCHITECTURE.md 为准。
- **代码（TS）**：用于复杂逻辑、数据矩阵、后端 fixture。代码里可以调用 `flow("login.flow.yaml", params)`。
- **收集**：收集 worker C0 没有设备权限，它执行模块顶层代码、注册测试、展开 `test.each`，输出 manifest。manifest 包括：testId（文件、标题路径、行哈希）、必选和可选检查项、平台、reset 要求、网络范围哈希、源码图哈希。
- **冻结**：把源码模块图打包成一份内容寻址的快照（实现时用 esbuild 一类打包器，版本固定），连同 manifest、配置、全部 data.* 数据资产哈希、Mock 集、descriptor 集和作者 runtime 版本一起，生成 RunDefinition 哈希。attempt 内的 data.* 只读该快照，不回读工作目录 CSV；缺失或内容不符判定义不一致。
- **attempt worker 只加载同一份快照**，重新注册测试后，必须与 manifest 中对应条目的哈希一致。不一致时 attempt 判为"定义不一致"，结果为未完成。
- **信任边界**：作者代码是用户的本地可信代码，以用户身份运行，**不是沙箱**。worker 只拿到 attempt token，能调用的设备和网络操作只限 op 端口；但它自己发起的任意网络和文件访问不受拦截。文档里写明这一点。

### 4.2 作者 API 示例

```ts
// vilox.config.ts
import { defineConfig } from "@vilox/wright";

export default defineConfig({
  app: {
    android: { package: "com.example.shop" },
    ios: { bundleId: "com.example.shop" },
    harmony: { bundleName: "com.example.shop" },
  },
  devices: { android: "pixel-8", ios: "iphone-15", harmony: "mate-60" }, // 别名 → 硬件ID 绑定，不按偏好替换
  run: {
    install: { android: "builds/shop.apk", ios: "builds/shop.ipa", harmony: "builds/shop.hap", when: "once-per-run" },
    retry: { max: 1 },                    // 重试前提见 4.4，无 reset 能力则不重试
    timeouts: { test: "3m", inputSettle: "20s", lifecycleSettle: "3m" },
  },
  secrets: { testPassword: { ref: "keychain:vilox/shop-test-password" } }, // 只存引用
  network: { mockset: "mocks/shop.mockset.yaml" },
  policy: { flaky: "strict", unattendedBorrowManualNet: false },
});
```

普通原生输入默认以 `inputSettle: "20s"` 等待结算；安装和 reset 使用独立的 `lifecycleSettle: "3m"`，覆盖官方安装工具的两分钟预算及身份核对。两项在收集时写入冻结配置，各自显式设置优先，最大五分钟；手工控制和固定校准也使用同样的分类默认值。超时仍保留原操作的未知效果，不重放、不据缺席释放设备。

```ts
// tests/home.vilox.ts
import { test, expect, fixture, data } from "@vilox/wright";

// test 级 fixture：每个 attempt 单独 setup / teardown；不存在 worker 级或 suite 级 fixture
const account = fixture("account", async ({ backend, secrets, row }, use) => {
  const u = await backend.post("/qa/users", {
    tier: row?.tier ?? "basic", displayName: "林同学", password: secrets.testPassword,
  }); // 示例测试后端返回 id/username/displayName；SecretRef 由宿主在获准字段内解析
  try {
    await use({ id: u.id, username: u.username, displayName: u.displayName, password: secrets.testPassword });
  } finally {
    await backend.delete(`/qa/users/${u.id}`);                  // teardown 结果写入 ResourceClosure
  }
});

test("登录后首页显示姓名", {
  requires: { "首页姓名": "ui", "首页接口命中": "network" },     // 必选检查项及可接受的证据来源，冻结
  reset: { android: "app-data", ios: "reinstall", harmony: "reinstall" },
  network: { scope: "home-v3" },                               // attempt 级的不可变规则范围
}, async ({ app, ui, net, use, signal }) => {
  const acct = await use(account);
  await app.launch();
  await ui.tap({ id: "login" });
  await ui.type({ id: "username" }, acct.username);
  await ui.type({ id: "password" }, acct.password);            // 宿主已知明文，证据中精确替换
  await ui.tap({ text: "登录" });
  await net.expectHit("首页接口命中", { rule: "home", within: "10s" });
  await expect.ui("首页姓名", { id: "greeting" }).toHaveText(acct.displayName);
  if (signal.aborted) return;                                  // 取消信号；所有 op 也会自动响应取消
});

test.each(data.csv("data/tiers.csv"))("等级 $tier 的徽章", {
  requires: { "徽章": "ui" },
  reset: { android: "app-data", ios: "reinstall", harmony: "reinstall" },
  network: { scope: "profile", vars: (row) => ({ tier: row.tier, label: row.label }) }, // 收集时展开并冻结
}, async ({ app, ui, row, use }) => {
  const acct = await use(account);
  await app.launch();
  await ui.tap({ id: "login" });
  await ui.type({ id: "username" }, acct.username);
  await ui.type({ id: "password" }, acct.password);
  await ui.tap({ text: "登录" });
  await expect.ui("徽章", { id: "badge" }).toHaveText(row.label);
});
```

```yaml
# flows/login.flow.yaml（录制产物）
case: 登录后首页
requires: { 首页姓名: ui }
inputs: { username: string, expectedName: string }
steps:
  - launch
  - tap: { id: login }
  - type: { id: username, valueFrom: username }
  - type: { id: password, secret: testPassword }
  - tap: { text: 登录 }
  - check: { id: 首页姓名, ui: { id: greeting, text: { equalsFrom: expectedName } } }
```

- 上例后端是干净测试 fixture 的协议示意，不是已提供的业务接口；配置允许的测试域、清理和数据 reset 后才能使用。`secrets.*` 在 worker 中是不可解引用的 SecretRef，仅宿主在允许的注入/后端字段内解析，不返回明文。CSV 每行也须自建所需账号/登录前提，不继承前一行。
- `expect(value)` 这类纯值断言的来源记为 `value`。它只有在检查项显式声明来源为 `value` 时才能满足该检查项，报告里显示为"作者值检查"。
- 只由 `value` 来源或 `method=model_review` 满足的用例，**不能**显示为业务通过，判为未决，原因是"缺少可判定的业务检查"。
- 没有 `business:true` 这种运行时开关。

检查预期与结果在同一 CAS 写入 CheckResult；未运行项没有执行断言。`model.review` 只接受 attemptId/obligationId，从该项已保存的实际预期和当前可外发证据生成只读复核。缺失预期、隐私策略改变及不支持的证据来源不能补推为可复核；复核结果不改写封存 verdict。

### 4.3 op 端口

- worker 和 vilox-engine 之间走 UDS，每条连接携带 attempt token。
- 输入类 op：`launch`、`terminate`、`tap`、`type`、`swipe`、`key`、`gesture`。
- 观察类 op：`observe(screenshot|tree)`、`wait`（只反复观察，不反复输入，参考 B18）。
- 检查类 op：`check.*`、`net.expectHit`。
- 外部类 op：`backend.*`，经宿主记录请求和响应的哈希；变更超时记 unknown_effect，不盲重试。清理未确认时保留依赖该 fixture/外部资源的归属，不能视作 teardown 完成，也不必全局锁住其他设备。

一个输入 op 在宿主侧依次经过：准入（围栏、epoch、预算）→ planned → dispatching → 设备 → 结算。worker 区分 `settled_ok`、`settled_error`、`rejected_before_effect`、`INPUT_UNCERTAIN{inputId,settlement}` 和 `INPUT_FENCED{notAdmitted:true}`。**不存在**"自动重试输入"。

### 4.4 三个测试加一次重试的完整推演（Android，设备 A）

T1 登录、T2 首页 Mock、T3 资料编辑，`retry.max=1`。以下是设计推演，未运行。

1. **提交**：`vilox run --case home`，带 clientRequestId，选择用例/源码与数据版本，登记收集作业。
2. **收集并冻结**：C0 解析模块图、数据并注册 T1/T2/T3 与检查项，无设备权限；退出后把快照、manifest、配置、MockSet v12 和 descriptor 集冻结成 RunDefinition 哈希 D。之后才进入设备准入。
3. **准入**：
   - 按设备 ID 顺序取 Hold H（epoch e1）。
   - 运行取得设备 A 端口的**传输绑定** RB（owner=run）。如果 A 上有手工会话 M，处理方式见 §5.2。
   - 执行运行级资源：安装 APK（once-per-run），记录回执。
4. **T1**（attempt a1）：
   1. 网络绑定切到范围 S(T1)，生成新的绑定修订 b1（切换协议见 §5.3），回执。
   2. 起 worker W1，W1 重新执行模块顶层代码；`account` fixture 调用后端创建用户，来源 backend。
   3. 输入 i1 到 i6 全部走两份日志并结算（F4）。
   4. 检查项"首页姓名"pass，来源 ui，带一个 afterSettled 观察；"首页接口命中"pass，来源 network，带 flowId 和 b1。
   5. fixture teardown 删除后端用户，回执。W1 退出。
   6. 宿主执行声明的 `reset app-data`（`pm clear`），回执。
   7. T1 判为通过。
5. **T2 第一次**（a2）：
   1. 绑定切到 b2（范围 S(T2)）。
   2. W2 起来后**自己重新登录**（它自己的 fixture 和步骤），不依赖 T1 留下的任何状态。
   3. "首页接口命中"pass，"首页姓名"fail。
   4. teardown 和 reset 都有回执，输入全部结算。
   5. 重试三项前提都满足：输入全部结算、closure 全部 closed、reset 已执行且有回执。
6. **T2 重试**（a3）：
   - 起**全新的** W3，不继承 W2 的任何内存。
   - 网络范围是同一份冻结定义，但绑定身份换成新的 b3。
   - App 状态来自 a2 之后的 reset，不来自新进程。新起进程只说明作者内存是干净的，不代表 App 或后端被重置；后端状态由 fixture 自己负责。
   - 两项检查都 pass。T2 判为"通过（不稳定）"：a2 的失败保留在报告里。
7. **T3**（a4）：W4 执行到 i3 时 adb 断开，后续同 §3.5。
   - 结算窗口到期后 i3 未知，W4 收到 INPUT_FENCED，作者代码可以 catch，但再也发不出输入。
   - 之后的检查项照常记录，但 `afterUnknownInput=true`。
   - fixture teardown 照样执行（后端删除不依赖设备）。设备侧 reset 被跳过，因为设备已隔离，closure 记为 `unresolved`。
   - T3 判为未决，不重试。
   - W4 退出不影响 i3 的归属：i3 归宿主权威所有。
8. **收尾**：
   - 释放 RB，并封存流量快照（清单、哈希、丢弃和截断计数）。
   - A 如果仍在"需要处理"，Hold 转为宿主持有。
   - 如果 A 上之前借用了手工会话，只有相关关键原生/流量资源闭合后才按 §5.2 恢复；否则保持暂停并显示等待结算，规则不丢失。
9. **运行标题**：未决（T1 通过、T2 通过（不稳定）、T3 未决），CLI 退出码 2。

### 4.5 模型的角色与机械约束

| 角色 | 可用工具 | 上下文 | 约束 |
|---|---|---|---|
| 规划（探索、`agent.act`） | 观察、提议动作（受 JSON Schema 约束的动作类型）、wait | 脱敏截图和树、目标、近 N 步公开记录 | 每个动作都走同一条准入路径；已隔离时宿主直接拒绝；不设置模型套餐、token/费用配额或调用/墙钟限额；服务端超限返回失败 |
| 只读复核 | 只读证据引用 | 冻结的检查项文字、指定的证据；不包含被审对象的自述 | 输出不合 Schema、超时或异常，一律判 `unverified`，fail-closed（反对 Artemis 的 fail-open：AR2，[checker.py#L79-L119](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/agents/checker/checker.py#L79-L119)） |
| 诊断 | 只读报告和证据 | 失败的 attempt | 只生成文字和 brief，没有任何设备工具 |

- 格式错误直接返回失败，不隐式重问模型或补发输入。
- 模型给出的 finish 或 done 只是一条事件，不是结论（C18、C24、C25；A38 finalrun）。
- **私有思考不持久化、不展示**。只保存结构化输出、≤300 字的"公开说明"字段、工具调用和证据引用。
- 错误日志不序列化任何设置对象（反例 B11，`runAgent.ts:206`）。

### 4.6 冻结定义、执行审计、回放缓存

| | 冻结定义 | 执行审计 | 回放缓存 |
|---|---|---|---|
| 内容 | RunDefinition、CaseVersion、manifest、MockSet、descriptor、基线 | intent、两份日志、回执、观察、流量、检查结果、closure | v1 **不做** |
| 存储 | 不可变，内容寻址 | 追加写；迟到证据可以追加，但不改写已有内容 | — |
| 用途 | 唯一可以执行的东西 | 唯一的事实来源 | 将来如果有性能需要，只作为"提议"，走同一条准入和回执管线（B21），未知输入会同时阻断缓存和模型兜底；delta 只用作准入启发（A34），不能替代检查项 |

### 4.7 判定：五个维度与标题

**判定顺序**：先保留有效 fail；再检查未知输入/关键资源/未完成的结算；再处理取消、准备失败、目标无进展及全部 skip；其余必选 unverified/not_run、证据缺失或无可判定业务来源记未决；最后分 flaky 与通过。主动取消造成的 not_run 不被更早的“任意 not_run”分支吞掉。用例合并先折叠允许的完整重试链，历史失败保留并标 flaky；运行再在用例×设备最终标题中按未通过 > 未决 > 未完成 > 不稳定 > 通过聚合。探索单列。

| 标题 | 条件（attempt 级先算，再按用例×设备合并） | 退出码 | 颜色 / 图标 |
|---|---|---|---|
| 未通过 | 某必选检查 fail，且 `afterUnknownInput=false`。之后发生的未知输入、取消、清理失败都**保留为附加标记**，不抹掉这次失败 | 1 | 红 ✕ |
| 未决 | 没有有效的 fail，并且满足任一条：非取消/skip原因的必选检查 unverified 或 not_run；fail 发生在未知输入之后；确定性有 unknown；人工核对后仍无可信结算依据；必需证据缺失或截断；关键或 requiredForVerdict 的清理 unresolved/failed（可选缓存清理失败仅附注）；没有任何业务来源的检查项（"未验证"） | 2 | 琥珀 ◐ |
| 未完成 | 取消、预算耗尽、准备失败、定义不一致、宿主中断，并且没有有效的 fail，也没有未知输入；全部 skip 也算这一类（"全部跳过"） | 3 | 灰 ○ |
| 通过（不稳定） | 最终一次 attempt 干净通过，但之前有失败的 attempt | 默认严格：4；`--allow-flaky` 时为 0 | 琥珀 ◐ 加紫色“不稳定”标记（非干净绿色） |
| 通过 | ≥1 个满足声明来源强度且 method=deterministic 的业务来源（ui/network/visual/backend）必选检查，所有必选检查都 pass，确定性、证据、清理都干净 | 0 | 绿 ✓ |
| 探索完成 | `vilox explore`；产出草稿和发现 | 0（只表示生命周期完成） | 蓝 ◇ |

宿主不可达、参数错误这类调用错误，退出码 ≥64。

**可执行的优先级**（判断当前 scope，历史已闭合的不稳定 attempt 在重试链合并时保留）：

```text
有效必选 fail                                  → 未通过
未知输入 / 关键资源未决 / 尚无结算依据的人工核对    → 未决
取消 / 准备失败 / 预算耗尽 / 定义不一致 / 宿主中断 / 全部 skip → 未完成
其余必选不通过或未运行 / 必需证据或清理缺失 / 无业务来源 → 未决
合规重试链先失败后最终干净通过                    → 不稳定（严格非0）
其余所有必选通过且结算/资源/证据条件满足            → 通过
```

**真值表（关键组合）**：

| 情况 | 标题 |
|---|---|
| 0 个检查项 | 未决（未验证） |
| 全部 skip | 未完成（全部跳过） |
| 必选证据截图丢失 | 未决（证据不完整） |
| 可选检查 fail，必选全部 pass | 通过，报告里标"可选检查 1 项未通过" |
| 用户取消，之前有一项有效 fail | 未通过，附"已取消" |
| fail 之后清理失败 | 未通过，附"清理未完成"，设备可能需要处理 |
| 未知输入之后 fail | 未决 |
| 有效 fail 之后又发生未知输入 | 未通过，附"有未确认操作" |
| 重试后通过 | 通过（不稳定），严格模式退出码 4 |
| P-c 后请求新运行 | 设备仍隔离，不能运行；没有任何转为退出 0 的策略开关 |

结束或释放运行不会改写任何历史检查（参考 B39：Artemis 的 task_status 为 completed 时，tests.failed 可以 > 0，[checkpoints.py#L1139-L1218](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/graph/checkpoints.py#L1139-L1218)）。

### 4.8 reset 是声明的能力，不是通用操作

| 能力 | Android | iOS | Harmony |
|---|---|---|---|
| `app-data` | `pm clear`（经 adb） | 不支持（冻结时拒绝） | 不预设通用清数据命令；只有 G3 验证过的专用 test hook 才声明支持，示例默认用 reinstall |
| `reinstall` | 卸载后安装 | 卸载后安装（钥匙串可能残留【推】） | 卸载后安装 |
| `backend` | 作者 fixture 负责，来源 backend | 同左 | 同左 |

每次 reset 都有回执。没有回执就不允许重试。

---

## 5. 网络、协议、身份与证据

### 5.1 证据分级与身份

| 级别 | 事实 | 不证明 |
|---|---|---|
| L1 监听就绪 | 宿主端口健康 | 任何设备流量 |
| L2 经设备端口的连接 | 源地址与登记的地址一致；这是路由归属 | 设备或 App 身份（IP 可以伪造） |
| L3 此连接用工作区 CA 签发的证书完成了 TLS | 这条连接的客户端接受了握手 | 某个 App 或系统"信任"该 CA（客户端可能根本不校验证书） |
| L4 规则命中 | flowId、规则修订、绑定 ID | 业务正确 |
| L5 业务检查 | 独立的检查项 | — |
| 可选 A：App 埋点身份 | debug 构建接入一个拦截器，携带启动参数里注入的每 attempt 令牌头 `X-VILOX-Attempt` | 只对接入埋点的 App 成立 |

界面上写"经 Pixel 8 的代理端口"，不写"来自 App"。

**代理鉴权模式**：
- 默认：明确选定网卡、每台设备一个端口、源地址过滤。这只是缓解，不是身份。
- 可选：在平台支持代理用户名和密码的地方，开启每设备一份的 `Proxy-Authorization` 凭证。iOS 的 Wi‑Fi 手动代理有鉴权字段【推，G4 验证】；Android 的系统 Wi‑Fi 代理设置界面没有鉴权字段【推】。
- 将来：认证隧道（VPN 或 NetworkExtension），不是默认路线。

控制面的 TLS（§2.5）和 App 流量路由是两个平面。

**出站**：上游路由显式指定，不读环境变量里的代理设置，默认校验上游 TLS。拦截用的 CA 和出站信任库分开（B32）。

### 5.2 手工网络会话与自动测试的冲突

**手工会话 M 的生命周期**：创建 → 活动 → 暂停（被借用）→ 恢复 → 结束。
- 只有操作者显式结束才会结束。
- 客户端退出、测试中止、设备释放，都不会结束它。
- 状态完全由 vilox-engine 持有。vilox-engine 崩溃/升级后先恢复持久化的配置意图，核对端口归属、规则和准入后才恢复新连接；旧连接不能复活，中断与未确认请求显示为缺口，不宣称无损。端口被其他主体占用时停在待处理，不杀未知进程、不暗换端点。
- M 带一个 `generation g`。操作者每次修改规则都会生成新修订，g+1。

**冲突策略**：
1. **默认：忙则拒绝**。准入返回"手工网络会话占用中"，运行进入等待，不判失败。CI、MCP 等无人值守入口直接返回忙，退出码 3（未完成，原因"网络占用"）。
2. **交互式显式借用**：
   1. 桌面或 CLI 上由人确认。
   2. M 的缓冲先封存成手工快照。
   3. 宿主记下 `expected g`，M 进入暂停。
   4. 运行绑定通过 §5.3 的切换协议激活。
   5. 暂停期间，操作者仍可以编辑 M 的规则，修改进入 g+1 的待生效修订。
3. **恢复（CAS）**：
   - 先确认相关受管输入生产者和旧绑定关键资源已闭合；若未知 native 工作仍可能产生输入，M 保持暂停、保留配置并提示，不自动重绑。满足前提后，按 **M 的最新修订**恢复，绝不回写成借用时的旧版本。
   - 恢复用 CAS(`expected` = 最新 g)，避免覆盖操作者后来做的修改。
   - 恢复回执只证明"配置已恢复、监听健康"，不证明 App 有流量，也不证明业务正确。
   - 恢复失败时 M 保持暂停，规则保留，并提示用户。
4. **没有**叠加模式，也没有静默覆盖。项目策略 `unattendedBorrowManualNet` 默认 false。

### 5.3 绑定切换：连接和流的准入边界

- **归属层级**：运行持有设备端口的**传输绑定**。每个 attempt 持有一份**不可变规则范围**（scope snapshot）。每次切换生成一个新的 `bindingId`。
- **切换步骤**：
  1. 预备 B2：校验规则和 schema 闭包。
  2. 在时刻 T 原子替换"准入指针"。T 之后 accept 的连接钉在 B2 上；T 之前 accept 的连接永远属于 B1，已经读入的请求字节按 B1 处理。
  3. 排空 B1：
     - HTTP/1.1 空闲的 keep-alive 连接立即关闭；正在处理的请求最多等 5 秒，超时就 reset，flow 标记为 `terminated_by_switch`。
     - HTTP/2 发 GOAWAY，客户端会新开连接；已有的 stream 最多等 5 秒，然后 RST。
     - WebSocket 和 gRPC stream 在切换时关闭，标记 `incomplete`。
  4. 封存 B1 的证据，写入关闭统计。
  5. 只有 B1 已排空或明确终止、旧缓冲封存且关键资源可核对，才发布 activation receipt `{from,to,T,drained,terminated,ready}`。B2 预备期间不允许新 attempt 发送原生输入；早到连接保持待激活或明确拒绝，不偷偷用旧规则。旧 TCP/RST 不撤销已到上游的业务副作用，reset/fixture 前提另证。
- 断言型运行里，L4 规则命中只统计钉在当前 attempt 绑定上的 flow。

**进程形态**：netplane 放在 vilox-engine 进程里。
- 理由：归属的权威和数据面在同一进程，没有跨进程原子性缺口。
- 风险：协议解析出错会影响设备权威。缓解：每个连接一个 goroutine 并 recover，内存、连接和捕获量设上限；recover 无法处理 OOM、致命 runtime 错误或整个进程退出。
- 重新拆分的条件：故障注入验收（§8）发现网络面的异常会拖垮设备通道，就把它拆成受监管的 `vilox-net` 进程。

### 5.4 协议支持分层（不会把待实现的写成已支持）

| 层 | 内容 | 阶段 |
|---|---|---|
| 一期 | HTTP/1.1、HTTPS（MITM）、HTTP/2（ALPN）；gzip、deflate、br 解码；请求和响应 Mock、延迟、错误注入；WebSocket 帧完整保存为受保护证据（方向、序号、opcode、payload、关闭状态） | 已落地：`engine/internal/netplane` |
| 一期 | gRPC unary：按 service/method 匹配；Mock 使用冻结的 descriptor；5 字节帧头；`grpc-encoding: gzip`；trailers、完整哈希/长度和有界展示 | 已落地：`engine/internal/netplane` |
| 一期 | Protobuf over HTTP（声明消息类型）；保留原始 wire 证据后做 descriptor-aware typed patch（设置、清除、显式切换 oneof）；保留 unknown 字段和 presence（B30）；JSON 只用于展示 | Phase 3 |
| 1.x | gRPC stream 的消息级改写、HTTP/3/QUIC 和 WebSocket 消息 Mock | 保持明确限制；当前只做完整观察和 unary 改写 |
| 不支持 | gRPC stream 改写；HTTP/3 和 QUIC（流量本来就绕过 HTTP 代理）；证书固定的 App；zstd 等未知编码上的改写 | 准入阶段拒绝，或只做不透明观察 |

- **wire 保真范围**：原始字节单独保存；patch 后重编码承诺声明的消息语义、presence/oneof/unknown 字段策略，不承诺原始字节顺序、重复字段编码形态完全不变。
- **来源要求**：CheckResult 同时保存 source 与 method/sourceStrength。L2/L4 只能满足冻结时允许 route-only 的路由/规则检查，不能充当要求目标 App 身份的检查；未知或缺失来源返回 unverified。
- **schema 冻结**：用户提供 .proto 根文件和工作区内的导入路径。用 protocompile 加受控 accessor 编译，不访问工作目录之外的文件系统（B27，[resolver.go#L116-L161](https://github.com/bufbuild/protocompile/blob/b72c9bfe262382c6e1153171e5908b70bc2f279f/resolver.go#L116-L161)），也可以直接提供 FileDescriptorSet。导入缺失或有歧义时，在**占用设备之前**就拒绝。
- **大小与截断**：每个 body 默认最多保留 2 MB（可调到 32 MB）。超出部分只保留前缀，同时以流式方式计算整个 body 的长度和 SHA-256，标记 `truncated`。
- **错误策略**：每条规则单独声明。断言型运行默认 `failClosed`：返回带 Vilox 标记的 502 并记录；手工会话默认 `passThrough`。生成式响应只能在探索模式里显式开启（B31）。

### 5.5 证据包

- **manifest**：每个 attempt 一份。条目包括：kind、SHA-256、大小、采集窗口 `{studioStart, studioEnd}`（宿主单调时钟加墙钟）、设备时间和偏移估计、因果链接（afterInput、bindingId、flowId、obligationId）、脱敏状态、截断标记。封存时计算 manifest 哈希。
- **发布**：已脱敏或已加密的不可变内容存为 SQLite `evidence_objects` BLOB，与引用元数据、预算更新和事件在同一事务提交；不依赖外置 blob 文件与数据库之间的发布顺序。读取仍须核对工作区权限、内容哈希、长度和保留状态。
- **非原子采集**：树和截图不是同一瞬间采集的，用"树‑截图‑树"三明治方式采集，见 §5.6。媒体帧带 PTS 和宿主接收时间，只用于预览，**不等于**操作回执，也不能当作检查证据。首版静态检查使用 afterSettled 的显式新观察（或无前序输入的初始观察）；需要媒体序列的后续能力必须先接入帧序/时间/留存/来源合同，不能直接拿当前预览帧冒充。
- **离线可读**：宿主唯一权威；客户端仅缓存已封存、校验且脱敏的报告版本。宿主离线只读确实缓存的版本，标注时间与缺失对象，不直读宿主数据库、不伪造完整历史、不排队命令。原始敏感对象首版离线不可读。
- **导出**：`vilox --workspace ID report export --run-id <runId> --profile share|full`。导出时重新跑一遍脱敏，打包成 zip，内含 manifest、离线 HTML 查看器（静态，无外部请求）和"未知 PII 不保证清除"的声明。
- **保留与空间**：
  - 项目默认上限 20 GB。
  - 敏感原始对象（未遮罩截图、原始 body）默认保留 7 天，脱敏证据按项目设置（默认 90 天）。
  - 正在使用的对象（被打开的报告、导出任务、基线、手工快照引用）用引用租约保护。删除时先标记，引用计数归零后再回收。
  - 超过上限时，先删最旧的、未被引用的敏感原始对象；然后提示容量问题，不静默删除报告结论。原 verdict 保留其封存时含义；blob 到期后另显 artifactAvailability=expired/missing，明确当前不能重核完整证据，不把结论存在当成证据仍完整。

### 5.6 隐私

只在项目级配置一次，不会每一步都弹窗。

- **secret 注册表**：账号、密码、token 在用例里只以引用出现。宿主注入时知道明文，对树文本、OCR 文本、请求头和 body、日志、模型载荷做**精确值替换**。这只覆盖已知的明文表示，覆盖不到编码变形或图像像素。
- **截图遮罩（三明治）**：
  - 流程：采集树 T1 → 截图 S → 采集树 T2。
  - 如果敏感节点（secure text 字段、平台标记的敏感控件、项目声明的选择器）在 T1 和 T2 中集合与边界一致，就用两者的并集遮罩 S，标记 `masked`，仅表示已按策略处理这些已知对象。前后树一致也不能排除瞬间出现又消失的 PII；项目对禁止页面/未知内容的外发策略仍独立生效。
  - 否则标记 `mask_unreliable`：只存本地加密区，不外发、不导出、不进模型。
  - 树采集失败时同样处理，fail-closed。
  - 参考 B04，[ScreenshotRedactor.kt#L11-L68](https://github.com/danielealbano/android-remote-control-mcp/blob/16f39717ce0969aa81a4ec132ba1cad861ba46cc/app/src/main/kotlin/com/danielealbano/androidremotecontrolmcp/services/screencapture/ScreenshotRedactor.kt#L11-L68)。它也承认树和截图之间存在时间缺口。
- **网络默认值**：`Authorization`、`Cookie`、`Set-Cookie`、`Proxy-Authorization` 以及项目声明的头，在持久化时脱敏；body 只存本地。
- **本地存储**：
  - 数据目录权限 0700。
  - 敏感原始对象用每个工作区一把的密钥加密，密钥存在 Keychain。
  - 读取原始对象需要 `evidence.raw` scope。
  - 审计记录"谁在何时读取或导出了什么"。
- **模型外发**：默认只发 `masked` 的截图和树，网络 body 默认不外发。可以切换为"仅本地模型"。禁止外发的场景：`mask_unreliable`、原始 body、secret 原文、项目标为"禁止外发"的页面（按选择器或包名）。
- **人工例外**：用户可以对单个证据做"本次导出包含原始内容"，这个操作写入审计。不能对模型外发做例外。
- **不承诺**清除未知 PII。设置页和导出包都写明这一点。

---

## 6. 界面设计（可交付粒度）

下列设备名、OS版本、帧率及运行记录都是设计示例；不代表本次三台设备已测可用。首期验收要重新核对实际 ANA_AN00、iPhone 12 和 HarmonyOS 设备的型号/版本。

### 6.1 导航与信息结构

```
┌ 侧栏 220px（可折叠为 56px）┐┌ 顶栏 48px：工作区切换 · 搜索⌘K · 需要处理(n) · 宿主状态 ┐
│ 工作台      ⌘1              ││                                                        │
│ 设备        ⌘2              ││  主区（流式）                    检查器 360px（可收起）  │
│ 用例        ⌘3              ││                                                        │
│ 运行        ⌘4              ││                                                        │
│ 网络        ⌘5              ││                                                        │
│ ─────                       ││                                                        │
│ 设置                        ││                                                        │
└─────────────────────────────┘└────────────────────────────────────────────────────────┘
```

- **结合两份草图**：以"任务工作台"为外壳，"设备画布"作为"设备"页和手工控制视图。运行中，报告里的设备画面缩成证据侧栏。
- 草图里"预览帧不作为操作结束回执"这句文案保留。草图本身没有经过浏览器视觉验收。
- "需要处理"不做成导航项，而是全局徽标加设备卡片上的入口。
- 录制是设备画布上的一个开关；诊断放在报告里；需求规划就是在用例页里生成草稿。这三样都不作为顶层入口。

### 6.2 关键页面线框

**设备（接入与画布）**：主区三张卡片，默认显示设备、USB/Wi‑Fi 载体、当前是否可测试和下一步。宽度不足时改为 2+1 或 1 列。内部调试、程序、能力和网络诊断折叠展示。

```
┌ 设备 ─────────────────────────────────── [刷新设备] ┐
│ Pixel 8 · Android      iPhone 12 · iOS       Mate 60 · Harmony │
│ 可测试 · USB           准备中 · USB         暂时无法确认       │
│ [实时画面]             请开启开发者模式      hdc 枚举失败       │
│ [观察] [运行]          [查看系统步骤]        [重试]             │
│ [诊断详情]             [诊断详情]           [诊断详情]         │
└──────────────────────────────────────────────────────────────┘
```

画面只是预览。设备已离线、实际原生控制不可达、存在未知输入或被其他任务占用时，不能继续派发新输入。三台中一台不可用不影响其余设备独立执行。

**工作台**：

```
┌ 示例商城 · 工作台 ────────────────────────────────── [新建运行 ▾] ┐
│ 需要处理：iPhone 15 有 1 个未确认操作 [去处理]                     │
│ ┌ 最近运行（表格，行高 40）────────────────┐ ┌ 检查器 360 ────────┐ │
│ │ ◐ 未决  回归 home v7 · 3设备 · 12:03     │ │ 选中运行摘要         │ │
│ │ ✓ 通过  回归 login v3 · 12:00            │ │ 用例×设备矩阵        │ │
│ │ ◇ 探索完成 "下单流程" · 11:40 · 3 份草稿  │ │ 主操作：打开报告     │ │
│ └──────────────────────────────────────────┘ └────────────────────┘ │
│ 草稿待补检查项（2） · Mock 集变更（1）                              │
└───────────────────────────────────────────────────────────────────┘
```

**用例编辑**：左侧列表 280px，中间编辑器（Flow 视图 / 代码视图两个 tab），右侧检查项面板 360px。

```
│ 用例列表        │ 登录后首页  [草稿]  [Flow | 代码]       │ 检查项（必选 2）      │
│ ▸ 登录后首页 草稿│ 1 启动                                  │ ✓ 首页姓名 · ui       │
│   等级徽章 v3   │ 2 点击 id=login                          │ ✓ 首页接口命中 · network│
│                 │ 3 输入 password ← 密钥 testPassword       │ + 添加检查项           │
│                 │ 4 点击 "登录"                            │ 平台能力：iOS reset 用 │
│                 │ [在设备上试跑（手工会话）]               │ reinstall（已声明）    │
│                 │                                          │ [冻结为 v1]（主按钮）  │
```

草稿“试跑”也要生成临时不可变执行快照并走同一准入/日志，产物只标草稿试验；不绕过正式回归的版本要求。代码视图不承诺双向回写任意 TS。

冻结前校验失败时，主按钮旁直接列出原因，例如"iOS 不支持 app-data 重置，请声明替代方案"。

**执行与停止**：

```
┌ 运行 home v7 · 执行中 02:31 ───────────────── [停止 ⌘.] ┐
│ 矩阵：         Pixel 8      iPhone 15     Mate 60       │
│ 登录后首页      ✓ 通过       ▶ 执行中      ○ 排队         │
│ 首页 Mock       ✓(不稳定)    ○             ○             │
│ ┌ 当前步骤流（时间线）┐ ┌ 证据侧栏：预览帧（非回执）┐  │
└──────────────────────────────────────────────────────────┘
```

点停止后，按钮变成"停止中…（等待 2 台设备确认）"并禁用；每台设备分别显示"已确认"或"等待中 8s"。

**未知操作恢复**（设备卡片 → 抽屉 480px）：

```
┌ iPhone 15 需要处理 ───────────────────────────────┐
│ 有 1 个操作没有收到设备确认（点击"保存"，12:02:10） │
│ 后续输入已拦截。画面可以查看，但不能用于新任务。      │
│ 结束时效果未知；后续核对另附，原请求不重放              │
│ 恢复方式：                                          │
│ 1 重新连接并核对（推荐）       [重新连接]             │
│ 2 重启设备并核验               [查看步骤]（iOS 待支持）│
│ 3 记录人工核对                 [填写记录]             │
│   记录不解除输入隔离；须完成可信结算或核验重启         │
│ ▸ 诊断详情（epoch、日志序号、通道状态）              │
└───────────────────────────────────────────────────┘
```

**诊断报告**：左侧检查项列表，中间证据时间线（每个输入显示回执状态，每个观察显示采集窗口），右侧证据查看器（截图/树/请求三个 tab）。顶部是标题和五个维度的徽章行。

```
│ ◐ 未决 · 首页 Mock · iPhone 15                                             │
│ 检查 1✓ 1未验证 │ 确定性：1 未确认 │ 证据：完整 │ 清理：1 未结束 │ 尝试 1/1 │
│ 检查项            │ 时间线                         │ 证据                    │
│ ✓ 首页接口命中     │ 12:02:08 点击 登录 ✓设备确认    │ [截图 masked] [树] [请求]│
│ ? 首页姓名 未验证  │ 12:02:10 点击 保存 ? 未确认     │ 采集 12:02:09.10–.42     │
│ [生成修复提案]     │ 12:02:32 核对：已完成（追加）   │                          │
```

**网络**：左侧会话和 Mock 集列表；中间流量表（方法、主机、路径、状态、规则、绑定、截断标记）；右侧请求详情和规则编辑。手工会话卡片上始终显示"操作者持有 · 保持开启"或"已借给运行 home v7 · 结束后恢复"。

**设置**：分为项目（目标 App、设备别名、密钥引用）、模型（各角色的端点、外发策略、预算）、隐私（保留期、遮罩选择器、禁止外发规则）、可选网络（抓包/Mock 网卡、代理与 CA）、MCP 权限。

### 6.3 新用户三设备旅程（正常）

每一步仅在对应能力门有真实证据后开放。主流程不包含 Vilox 额外配对或独立状态服务。

1. 启动 Vilox Studio。检查本机正式 adb、hdc、Xcode 工具，创建工作区并填写被测 App 的三端身份。
2. USB 接上三台手机。引擎发现设备并核对身份；手机只完成平台必需的系统授权、开发者模式和开发签名准备。Android 使用 adb 授权与本工程 APK，iOS 使用自己的 Team 签名 XCTest Runner，Harmony 使用自己的证书/profile 签名主/测试 HAP。
3. 接入流程核对当前设备程序、平台调试端点、协议/源码和日志归属，再核对取树和截图；在获准的 Vilox Demo 中验证指定输入。卡片显示可测试或具体阻塞原因。无需扫码、粘贴票据、电脑审批或手输设备 ID/IP。
4. 进入画布观察、手工控制和录制，产出草稿。选择自然语言探索时产出发现和草稿，探索完成不显示通过。
5. 补充可判定的检查项，冻结用例；TS/Flow/CSV 和已声明资产一并冻结。预览用例×设备矩阵，再运行三端任务。
6. 运行可请求停止；存在未知动作时进入恢复，核对原 inputId 和本次关键资源。已生效但回执丢失的点击不能重发。
7. 查看同一份报告的矩阵、五个维度和证据时间线；需要改代码时生成 brief，修改后另起运行。
8. 需要无线时，再逐平台设置并验证同一设备的 Wi‑Fi 载体、拔线、断网和重连。已验证无线可用时 USB 拔线不等于整台设备离线。
9. 需要抓包/Mock 时，再启用网络会话并引导必要代理/CA 配置。未启用或代理未准备不能阻塞纯 UI 测试；只对声明需要网络证据的检查产生相应准入与结论影响。结束时仅关闭本次拥有的网络资源。

独立验收必须包括：没有额外状态服务也能完成 USB 观察/真实任务/报告；空闲拔线与断 Wi‑Fi 的 UI 更新上界；枚举失败的未知状态；辅助 UI 退后台和原生 driver 死亡的区别；双载体身份核验；派发前断线与已生效但回执丢失；三台之一断线不干扰另外两台；Studio 重启和旧回调隔离；Mock 未启用时的 UI 自动化。

### 6.4 异常与空状态文案

| 状态 | 位置 | 文案 | 下一步 |
|---|---|---|---|
| empty | 设备页 | 还没有接入设备。首次接入需要 USB 线，之后可以改为无线。 | [接入设备] |
| loading | 准备项 | 正在检查测试程序（第 2/3 项探针）… | 不可点击，旁边显示已用时长 |
| offline（宿主未运行） | 全局横幅 | Vilox 服务未运行。现在显示的是本机已保存的报告和证据，只读。 | [启动服务]；所有执行按钮隐藏 |
| stale | 设备卡片 | 画面停在 12:03:05（38 秒前），连接可能已中断。 | [重新连接]；画面加灰色蒙层和时间戳 |
| error | 运行 | 宿主在运行中退出。已保存的记录如下，正在执行的操作状态未知。 | [查看需要处理] |
| no-capability | 冻结 | iOS 不支持"清除 App 数据"。请改为重装，或从 iOS 中排除该用例。 | [声明替代] |
| owner-conflict | 准入 | Pixel 8 的网络正在被手工会话"调试支付"使用。 | [等待] [借用（需要确认）] |
| owner-conflict | 手工控制 | 这台设备正在运行 home v7，暂时不能手工操作。 | [查看运行] |

离线时只显示客户端确实缓存并校验过的新系统报告版本。缺失的 blob 显示"未保存"，不会去补拉或伪造。

四个异常旅程：

- **权限已开，但原生不响应**：卡片显示"无障碍或调试已开启，但测试程序没有响应（探针 tree 超时 10s）"，按钮为 [重新启动测试程序] 和 [导出诊断]。重新启动后，探针必须重新全部通过，期间不会自动降级到其他通道。
- **客户端失联**：桌面关闭后，手工控制进入"离线保持 5 分钟"。重开后提示："你离开期间，Pixel 8 保持为你占用，没有未确认操作。"如果有未结算输入，就转为"需要处理"，不会因超时而释放。
- **未知输入**：见 §6.2 的恢复抽屉。抽屉里不提供"我看过画面，继续"这种按钮。人工核对仅记录，不解除隔离；任何受管输入都不能因此恢复，结果不转绿（§3.4）。
- **Mock 未命中 / 证据截断**：报告里写"规则 home 在 10 秒内未命中，绑定 b2 期间这台设备没有经过端口的 /home 请求"，并给出端口连接数，用于比较已观测的路由证据；单靠端口统计仍不能断定 App 没发请求或证明流量属于该 App。截断的写法是"响应体 5.1 MB，只保存了前 2 MB，完整长度和 SHA‑256 已记录"。如果这项是必选证据，结果为未决。

UI 草图还没有经过浏览器视觉和交互验收，所有布局都要在 G5 里实测。

### 6.5 手机端辅助界面

Vilox Mobile 只承载必要系统准备、当前原生程序诊断以及已经验证的本地能力。没有电脑配对入口、二维码、票据粘贴、额外授权审批、手机输入 deviceId/IP 或独立在线心跳；不另起一套配对界面。

```
Vilox Mobile
设备程序：已启动 / 需要系统设置 / 需要重新准备
[查看必要权限]  [导出本机诊断]
[停止本机输入]（仅该平台本地围栏能力已验证时显示）
```

本地停止只影响本设备，并区分“新输入已拦截”与“原操作终止已确认”。Android/Harmony 的进程与生命周期、iOS App Group 等实现按各自能力验收；未经验证的能力不展示成功。iOS 不为了状态同步强制另装一个 App，是否保留辅助界面由实际执行和本地能力需要决定。实际是否可测试以引擎核验的原生通道为准，手机页面前台或后台都不能替代控制探针。

### 6.6 设计 token（具体值）

| token | 亮色 | 暗色 |
|---|---|---|
| bg / surface / surface-2 | #FFFFFF / #F6F7F9 / #ECEFF3 | #121418 / #1A1D23 / #242830 |
| fg / fg-muted / fg-disabled | #1A1D23 / #4F5662 / #8A919C | #E7EAEE / #A6AEBA / #6B7380 |
| border / border-strong | #D5D9E0 / #A9B0BB | #343A44 / #505967 |
| accent / accent-fg | #2457D6 / #FFFFFF | #7FA6FF / #0E1A33 |
| 通过 | #1E7A3A，底 #E7F4EB | #5CC67A，底 #173322 |
| 未通过 | #C42B2B，底 #FBE9E9 | #FF7B72，底 #3A1A1A |
| 未决 | #8F5600，底 #FFF3DC | #F0B44C，底 #3A2C12 |
| 未完成 | #5F6670，底 #EEF0F2 | #9AA3AE，底 #262A31 |
| 不稳定 | #7339BF，底 #F2EAFC | #C29BFF，底 #2C2140 |
| 探索 / 需要处理 | #1F5FBF / #B84A00 | #79B4FF / #FF9A57 |

- **对比度**：前景色在 bg 和 surface 上按 ≥ 4.5:1 设计，实现时用工具逐对复核，本轮没有测量。
- **字体**："SF Pro Text"、"PingFang SC"、system-ui；等宽字体用 "SF Mono"、Menlo。
- **字号/行高**：12/16（说明）、13/20（表格）、14/22（正文）、16/24（小节）、20/28（页标题）、24/32（报告标题）；字重 400/500/600。
- **间距**：4、8、12、16、24、32、48。
- **圆角**：控件 6，卡片 10，抽屉 12，徽章 999。
- **布局**：栅格 8px，表格行高 40，控件高 32（紧凑模式 28）。
- **焦点**：焦点环 2px accent，外偏移 2px，任何时候都不移除。
- **键盘**：⌘1–⌘5 切换导航，⌘K 搜索，⌘. 停止，Esc 关闭抽屉。手工控制时键盘输入转发到设备，按 ⌃⌥Esc 退出画布焦点，退出提示常驻在画布上方。
- **色觉与读屏**：
  - 状态一律是"图标 + 文字 + 颜色"三件套（✓ ✕ ◐ ○ ◇ !），色觉模拟检查要求红绿不靠色相区分；
  - 状态变化用 aria-live=polite 播报，"需要处理"用 assertive；
  - 画布提供替代文本"Pixel 8 画面，12:03:05"，元素树可以作为可读列表浏览；
  - 遵守系统的减少动态效果设置。
- **最小窗口**：1024×680。
  - 窗口 < 1280 时，检查器变为右侧覆盖式抽屉；
  - < 1100 时，侧栏折叠为 56px；
  - 设备页 < 960 的内容宽度时改为单列；
  - 离线只读报告按 360px 起做响应式；本机浏览器共用 Studio 界面，远程局域网页面不在当前交付范围。

### 6.7 草图修订

- 采纳"任务工作台"为外壳，"设备画布"作为设备页和手工控制视图，报告里的画面只作为证据侧栏。
- 默认呈现面向任务的单一设备状态和下一步；底层载体/程序/原生能力/可选网络事实折叠进诊断，不再成为多条用户连接流程。

---

## 7. 断代实施

### 7.1 目录、模块与交付映射

在现有仓库的 `refactor/clean-rebuild` 分支中，以仓库根目录作为唯一构建根；不保留并行工程。设备程序命名空间为 `dev.vilox.mobile`。旧系统只保留在已提交的基线里作参考，新代码不读取它、不迁移它、也不依赖它。

| 目录 | 内容 / 责任 | 允许依赖 | 交付物（§2.3④） |
|---|---|---|---|
| `contracts/` | 自有控制/API/op 的 JSON Schema、状态转换和版本（唯一定义）；生成 Go/TS 与原生绑定和校验。被测业务的 .proto/descriptor 另存 schema 资产，不混成自有控制协议 | 无 | 生成代码；不手改生成物 |
| `engine/`（Go module `dev.vilox/engine`） | `cmd/vilox-engine`、`cmd/vilox`；`internal/` 下按 §2.3① 分包 | contracts；固定版本的第三方库 | dmg 内的 vilox-engine 和 vilox |
| `device/android` | `vilox-device`：Kotlin helper 加 Compose 状态界面 | 设备协议 | `vilox-device.apk` |
| `device/ios` | XCTest Runner 及必要本地辅助模板 | 设备协议；可 vendoring 的 WDA 组件（保留 BSD 声明） | 用户自行签名 |
| `device/harmony` | Vilox Mobile 主/测试 HAP 模板 | 设备协议、@ohos.UiTest | 用户自行签名 |
| `worker/` | `@vilox/wright`：作者 API、Flow 解释器 | op 协议 | npm 包 |
| `desktop/` | Tauri 壳和共用的 React 界面 `src/`；构建资源 `dist/` 也由同一个 Engine 的本机浏览器入口托管 | 由 contracts 生成的客户端；Rust bridge 或同源 RPC/SSE | Vilox Studio.app 与本机 Web 构建 |
| `third_party/` | scrcpy-server 固定源码和构建、NOTICE | — | 随 dmg 分发 |
| `fixtures/` | 三端干净示例 App、示例后端、.proto | — | 只用于测试 |
| `packaging/` | dmg、公证、SBOM、许可证汇总 | — | — |

### 7.2 Phase 0：七道门

每道门都要产出可复现的脚本、数据和结论。未通过的门直接决定首期的能力范围，不写成"稍后验证"然后当作首期已支持。

| 门 | 通过条件 | 未通过时 |
|---|---|---|
| G1 Android | sync 注入语义；fsync 日志；同进程围栏；无线配对后断线和重连；boot_id 可读 | 核心终止语义未过则不开放受管自动输入，只观察或重选原语；无线/本地停止/P-b 各按子能力单独判定 |
| G2 iOS | XCTest 合成调用的完成语义；Runner 日志持久化；App Group 围栏；网络设备连接；截图帧率 | 核心终止语义未过则不开放受管自动输入，只观察或重选原语；App Group 本地停止、无线及 P-b 各自判定，不能由单个子项失败推断其他项可用或不可用 |
| G3 Harmony | 用户签名流程；UiTest 和本地主程序生命周期；`hdc tconn`；经正式 SDK 核验的 reset 能力（不预设 shell 命令） | 核心终止语义未过则不开放 Harmony 受管自动输入，只观察或重选原语；签名/本地停止/无线/P-b 各自判定，未达三端目标如实保留未完成 |
| G4 网络 | 连接钉住归属；H2 GOAWAY 排空；Proxy-Authorization；Mock 和 gRPC unary；与 go-mitmproxy 对照 | 改用 go-mitmproxy 薄包装，或把协议层级下调 |
| G5 Tauri | WKWebView 里 WebCodecs 解码 H.264；画布键盘焦点；读屏 | 改用 Electron |
| G6 iOS 启动 | `xcodebuild test-without-building` 和 `devicectl` 能满足启动和进程查询；若改用 go-ios，`go list -deps` 依赖闭包和许可清单可以接受 | 两条路都不通就重选 iOS 底座，再决定是否进入 Phase 4 |
| G7 安全 | 本机 UDS 客户端和浏览器 Host/Origin 边界；精确平台调试载体/端点与原生日志身份；独立的 Keychain 客户端权限、证据加密与抓包 CA；基础脱敏和审计 | 仅按实际源码与运行证据判定，不增设手机状态授权，不以页面在线或 loopback 本身证明输入身份与终止 |

### 7.3 完整落地与验收组织

内部可以并行处理内核、三端、网络、界面和发行，但用户交付为同一套完整实现。每个模块都要贯通生产者、持久事实、API、事件、界面、停止/恢复和报告；不以分批版本、DTO、占位界面或局部定向测试替代完整落地。

| 范围 | 完成条件 |
|---|---|
| 引擎与执行 | 同一事实源、设备独占、真实回执、未知动作不重放、停止恢复和报告一致 |
| Android / iOS / HarmonyOS | 各端当前包完成 USB 真实任务；无线、拔线、断网、原生失联、本地能力和签名逐项留证 |
| 网络 | 可选抓包/Mock、协议归属、绑定切换、检查与资源结束；未启用不影响 UI 自动化 |
| Studio / CLI / MCP | 同一主流程与实际错误；没有额外手机配对和兼容旧请求 |
| 模型与证据 | 真实预算/策略、统一操作准入、脱敏、独立检查与可复核报告 |
| 发行与审核 | 当前源码和运行时/设备包匹配；父级全量审查、Pi Opus 独立审核及发现项复核 |

能力不达标时应修复或重新核实方案，不能退回旧实现，也不能将三端缺失项标成完整交付。

---

## 8. 验收矩阵（每项绑定当前源码和实际收据）

| 类别 | 检查 |
|---|---|
| 状态机 / 性质 | F0–F5 在任意崩溃点的分类；未知项永远不变成 not_sent；不重发；迟到回执只追加；§4.7 真值表全量覆盖；退出码和 UI 标题一致 |
| 故障注入 | 在 planned、dispatching、injecting、finished 之间分别杀掉 vilox-engine、worker、设备程序；断开 Wi‑Fi；磁盘写满；SQLite 锁竞争；日志达到 10,000 条上限 |
| 并发 | 桌面、CLI、MCP 三个客户端同时操作同一设备、同一网络会话；请求 ID 去重；SSE 续传；宿主重启后恢复 |
| 三平台 | USB → 无线 → 拔线 → 换 Wi‑Fi → 重启；不同 OS 版本、签名过期、开发者模式关闭；原生中途崩溃（Runner 被系统杀掉） |
| 网络 | 真实 App 请求经端口；L2 和 L3 分开呈现；绑定切换时 keep-alive、H2、WebSocket 的处理；手工会话的借用和恢复（CAS 冲突）；Mock 未命中；截断；同一 MockSet revision 跨设备的逐会话回执 |
| 协议 | 依据 schema 处理 presence、oneof、unknown；导入缺失时在准入前拒绝；gRPC unary 和 gzip；stream 只观察，截断和半关闭；未知编码拒绝改写 |
| 隐私 / 证据 | 三明治遮罩不一致时为 `mask_unreliable`；secret 精确替换；模型外发拦截；导出重新脱敏；manifest 校验；离线只读；正在使用的对象不被删除 |
| 安装 | 干净机器安装、公证、升级、卸载（数据目录保留，并询问用户）；三端设备程序签名；SBOM 和许可证汇总；不读任何旧路径（用文件访问审计验证） |
| 性能（目标） | 控制面查询/围栏准入回执 P95 ≤ 300ms（局域网，不含 native 等待）；Android 预览延迟 ≤ 150ms；宿主冷启动到 API 就绪 ≤ 5s。native 完成延迟按平台/动作类型/显式手势时长分别建立基线后设预算，不混成一个数字。测量方法：宿主单调时钟加设备日志时间戳，每项 1,000 次，记录环境。这些是目标，不是已达到的基准 |

---

## 9. 研究引入决策

调查范围是 79 个仓库引用（去掉别名后 77 个项目），读的是选定的调用链，不是通读或运行。根目录的许可证不等于整条依赖链都已清理。证据附件：`research/OPEN-SOURCE-INVENTORY.md/.json`（固定 SHA）、`SOURCE-ERRATA.md`、`parent-review-C.md`、`PARENT-NATIVE-COMPLETION-NOTE.md`、`DEPENDENCY-SOURCE-NOTE.md`、`upstream-git-inventory.json`，以及 B/C 报告编号。

| 项目 | 决定 |
|---|---|
| scrcpy、protobuf-go、protocompile、odiff、looks-same | 直接使用，固定版本，进入 SBOM（B24/B27/B30/B19/B34） |
| WDA（BSD） | 选择性 vendoring 快照和查询组件，不用它的 HTTP/W3C 接口面（B05，WDA 完成语义见 ERRATA） |
| go-ios（根目录 MIT） | 条件依赖，取决于 G6 依赖闭包核查 |
| go-mitmproxy（MIT） | G4 对照方案 |
| Argent、iCTRL、mobilerun-portal（GPL 声明）、Appium/UIA2、idb、Artemis | 只借鉴机制或作为反例，不引入代码（B15/B01/B03/C01/C07/C10/B39） |
| mobilecli、agent-qa（FSL-1.1） | 不作为可分发依赖 |
| Fastbot、Kea2（自定义内部使用条款） | 不纳入 |
| hmdriver、GAutomator、swiftclicker（选定快照中未见根许可证） | 不复用代码，也不据此推断"没有授权" |
| hypium-driver、agent.so | 视为不透明组件，不依赖（C13–C15） |
| STF group | 是宿主侧插件，不能作为手机端围栏的证据（parent-review-C 第 1 条） |

---

## 10. 当前决定与外部操作边界

**已决定**：
- 路线 B：Go 宿主，三端窄协议设备端，Node worker，Tauri/React；
- 两份日志加本地围栏，P-a/P-b 为可信恢复路线，P-c 仅保存人工核对记录，没有静默窗口；
- 五个维度判定和退出码 0/1/2/3/4/≥64；
- 运行持有传输绑定，attempt 持有不可变规则范围，手工会话经 CAS 恢复；
- 完全断代，新数据目录和命名空间；
- 一台 Mac 加三台个人设备；删除额外状态配对、票据、审批与心跳；完整落地后统一审核和验收。

实现、修复和本地检查已由用户授权；不因内部技术细节重复要求确认。设备签名、账户写入、卸载和服务操作依照会话已取得的具体授权执行。若出现新的外部写入或破坏性范围，先完成可审阅准备，再明确指出实际对象和影响。

签名与本机安装尽量使用现有身份；不自动扩张账户权限。不以界面在线、构建成功或上游库声明替代 G1–G7 的真实能力证明。父级审查和最终 Pi Opus 审核仍须针对实际最终状态，不能沿用设计阶段结论。

## 11. 交锋后的定稿与证据入口

- 收敛为单宿主模块化起步，保留网络面的故障拆分条件；不预设三进程，也不把 goroutine recover 写成 OOM 隔离。
- 原生机制可复用独立 OSS 原语；新窄协议、日志与围栏不靠“自研”二字获得保证。WDA completion、go-ios 依赖声明和 STF 宿主插件的反例已进入选择依据。
- 删除人工声明解锁/转绿、failed closure 释放、截图证明 native 停止、端口证明 App 身份等规则；父评与 Pi 合同审查落实进正文，未保留相反的旧条款。
- 运行定义、实际审计、未来回放 cache 分开；首版不做模型动作 cache。动态 TS 与声明 Flow 共用 op 端口，不强行把任意代码编译成静态步骤图。
- 当前实现不读取或兼容旧源码、数据和接口。旧源码与历史测试记录可按用户授权删除；独立旧进程和 8899 不接管。第三方实际依赖保留来源与声明记录，不给个人本地主流程增加许可审核步骤。

源码细节见同目录 `research/OPEN-SOURCE-INVENTORY.md`、`research/PARENT-RESEARCH-B.md`、`research/PARENT-SUPPORTING-SOURCE-REVIEW.md`、`research/PI-RESEARCH-A2.md`、`research/PI-RESEARCH-C2.md` 与 `research/SOURCE-ERRATA.md`；决策过程见 `RESEARCH-AND-DEBATE.md`。路径/哈希/行号核查不等于运行验收。

本文件是当前完整实施与验收的目标合同。当前完成状态由源码、IMPLEMENTATION-MATRIX.md 与对应检查收据共同说明；最终全量审核只能在实际实现与父级审查完成后进行。设计讨论与历史原型不作为本轮完成证明。
