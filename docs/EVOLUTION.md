# Vilox 整体演进：持续完成移动测试

状态：2026-10-14 的源码架构工作；已安装 1.3.0 的交付身份不被此文改写。证据见 [跨路线研究](../output/architecture-evolution-20261014/research/RESEARCH.md) 和 [实施计划](../output/architecture-evolution-20261014/PLAN.md)。

Vilox 需要让 Agent 接入设备、看懂当前界面、执行可靠动作、验证真实结果、处理故障，并让人实时看到过程。OCR、无线连接、镜像、MCP 和脚本都服务于这条完整链路。大重构可以改变内部结构，仍须共用 Wright 执行链和 Service 归属。

```mermaid
flowchart TD
  Entry["Mac / CLI / MCP / Skill"] --> Owner["Service：owner、操作登记与设备调度"]
  Owner --> Wright["Wright：计划 / 代码 / 探索 / 冻结检查"]
  Wright --> Observe["观察会话：native / pixels / OCR / vision"]
  Observe --> Condition["条件内核：预算、采样、取消与诊断"]
  Condition --> Action["受保护动作：新鲜目标、单次派发、ACK"]
  Action --> Observe
  Wright --> Oracle["独立 evaluator：UI / 图像 / 网络 / Profile"]
  Oracle --> Evidence["证据、时间线、报告与回归"]
  Owner --> Lifecycle["接入、信任、session、恢复与归还"]
  Observe --> Frames["共用帧源：实时观看 / 录像 / 时间窗"]
```

图中是责任关系，不表示所有抽象已经实现。DeviceSession、FrameSourcePool、CaseExecutor、Driver 和 VerdictEngine 继续承担真实执行，不为了图表再包空接口。

## 按能力推进的重构顺序

| 切面 | 要形成的整体能力 | 当前状态 | 完成标准 |
| --- | --- | --- | --- |
| 条件执行内核 | 原生、OCR、像素、视觉、网络共用预算/取消/采样，各自保留证据语义 | 本轮源码实施；最终检查见本轮交付 | 两个原生等待入口、五类 adapter、SDK/Worker/Service 原链路与报告一并验证 |
| 观察会话 | 按需获取 tree/pixels，复用同帧多查询和识别成本，可选 OCR/图标/视觉 provider | 已接通显式单采集会话、同帧 OCR 配置去重、SDK/Worker/Service/MCP/CLI 和报告；更多 provider 待实施，物理性能待验证 | 页面/动作/设备/配置变化不复用旧证据；旋转/DPR/遮挡和 provider 故障可解释；实测性能 |
| 接入与恢复 | 同一合同描述 USB、无线、模拟器、自有 host、可选镜像 backend 的能力/前提/故障阶段 | 已接通 Android 原 owner 的持久通道/请求身份及显式恢复；新 backend、无线配对和冷派发证明待落实 | 配对/断连可诊断；真实新绑定；unknown 输入不重放；重连、停止和业务证明分开 |
| 实时观看 | 观察、预览、录像、时间窗共用受管帧源，展示当前动作与等待原因 | 已接通逐消费者交付质量、录像 partial、时间窗采样标签、Service/预览动作状态；本轮宿主验证见末节 | 预览低延迟不静默丢测试证据；断流/多消费者/关闭/归还可验证 |
| 无人值守 | 少往返的动作＋后观察回执、明确前提、有限停机、结构化故障指引 | 已接通类型化停止、持久 terminal receipt、报告和人工指引；真机长任务矩阵待验证 | 不靠异常字符串猜状态；按证明恢复；需人工时准确退出；无无限 prepare/retry |
| 并发与任务验收 | 多设备并行、公共代理隔离、独立 oracle、fixture 与业务分开 | 已实现按设备独立 acquisition、N 设备组并发和独立证据验收；物理容量待测 | 任意已选 N 台分别 in-flight，一台故障不串其他设备动作/Mock/证据；业务后置条件和清理均证明 |

研究取长补短：Playwright 的 progress/actionability，Detox 的 idle signal，Airtest 的确定性图片目标，iCTRL 的自描述协议和手机观察，Phone Harness 的镜像 backend，scrcpy 的流消费，OmniParser 的感知组合，AndroidWorld 的独立 evaluator，以及移动 Agent 的有限循环/错误反馈。源码研究依据和适用边界均须保留。

## 第一项重构的执行合同

`condition-wait.ts` 管理单次不可重启的观察预算。首采样立即发生，`intervalMs` 为两轮开始之间的最小间隔：本轮采集/识别/比较的时间计入间隔，不再完整叠加 sleep。尚未开始、命中、单次采样、显式停止、预算耗尽、失败与取消分别记录。

内核没有 Driver 或输入权限，也不选择 fallback。原生定位 reader 原有的 reveal/scroll 继续通过 CaseExecutor 的受保护派发路径；通用轮询不生成点击。内核等待已接纳的 callback 结算，取消不等于 native stop proof；原生调用的在途归属与清理仍由 DeviceSession 管理。

原生唯一性/完整树、OCR 同帧/同 App/同设备/同配置、像素基线、模型独立复核和网络 scope 留在各 adapter。精确/零计数、动画和用户声明的完整观察窗不改成出现即通过。文字出现或静止占位图不证明图片加载完成；已有显式 `device.wait()` 不会被运行时猜成某个未知条件。

每次等待的冻结耗时快照进入现有动作/检查/报告事件；Mac 时间线显示采样判断与调度等待。这与设备采集、模型、Mock 指标有包含关系，不能相加冒充总墙钟，也不包含外部 Agent 准备和人工审核。

## 场景优先的验收矩阵

每个切面须覆盖：已就绪页面、延迟内容、WebView/自绘、无文字控件、占位图、动画、权限弹窗、App/方向变化、断流、未发送失败、发送后 ACK 丢失、owner/worker 更换、4/5/6/8 台并发和最终清理。每项注明平台、真机/模拟器、App 接入前提和实际后端；不把一个平台 Demo 推广成全部平台/业务通过。

源码、宿主回归、打包、安装、模拟器、物理设备和业务验收分别交付。既有安装和 failed/inconclusive/unknown 保留到对应范围的新证据出现。结构可以大改，发布仍需可审查的实际差异、迁移路径和当前构建绑定。

## 第二阶段：显式观察会话

本阶段将一次声明的 tree/image/OCR 合并到 `screen.snapshot` 和既有 Debug owner 的 `debug.snapshot`。采集和相同配置识别在单次调用内复用，后续调用永远采新证据；不跨调用缓存，也不自动合并旧调用。独立 screen 与 aligned 的证明保持分开，partial 和 unknown 不升级为完整业务通过。源码、宿主检查及最终审查见 [交付](../output/observation-session-20261014/DELIVERY.md)；没有切换已安装 1.3.0，也没有真机提速测量。更多感知后端、接入冷恢复、实时观看整合、无人值守和独立业务验收仍按上述矩阵继续推进。

## 第三阶段：接入与断连恢复

已将 Android 默认 owner 的 Helper 身份、通道 generation、发送阶段和恢复尝试持久化，并接通现有 DeviceSession 下的 SDK/Service/CLI/MCP 显式恢复。原生增加独立 recoveryProtocol:1，用原 requestId 的结算/拒绝屏障处理“health 先到、旧帧后到”的竞态；busy:false 不再足以清掉 unknown 请求。未发送与已发送未知分开，清理失败保持依赖，恢复后要求新观察，旧业务未知和归属保留。源码与隔离验证见 [交付](../output/connection-recovery-20261014/DELIVERY.md)。

本步覆盖原 live owner 的 Android Helper 通道；未安装到本机/手机，未验证物理断连、无线配对或新镜像 backend。缺失旧身份/原生结算协议的冷记录继续保守保留，不自动冷派发健康请求。完整跨平台接入、实时观看整合、无人值守和独立并发业务验收仍按矩阵推进。

## 第四至六阶段：共用帧源、无人值守与 N 设备调度

本轮接通逐消费者帧交付质量：快速预览不能掩盖录像消费者跳过的帧，录像有间隙标为 partial；时间窗声明按间隔采样，不能声称连续完整。预览显示设备工作、等待新观察、结果未知及清理状态，沿用原 owner 和有界帧源；关闭自己的 lease 不关闭其他消费者。

Agent 在原 CaseExecutor 退出路径记录 `agent_terminal`，区分前提、模型阻塞、检查未证实、决策/模型/动作预算、无进展、结果未知、取消和 deadline。模型 done 只代表动作阶段完成。报告保留停止原因及只读下一步，业务检查和清理仍独立完成；未知输入不重放。

DevicePool 对每台设备在原生 await 前接纳唯一获取归属，各设备独立异步获取；同一设备 FIFO，取消须结算迟到的真实 lease，失败保留原清理归属。Service 仍按设备动态分组，没有两台专用分支或两台上限。4、5、6、8 是参数化宿主样本，8 台真实手机的 USB/网络/编码/模型容量仍需另测。网络 workers 也按 scope 持有，不自动合并为共享可变 Mock。

业务需求必须绑定唯一 case/check、当前 attempt 拥有的证据、成功完成的 case 和清理。缺少证据、同名结果重复、其他运行的证据、取消、待复核、未知输入或清理失败不能完整业务通过。零网络计数保留其实际完整观察窗的检查记录，不用伪造 flow 证明零事件。

六个既定源码切面及宿主验证统一见[最终三阶段交付](../output/evolution-final-stages-20261014/DELIVERY.md)。这不代表已发布/安装或已完成真机业务验收；无线配对、更多感知/镜像 backend、跨平台冷恢复及长时间无人值守实体场景仍属明确扩展/验收项，不把接口或宿主 fixture 当作完成证据。
