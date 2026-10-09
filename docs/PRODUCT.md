# Vela 产品设计

当前实施与验收进展以 [交付审查与实施记录](DELIVERY_REVIEW.md) 为准。
下文带日期的对照及通过记录只对应其源码/runtime 基线，不代表当前修改已整体验收。

## 产品定位

Vela 是三端智能测试产品，不是只针对某个 App 的脚本集合。用户可以输入自然语言目标、结构化用例、XMind、Word 或表格材料，Vela 将它们变成可复核、可冻结、可执行、可回归的测试资产。

当前范围是本地 Android、iOS、HarmonyOS 真机/模拟器与可信自有宿主；云设备、云厂商分配与计费不在本轮产品范围，也不列为待补齐项。

Vela 用证据约束智能能力：模型负责理解目标、生成候选用例或在受控设备上选择下一步；Driver 负责真实动作与观察；Wright 用冻结检查和实际证据形成 verdict。动作模型不能在运行时改写预期或凭 done 宣布测试通过。显式 `agent.check` 使用独立上下文复核最新画面，模型判定单独标注；证据不足返回 inconclusive。

## 产品工作流

### 1. 编写与录制

代码用例在独立 Worker 中实时执行；CLI/MCP/桌面仍共享同一个设备所有者和执行合同。测试作者从 `@vela/wright` 导入 `test` 和 `expect`，用 `screen`、`device`
和 `agent`、`network` fixtures 编写测试。Locator 支持 role、文本、resource ID、层级、
过滤、组合与位置选择，并在动作前 auto-wait。Inspector 可以在真实设备上选择
元素、执行受保护动作，并生成同样 API 的可编辑代码；临时 `elementId` 不进入代码。

`agent.locate` 用独立 insight 从当前 App 画面返回唯一目标的归一化边界；找不到或歧义时明确拒绝。`agent.tap` 等于定位后执行一次动作。目标绑定观察和图像身份，Wright 与三端 Driver 都会核对整个选定区域；目标变化时重新定位，不自动重放。定位本身不提供 verdict。

`expect(screen).toHaveScreenshot` 对声明在 `config.inputs` 的 PNG 基线做确定性像素比较，在明确预算内等待当前画面匹配。尺寸不缩放，阈值和遮罩必须显式配置，不自动改基线；失败报告保留 baseline/actual/diff、逐次观察与 hash。

`agent.query` 使用单独的 insight 模型从当前观察提取 Zod 约束的结构化数据。它没有 actor 历史或动作权限，返回结果会在代码子进程里再次校验；查询本身不是断言，不能凭模型输出把用例判为通过。

`agent.watch` 对 Android、iOS、HarmonyOS 采集一个有上限的屏幕时间窗口，并由 insight 模型返回 Zod 约束的结构化结果。Android 使用内置 scrcpy 3.3.3 H.264 连续流，经受管 FFmpeg 解码；iOS 使用 WDA MJPEG 连续帧；HarmonyOS 默认使用按需 UiTest 快照，显式配置独立签名 Helper 后使用官方 TestKit 连续 PNG。帧序号、主机收帧时间、hash、实际来源和去重关系进入证据；最终语义树在窗口后采集。时间窗口结果也不是 verdict，测试仍需确定性断言。

`agent.waitFor` 对一个预声明视觉期望重复获取新 observation，并由 reviewer 逐次独立判断；它不会要求 actor 继续点击来“尝试成功”。到期结果保留最后一帧的 failed 或 inconclusive 证据。

### 2. 规划

显式用例可直接冻结，不依赖模型。自然语言目标由配置的 `WrightModel` 生成候选 `TestCase`，保留来源、限制和未解决前置条件。包含 `preconditions` 或 `unresolved` 的用例不会被静默执行。

### 3. 智能探索

用户指定项目、真机或模拟器、目标和预算。探索总时限与 allocation/setup/cleanup 预算彼此独立，超时后的在途原生工作仍保留设备归属。`ExplorationCoordinator` 每轮只向模型提供当前 App 身份、带截断标记的语义树与截图、已完成动作和剩余预算。模型可返回受保护的语义动作、绑定当前截图的视觉动作、重新观察、`done` 或 `blocked`。

所有动作都复用 `CaseExecutor` 的新鲜观察、唯一定位、动作预算和 unknown-outcome 保护。探索产生 `ExplorationTrace`，不产生业务 verdict。

视觉小目标可请求最多两层 bounded focus crop。每次裁剪绑定当前 observation 和 image hash，保存为证据；后续局部坐标由运行时映射回原图，冻结计划不会保存模型可伪造的局部坐标系。

冻结计划中的 `agent` 步骤会保存语义轨迹。回放绑定 TestBundle、安装 App 身份、平台环境、模型角色和执行版本。直接模式可零模型 replay；planned 模式仍独立复核检查点。轨迹过期时根据 strict/semantic/fallback/off 策略阻塞或重新规划。模型调用次数、
耗时和 token 用量进入运行事件，连续拒绝的动作会触发停机保护。semantic 必须核对唯一目标、祖先与动作结果锚点；树不完整或结果不符不能放宽为成功，已派发动作不交回模型重发。

### 4. 冻结

只有状态 completed、资源清理完整且至少包含一个已确认动作的探索可以冻结。用户必须提供明确检查项；Vela 再生成确定性的 `TestRequest` 和 `TestPlan`。空探索、未知动作结果或模型自己给出的“通过”结论不能成为用例。

### 5. 执行与留证

`RunCoordinator` 核对项目、计划、Profile、App、设备和 Scenario 身份，获取独占设备租约，按冻结步骤执行。每个 case 独立获得时间和动作预算；重试重新获得完整 case 预算。设备获取、Driver/Network/录像准备和最终清理使用各自预算，`suiteTimeoutMs` 只在用户显式配置时作为整套保险丝。每个动作先写 intent，成功后写 completed；传输失败视为 unknown，后续动作停止且不重放。

设备观察、截图、UI 树、网络流、动作回执和清理结果进入 `EvidenceBundle`。不支持或不完整的证据会形成 blocked、inconclusive 或 unsupported，不会伪装成 passed。

超时只停止等待和继续派发，不会把仍在执行的原生调用当成已清理。DeviceSession 会继续持有租约，直到在途调用结束、Driver 与附属资源确认关闭；超过清理预算时报告 cleanup failed，并进入可重试清理列表。

### 6. 判定与回归

通用检查由 Wright Core 的确定性 `VerdictEngine` 判定；业务检查委托给
显式选择的 `TestProfile`。没有 `profileId` 时无需 Profile。`TestReport` 保存各
case verdict 和证据身份。回归运行使用同一冻结计划，并与明确选择的基线报告比较 verdict 变化。

## 核心对象

| 对象 | 作用 |
| --- | --- |
| `Project` | App、平台、Profile、设备偏好、模型和预算 |
| `TestRequest` | 用户目标、限制和来源 |
| `TestPlan` | 复核后冻结的步骤、检查和项目身份 |
| `ExplorationTrace` | 受预算约束的智能探索动作与观察 |
| `Scenario` | 不可变网络 Fixture 与用例绑定 |
| `RunSpec` | 一次运行的计划、设备、场景和采集选项 |
| `RunAttempt` | 实际执行、结果、错误和清理状态 |
| `EvidenceBundle` | 设备、动作、网络、视频和文件证据索引 |
| `TestReport` | 最终 verdict、各 case 结果和回归差异 |

## 产品入口

Desktop 提供总览、测试方案、智能探索、执行和证据报告。CLI 适合本地与 CI，MCP 适合编码 Agent 调用。三者都通过同一个 `Service`，不维护第二套业务逻辑。

MCP 提供环境、设备、项目保存、suite 结果、持久化录制、规划/探索/冻结、执行、报告/导出、取消与清理等入口，具体目录以当前 `tools/list` 为准。模型调用这些工具时仍受相同的合同、设备租约和证据边界约束。

默认 Core 分发只有 Device、Wright、Workbench 三包。显式 `--profile bilibili` 才生成第四个业务包、产品适配器及匹配的 Network 扩展；通用项目无需 Profile。

## 三端能力

| 能力 | Android | iOS | HarmonyOS |
| --- | --- | --- | --- |
| UI 树、截图、语义动作 | Vela Helper / ARTEMIS | WDA / XCTest | HDC / 官方 UiTest |
| 真机 | 支持 | 支持，WDA 需本机签名 | 支持 |
| 模拟器 | 支持 | 支持 | 支持 |
| App 身份核对 | APK / PackageManager | Simulator 或 CoreDevice | BundleManager |
| 网络捕获与 Mock | 自动系统代理或显式 App 代理 | 显式 App 代理 | 显式 App 代理与受管反向端口 |
| 视频 | 原生 MP4 自动续段 | WDA 连续帧 + FFmpeg | UiTest 快照或显式签名 TestKit 连续 PNG + FFmpeg |

三端 Demo 使用同一包名 `dev.vela.demo`、同一语义标识和同一功能合同，用于验证 Device 层。真实业务包用于验证业务 Profile；两类结果分别报告。

### 网络路由合同

Android 不设置 `networkRoute` 时使用已拥有的系统代理租约。三端可以选择显式 App 代理：

```ts
networkRoute: {
  mode: 'app-proxy',
  host: '127.0.0.1',
  port: 18990,
  devicePort: 18990, // Android/Harmony；iOS 不设置
}
```

该配置启动 Network listener，并为 Android/Harmony 创建受管 reverse tunnel。App 必须明确配置为使用该地址，`proxy_attached` 只证明监听/映射成立，不证明请求经过代理。iOS 模拟器可直接连接宿主 loopback；iOS 真机使用可达的宿主 IPv4 地址，并显式配置 App 或设备 Wi-Fi 代理。非 loopback listener 必须指定 `tokenEnv`，环境中的凭据为 32–512 个可打印 ASCII 字符；代理认证用户名 `vela`，密码为该环境变量值，认证头不会进入网络归档。引擎不会自动修改 iOS/Harmony 系统代理或安装/信任证书；HTTPS 需要被测 App 信任 Vela CA，固定证书不绕过。

多台真机可以并发使用同一个 LAN listener 和相同 Mock 内容。每个 target 的
平台 Project 配置同一 `host` / `port` / `tokenEnv`，并声明该设备当前唯一的
`clientIp`：

```ts
networkRoute: {
  mode: 'app-proxy',
  host: '192.168.1.9',
  port: 8899,
  tokenEnv: 'VELA_LAN_PROXY_TOKEN',
  clientIp: '192.168.1.13', // 该 target 对应的 Android；iOS 使用自己的地址
}
```

规则、strict hosts、Schema 和 Profile 相同的 Scenario 共用一个 Network
Runtime；各平台仍保留自己的 Scenario ID。Go 采集层以 `net/http` 提供的真实
TCP peer 绑定 client scope，不信任 Forwarded Header。Flow、in-flight、完整性状态
和 TLS 握手失败在源头按 scope 分开，case 再建立自己的时间基线。重复 client IP、
不同 Mock 内容抢占同一端口、运行中修改 scope、设备 IP 漂移、无法归属的 Flow 或握手失败都会拒绝或令
网络证据不完整，不能把另一台设备的 click 算入当前报告。省略 `clientIp` 时仍是
单运行独占 listener；两个独占运行不能绑定同一固定端口。

网络请求记录不设条数上限，也不自动淘汰旧 Flow；是否开启磁盘归档不影响
内存快照保留全部请求。只有显式切换 Scenario、重置对应 client scope 或结束
Worker 才会清除其记录。请求与响应的单条 body 采集预算独立于记录条数，
超出 body 预算仍明确标记截断；在途、归属未知和采集失败也继续如实报告。

代码套件还必须给出并发 worker 和每个平台自己的 Scenario：

```ts
export default defineConfig({
  workers: 2,
  targets: [
    {name: 'android', scenarioId: 'scene_android', project: androidProject},
    {name: 'ios', scenarioId: 'scene_ios', project: iosProject},
  ],
});
```

两个 Scenario 可以从同一份 Mock 数据生成；只要最终 rules / strictHosts、Schema
和 Profile 相同，就共用 `8899` 并同时运行。`workers: 1` 仍会按 job 顺序执行，
因为显式并发预算优先于已连接设备数量。

Network 回归使用两个不同的真实 TCP peer 同时命中一个 listener，并在两边均为
in-flight 时读到独立 scope；Product 回归另验证共享 Worker、引用释放和各 attempt
归档。它证明宿主并发与隔离合同，不替代特定业务 App 的三真机代理接入验收。

三端已用统一 Demo 验证 HTTP 代理、真实 Mock 命中、协议字段/次数和 UI 回读；这不等于任意业务 App 的 HTTPS/固定证书接入已验证。

### 媒体证据合同

录像生命周期是先登记归属再启动，关闭前停止生成新任务，最后确认原生资源、编码器和帧源关闭。明确请求的视频不足或写入失败会使原本 passed 的运行降为 inconclusive。Android 使用原生 180 秒上限并自动续段；iOS 模拟器与真机共用认证 WDA MJPEG；Harmony 使用所选 UiTest 快照或签名 TestKit 连续 PNG，受管 FFmpeg 编码为 MP4。采样/连续来源、主机收帧时间、hash、尺寸和末帧保持进入证据，不以文件存在冒充完整性。

Harmony 未配置独立签名 Helper 时使用官方 UiTest 快照采样；显式配置后使用官方 TestKit 连续 PNG 源。声明连续生产不保证高帧率，也不足以证明短暂闪烁或动画检测质量；实际帧间隔、解码帧数和设备范围见 DEVELOPMENT.md。iOS/Harmony 均需要支持 libx264 的 FFmpeg。MP4 不含音频；Android 11+ 的 `audio.probe` 可采集设备播放 PCM 并返回 RMS、peak、sample count。它是整台设备的播放流，不能据此把声音归属某个 App，iOS/HarmonyOS 没有对应的播放音频后端。媒体源可与 `agent.watch` 共存，关闭时间窗消费者不会中止录像。

## 1.0 版本策略

Vela 1.0 只保留当前产品合同。代码和 workspace 不读取旧 schema，不提供迁移器、
v2/v7 分支、旧命令别名或第二执行引擎。研究材料可以保留在独立 research 目录，
但不会参与运行时依赖。

## 执行能力与当前边界

- 测试代码运行在独立 Node 子进程，设备操作通过 IPC 回到唯一 Service。进程受设备资源记录管理，确认关闭后才释放租约；这不是运行不可信代码的安全沙箱。
- TestBundle 覆盖实际导入模块、配置、最近 package 元数据、锁文件、声明 inputs 和 Wright/Device 运行时。每次执行前拒绝文件漂移；任意运行时文件 I/O 不会被自动冻结。
- DevicePool 使用真实设备租约分配设备，支持本地排队、取消、超时、多台匹配和按条件公平分配。默认同目标串行；fullyParallel 明确开启独立用例调度，依赖用例保留在同组。
- test / worker fixture、按需 fixture、嵌套 test.step、附件和有界 stdout/stderr 共用一次尝试的证据；设备清理与代码清理分别报告。
- Agent planned 策略先给出子目标，每个检查点与最终目标均重新观察并独立复核。未解决前置条件会阻断；相同画面下重复派发同一变更默认被拒绝。
- 主用 GPT / Claude 多模态模型，支持 OpenAI Responses、OpenAI Chat Completions、Anthropic Messages 三种 API 格式。一个默认模型可供 planner / actor / reviewer / insight 使用，按需覆盖角色，复核上下文仍独立。UI-TARS / AutoGLM 动作协议及 Qwen / Doubao 定位协议已作为可选适配器实现，不是基础使用前提；协议回归不证明专用模型的实际效果。
- 桌面时间线连接观察、动作、断言、模型调用、附件和协议流身份；CLI 可导出离线报告及完整性清单。评测使用独立 ground truth 和相同源码 hash，未知结果不会计入正确结果。

原生能力按 `vela device capabilities` 实时返回的操作目录判断。App 安装、卸载、枚举、身份、启动和终止已贯通三端；日志读取支持 Android/Harmony 与 iOS 模拟器，iOS 真机的 `logs.launch` 显式重启所选 App 并采集有界 stdout，结束时终止该 App，不冒充历史统一日志；键盘读取覆盖三端，收起覆盖 Android/Harmony 及有明确 dismissKey 的 iOS；旋转控制覆盖 Android/iOS；剪贴板覆盖 Android 显式前台 Helper、iOS 模拟器和显式前台 WDA 的 iOS 真机；临时聚焦助手后会核验并恢复原 App；Android 权限通过原生 PackageManager 读取与写后核验，Harmony 按当前用户的 BundleManager 清单只读回读已声明权限，iOS 模拟器权限按 simctl 的明确列表控制。Harmony 官方 CLI 的 pinch、旋转与其他未提供的系统控制仍明确不可用；网络与媒体按上述接入条件及来源声明判断。

## 竞争力验收

历史基线 `db6fd3e`（runtime `4198e46a…`）的三真机 Demo 判定为 12/12：9 个正例通过、3 个错误期望正确失败；当时的四包分发也有仓库外安装及桌面运行证据。它们不替代当前 Core 三包和修改后 runtime 的验收；本轮模型、消费者和桌面结果统一记录在 [DELIVERY_REVIEW.md](DELIVERY_REVIEW.md)。复杂业务 App、长任务、跨主机接入、三端长期稳定性与同条件性能对照仍待验收，不能据此宣称全面替代 Mobile Next、agent-device、e2e、Mobilerun、ARTEMIS 或 Midscene。

Android 的原生截图与 ARTEMIS 语义现在贯通 Device、Wright Locator、模型观察和回放身份：输入提示、表单错误和窗口层级不再在中间层丢失。原生快照仍有系统限频，Harmony 的完整观察按需使用未过滤窗口树，并由前后原生 App/视口读数校验；这些限制不能用降低一致性检查来掩盖。具体本地结果与验收范围见 `DEVELOPMENT.md`。

嵌套回收/懒加载列表、原生弹窗遮挡、页面过渡、三端同时取消与设备复用已进入同一个自动化验收入口。CLI/MCP 操作同一个 Service，测试失败的结构化诊断能进入可导出并核验的时间线。回放必须有已验证的 App 内容身份；当前 HarmonyOS 与 iOS 真机不能用版本号开启严格回放。

下面统一记录对照能力、实现和设备证据。真实模型对照必须固定模型、预算、App 与设备，独立统计误判、成功率和成本。

## 底座对照、差距与完成条件（2026-10-07）

以下是 2026-10-07 的对照结论，验收仅适用于文中指定基线：Vela 已有可用的三端移动智能测试主链，当日落实此次确定的四项扩展：测试生命周期、native/DOM 作者 API、声明式视觉模型适配与深定位、设备环境事务与原生诊断。功能、平台支持和设备证明分别记录；仍没有同条件竞品运行结果，不能宣称全面追平或超越。

本次重新读取七个仓库的固定版本源码，HEAD 回读时间为 **2026-10-07 05:47 UTC**。Vela 对照基线为本地提交 `db6fd3e`，不只检查单个历史提交或 README。完整下载归档及 SHA-256 保存在本地 `output/foundation-review-20261006/source-archives.json`，HEAD 清单为同目录 `upstream-heads.json`；公开复核使用下面的固定提交链接。本轮排除打包、签名和发布问题。

| 上游 | 固定提交 | 本次核对的实际实现 |
| --- | --- | --- |
| mobile-next/mobile-mcp | [8793e415][mcp-head] | MCP 工具、mobilecli 边界、本地/远程分配、批量、录屏及崩溃入口 |
| mobile-next/mobilewright | [b81210f9][mw-head] | Screen/Locator、原生与 DOM 桥、设备池和 Playwright fixtures/expect |
| callstack/agent-device | [ff685ad8][ad-head] | 会话/资源管理、原生设置、日志、性能、鸿蒙动作支持范围 |
| tester-army/e2e | [b7ba0097][e2e-head] | 收集、串行组、超时/重试、调度中止、reporter 与移动引擎限制 |
| google/artemis | [351ca842][artemis-head] | Android 语义采集、截图、原生 Operator 与 Validator 动作合同 |
| droidrun/mobilerun | [1935ada3][mobilerun-head] | FastAgent、Manager/Executor、工具注册、轨迹及宏回放分歧处理 |
| web-infra-dev/midscene | [1c2d8f7d][midscene-head] | 模型家族定位适配、DeepLocate、typed actionSpace、Android/iOS/Harmony Device |

### 按完整执行链判断

每一行都区分已有实现和可复现的功能缺口；功能相近不代表方法名、插件或配置可以直接互换。

| 底座方向 | 上游值得吸收的实现 | Vela 实现与 2026-10-07 验收基线 |
| --- | --- | --- |
| 设备所有权、会话和调度 | agent-device 的平台运行时准入与受管资源；Mobilewright 的设备池；mobile-mcp 的远程分配入口 | `device/session.ts`、`pool.ts`、`native-process.ts` 与唯一 Service 提供独占租约、设备匹配/排队/取消、在途动作排空和关闭凭据。`vela host` 将同一 Service 暴露给远程 CLI/MCP，强制认证和 runtime 绑定，公网/LAN 绑定要求 TLS。该历史基线的三端模拟器通过远程组合测试及资源收回，跨宿主 TLS 未验收；云设备创建、计费和厂商接入排除于当前范围。 |
| 观察、实时 Locator 和动作 | Mobilewright 的实时定位/auto-wait；ARTEMIS 的原生语义采集；agent-device 的平台动作和快照 | 已有角色/正则/组合/作用域定位、嵌套与回收列表、窗口遮挡、完整范围证明、delta 重建、原生再核验和 unknown 禁止重放。此次修复父容器中心落入可点击子控件的误触，touch 使用独立落点，读/滚动保留布局范围。新修复只有宿主合同验证，未借用旧真机结果。 |
| 原生与 WebView 混合测试 | [Mobilewright WebViewLocator.page()][mw-webview] 连接原生 Locator 与 Playwright Page/expect；实际可用性取决于 Driver 的 bridge | `screen.webview` 提供三端 DOM Locator/expect、同源 frame、open shadow root 与显式重绑定，复用 CaseExecutor 和报告。角色/无障碍名称使用维护中的 MIT dom-accessibility-api 0.7.1，支持标签、文本/正则、作用域、first/last/nth、状态读取/等待和列表文本断言；每次操作都在绑定文档中重新解析。Android 使用 CDP；iOS 使用 Appium 当前 monorepo 发布的 WebKit Inspector 传输并绑定 native App PID；Harmony 使用官方 API 20+ 显式 TCP 调试端口并核对 App PID/start/UID 与唯一监听 inode。三端核对文档/frame 身份、禁用/遮挡/焦点和预算，unknown 不重放；统一混合 Demo 已在三端模拟器验收，新 iPhone/Harmony DOM 后端尚未做真机验收。 |
| 测试生命周期与 CI | [e2e registry][e2e-registry] 的组/用例配置、串行单元；[scheduler][e2e-scheduler] 的 maxFailures；Mobilewright 复用 Playwright 生命周期与 reporter 生态 | 已补用例/组 timeout/retry 继承、串行组原子选择/分片/恢复/重试、maxFailures、suite fixture/beforeAll/afterAll 和冻结源码的独立 reporter 进程。maxFailures 停止新作业，排空已准入运行；suite hook 只使用 suite/worker fixture，不拿已结束用例的设备端口。自定义 reporter 与内置报告共享不可变最终结果及完整尝试历史。 |
| 智能任务与视觉定位 | [Midscene 模型适配][ms-adapter] 和 [DeepLocate][ms-deep]；[Mobilerun ToolRegistry][mr-tools]、FastAgent/Manager/Executor 的反馈循环 | 已补声明式定位格式、坐标尺度/轴序与缩放/补边，默认先搜索再精定位。当前主用 Responses/Chat/Anthropic 三种格式；可选专用适配器声明动作语法、坐标与图片变换，Qwen/Doubao 请求参数显式配置。`defineAction` 现在可通过显式 tools 集合进入模型决策：描述/schema → 冻结 Worker 回调 → 同一 CaseExecutor 原生端口 → 结果反馈 → 独立断言。工具声明 read/device/external，取消撤销操作权限并保留末尾审计；未知外部副作用禁止整例重试，工具必须 cache:off。当前已有可选 UI-TARS/AutoGLM 动作协议实现；专用模型实际效果与竞品对照尚无在线结论，不能用协议回归或 GPT/Claude Demo 代替。 |
| 探索沉淀与可信回放 | [Mobilerun 宏分歧转 Agent][mr-replay]；e2e 的 agent 录制/回放；ARTEMIS 的动作/轨迹合同 | Vela 同一 CaseExecutor 负责探索与回归；预期、检查点、语义/像素目标和源码身份冻结，结果由独立观察复核。Android 与 iOS 模拟器可绑定已安装内容；真机 iPhone/Harmony 当前无强内容身份，严格回放明确拒绝。回放 fallback 策略必须显式选择，不能用版本号替代内容身份。 |
| 原生环境与故障诊断 | [agent-device Android 设置][ad-settings] 的主题/字号/动画/清数据；[Android][ad-perf-android]/[iOS][ad-perf]/[Harmony][ad-perf-harmony] 性能采集的 native 方法；mobile-mcp 崩溃清单/详情入口 | 已补环境准备/精确恢复事务、所选 App 清数据、`perf.sample`、`crashes.list/detail` 和失败时间线。Android 支持主题/字体/动画，iOS 模拟器支持主题/字体分类；Android/Harmony 性能绑定 PID/start/UID，iOS 模拟器绑定宿主进程，iPhone 内存使用受管 xctrace。崩溃绑定原生 App/时间窗/内容 hash；保留清单不证明全历史无崩溃。不支持的环境写入、iPhone CPU 和 iPhone/Harmony 清数据明确拒绝。 |
| 媒体、协议与报告 | Midscene 时间窗观察与 action/report；agent-device 原生日志/录屏；e2e 事件与 reporter | Android scrcpy 连续帧/播放 PCM、iOS 认证 WDA MJPEG、Harmony 可选签名 TestKit 连续 PNG 均有统一生命周期。UI、真实 HTTP Mock/协议断言、媒体、动作、模型和附件进入同一次运行的证据/时间线，可离线导出及校验。三端 Demo 已验收；HTTPS 固定证书、业务接入、高频/长期稳定和同条件性能仍不能从 Demo 推断。 |

Vela 对应实现集中在 `packages/device/src/{session,pool,viewport,target,scroll,frames,system-operations,applications,webview,environment,diagnostics}.ts`、`packages/wright/src/{locator,runtime,intelligence,agent,grounding,vision,timeline}.ts`、`packages/wright/src/authoring/` 以及 Product 的 `src/{service,model,model-transport,vision-adapter,mcp,diagnostics}.ts` 和 Network。修复及扩展沿这些职责推进，不新增第二执行引擎，也不把 Locator/Agent 逻辑放进硬件控制入口。

### 已核实的平台范围，避免错误对标

- agent-device 的 [Harmony 动作后端][ad-harmony-input] 同样拒绝 pinch/multitouch 与 orientation，其 [Interactor][ad-harmony-interactor] 拒绝 clipboard。这些是当前公开后端共享的边界，不能仅凭总功能表说它已在鸿蒙完成全部能力。Vela 的能力目录仍必须准确声明自己的支持范围。
- e2e 的 [移动引擎合同][e2e-mobile] 明确不提供 `test.setup` 保存会话和 `session:`。浏览器能力不能算作已经验证的移动优势；它的串行单元、超时/重试及 reporter 设计仍值得借鉴。
- Midscene 的 [iOS 帧源][ms-ios] 是 opt-in MJPEG，默认截图；[Harmony Device][ms-harmony] 读取原生截图。三端支持不等于三端都有高帧率连续语义采集。Vela Harmony 的实际 PNG 间隔必须继续公开，不以“连续”保证动画捕获质量。
- agent-device 的 [真机 Apple 日志][ad-console] 使用 CoreDevice console。Vela 真机 `logs.launch` 也是需要显式重启的有界 stdout 采集，不是历史统一日志。iOS/Harmony 播放音频缺失也不能自动推导为所有上游已有。
- mobile-mcp 的远程设备和部分新系统/崩溃能力通过外部 mobilecli 调用。Mobilerun 的 `mobilerun-core-local` 0.6.1 已在 PyPI 公开，MIT 源码包 SHA-256 为 `e27becfc1cfb12b99bf82d1daad89b975c0e4e16923a318e26dfe472abd2c8ec`；本轮核对 Driver supported 声明、Android ADB/Portal、iOS Portal HTTP/WDA 的坐标和失败路径。其 iOS local 明确不支持 uninstall，Android ADB drag 仍未实现，Portal 输入失败可以转 ADB；Vela 保留自己对未知修改禁止重发的合同。其云入口仍委托 mobilerun-sdk；Vela 当前不提供云设备。源码对照也不等于已运行竞品三端验收。

### 自己的产品方向与有限的底座交付项

Vela 的产品主线是 **三端智能移动测试：自然语言探索沉淀为可回归用例，UI 与协议独立核验，失败可沿同一时间线定位**。测试作者通过 Wright 入口完成任务；Device 管理原生设备与资源，Network 提供协议证据，业务 Profile 可选。优秀上游的语义与算法按这条主线吸收，不靠扩大命令数量或重新命名制造竞争力。

把已确认的功能差距收敛为以下四项，每项以真实行为验收，不能以接口声明和单测数量结项：

| 交付项 | 所属层 | 完成条件 |
| --- | --- | --- |
| 完整测试生命周期 | Wright | 用例/组超时与重试继承清楚；串行组按一个单元恢复和重试；maxFailures 停止新调度并排空已有设备工作；suite fixture/hook 清理有证据；自定义 reporter 与内置报告共享最终结果，不能重新实现另一套执行器。 |
| 原生 + DOM 作者 API | Wright 作者入口 + Device DOM 端口 | 同一份测试组合三端 native 和 DOM 定位/断言；目标、窗口/frame、导航身份和 actionability 显式核验；统一 Demo、禁用输入和页面重启后的旧引用在三端模拟器分别验收；未开放调试或不可核验归属的 App 明确拒绝。 |
| 可扩展视觉智能 | Product 模型适配 + Wright | GPT/Claude 通过声明的 OpenAI/Anthropic 兼容 API 处理图片；专用动作/定位协议作为可选扩展；定位支持有预算的区域搜索再精定位；模型可调用的 typed action 明确 schema、描述、作用类型、设备所有权、派发结果和反馈证据；Actor 完成不代替独立验收；用相同任务/模型预算统计误判、成功率、延迟和成本。 |
| 可复现环境与原生诊断 | Device 能力 + Product 证据 | 每项设置有明确支持范围、读回和恢复；清数据仅作用于所选 App；崩溃/性能绑定 App、PID/进程身份、时间窗及原生方法，拒绝缺失/变化数据；结果串入失败时间线。可信自有 DeviceHost 复用同一 lease/cleanup 合同；云厂商分配不在范围内。 |

四项实现共用现有 Wright/Device/Product 合同，具体 API 见各包 README，可重复验收入口及结果见 DEVELOPMENT.md。已完成串行状态/suite 清理、原生性能读取、三端模拟器 native/DOM/frame/shadow、陈旧引用拒绝、真实 Demo 崩溃与真实模型正反例。远程 CLI、MCP、三端调度、认证报告下载及字节校验共用同一 Service。环境事务的部分写入恢复、外部改动拒绝已通过受控传输验证；设备环境写入/恢复及清数据验收仍等显式授权。新后端不套用此前真机的成绩。

2026-10-07 的历史构建完成三端模拟器的语义 DOM、远程 CLI/MCP、拒绝与报告导出验收；真实 `gpt-6.1-sol` 完成五个场景 × 三端共 15/15 正确判定（12 正例、3 正确反例），其中注册工具必须实际执行，结果再由独立原生断言核验，误通过/误失败/无法判定均为 0。最终 runtime 为 `b5986472f7f9c81ba99f863f8d34826f1af7251c4940bd690a636bae23edc6ca`；原始供应商失败、显式补跑和真机连接失败均保留，详见 DEVELOPMENT.md。小样本证明这些链路可运行，不能推广为专用模型质量、长任务成功率或竞品排名。

竞争力判断仍需相同 App、设备、源码、模型/预算与任务集的对照运行，分别报告确定性回归、真实 Agent 成功率/误通过、观察/动作延迟、成本、取消清理和长期稳定；不能用本机 microbenchmark 或统一 Demo 成绩宣称“更快/更准”。该历史基线未覆盖跨宿主 TLS、新 iPhone/Harmony DOM 真机及专用视觉模型的实际效果；云设备不属于本轮范围。当前实施验收与历史记录分开。打包问题另行处理；Appium 的双许可使用 SPDX 选择语义检查，Sharp/libvips 的 LGPL 例外固定到具体包与版本；元数据门禁通过不等于分发义务已完成，不把旧包的许可证结果套用给新依赖。

`db6fd3e` 的三真机验收入口为 `output/parity-native-20261006/delivery-acceptance-reviewed.json`：UI 36/36、真实模型判定 12/12（9 正例、3 正确反例）、媒体 6/6、原生 7/7、网络 3/3。其冻结 runtime 为 `4198e46a6d5307037aef98548350c0fe75b436f8b14bd088e38c273488297490`。2026-10-06 独立触摸区域修复的 TS 编译及相关合同回归 **91/91** 通过，日志在 `output/foundation-review-20261006/contracts.log`；使用 fake native transport 核对三端派发和拒绝，尚未重跑修改后真机，不能套用旧 runtime 的设备结果。

[mcp-head]: https://github.com/mobile-next/mobile-mcp/tree/8793e415a4e0bba68cff8b91d3c5637fae7c2b9e
[mw-head]: https://github.com/mobile-next/mobilewright/tree/b81210f9e544c4e4e686b02f1ec1d9b52e7370ed
[ad-head]: https://github.com/callstack/agent-device/tree/ff685ad80054e874d1044b2888ffa7fcfe5ae673
[e2e-head]: https://github.com/tester-army/e2e/tree/b7ba0097abe950b6cd3da25c45e58087fc77b668
[artemis-head]: https://github.com/google/artemis/tree/351ca8422f7b5b54e80a9c1ce03a222e02415b6b
[mobilerun-head]: https://github.com/droidrun/mobilerun/tree/1935ada390f4e82c93daa97bd2c58f4794fc1699
[midscene-head]: https://github.com/web-infra-dev/midscene/tree/1c2d8f7d0ab1d45d8d60e3ec476d90c6777f8a2b
[mw-webview]: https://github.com/mobile-next/mobilewright/blob/b81210f9e544c4e4e686b02f1ec1d9b52e7370ed/packages/mobilewright-core/src/webview-locator.ts
[e2e-registry]: https://github.com/tester-army/e2e/blob/b7ba0097abe950b6cd3da25c45e58087fc77b668/packages/e2e/src/collect/registry.ts
[e2e-scheduler]: https://github.com/tester-army/e2e/blob/b7ba0097abe950b6cd3da25c45e58087fc77b668/packages/e2e/src/run/scheduler.ts
[ms-adapter]: https://github.com/web-infra-dev/midscene/blob/1c2d8f7d0ab1d45d8d60e3ec476d90c6777f8a2b/packages/core/src/ai-model/models/ui-tars/adapter.ts
[ms-deep]: https://github.com/web-infra-dev/midscene/blob/1c2d8f7d0ab1d45d8d60e3ec476d90c6777f8a2b/packages/core/src/agent/task-builder.ts
[mr-tools]: https://github.com/droidrun/mobilerun/blob/1935ada390f4e82c93daa97bd2c58f4794fc1699/mobilerun/agent/tool_registry.py
[mr-replay]: https://github.com/droidrun/mobilerun/blob/1935ada390f4e82c93daa97bd2c58f4794fc1699/mobilerun/macro/replay.py
[ad-settings]: https://github.com/callstack/agent-device/blob/ff685ad80054e874d1044b2888ffa7fcfe5ae673/packages/platform-android/src/settings.ts
[ad-perf]: https://github.com/callstack/agent-device/blob/ff685ad80054e874d1044b2888ffa7fcfe5ae673/packages/platform-apple/src/core/perf.ts
[ad-harmony-input]: https://github.com/callstack/agent-device/blob/ff685ad80054e874d1044b2888ffa7fcfe5ae673/packages/platform-harmonyos/src/input-actions.ts
[ad-harmony-interactor]: https://github.com/callstack/agent-device/blob/ff685ad80054e874d1044b2888ffa7fcfe5ae673/src/core/interactors/harmonyos.ts
[e2e-mobile]: https://github.com/tester-army/e2e/blob/b7ba0097abe950b6cd3da25c45e58087fc77b668/docs/reference/mobile.mdx
[ms-ios]: https://github.com/web-infra-dev/midscene/blob/1c2d8f7d0ab1d45d8d60e3ec476d90c6777f8a2b/packages/ios/src/device.ts
[ms-harmony]: https://github.com/web-infra-dev/midscene/blob/1c2d8f7d0ab1d45d8d60e3ec476d90c6777f8a2b/packages/harmony/src/device.ts
[ad-console]: https://github.com/callstack/agent-device/blob/ff685ad80054e874d1044b2888ffa7fcfe5ae673/packages/platform-apple/src/logs/coredevice-console.ts
[ad-perf-android]: https://github.com/callstack/agent-device/blob/ff685ad80054e874d1044b2888ffa7fcfe5ae673/packages/platform-android/src/perf.ts
[ad-perf-harmony]: https://github.com/callstack/agent-device/blob/ff685ad80054e874d1044b2888ffa7fcfe5ae673/packages/platform-harmonyos/src/perf.ts
