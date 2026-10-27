# 执行链性能：源码机制、同模拟器对照与下一步

当前分端数据和失败状态以 `docs/REFACTOR-STATUS.md` 及
`.checks/execution-pipeline-20261025/PER-PLATFORM-REPORT.md` 为准；以下实验按发生顺序保留。

## 真机失败必须回到实际平台格式与坐标基准

六设备完整轮中，三模拟器与鸿蒙真机各22条通过，Android/iOS真机首条失败；不能称132项完成。
Android定向诊断通过JDI读取原生产执行器的命令输出：关闭与启动均返回完整成功回执，启动仅333ms。
实际WindowManager显示头为 `Display: mDisplayId=0 (organized)`，原解析器只接受数字后立即行尾。
AOSP Android13的同一显示头还会追加rootTasks字段，见
[DisplayContent](https://github.com/aosp-mirror/platform_frameworks_base/blob/android-13.0.0_r1/services/core/java/com/android/server/wm/DisplayContent.java)。
修正以完整数字token识别display ID，将尾部组织诊断视为注释；遇无效显示头必须清空显示上下文。
焦点窗口/前台Activity唯一、同用户、同显示屏、同包名的要求不变，没有设备或App白名单。

iPhone原生candidate返回明确的 `NATIVE_OBSERVATION_GEOMETRY_INVALID`；同源pixels捕获成功，
实际逻辑390×844、截图1170×2532、两个方向scale均为3。候选却使用Runner自身UIScreen.bounds，
Runner兼容窗口可与目标App不同。修正使候选与tree采集共同使用目标App几何和UIKit渲染scale，
保留比例、原生几何和命中点验证，不放宽误差或猜测屏幕型号。横竖屏生产代码投影测试复现旧实现失败，
修正后通过；新的真机换包、失败项复测和完整验收仍待完成。

## 安装源关闭必须独立于原命令的结果文件

用户将范围扩为三真机加原三模拟器。鸿蒙真机的一条既有安装任务已关闭取消闸门，
原 worker PID 已不存在，没有任何安装/卸载 intent，也没有原 worker 的 done 文件。
现有恢复只等待那个已退出的 worker 写 done，直到自身期限结束；它不能靠延长等待解决。

修正由共享安装源适配处理：只有已验证的 retire 决定、没有原生命令阶段且真实原 worker
已结束，才能产生独立的 producer.closed 关闭事实。没有构造原 done 或 BMS 安装成功。
仍在运行的 worker、dispatch 决定和未确认命令均保持未知；材料清理单独完成。
终结事实的共享判定由 AppInstallationCheckpoint 提供，管理源与恢复规划复用同一语义。
已停止且未发出任何变更命令的恢复尝试保留失败历史，允许重新规划一次明确授权的关闭；
不重新派发原安装。同步接纳安装源已经产生的 not-dispatched 阶段证据，修复生产者/消费者遗漏。

旧实现的无 done 退役回归先失败；修正后相关 Harmony Provider、AppSource、Authority
全量 race 分别通过 121.007/37.191/353.706 秒；最后证据目录调整和边界重查另通过
AppSource 7.028 秒、Authority 22.737 秒。真机原记录仍需通过规范接口实际关闭和安装验收。

## iOS 清空语义的重复执行反例

当前 c8 候选一轮三模拟器 66/210 通过，但下一轮在 iOS 输入/Locator 用例失败：
`clear()` 的原生回读失败，实际截图中 `Vilox` 只剩 `Vilo`。这证明失败不能全部归给
Harmony 系统负载，也不能用前一轮绿色结果证明稳定。当前全选快捷键的回调只证明事件完成，
没有证明选区已建立，随后删除键确实只删了一个字符。

重新核对同一个固定上游 WDA 的
[清空实现](https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Categories/XCUIElement%2BFBTyping.m)、
[设备事件构造](https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Routing/FBXCDeviceEvent.m)
及设备事件执行。候选改用原生 Keyboard Clear（page 0x07 / usage 0x9c），由同一执行槽派发，
保留聚焦/原始 AX 目标/完整空值核对；不复制 WDA 的重试、三击或 placeholder 当空值处理。
构造和派发回归旧实现先失败，候选通过；实际模拟器换包和清空/替换/追加/密码/长值验收仍待完成，
尚不能将候选方案报告为已修复。

本轮在 `perf/execution-pipeline` 分支进行，基于 `main@0120ca13`。只要求原来的 Android、iOS、Harmony 三台模拟器；真机由用户后续验证。没有提交或推送本分支。

## 已验证与未完成

已正常签名、安装两种候选，分别在同一工作区、同三台模拟器、相同原用例上跑过两轮热点测试。每轮 3 个用例 × 3 个平台全部通过，没有修改原断言、用例文本或超时。Studio 与 CLI 读取同一个 Engine/store，界面实际显示本轮运行。

这些是定位实验，**不是最终完整验收或“已经达到极限”**。后续还需完整 24 个注册用例、无并行构建的重复对照、持续压力及准确性负例。第二轮基线期间曾构建候选，主机负载没有完全隔离；以下数字用于选择调查方向，不能作为稳定的发布性能承诺。没有运行上游，也没有复现其宣传的准确率。

## 分层计时

Go 使用显式诊断开关 `VILOX_EXECUTION_TIMINGS=1`，记录 API、attempt、设备队列、原生连接/首字节/响应校验、采集、selector 和持久化阶段。关联 ID 为进程内序号，不把任意用户 request ID 填进 HTTP header。关闭诊断不创建 trace 上下文。

iOS 继续关联主队列等待、原生读/输入，以及标准快照、可见性快照、属性物化、截图等子阶段。Android 记录执行器本地请求耗时；Harmony 记录实际 bridge/SDK 调用耗时。原生计时日志的开销仍需最终关闭/开启对照。

时钟使用各进程单调时钟。父子 span 相互包含，不能把 API、RPC、子阶段相加计算“总耗时”。资源采样先于 run.start，0.5 秒采一次 Engine 的 CPU 时间差和 RSS；100% 表示一个逻辑核，包含 CLI/Studio 查询开销，不是整机或三个模拟器的总负载。

## A/B 已有结果

A：原流程先读候选事实，再取得完整输入帧。B：需要返回保留帧的等待、动作、滚动和采集，直接判断完整原生树；普通属性读取仍不创建输入锚点。B 保留原来的目标事实比较、不同采集序号、原总期限和输入前原生目标核对，没有把“省等待”当作完成证明。

| 热点组，两轮中位数 | A | B | 初步含义 |
| --- | ---: | ---: | --- |
| 三端整体墙钟时间 | 121.65 秒 | 108.87 秒 | 约减少 10.5%，仍需隔离复测 |
| iOS 三个用例时长合计 | 120.64 秒 | 108.29 秒 | 主要收益来自减少重复采集 |
| Harmony 三个用例时长合计 | 75.49 秒 | 68.36 秒 | 仍有附加元数据查询成本 |
| Android 三个用例时长合计 | 55.20 秒 | 56.68 秒 | 暂未证明获益，不能牺牲现有速度 |
| Engine 累计 CPU 时间 | 12.76 秒 | 14.31 秒 | B 增加约 12.1%，尚不能直接定稿 |

A 两轮 Engine 峰值 RSS 为 85.2/85.9 MiB，B 为 84.2/84.8 MiB；样本不足以作内存泄漏结论。单核口径 CPU 峰值 A 为 65.5/49.0%，B 为 78.6/57.5%。不以某一瞬间峰值代替累计 CPU 成本。

iOS 第一轮 A 有 84 次候选读取和 30 次完整读取；B 有 12 次候选属性读取和 68 次完整读取。一次完整输入前不应机械地再做一套整树候选采集，但把每次采样都立即存证，也有代价。后续应分别审查原生事实采集、目标判断与保留证据的边界，不能只替换一个函数后宣布架构最优。

具体回执、每用例阶段、原生日志与采样在 `.checks/execution-pipeline-20261025`。A：`run_d34836e545ae4ad93fad28038ff19d49`、`run_a2ea1460754114a127c32f1ea190b607`；B：`run_44736eeb65d48ef18cfae954c773ed4a`、`run_4bc0dbaa7490cb7687cd266b43194640`。

## 源码研究怎样影响设计

远端 HEAD、文件和**实际选读函数范围**见[机器记录](2026-10-25-execution-pipeline-comparison.sources.json)。重新核对 14 个仓库，取回 49 份实现；仅取回的文件明确标为 retrieved-only，不算审过整个项目。

- **WebDriverAgent** 的 `fb_snapshotForAttributeName` 会按属性选择 standard/custom/native snapshot；元素缓存也不等于当前可点。吸收“需要什么事实就读取什么”，不照搬其空值/placeholder 投影或把缓存当新事实。[属性入口](https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Categories/XCUIElement%2BFBWebDriverAttributes.m)。
- **agent-device** 的 capture plan 有多后端、质量状态和总期限；private AX 只在模拟器可用，XCTest 工作线程超时不等于底层调用被取消。吸收分段计时与明确的事实强度，不引入悄悄返回稀疏树的成功后备路径。[计划](https://github.com/callstack/agent-device/blob/45125d717b207736dd47bc7969edbff7807a6e6d/apple/runner/AgentDeviceRunner/AgentDeviceRunnerUITests/RunnerTests%2BSnapshotCapturePlan.swift)。
- **iCTRL** 的快速输入使用 synthesized events，Vilox 已使用同类机制；其屏幕像素 settle 不能证明控件唯一、完整输入或业务结果。`QuiescenceDisabler` 还区分启动前后设置全局 state timeout，不能把所有等待简单设零。[输入](https://github.com/OpenMinis/iCTRL/blob/874f528759b1b977971a06cc4a3594d169eb77b9/iCTRLUITests/FastActionHandler.swift)。
- **Maestro** 文本输入首字符单独发送，随后等待 500ms 再按 30 字符/秒发送。它在处理丢字问题；Vilox 当前 60 字符/秒的 661 字符测试本身约需 11 秒，不能删长尾或改期望来制造提速。[实现](https://github.com/mobile-dev-inc/maestro/blob/da0f0f2b7ad32fc6f9b0b66cd3a36424892dd3e4/maestro-ios-xctest-runner/maestro-driver-iosUITests/Routes/Helpers/TextInputHelper.swift)。
- **ArkXtest** 的 `FindWidgets` 默认等待 UI steady，`RetrieveWidget` 可重新更新窗口；`Driver.inputText` 内部还有 500ms 聚焦延时。先区分 SDK 的实际成本与 Vilox 自己加的查询，不按 ArkTS 的 await 数量猜性能。[SDK 调用链](https://github.com/openharmony/testfwk_arkxtest/blob/f59296c77aac5037a9335c317af58de3a0c22ecb/uitest/core/frontend_api_handler.cpp)。
- **Appium UiAutomator2** 的 `includedAttributes` 会限制实际 getter，并独立控制额外渲染属性。**Mobilerun Portal** 同时有完整树、可见范围过滤及 InputConnection 输入结果分级。吸收按需属性和明确的未知结果；不把过滤后树当完整层级、不复制未知输入重试。[Appium](https://github.com/appium/appium-uiautomator2-server/blob/56bf27a222b9aa242e6a40cf87825b78b443b7be/app/src/main/java/io/appium/uiautomator2/model/UiElementSnapshot.java)、[Mobilerun](https://github.com/droidrun/mobilerun-portal/blob/da4e384d10f9d6bfa26f8f0c7b653f7eae34caaf/app/src/main/java/com/mobilerun/portal/input/InputConnectionTextEditor.kt)。
- **mobile-next/mobile-mcp** 的 Android 仍通过外部 uiautomator dump，iOS 依赖 WDA/tunnel；**Midscene** 的 Android 树读取包含 dump、文件读取及可选显示检查；这些不提供比现有常驻原生执行器更快的直接证据。**uiautomator2** 用 ADB TCP，但所读 HTTP 实现逐请求关闭连接，不据此删除 Vilox 已有连接复用。[Mobile MCP](https://github.com/mobile-next/mobile-mcp/blob/294f403f2fe94ae86fc086181ebc1c1ec5b5c990/src/android.ts)、[Midscene](https://github.com/web-infra-dev/midscene/blob/5ba6f2382c1c8020c8538850900a88cb831cad13/packages/android/src/ui-tree-capture.ts)、[uiautomator2](https://github.com/openatx/uiautomator2/blob/3adba4a59382bf64cf0eee515f9d9102b5acff99/uiautomator2/core.py)。
- **AndroidWorld** 的 `get_state(wait_to_stabilize=False)` 将稳定等待设为可选；其稳定实现比较 UI 元素、默认每 0.5 秒检查，最多约 6 秒。基准任务成功率不能转成单次点击准确率，亦不是 Vilox 必须照搬的等待参数。[实际实现](https://github.com/google-research/android_world/blob/55ddaf5edc6f6c25673aed343907d5b9dca66f84/android_world/env/interface.py)。

## 元数据按需采集：失败也进入设计依据

Harmony 的 tree/candidate 读取此前总会执行键盘附加查询：两侧完整 WM inventory、硬件/原生身份核对。普通点击和文本/数量读取不消费这个字段，不应为它反复调用外部工具。

首个按需候选 C 在 `run_710c576b8bbea9d05852553776f11bde` 的列表用例失败，监控立即取消其余执行。根因是本轮遗漏了 `selector.SurfaceSignature` 的实际依赖：滚动、列表采集也消费键盘状态。这不是手机或模型问题；不能删除该检查或把未知写成 false。所有已派发输入均正常终结，没有未知输入恢复或重放。

修订将内部 `CaptureOptions.Keyboard` 从消费者沿完整链传递：

| 消费者 | 所需键盘事实 |
| --- | --- |
| 普通点击、文本输入就绪、UI 条件等待 | 不额外请求；平台仍可返回本身便宜且已知的原生字段 |
| 滚动定位、完整列表采集 | 请求；用于滚动表面与上下文检查 |
| keyboardVisible 属性读取 | 请求 |
| 公开完整观察 | 按其观察需求请求；原公开观察的事实语义保留 |

同一 Provider 接口接受该计划。Harmony 仅在计划要求时采集 WM 元数据；请求了却拿不到，仍返回未知或实际失败，没有默认 false、静默后备或第二条控制链。Android/iOS 原生已知字段的取得方式不变。

首版 provider 边界检查通过，但未覆盖滚动消费者，这是本轮测试遗漏。修订新增在缺少请求时实际移除键盘字段的消费者测试，分别覆盖动作、等待、滚动和采集。完整 Go 检查、换装、原列表/键盘用例以及完整回归仍需重新完成。C 的失败不能算作通过或性能样本。

iOS 属性投影、输入前反复读取完整文本、证据持久化成本仍在调查，不能凭上游项目名就宣称已经优化。


## 后续完整回归与当前状态

C4 的第一轮完整矩阵 `run_932475245a187b295aa97666e0fc94d0` 实际通过 66 次适用执行、210 个检查和 6 项平台跳过，399 个输入均 settled_ok，441 项收尾关闭，无额外 attempt。整体 401.82 秒；iOS 399.41 秒、Harmony 326.44 秒、Android 244.01 秒。Engine 累计 CPU 72.8 秒、峰值 62.8% 单核、RSS 111.28 MiB。Android 历史波动较大，不能据此宣称没有回退。

重复第二轮暴露 Android Hybrid 等待预算耗尽：谓词只查询 Web 目标，却先隐式进行了 8955.5ms combined 观察，再查询 Web 目标 2511.2ms，超过原来的 10000ms。修订使用显式 `AgentWaitOptions.projection`：默认 tree，图像用途可选 pixels/combined，自己查询事实的谓词可选 none；预算取消信号传入实际观察。Hybrid 原目标、断言、期限保留，仅声明 none。失败用例随后在原 Android/iOS 同时通过。相同两台的全量实际通过 44 次适用执行、138 检查、4 跳过，265 个输入正常终结，397.59 秒。两台负载不能冒充三台对照。

E 候选把动作就绪读取收敛为首个 ready 候选和最终完整输入帧两份事实；需要完整事实的依赖在 I/O 前决定读取源，永久错误不切换来源。原始准确性和未知字段约束保留。E + 显式等待已安装；三端最终完整重复验收仍未完成，Harmony 保留上轮取消时的真实 web.fill interrupted 记录，没有改判或重放。

Web 协议的已接受命令应在原绝对期限内读取匹配完成回复，取消不能把已返回的 synchronous completion 丢掉；失联、缺失或非 completed 回复仍是未知。对真正丢失回复，正常重置需先结束原作者/协议生产者，再通过唯一的 App 退役输入终止冻结 App，保存源关闭证据，保留原输入及已封存结论。网络客户端和 Web 中断共用这个 App 退役过程，不另起设备所有者。该改动目前仅源码和针对性测试，不算设备验收。

## 非 singleton 后台切回的能力边界

额外核对 OpenHarmony `ability_ability_runtime@a0047a48162ef9b18dd403c14925058d506c3d0f` 的 aa 启动实现及 mission manager 声明：aa 分支调用 StartAbility；内部 `MoveMissionToFront` 声明不能证明公开 SDK、API 23 或权限可用。[aa 源码](https://github.com/openharmony/ability_ability_runtime/blob/a0047a48162ef9b18dd403c14925058d506c3d0f/tools/aa/src/ability_command.cpp)。

ArkXtest `WindowOperator::Focus` 只是点击当前可见窗口中心，窗口清单还会过滤完全被遮挡窗口。因此不能用它伪装“恢复原后台实例”。当前有时长 background 仍限定 singleton，通用恢复限制没有修复；重新 start 标准/多实例 Ability 不能算恢复。后续应以真实任务实例恢复原语证明，避免业务 App 特例或猜测坐标。[窗口实现](https://github.com/openharmony/testfwk_arkxtest/blob/f59296c77aac5037a9335c317af58de3a0c22ecb/uitest/core/window_operator.cpp)。


## Web 读取与原生树解耦（源码已改，设备验收尚未通过）

后续原三端完整回归 `run_415bdca16c196d08856181b1baf728ed` 在 Android Hybrid frame/shadow 首败即停：27 次通过，160 个已派发输入均正常完成；不能当作完整性能样本。失败发生在 `web.targets` 前置原生整树，三次捕获都被原生判为发生变化，总约 3651ms。尚不能区分 Android StableCapture 的 Changed 与 Unavailable；已证实的结构问题是 Web 目标查询并不消费这棵原生树，却被它阻断。

新源码让 Authority 通过既有 `app-context` 原生端口读取 App 身份，生成只读上下文锚点。它绑定原 hold、设备、会话、连接、输入 generation 和采集时间，持久化证据；既不构造假树 Observation，也不授权原生坐标或控件输入。锚点是同一 run 持有范围内的事实，作者与 attempt 的调用权限仍在原操作入口和 Manager 当前 scope 中验证，不新增设备 owner。

Web 的 targets、bind、inspect 和输入共用此读取方式。浏览器仍核对真实进程、document、DOM 对象、完整性、唯一性和可操作性；发送前须使用最新 inspect 对应的同一个锚点。Authority 在同一输入账本和事务中验证当前 generation 与锚点 revision，再允许单次 DOM 派发。原生 Locator 的树、目标稳定性和输入前核对保留。

`WebBinding.nativeObservationId` 已统一替换为 `nativeAnchorId`，Web 输入参数由 `observationId` 改为 `anchorId`，不解析旧字段。智能目标路径也使用新锚点执行 Web 输入，trace 分别记录原生 Observation 和 Web anchor；混合目标若仍要提供原生候选，规划阶段仍会读取相应原生事实，不能把本次改动说成所有智能目标都完全不读原生树。

Web 输入定义从 native 输入目录移到 Engine 目录，合同编译器合并两个不重叠的目录。因为删除了原生合同中的 Web 定义，本轮 NativeSchemaHash 确实变化，三端执行器必须正常重新构建和换装；不是故意复用旧请求。针对性竞态检查（WebView、Authority、Orchestrator）、158 个 Worker 测试和合同边界测试已通过。三端构建与完整检查进行中，尚未安装此候选、尚未以模拟器证明性能收益。


## Android 前台身份不应等待无障碍内容树（新增真实根因）

锚点候选的原三端 Hybrid 组实际通过 9 次执行／24 检查／39 个输入；计时确认 Web read 里的 native.observe/candidate 均为零。但随后完整矩阵 `run_2fbf61d076e208577bff73f1d149cf24` 又在 Android Hybrid disabled 首败停止（39 pass，224 输入均 settled_ok）。这次不是整树调用：`app-context` 本身仍用 `UiAutomation.rootInActiveWindow`，约 5133ms 后抛出 active App unavailable，日志精确落在 NativeExecutor.kt:46。

原始 SDK 解释了这项隐藏成本：UiAutomation 默认根读取请求带 descendants prefetch；AccessibilityInteractionClient 的交互超时常量为 5000ms。[UiAutomation](https://android.googlesource.com/platform/frameworks/base/+/refs/heads/main/core/java/android/app/UiAutomation.java)、[交互客户端](https://android.googlesource.com/platform/frameworks/base/+/refs/heads/main/core/java/android/view/accessibility/AccessibilityInteractionClient.java)。因此“只读 packageName”并不能证明没有向 App 请求内容节点。

Appium 当前 `dumpWindows` 依据 Android 29 分界选择 WindowManager 的 displays/windows 输出，并读取 focused activity/window，说明前台身份可从系统窗口事实取得，无需 App 构树。[实现](https://github.com/appium/appium-adb/blob/master/lib/tools/app-commands.ts)。AOSP Android 8 的全局窗口记录和当前的每 display 记录分别核对过，相关原文、抓取 URL 和内容 hash 见本轮 android-foreground-source-records.json；实机型当前模拟器的实际 dump 也已保存。

本轮 Android 新源码以 WindowManager 为唯一 App 前台身份来源，要求指定 display、指定 user 的 focused window 与 focused activity 唯一且一致；缺失、冲突、其他用户或系统弹窗返回未知，不取首项、不用缓存、不转回无障碍根。只改身份读取；原生控件定位仍取真实无障碍事实，DOM 仍保留进程／document／对象和实际结果验证。生命周期确认、后台返回前核对和文本操作中的同一 App 身份检查复用该来源，避免留下两套前台判断。

窗口来源使用有界输出、系统 dump 的原生等待上限和取消检查；这不是延长测试期限。API 24 与 35 的运行时读槽、Stop、HTTP、文本语义测试正在更新到实际新来源；原来的 SDK 阻塞和失败测试仍保留。新增解析负例覆盖 display/user、缺失、重复、冲突和系统弹窗。源码尚未重新换装／设备验收，不能算已证明稳定。


## 调试目标列表的空结果语义

WindowManager 源换装后的 Android 单例 `run_394a59d18e92e40d55452c26e3553c68` 已正常读到 App 身份，但在 WebView 尚未发布 debugger socket 时终止。此时完整 OS socket inventory 明确为零；`targets()` 应返回空列表，让调用方既有等待继续，不能把它伪装成 transport/permission/owner 错误。

新源码使用严格的 typed absence：只在 Android 完整 socket 表解析成功、没有 App-owned listener 时产生 `ErrNoTargets`；Manager 的 Targets 将这一事实映射为 `[]`，重新校验 scope 且不缓存失败 browser。Bind 仍要求实际目标，其他错误均照常失败，不捕捉错误文本，不增加重试或测试期限。浏览器 setup 的 source-close 错误也明确传播，不能被空结果覆盖。测试实际覆盖首次空、随后目标出现，以及真实 inventory 错误不转空；WebView 19.483s、Android provider 96.444s 竞态检查通过。此源码还需新候选运行验证。

本次运行期宿主磁盘耗尽也使原 Harmony VM 离线。官方重开同一实例时报告 No enough space to start Emulator；原实例/用户数据保留，没有创建新模拟器。该环境阻塞与产品故障分别记录，Android/iOS 继续，不能由两端或构建结果宣称三端验收完成。

## 后续实战：SDK后台调度与鸿蒙窗口查询

Android 的失败不能全归给 Engine：本机 Emulator37.2.12 的 QEMU 在后台实际优先级为4，启动 Demo 一次直到14秒后才显示，执行器整段启动27秒，超过原20秒输入等待；引擎CPU很低。该现象与[Google官方后台降速问题](https://issuetracker.google.com/issues/562546399)吻合。官方仓库当前提供37.3.5 Canary；在隔离SDK目录只安装模拟器程序，保留原API35镜像、原AVD用户数据和端口5584。新程序后台超过两分钟优先级仍46，结合4f109307滚动修正，原三条失败子集三端共9次执行、30检查、77完成输入全部通过。其后完整轮次仍因Harmony启动前台确认失败停止，不能把子集结果扩大为稳定性或全量通过。

渲染也应作为环境变量记录：同原AVD、相同嵌套用例，SwiftShader单次79.06秒，Apple M5宿主GPU单次49.73秒；一次对照约37%的差异还不足以建立统计结论。当前临时后端改为127.0.0.1，避免Mac换Wi-Fi后原192.168.1.2地址失效；原24条用例manifest与操作时限逐项不变。

Harmony `awaitAbilityForeground` 的五次窗口刷新有明确上游依据：[UiDriver.FindWindow](https://github.com/openharmony/testfwk_arkxtest/blob/f59296c77aac5037a9335c317af58de3a0c22ecb/uitest/core/ui_driver.cpp#L511)更新窗口后在同一Window数据上执行组合条件并复制结果；[findWindow处理器与属性getter](https://github.com/openharmony/testfwk_arkxtest/blob/f59296c77aac5037a9335c317af58de3a0c22ecb/uitest/core/frontend_api_handler.cpp#L928)会同时匹配bundleName和focused，而每个UiWindow getter又调用RetrieveWindow重新更新窗口。原实现匹配后再读两轮bundle/focus，额外四次刷新会消耗既有5秒窗口且混入不同快照。

当前整改保留一次明确`{bundleName:app,focused:true}`条件查询，保留调用前后session检查和原5秒截止时间；该结果只证明查询时的前台生命周期事实，后续动作仍取得自己的捕获和派发校验。错误、无匹配、迟到结果和取消不作为成功。未新增兼容解析、输入重放或延长用例时限。旧实现回归先失败，整改后Harmony173项测试通过；新HAP与更新运行包仍需实际重新安装、复测，尚不写成设备通过。

远端HEAD再次读回已从本轮初始f59296推进到`eaaf779a5feda613f5439c951878f02590d7e666`。已另取回并复核该HEAD的`ui_driver.cpp`与`frontend_api_handler.cpp`：组合条件匹配后复制窗口、以及getter通过RetrieveWindow刷新窗口的关系仍相同；最新两份文件和查询时间另列于来源JSON，未将初始取回冒充当前HEAD。
