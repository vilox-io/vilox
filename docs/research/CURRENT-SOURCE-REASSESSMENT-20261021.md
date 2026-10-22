# 最新源码复核与实施差距

复核日期：2026-10-21。本文件补充 [最终架构](../FINAL-VILOX-ARCHITECTURE.md)，纠正来源遗漏、维护位置和研究时效；不表示整个重构已交付。旧研究保留其当时的 SHA，不能用旧 checkout 或 README 代替最新调用链。

## 当前结论

最新一轮以 **2026-10-22 02:37–02:43 UTC** 实际远程 HEAD 为界；本地克隆不作为当前版本依据。Midscene 和 iphone-use 已超过此前清单，已按新提交重新取回相关生产源码。HEAD 会继续移动，以下结论只绑定所列提交与读取时间。

| 仓库 | 本轮实际远程提交 | 深读边界 |
| --- | --- | --- |
| MobileRun | `301856138c6edeb2ae692bfab85b279ace520e59` | CLI → 录制 → 写入 → 前态匹配 → 重放／分歧 |
| Midscene | `0869facb7ae3db076d6322cac93f7a0a4c732030` | 规划／定位缓存、readiness、AI assertion；新 HEAD 的五份原选读运行文件与旧回执字节相同 |
| DITING | `f12b9c956005605ce2203c3dbe3670897d13d8c4` | 原 finding 快照 → 新复测事务 → 会话归属 → 终态保存 |
| 维护中的 Appium iOS／WDA | `9dd1aa639f56e3b89c8011d7dd4cf5bb7e7fa2c6` | 主机命令／元素缓存 → 输入准备 → 原生合成回调 |
| Maestro | `028c18b9ce7441c117f161da4dfe8007e46fa61d` | Kotlin 客户端 → HTTP → XCTest 输入／键盘／画面等待 |
| iphone-use | `642f5255959e6050e288167ee15791efb87ace68` | 新提交的焦点、值读取、清空、输入 fallback 与截图收敛；本轮移动 HEAD 的六份输入文件字节复核 |

具体取舍：

- **已有能力继续沿同一 owner 收口**。Vilox 的探索来源、精确草稿修订、知识／Mock 续写、判据差异和 accepted baseline 已有实现，不能再次误报成待新建系统。MobileRun 的树集合相似度忽略位置和重复节点数量，其动作 bool 不检验业务结果；保留可读步骤／分歧记录的思路，不采用相似度作为输入准入或业务通过。
- **iOS 仍有可量化的成本，不能靠缩守卫掩盖**。当前非空 append／replace 分别显式读取 5／7 次 textState，每次各取前后目标 snapshot；这不包含 Worker 观察和原生预检。WDA 与 iphone-use 的“精确目标已聚焦时省一次 tap”值得定向验证；Vilox 目前尚未实施。它会改变可见的触摸序列，不能冒称严格等价。Maestro 的固定 500ms 等待、WDA／iphone-use 的 placeholder 当空值、iphone-use 的合成失败后换路径输入均不照搬；传输失败不能当作已知未生效。
- **规划缓存与定位提示必须分开**。Midscene 对 readiness 失败不重放已完成动作，并使具体失败 locate cache 失效。Vilox 已有不重放未知输入和新鲜目标检查；没有实测证明规划缓存是当前 CPU 瓶颈，本轮不为模仿上游增设缓存。
- **原失败与后续复测可以成为更完整的产品资产**。DITING 保存原 finding 快照并将复测归属绑定到真实会话。Vilox 现有 retryLinks 是同一 run 内的 reset／attempt 关系，所审跨 run 验证与报告路径尚未保存“原失败义务 → 新复测”的显式关系。该增强应复用既有 run／report owner，保留旧预期和原结果；更改判据必须标明差异，不能自动写成“原问题已修复”。本轮只有方案分析，尚未实施。

本轮两个有界源码报告及逐文件取回／哈希回执分别位于 `.checks/verification/native-repair-20261020/latest-remote-deep-20261022/` 与 `latest-ios-remote-deep-20261022/`；父线程亲读关键调用链并重算全部 58 份成功来源的哈希，回执在 `latest-remote-parent-20261022/source-integrity.json`。数量不是全仓审计或性能验收。此前 **01:34:17 UTC** 的 16 仓 HEAD 终核仍保留于 `latest-performance-parent/current-head-confirmation.json`，只能解释当时版本，不能覆盖本轮发现的新 HEAD。更早的广泛来源范围及内部仓库不可达限制保持如下。

同轮实际排障也区分工具输入与产品缺陷。Chromium 固定源码与 Puppeteer 的持键移动实现支持 CDP move 保留 `button:left, buttons:1`；同一 r35 页面实测该参数恢复 pointer capture，随后取得一次 273ms 滑动的真实 `settled_ok`，录制从一步／revision 2 恰好变为两步／revision 3。此前 `button:none` 的拒绝不作为产品输入失败，正常物理鼠标和 Mac CUA 的 `buttons:0` 仍分开。另一方面，真实按钮在画布 blur 时因快捷键提示移除而移位，按下后抬起未命中；当前源码改为保留提示区域的布局空间，354 项桌面检查及构建通过，修正后的匹配 GUI 尚待验收。原生输入守卫未放宽。来源及实际回执分别在 `current-pointer-cdp-research/`、`runtime-final-r35/web-gesture-parent-verification.json`；r35 的通过不覆盖该新布局修改。

- **原生输入**：参考 Appium 的动作内 snapshot 复用、Mobilewright 的树／图分工和 Portal 的有界只读调度。未知输入不能自动重发，旧快照不能授予新操作资格，截图不变不能代替业务断言。复审已否定将 iOS 相邻两次文本状态读取直接合并：两次读取保护不同时间点，App 可在 XPC 期间独立变化。本轮保留原检查；无人消费的预检图像仍是待验证的优化方向，不能算已提速。
- **智能测试**：参考 AndroidWorld 的独立检查、Midscene 的知识寿命和 DITING 的来源／复验关系；规划、执行、判定和固化用例仍由同一产品链贯通。当前模型角色未配置，已有代码与 Demo 通过不能替代真实模型闭环验收。
- **网络**：保留 Engine 的绑定、抓包、Mock、证据和关闭归属。最新 go-mitmproxy、mitmproxy、Mockttp 源码未提供必须替换内核的依据。已删除普通定长 HTTP 的空流式发布者，并修正 URL 含 `/grpc` 就被误标协议的问题；真实 TCP 定向 race 三轮通过。基准耗时方向混合，不能宣称吞吐或 CPU 峰值改善。流式 chunk／最终 body 重复和端点历史扫描需要消费者合同及规模测量，不直接删除。
- **产品验收**：原有 Demo 的三模拟器矩阵已有 66 个适用格通过；Mac、网页、录制和报告各保留自己的源码与证据边界。真机、故障矩阵、规模负载与部分交互仍未全部验收，不将来源盘点、局部修正或构建写成全产品完成。

### 存证事务与画布手势的后续落实

真实 TCP 定长 HTTP 的短 CPU profile 指向 SQLite 提交与子日志开销，但它使用临时数据库和内存密钥，不能解释原先三端 Demo 的全部 CPU 峰值。父线程追通原始请求、响应头与最终 body 的三个持久化屏障及其消费者后，保留这些屏障、FULL/WAL 和关闭归属。仅在一次批次只有一个存证任务时使用已有外层事务，省去内部 SAVEPOINT；多任务批次继续保留逐任务隔离。配额拒绝、部分写入后的 CAS 冲突、第二事件存储失败均验证完整回滚、预约保留及写故障隔离。相同合同检查在改前副本和改后源码各执行三轮 race；当前 Engine 全包 vet 与 race 通过，2465 个测试通过事件，Engine 源码前后一致。三组短基准方向改善，尚无整机或端到端提速结论。证据位于 `.checks/verification/native-repair-20261020/single-job-transaction-study/`。

Mac／网页设备画布已由 click-only 改为完整指针手势：抬起时只提交一次点击或滑动，映射同一采集画面的整数坐标和实际时长；取消、换画面、换控制来源、越界或多指不派发，录制先检查步骤可表示性。父线程审查实际差异与既有 manual.input／录制下游；子线程 61 项定向 handler 检查及类型检查通过。它们仍是本地组件证据，匹配安装包的真实 GUI 和原生验证另行记录。现有实时 Preview 没有 Observation 帧身份，不可借用静态采集的观察 ID 控制；界面明确停止预览后操作采集画面，实时预览控制尚未完成。

输入与性能的父线程分析见 `.checks/verification/native-repair-20261020/latest-performance-parent/ANALYSIS.md`；网络逐机制追链见 `.checks/verification/native-repair-20261020/network-latest-parent-followup/REPORT.md`。以下保留具体来源、吸收决定及各轮事实，避免抹去旧问题或混用验收版本。

协议误判的生产消费链为 `forward → Flow.grpc → NetworkInspection / flowJSONPatchRule / flowResponseMock`：普通 JSON `/grpc/settings` 会被拒绝编辑或生成 Mock。真实代理负例先复现，再删除路径推断；请求／响应 Content-Type 与显式 gRPC Mock 声明仍保留。[本轮固定的官方协议](https://github.com/grpc/grpc/blob/8b32af3bf498c2ba9667410eaa8c836e700e97e6/doc/PROTOCOL-HTTP2.md#requests)规定 Content-Type 和服务／方法路径，未将 `/grpc` 子串定义为协议标记。原文、首块、关闭归属及最终检查证据集中在 `.checks/verification/native-repair-20261020/network-latest-parent-followup/`；没有倒写历史 Flow 或重复派发输入。

## 范围与证据

- 从五份原始会话的实际用户消息找回 34 个精确 GitHub 仓库地址；其中 18 个不在原 79 项引用清单中。原清单目录仍在，真正缺少的是来源、设计选择、实现和验收之间的对应关系。
- 本轮逐项核对原 79 项及遗漏的 18 项远程 HEAD，共 97 条引用回执；原清单中 28 条的 HEAD 已变化。引用含别名，不能当作 97 个独立项目，更不能当作 97 个项目已深审。
- 深读按机制选择：原生执行、设备连接、AI 规划/探索/评价、录制、桌面/Web、流量/Mock。已取回固定 SHA 源码并记录路径和内容哈希；部分项目只做定点比较。完整来源见[机器可读回执](CURRENT-SOURCE-REASSESSMENT-20261021.sources.json)。
- `GoblinX` 与 `gradation_air` 的内部远程本轮均因 `git.bilibili.co` 无法解析而未刷新。旧快照分别为 `6f5525c126b3331bcbb6bceef3244bae223ccfa3`、`ca0208e54ebe1e4f87f26ab9bf30e8aba08a95c7`，只能作为历史参考。Hassan / bmitmproxy 尚无本次确认的公开维护仓身份，不猜同名项目。
- “最新”指回执时间的远程版本，不承诺未来 HEAD 不变。源码机制分析、上游实测、Vilox 实现、Vilox 模拟器/真机验收分开记载；没有运行上游性能对比。

后续捕获链补审又按本轮固定 SHA 读取 Mobilewright、MobileNext、MobileRun、Portal、Maestro 的 39 份源文件，并刷新三个官方 OpenHarmony 仓库的 HEAD，继续追到 UiTest → WindowManager → AAMS 的生产消费链。父线程复核新增存档哈希 62 份（包括 iOS 前台链），当时合并后来源清单有 243 个不同的固定仓库/提交/路径；这仍是定点阅读范围，不能换算为 243 项能力或整个仓库审查通过。

## 原生和设备底座：取机制，不替换唯一执行权

| 来源与实际调用链 | 采用的机制 | 不照搬的行为 / Vilox 落点 |
| --- | --- | --- |
| [Appium 维护中的 WDA](https://github.com/appium/appium-ios/tree/9dd1aa639f56e3b89c8011d7dd4cf5bb7e7fa2c6/packages/webdriveragent)；typing、keyboard、daemon completion、snapshot | 当前动作内复用已确认 snapshot，显式焦点条件，等待真实事件 completion | 独立 WDA 仓已归档，应引用维护单仓；本次对照的七个关键文件与旧固定源字节相同。清空重试/额外 tap 是副作用，不能隐藏或重放未知输入。落点：iOS NativeEvents / NativeExecutor |
| [Appium UIA2 snapshot](https://github.com/appium/appium-uiautomator2-server/blob/56bf27a222b9aa242e6a40cf87825b78b443b7be/app/src/main/java/io/appium/uiautomator2/core/AccessibilityNodeInfoDumper.java)、[openatx 设备锁](https://github.com/openatx/uiautomator2/blob/bad641e7a8614836833f11ee9a4e07fec1c151c3/uiautomator2/core.py) | 一次物化、节点所有权、按设备串行而跨设备并行 | 不复制连接异常后重发任意 RPC、吞 idle 错误、清空残留当 hint。Android 已有节点回收/目标绑定，不能再包装成新增能力 |
| [Maestro hierarchy](https://github.com/mobile-dev-inc/Maestro/blob/028c18b9ce7441c117f161da4dfe8007e46fa61d/maestro-ios-xctest-runner/maestro-driver-iosUITests/Routes/Handlers/ViewHierarchyHandler.swift) | snapshot 线性遍历、跨进程 window 坐标校正、操作阶段计时 | 截图不变不是业务完成；固定 sleep、稳定预算到期后用最后位置不适合作为准确性保证。系统 sheet / window 坐标需专门验收 |
| [Detox 资源诊断](https://github.com/wix/Detox/blob/d80a57405142839dfe47ae95de6a191c42c3a7be/detox/android/detox/src/full/java/com/wix/detox/reactnative/idlingresources/network/NetworkIdlingResource.kt)、[Espresso 注入完成](https://github.com/android/android-test/blob/edea994e9ad118c4ac6869c7105dcd06d66da7df/espresso/core/java/androidx/test/espresso/base/UiControllerImpl.java) | 说明在等哪个条件；资源空闲、事件完成、需求检查分别判断 | 插桩能力是可选增强，不把全 App 网络空闲设成黑盒测试前置；长连接/广告不应阻止无关操作 |
| [scrcpy controller](https://github.com/Genymobile/scrcpy/blob/a60891aea193d92e7e5c3942700eca63f9d19a5f/server/src/main/java/com/genymobile/scrcpy/control/Controller.java) | 低延迟通知、屏幕尺寸绑定、有序关闭自己拥有的进程/通道 | 发送/clipboard ACK 不是所有输入的终端回执；预览流不能替代绑定动作的 capture |
| [MobileNext](https://github.com/mobile-next/mobile-mcp/blob/c659f8ee34873a832adea7daca9c69172d887e70/src/webdriver-agent.ts)、[Mobilewright](https://github.com/mobile-next/mobilewright/blob/9f5db7b0a9a84b505b493d96c1d7d84fd0da1d3d/packages/mobilewright-core/src/locator.ts) | 树/图按用途读取，语义 Locator 与代码生成共用动作模型 | 不复制每动作重建 session、预算到期接受未稳定目标、录制时默认第一候选；Wright 继续使用唯一 Selector AST |
| [MobileRun](https://github.com/droidrun/mobilerun/blob/301856138c6edeb2ae692bfab85b279ace520e59/mobilerun/agent/fast_agent/fast_agent.py)、[Portal](https://github.com/droidrun/mobilerun-portal/blob/da4e384d10f9d6bfa26f8f0c7b653f7eae34caaf/app/src/main/java/com/mobilerun/portal/service/ReverseConnectionService.kt) | 按需截图、首失败停止后续工具、连接 generation、诊断与慢 UI 命令分离 | 新连接不证明旧输入终止；多 executor 不意味着同一手机可以并发操作 |
| [iCTRL](https://github.com/OpenMinis/iCTRL/blob/874f528759b1b977971a06cc4a3594d169eb77b9/iCTRLUITests/iCTRLUITests.swift)、[两个 iphone-use](https://github.com/leeguooooo/iphone-use/tree/fe7357987b470166cf15c80aa5d0bcb46826b790) / [WDA 客户端](https://github.com/zhongerxin/iPhone-use/blob/80006885df81531ce7a874b3b0df65980e25e59b/server/wda_controller.py) | UI lane、窄目标 probe、读取范围、单一预算、动作完成与后置读失败分开 | 两个 iphone-use 是不同实现。不能复制超时后仍执行排队动作、合成失败后盲目再输入。Vilox 需补齐只读取消/排队语义 |

补充筛选包括 Hadice、STF、Airtest/Poco、Patrol、Fastbot；筛选深度不等于上表关键调用链深度。Hadice 低延迟手势通道的断线重发也不能直接用于结果未知的输入。维护源与追加补审的具体路径、哈希见来源回执。

最新完整调用链进一步限定了吸收方式：

- [Mobilewright 的稳定定位](https://github.com/mobile-next/mobilewright/blob/9f5db7b0a9a84b505b493d96c1d7d84fd0da1d3d/packages/mobilewright-core/src/locator.ts#L429-L473) 正常至少读两次 hierarchy、零截图，随后按坐标输入；它取首个匹配，预算耗尽可接受未稳定位置。可以吸收树/图按用途读取，不能据此取消 Vilox 的唯一性、原生身份及动作前重验。计数只覆盖公开 SDK/RPC，未证明其后端内部读取次数。
- [Portal 的只读门](https://github.com/droidrun/mobilerun-portal/blob/da4e384d10f9d6bfa26f8f0c7b653f7eae34caaf/app/src/main/java/com/mobilerun/portal/api/A11yReadGate.kt#L49-L122) 合并同 key 的在途读取、限制工作线程，可减少重复和堆积；超时却会返回历史快照，部分裸数组还没有 degraded 标记。Vilox 可以采用有界只读调度，不能把历史结果当作当前操作依据。MobileRun 的实际 driver 已移到另一个依赖包，当前仓中的重导出不能证明底层取消或目标重验已贯通。
- Maestro 也存在放大读取：[原生 screen-static](https://github.com/mobile-dev-inc/maestro/blob/028c18b9ce7441c117f161da4dfe8007e46fa61d/maestro-ios-xctest-runner/maestro-driver-iosUITests/Routes/Handlers/ScreenDiffHandler.swift#L14-L29) 一次连截两张。选定 iOS 普通 tap 的首轮稳定路径，从公开源码可数出一次 hierarchy 与五张截图，未计报告/observer；不能把它当作“零重复”的实测标杆。截图不变或旧元素仍在，也不能证明输入未生效、语义匹配仍唯一。

因此减重复应从采集、定位和动作准备的共同合同入手。动作前的窄检查必须覆盖该 Selector 的全部依赖；新重复元素、祖先或相对关系变化时，仅检查旧元素身份/矩形不足。做不到等价查询的动作仍需必要的完整重解析。Portal 的旧快照、Maestro 的失稳位置和未知输入重发都不进入该合同。

## 智能测试：规划、执行、评价和回归资产各有合同

| 来源 | 吸收决定 | 必须保留的边界 |
| --- | --- | --- |
| [Midscene plan/locate cache](https://github.com/web-infra-dev/midscene/blob/09799774791f6cbc3db8abcb8e3cc70366c4ace6/packages/core/src/agent/task-cache.ts) | 计划与定位知识分开寿命；用过的失败定位缓存失效；稳定回归执行固化步骤 | 缓存不授予输入资格，不保存 capture-local nodeId 当长期身份；不复制旧格式兼容逻辑 |
| [Google AndroidWorld validator](https://github.com/google-research/android_world/blob/f8e78c0ab0bb8b5daa681afd0296ed0193a98f1f/android_world/task_evals/common_validators/sqlite_validators.py) / [Artemis](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/mcp/action_executor.py) | 参数化任务与独立 oracle；执行和 Checker 分工 | 两项目不可混称。模型 done、UI 回显、Mock 命中与真实后端效果分别证明；不复制缺截图时造占位图 |
| [AppAgent 示范文档](https://github.com/TencentQQGYLab/AppAgent/blob/2c1900422caf6f9e94e96d5dd984b530e5a5fbf8/scripts/document_generation.py)、[MobileAgent](https://github.com/X-PLUG/MobileAgent/tree/11cea575561fb7800b5fb6b6cafa56f7a91de11f)、[MobileUse](https://github.com/MadeAgents/mobile-use/blob/babec07fd0e5faa7e7bcc7d3d0ee2320f6b83347/mobile_use/agents/color_mobile_agent.py) | 示范/源码/探索产生有来源的候选知识，按页面检索；近期事实和摘要分开，按失败触发反思 | 老版本经验模块或独立 utility 不等于当前入口已接入；经验须绑定版本/验证/失效，不以模型完成自动提升可信度 |
| [DroidBot UTG](https://github.com/honeynet/droidbot/blob/cc4cc93cc53941ccc188c59ef45ab173e2347113/droidbot/utg.py) | 页面/语义动作覆盖图帮助选择方向、去重、停止绕圈 | 页面变化不是业务成功；画面没变也可能有网络副作用；历史边只能提出意图，不能重放历史输入 |
| [DITING 目标证明](https://github.com/bluechips-zhao/DITING/blob/f12b9c956005605ce2203c3dbe3670897d13d8c4/db/goal_proof.go)、[复测](https://github.com/bluechips-zhao/DITING/blob/f12b9c956005605ce2203c3dbe3670897d13d8c4/db/finding_retests.go) | 需求义务→事实/缺陷→独立复验的来源边；原失败保留，新增当前验证 | 它是渗透测试平台，不是现成移动回归层；默认工具还存在直接 goal_met(reason)，不能取代 Vilox 确定性 verdict |
| [nanoMuse evaluator](https://github.com/nano-muse/nanoMuse/blob/4ba855cf1fbed336e02b12566fef19bac5ce65d7/nanomuse/goals/evaluation.py) | 同 contract/revision 的可比证据；冲突、未知、缺证据分开 | 该 evaluator 明确是未接入 Agent loop 的可选库。模块存在不能写成产品闭环完成；不新建第二个判定 owner |
| [UI-TARS](https://github.com/bytedance/UI-TARS-desktop/blob/3ac2cb8d946d78d5ff92ad17b318eaafa18c178c/packages/ui-tars/sdk/src/GUIAgent.ts)、[AutoGLM](https://github.com/zai-org/Open-AutoGLM/blob/86f55382982fb054e8fc98ca80609dff8a2cdc3c/phone_agent/agent.py) | 采集、模型、解析、执行分阶段；有界图像上下文 | 通用 execute retry 不能包裹已派发输入；解析失败转 finish/success 的链不能用于测试结论 |

选择：保留 `@vilox/wright → Engine → Native / Network` 一条执行链。用户编写、需求生成、示范/探索都进入同一种用例修订：目标、参数、前置、步骤、语义定位、检查义务、Mock/来源、恢复条件和验证证据。稳定回归无需每步重新调用模型。新知识/缓存/覆盖图不能另造设备 owner，不能静默修改 expected。

## 网络、录制和 Mac/Web：按用户场景判断

- [ProxyPin Workbench](https://github.com/sinyu1012/proxypin-mcp-workbench/blob/690db55bbf862bbebff66b9017273e515e6ef241/lib/network/mcp/mcp_tools.dart) 的流量→API 资产→Mock 编辑/命中解释值得吸收；其单例独占 Mock 和启动新项目停止旧抓包不适合 Vilox 多设备并发。不另拆一个拥有独立状态的 Mock MCP。
- [go-mitmproxy](https://github.com/lqqyt2423/go-mitmproxy/blob/6efdf1b0d17258e5f437e04632676e16d4adaf84/proxy/addon.go) 的 header/body/stream/错误/WS 生命周期与 [Mockttp](https://github.com/httptoolkit/mockttp/blob/7a5a46c0e35e21958e70e14f52c4717b35f365e3/src/server/mockttp-server.ts) 的请求阶段/规则竞争证据可参考。不能从 H2 支持推断 typed gRPC、trailers、完整存档和隔离都已解决，亦没有证据据此宣称哪套性能最优。
- [Playwright recorder](https://github.com/microsoft/playwright/blob/66070a1eaa0b869379607a9e0e1a652ddf2a77da/packages/playwright-core/src/server/recorder.ts) 的语义动作→实际信号→源码链可吸收。Vilox 已有唯一语义选择器、成功动作保存草稿、replace/append 区分；录制本身仍不生成业务通过证明。
- Mac Tauri 和共用 React 的浏览器工作台都保留，分别经 bridge / loopback HTTP 进入同一 Engine。UI-TARS 的 operator 分工和 LinkAndroid 的编辑/设备/日志体验是参考，不再建第二个客户端执行源。安装包、录制回放与 ZIP 落盘仍须各有真实验收。
- 验收必须覆盖 A 自动化、B 手工 Mock、C 纯抓包同时运行；同一 Mock revision 绑定两设备但各自状态/命中/关闭归属独立。几百个未执行用例不预起几百个代理：内核共享，活动入口随实际并发增长。
- 当前 gRPC 原始流量/流式证据保留；descriptor/结构化 patch 仍为 unary 范围。不能把“完整流量”宣传成任意流式消息编辑已实现。

## 底座实施现状与真实测量

本轮对应代码落点是 `engine/internal/authority/observe.go`、`privacy/privacy.go`、`store/owner_query.go`、`providers/harmony/keyboard.go`、`device/ios/Runner/NativeEvents.m`、`worker/src/index.ts`。

| 事项 | 当前事实 | 剩余条件 |
| --- | --- | --- |
| 无关历史全量物化 | input/closure owner 索引及热查询已实现；回归和探索收尾使用同一快照内的多 owner 查询，父线程复核及定向 race 检查通过 | 保留 run-owned WebView + attempt metadata、原筛选和全局顺序；尚未进入 r26 运行包，不算该包的设备验收 |
| 截图编码 | 无 mask 时避免 RGBA 副本，PNG BestSpeed 无损重编码；有 mask 保持像素合同，定向 race 通过 | 模拟器实际负载与等条件基线另列；文件略大是已知代价，不声称无成本提速 |
| Harmony 元数据 | 删除每次 observe 的重复全 journal；仍有硬件/boot/hello/epoch 夹读 | 实际场景与真机分别验收，元数据未知不默认键盘关闭 |
| 只读取消 | Wright 三处等待预算传给实际 HTTP observe；真实 UDS 定向 82 项通过。Engine 只读声明连接寿命，iOS 入主线程前核对失效，实际 TCP/Go 检查覆盖排队取消、合法半关闭、连接隔离及断连输入仍结算 | r26 包尚不含 SDK／原生变更；已经开始的同步 XCTest/UiTest 仍须等返回，不能声称已中断；新的匹配包还须设备验收 |
| 重复完整观察 | 旧 r27/r28 路径为 Wright 两次观察、Engine 各两次 native Observe；当前源码已收敛为 Engine 每次一次有真实 peerTree 的原生采集 | 保留 Wright 两次独立观察和动作前重验；新合同须经匹配包验收，不用 TTL 缓存替代当前事实 |
| 同设备排队 | 诊断和输入有独立职责；昂贵 UI 读取尚需明确排队/背压和取消后 drain 边界 | 取消的排队项不能稍后执行；不可中断的底层调用必须如实显示，不靠加超时掩盖 |

2026-10-21 19:06–19:07 UTC，固定 r26 候选在 iOS/Harmony 模拟器复跑四个原失败格，**4/4 pass**：iOS 输入提交、替换清空，Harmony 弹窗、横向场景；无新增未知输入。它们是 draft，不能称为人工批准的冻结回归，也不代表全量或真机通过。

同轮 `viloxd` 约一秒采样 120 次：`ps` CPU p95 31.2%、峰值 61.7%；按累计 CPU 时间差计算的区间 p95 24.7%、峰值 52.7%；RSS 峰值约 123 MiB。这是两端四格负载，不能与旧三端全量的 200% 峰值作等条件优胜比较。

iOS 42 次原生捕获阶段日志显示：完整捕获中位 2261ms；前后 visibility snapshot 各约 755/712ms，前后 facts/hitpoint 各约 276/314ms，截图约 65ms。按该中位作量级估算，稳定定位路径的四次原生捕获就约九秒，尚未包括输入前的原生目标重验；这不是端到端耗时实测。另有五次 AX occurrence count 变化而丢弃捕获。这些数据说明主要耗时在 AX 读取及其重复调用，不能把“输入慢”一概归为键盘，也不能说一次复跑成功已消除不稳定。

采集链的收敛方向是由原生捕获事务完成真实的 tree-before→截图→tree-after 校验，再让 Engine 验证该合同、连接身份及输入代际，一次 EngineObserve 只取一次原生捕获。Wright 对目标稳定性的两次独立观察仍保留。当前 canonical `NativeCaptureEvidence` 使用平台固定 method、实际 journal/controller 来源和真实 peerTree；字段本身不是独立证明。三端实现保留原有原生 bookends，再由 Engine 验证两侧事实，一次成功观察只调用一次原生采集；Wright 两次独立观察不变。这是源码实施状态，尚待新的匹配包负载验收。

逐分支审查找到了两个阻止直接套用的条件：iOS 非前台分支目前只有截图和空树，不能声明稳定树，必须同时处理接入时尚未启动 App 和 background 场景，不能以提速为由删能力；Harmony 的键盘状态来自独立窗口表，需要围绕同一次原生捕获分别读取前后状态，一致才 known。树的稳定也不能证明未进入树的系统覆盖层或整屏像素原子一致。原生树等价须覆盖隐私分类和目标定位依赖的值、保护属性、身份、结构与几何；发送真实 afterTree 可以帮助诊断，但不能增加同一原生来源的独立可信度。

iOS 前台链已继续对照维护中的 WDA：实时 AX active roots → PID → monitored application 值得吸收，[首个候选/默认 system App](https://github.com/appium/appium-ios/blob/9dd1aa639f56e3b89c8011d7dd4cf5bb7e7fa2c6/packages/webdriveragent/WebDriverAgentLib/Categories/XCUIApplication+FBHelpers.m#L533-L631) 不是可信归属。WDA 还明确有[不在 activeApplications 列表里的权限进程](https://github.com/appium/appium-ios/blob/9dd1aa639f56e3b89c8011d7dd4cf5bb7e7fa2c6/packages/webdriveragent/WebDriverAgentLib/Categories/XCUIApplication+FBAlert.m#L19-L27)。完整屏幕观察、允许交互 App 和多窗口 owner 必须分开，不能把所有节点标成配置中的 App；App.frame 也不能直接当成任意多窗口的整屏 viewport。当前源码已修正截图分支的 `treeComplete=false` 与键盘未知表达，定向 Go race、27 项相关 SDK 检查、新 iOS 构建及匹配 r28 的接入/生命周期运行验证已通过；这不表示上述真实根/多窗口能力已实现，也不包含在已冻结的 r27 运行包中。

Harmony 最新官方链的系统 window ID 不能只看中间层：WM 将系统窗口写成 wid=1、innerWid=persistentId，[AAMS 随后还原 innerWid](https://github.com/openharmony/accessibility/blob/3ffbe3513f07cb1df2bd98d74089582dff5eb33a/services/aams/src/accessibility_window_manager.cpp#L310-L319)。UiTest、屏幕和布局均有 display 参数，现桥接还需统一绑定。一次 capture 外侧的两份完整 WM 清单可以形成有范围的键盘投影，但未知 display/变换/遮挡必须保持 unknown；它不能证明两次读取间没有 A→B→A，也不能证明任意商业 HarmonyOS 镜像逐字等于上游。当前源码已按该范围实现夹读；不能因此扩大成跨屏或原子快照保证，匹配新包的设备验证仍需单列。

## 尚未闭环的交付事项

1. **观察与动作准备**：一个组件拥有目标稳定证明、截图/树同源、输入代际和原生最终重验；readiness probe 只决定何时完整读，不独自授权输入。需要大树、动画、键盘、旋转、外部触摸、取消、并发查询的实际验证。
2. **探索→可回归用例**：`draft.go` 已接显式源码/知识/给定 Mock/base revision；`explore.go` 仍保存 steps + 空 requires，并明确标 explored。需把需求/expected 转为真实检查并关联证据后固化，不能把探索完成写成业务通过。
3. **经验/覆盖/变更维护**：经过验证的经验与定位/计划分别绑定版本和失效；原失败关联新复验，原结果不可变。此处是设计差距，不谎称缓存/图模块已落地。
4. **旧业务资产**：Demo 搜索不等于 gradation_air 广告搜索迁移。其 2265 个测试定义、8442 个 AST assert、250 个 data 文件是静态资产统计，既不是场景数，也不是全为 Mock，更不是迁移/通过数。先建立真实场景家族/平台变体/Mock/断言/oracle 对应表，业务 ID 留在作者项目。
5. **整体验收**：失败格先通过，再做匹配最终包的全量 Demo、多设备隔离、Mac/Web 编辑/录制/导出、性能与资源回收；模拟器通过后再真机。模型配置/真实智能闭环、无线和平台故障矩阵的缺证据部分保持未验收。

本次研究不改变上述完成条件，不以项目数量、构建或四个绿色格子替代交付。旧报告的证据限制仍见 [SOURCE-ERRATA.md](SOURCE-ERRATA.md)。

继续实施前，父线程再次以 `git ls-remote ... HEAD` 核对 Mobilewright、MobileNext、MobileRun、Portal、iCTRL、维护中的 Appium iOS、Maestro、AndroidWorld、Artemis、Midscene、DITING 和 leeguooooo/iphone-use，共 12 个关键仓库，均仍对应本轮固定源码。精确时间和 SHA 在来源清单的 `latestParentHeadRecheck`。该复核只证明版本没有漂移，不增加已阅读机制数量；未覆盖的仓库和上游运行性能不能由此推断。

补齐版本覆盖时另核对 Poco、MobileUse、Android Test/Espresso、Stagehand、DroidBot、Patrol、Agent-S、DetoxSync 共九仓的 21 个已读路径，当前 HEAD 原文字节均已重新取得并由父线程核对哈希。Agent-S 的 HEAD 确已前进到 `512f0cd8957f2af56ee78a35adc0329eef3c1874`，这三个已读路径与旧提交相同；不能据此推断其余代码没变。来源目录现含 265 个不同仓库／提交／路径，增加的三项是该新 SHA 的固定来源，计数不代表新增能力。其余旧 Portal／Mobilewright 条目对应的相同路径也已有本轮 HEAD 版本。

### r27 三端全量运行补记

2026-10-21 19:45–19:59 UTC，固定 r27 源码 `cba6336719bff90cb0b96db21dad33c35e5c017f7c5dd5edd956dbf465ff7058` 的原 Demo、Hybrid 和业务样例共 66 次适用执行全部通过，三端各 22 次；另 6 个不支持的组合跳过。父线程核对封存载荷、矩阵、210 个检查、410 份真实输入结算与必需关闭证明，并经报告租约读取、重算全部 2103 份返回证据的明文哈希。加密存储哈希由 Engine 校验，未冒称父线程直接重算密文。它们仍是 draft，且不覆盖后来新增的 iOS 元数据修正、真机、模型或整个产品。

整轮 872.9 秒，`viloxd` 约一秒采样 865 次：`ps` CPU 中位 10.6%、p95 32.8%、峰值 103.8%；按累计 CPU 时间差计算的区间 p95 31.7%、峰值 96.4%；RSS 峰值约 167.7 MiB。期间没有并行构建或单元测试。相同用例集合在 Android、iOS、Harmony 的单项耗时中位分别为 7.4、32.2、27.1 秒；平台能力和实现不同，这不是受控的跨平台速度竞赛。没有同条件旧版/上游基线，不能据此宣称相对之前 200% 峰值的提升比例，约一秒采样也可能漏掉更短尖峰。

完整 iOS 捕获 686 次，中位约 679ms、p95 2117ms；不同页面复杂度造成差异。日志还记录 63 次前后树变化诊断，整对捕获被拒后按只读契约重取，没有重发输入。这轮通过不消除已确认的重复采集成本。机器回执位于 `docs/requirements.json` 的 currentAcceptance；原始性能和父线程核验收据分别为 `.checks/verification/native-repair-20261020/runtime-final-r27/full-performance-summary.json`、`full-parent-verification.json`。

### 智能测试闭环与采集合同的最新补审

20:03 UTC 再核对 AndroidWorld、Artemis、MobileRun、Midscene、DITING，五仓 HEAD 与本轮固定版本仍一致。新补审读取 55 份固定源码，其中新增 19 个不同路径；机器清单现合计 262 个固定仓库/提交/路径。父线程重新计算这 55 份源码及 49 份当前 Vilox 快照的哈希，并亲读关键调用链。数量只描述来源范围。

- **纠正 MobileRun 的旧概括**：最新版已有 [macro v2 录制](https://github.com/droidrun/mobilerun/blob/301856138c6edeb2ae692bfab85b279ace520e59/mobilerun/macro/recorder.py)，不只是轨迹。其 [重放](https://github.com/droidrun/mobilerun/blob/301856138c6edeb2ae692bfab85b279ace520e59/mobilerun/macro/replay.py#L365-L402) 有状态分歧记录和停机/交 Agent 分支；动作返回 false 后仍继续余下动作，状态匹配是相似度，其 post_state 也未在该链中成为独立业务 oracle。吸收语义步骤资产和分歧记录，不复制为严格输入许可或业务通过规则。
- **保持独立判定**：[AndroidWorld](https://github.com/google-research/android_world/blob/f8e78c0ab0bb8b5daa681afd0296ed0193a98f1f/android_world/suite_utils.py#L245-L261) 将 Agent 结束和任务自己的 is_successful 分开；[Artemis](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/graph/checkpoints.py#L1124-L1218) 分列 failed/inconclusive/unchecked，completed 不应盖掉断言失败。Vilox 保留既有 Engine verdict，不另接一个判定 owner；模型评价也不等于确定性业务 oracle。
- **断言维护有实质缺口**：当前 draft.go 的 preserveDraftObligations 只检查旧 requires/inputs 名字还在。Flow 同名 UI check 删除 ui.text 后会从文字比较变成可见性检查，说明 ID 保留不保证语义保留。须沿 baseCase/revision 输出规范化的输入、义务和具体检查 old/new 差异，覆盖引用参数及相对动作位置；默认增量规划不能静默弱化。明确的新需求可以合法改变旧预期并形成新候选。expected 是自由文本上下文，key 不保证等于 checkId，不能自动充当变化授权或正确性证明；审阅/运行仍绑定精确候选和既有 CAS。
- **探索资产来源有实质缺口**：explore.go 保存语义步骤后忽略 SaveDraft 返回的 caseId/revision，草稿与 run/attempt/evidence 缺精确双向关联。须沿既有 draft/attempt 元数据补足来源及“路径已记录、业务预期待补”的状态；不新增图数据库，也不能靠标题/时间查找或将 explored 当 pass。
- **采集收敛保持已有作者行为**：Wright 两次观察之间的默认 100ms 及其目标状态检查，是跨 capture 的真实合同；同一 PNG 两边的 native bookends 不等价。先使 Engine 每次成功观察只消费一次有真实书挡的 native capture，保留 Wright 两采样、必要的输入前查询和真实取消。稳定准备下限可从四次 native 变两次；iOS selector 输入还有一次 fresh capture，所以完整动作 PNG 下限是五变三。变化分支的重读另计，不将静态计数当实测倍速。
- **捕获来源还需闭合**：父线程已核对 Observe、Input、manual.input、Release 和 wireless 发布链。当前捕获未持久绑定原 hold 与完整连接代际；存在 Release→无线切换→新 hold→旧 observationId 的静态消费路径，仍受 5 秒时效、输入状态、隐私及原生目标检查约束。尚未运行此路径，也未观测错误输入。应把来源绑定与 capture 合同一起收口，不能把字段遗漏夸大成已证实任意执行，也不能靠“通常超过五秒”证明来源正确。

详细只读报告和父线程核验分别位于 `.checks/verification/native-repair-20261020/upstream-design-absorption/intelligent-loop-final/REVIEW.md`、`harmony-stability-rootcause/capture-convergence-final/REPORT.md`、`research-refresh-20261021/parent-intelligent-loop-review.json`。这些是当时补审的发现；其后的来源绑定、具体判据差异、探索来源和精确版本操作实施进展见下文，不能据此声称所有研究差距均已关闭。

### 来源绑定的实施进展

观察来源绑定已写入 canonical `Observation.origin`、Engine 的采集/读取/输入准入和 Wright 稳定等待。控制探测与观察使用同一个完整连接投影；换 hold 或连接代际后旧观察不能继续用于操作。原输入回执查询顺序没有改变。新增检查覆盖释放/重新取得 hold、连接元组各成员、采集中换源、连接代际改变但 provider/epoch 不变、原回执不重放，以及技术身份不被文本脱敏改写。相关 Authority、Privacy、Contracts 和三端 Provider 的 Go race 检查通过，Wright 全部 194 项检查通过。这是本地合同检查，不属于 r27/r28 的设备证据；该阶段尚未删除第二次采样；其后的当前 capture 合同仅收敛 Engine 内重复原生采集，Wright 两次独立观察仍保留。

AI 具体判据差异、探索草稿双向来源和桌面精确版本操作已写入产品代码。父线程已检查实际提取／保存／自动准入／显式试跑／冻结／导出以及报告打开草稿的调用链，并修正窄投影遗漏完整校验、探索附件覆盖和已被旧 Flow 选择的新 Mock scope 分类。定向本地 race 和桌面行为检查通过；完整构建及匹配安装包的产品／设备验证继续进行。随后已补足显式冻结的来源合同：CaseVersion.sourceDraft 原样保存精确 Flow 草稿修订，并与其 CAS 校验原子发布；后续保存才采用已接受修订为基线，并以 baselineVersion 引用不可变版本。试跑和未接受续写不会换基线，旧差异不被重写。源码、检查和范围记录见 `.checks/verification/native-repair-20261020/research-refresh-20261021/implementation-parent-review.json`。

### r28 窄范围修正验收

匹配 r28 源码 `d69476563f4f8433b82dc4de3ef31a68f1efe31dffdefd243896dda920081860` 的 iOS 执行器，在已确认 App 终止后重新准备成功，再实际完成安装、启动、无时长回后台和再启动。四次操作真实结算成功；四次观察分别正确表达 incomplete/unknown 和 complete/known，八份树/截图证据读取和哈希核验通过，手工 hold 已关闭。相关 Go race、27 项 SDK 检查及 iOS 构建通过。输入尾部与修改前逐字节一致。此范围的父线程审查通过，不代表真实前台根、多窗口、全屏覆盖层、后续采集收敛或整体产品通过；r27 全矩阵仍保留自己的源码边界。r28 的短生命周期未取得有代表性的完整 CPU 采样，不据一次结束采样作性能结论。

### 最新远程终核与本轮实施边界

2026-10-21 21:22:35–21:22:41 UTC，再次通过 git ls-remote 核对上述 12 个关键公开仓库：12/12 HEAD 均与固定源码相同，0 个失败；对应 141 个去重已读路径仍绑定相同提交。没有用本地旧 checkout 代替远程版本，也没有将 HEAD 核对冒称新增全仓深审。精确 argv、时间、SHA 和路径在 `.checks/verification/native-repair-20261020/research-refresh-20261021/fresh-head-final/head-recheck.json`。内部仓库的远程不可达限制仍保留。

当前采集改动已覆盖 Android 前树值投影及节点释放、iOS 两侧独立序列化且 peer 不进入输入帧缓存、Harmony 真实第二次布局和完整 WM 夹读、Engine 单次消费／来源校验／隐私存证。父线程亲读三端最终差异和上下游，未把增加 method 字段当作可信证据，也没有混入前台根、多窗口或跨屏归属重做。真实 HTTP 定向检查覆盖只调用一次、peer 不符不发布证据、screen-only 不授予输入资格；完整构建与新候选设备运行另列。现阶段不宣称相对 r27、旧版或其他开源实现的实测性能优势。

### 最新源码复审后的具体修正

21:59 UTC 再核对维护中的 Appium iOS 与 iphone-use，HEAD 仍与固定来源一致；另读取官方 OpenHarmony netstack `c8586cd76da91b90b34b1d700fd000c44ec24e14`，追通 TCP FIN／close 通知和 UiTest 同步调用边界。比较以当前源码机制为依据，不因某项目有批量属性、缓存或输入 fallback 就照搬。UiTest 扩展中的 getAllProperties 尚不能证明本机 API 23 的公开运行时支持，也缺少当前定位需要的部分类型和身份字段，本轮不据此替换 typed getter。

匹配 r29 源码 `02a8e0b4df1bbd9a118c67aee0872d29cbc99eceb39acb38cc501c3065c8b3f6` 的四个原失败格已复跑通过，父线程核对封存载荷、11 个检查、23 份真实输入结算和必需关闭证明。这不覆盖下面的新修改。首次 iOS 安装被拒在输入开始之前，原因是验收脚本把 AppleDouble 文件加入已签名 App；重新打包并核验原 App 字节后通过，未放宽签名校验。

本轮 73 次约一秒 CPU 采样的中位为 39.4%、峰值 132.5%。同轮 sample 命中 `studio.snapshot → Store.List / DecodeJSON` 和 SSE 每事件鉴权路径；没有命中树脱敏，不能据此分摊各项 CPU。设备控制、在线状态和发现变化占多数事件，却触发完整用例、运行及 Mock 历史读取；Mac 和 Web 同开会分别消费这些通知。四格负载与旧全量不等同，不能比较成提速比例。

已完成并经父线程源码复核的两个 Store／Authz 修正：凭证按权威 principal 文档的 SQLite 表达式索引点查，最多读取两条并拒绝重复 hash，仍逐次读取撤销、过期与父主体状态；纯 ReadOnly CAS 校验不发布空变化事件，事务和冲突检查保留，真实写入及显式事件仍通知。Store／Authz 全包 race 通过；尚不据此宣称新候选 CPU 达标。

树脱敏原来在每个节点编码整个后代后再递归，形成子树大小的重复求和。当前实现先去掉 children，只编码本节点，再按原有隐私规则递归，保留字段 presence 和独立源对象。定向 race 通过；链式树微基准显示随深度增长的重复成本被移除，但该基准不是设备端到端速度。iOS 另修正真正前后侧焦点事实的闭合检查，保留原身份、完整值、几何和 journal 守卫；生产方法 fixture 的 157 项检查通过。r29 输入用例在此修正之前已通过，不能将其说成原失败的已证根因。

设备实时视图与桌面刷新协调已实施并经父线程最终源码复核：只缩窄三类已核对的实时事件，其他事件保守 full；保持同一读事务、80ms 有界通知合并、请求开始后变化的后续读取、操作读回等待和工作区／断线隔离。live 不清空历史、不推进完整验证游标。85 项相关桌面检查通过；SSE 失效标记不创建逐事件等待对象，避免慢请求期间积压等待者。

Harmony 只读取消也已贯通并经父线程最终源码复核。观察局部接口共享原 driver 和句柄账本，实际 RPC 前检查连接，已发出调用先返回并登记句柄，再用未取消的原接口清理。真实生产 C++ accept／Serve 循环测试与官方同步调用源码共同支持空账本 cleaner 的排空屏障；它不证明业务成功，也不能找回丢失回复里的未知对象。失败清理保持 busy，取消后不发布帧或推进序号；输入尾链逐字节未变。163 项相关检查通过，尚不是 Harmony 设备验收。

22:28:04–22:28:09 UTC 再次核对 12 个关键公开仓库，12/12 远程 HEAD 与已读固定源码仍一致，0 个失败。回执 `research-refresh-20261021/fresh-head-r30/head-recheck.json` 只证明版本没有继续漂移，不增加全仓阅读或运行证据。

上述新源码的统一构建、匹配安装包、原失败项及三端全量、Mac／Web 和 CPU 验收继续单列，不能将这份调研或 r29 四格通过当成整体完成。原始记录位于 `.checks/verification/native-repair-20261020/latest-cpu-callchain-audit/`、`latest-ios-input-audit/`、`latest-harmony-input-audit/` 和 `runtime-final-r29/failed-only-retry-1/`。


### r31 实际窗口转场与自动滚动判据

r31 全量在首个 Android 勾选用例失败时立即取消，保留 17 项已通过、1 项未判定及 3 项取消中的未完成结果，没有把该轮记为通过。失败 swipe 的真实终端回执是 `rejected_before_effect:touch_windows_changed`，并非未知输入。父线程通过普通 evidence.read 取回并重算 capture 600/601 的树与图哈希：截图显示窗口位移；两棵树去掉 capture-local nodeId 后完全一致，但除最外装饰根外，所有内容均不可见、宽度为零，包括实际 `scrollable:true` 的列表。SDK 却以装饰根可见作为全屏滚动准备证明。这是可重现的准入判据缺陷；原生最后变化的具体窗口字段没有被当时的证据保存，不能猜成排序、IME 或某个具体动画属性。

当前修正沿既有采集和动作边界：已可见目标不要求滚动祖先；需要滚动时，从当前真实层级选最近滚动祖先，未物化目标只能选范围内唯一可用滚动区域，推断的 locator scope 不等于显式手势授权。多区域要求指定 container，零面积只在原预算内继续读取；不增加 sleep、不增加超时、不重发拒绝或未知输入。显式 container 保留作者指定区域语义；平面树仍不能证明 descendant 关系。iOS producer 仅根据冻结 XCTest 的 ScrollView/Table/CollectionView 原生类型输出 scrollable:true，不用 JavaScript 猜数字 class，其他类型保持未声明。已核对本机官方 XCUIElementTypes.h 和实际生产序列化／Swift 投影调用链。197 项 Wright 检查、52 项原生序列化检查、Swift 投影检查及 iOS 模拟器构建通过；匹配新包的单格和完整设备验收另行记录。

同轮修正手工录制的前置可表示性：tap/type 在预约前均验证完整唯一定位与可记录内容；明确未提交不显示成功 notice，已知不可用目标在准备阶段拒绝。336 项桌面检查通过。它们不是智能模型闭环、真机、多窗口或整个产品的通过证明。远程最新源码的固定 SHA 和已读路径继续沿用上方来源回执；这些实际修正没有新增或夸大上游跑分。

### 最新输入机制补审与嵌套滚动边界

23:29 UTC 的 12 个远程 HEAD 核对全部成功，均与上述固定来源一致。随后沿远端固定提交补读输入链，父线程另取回六份源码并核对实际内容，保存在 `latest-input-mechanisms-parent/source-receipt.json`。没有把本地 checkout、版本号或 README 当作调用链证明。

- [Portal 输入结果](https://github.com/droidrun/mobilerun-portal/blob/da4e384d10f9d6bfa26f8f0c7b653f7eae34caaf/app/src/main/java/com/mobilerun/portal/input/InputConnectionTextEditor.kt#L6-L174) 明确区分 verified、rejected、accepted-unverified、unknown 和 session-changed；[API](https://github.com/droidrun/mobilerun-portal/blob/da4e384d10f9d6bfa26f8f0c7b653f7eae34caaf/app/src/main/java/com/mobilerun/portal/api/ApiHandler.kt#L363-L401) 对后三者跳过 Accessibility fallback，不能笼统描述为输入失败就换通道重发。其 fallback 仍可能选择首个可编辑节点，并以 ACTION_SET_TEXT 接受作为成功；非 clear 输入替换选区也与 Vilox 的字段尾追加不同，不照搬。
- [维护中的 WDA](https://github.com/appium/appium-ios/blob/9dd1aa639f56e3b89c8011d7dd4cf5bb7e7fa2c6/packages/webdriveragent/WebDriverAgentLib/Categories/XCUIElement%2BFBTyping.m#L81-L143) 对已有焦点省去 tap，并支持同一动作内复用 fresh snapshot。Vilox 当前已确认完整值及焦点的前后书挡，但 type 仍构造 tap；这是明确的进一步优化候选，应先计量步骤成本和失焦分支，不能据此删除原生焦点与值读回检查。本轮没有声称已实施该优化。
- [Maestro 输入](https://github.com/mobile-dev-inc/Maestro/blob/028c18b9ce7441c117f161da4dfe8007e46fa61d/maestro-ios-xctest-runner/maestro-driver-iosUITests/Routes/Helpers/TextInputHelper.swift#L17-L47) 包含键盘有界等待、慢速首字符及固定 500ms 间隔；这说明它也有时序妥协，不能当作无条件快速稳定的保证。Vilox 不引入固定 sleep、按旧长度删除或未知后重发。

r32 原失败项三端复跑在鸿蒙首个作者错误处立即取消：当前真实树只有一个最外层列表，其中 TextInput 也具有原生 scrollable:true，SDK 将父子区域误判成两个独立区域，尚未派发滚动。新修正按就绪候选的真实层级保留最外层，平面树不作这种消歧；已物化目标沿真实祖先由近到远选择首个可用区域。组合定位的必要 ancestor 范围通过 Engine 解析集合和当前真实路径保留，不再忽略 and/or、不要求推断祖先唯一。完整目标已可见时，不额外解析更宽的推断范围；显式 container 仍须唯一且为同一上下文的 Locator，JavaScript 的 null/false/0/空串不能绕过。原预算、匹配完整性、输入回执和拒绝后不重放均保留。候选构建、设备复跑和最终封存证据按各自源码另记，r32 取消记录不覆盖或改写。
