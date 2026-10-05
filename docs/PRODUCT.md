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

原生能力按 `vela device capabilities` 实时返回的操作目录判断。App 安装、卸载、枚举、身份、启动和终止已贯通三端；日志支持 Android/Harmony 与 iOS 模拟器；键盘/旋转控制目前覆盖 Android/iOS；剪贴板只在 iOS 模拟器有已验证端口；权限控制覆盖 Android 和 iOS 模拟器明确列出的权限。Harmony 其余系统控制、iOS/Harmony 网络、Harmony 录像仍有缺口，不用接口占位宣称支持。

## 竞争力验收

当前可以采用的是已验证的三端 UI 测试、受保护动作、回放和证据报告。不能据此宣称全面替代 Mobile Next、agent-device、e2e、Mobilerun、ARTEMIS 或 Midscene。高频视觉采集、复杂真实 App 定位、长任务的模型成功率、三端真机稳定性和干净环境接入还需要同条件对照。

Android 的原生截图与 ARTEMIS 语义现在贯通 Device、Wright Locator、模型观察和回放身份：输入提示、表单错误和窗口层级不再在中间层丢失。原生快照仍有系统限频，Harmony 的完整观察仍需两次 UiTest 树采集；这些限制不能用降低一致性检查来掩盖。具体本地结果与验收范围见 `DEVELOPMENT.md`。

嵌套回收/懒加载列表、原生弹窗遮挡、页面过渡、三端同时取消与设备复用已进入同一个自动化验收入口。CLI/MCP 操作同一个 Service，测试失败的结构化诊断能进入可导出并核验的时间线。回放必须有已验证的 App 内容身份；当前 HarmonyOS 与 iOS 真机不能用版本号开启严格回放。

剩余重点是 Harmony 常驻观察、Android 高频采集、真实业务 App 与真机长运行，以及真实模型成功率对照。模型评测必须固定模型、预算、App 与设备，用独立预期统计误判和成功率。Vela 的产品优势要以“自然语言探索沉淀为稳定回归、UI 与协议共同判定、失败可追溯”的实际收益证明。
