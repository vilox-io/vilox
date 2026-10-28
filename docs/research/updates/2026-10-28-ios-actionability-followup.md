# iOS 点击准确性与实际读取成本复核

本轮只使用原模拟器 `Vilox Acceptance 20261021`（`56F741E8-4DEB-4AD1-B49F-6B32303CDC28`）。iPhone、Android 真机由用户使用，未枚举、连接或操作；未启动或替换共享 Engine，未新建模拟器。实验均为独立 XCTest，不能冒充 Engine 全链验收。

## 最新来源实际说明了什么

重新核对六个既有项目的远端 HEAD，选读其中五个项目的八份实现；另两份文件仅取回，不记作深读。提交、路径、范围与取舍在[来源记录](2026-10-28-ios-actionability-followup.sources.json)，不扩大为全部项目审查，也未执行上游性能基准。

- [agent-device 的点击点规则](https://github.com/callstack/agent-device/blob/b396bd009735c582d33056e98d6b295f37b711bc/apple/runner/AgentDeviceRunner/AgentDeviceRunnerUITests/RunnerTapPointPolicy.swift)检查控件中心是否位于视口内。这是几何条件，不能证明事件接收者。其 [Interaction](https://github.com/callstack/agent-device/blob/b396bd009735c582d33056e98d6b295f37b711bc/apple/runner/AgentDeviceRunner/AgentDeviceRunnerUITests/RunnerTests%2BInteraction.swift)仍实际读取原生属性并派发坐标输入。此次没有证据表明照搬它能修复 Vilox 的遮挡反例。
- [iCTRL 的目标点击](https://github.com/OpenMinis/iCTRL/blob/c1e4268859ba858d1579f7b846a56cb40641b7f6/iCTRLUITests/ActionHandler.swift#L1616-L1768)减少反复整树查询，并用事件合成避开公开 tap 的结束等待；其额外点击点诊断仍包含矩形与层级推断，慢树会省略该诊断。可以吸收减少重复 SDK 读取的方向，不能把诊断结果当作实际接收者证明。随机偏移和失败后改发另一种点击不引入 Vilox。
- [Maestro 的 TouchRouteHandler](https://github.com/mobile-dev-inc/maestro/blob/3fc4ef3fc408bc70ea9baf0bac0ff3e4b565710c/maestro-ios-xctest-runner/maestro-driver-iosUITests/Routes/Handlers/TouchRouteHandler.swift)转换屏幕坐标并等待合成事件完成；此函数没有目标身份或业务后置条件。成功返回不能单独证明业务目标触发。
- [WDA 的可见性读取](https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Categories/XCUIElement%2BFBIsVisible.m)先消费快照缓存，缺失时再取原生可见性属性。它明确区分可见性读取成本；不能据此将“可见”替代“事件命中目标”。
- Playwright 的[派发准备](https://github.com/microsoft/playwright/blob/f9a841f968dd9a4e315df2ec2930da1952971667/packages/playwright-core/src/server/dom.ts#L402-L477)与[事件接收检查](https://github.com/microsoft/playwright/blob/f9a841f968dd9a4e315df2ec2930da1952971667/packages/injected/src/injectedScript.ts#L1154-L1218)不仅检查页面命中，还在页面里监听即将到达的事件，并可拦截错误目标的事件。原生 XCTest 的 AX 查询不具备同一套页面事件控制能力，不能只照搬函数名或增加一次 AX 查询就宣称等价。

## 单目标属性投影：实际试验后不采用

候选只在 `.checks` 中，未修改产品接口：为现有单目标预检传入选择器所需字段，省略无关属性；身份、几何、可见性、原生命中点和所需文本仍核对。以按钮、空编辑器、有值编辑器、有文本依赖的编辑器四种情况，交替执行原方案／候选，每种每轮十二对，两轮共 **96 对、192 次真实原生读取**。所有必需字段及身份／点一致性断言通过。

| 情况 | 原方案中位数 | 候选中位数 | 配对差值中位数（候选减原方案） |
| --- | ---: | ---: | ---: |
| 按 ID 定位按钮 | 30.379ms | 29.791ms | −0.009ms |
| 按 ID 定位空编辑器 | 26.761ms | 26.387ms | +0.316ms |
| 按 ID 定位有值编辑器 | 24.890ms | 25.156ms | −0.353ms |
| 编辑器文本依赖 | 25.888ms | 26.256ms | −0.045ms |

两轮差异很小且不一致，没有端到端提速证据，因此不为它增加产品参数和调用分支。这是热路径小样本实验，不证明重型 App、真机或极端长文本下成本相同。

第一次实验的测试文件未加入显式工程源列表，Xcode 虽返回成功，实际为零条测试，已明确作废。补齐实验工程后两轮各实际执行一条 XCTest、产生四十八对样本，计数与 xcresult 同时核对；不把零测试纳入统计。

## 当前采集成本：优先处理真正耗时的部分

另外直接调用**未修改的生产采集函数**，保持同一原模拟器、默认 Demo 和原字段断言；四种读取各三次，原生日志按请求标识关联阶段。函数内容与产品源码逐段核对相同。

| 原生读取 | 中位数 | 样本数 |
| --- | ---: | ---: |
| ID／结构／可见性候选读取 | 201.089ms | 3 |
| 增加文本的候选读取 | 223.262ms | 3 |
| 可用于输入绑定的完整树 | 291.322ms | 3 |
| 树与截图的组合观察 | 565.168ms | 3 |

阶段日志中，全树可见性快照一次约135–139ms，完整树属性及命中点约95–103ms；组合观察还有后置可见性与属性采集。单目标预检约25–30ms，与它们不是一个量级。各阶段存在包含关系，不能相加为额外端到端耗时。

针对这部分成本继续做了下节的批量属性预取实验，结果没有收益。后续仍应围绕“操作实际需要哪些事实、哪些读取必须保留、哪些能由同一次原生快照提供”设计候选，再在同设备同断言下比较。不能直接删除可见性或唯一性检查、让未知字段变为默认值、用旧快照代替新事实，或把输入完成改称业务成功。当前没有凭这些小样本宣布性能极限或整体稳定。

## 全树命中点属性预取：四组均变慢，不采用

沿本机 Xcode 27 实际接口核对，原生命中点读取会使用 `activationPoint`，SDK 将它映射为可见点及窗口上下文字段。因此只在实验副本尝试将这组属性并入整树快照，一次预取；没有猜测属性编号，也没有删除采集前后检查、改用旧事实或改变输入算法。此实验改变完整采集的属性请求，与前面的单目标字段投影不同。

沿用原模拟器，对空编辑器和320字符编辑器分别比较完整树、树与截图组合。两种方案各预热后，交替先后次序，每组8对，共 **32对、64次计时原生读取，另8次预热读取**。每对检查实际节点、原生身份、命中点、几何、键盘状态及完整编辑文本一致；这些正确性断言全部通过。

| 页面／读取 | 原方案中位数 | 预取候选中位数 | 配对差值中位数（候选减原方案） |
| --- | ---: | ---: | ---: |
| 空编辑器／完整树 | 282.758ms | 410.810ms | +121.947ms |
| 空编辑器／树与截图 | 576.528ms | 908.915ms | +331.536ms |
| 长文本／完整树 | 447.989ms | 708.415ms | +248.206ms |
| 长文本／树与截图 | 844.539ms | 1372.343ms | +501.948ms |

四组都明显变慢，故**否决该优化，产品原生源码未加入预取模式**；实验源码归档后，实验副本已恢复。逐次 `getrusage` 还记录了 Runner 自身的用户态及系统态 CPU 时间，中位数没有随墙钟耗时同幅增加；未采集 AX 服务的独立 CPU，不能据此断言具体阻塞归属。这些结果不是 Engine 全链耗时、内存稳定性证明、上游运行基准或 SwiftUI 遮挡修复。

原始证据：`.checks/execution-reliability-20261027/native-readiness-probes/bulk-hit-point-prefetch/decision.json`、`prefetch-r1-acceptance.json`、阶段日志和 xcresult。`acceptance.json` 中的通过仅代表实验执行和字段对照有效，**优化采用结论为 false**。本节新增的是测量与否定结果，没有新增远端仓库审查范围。

## 准确性与交付边界

既有动态遮挡反例仍失败，标准 XCTest 也已在同机复现；原目标／遮挡层计数与历史结论保留，详见[前次命中研究](2026-10-27-ios-native-hit-testing.md)。不能增加固定等待、猜测矩形层级或事后自动再点一次来把它跑绿。

还复核了断言等待边界：之前完成的负样本，不足以证明后一次读取失败或被丢弃后的页面状态。将这种读取错误统一改成“断言不成立”的试探方案未实施，诊断测试只归档到证据目录，没有留下失败测试或改写原结果。

上述属性投影与采集成本实验没有产品执行代码变更；后续动作准备阶段的独立修复见下节。R10 的24项离线检查和候选包仍是此前冻结版本，不能覆盖后续源码。实验 Runner 只用于原模拟器，后续恢复 Engine 验收前必须安装同源产品 Runner。未换装共享运行时、提交或推送。

## 已知不可点击状态应在引擎派发前消费

沿调用链复核到另一处确定缺口：iOS 候选读取可以不包含命中点，但最终完整观察包含它；动作准备只检查可见、启用和几何，没有消费最终的 `clickable=false`。因此，引擎会把已经知道不可命中的目标送入输入，再由执行器拒绝，而不是继续动作准备。

[Apple 的 isHittable 文档](https://developer.apple.com/documentation/xcuiautomation/xcuielement/ishittable)定义的是系统是否能计算命中点；[tap 文档](https://developer.apple.com/documentation/xcuiautomation/xcuielement/tap())也基于系统计算的点。这与 Android 的点击监听属性不同。此次只在 Engine 的原生动作准备层落实平台语义：最终 iOS 观察已知无命中点时，在原期限内继续准备，不创建输入；最终命中点事实不可用则直接报告 `CLICKABLE_STATE_UNAVAILABLE`。轻量候选仍不能授权输入，Android／鸿蒙语义未改变；已经满足的勾选状态仍直接返回无需操作，滚动和拖拽不附加无关命中点要求。没有新增协议、延长期限、重发输入或第二套执行路径。

五项回归检查用 Go overlay 加载修复前的生产文件：3项准确复现错误（不可命中仍派发、未知事实仍派发、未保持等待期限），Android 无点击监听操作和已满足勾选状态两项通过。修复后的定向 race 检查通过；这使用真实 Authority、存证和输入准入逻辑的测试替身，不能写成设备验收。更完整的模块检查及交付状态见主状态记录。

另在原 iOS 模拟器观察系统弹窗的实际行为。初次实验误以为弹窗下仍保留底层按钮，实际树中按钮消失，实验失败并完整保留；它没有产生预想的“存在但不可命中”事实。后续独立实验按实际树范围观察三轮弹窗前／弹窗中／关闭后，共9次采集，确认按钮消失后恢复、恢复时命中点可用。它只证明实际弹窗采集行为，**不是上述 Engine 修复的原生端到端证明**，也不是前述 SwiftUI 遮挡误报的修复。原产品用例和断言未修改。

原始记录：`.checks/execution-reliability-20261027/native-readiness-probes/occlusion-followup/`，包括两个有效对照轮、无效首轮、采集阶段、xcresult、资源采样和被否定的候选源码。剩余准确性问题与同源全链验收未完成，整体目标保持进行中。
