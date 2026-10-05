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

### 2. 规划

显式用例可直接冻结，不依赖模型。自然语言目标由配置的 `WrightModel` 生成候选 `TestCase`，保留来源、限制和未解决前置条件。包含 `preconditions` 或 `unresolved` 的用例不会被静默执行。

### 3. 智能探索

用户指定项目、真机或模拟器、目标和预算。`ExplorationCoordinator` 每轮只向模型提供当前 App 身份、带截断标记的语义树与截图、已完成动作和剩余预算。模型只能返回一个允许的语义动作、`done` 或 `blocked`。

所有动作都复用 `CaseExecutor` 的新鲜观察、唯一定位、动作预算和 unknown-outcome 保护。探索产生 `ExplorationTrace`，不产生业务 verdict。

冻结计划中的 `agent` 步骤会保存语义轨迹。起始观察和目标一致时可以零模型
replay；轨迹过期时根据 strict/fallback/off 策略阻塞或重新规划。模型调用次数、
耗时和 token 用量进入运行事件，连续拒绝的动作会触发停机保护。

### 4. 冻结

只有状态 completed、资源清理完整且至少包含一个已确认动作的探索可以冻结。用户必须提供明确检查项；Vela 再生成确定性的 `TestRequest` 和 `TestPlan`。空探索、未知动作结果或模型自己给出的“通过”结论不能成为用例。

### 5. 执行与留证

`RunCoordinator` 核对项目、计划、Profile、App、设备和 Scenario 身份，获取独占设备租约，按冻结步骤执行。每个动作先写 intent，成功后写 completed；传输失败视为 unknown，后续动作停止且不重放。

设备观察、截图、UI 树、网络流、动作回执和清理结果进入 `EvidenceBundle`。不支持或不完整的证据会形成 blocked、inconclusive 或 unsupported，不会伪装成 passed。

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

MCP 当前 17 个工具：doctor、devices、state、profiles、projects、scenarios、
test、plan、explore、freeze、run、regress、report、status、cancel、cleanup、inspect、debug。模型调用这些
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
