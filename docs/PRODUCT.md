# Vela 产品设计

## 产品定位

Vela 是三端智能测试产品，不是只针对某个 App 的脚本集合。用户可以输入自然语言目标、结构化用例、XMind、Word 或表格材料，Vela 将它们变成可复核、可冻结、可执行、可回归的测试资产。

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

冻结计划中的 `agent` 步骤会保存语义轨迹。回放绑定 TestBundle、安装 App 身份、平台环境、模型角色和执行版本。直接模式可零模型 replay；planned 模式仍独立复核检查点。轨迹过期时根据 strict/fallback/off 策略阻塞或重新规划。模型调用次数、
耗时和 token 用量进入运行事件，连续拒绝的动作会触发停机保护。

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

MCP 当前 19 个工具：doctor、devices、state、profiles、projects、scenarios、
device_capabilities、device、test、plan、explore、freeze、run、regress、report、cancel、cleanup、inspect、debug。模型调用这些
工具时仍受相同的合同、设备租约和证据边界约束。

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

该配置启动 Network listener，并为 Android/Harmony 创建受管 reverse tunnel。App 必须明确配置为使用该地址，`proxy_attached` 只证明监听/映射成立，不证明请求经过代理。iOS 模拟器可直接连接宿主 loopback；iOS 真机使用可达的宿主 IPv4 地址，并显式配置 App 或设备 Wi-Fi 代理。非 loopback listener 必须指定 `tokenEnv`，环境中的凭据至少 24 个字符；代理认证用户名 `vela`，密码为该环境变量值，认证头不会进入网络归档。引擎不会自动修改 iOS/Harmony 系统代理或安装/信任证书；HTTPS 需要被测 App 信任 Vela CA，固定证书不绕过。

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
- OpenAI Responses、Anthropic Messages、Gemini generateContent 共用模型领域合同，可分别配置 planner / actor / reviewer。协议回归已经验证；真实模型准确率和付费额度不由这些回归证明。
- 桌面时间线连接观察、动作、断言、模型调用、附件和协议流身份；CLI 可导出离线报告及完整性清单。评测使用独立 ground truth 和相同源码 hash，未知结果不会计入正确结果。

原生能力按 `vela device capabilities` 实时返回的操作目录判断。App 安装、卸载、枚举、身份、启动和终止已贯通三端；日志读取支持 Android/Harmony 与 iOS 模拟器，iOS 真机的 `logs.launch` 显式重启所选 App 并采集有界 stdout，结束时终止该 App，不冒充历史统一日志；键盘读取覆盖三端，收起覆盖 Android/Harmony 及有明确 dismissKey 的 iOS；旋转控制覆盖 Android/iOS；剪贴板覆盖 Android 显式前台 Helper、iOS 模拟器和显式前台 WDA 的 iOS 真机；临时聚焦助手后会核验并恢复原 App；Android 权限通过原生 PackageManager 读取与写后核验，Harmony 按当前用户的 BundleManager 清单只读回读已声明权限，iOS 模拟器权限按 simctl 的明确列表控制。Harmony 官方 CLI 的 pinch、旋转与其他未提供的系统控制仍明确不可用；网络与媒体按上述接入条件及来源声明判断。

## 竞争力验收

当前可以采用的是已验证的三端 UI 测试、受保护动作、回放和证据报告。真实模型在三台真机统一 Demo 上的 12 项判定与预声明结果一致：9 个正例通过、3 个错误期望正确失败，未出现误通过。四个 npm 包已在本机仓库外以空缓存、公开 registry 安装，实际 macOS 桌面包已验证启动及三端报告显示。复杂业务 App、长任务、跨主机接入、三端长期稳定性与同条件性能对照仍待验收，不能据此宣称全面替代 Mobile Next、agent-device、e2e、Mobilerun、ARTEMIS 或 Midscene。

Android 的原生截图与 ARTEMIS 语义现在贯通 Device、Wright Locator、模型观察和回放身份：输入提示、表单错误和窗口层级不再在中间层丢失。原生快照仍有系统限频，Harmony 的完整观察按需使用未过滤窗口树，并由前后原生 App/视口读数校验；这些限制不能用降低一致性检查来掩盖。具体本地结果与验收范围见 `DEVELOPMENT.md`。

嵌套回收/懒加载列表、原生弹窗遮挡、页面过渡、三端同时取消与设备复用已进入同一个自动化验收入口。CLI/MCP 操作同一个 Service，测试失败的结构化诊断能进入可导出并核验的时间线。回放必须有已验证的 App 内容身份；当前 HarmonyOS 与 iOS 真机不能用版本号开启严格回放。

下面统一记录对照能力、实现和设备证据。真实模型对照必须固定模型、预算、App 与设备，独立统计误判、成功率和成本。

## 对照能力、实现与证据（2026-10-06）

功能实现、设备验收和同条件对照分别记录。此表用于完整盘点已复核的七个上游与 Vela 的移动智能测试能力；未完成的能力不能改列为已完成，Demo 通过也不能证明任意业务 App 的成功率。对照源码和版本变化均保留身份，以便复核。

对照源码固定于 mobile-mcp `2c6413c8`、mobilewright `c9dedecd`、agent-device `14e1bd7f`、e2e `fd3a0c76`、ARTEMIS `351ca842`、Mobilerun `1935ada39`、Midscene `1c2d8f7d`。HEAD 回读和文件 SHA-256 在 `output/functional-audit-20261005/`。四个上游相对上次复核已更新。

| 编号 | 产品能力与完成条件 | e44abe7 基线 | 本轮处理 |
| --- | --- | --- | --- |
| A1 | 同一份测试、三端 Driver、独占租约、设备池、取消与清理 | 已有，三端通过 | 保留并回归 |
| A2 | 输入/点击/长按/滚动/视觉动作使用新观察，unknown 不重放 | 已有 | 保留并回归 |
| A3 | 作用域、重复项、嵌套/回收列表和原生弹窗 | 已有，三端通过 | 保留并回归 |
| F1 | 通用值断言、软断言、有预算的只读轮询，进入统一 verdict/报告 | 缺失 | 已实现；跨 Worker 验证软失败、禁止轮询动作、未 await 断言、对象/属性/Schema 匹配 |
| F2 | Locator 状态、输入值、边界、集合和元素截图 | 部分 | 已实现；正则文本/标签/占位符及筛选跨 Worker；attached/visible/hidden/detached 等待；精确数量与否定筛选按需获取完整原生范围；count 仍不代表懒加载列表总数 |
| F7 | 冻结截图基线与确定性视觉回归 | 缺失 | PNG 基线属于 TestBundle inputs；有预算的匹配等待、显式阈值/遮罩、baseline/actual/diff 与完整性导出 |
| F8 | 独立视觉定位与动作前校验 | 部分 | agent.locate/tap 使用 insight；整个目标区域绑定截图并贯通三端原生复核；歧义或变化拒绝派发；真实模型成绩单独记录 |
| F3 | 跳过、聚焦选择、CI 禁止 only，跳过不能冒充 passed | 缺失 | 已实现；依赖被跳过时 blocked，各 reporter 单独统计 skipped |
| F4 | 横向滚动、按键、拖动、双指手势及能力声明 | 部分 | 三端横向往返、Backspace、拖动通过；Android/iOS pinch 通过；Harmony 官方 CLI 未提供 pinch，明确不可用 |
| F5 | 分包安装、前台 App 查询、模拟器构建入口和独立包接入 | 部分 | 已实现；三端前台读取、iOS 模拟器构建安装、四包在仓库外空缓存安装通过；实际 macOS 包启动/报告通过；真实 split App 安装仍待设备验收 |
| F6 | 快照差异正确重建当前观察；不借差异伪造完整性 | 有接口，部分范围退回全量 | 三端 MCP delta 重建后可用当前 ID 点击；未知/重复身份节点完整刷新，保留 treeComplete:false |
| A4 | test/worker fixture、按需建立、hooks、源码身份、重试、分片、调度 | 已有 | 保留并回归；worker fixture 已提供一次性资源生命周期，不为语法别名另造运行时 |
| A5 | 自然语言规划、分解/检查点、单帧/时间窗提取、独立复核 | 已有 | 保留并回归；真实模型成绩单独验收 |
| A6 | 冻结、语义/图像回放、内容身份失效、多模型角色 | 已有，部分平台无强内容身份 | 保留严格拒绝，不能用版本号放行 |
| A7 | CLI/MCP/桌面共享 Service；图片、诊断、报告导出与完整性校验 | 已有 | 保留并回归 |
| P1 | 剪贴板、键盘、权限、定位、旋转等系统控制 | 各平台不同 | 三端键盘读取、鸿蒙收起通过；模拟器位置/硬件按键已提供；Android 模拟器/真机和 iOS 模拟器剪贴板与 App 恢复、Android 权限读写/回读通过；iOS 真机显式 foreground:true 的原生读取及 App 恢复通过，写入端口已有合同回归，未覆盖用户真机剪贴板；Harmony 剪贴板仍按目录拒绝 |
| P2 | 网络捕获与 Mock | Android 已有；iOS/Harmony 未接入 | 三模拟器与三真机 Demo 的显式 App 代理、受管 reverse tunnel、iOS LAN 代理认证、真实 HTTP Mock/协议断言/UI 回读通过；业务 App 接入与 HTTPS 仍须按 App 条件验证 |
| P3 | 录像/媒体证据 | Android、iOS 模拟器已有；iOS 真机/Harmony 缺失 | Android 自动续段、原生 H.264 连续观察及设备播放 PCM、iOS WDA 连续帧编码、Harmony 可选签名 TestKit 连续 PNG 已实现；三真机实际解码、时间窗共存及取消清理通过；Android 真机超过 180 秒续段已有独立证据。MP4 无音频，Harmony 无帧率保证；最新运行身份和证据见 DEVELOPMENT.md |
| V1 | 真机、真实业务包、真实模型的成功率与误判率 | 未完成 | 三真机统一 Demo 的真实模型评测 12/12 符合预声明判定，9 正例通过、3 反例正确失败，无测试重试/缓存；复杂业务 App 与长任务尚未验证 |
| V2 | 高频采集、Harmony 常驻观察、长运行及干净机器安装 | 未完成 | 三端连续原生源、Harmony 独立签名 Helper、媒体清理与本机仓库外空缓存包安装已验证；Harmony 未配置 Helper 时为快照，配置后连续生产也不保证高帧率。跨主机安装、长期稳定性与同条件吞吐仍未验证 |

Mobilerun 当前仍依赖外部 `mobilerun-core-local[cloud]`，其公开主仓不足以证明外部核心实现。对照采用实际移动测试流程和可检查源码，不将未公开的核心当作已审透。Vela 保持 Wright 的统一作者 API、Device 原生能力和 Network 协议证据；来源授权与正式发布分别记录，功能验收不能代替它们。

F1–F8 与 P2/P3 均有同一执行引擎下的实现和自动化入口；本轮新增设备结果见 DEVELOPMENT.md。P1 保留明确的平台差异，V1/V2 保留真实业务、模型、长期稳定性与性能验收边界。当前三端 UI+协议回归、可信动作、资源管理和失败取证具备可对标能力，不能据此宣称全面替代七个上游。已有同等流程也不代表逐个兼容其他框架的方法名、配置或插件。最新结果见 DEVELOPMENT.md 的 2026-10-06 验收记录。
