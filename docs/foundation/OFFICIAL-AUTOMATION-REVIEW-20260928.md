# Android / iOS / Harmony 官方自动化复核

日期：2026-09-28。范围：MTest 的哔哩哔哩设备控制底座选型。此次只核对文档、源码、SDK 和工具声明，没有替换驱动或执行新一轮设备操作。

## 结论

现有方案不能称为最优。原生 UI 自动化方向成立，但此前对 Google 的现代 UI Automator、Apple 新增设备交互工具、Huawei 的独立 Hypium Driver 调研不完整。

确定采用统一设备会话、平台适配器和显式能力声明。实际默认适配器要由同设备、同页面、同动作的正确性及耗时对照决定，不能从“官方”或“常驻”两个词直接推导最快。

| 平台 | 本次核实的官方能力 | 对 MTest 的决策 |
| --- | --- | --- |
| Android | UI Automator 2.4.0 稳定版，Instrumentation / UiAutomation、条件查询、多窗口、定向等待 | 常驻 UI Automator 2.4 Runner 成为正式对照候选；现有 Accessibility Helper 在验证替代方案之前保留 |
| iOS | XCUIAutomation / XCTest；Xcode 27 新增 DeviceInteraction MCP 工具 | 先评估官方 DeviceInteraction 对独立运行和取树的适配程度；保留已接入的 WDA，不再把 WDA 视为唯一候选 |
| Harmony | 官方 UiTest、ArkTS TestKit；Hypium Python 独立 UiDriver | 优先评估 Hypium Driver 的 SDK 接入；自制 native extension 保留为性能实验，不作为已确定的长期公开 SDK |

## Android：不能把 UI Automator 等同于 shell dump

[官方发布页](https://developer.android.com/jetpack/androidx/releases/test-uiautomator)显示 2.4.0 于 2026-07-01 发布。[官方指南](https://developer.android.com/training/testing/other-components/ui-automator)明确推荐新开发采用现代 API，包括条件定位和有界等待。指南依赖示例仍有旧 alpha 字样，版本判断以发布页为准。

已下载 Google Maven 2.4.0 sources.jar 并检查 UiDevice、UiAutomatorTestScope、InteractionController、AccessibilityNodeInfoExt：框架通过 Instrumentation 获取 UiAutomation，读取 accessibility 节点并注入输入事件。可以在一个测试进程内连续工作，不需要每次启动 dump 进程、写 XML、拉文件。

当前 Helper 使用 AccessibilityService，也属于系统无障碍节点路径。两者取树来源相近，但服务生命周期、权限入口、事件处理和动作机制不同。常驻 UI Automator 不等于必然更快；部分 API 仍有 idle 等待和缓存刷新。UiAutomation 默认还可能抑制其他无障碍服务，需评估 DONT_SUPPRESS_ACCESSIBILITY_SERVICES 标志，不能让两个驱动同时争夺设备。

Compose 可暴露语义；testTagsAsResourceId 可以改善定位稳定性，但不是所有 Compose 节点可见的前置条件。自绘画布、视频像素不因换驱动而自动变成控件树。[官方 Compose 跨进程测试说明](https://developer.android.com/topic/performance/benchmarking/macrobenchmark-control-app)

特别注意：源码中的 waitForStable 支持截图稳定判定，连续视频可能始终不稳定。哔哩哔哩操作应等待目标控件/页面条件，不能每步等待整屏像素不变。

## iOS：Xcode 27 的官方设备交互是新增候选

[Apple 发布说明](https://developer.apple.com/documentation/xcode-release-notes/xcode-27-release-notes)新增 Agent 启动模拟器、安装启动应用、合成触摸和截图能力。网页正文经官方 DocC JSON 核验，本机 Xcode 为 27.0（27A266a）。

通过本机 xcrun mcpbridge 的 initialize / tools/list 实际读到 53 个工具，其中包括：

- DeviceInteractionStartSession：不要求项目工作区的设备会话。
- DeviceInteractionStartWorkspaceSession：绑定工作区，可配合安装运行工具。
- DeviceInteractionSynthesize：声明支持真机与模拟器的点击、滑动、输入、按键、旋转，并返回截图、UI hierarchy、应用状态等文件/信息。
- DeviceInteractionEndSession：释放会话，工具说明明确长期开启有成本并影响界面。

此次没有创建交互会话或派发动作。工具存在和工具说明不是设备验收：尚未验证取树完整性、动态页面延迟、多设备并发、真机签名要求、关闭 Xcode 后的可用性。当前 schema 未暴露只取树而不截图的开关，也不能据此断言内部一定重复截图。

[XCUIAutomation](https://developer.apple.com/documentation/xcuiautomation)仍是官方 UI 测试框架；已核对本机公开 SDK 中元素查询、快照、等待、坐标手势接口。Apple 内部实现闭源，没有声称读过其完整源码。WDA 是第三方协议封装；自己重写整个 XCTest Runner 未必比维护已有 WDA 更可靠。

MTest 当前 iOS 路径存在全量观察和多次 RPC 的潜在开销。应先分离查找、动作、后置条件等待成本，再决定用官方 DeviceInteraction，还是继续优化 WDA 的查询和等待策略。simctl 的管理/截图能力不能单独当成完整 UI 驱动。

## Harmony：官方 Hypium 已经可以只作为驱动使用

[华为官方测试服务入口](https://developer.huawei.com/consumer/cn/testing/get-started/)推荐 DevEco Testing Hypium，并提供开发侧 UI 测试框架路径。Hypium Python 与 ArkTS 的 @ohos/hypium 测试运行器不是同一个接入接口；hmdriver2 也不能称为华为官方 Hypium。

[Hypium 发布页](https://pypi.org/project/hypium/)本次为 6.1.0.210，明确提供 Driver 与测试工程两种模式：前者可嵌入其他工具，后者包含调度、报告等功能。下载 wheel 并按 PyPI SHA256 核验，未安装或运行。

已检查发布包中的 UiDriver.connect / close、device connector 和 proxy_v2：独立模式可指定 HDC 设备，底层存在设备 Agent RPC（abc_proxy.rpc_for_hypium）路径，并非所有动作都执行一次 uiInput CLI。其 xdevice 依赖、设备预置、Python 3.12 兼容性、传输所有权和默认等待仍需实测审计，不能仅凭此处源码判定全路径性能。

[OpenHarmony UiTest 官方指南](https://github.com/openharmony/docs/blob/master/zh-cn/application-dev/application-test/uitest-guidelines.md)说明客户端通过 IPC 调用独立服务端；服务端处理节点、选择器和输入。已比对本机 TestKit 声明。OpenHarmony master、安装的 API 24 SDK 和当前 API 23 模拟器不是同一个版本，能力必须运行时核验。

此前自制 extension 使用官方源码中的 ABI 并验证了常驻取树提速，但那不等于华为承诺稳定的应用开发 SDK。它尚未完成输入闭环，且动作后首次取树仍可能明显变慢。优先测官方 Hypium Driver；只有确认公开接口不能满足需求，才考虑维护自定义 extension。

## 统一执行原则

1. 每台设备一个拥有者和持久会话。CLI、MCP、桌面界面共用同一服务，不各自建连接争抢手机。
2. 确定目标时在设备适配器内完成“定位 → 动作 → 等待明确结果”；不强制每一步全树、截图、模型三连。
3. Jev / GPT 是可选决策层。确定性步骤直接执行；语义不明时再用模型；不可由模型自报成功替代设备或业务证据。
4. 树记录所属窗口、采样时间及新鲜度。事件仅用于失效提示，不能把未收到事件当成页面未变的证明；动作前核对目标，失败后不盲重放点击。
5. 节点树用于定位，视觉用于缺失语义和界面判断；流量与 Mock 层独立验证曝光、计费 click 和字段。设备点击成功不代表广告计费通过。
6. 常规等待以目标状态为准，视频和轮播页面禁止默认整屏稳定等待。安装、首次启动、重连与正常动作分别统计。

## 落地前的对照验收

先做候选驱动实验，不重写整个产品。每个平台分别在相同设备/系统/页面比较：

- 100 次静态观察：P50/P95、节点覆盖、陈旧树检测；不把不同树范围的数据横向排名。
- 导航、滚动后定位、中文输入、返回、弹窗/多窗口：记录动作到目标条件成立的总耗时，不只测命令返回。
- 视频持续播放与 Compose/ArkUI 动态列表：确认等待不会卡住，坐标和节点更新正确。
- 超时、断线、进程退出、重新连接：动作不重复派发，资源只清理由当前任务拥有的部分。
- 真机和模拟器独立记录。未安装鸿蒙/iOS 哔哩哔哩时，诊断 App 成功只证明基础能力。

在正确性通过后按暖态速度、首次启动、恢复能力和维护成本确定默认驱动。此次没有给未经测量的候选打性能分数。

## 本次证据与限制

证据目录：工作区 work/mtest-official-automation-audit-20260928，包含官方 Android source jar、Apple DocC JSON、本机 Xcode MCP 工具清单、OpenHarmony 文档、Hypium wheel 和抽取的源码。Hypium wheel SHA256：cb85939bfb9f459fb61d0067108ef7aae15c7ca54fc095b42f64b05b9d247af5。

主线程已复核官方契约与当前驱动关键调用路径。只新增本报告和研究证据，保留现有工作区改动；未进行新一轮设备性能验证、未替换驱动、未提交 Git。
