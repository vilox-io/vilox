# Vilox 架构、分层与代码组织

跨路线研究、整体重构顺序及当前/未来能力边界见 [整体演进](EVOLUTION.md)。

## 执行合同与底座归属

`TestPlan.definition` 冻结业务配置、用例、用途与声明的业务需求。设备、代理路由和本机 descriptor 路径不参与定义 hash；完整编译 schema 的 hash 仍属于业务定义。`runtime.bind` 创建不可变 `RuntimeBinding`，绑定定义 hash、已安装 runtime、精确设备、环境与路由。执行前核对这些身份；执行回执保存实际设备会话、App 身份、原生上下文及网络激活窗口。CLI、MCP、Mac 使用同一 Service 合同。运行时文件替换必须重连，不能给已加载的旧进程重新标记版本。

代理基础设施由 `ProxyService` 归属，消费者持有精确 TCP peer 的 `NetworkSession`。`networkRoute.service = {kind:'existing', workerId, storePath}` 显式引用已登记的代理；未提供该引用时才拥有新基础设施。协议版本 2 的 acquire / prepare / activate / snapshot / release 使用独立会话能力与精确 worker 身份。不同 peer 的私有 Mock 库彼此隔离；准备不改变生效规则，激活返回配置与证据窗口回执。释放先恢复原 peer 配置并持久化证明，再归还归属，借用者不会停止现有代理。释放 ACK 丢失可认证重试；释放持久化失败时仅允许继续释放。PID 消失不能证明配置恢复；基础设施整体丢失时不得推断恢复成功。

NetworkWorker、NetworkSession、Android 代理租约与恢复入口共同使用 `ownerMachineId` 验证本机归属。该 hash 来自 macOS IOPlatformUUID、Linux machine-id 或 Windows 系统 UUID；缺失、无效、歧义或其他机器的标识均拒绝，hostname 与 LAN IP 只作为显示信息。机器标识不能替代进程、精确 worker、私有会话能力和归还证明。准备失败后没有已确认激活窗口时不能读取流量证据；收尾读取错误保留为附加限制，不覆盖最初准备失败。

代理流量保存在按 epoch / peer / window 索引的 Bolt 证据库，已完成 HTTP 正文离开工作内存，无记录数驱逐上限。元数据查询不反序列化正文；正文读取显式请求。分页读使用短事务和磁盘清单固定记录及正文修订，不跨请求持有读事务。持久化、正文序列化和流量准入等待位于配置锁之外。写入失败、未知 peer、原生拦截失败和请求未完成均保留为证据限制。离线 `--import-evidence history.json --evidence new.db` 只能创建新库，保留旧历史及丢失标记，不能补回先前丢失的记录或证明业务通过。

三端 `ObservationRequest` 声明树范围、完整性和图像用途，coverage 返回每个维度是否满足。App 计数及不存在断言要求完整 App 范围证明；子树不能替代该证明，缺失或歧义根节点返回不可用。iOS 的目标 App 快照不能证明全部系统窗口。上下文图片不能用于图树对齐判断。观察成功及失败均记录耗时。当前 subtree 合同从已采集的原生树派生范围，尚不代表原生采集成本按子树缩减。

计划的 `observe` 动作及 `vilox_debug` 的 start / attach / observe / act 接受显式 `request`，其维度优先于旧 screenshot / tree 参数。`image:'context'` 保存同一前台与几何范围内的参考图，不要求动态文本与原生树逐项一致，coverage 标为 `context-only`。iOS 此模式使用一次完整树及轻量窗口／方向核对；Android 与 Harmony 仍核对截图前后的原生上下文。`image:'aligned'` 继续要求前后原生树一致，变化时拒绝，参考图不能降格替代这个证明。语义动作仍在原生派发点核对目标，像素动作仍按既有局部像素复核合同执行。秘密输入禁止像素时显式 request 同样被限制为 `image:'none'`。

批次仅在同一设备归属下复用准备。每个输入重新读取原生准备身份、App 安装守卫与运行上下文；支持纳秒文件身份的 Android APK 在身份未变时复用已验证字节，变化时重新哈希。无法获得强安装字节证明的平台在回执中明确 `installationContentVerified:false`。外部安装或原生上下文改变立即阻止动作派发，unknown 动作不重播。

用途包括 unspecified / capture / probe / business。business 要求显式需求绑定精确 case 与 check；报告同时保存已执行检查的 verdict 和声明业务覆盖。只运行部分用例、采集或 Mock 探针通过，不产生完整业务验收。声明需求全部证明、执行通过且清理完成后，声明业务覆盖才是 complete；未声明的产品要求仍不属于该证明。

## 单次观察会话

Wright 的 `observeSession` 是共用的一次采集事务。请求和回执分别通过 `ObservationSessionRequestSchema`、`ObservationSessionResultSchema` 校验；`ObservationSchema` 核对原生范围、完整性、设备/App、时间与图像来源，回执核对原始 PNG、几何和每份 OCR 配置/结果。严格 schema 用于该新入口，不改变旧观察入口的全局准入。

CaseExecutor/TestRuntime → `screen.snapshot` → frozen Worker RPC，以及 Service `debug.snapshot` → MCP `vilox_snapshot` / CLI `debug snapshot` 使用同一核心。Service 继续排队到已有 Debug/Inspector 的 DeviceSession；不建立第二 owner，不更新会话的可操作当前观察，也不清除 unknown/needsObservation。SDK 更新本段代码所见的 current observation，但仍不签发 OCR target，输入在派发点继续复核。

`acquisitions:1` 计一次 Driver.observe 事务；平台内部为证明前后台或图树一致性所需的前后原生读取仍保留，不表示只有一次底层 RPC。

会话只在单次调用内去重 OCR 配置，不跨调用缓存页面、不猜 TTL、不重试采集或自动替换 provider。识别器只拿该次观察与配置的副本，非 completed 结果停止后续配置；错误与 cleanup 归属沿用已有合同。每次新调用、动作后和另一个设备均独立采集。当前只有已接通的 Apple Vision backend，其他 provider、实时帧消费者质量和通道冷恢复仍属后续阶段。

结果存为不可变 JSON 附件，`observation_session` 事件只保留有界摘要。报告显示一次采集、实际识别/复用数与耗时，保留各 OCR 事件；耗时有包含关系，不相加成墙钟。组合收据最终持久化及事件写入仍受原始预算约束，但不包含在收据自身内层采集/OCR计时中。

## 总体分层

```mermaid
flowchart TB
  Author["Test author"]
  Product["Vilox Product<br/>Desktop · CLI · MCP · Service · Store"]
  Wright["@vilox/wright<br/>test · locator · agent · run · report"]
  Device["@vilox/device<br/>discover · lease · Android · iOS · HarmonyOS"]
  Network["Vilox Network<br/>capture · mock · JSON · gRPC/PB · WebSocket"]
  Profile["@vilox/profile-bilibili<br/>placements · fixtures · protocol hooks · business oracles"]

  Author --> Wright
  Product --> Wright
  Product -. "composition · doctor" .-> Device
  Product --> Network
  Product -. "explicit optional distribution" .-> Profile
  Wright --> Device
  Profile --> Wright
  Profile -. "implements ProtocolProfile" .-> Network
```

依赖方向保持单向：

- Product 是组合根，选择 Project 的 `profileId`，注入 Store、Model、Device、Traffic 和 Profile。
- 测试作者只使用 Wright。Wright 只知道通用测试合同、Device 合同和
  `TestProfile` 接口，不知道 Bilibili、SQLite、Electron 或模型供应商。
- Device 不知道 Wright、Network、Profile 和业务规则。
- Network 核心不知道 Bilibili；Core 二进制不导入业务 provider，显式业务构建才注册对应 `ProtocolProfile`，激活时按 `profileId` 选择。
- Bilibili Profile 依赖 Wright 的公开合同，不反向依赖 Product 源码。

界面命名与代码分层分开：产品/插件显示为 **Vilox**，MCP 服务显示为
**vilox-rune**，工作流 Skill 显示为 **Vilox Testing**（`$vilox-testing`）。
这些名称不引入第二套执行器；三者仍连接同一个 Service 与领域合同。

## `@vilox/wright`：唯一智能测试引擎

条件采样由 `condition-wait.ts` 统一调度。两个原生定位等待入口、OCR 正向条件、像素比较、视觉断言、原生断言和网络正向断言共用原始预算、取消与 start-to-start interval；各 adapter 保留完整树、独立 oracle、同帧身份及原始错误。内核不派发输入、不自动降级、不提供 native stop proof。报告事件的 `polling` summary 分别记录采样判断和调度等待，旧事件不要求存在该字段。

Wright 是测试作者唯一需要导入的包。Core 直接提供通用测试能力，不要求
`profileId`，也不对外暴露一个“Generic Profile”。业务 Profile 只扩展明确的
业务规则。

| 类或模块 | 职责 |
| --- | --- |
| `test` / fixtures / hooks | 收集源码身份；在独立 Worker 内实时执行测试与 hooks，经同一 CaseExecutor 调用设备 |
| `Locator` / `expect` | 组合语义定位、auto-wait、状态/集合/裁图读取与确定性检查 |
| screenshot / grounding | Wright 拥有冻结基线、比较策略、insight 目标和断言；Device 只提供像素解码及原生区域校验 |
| Inspector/codegen | 将观察内临时节点转成稳定 Locator 和可编辑测试代码 |
| `TestPlanner` | 把显式用例或 `PlanningModel` 输出冻结为 `TestPlan` |
| `ExplorationCoordinator` | 在设备、时间、决策和动作预算内驱动智能探索 |
| `freezeExploration` | 将干净探索轨迹与人工检查冻结为确定性计划 |
| `FixtureCompiler` | 核对 Profile、Case、Scenario 和 Mock 绑定 |
| `RunCoordinator` | 核对身份、获取资源、安排执行、清理、证据和报告 |
| `CaseExecutor` | 启动 App、执行唯一语义动作、采集检查点，禁止 unknown 重放 |
| `EvidenceCollector` | 保存 observation、动作事件和大文件引用 |
| `VerdictEngine` | 先委托业务 Profile，再执行通用确定性检查 |
| `ReportBuilder` | 汇总 verdict 并计算基线变化 |
| Suite runner/reporters | 本地租约池、用例调度、源码 bundle、子进程 fixture、有限重试、最终结果与评测 |
| `PlanningModel` / `ExplorationModel` / `ObservationReviewer` / `ObservationQuerier` / `TimelineQuerier` | 规划、动作、独立复核、单帧查询和有界时间窗口查询端口；供应商实现留在 Product 层 |
| `TestProfile` | 业务规划、Case/Scenario 校验、检查绑定、业务判定和流量摘要端口 |

规划、探索和确定性运行共用一套 `CaseExecutor` 动作路径。仓库中没有第二 runner。模型输出必须通过 Zod 合同；Driver 仍会重新观察并核对语义定位。

Locator 等待统一处理一个或多个目标。拖动源与目标必须在同一轮观察中同时唯一、
可操作且稳定；不分别消耗两套快照预算。滚动只复用一秒内、目标 App 与所需原生
范围均已确认的观察，派发前仍由 Driver 重新核验。已完成读取明确报告页面过渡时，
只在原动作/断言及 case 的剩余预算内继续读取，普通单次观察上限为 15 秒；传输
失败或已确认/unknown 输入不会因等待而重放。

Device 的共享几何区分布局范围与独立触摸区域：点击、长按和双击会排除可点击
子控件，避免父容器中心误落在子按钮上；没有独立落点时拒绝派发。Wright 的
动作等待采用相同触摸策略，读取与滚动继续使用布局范围；已满足的 check/uncheck
不派发触摸，确需切换状态时才等待独立落点。iOS 在 WDA 元素身份
与 native rect 核对后，把安全落点转换为元素相对坐标；不改成未绑定元素的
屏幕点击。底座能力对照、缺口和完成条件统一记录在 [PRODUCT.md](PRODUCT.md#底座对照差距与完成条件2026-10-07)。

代码位于 `packages/wright/src/`：

- `project.ts`：浏览器可安全导入的 Project / Model DTO、输入 schema 与配置快照；不加载执行器。
- `contracts.ts`：当前领域对象和跨层 schema。
- `intelligence.ts`：探索与冻结。
- `runtime.ts`：公开执行 façade；只重导出同一条执行链，不创建第二套运行时。
- `planning.ts` / `goal-plan.ts`：冻结计划、子目标与检查点修订。
- `case-executor.ts` / `run-coordinator.ts`：用例执行与整次运行的资源调度。
- `runtime-ports.ts` / `traffic.ts`：执行端口及网络检查作用域。
- `evidence.ts` / `reporting.ts`：证据收集与报告汇总。
- `profile.ts`：Profile 端口与无业务依赖的 Core policy。
- `verdict.ts`：通用确定性判定。
- `scenarios.ts`：通用 Scenario 和 JSON/PB Patch 合同。
- `model.ts`：规划、探索与结果复核端口；`observation.ts` 统一模型观察投影。
- `locator.ts`：Locator 代数、auto-wait 和稳定 Locator 建议。
- `inspector.ts`：Inspector 命令与 ViloxWright 代码生成。
- `agent.ts` / `agent-replay.ts`：轨迹身份、缓存与显式 semantic replay 合同。
- `model-context.ts`：有界模型上下文、已完成动作账本与近期观察。
- `timeline.ts`：三端 FrameSource 的有界采样、时间和关闭合同。
- `authoring/`：测试 DSL、配置、runner 和 reporters；`value-expect.ts` 在源码 Worker 内执行通用值比较，宿主记录结果并汇总 verdict。

## `@vilox/device`：三端设备层

Device 拥有发现、`LocalDeviceAllocator`、独占租约和 `Driver`。Driver 公开小而稳定的端口：App 身份、启动、观察、受保护动作、可选日志/视频/WebView 和关闭。每个平台只有一个实现：

- Android：adb、Vilox Helper、ARTEMIS 语义树。
- iOS：本地签名 WDA 与 XCTest。
- HarmonyOS：指定 DevEco SDK 的 HDC 与官方 UiTest。

`Driver.openFrameSource` 统一三端时间窗口采样。iOS WDA MJPEG 在随机端口上只监听 loopback，真机由受管的第二个 iproxy 转发；Android 使用固定版本 scrcpy H.264，经受管 FFmpeg 解码连续帧；Harmony 默认使用官方 UiTest 快照，显式配置签名 Helper 后使用 TestKit 连续 PNG。Android 的语义观察仍由 Helper 的 `ScreenCapture` 采集无损 PNG，核对前后 App/窗口/显示状态；Android 10 的能力声明明确使用 ADB。系统拒绝截图或截图超时不会切到 ADB。完整观察继续核对截图前后的语义树。Harmony 的签名源在目标 App 启动前准备，观察、录像和时间窗共用一个生产者，源失败不切到 CLI 截图。复用 PNG 路径前移除旧文件，避免官方 `screenCap` 未截断文件而残留旧帧字节。每帧使用源内序号而不是可伪造的缓存时间，主机收帧时间不冒充设备时钟。FrameSource 由当前 Driver 独占，关闭会等待在途采集并随 Driver 反向清理。

图像流入口验证当前 WDA 会话令牌后才发送帧，构建清单绑定认证合同。经 `trackedDriver` 返回的 FrameSource 读取与关闭仍进入 DeviceSession 队列；流中断结束本次采集，下一次采集显式重开。Wright 根据帧数预算调整整个时间窗口内的采样间隔，并保留窗口末尾新帧。

连续流的 `next` 只证明主机收到新帧。鸿蒙语义观察通过同一签名源的
`captureFresh` 请求原生采集屏障：生产者在开始截图前绑定请求编号，宿主只接受
该编号或后续请求的帧。仍在途的旧帧可以供录像使用，但不能配给已读取的新 UI
树；请求/图像身份不符明确失败，不用等待固定时长或旧帧补齐截图。

`FrameSourcePool` 为每个消费者发放 lease，共享当前 Driver 的唯一原生源；关闭时间窗只释放其 lease，最后一个消费者才关闭源，失败关闭保留待清理状态。`Recording` 构造没有副作用，资源在 start 前登记，Session.close 先 quiesce 再关闭设备队列并等待在途采集。后台快照和前台动作共用串行队列，后台采样不冒充前台未结束动作来阻断下个 case。编码与帧日志写入失败即使发生在 quiesce 后也保留为 partial。

Android Helper 由 `TreeService`（生命周期与操作所有权）、`DeviceObservation`（有界观察）、
`SnapshotTargets`（不可变目标签名）与 `NativeInput`（一次原生输入）组成，均使用公开
Android API。原生截图和手势回调结束前不释放操作；断连不删除已接纳的输入任务。

`AndroidCaptureSession` 独立拥有固定 scrcpy 服务、远端文件与运行实例。它只负责
视频/播放 PCM，关闭所有输入和设置控制。进程归属核对原生 argv 与 start time，
区分启动 shell；常规关闭和异常退出恢复共用归属合同。它不替代语义树、截图的
App/window 校验，也不提供 Locator 或 verdict。

Bilibili Profile 不发现外部工具安装路径。业务协议是显式输入；可选源码导入由
Vilox 自己冻结 Git 源码并调用内置 protocompile，保存可脱离源码加载的 descriptor。
Fixture 只读取项目显式指定的目录。Desktop 和 CLI 共用包内原生资源解析。

`AndroidRecording` 管理原生 screenrecord 的自动分段和精确 PID/命令核对；`FrameRecording` 管理 iOS WDA 连续帧与 Harmony 所选 UiTest/TestKit 源的 FFmpeg 编码。帧日志保存源序号、主机时间、尺寸和图像 hash，末帧保持明确标注。后两者共用同一实现，mode 保留 continuous/snapshot 的差异。被请求的录像未达到 complete 会让原本 passed 的 attempt 降为 inconclusive。

所有目标动作绑定当前 observation。`elementId` 只是这次 observation 内的原生
节点引用，不是公开 Locator。Wright 先用 Locator 在新观察上唯一定位，再把
`observationId + elementId` 交给 Driver。Driver 会重新观察，并拒绝过期、歧义、
不可见、禁用或跨 App 的目标。网络传输失败代表结果未知，调用方不会自动重放。

容器滚动使用同一分层：Wright 的 `scroll_to` 解析 Locator 作用域或明确的 `container`，Device 只接收当前观察上的 `scroll + elementId + direction` 与可选距离比例。三端 Driver 在派发前重新定位容器，共用拖动区域计算，排除遮挡和嵌套滚动区域。目标/容器歧义、树不可用或前台改变时拒绝派发；每一次原生滚动都占用既有动作预算。自然语言探索、冻结计划与代码测试使用同一个滚动合同。横向与纵向使用对应轴；已找到但被裁切的目标根据真实边界做短距离修正，iOS 容器滚动在抬指前停留以避免惯性过冲。

`set_checked` 的幂等语义属于 Wright：原生状态已满足时不派发，否则只执行一次 Device tap，并在剩余预算里验证状态。目标状态在原生派发前变化则拒绝，不用重复点击伪装稳定。Harmony 输入在键盘改变布局后核对同一原生 hash、字段 ID、前台与焦点，要求 UiTest 5.1.1.1+ 的 focus-only text，不保留旧坐标输入兼容路径。

已确认完成的读取若明确报告 UI 过渡，Wright 可在最多 2 秒的重读窗口及当前执行预算内等待新观察。语义点击、输入、长按、双击在最终原生目标复核返回 `TARGET_CHANGED + dispatched:false` 时，用原来的 Locator 和剩余预算重新定位；每次拒绝都留事件和候选身份/几何诊断。只有确认尚未派发输入的目标变化进入此等待，已经执行或结果未知的动作、失败传输均不重放。Worker 保留设备错误码、`dispatched:false` 与定位诊断，`test_operation_failed` 事件连接到对应观察；捕获异常不会从最终结果中删除终止错误。

Agent 回放的 App 身份必须含 `contentIdentity`。Android 核对完整安装 APK 集（包括 split APK）；iOS 模拟器核对整个安装 bundle，覆盖 debug dylib、framework 和资源。缺少可验证的内容身份时，严格回放拒绝，普通执行仍可用。当前 HarmonyOS 与 iOS 真机只能提供元数据，不能据此启用跨运行缓存。

`agentCache: "semantic"` 是显式选择的回放策略，不改变 strict 的匹配规则。
它从完整 App 树记录唯一 Locator、祖先身份及动作前后可观察的语义变化，
可容忍无关布局和元素临时 ID 变化。缺少可核对结果、树不完整或定位歧义时
不能生成 semantic 记录；已执行动作的后置结果不匹配时立即停止，不调用
模型重新派发该动作。semantic 并不等于对任意动态页面保证回放成功。

代码位于 `packages/device/src/`。平台原生源码和构建脚本分别位于 `android-helper/`、`agents/android/`、`vendor/WebDriverAgent/`、`scripts/`。

## Vilox Network：通用网络引擎

`network/` 是 Go 模块，负责：

- HTTP(S) MITM、HTTP/2、gRPC/PB 和 WebSocket 捕获；
- replace、overlay、JSON Patch、PB Patch；
- descriptor 加载、请求身份匹配、完整流量归档；
- TLS 拦截失败诊断和有界资源控制。

`network.ProtocolProfile` 是业务扩展端口，拥有 Header metadata、业务 rule mode、业务 Patch Guard 和请求匹配。Capture 与 Mock 共用 schema/profile 初始化，JSON/PB 替换响应都会关闭原始 Body。`network/providers/bilibili/` 实现 Bilibili 协议；Network Core 源文件中没有 Bilibili endpoint、Header 或广告字段。

Product 层的 `GoTrafficProvider` 持有 NetworkSession 与 Android 自动系统代理租约或三端显式 `Project.networkRoute`，并在激活私有 Scene 时传入 Project 的 `profileId`。基础设施可以由 Service 拥有，也可以通过登记的精确 worker 引用借用。Wright 的 `trafficFactory` 根据设备与路由返回 provider 或明确不可用；FixtureCompiler 不按平台拒绝 Scene。代码 `network` fixture 复用同一 case scope 和 VerdictEngine。

`NetworkRuntimePool` 在相同监听器、schema、profile 与准入配置下共享基础设施；不同 peer 可以准备不同私有 Scenario 库。Network Core 从 TCP peer 生成 Flow 范围，分别维护在途与拦截失败，并以持久化 epoch / peer / window 读取精确证据。不同客户端的流量不会通过 URL、时间或 Header 猜归属。每个会话先恢复其原配置并返回持久化释放证明；仅归属自己的基础设施在所有消费者释放后关闭，借用的基础设施继续运行。任何释放或关闭未确认都保留归属和失败状态。

`DeviceTunnel` 只拥有 Android/Harmony 新建的反向端口，与协议无关；创建前落盘、创建后读回，关闭/冷恢复核对原记录与当前映射，不替换既有映射。iOS 模拟器直接使用宿主 loopback，真机使用可达 IPv4 地址及显式 App/Wi-Fi 代理。LAN listener 必须显式声明 `tokenEnv` 或 `allowedClients`。凭据为 32–512 个可打印 ASCII 字符，Basic 代理认证在 capture 前校验并移除认证头；不能发送代理认证的 App 可声明精确 IPv4 允许名单，Worker 使用已有 TCP peer 准入，拒绝客户端伪造 Header。若同时配置名单和 token，两者都必须满足。每个共享运行的 `clientIp` 必须属于声明名单，共享身份包含规范化名单与凭据身份。Network 管理 API 仍只监听 loopback，并继续使用独立管理认证。Product 组合网络能力到 doctor/设备目录，Device 能力目录不宣称代理或 Mock。

## `@vilox/profile-bilibili`：独立业务包

该包拥有：

- 广告位目录与 recipe；
- Fixture 读取、Baseline 构造和本地 bapis snapshot；
- Bilibili Patch 语义和 Network Protocol Profile；
- View、Feed 与 wise 曝光关联；
- Bilibili `TestProfile` 的规划提示、Case/Scenario 校验和业务 verdict。

Wright Core 和 Network Core 都不会硬编码这些内容。Product 的 `profiles.ts`
读取发行包 `viloxProfiles` 中显式声明的可选 Profile 工厂；模块路径与 realpath
必须留在该产品包中，工厂返回的 Profile ID 必须匹配声明。只有声明的直接
可选依赖未安装才可忽略，插件内部依赖或初始化错误正常失败。
`service.ts` 负责把扩展能力接到产品操作，不猜测外部工具安装路径。

## Product 组合层

| 路径 | 内容 |
| --- | --- |
| `src/service.ts` | Desktop、CLI、MCP 的唯一应用入口 |
| `src/model.ts` / `src/model-transport.ts` | 角色组合、领域校验与主用 OpenAI Responses / Chat、Anthropic Messages 格式适配 |
| `src/model-budget.ts` / `src/model-adapters/` | 跨角色预算账本与可选专用动作协议 |
| `src/profiles.ts` | Profile 注册和选择 |
| `src/traffic-provider.ts` | Wright `TrafficProvider` 到 Go Network 的适配 |
| `src/store.ts` | 当前 SQLite records/events 与 artifact 文件 |
| `src/network.ts` | Network 子进程生命周期和管理 API |
| `src/workbench-cli.ts` | CLI 命令 |
| `src/mcp.ts` | MCP 产品工具，共用 Service 合同与原生图片返回 |
| `web/src/main.tsx` / `model-settings.tsx` / `operations.tsx` / `suite-results.tsx` | Desktop 工作台、模型设置、运行与清理状态、套件结果 |
| `electron/` | Desktop 主进程和安全桥接 |

Desktop、CLI 和 MCP 先通过 workspace lease 找到同一个 Service owner。所有入口使用同一合同和 Store，不复制 Wright 逻辑。

本机自动启动的 owner 是独立的 `vilox service serve` 进程。Desktop、CLI、MCP
始终附着到这个 owner；关闭客户端或 MCP stdio 不结束共享服务和其他客户端会话。
首个客户端只通过有限时的 IPC 接收启动收据，并由工作区 lease 排除并发 owner。
`vilox service status` 只读状态，`service stop` 用当前 runtime 和 owner generation
请求一次清理，随后按 request ID 读取持久化结果。丢失 ACK 不重发停止请求；只有
`stopped/leaseReleased` 收据证明该 owner 完成清理与归还。原生清理失败保留
控制监听、资源和 lease，禁止新增业务动作，允许检查和明确重试清理/停止。
owner 启动、停止原因与结果持久化；debug 事件和关闭收据记录 nativeSessionId
与 Service identity。MCP 的插件交付与注册方式保持一致。

Project 编辑输入采用 `ProjectInputSchema`，持久化对象另含 `updatedAt`；Web
使用 `@vilox/wright/project` 导出。规划、运行和探索复制并冻结当次配置，模型、
平台和网络资源从该快照构建；保存设置不会改变已存在计划或正在执行的目标。
Inspector 录制结果独立于设备会话持久化，关闭后仍可重开、导出或经标准 suite
运行。suite 聚合结果保留目标、重试与报告，Service 重启只在精确核对原宿主
已退出后把 running 标为 interrupted；未知或仍存活的宿主不被接管。

分发由 `scripts/pack-product.mjs` 在私有 staging 中生成。默认 Core 只有
Device、Wright、Workbench 三包，不含 Bilibili adapter、业务文档/Skill 引用、
业务包或 Network provider；`--profile bilibili` 显式选择四包及对应 Go build tag。
Desktop 和 npm 包共用同一份 staging manifest，避免桌面打包重新带回源码工作区
的全部可选依赖。产品提供本地设备和可信自有宿主，云设备不在当前范围。

## 开源能力吸收

- Android 语义树基于固定 commit 的 Google ARTEMIS（Apache-2.0）做 Vilox 适配；原始文件、License、哈希和改动说明保存在 `third_party/`、`third_party/source-lock.json` 与 `agents/android/PROVENANCE.md`。
- iOS Driver 基于固定 commit 的 Appium WebDriverAgent，并保留上游 License、源码和 `vendor/WebDriverAgent/VILOX_PATCHES.md` 中的安全改动说明。
- Mobilewright（Apache-2.0）的 Locator、expect、auto-wait、allocator 与 session
  原理落实在 Wright/Device 的公开边界中；代码由 Vilox 自己实现。
- e2e（Apache-2.0）的 runner、reporter、replay 与 golden-tree 思路落实在
  `authoring/`、版本化报告、Agent trace 与 `conformance/` 中。
- Arbigent（Apache-2.0）的 DAG、可复用流程、replay 和停滞保护思路落实为
  `dependsOn`、`defineFlow`、语义 trace 和连续拒绝保护。
- SimUse（Apache-2.0）保留为后续 iOS provider benchmark 候选；当前唯一 iOS
  Driver 仍是已固定并加固的 WDA，不存在运行时旁路。
- Mobilerun 及公开 MIT 的 `mobilerun-core-local` 0.6.1 已核对工具注册、反馈循环、
  回放及 Android/iOS Driver 原理；固定来源、哈希和边界见 PRODUCT.md。
  Vilox 在自己的执行合同内实现相关能力，不依赖 Mobilerun 运行时。
  FSL 项目只用于产品比较，不复制实现。
- Midscene（MIT）按固定 commit 复核了 Core 与 Android、iOS、Harmony 三端实现。Vilox 借鉴统一 Agent API、深度视觉定位、连续帧观察、缓存失效、交互报告和公开 benchmark 的合同；不复制其包结构、兼容 YAML 层或向模型暴露任意 ADB/WDA/HDC 命令。Vilox 继续用 DeviceSession、动作回执、冻结断言和 UI+协议证据形成自己的产品边界。

Vilox 自己拥有 Project/TestPlan/ExplorationTrace/RunAttempt/EvidenceBundle/TestReport 合同、三端一致的失败语义以及 Profile 边界。开源发布时可以发布通用 Product、Wright、Device 与 Network；Bilibili Profile 可作为独立包单独决定发布范围。

## 运行、证据与失败语义

一次运行依次经过设备发现/租约、Driver 准备、App/Network/录像准备、逐 case 执行和反向清理。设备分配、setup、每个 case、用户 teardown 和原生 cleanup 使用独立预算。`suiteTimeoutMs` 默认不存在；显式设置后覆盖 setup 与 case 调度，但不会截断原生 cleanup。清理失败会写入 `RunAttempt.cleanup`，原有 passed 会降为 inconclusive。

动作事件顺序为 `action_intent → action_completed`。Driver 明确拒绝时 blocked；派发结果不明时写 `action_failed` 和 `action_unknown`，剩余 case 不再执行。

Network Worker 可以跨 case 复用，但断言视图不能复用上一 case 的流量：每个 case 在启动 App 前记录 flow、TLS failure 和 dropped 计数基线，检查只看到本 case 新增证据。最终 EvidenceBundle 仍保留整次 attempt 的完整网络归档。

Store 只有 1.0 的当前 records/events schema，并用 SQLite `application_id` 拒绝其他或旧 workspace；截图、UI 树、视频和完整网络流放到 `artifacts/<attempt>/`。1.0 不读取或迁移旧 workspace。

## 通用底座推进与验收边界

Vilox 的产品入口保持 `@vilox/wright`；不照搬上游包布局，不把多个自动化框架叠成用户必须管理的运行时。Device 拥有原生设备能力，Network 提供协议捕获和 Mock，业务 Profile 只注入业务规则。

代码测试与冻结计划是两种输入：代码测试在 独立 Node 子进程里按源码顺序执行，`await tap()` 等真实动作完成，断言立即取证，beforeEach/afterEach 在每次运行中执行。冻结计划直接解释动作和检查；两者共用 CaseExecutor、设备租约、证据和报告。`vilox list` 只收集元数据，不执行测试函数。Worker 不是不可信代码沙箱。

会话操作以完整 observe/action/close 为单位串行。前一动作结果未知时，刷新观察不能解除操作阻止；需结束该会话。Driver 清理失败不会释放设备锁。调试、计划运行和探索共用 DeviceSession 资源所有者，成功关闭的资源不重复清理；失败资源保留给 `vilox cleanup CLEANUP_ID` / `vilox_cleanup` 重试。`workspace.state.pendingCleanup` 列出本进程持有的失败清理。会话资源清单和清理完成状态会持久化；进程退出不再自动解除机器级设备锁。`workspace.state.pendingRecovery` 列出遗留设备所有者与代理记录，用同一个 `vilox cleanup LOCK_ID` 发起核对恢复。

Inspector/Debug 的 live screen 是 DeviceSession 的受管资源。iOS、Android 和已签名
Harmony Helper 使用连续 FrameSource；只有快照型 Harmony 来源需要进入设备动作
队列。画面只在内存和当前 MCP/UI 响应中存在，不进入测试证据；暂停关闭原生源并
清除像素。动作光标只表示原生动作已确认派发，不表示断言通过。`vilox_screen`
复用现有会话，不能另开绕过设备租约的控制通道。

Inspector batch 在每一步前用当前 observation 重新解析稳定 Locator。目标缺失、
歧义、当前断言不符、时间预算结束和未知动作结果都是停止屏障；已完成前缀保留且
不重放。它生成的源码继续走 Wright/CaseExecutor，没有第二执行引擎。

运行、suite 和探索共享操作登记：`vilox status` / `workspace.state.activeOperations` 返回 ID 与 kind，`vilox cancel OPERATION_ID` / `vilox_cancel` 请求停止。suite 取消会传播到活动 run，并停止排队目标和重试。每个原生 Driver 调用都进入 DeviceSession 队列；case 超时或取消只撤销调用方等待，队列中的调用仍计为在途工作，后续 case 不会与其重叠。阻塞的用户代码 Worker 有强制终止期限，强制终止不保证用户 afterEach 完成，但设备清理由宿主负责。会话关闭等待在途请求后才关闭 Store；若超过 cleanup 预算，租约保留并暴露 pendingCleanup。

资源恢复按清理证据推进，不续跑中断用例。`DeviceLock` 同时核对设备、工作空间、进程退出和 session ID；活进程、PID 无法确认退出、归属不符均拒绝接管。代理在 ADB 分配反向端口前保存 allocating 意图；端口结果未落盘时保留未知状态，不枚举后猜一个端口删除。恢复设置前与删除映射前分别核对端口元组，发现他人替换时保留现状。

`DeviceSession` 在资源使用前保存清理清单，成功关闭一项才移除该项；录像清理在启动前登记。Network Worker 已停止的证据与代理已恢复的证据分别记录。恢复按资源类型验证同一 session/device 的身份、子资源和完成记录，所有剩余资源都被确认关闭后才释放机器级锁；`released:false` 与 `unresolved` 明确表示设备仍不可复用。

`OwnedNativeProcess` 在 spawn 前保存意图，记录 session、设备、宿主 PID 与实际 child PID；正常关闭等待 child 的 close 事件，并持久化完成证据。依赖 Driver 的子进程显式登记 parent，父资源未完成时不会独立关闭其转发通道；未确认 close 不释放租约。WDA、iproxy、Android 录像/日志进程、FFmpeg 编码器与 Network Worker 使用这一合同。

iOS 的前台、键盘、方向和 WDA 关联日志读取要求已有显式 prepare/attach 控制会话，不因只读请求启动或安装 Runner。独立 `device.execute apps.foreground` 不能创建该会话；可从当前 `debug.attach` 观察读取前台身份，或在已准备的测试会话内查询。WDA shutdown 失败时，Mac 上 xcodebuild 退出不证明手机 Runner 停止；保留原始失败、待清理 Driver、依赖通道和租约。远端 shutdown ACK 先持久化，重试清理不重复发送已确认的 shutdown；冷恢复遵循同一远端停止证明。
Network 在 spawn 前持久化意图，以私有 token/身份回执核对认证恢复端口，
父进程 stdin EOF 触发收尾；冷恢复不会直接向磁盘保存的 PID 发送终止信号。
独立证书/Profile 操作的 Network Worker 同样归 Service 所有，失败清理留档。

iOS WDA 冷恢复使用保存的单次认证 endpoint 请求 shutdown，并确认记录中的原生进程已经退出；不会根据磁盘中的 PID 发送信号。模拟器已验证 SIGKILL → 保留锁 → 认证 shutdown → 释放 → 重开。物理机 iproxy 若仍存活，继续保留未解决状态。Android 原生 MP4 录像保留设备时间戳，按命令的 180 秒上限自动续段并报告间隙；模拟器媒体 PTS 时长不保证与主机墙钟相同。已移除原始 H.264 重封装与独立 simctl 录像链路。

`OwnedDeviceAcquisition` 在调用方超时/取消后继续拥有真实获取过程；晚到的
Driver 仍须清理。DevicePool 排空已经开始的原生获取，再处理未交接的租约，
不会用提前 rejected 的包装 Promise 冒充获取已经结束。仅明确声明 lease-only
获取的 allocator 可使用获取前保存的空 session 意图证明未创建 Driver。

默认 Android/Harmony Driver 记录正在执行的方法、未知结果、后台录像和真实
子资源。原宿主已退出、无在途/未知工作且所有子资源已关闭时，可以确认完成
冷恢复；自定义 Driver 没有这些证据时保持 unresolved。Android forward 仅按
已记录的端口元组删除，Harmony 只清理已归属的资源路径。活跃或未知原生调用
不会因主机进程消失而被推断完成。

当前不会自动杀掉归属不明的 WDA/录像/网络进程，也不会把一个新 Driver 的 close 当作旧 Driver 已关闭。仍活动的 Driver、未知子进程终止、未知端口分配、恢复流程本身中途死亡留下的 guard、损坏或缺失的清单，都会保留阻止状态，需要后续平台级核验。仅用于保护原子归属记录更新的短期 mutex 与设备资源租约区分处理。

fixture 属于 Wright 作者运行时，Device 不拥有业务 fixture。每次尝试建立独立依赖图，先校验再建立，`await use` 将生命周期贯穿 hooks/body/teardown。suite fixture 可按需建立，但依赖解析持续引用当前 worker fixture 注册表，不能冻结为早期用例的局部依赖集合。默认用户 teardown 预算 5 秒；它独立于 case 执行预算和宿主原生 cleanup 预算。Worker 负责用户代码清理，Service 负责原生资源；报告不混同两者，未知代码清理会停止后续用例和重试。

观察投影对节点、字段和总体积设界限，并将截断标成不完整证据。独立 `ObservationReviewer` 只收到预声明期望、App 身份和当前观察，没有 actor 历史或动作权限。模型结论只用于显式 visual 检查，并记录模型方法、观察 ID、解释和用量。它不改写网络/业务规则，也不能把探索 done 变成通过。

GPT / Claude 是默认多模态路线：一个 `Project.model` 可以供全部角色使用，
`modelRoles` 只覆盖显式配置的角色。Responses 用 `input_image`，OpenAI 兼容
Chat 用 `image_url`，Anthropic Messages 用原生 base64 image。Anthropic 默认
`x-api-key`，兼容网关的 Bearer 认证必须显式选择。供应商模型 ID、API 根路径与
凭据环境变量由 Project 声明，不读取其他工具账号，也不以模型名称猜测协议。

规划、动作和复核输出在供应商适用的格式中请求，再以领域 Zod 合同完整校验；
递归 Locator、可选字段和任意业务 JSON 不冒充供应商严格结构化 schema。
供应商协议、输出解析及 schema 失败返回稳定诊断，不透传带凭据的原始响应或
未知字段名。协议依据：[图像输入](https://developers.openai.com/api/docs/guides/images-vision)、
[结构化输出约束](https://developers.openai.com/api/docs/guides/structured-outputs)。
不支持所需图片/输出协议时明确失败，不静默切换。

UI-TARS / AutoGLM 动作语法和 Qwen / Doubao grounding 是可选适配器。
它们显式声明格式、坐标范围、缩放/补边和供应商参数，不改变 Wright 的动作、
断言、unknown 或资源所有权语义。普通 GPT / Claude 不需要这些适配器；
专用动作语法由有限 parser 解析，绝不执行模型返回的代码。

每次规划/探索/运行创建一个共享 `ModelBudgetLedger`，在实际 HTTP 前对最终
请求同步预留输入、图片、最大输出与费用，避免并发角色重复花费同一余额。
文本按保守字节上界准入，不能冒充实测 token；图片限额和费用需要用户明确
提供图片上界与价格。未知/部分用量保留预留，后续账本不能把它算作零；已知
用量超出限额会阻止继续调用和派发该回答。报告区分实测、估算、不完整及未知，
累计 budget 与单次 unsettled reservation 分开记录，避免重复累计。

上下文压缩保留全部已完成动作账本与近期观察，子目标修订保留初始成功条件
及已完成前缀。planned Agent 的最终 goal 由独立 reviewer 检查；普通探索的
`done` 只完成轨迹，仍需人工检查与冻结期望才能形成回归用例。

对照能力、剩余平台限制与验证证据统一记录于 [PRODUCT.md](PRODUCT.md#底座对照差距与完成条件2026-10-07) 与 DEVELOPMENT.md；本文件说明实际代码边界。

## 源码、执行和模型的补充合同

`authoring/bundle.ts` 是源码输入身份的唯一实现；`code-process.ts` 通过 Device 的 `OwnedNativeProcess` 管理进程，`worker-client.ts` 承载 IPC 和预算，`worker.ts` 在子进程内收集/执行同一 DSL。每个执行 epoch 拥有独立取消信号，迟到的上一用例消息不能操作当前设备。worker fixture 清理挂在设备资源所有者上，正常、取消和启动失败路径都需确认进程关闭。

`DevicePool` 持有原生租约，`DeviceReservation` 明确交接给 `DeviceSession`。未交接的 reservation 可被 suite 释放；已经交接而清理失败的租约只能由其 owner 处理，suite 的 finally 不能越权解锁。

`src/model-transport.ts` 只处理供应商 HTTP、原生图片与完成性；`src/model.ts` 共用规划/执行/复核/查询提示及领域校验，再按 planner、actor、reviewer、insight 角色组合模型。Wright 的 model port 不依赖模型供应商。结构化 query 的 JSON Schema 发送给模型，原始 Zod schema 留在代码 Worker 做最终解析。`reasoningEffort` 仅传给 Responses，其它协议明确拒绝，不做未经证实的思考等级映射。

`src/report-trace.ts` 从同一次 attempt / evidence 组装引用；`report-export.ts` 复制已拥有的证据并生成离线 HTML、JSON 与 hash 清单。导出目录必须不存在，避免覆盖旧证据。`authoring/evaluation.ts` 独立比较预声明 ground truth；不会把模型自述、低测试数量或单轮通过当成竞争力证据。

断言的截止时间从第一次观察前开始，首次读取和后续等待都占用同一个预算；截止后取得的成功观察不能把超时改成通过。

通用值断言由已绑定源码的 Worker 计算，`assertValue` 端口只对代码测试开放。宿主保存 `authored_assertion → check_completed` 与最终结果；这类证据表示测试代码比较，不冒充设备观察或模型独立判定。`expect.soft` 允许继续执行但不能抹去失败。`expect.poll` 共享 case 时限，回调中的设备动作和有副作用的系统操作被拒绝；未 await 的断言仍纳入用例生命周期。

`test.skip`、`test.only` 和 `forbidOnly` 属于收集/调度层。skip 保留原因、不会获取设备或启动 fixtures，依赖它的用例 blocked；JSON、JUnit、HTML、Markdown 和文本报告都单独统计 skipped。Core 的业务 verdict 不新增 skipped。

快照增量只表示两次已观察节点集合的变化。没有任何可用的共有原生身份、读取失败、App/视口变化或 MCP 投影截断时返回 full；个别无身份或重复身份节点每次完整发送，其余节点可以增量更新；部分树的 delta 保留 `treeComplete:false`，removed 不证明控件已从 App 中消失。MCP 保留平台、采集范围与旋转元数据，图片仍使用原生 image 内容块。

## 完整观察与视觉回归的执行链

Wright 按 Locator 和 Check 的证明需求请求 `completeTree`。Android 通过同一 ARTEMIS 采集器获取所有交互窗口和不可见节点；iOS 的 WDA 生产方报告原生快照深度、子节点和总数，触及上限则不完整；Harmony 通过 UiTest `dumpLayout -i` 获取未过滤窗口，并用前后 App/视口身份校验。零面积节点保留在集合内，不能被正规化阶段删除后用于证明不存在。完整性只覆盖当次原生可访问树，不覆盖尚未加载的列表或不可访问内容。MCP debug.observe 可显式请求此范围，delta 保留相同完整性与采集范围。

`authoring/bundle.ts` 只读取已声明并核对 hash 的基线输入；Worker 通过同一个 IPC 发送截图断言。宿主再次核对原始 bytes，在现有 CaseExecutor 中执行有预算的像素匹配与判定。PNG 解码拒绝损坏、未知关键块或不支持的透明编码。差异图与基线由 EvidenceCollector 保存，Product 报告和离线导出均核对原记录的 hash。没有单独的图像 runner、基线自动更新或第二套 verdict。

`agent.locate` 与 `query` 共用 insight 端口，但定位结果额外经过 found/not_found/ambiguous 和归一化边界合同。宿主绑定当前 observation、image hash 与 artifact，`VisualTarget.tap` 将完整区域送入 image-anchor 动作。Wright 先核对基线与当前区域，Driver 在最终原生点击前再核对整个区域；坐标仍由 Device 执行。模型不生成证据身份、变更检查项或宣布通过。

Android 剪贴板必须显式选择临时 Helper 前台；Activity 销毁后才确认完成，原生 pending 状态和服务实例身份贯通 health/close。未确认销毁时保留 native pending 和 forward，不能用重连健康状态放行旧工作。Android 权限在派发前核对当前用户与原生声明，写后用 PackageManager 核验；前台 App 查询不等待语义窗口渲染。代码 Worker 已完成的清理与宿主随后发现的检查/操作错误分开记录，不能误记为代码清理 unknown。

## 生命周期、混合页面与诊断

`authoring/dsl.ts` 收集组/用例预算、suite hooks 和 typed action；`SuiteLifecycle` 在当前 worker 尝试中拥有 suite fixture，限制其依赖到 suite/worker 及不可变运行数据。`runner.ts` 合并 serial/dependency 运行单元、原子选择/分片、按整个 serial 组恢复与重试；maxFailures 停止新运行组。取消不禁止末尾审计事件，清理不能开启新的设备动作。自定义 reporter 由 `reporter-worker.ts` 在资源收尾后加载冻结源码，只消费不可变最终结果，并经同一 OwnedNativeProcess 确认退出。

`authoring/dom.ts` 的 DomPage/DomLocator/expect 属于 Wright。它们通过现有 CaseExecutor 的 webview 端口调用 Device：Android/Harmony 使用共用 CDP 执行器，iOS 使用 WebKit Inspector。三端共用 `webViewExpression` 的文档/frame/shadow、actionability 和 renderer deadline 语义，没有第二个 runner。Wright 将角色、标签、文本、作用域和序号选择编译为有界查询步骤；Device 的当前文档端口在读取和修改前重新解析，角色/名称算法复用 MIT dom-accessibility-api，构建脚本生成自包含浏览器源码并保留许可证。Device 核对目标属于 App、执行上下文、文档/frame URL、可操作状态和回执；Wright 负责超时、断言、动作预算及 unknown 停止规则。取消会禁止新输入，已准入的原生修改必须先结算，再把真实回执记录为 completed、rejected 或 unknown；宿主 timer 不能覆盖原生拒绝。

`ios-webview.ts` 用当前 Appium iOS monorepo 的 RemoteDebugger 传输，模拟器从所选 UDID 的 launchd 查询官方 Inspector socket，真机用 USB Inspector。目标绑定已安装 App 的 native PID/可执行路径，文档有独立 nonce；初始化超时后，关闭仍会排空已启动的连接准备，防止退出后晚到的 socket。`harmony-webview.ts` 只接受 App 显式启用的 TCP port，核对 PID/start/UID、唯一监听 socket inode；forward 意图与 cleanup resource 在创建前持久化，收尾/冷恢复只移除仍与记录相符的映射。不会替换 agent.so 或猜测旧调试 socket。

`vision.ts` 声明模型坐标合同，Product 的 `vision-adapter.ts` 对实际 PNG 缩放/补边并将指定格式映射回输入图；不能按名称推测模型坐标。Wright 的 grounding 先搜索、再裁图精定位，并把精定位映射回原始证据。区域校验及独立断言保持原有执行路径。typed action 只使用当前 fixture 端口，schema/结果与原生派发状态进入事件。Agent 的 tools 集合显式选择可调用函数、描述/schema 和 read/device/external 作用类型；函数不离开冻结 Worker。CodeWorker 将回调的原生请求路由到同一 CaseExecutor 的作用域队列，等待回调期间不阻塞该队列，也不放开其他测试的设备端口。回调结束即撤销端口，取消仅保留末尾审计；read 禁止原生修改，外部副作用未确认则停止整例重试。回调结果返回下一次模型决策，独立断言负责最终通过判定；任意工具副作用不缓存为可跳过回调的回放。

Device 的 `environment.ts` 与 `diagnostics.ts` 提供可核验的原生事务和数据。RunCoordinator 在写环境前登记恢复，在 case 后按请求收集 App 诊断，报告时间线区分数据与 unavailable。设置恢复不完整会保留设备租约并降级运行结果；性能/崩溃数据不直接成为业务断言。

远程 DeviceHost 由现有 `server.ts`/Service 拥有，不另建执行器或资源池。`remote-workspace.ts` 只负责认证、runtime 固定、单次请求和 artifact hash/size 校验；CLI 与 MCP 在远程宿主加载 config/App 路径，报告导出落在客户端。非 loopback 绑定必须有 TLS、显式 token 和 public URL；TLS 在取得 workspace 租约前验证。token 持有者是可信代码调用方，能在宿主执行测试；这不是不可信租户沙箱。关闭先停止准入，再取消/排空 Service，完成中的响应关闭 keepalive，最后释放服务租约。跨宿主 TLS 不能由 loopback 验收推断；云设备和云厂商 provisioning 不在当前范围内。

## 1.0.1 执行与证据边界

Inspector 与 Debug 共用 DeviceSession。批次从接入时开始计时，排队、定位、动作、后续观察和录制都计入同一预算；超时响应分别列出已派发、已结束与已录制步骤。在途操作继续占有设备直到结束，不能据此重放前缀。断言与目标解析使用新鲜原生观察，完整树之外不推断缺失或未知状态。

实时预览的启动与取帧、暂停与恢复通过单一控制器串行处理；每个源有独立 streamId。暂停移除预览像素，过期响应不能恢复屏幕；Inspector 语义状态不持有预览截图。

检查器关闭也由同一控制器拥有：立即清屏，排空在途帧，在会话仍存在时停止源，最后关闭后端会话。退休确认禁止旧效果继续发请求；旧会话的关闭错误不能暂停新会话。失败保持暂停，清理仅由明确的关闭重试继续。

Schema 在规划和探索发布快照前冻结为包含全部导入的 Store-owned descriptor。Worker 激活前验证其 canonical graph hash，共享 listener 按图身份而非原始文件路径匹配；每个客户端的 descriptor 都要独立核验。报告导出包含冻结图及其完整性清单。

命名步骤、afterEach 与 fixture teardown 共用被跟踪任务屏障。尚未结束的清理不能释放其依赖资源或启动更宽作用域的 teardown；不确定清理交给已拥有的 Worker 终止边界，并作为 unknown 保留在报告中。

UI Locator、文本、元素和几何断言只消费与冻结 App 身份一致的观察，另一 App 的同名控件以及缺失前台身份都不能判通过。显式 foreground 和网络断言保留各自声明的范围。断言停止等待时仍写出 inconclusive 结果与采样失败事件；没有收到的原生采样不伪造 observationId 或像素匹配，设备仍被真实在途读持有。

证据路径使用 Product 的单一 canonical artifacts 合同。所有组件拒绝空值、`.` 和 `..`；Store 的写入与读取分别检查目录和最终文件，拒绝指向其他私有状态或其他 owner 的符号链接。Service、HTTP、远程传输、桌面下载及报告导出消费同一合同；私有 workspace 元数据不是证据文件。

原生身份由 Device 证明：发布资产按完整清单核对真实字节；WDA 从选定、核验后的私有 Products 副本启动，transport 持有这次实际使用的内容身份。Workbench 的 runtimeID 包含发布资产身份，使用者的私有签名产物留在设备会话身份中。Wright 在 setup 完成后记录原生运行上下文并绑定回放环境；未知字段、读取失败或未证明的 WDA 身份禁止缓存，不构造系统默认值。
## Independent screen and native recovery contracts

`ObservationRequest.image=screen` proves current foreground pixels with
`coverage.image.alignment=device-screen`; it does not assert native-tree
alignment. Reference `context` images retain their old non-input authority.
Wright locating, visual assertions and point dispatch use the independent screen
channel; scoped native assertions retain their original completeness requirements.
Native-first tap/fill fallback is declared with a visual description and native
sub-budget, switches only after a known locating failure before input, and uses
the original action deadline. Ambiguous targets and unknown mutations do not
fall through. Text input additionally requires a unique readable native field.

All entry points use the same contracts, including current-window attachment,
authored code, exploration, planned cases and native dispatch revalidation. An
official attach returns its requested observation, avoiding a hidden full-tree
preflight and duplicate capture. iOS point input does not fetch `/source` first;
Harmony screen input uses independent official window/process metadata and PNG
capture, rejecting unsupported metadata formats without traversing a tree.

Legacy WDA journals with unproven closure remain discoverable after an old lease
was released. They quarantine new Runner admission. Native stop intent is durable
before dispatch, and an unknown ACK is never resent. Exact authenticated stop
or an explicitly selected Apple full-reboot receipt plus matching boot readback
can create separate, hash-bound recovery receipts without editing old journals.
Full reboot additionally requires all declared host resources to be closed and
an exact exited-owner inventory. First unlock is checked before physical WDA
startup. If an operator has already completed a physical reboot outside Vilox,
the explicit `vilox_ios_manual_recover` path may reconcile the exact earlier
unknown request only after the same host-resource checks, fresh first-unlock
readback and current device process inventory prove no WDA/Vilox process. It
never dispatches a reboot, preserves the old journals and records a distinct
operator-attested proof source; it is not interchangeable with Apple's reboot
receipt. Report timing keeps phase totals separate from overlapping collection,
input, Mock and model details; missing measurements are not reported as zero.

## Android original-owner channel recovery

The default LocalDriverOwnership persists exact device/session/owner, Helper
instance/revision, generation/port, pre-write intent, unknown requests and recovery
receipts. NativeActionScope also tracks dispatches when execution options are
omitted. A later rejection cannot erase an already-dispatched prefix.

Service `connection.state` reads existing memory/durable facts without native
acquisition, identifying liveOwner and persistence. `connection.reconcile`, CLI
`connection` and MCP `vilox_connection` share the original DeviceSession queue.
A failed cleanup permits serialized reconciliation without reopening input.
The caller supplies original owner ID, expectedGeneration, expectedHelperInstance
and unique requestId. One different no-rebind port and one health request are
allowed; no prepare, App activation, restart or input replay occurs.

Pending work additionally requires recoveryProtocol 1 settlement/fencing of the
original requestId. Idle alone is insufficient: Helper admission and fencing are
atomic, and callbacks retain pending work until complete. The new generation is
accepted before the old tuple is retired. Proof, persistence and cleanup failures
remain separate. Duplicate request IDs never dispatch again; rereading a proved
receipt is historical evidence, not fresh health.

Native quiescence does not change the original business result, lease, report or
cleanup outcome. Debug requires a fresh observation and retains its unknown-input
barrier. Cold recovery cannot manufacture identity from owner exit, absent ports
or a new Helper; new write/reconciliation intents also fence dependent cleanup.
ADB tuple inventory does not establish arbitrary external-client ABA safety.
See [source and host validation](../output/connection-recovery-20261014/DELIVERY.md).
No installation or physical disconnection acceptance is claimed.


### Managed consumers and N-device execution

FrameSourcePool exposes optional per-consumer `quality()` (unique delivered frames, sequence gaps, last sequence, optional source overwrite count). The first delivered sequence establishes the consumer baseline. Source overwrites and per-consumer gaps are different measurements. Next/fresh reads returning after lease revocation are rejected; the original cleanup retry contract remains. FrameRecording measures its own successful writes, reports gaps as partial, and persists quality. Temporal observations label declared interval sampling separately from continuous video coverage.

Service debug.screen publishes quality and current owner activity on frame and passive-wait responses. The preview uses the same Debug session, rejects stale same-stream sequences/foreign sessions, and clears pixels/status on pause, stop or source failure. Watching has no mutation permission.

CaseExecutor persists a typed `agent_terminal` event on Agent success or failure. Actor completion, independent business acceptance and native cleanup are separate facts. Terminal reasons drive guidance without error-text matching; unknown inputs stop and require original evidence review. Report traces expose terminal summaries.

DevicePool reserves a per-device acquisition slot before any asynchronous persistence or acquire. Acquisitions on different device IDs proceed independently; one device remains FIFO. Shutdown drains all admitted acquisitions. Cancellation releases late unclaimed leases or transfers them to the owning DeviceSession; failed release remains retryable under its original identity. There is no two-device branch or fixed two-device limit. Service batch groups are a dynamic map over all selected devices; actual capacity is constrained by host/platform resources and explicitly bounded task budgets.

ReportBuilder proves a declared requirement only with unique declared case/check bindings, a completed passing case, and nonempty evidence references owned by that attempt. Pending review, unknown outcomes, failed code cleanup, duplicate bindings and missing/foreign evidence cannot prove it. Overall business completion also requires a completed passing attempt and complete cleanup. Capture/probe remain not_business. A successful zero-count network assertion archives its evaluated window as an event, since absence has no positive flow ID.
