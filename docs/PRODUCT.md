# Vela 产品设计

## 产品定位

Vela 是三端智能测试产品，不是只针对某个 App 的脚本集合。用户可以输入自然语言目标、结构化用例、XMind、Word 或表格材料，Vela 将它们变成可复核、可冻结、可执行、可回归的测试资产。

Vela 用证据约束智能能力：模型负责理解目标、生成候选用例或在受控设备上选择下一步；Driver 负责真实动作与观察；Wright 用冻结检查和实际证据形成 verdict。动作模型不能在运行时改写预期或凭 done 宣布测试通过。显式 `agent.check` 使用独立上下文复核最新画面，模型判定单独标注；证据不足返回 inconclusive。

## 产品工作流

### 1. 编写与录制

代码用例在独立 Worker 中实时执行；CLI/MCP/桌面仍共享同一个设备所有者和执行合同。测试作者从 `@vela/wright` 导入 `test` 和 `expect`，用 `screen`、`device`
和 `agent` fixtures 编写测试。Locator 支持 role、文本、resource ID、层级、
过滤、组合与位置选择，并在动作前 auto-wait。Inspector 可以在真实设备上选择
元素、执行受保护动作，并生成同样 API 的可编辑代码；临时 `elementId` 不进入代码。

`agent.query` 使用单独的 insight 模型从当前观察提取 Zod 约束的结构化数据。它没有 actor 历史或动作权限，返回结果会在代码子进程里再次校验；查询本身不是断言，不能凭模型输出把用例判为通过。

`agent.watch` 对 Android、iOS、HarmonyOS 采集一个有上限的屏幕时间窗口，并由 insight 模型返回 Zod 约束的结构化结果。iOS 使用 WDA MJPEG 连续帧；Android/HarmonyOS 当前明确标记为按需截图采样。帧序号、主机收帧时间、hash、实际来源和去重关系进入证据；最终语义树在窗口后采集。时间窗口结果也不是 verdict，测试仍需确定性断言。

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
| 网络捕获与 Mock | 支持 | 未接入 | 未接入 |
| 视频 | 支持 | Simulator 支持 | 未启用 |

三端 Demo 使用同一包名 `dev.vela.demo`、同一语义标识和同一功能合同，用于验证 Device 层。真实业务包用于验证业务 Profile；两类结果分别报告。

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

原生能力按 `vela device capabilities` 实时返回的操作目录判断。App 安装、卸载、枚举、身份、启动和终止已贯通三端；日志支持 Android/Harmony 与 iOS 模拟器；键盘读取覆盖三端，收起覆盖 Android/Harmony 及有明确 dismissKey 的 iOS；旋转控制覆盖 Android/iOS；剪贴板只在 iOS 模拟器有已验证端口；权限控制覆盖 Android 和 iOS 模拟器明确列出的权限。Harmony 其余系统控制、iOS/Harmony 网络、Harmony 录像仍有缺口，不用接口占位宣称支持。

## 竞争力验收

当前可以采用的是已验证的三端 UI 测试、受保护动作、回放和证据报告。不能据此宣称全面替代 Mobile Next、agent-device、e2e、Mobilerun、ARTEMIS 或 Midscene。高频视觉采集、复杂真实 App 定位、长任务的模型成功率、三端真机稳定性和干净环境接入还需要同条件对照。

Android 的原生截图与 ARTEMIS 语义现在贯通 Device、Wright Locator、模型观察和回放身份：输入提示、表单错误和窗口层级不再在中间层丢失。原生快照仍有系统限频，Harmony 的完整观察仍需两次 UiTest 树采集；这些限制不能用降低一致性检查来掩盖。具体本地结果与验收范围见 `DEVELOPMENT.md`。

嵌套回收/懒加载列表、原生弹窗遮挡、页面过渡、三端同时取消与设备复用已进入同一个自动化验收入口。CLI/MCP 操作同一个 Service，测试失败的结构化诊断能进入可导出并核验的时间线。回放必须有已验证的 App 内容身份；当前 HarmonyOS 与 iOS 真机不能用版本号开启严格回放。

剩余范围和验收条件以以下固定表为准。真实模型对照必须固定模型、预算、App 与设备，独立统计误判、成功率和成本。

## 固定功能范围与完成条件（2026-10-05）

本表固定 Vela 1.0 的移动智能测试范围。功能存在、实现闭合和设备验收分别判断；不再把 Demo 通过等同于全部功能追平，也不把七个不同产品的功能并集当作 Vela 的范围。新增需求或新上游版本另行记录，不修改本轮完成口径。

对照源码固定于 mobile-mcp `2c6413c8`、mobilewright `c9dedecd`、agent-device `14e1bd7f`、e2e `fd3a0c76`、ARTEMIS `351ca842`、Mobilerun `1935ada39`、Midscene `1c2d8f7d`。HEAD 回读和文件 SHA-256 在 `output/functional-audit-20261005/`。四个上游相对上次复核已更新。

| 编号 | 产品能力与完成条件 | e44abe7 基线 | 本轮处理 |
| --- | --- | --- | --- |
| A1 | 同一份测试、三端 Driver、独占租约、设备池、取消与清理 | 已有，三端通过 | 保留并回归 |
| A2 | 输入/点击/长按/滚动/视觉动作使用新观察，unknown 不重放 | 已有 | 保留并回归 |
| A3 | 作用域、重复项、嵌套/回收列表和原生弹窗 | 已有，三端通过 | 保留并回归 |
| F1 | 通用值断言、软断言、有预算的只读轮询，进入统一 verdict/报告 | 缺失 | 已实现；跨 Worker 验证软失败、禁止轮询动作、未 await 断言、对象/属性/Schema 匹配 |
| F2 | Locator 状态、输入值、边界、集合和元素截图 | 部分 | 已实现；三端输入读取、焦点、边界和裁图通过；未知状态和不完整树仍明确拒绝 |
| F3 | 跳过、聚焦选择、CI 禁止 only，跳过不能冒充 passed | 缺失 | 已实现；依赖被跳过时 blocked，各 reporter 单独统计 skipped |
| F4 | 横向滚动、按键、拖动、双指手势及能力声明 | 部分 | 三端横向往返、Backspace、拖动通过；Android/iOS pinch 通过；Harmony 官方 CLI 未提供 pinch，明确不可用 |
| F5 | 分包安装、前台 App 查询、模拟器构建入口和独立包接入 | 部分 | 已实现；三端前台读取、iOS 模拟器构建安装、四包独立安装通过；真实 split App 安装仍待设备验收 |
| F6 | 快照差异正确重建当前观察；不借差异伪造完整性 | 有接口，部分范围退回全量 | 三端 MCP delta 重建后可用当前 ID 点击；未知/重复身份节点完整刷新，保留 treeComplete:false |
| A4 | test/worker fixture、按需建立、hooks、源码身份、重试、分片、调度 | 已有 | 保留并回归；worker fixture 已提供一次性资源生命周期，不为语法别名另造运行时 |
| A5 | 自然语言规划、分解/检查点、单帧/时间窗提取、独立复核 | 已有 | 保留并回归；真实模型成绩单独验收 |
| A6 | 冻结、语义/图像回放、内容身份失效、多模型角色 | 已有，部分平台无强内容身份 | 保留严格拒绝，不能用版本号放行 |
| A7 | CLI/MCP/桌面共享 Service；图片、诊断、报告导出与完整性校验 | 已有 | 保留并回归 |
| P1 | 剪贴板、键盘、权限、定位、旋转等系统控制 | 各平台不同 | 三端键盘读取、鸿蒙收起通过；新增模拟器位置/硬件按键；剪贴板仍限 iOS 模拟器，权限/旋转按目录声明 |
| P2 | 网络捕获与 Mock | Android 已有；iOS/Harmony 未接入 | 明确属于功能缺口，不能写成“只是没验收” |
| P3 | 录像/媒体证据 | Android、iOS 模拟器已有；iOS 真机/Harmony 缺失 | 明确属于平台功能缺口 |
| V1 | 真机、真实业务包、真实模型的成功率与误判率 | 未完成 | 属于验证缺口，不与 F/P 功能项混合 |
| V2 | 高频采集、Harmony 常驻观察、长运行及干净机器安装 | 未完成 | 分开记录吞吐能力、稳定性和分发证据 |

Mobilerun 当前仍依赖外部 `mobilerun-core-local[cloud]`，其公开主仓不足以证明外部核心实现。云设备租赁、RDP/桌面控制、React/Metro 开发工具、浏览器整套自动化、运营商设备管理不属于本轮移动测试内核，不会为了功能数量拼进 Vela。来源授权与正式发布是发布门槛，不能由功能验收代替。

本轮 F1–F6 是已落实的通用功能组，P1–P3 是仍保留的平台差异与功能缺口，V1/V2 是验证与性能范围。P2/P3 未实现之前，不能声称“除了真机、真实模型和高频采集之外已全部追平”。已有同等流程能力也不代表逐个兼容其他框架的方法名、配置或插件。
