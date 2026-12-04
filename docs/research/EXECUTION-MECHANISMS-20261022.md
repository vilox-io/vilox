# 移动执行底层：最新上游机制与 Vilox 落地边界（2026-10-22）

> 历史上游源码研究，只对应文中固定提交和读取范围。它不描述当前产品机制；当前入口和实现说明见 [根 README](../../README.md)。

## 结论与证据范围

真正值得吸收的是减少重复读取、把等待放到执行端、明确目标与输入终态、减少模型往返；不是把延时调大，也不是取消校验后追求点击吞吐。Vilox 已经使用 Android 无障碍节点与事件、原生合成输入、捕获来源绑定和输入结算。现有主要差距是：原生定位等待仍由 TypeScript 驱动，每次轮询都走完整采集与存证；Android 节点读取串行；iOS 文本准备多次读取同一目标并总是先点一下。

本轮从远程默认分支重新浅取 15 个仓库，固定提交、取回时间与具体文件；不是直接复述本地旧克隆。覆盖至少六个独立执行实现，另外自主搜索并深读 closepaw、android-agent 两个 Android 实现。没有执行上游代码、启动设备、复现性能或基准；未对市场所有开源逐一审计。取回、读取、决定采用、实现、验收分开记录。先前报告已识别的 Portal 降级快照、Maestro 等待、iCTRL 原生 lane，本轮只算重新核验，不算新发现。

产品源码基线为 `main`、HEAD `865edb7868df7c0dbb2a5597dada148e4cc8b23b` 加本轮脏工作区；主线程正并行修改，具体读取指纹见 sources.json。本文不修改产品代码，建议尚未因此落地。用户本轮已决定移除整体脱敏链路；本文不再把脱敏作为快路径准入条件。研究中的提交／SHA 仅用于核验来源，不要求产品运行时反复计算文件哈希、签名或 commit 证明。安全策略按产品选择处理；精确目标、动作输入世代与未知输入不重放属于操作正确性，不能混作安全开销一并删除。

## “Google 99 分”“快／慢路径”到底是什么

1. 可核实的 **99.1** 出处是 Google ARTEMIS 仓库的 AndroidWorld 图：标为 **116 tasks、Pass@1 task success rate**；README 写 99%+。它是上游自报，不是 Vilox 准确率，也不是点击成功率。已读源未给出足以重跑这张图的完整模型版本、任务参数种子、设备镜像版本与逐任务原始回执。AndroidWorld 官方 README 链接的 Google Sheet 本次工具无法读取；因此也不能声称已由官方排行榜独立确认或否定。[ARTEMIS README／图表入口](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/README.md#L274-L305)、[AndroidWorld 环境与任务](https://github.com/google-research/android_world/blob/f8e78c0ab0bb8b5daa681afd0296ed0193a98f1f/README.md#L1-L43)。
2. ARTEMIS 的 **Flash／Pro** 是模型编排选择：README 自报约 3–5 秒／步与 15–40 秒／步；Flash 缩减规划／检查调用，Pro 含规划、操作、安全检查和子目标验证。这些秒数不是本轮测量。实现还区分经过检查的单动作与 burst：两个以上动作的 burst 跳过中间截图、安全检查与局部重试，失败后回到后续决策。不能将其直接当作测试底座的可靠快路径。[Flash／Pro 自报说明](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/README.md#L27-L75)、[单动作／burst 执行循环](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/agents/validator/execution_loop.py#L1-L215)。
3. “async”包含后台压缩视觉历史；所谓 snapshot 有一部分是本轮工具可用的元素索引列表。`_process_plan_write` 的 rollback 恢复的是计划文本，`revert_subgoal_status` 改的是计划复选框，**都不撤销设备已经发生的点击或输入，也不回滚真实业务副作用**。[Flash tool batch／后台摘要](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/agents/flash/runner.py#L760-L1008)、[计划写入 rollback](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/graph/graph.py#L550-L705)、[复选框 revert](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/graph/checkpoints.py#L430-L475)。
4. 本次未找到可以确证为用户原话的统一“忙路径”术语。不能把 Flash／Pro、XML 优先／视觉补充、单动作／burst、原生只读等待混成同一机制。它们解决的成本不同。

AndroidWorld 本身是任务环境与评测器：任务初始化、运行 agent、独立 `task.is_successful(env)`、最后 teardown；任务是否真正完成，与模型说 done、工具返回 accepted 是不同层。这个分层比榜单分数更值得吸收。[任务 oracle／finally teardown](https://github.com/google-research/android_world/blob/f8e78c0ab0bb8b5daa681afd0296ed0193a98f1f/android_world/suite_utils.py#L232-L288)。

## 固定版本与仓库身份

| 仓库 | 本次远程默认分支 HEAD | 本轮范围／身份 |
| --- | --- | --- |
| [google/artemis](https://github.com/google/artemis/tree/351ca8422f7b5b54e80a9c1ce03a222e02415b6b) | `351ca8422f7b5b54e80a9c1ce03a222e02415b6b` | 模型编排＋Android helper；独立执行源 |
| [google-research/android_world](https://github.com/google-research/android_world/tree/f8e78c0ab0bb8b5daa681afd0296ed0193a98f1f) | `f8e78c0ab0bb8b5daa681afd0296ed0193a98f1f` | 基准／任务 oracle，不算执行器 |
| [OpenMinis/iCTRL](https://github.com/OpenMinis/iCTRL/tree/874f528759b1b977971a06cc4a3594d169eb77b9) | `874f528759b1b977971a06cc4a3594d169eb77b9` | iOS XCTest 执行与管理面；规范仓库 |
| [mobile-next/mobile-mcp](https://github.com/mobile-next/mobile-mcp/tree/c659f8ee34873a832adea7daca9c69172d887e70) | `c659f8ee34873a832adea7daca9c69172d887e70` | MCP 调用面；与 mobilecli 同一产品族 |
| [mobile-next/mobilecli](https://github.com/mobile-next/mobilecli/tree/31e0f7d1ba4d088d945c35aabc90ea8d2a34345c) | `31e0f7d1ba4d088d945c35aabc90ea8d2a34345c` | Go daemon／Android 常驻源 |
| [callstack/agent-device](https://github.com/callstack/agent-device/tree/483a130bd2f006c6c98fafd6ab6241c5fb0fbefd) | `483a130bd2f006c6c98fafd6ab6241c5fb0fbefd` | Android/iOS 原生执行与等待 |
| [droidrun/mobilerun](https://github.com/droidrun/mobilerun/tree/301856138c6edeb2ae692bfab85b279ace520e59) | `301856138c6edeb2ae692bfab85b279ace520e59` | 模型／macro；与 Portal 同一产品族 |
| [droidrun/mobilerun-portal](https://github.com/droidrun/mobilerun-portal/tree/da4e384d10f9d6bfa26f8f0c7b653f7eae34caaf) | `da4e384d10f9d6bfa26f8f0c7b653f7eae34caaf` | Android A11y／IME 执行源 |
| [mobile-dev-inc/maestro](https://github.com/mobile-dev-inc/maestro/tree/6468ea39a9930f3ceda2581470f6ea7af8dfe81e) | `6468ea39a9930f3ceda2581470f6ea7af8dfe81e` | Android/iOS 驱动及测试等待 |
| [appium/appium-ios](https://github.com/appium/appium-ios/tree/5aee653f4d140155a8cb833d41ad2becf2dc37b6) | `5aee653f4d140155a8cb833d41ad2becf2dc37b6` | 维护中的 WDA；与 UIA2 同属 Appium 族但不同原生实现 |
| [appium/appium-uiautomator2-server](https://github.com/appium/appium-uiautomator2-server/tree/56bf27a222b9aa242e6a40cf87825b78b443b7be) | `56bf27a222b9aa242e6a40cf87825b78b443b7be` | Android UIA2 原生实现 |
| [imoonkey/closepaw](https://github.com/imoonkey/closepaw/tree/75dae2653f5a6b25d5df51ee7008b0f830de1536) | `75dae2653f5a6b25d5df51ee7008b0f830de1536` | 自主搜索；Android A11y 实现，提交六月 |
| [Fox-Islam/android-agent](https://github.com/Fox-Islam/android-agent/tree/178423903409b8310eeb2d8017526a3b74f363a5) | `178423903409b8310eeb2d8017526a3b74f363a5` | 自主搜索；Android A11y／脚本实现，提交九月 |
| [sheng1111/MobileAgent](https://github.com/sheng1111/MobileAgent/tree/97505750f6f6b5547c172ff81c7e0ae97fc30154) | `97505750f6f6b5547c172ff81c7e0ae97fc30154` | 补充 Element-First 线索，复用 UIA2，不另计原生引擎 |
| [RedwindA/ictrl](https://github.com/RedwindA/ictrl/tree/9fd0a7cc20819a1612f7d62ffbec5989d23f018e) | `9fd0a7cc20819a1612f7d62ffbec5989d23f018e` | 仅身份／fork 核实；未深读 fork 产品代码 |

`RedwindA/ictrl` 的 GitHub API 当前明确 `fork:true`、parent/source 为 `OpenMinis/iCTRL`；不是规范仓库迁移，也不能凑作第二个独立执行实现。API 回执在 `.checks/upstream-execution-depth-20261022/repository-metadata.json`。新增 closepaw 当前提交在 2026-06-04；android-agent 在 2026-09-13，不能宣传成“本周最新”或成熟基准冠军。

## 逐链条深读

### 1. ARTEMIS：减少模型调用与维持单一 MCP 会话

- **观察→目标：** perception 获取截图／XML，可补 OCR；XML 或截图提供决策线索。Flash 保存本轮元素索引，不能证明后续页面中相同序号仍是同一目标。[perception](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/graph/perception.py#L119-L225)、[Flash tool batch／后台摘要](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/agents/flash/runner.py#L760-L1008)。
- **执行→完成：** ActionSession 用一个 owner task 维护 MCP 会话，动作排队；有取消的未开始 future 会被跳过。底层 dispatch 回来 ok 与业务验证不是同一件事。Pro 单动作有局部尝试，burst 不做逐动作独立截图与检查；不是可直接继承的“绝不重复输入”合同。[ActionSession owner／取消边界](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/mcp/action_session.py#L1-L225)、[动作 dispatch](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/agents/validator/action_execution.py#L67-L98)、[单动作／burst 执行循环](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/agents/validator/execution_loop.py#L1-L215)。
- **失败→恢复→退役：** caller 超时只放弃 future，已开始的 owner transport 调用继续；transport 故障退役会话。关闭有有界等待，但这不等于原生输入终止证明。Android helper 手势用 completed/cancelled 回调，超时返回失败布尔，缺少 Vilox 所需的“可能已经发生”终态区分。[ActionSession owner／取消边界](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/mcp/action_session.py#L1-L225)、[原生 gesture／text](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/packages/artemis-accessibility-helper/app/src/main/java/com/artemis/helper/GestureController.java#L1-L215)。
- **吸收：** 单会话 owner、后台历史压缩、代码化机械步骤减少模型往返。**不吸收：** burst 默认跳过校验、超时 false 当作无效果、将计划 rollback 当物理恢复。

### 2. iCTRL：直接合成、局部稳定观测、隔离控制面

- **观察→目标：** AX 树／ref，ref 有 bundle 前台保护；ref 仍可能通过查询＋ordinal 重解析，不能与不可变捕获身份等同。局部 ScreenSettle 比较降采样像素，状态栏可排除、持续动画可放宽；它是“画面是否安静”的启发式，不是唯一目标或业务成功证明。[ref 解析](https://github.com/OpenMinis/iCTRL/blob/874f528759b1b977971a06cc4a3594d169eb77b9/iCTRLUITests/ActionHandler.swift#L90-L170)、[像素 settle](https://github.com/OpenMinis/iCTRL/blob/874f528759b1b977971a06cc4a3594d169eb77b9/iCTRLUITests/ScreenSettle.swift#L1-L240)。
- **执行→完成：** FastActionHandler 构造 XCTest 合成事件记录，双击可在一次事件内实现，文本用原生合成；QuiescenceDisabler 对 XCTest 隐式 quiescence 做受阶段约束的处理，不是毫无等待。README 的约 280 ms taps、树 p50 416 ms／p90 593 ms 是上游在八个 App 的自报，未在本机复现。[原生快速事件](https://github.com/OpenMinis/iCTRL/blob/874f528759b1b977971a06cc4a3594d169eb77b9/iCTRLUITests/FastActionHandler.swift#L1-L145)、[阶段性 quiescence 策略](https://github.com/OpenMinis/iCTRL/blob/874f528759b1b977971a06cc4a3594d169eb77b9/iCTRLUITests/QuiescenceDisabler.m#L1-L89)、[速度自报](https://github.com/OpenMinis/iCTRL/blob/874f528759b1b977971a06cc4a3594d169eb77b9/README.md#L125-L205)、[unattended 边界](https://github.com/OpenMinis/iCTRL/blob/874f528759b1b977971a06cc4a3594d169eb77b9/README.md#L573-L709)。
- **失败→恢复→退役：** UI 仍在单一串行 lane；diagnostics/config/reset 等可走另一队列，避免被 UI 卡住。watchdog 和 circuit breaker 能及时回复故障，却明确无法取消底层 XCTest；超时请求可能仍在队列中、稍后执行，不能照搬成安全取消。当前读过的范围不足以证明所有资源均可无人值守退役。[UI／non-UI 队列与 watchdog](https://github.com/OpenMinis/iCTRL/blob/874f528759b1b977971a06cc4a3594d169eb77b9/iCTRLUITests/iCTRLUITests.swift#L990-L1335)。
- **吸收：** 数据面与管理面分离、只读局部稳定信号、一次已授权动作内合成事件。**不吸收：** 全局无条件关 idle、ref TTL 当身份保证、超时之后仍可执行的旧队列。

### 3. agent-device：有界原生读取、读取质量与文本焦点证据

- **观察→目标：** Android 树读取有 window/root 缺失、截断和缓存清理元数据；不完整采集只做有界只读重试。读取 siblings 时用至多 8 个复用线程并发取值、原顺序消费；close 必须等全部读结束并释放未消费节点，不能让线程活得比父节点长。API 33+ 预取依赖能力。上游注释解释了 Binder/UI frame 成本，但没有给 Vilox 的实测收益。[有界读取／drain](https://github.com/callstack/agent-device/blob/483a130bd2f006c6c98fafd6ab6241c5fb0fbefd/android/snapshot-helper/src/main/java/com/callstack/agentdevice/snapshothelper/AccessibilityReadBatch.java#L1-L99)、[能力预取](https://github.com/callstack/agent-device/blob/483a130bd2f006c6c98fafd6ab6241c5fb0fbefd/android/snapshot-helper/src/main/java/com/callstack/agentdevice/snapshothelper/AccessibilityNodeReads.java#L1-L61)、[读取完整性](https://github.com/callstack/agent-device/blob/483a130bd2f006c6c98fafd6ab6241c5fb0fbefd/android/snapshot-helper/src/main/java/com/callstack/agentdevice/snapshothelper/AccessibilityTreeCapture.java#L180-L305)、[按序遍历／截断](https://github.com/callstack/agent-device/blob/483a130bd2f006c6c98fafd6ab6241c5fb0fbefd/android/snapshot-helper/src/main/java/com/callstack/agentdevice/snapshothelper/AccessibilityTreeXml.java#L1-L250)、[不完整只读重试](https://github.com/callstack/agent-device/blob/483a130bd2f006c6c98fafd6ab6241c5fb0fbefd/android/snapshot-helper/src/main/java/com/callstack/agentdevice/snapshothelper/AccessibilityCaptureStabilizer.java#L1-L80)。
- **执行→完成：** stable-capture 保留读质量和稳定策略；iOS 文本焦点使用 app/PID 约束的一次性 tap witness，能把 post-focus read 交给后续输入复用。对具体目标，“键盘已显示”不足以证明焦点已经换过去；裸 type 则采用较弱的当前 receiver 合同，不能替代 Vilox exact-target 合同。[稳定采集策略](https://github.com/callstack/agent-device/blob/483a130bd2f006c6c98fafd6ab6241c5fb0fbefd/src/commands/interaction/runtime/stable-capture.ts#L1-L220)、[iOS focus read／witness](https://github.com/callstack/agent-device/blob/483a130bd2f006c6c98fafd6ab6241c5fb0fbefd/apple/runner/AgentDeviceRunner/AgentDeviceRunnerUITests/RunnerTests+TextEntryFocus.swift#L1-L216)。
- **失败→恢复→退役：** iOS CommandJournal 记录 accepted／started／completed／failed，但这是内存最多 64 条、有限响应体；不能宣传成跨进程重启的持久副作用日志。文本读回区分精确验证与 unconfirmed，并拒绝把格式变更猜成原因。bounded read batch 的 drain 很重要，但等待不可取消 Binder 仍可能长，不可声称其硬截止能杀死底层读。[内存 command journal](https://github.com/callstack/agent-device/blob/483a130bd2f006c6c98fafd6ab6241c5fb0fbefd/apple/runner/AgentDeviceRunner/AgentDeviceRunnerUITests/RunnerTests+CommandJournal.swift#L1-L133)、[输入读回策略](https://github.com/callstack/agent-device/blob/483a130bd2f006c6c98fafd6ab6241c5fb0fbefd/apple/runner/AgentDeviceRunner/AgentDeviceRunnerUITests/RunnerTests+TextEntryConfirmation.swift#L1-L165)、[有界读取／drain](https://github.com/callstack/agent-device/blob/483a130bd2f006c6c98fafd6ab6241c5fb0fbefd/android/snapshot-helper/src/main/java/com/callstack/agentdevice/snapshothelper/AccessibilityReadBatch.java#L1-L99)。
- **吸收：** 有界并行读与完整释放；同一事务内复用已取得的焦点快照；明确 read quality。**不吸收：** 内存记录替代 Vilox durable input journal、旧缓存继续授权输入、keyboard visible 替代目标焦点。

### 4. MobileNext：常驻设备执行源减少启动往返

- **观察→目标：** MCP 当前有 TS 包装调用 mobilecli，也仍有 Android adb 路径；不能把整个 MCP 概括成“一律 Go 直连”。mobilecli 的 DeviceServer 保持 UiAutomation 和本地 socket，复用 forward port，避免每次 fork／UiAutomation-connect／forward-list 检查。dump 仍可等 idle，持续服务不自动等于低延迟。[TS binary wrapper](https://github.com/mobile-next/mobile-mcp/blob/c659f8ee34873a832adea7daca9c69172d887e70/src/mobilecli.ts#L70-L160)、[Android 路径](https://github.com/mobile-next/mobile-mcp/blob/c659f8ee34873a832adea7daca9c69172d887e70/src/android.ts#L1-L200)、[DeviceServer／退役](https://github.com/mobile-next/mobilecli/blob/31e0f7d1ba4d088d945c35aabc90ea8d2a34345c/devices/android_device_server.go#L1-L165)。
- **执行→完成：** `device.io.text` 等走 DeviceServer RPC；serverRequest 只对 `errAgentUnreachable` 重建一次连接，**明确不重发超时输入**，因为点击／文本可能仍在执行。需要继续审查 unreachable 的生产定义才能推导“绝无已接收输入”；本文不作此保证。[输入 RPC](https://github.com/mobile-next/mobilecli/blob/31e0f7d1ba4d088d945c35aabc90ea8d2a34345c/devices/devicekit/send-keys.go#L1-L10)、[不重发 timeout](https://github.com/mobile-next/mobilecli/blob/31e0f7d1ba4d088d945c35aabc90ea8d2a34345c/devices/android_device_server.go#L312-L362)。
- **失败→恢复→退役：** host daemon 统计 inflight、busy、idle，先停 listener，再等待请求，再 OnShutdown；设备源默认 30 分钟 idle。其关闭命令包括旧进程名的宽泛 pkill，Vilox 不能照搬；必须仅关闭其精确拥有的进程／转发。host grace 超时也不是原生退出证明。[host daemon inflight／idle／shutdown](https://github.com/mobile-next/mobilecli/blob/31e0f7d1ba4d088d945c35aabc90ea8d2a34345c/daemon/server.go#L1-L180)、[DeviceServer／退役](https://github.com/mobile-next/mobilecli/blob/31e0f7d1ba4d088d945c35aabc90ea8d2a34345c/devices/android_device_server.go#L1-L165)。
- **吸收：** 复用 warm source、已验证的产物身份、按在用资源退役。**不吸收：** 每次把安全检查都当开销删掉，或用旧名称 pkill 扩大清理范围。Vilox 已有持久 Engine／native carrier，不需要再叠一个 daemon。

### 5. Mobilerun／Portal：分层模型与输入会话世代

- **观察→目标：** FastAgent 与 Manager＋Executor 是模型策略差异；工具受 capability registry 控制。Portal ReadGate 对相同只读请求 single-flight、限制 8 个读取线程；不可取消 Binder 超时会返回带 age/degraded 的 last-good。已有旧报告识别，当前远程再核验。**degraded 只能服务诊断，不能当作当前输入依据**；某些返回 JSONArray 的路径还保留旧数据形状，消费者必须看清质量表达能力。[FastAgent 工具执行](https://github.com/droidrun/mobilerun/blob/301856138c6edeb2ae692bfab85b279ace520e59/mobilerun/agent/fast_agent/fast_agent.py#L555-L665)、[ReadGate](https://github.com/droidrun/mobilerun-portal/blob/da4e384d10f9d6bfa26f8f0c7b653f7eae34caaf/app/src/main/java/com/mobilerun/portal/api/A11yReadGate.kt#L1-L142)。
- **执行→完成：** InputConnectionTextEditor 固定 inputSessionGeneration，commit 前后检验连接世代；区分 Verified、Rejected、AcceptedUnverified、CommitOutcomeUnknown、InputSessionChanged。commit 接受后只做读回，不因值未验证而自动再次 commit；全字段替换要求完整范围。该路径是 IME InputConnection，不等于无障碍 ACTION_SET_TEXT。[输入连接世代／终态](https://github.com/droidrun/mobilerun-portal/blob/da4e384d10f9d6bfa26f8f0c7b653f7eae34caaf/app/src/main/java/com/mobilerun/portal/input/InputConnectionTextEditor.kt#L1-L296)。
- **失败→恢复→退役：** FastAgent 首个工具失败停止本轮后续计划动作；模型 success 不能当独立测试通过。Macro replay 先等状态相似度，不匹配可停或交回 agent；已读实现对某些动作 false 继续后续动作，不能用于 Vilox fail-fast 验收。ReadGate 线程有界不代表能强制结束 Binder；完整 App 退出退役链未在本轮全部追踪。[capability registry](https://github.com/droidrun/mobilerun/blob/301856138c6edeb2ae692bfab85b279ace520e59/mobilerun/agent/tool_registry.py#L1-L165)、[macro 目标状态](https://github.com/droidrun/mobilerun/blob/301856138c6edeb2ae692bfab85b279ace520e59/mobilerun/macro/replay.py#L157-L185)、[macro 失败处理](https://github.com/droidrun/mobilerun/blob/301856138c6edeb2ae692bfab85b279ace520e59/mobilerun/macro/replay.py#L357-L405)。
- **吸收：** 输入连接世代与 unverified／unknown 区分、能力过滤、只读请求合并。**不吸收：** 模型 success 作 verdict、降级旧树授权操作、失败动作之后继续同一机械序列。

### 6. Maestro：原生驱动与断言框架，不是零等待

- **观察→目标：** 查元素、刷新层级、计算坐标；部分路径刷新失败可返回初始层级，不适合作为 Vilox 旧捕获重新授权的依据。ScreenshotUtils 中 `waitForAppToSettle` 实际比较的是层级，另一条 screen-static 路径才比较截图，不能只看类名推断。[目标刷新](https://github.com/mobile-dev-inc/maestro/blob/6468ea39a9930f3ceda2581470f6ea7af8dfe81e/maestro-client/src/main/java/maestro/Maestro.kt#L221-L282)、[层级／截图稳定](https://github.com/mobile-dev-inc/maestro/blob/6468ea39a9930f3ceda2581470f6ea7af8dfe81e/maestro-client/src/main/java/maestro/utils/ScreenshotUtils.kt#L1-L102)。
- **执行→完成：** Android 有 UI idle／window update；iOS 文本先等键盘，首字符低速、固定 500 ms 后输入其余字符。它为兼容输入监听提供技巧，不能凭固定 delay 证明当前 exact target、最终值和业务断言。[Android settle](https://github.com/mobile-dev-inc/maestro/blob/6468ea39a9930f3ceda2581470f6ea7af8dfe81e/maestro-client/src/main/java/maestro/drivers/AndroidDriver.kt#L700-L752)、[iOS 文本节奏](https://github.com/mobile-dev-inc/maestro/blob/6468ea39a9930f3ceda2581470f6ea7af8dfe81e/maestro-ios-xctest-runner/maestro-driver-iosUITests/Routes/Helpers/TextInputHelper.swift#L1-L50)。
- **失败→恢复→退役：** 重试受命令及 retryIfNoChange 选项影响，默认与条件必须逐条看；界面没变不意味着点击没生效。已读函数不能证明整套 run cancellation/native retirement，故不补写无人值守保证。
- **吸收：** 原生执行与测试断言分离、按操作选择稳定条件。**不吸收：** 默认盲重点击、刷新失败回旧树、逐字符固定延时作为 Vilox 通用解决方案。

### 7. Appium UIA2／维护中的 WDA：目标缓存与输入准备的真实代价

- **观察→目标：** UIA2 ElementsCache 在 stale 后重查原 By，要求原 single match 并比较 AX UUID；没有把“同 ordinal”直接当同一个元素。WDA LRU 有 checkStaleness，抛 stale 时移除条目；缓存存在不是当前有效证明。[UIA2 stale 身份](https://github.com/appium/appium-uiautomator2-server/blob/56bf27a222b9aa242e6a40cf87825b78b443b7be/app/src/main/java/io/appium/uiautomator2/model/ElementsCache.java#L1-L165)、[WDA LRU／stale](https://github.com/appium/appium-ios/blob/5aee653f4d140155a8cb833d41ad2becf2dc37b6/packages/webdriveragent/WebDriverAgentLib/Routing/FBElementCache.m#L1-L100)。
- **执行→完成：** UIA2 SendKeys 可能先清空，append 会读原值，某些提示文本判断靠启发式；setText 返回 true 仍不是独立业务断言。WDA typing 使用已有 snapshot 判断目标或后代是否具有 keyboard focus，无需每次重复点击；再走合成文本事件。[UIA2 输入](https://github.com/appium/appium-uiautomator2-server/blob/56bf27a222b9aa242e6a40cf87825b78b443b7be/app/src/main/java/io/appium/uiautomator2/handler/SendKeysToElement.java#L1-L120)、[WDA 目标焦点／snapshot](https://github.com/appium/appium-ios/blob/5aee653f4d140155a8cb833d41ad2becf2dc37b6/packages/webdriveragent/WebDriverAgentLib/Categories/XCUIElement+FBTyping.m#L80-L145)。
- **失败→恢复→退役：** stale 的重新查找是只读恢复，不应自动重放已开始输入。当前读取范围不覆盖整个 session-delete、instrumentation shutdown，不能据此宣称完整退役已审完。WDA 使用私有 XCTest 能力，需要版本能力探测；不是另一套可任意替换的“官方 XCTest”。
- **吸收：** 精确 stale 判定、重查后身份核对、一次焦点快照复用。**不吸收：** hint 近似推断后破坏文本、无限 cache、吞异常当 false，以及 Appium session 直接代替 Vilox owner。

### 8. 新发现 closepaw：语义动作通道与动作后的只读分析

- **观察→目标：** 目标解析能区分 NotFound／Ambiguous，再从 semantic／coordinate channel 选路；可重定位容器／子节点的启发式不等于 Vilox 同一原始 AX 身份。[point channel／结果](https://github.com/imoonkey/closepaw/blob/75dae2653f5a6b25d5df51ee7008b0f830de1536/app/src/main/kotlin/ai/closepaw/tool/action/PointActionExecutorCore.kt#L1-L220)。
- **执行→完成：** gesture callback 等 completed/cancelled，overlay 临时透传；post-action 按间隔补读并区分 changed／unchanged／unverifiable。**UI changed 只是变化，不是任务正确。** 当前 point outcome 可能仍返回 Success 并携带 verified=false，不能误报成“每次未变就重复点”。[gesture callback／overlay](https://github.com/imoonkey/closepaw/blob/75dae2653f5a6b25d5df51ee7008b0f830de1536/app/src/main/kotlin/ai/closepaw/platform/AccessibilityGestureInjector.kt#L1-L175)、[动作后只读分析](https://github.com/imoonkey/closepaw/blob/75dae2653f5a6b25d5df51ee7008b0f830de1536/app/src/main/kotlin/ai/closepaw/tool/action/PostActionAnalysis.kt#L1-L93)。
- **失败→恢复→退役：** 5 秒回调超时归入 Failure，但底层 gesture 可能已部分发生；Vilox 应保留 unknown。overlay finally 退出透传是明确资源收尾；完整进程恢复不在已读范围。
- **吸收：** 动作后只读分析与 channel 明确化。**不吸收：** timeout=无副作用、歧义时选择最近元素、跨通道重试可能重复输入。该项目本轮最新可见提交为六月，不以新颖度或星数作为采用理由。

### 9. 新发现 android-agent：复用普通工具路径做机械脚本

- **观察→目标：** 设备锁定／息屏不执行；A11y 窗口变化使快照失效。但截图错误会生成 1×1 空白图作为返回，Vilox 必须拒绝这种伪正常降级。[服务身份／截图边界](https://github.com/Fox-Islam/android-agent/blob/178423903409b8310eeb2d8017526a3b74f363a5/app/src/main/java/com/foxislam/androidagent/control/ControlService.kt#L1-L210)。
- **执行→完成：** 脚本限制函数、调用数、动作数、指令预算，通过同一个 ToolPipeline 调用普通工具，不另起不受约束的设备控制 owner。适合减少逐步大模型往返。固定文本／字符串关键词判断失败比较脆弱；不适合作为精确执行 verdict。[脚本调用预算](https://github.com/Fox-Islam/android-agent/blob/178423903409b8310eeb2d8017526a3b74f363a5/app/src/main/java/com/foxislam/androidagent/agent/Scripts.kt#L1-L215)、[普通工具统一管线](https://github.com/Fox-Islam/android-agent/blob/178423903409b8310eeb2d8017526a3b74f363a5/app/src/main/java/com/foxislam/androidagent/agent/ToolPipeline.kt#L1-L230)。
- **失败→恢复→退役：** batch 遇失败停止，预算终止不能被 Lua pcall 吞掉；超时却是通用 abandon 提示，缺少已读范围内的持久未知输入恢复。服务 unbind 只清当前实例是好的身份边界；全部任务恢复未审完。
- **吸收：** 将确定性步骤固化并复用同一准入、日志和预算。**不吸收：** 新增 Lua 第二运行时（Vilox 已有 Node 作者运行时）、空白图假成功、字符串猜测终态。该仓库九月新建、体量较小，未作成熟度保证。

补充检索 `sheng1111/MobileAgent` 的 Element-First 说明与 `click_and_verify`：先点一次，再反复**读取**确认变化／预期文本，不是循环重点击；也有简单 click 快通道。其 native 底层主要复用 uiautomator2，本轮不算新的独立原生引擎，更不能仅凭 README 断定比 Vilox 稳。[一次点击后只读确认](https://github.com/sheng1111/MobileAgent/blob/97505750f6f6b5547c172ff81c7e0ae97fc30154/src/executor.py#L538-L635)。

## Vilox 唯一快路径应是什么

这是一份建议合同，**尚未实现**，不新增第二个设备 owner 或另一套客户端动作逻辑。

1. **Go 拥有一份动作预算和等待循环。** Node 作者、MCP、CLI、Mac／Web 全部提交同一意图；排队、只读等待、最终采集、native prepare／dispatch／settle、取消共享原始 deadline，不在每层重开一轮超时。
2. **readiness 是只读信号，不是动作凭证。** 原生有界读取可返回 present／missing／changing／unavailable、采样时刻及设备／boot／provider／epoch／输入世代等必要上下文；不产生可直接用于输入的 obsId。普通等待不反复 PNG 编码／大证据事务。degraded、截断、未知焦点、缺失窗口不能变成 ready。
3. **最终准入仍用完整、当前、唯一的目标。** readiness 满足后获取最终 full capture；保留原生截图前后 bookend、目标唯一性、来源绑定、前台 App、viewport、hold／epoch／provider／input-generation 和未知输入检查。现有“两份有效捕获”的稳定合同，不能为了速度直接删掉；若改成原生目标稳定证据，必须先更新其等价合同、测试与生产消费者。
4. **输入 lane 仍只有一个。** native 最后校验原目标，再按一个 inputId 进入副作用区；queued cancel 在开始前移出，开始后保留真实 pending／unknown，不能声称取消等于无效果。管理读可以单独限流，但不可绕过设备 lane 发第二个输入。
5. **已发生输入不因读回失败被重放。** 成功、已结算错误、明确未发生、结果未知必须分开。读重试使用原截止；输入未知先取得真实终态／关闭执行源与真实恢复证据。模型重新规划也不能把重发包装成“另一种点击策略”。
6. **完成分三层。** native 接受／执行完成；UI 目标状态确认；测试预期的 UI／网络／后端断言。画面安静、像素变了、模型说完成都不能替代第三层。
7. **记录分阶段成本。** queue、readiness、完整 AX／PNG、绑定、dispatch、settle、存证、模型分别计时；CPU、分配、Binder／AX 次数和证据字节独立统计。没有测量不能把 Go、daemon 或无障碍本身当性能保证。完整抓包原文仍保留；不是通过丢流量或改成空证据提速。

这条路径的快来自去掉重复工作；慢的情况只由必要外部条件造成并可解释。自绘／游戏／Canvas 无语义节点时再进入视觉定位，使用新的完整捕获与明确坐标绑定。OCR 是文字信息补充，视觉模型是图像理解；这不是从某个单一上游得到的通用定律，也不是当前所有页面自动具备的能力。

## 建议立即实施的三个根因级改动

### A. 一次意图、Go 等待、原生只读就绪（首要，跨契约改造）

- **实际热点：** `worker/src/actionability.ts` 每次取完整观察；`engine/internal/authority/observe.go` 每次采集、保存 tree／screenshot；Android `NativeCapture.observe` 每次 waitForIdle→fresh AX→PNG→fresh AX。调大 30 秒不减少任何一次成本。
- **改动范围：** `contracts/schema.json` 作为权威来源；Go authority/provider 与平台 native readiness；Worker Locator 删除原生等待 owner，仅提交规范意图；三端同一预算、取消与结果语义。API 不允许 readiness 伪装 Observation，也不在 CLI 包装额外等待循环。
- **风险：** 只读与可操作观测混淆；两个预算；native lane 读写饥饿；取消后仍排队；证据策略悄悄缩水。
- **验收：** 动画／弹键盘／窗口换代／同 id 节点替换／并发人工操作／取消／断线覆盖；同动作只允许一次 dispatch；未知输入不得重放；最终捕获与目标准入不能弱于当前；等待轮询期间 PNG 编码／evidence 写入次数有界并显著减少。Android/iOS/Harmony、模拟器／真机分别实测，不凭单平台通过推广。
- **状态：** 提案，未由本研究实施。依赖最终设计选择，不能塞一个 Go 转发壳就算完成。

### B. Android 有界 siblings 读取（可不改 native wire schema）

- **实际位置：** `device/android/.../NativeCapture.kt` 的 tree 逐个 getChild／refresh；节点 budget、depth、事件世代与截图 bookend 已有，必须保持。参考 agent-device 的复用线程池、按序消费、close drain 未消费结果；能力允许时评估预取。
- **合同：** 只并行不带副作用的 child retrieval；输出顺序、nodeId、错误／截断语义完全相同；所有未消费节点完成并释放后才释放父节点。不可创建每节点线程、不可将 timeout 吞成 child missing、不可让读任务越过 native carrier 退役。
- **风险：** Binder 内部串行时无收益；并发可能增加目标 UI 负载；Android API 缓存与 recycle 生命周期问题；不可取消 Binder 会使 drain 边界复杂。8 是上游上限，不是 Vilox 最优值。
- **验收：** 同源序列化对比＋预算／截断／异常／取消／父节点释放／重连测试；在 1／2／4／8 并行度测树 p50／p95、CPU、分配、Binder 次数；原书面正确性合同零弱化、无显著尾延迟退化才启用。当前无实测收益，不能先写“提升 N 倍”。
- **状态：** 有具体实现参考、可立刻做受控实验；本研究没有写产品代码。

### C. iOS 文本操作共享一次目标焦点事实（可不改公共 wire schema）

- **实际位置：** `device/ios/Runner/NativeExecutor.swift` 的 type 准备读取 original 后总是 tap，focus 在 tap 后、selection 前、clear/type 前后重复 `textState`；`NativeEvents.m` 负责 snapshot／focus／value。参考 WDA prepareForTextInput 与 agent-device post-focus read 的复用，但不复用跨输入 TTL 快照。
- **合同：** 在同一原生 lane、相同 boot/App/native identity、没有本事务内副作用或事件使其失效时，精确目标已经持焦点可以不再次 tap；完成一次 focus transition 后，把确认的目标快照交给后续准备，避免无意义重复采集。输入后仍读回精确值／明确无法验证，不削弱原目标身份与 protected field 语义。
- **风险：** query-backed element 重绑定、键盘存在但焦点在另一输入框、同 App 新页面复用 accessibility id、选择／清空／文本监听改变布局。不能把 keyboard-visible 快捷判断当安全条件，也不能靠固定 sleep 解决。
- **验收：** 两输入框快速切换、已焦点重复输入、Unicode、清空／替换／append、secure、自动格式化、键盘收放、相同 id 新实例、输入监听跳页；真实 native identity 不匹配应在副作用前拒绝；tap／AX 次数下降，最终值和 journal 语义不退化。
- **状态：** 提案。焦点复用并非本轮首次知道，本轮补足最新上游实现、Vilox 当前冗余点及等价验收边界。

## 已有／待落地／不采用

| 能力 | 当前事实 | 处理 |
| --- | --- | --- |
| Android 无障碍优先 | 已用 UiAutomation 节点／事件、可编辑 ACTION_SET_TEXT，不是完全靠截图 | 保留并精化，不再加第二个 AccessibilityService 争用 owner |
| 常驻源与原生 lane | Engine／三端 native carrier 和输入 journal 已存在 | 优化重复初始化，不能重造一层 daemon |
| 原生等待／readiness | TS 仍循环 full observe，完整准入与存证尚未拆开 | A 待落实；不宣称工业级收尾 |
| 有界 Android 子节点并行 | Vilox 当前串行；上游有实现 | B 先测后选，不盲定线程数 |
| iOS 焦点事实复用 | 已校验 exact native target，但有冗余 tap／read | C 保持同事务身份边界后优化 |
| 模型 fast／planner 编排 | 各上游有不同档位／成本策略 | 先明确测试 oracle，不能将少模型调用当准确率提升 |
| 超时未知输入 | Vilox 保留 unknown 与恢复事实 | 不退回 false、自动重点击、仅清 DB 解锁 |
| 失败降级 | 上游存在旧快照、空截图、过期 ref、通用异常字符串 | 诊断与可操作事实分离，不采用伪正常 |
| 并发吞吐 | 各设备独立 lane，读／worker 需总量预算 | 只限制活跃任务，不为几百定义常驻几百进程／端口 |

无人值守不是“任意失败都自动成功”：首次开发者信任、签名、系统权限、键盘条款和锁屏解锁仍有系统边界。正常只读等待和已证明可恢复的执行源可以自动化；真实输入未知、身份改变或需要新的用户授权，必须停相关通道并继续独立工作。上游宣称 unattended 不覆盖所有这些边界。

## 限制与复核入口

- source-only：没有上游基准复现、CPU 对比、真实设备行为或三端验收结论。当前源码指纹只标识读取时刻，主线程后续改动以最终 diff 和检查回执为准。
- 本轮专注执行底层，没有重新完成 124 项全部开源、网络／Mock／GUI／知识层全栈审计。没有完整追踪每个项目的账户、系统授权与整个 session 生命周期，相关段落明确写未覆盖。
- 下载错误路径已保留，改为真实 tree 路径后成功取得对应实现；Google Sheet 无法读取。没有把不可访问内容补成结论。
- 机器可读来源、读取范围与失败记录见 [sources.json](EXECUTION-MECHANISMS-20261022.sources.json)。研究索引见 [本目录](README.md)，公开仓库清单见 [来源清单](OPEN-SOURCE-INVENTORY.md)。
- 本文记录的是上游研究，不代表它建议的机制已经进入 Vilox 或通过验证；当前产品实现见 [根 README](../../README.md)。
