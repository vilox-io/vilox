# Vilox capability mapping

这份文件把 master 中既有能力、上游调研和 clean-rebuild 的最终归属放在同一张表里。**最终目标以 [FINAL-VILOX-ARCHITECTURE.md](FINAL-VILOX-ARCHITECTURE.md) 为准**；本表区分现有实现和目标归属，不能把旧包已删除理解成设备能力不再提供。真机和发行状态仍以 `docs/requirements.json` 与 `.checks/verification/` 收据为准。

## 旧 Vilox 能力到新边界

| 来源能力 | 最终归属 | 当前实现 | 处理决定 |
|---|---|---|---|
| 内置测试 API `test` / Flow / data / fixture | 内置测试作者 API（Worker 是内部 attempt 载体） | `worker/src/index.ts`, `worker/src/runner.ts` | 随共同底座提供的作者工具链；复用 Go 领域 API，基础操作不依赖 Test |
| 作者 Locator / auto-wait / expect | Go Device actionability + 作者 Locator 门面 | `worker/src/index.ts`, `engine/internal/orchestrator/ops.go` | 当前等待分布在 TS/Go；目标统一迁至 Go Device，作者客户端不再另有等待 owner；输入仍以 inputId 单次准入 |
| 原生复合定位、属性和正则 | Engine canonical Selector + 作者 Selector AST | `engine/internal/selector/parse.go`, `engine/internal/selector/resolve.go`, `worker/src/selector.ts` | Go RE2 是唯一匹配器；JS 不解释原生查询；未知事实不变成未找到 |
| OCR / Screen 文本定位 | Engine 本地 Apple Vision + 作者 Screen 门面 | `engine/internal/screentext/`, `engine/internal/orchestrator/screentext.go`, `worker/src/screen.ts` | 只读取实际 masked 截图；同帧条件、图像哈希、行框与证据绑定；非 macOS 明确不可用 |
| 跨页结构数据采集 | 作者 collect，输入仍由 Engine 准入 | `worker/src/collect.ts`, `worker/src/index.ts` | 必须证明起止边界、稳定键及连续顺序重叠；限页、冲突或未知操作保留 partial，不能当全量 |
| 作者 Agent / exploration / replay | Engine exploration + Worker op bridge | `engine/internal/orchestrator/explore.go`, `engine/internal/orchestrator/ops.go` | Planner 只能提出 intent；Engine 负责预算、准入、设备租约和 verdict |
| 作者 report / evidence / verdict | Engine sealed report + Mac App 视图 | `engine/internal/evidence/`, `engine/internal/orchestrator/results.go`, `desktop/src/features/Runs.tsx` | 业务结论不能由模型自述产生 |
| 独立 Device SDK / lease / observation / native input | Go Device（Authority + platform Providers） | `engine/internal/authority/`, `engine/internal/providers/` | 独立 npm SDK 不列为本版发行要求；CLI/MCP/本机 API 可独立复用，设备权威不下沉到 Worker/客户端，不保留第二份 lease/input journal |
| Android driver / WebView / wireless | Android Provider + `device/android` | `engine/internal/providers/android/`, `device/android/` | 官方 adb/UiAutomation 适配；无线身份必须重新核对 |
| iOS XCTest/WDA execution | iOS Provider + `device/ios` | `engine/internal/providers/ios/`, `device/ios/` | 官方 Xcode/devicectl 优先；不依赖独立状态 App 心跳 |
| Harmony driver / UiTest | Harmony Provider + `device/harmony` | `engine/internal/providers/harmony/`, `device/harmony/` | 官方 UiTest HAP；不复用来源不明 agent.so |
| Bilibili profile / placement / fixture / PB patch | Project-owned fixture/profile assets | `fixtures/cases/`, `fixtures/proto/`, `docs/research/` | 通用 Engine 不内置业务；搜索样例通过 Mock scope + network obligation 接入 |

## 本轮目标边界与现状差距

- 取消 `@vilox/device`、`@vilox/network`、`@vilox/test` 三个独立 npm SDK 的发行要求。私有生成客户端与测试作者 API/类型/worker 随共同 CLI/runtime 底座提供，保留固化代码和回归能力；基础复用通过 CLI/MCP/本机 API。已改为私有内置 `@vilox/test`，收集/执行直接绑定同一运行时；编辑器类型接入、Go 统一等待与按需组合仍需继续完成。
- NetworkSession/端点为主、device route 可选；`network.open` 不要求 deviceId，同设备可建多个独立会话，设备路由仍要求明确关联。Run、草稿试跑、验证和探索通过 `networkSessions: {deviceId: sessionId}` 显式选择并冻结借用；不按设备猜选邻近会话。共享不可变规则与 Mock 状态的生命周期仍须分别核对，不能把规则哈希当作有状态 Mock 验收。
- CLI/runtime 必须提供；Mac App、Runtime 安装器/MCP 配齐匹配底座，同时保留共用 React 的 Web。每用户一个 Engine/store、多个工作区，按需构造领域；Mac/CLI/MCP 共同启动/复用、Web 共同入口、保持运行直到显式 stop（无 LaunchAgent）及独立恢复目录已有本轮源码与定向检查；实际安装物/跨入口最终验收仍须单独留证。保留 Tauri/Rust 文件/字节薄桥，保留回环 Web 适配器并核对浏览器接入边界，不新增第二 UI。
- Studio/CLI/MCP 都调用 Engine API，不经测试作者层；`vilox mcp` 是持续 MCP 服务的启动方式，不为每个工具调用再 shell 一次 CLI。MCP 已新增无项目设备/App 管理委托，项目设备变更受 mcp.device 限定；网络和完整 UI 控制的曝光仍待继续完善。旧 MCP alias 与任意 CLI RPC 透传已删除。

## 调研来源到设计决策

| 来源 | 吸收机制 | 明确不吸收 | 落点 |
|---|---|---|---|
| DITING Planner/Worker/frontier | 有预算的 intent、探索图、人工介入、证据关系和复测链 | PostgreSQL、多租户、漏洞/资产模型、transcript 重放 | `explore.go`, `model`, `evidence`, `verification.submit` |
| gradation_air | 以 canonical case family、platform variant、Mock/fixture/oracle 版本迁移，不把 2265 个函数名当新 case | 运行旧 Python harness、旧全局 rules_store、旧代理 | `docs/research/`, `fixtures/cases/search.vilox.ts`, `docs/requirements.json` |
| proxypin-mcp-workbench | 一个工作台内管理流量、API 资产、场景和 MCP | 独立 Mock MCP、全局规则模式 | `desktop/src/features/Network.tsx`, `network.*` |
| bmitmproxy / Hassan | Flow→Mock 短路径、匹配解释、请求/响应编辑 | 把 addon 生命周期当宿主 authority | `engine/internal/netplane`, Network inspector |
| Goblin / HTTP2 代理 | 连接归属、HTTP/2 frame、Mock、设备维度和回放证据 | 未验证的全局代理切换 | `netplane.go`, `proxy.go`, `Flow` schema |
| MobileRun / Mobilewright / mobile-mcp | 前后 observation、Locator 派生、显式 device target、带类型资源引用的任务卡视图 | 云账号、模型 thought、隐式 current device、永久坐标兜底 | Device Locator、Desktop 资源视图、Test run/verification scope（无统一 Task 状态机） |
| iCTRL / MobileRun Portal | 控制、诊断、连接 generation 分离；迟到回调不能污染新连接 | 手机额外 pairing/heartbeat 产品入口、global revoke | Authority lifecycle、provider recovery、Desktop diagnostics |

## 当前验收状态

[requirements.json](requirements.json) 是需求、源码映射与状态的权威来源，[IMPLEMENTATION-MATRIX.md](IMPLEMENTATION-MATRIX.md) 由生成器输出。历史验收值保留为历史记录，缺失收据或没有当前源码身份的记录不作为本轮通过证明。

- 生产设备平台只有 Android、iOS、HarmonyOS。内部 test double 位于 `engine/internal/testsupport/device/`，只由 Go 测试引用；产品没有模拟设备启动、文件凭据或模拟环境配置。
- 原生构建、真机输入与无线、Mac 实际交互/文件导入/流式导出、发行包和最终父级／独立审核分别留证；当前矩阵未登记收据的条目保持待验证。
- DOM / WebView 专用端口和 JSON 请求／响应结构化 patch 已有实现与合同检查。原 Demo 的 Android Hybrid 表单、frame、shadow 有历史候选执行证据，iOS 三个场景有同源 r13 执行证据；这些只覆盖各自记录的候选，当前根树和 Harmony 仍须分别验证。`data.json` 的冻结作者数据读取不作为 HTTP JSON patch 的证据。
- beforeEach / afterEach、JSON 数据读取及 Agent.check 已有实现；Worker 生命周期检查覆盖已处理的失败、遗漏 await 和未知输入隔离。最终设备与故障场景仍须用同源候选验证，不能以 API 名称或单元测试存在宣告完成。
- 日志、模型支持的证据类型与界面使用原始内容，不经过脱敏、遮罩或本地加密。

原生观察必须声明 `treeStructure`。Android Accessibility 和 iOS XCTest 返回真实
`hierarchical` 树；Harmony 通过 UiTest 整树快照保留真实窗口及子节点，并按原生
accessibility/window/hash 元组绑定输入，见[采集边界](../third_party/harmony-capture.md)。
该新路径已编译并完成局部测试，实际模拟器／真机验收仍待完成。
链式 Locator、带 descendant 条件的 wait/assert/screenshot 及
指定 container 的自动滚动只使用真实后代关系；空子树不会吸纳矩形重叠的兄弟节点。
平面观察的结构查询明确返回 `UI_HIERARCHY_UNAVAILABLE`，检查结果保留
tree/screenshot 证据并记为 `unverified`，不能算未找到、通过或完整功能验收。
`flat` 不额外禁止无层级关系的全局唯一节点读取、输入和检查；这些操作仍须通过各自
真实能力、准入和回执校验。全屏自动滚动还要求连续观测中的明确键盘状态和稳定
surface，不能仅凭全局节点可用就宣称滚动可用。

Harmony 的[原生 Capture](../device/harmony/entry/src/main/ets/native/NativeExecutor.ets)
未直接提供 `keyboardVisible`；[Go Provider](../engine/internal/providers/harmony/keyboard.go)
在同一显式 HDC target 上读取 WindowManagerService 窗口表，按输入法窗口类型
`2105`、非负 ZOrd 和正尺寸补充状态，不以输入法已启用代替可见。原生 capture 前
核对硬件身份，再通过现有
`ProbeControl` 校验 hello 的协议／源码及 provider／journal／controller／epoch
身份，不为只读元数据重复传输完整历史 journal。读取窗口表后，
再次核对同一硬件和 provider／journal／controller／epoch。接入记录存在
`bootIdentity` 时，两端还必须匹配真实 boot；未开放 kernel boot ID 的设备仍须
通过完整的硬件和原生连接校验，不编造 boot，也不据此放宽未知输入恢复。
任一身份校验缺失或失败只将键盘状态保留未知，不丢弃原生 capture。两端附加探测各最多三秒，
服从调用方更短的 deadline，不缩短原生 capture 预算，也不重试。这是一次观察内
的身份夹读，仍不保证窗口表与截图的 UI 状态原子一致。
[Authority](../engine/internal/authority/observe.go) 仍只在两次读数均有效且相等时
保留布尔值；读取失败、格式不支持或状态变化保留未知，
[Worker](../worker/src/index.ts) 不会把未知当作键盘关闭来准入自动滚动。
当前 Harmony 全屏自动滚动及本次夹读仍需运行验收，不能宣称保留了完整能力。

Harmony 当前从同次 UiTest 整树快照保留真实父子关系，并将捕获节点的
accessibility／window／hash 身份绑定到最终 Component；详见[采集边界](../third_party/harmony-capture.md)。
独立 `uitest dumpLayout` 的层级不能按文本、数组次序或几何拼接进现有捕获。
原 Demo 的双列隔离、横向容器和拖动前容器滚动义务继续保留；有层级源码不代表
这些 scope 场景已通过最终候选的运行验收。

内部测试、源码 mapping、历史构建或模型边界测试不能提升真机与发行状态。

## 捕获事实与派生读取

`treeComplete` 只表示该次声明范围的枚举没有截断或丢失节点，不代表虚拟化列表的
全部业务数据，也不代表树与截图是原子事务。缺失完整性或属性时，Selector 返回
不可判定；`and/or/descendant/filter/nth` 共享同一有限预算解释器。原先单独的
`scope[]` 请求已删除，作用域只能写成 canonical descendant AST。原生执行器只接收
Engine 第一次准入解析出的 `nodeId`，重复 inputId 查询不重新解析或派发。

`role` 是明确的平台类型归一化：已知 Button、原生可编辑类型等映射到对应角色，
其他已声明类型为 `generic`；不会按点击能力、标签、业务 ID 或坐标猜角色。
平台没有提供的事实保留未知，例如 iOS 不伪造 `scrollable`。遮挡后的事实列入
`unavailableFields`，不能把 `[masked]` 当原生值做否定匹配。

OCR 是原截图的只读派生，识别完成不刷新捕获时间。发布前仍核对原控制权、设备
generation 和输入状态；真实点击独立执行原有的新鲜度和输入校验。
当前已有真实 Apple Vision、SQLite 和证据链的本地集成检查，尚不等于三端截图
与 OCR 点击的当前候选验收。
最新候选在本机 accurate/revision 3 的官方 API 独立探针仍失败，旧通过记录不能
覆盖当前失败。Apple Vision 沿用旧实现，并非多后端横评结论；多项目实际路线、
不同执行位置及选型限制见[界面感知复核](research/SCREEN-PERCEPTION-COMPARISON.md)。

独立视觉定位已映射到 `Agent.locate → VisualTarget.read/click/type`。直接定位或
搜索／精确两阶段共享同一模型预算；证据层内部从已核实截图裁图并保留原图引用、
区域和尺寸变换。延迟操作把历史目标图与当前截图明确分开，重新定位后再核对
归属、视口、输入状态及目标像素；三端执行器在实际触点前比较同区域像素。
视觉输入要求唯一真实 editable 节点，Canvas 可以坐标点击，不能伪造编辑属性。
Harmony 当前仅有公开 API 明确支持的 TextInput 可确认 editable，TextArea、Search
和自定义类型没有对应事实时保留未知。

当前已有 Engine／模型／证据与 SDK 的本地链路检查，三端原生保护分别有生产源码
单元或 SDK 检查；这些不代替统一构建及实际设备运行。Flow 静态选择器也已接入
同一 AST 和 Engine 编译器，动态函数内才创建的 Flow 不能冒充静态已收集覆盖。
