# 模型动作、实际界面进展与执行热路径

读取及验收日期：2026-10-28。本轮针对实际失败追到上游实现，再在 Vilox 自己的所有者边界内修正。最终 r21 候选已在原 Android/iOS/HarmonyOS 模拟器连续三轮完整通过，各轮 684/684、重试 0；前后基础回归各 150/150。具体运行、真实流量审计和限制见[现行落实清单（旧入口已撤销）](../../IMPLEMENTATION-MATRIX.md)。早期失败记录全部保留，不能视为当前仍未完成的状态。

## 决策需要完整动作和实际反馈

早期 Hybrid 探针 `run_65669203c8dcd2a437bb39db71c461f6` 虽为 114/114，完整运行 `run_074e5ccae6869604a51f15a260031ddd` 却为 654/684。鸿蒙模型反复向已到末端的列表继续滑动，SDK 输入均结算成功，可见内容不再变化。随后 r10 仍为 654/684：把所有走过的边都排除，反而删掉有效的回退路径。问题在决策编排，没有证据说明是 USB 或原生滑动失败。

| 上游与具体路径 | 读到的机制 | Vilox 的判断与实现 |
| --- | --- | --- |
| [Google AndroidWorld M3A](https://github.com/google-research/android_world/blob/main/android_world/agents/m3a.py) | 带方向的完整动作；前后界面反馈；保留空间语境 | 一次选择目标、操作、方向或具体文本；保留真实可见树、位置和变化历史，不为每步再增加反思模型调用 |
| [Mobile Next MCP](https://github.com/mobile-next/mobile-mcp/blob/main/src/server.ts) | 当前控件引用和按需图像；已知序列可减少往返 | 树/DOM 支撑可表达的语义定位，图像问题按需取图；未知下一步仍读实际新状态 |
| [agent-device](https://github.com/callstackincubator/agent-device/blob/main/skills/agent-device/SKILL.md) | 动作后的 snapshot diff；已知目标与开放探索分开 | 确定性 Locator 与模型导航共用底层；执行成功不等于目标完成 |

以上读取的是当日主分支具体路径，不是全仓重新审计，也不是这些框架的同设备速度基准。

Vilox 在 `goal_actions.go` 中形成一次可执行的完整候选；`goal_progress.go` 对一次观察归一化一次，不为每个候选重复做。完整树保留文本、值、位置、焦点等事实，剔除采集局部引用。只有完整前后观察确认不变的状态/动作边才被排除；推进过的路径允许再次经过。部分树或纯图像不能证明语义不变，不据此排除动作。模型收到真实可见层级与变化历史，不能看到屏幕外节点或未来断言答案。完成条件仍由实际观察独立判定。

这是对可观察语义的有限判断；网络、Canvas 和后台状态不一定反映在树中，不能据此承诺任意 App 自主探索成功。最终三轮共完成 18 个实际模型导航目标；当前选用 GPT Responses，而非校准概率型 Decisions 服务。

## WebView 有效性属于当前状态与进程生命周期

r12 的 DOM 读取及进程核对约 9.34 秒，随后被读取前的五秒原生锚点期限拒绝。刚发布的有效 DOM 与重复时钟冲突，属于 Engine 有效性模型问题。

重新读取 [Playwright 动作路径](https://github.com/microsoft/playwright/blob/main/packages/playwright-core/src/server/dom.ts)及[浏览器内状态检查](https://github.com/microsoft/playwright/blob/main/packages/injected/src/injectedScript.ts)：关注真实节点状态、位置、命中和断开。Vilox 采用操作时核对事实的原则，保留自己的节点/文档状态比对。WebView 的固定五秒锚点被实际持有者、会话、输入代次、App 进程与 Document/根/节点/属性核验替代；原生坐标和图像的新鲜度要求不随之移除。同步 DOM 操作仍只发送一次。

浏览器连接与 Document 绑定分开管理：同一拥有者下重绑定复用 debugger，重新读取文档；换页或失效会话仍拒绝旧绑定。聚合单成员的目标读取已被该成员前后 owner 核对包围，不再重复远程终检；多成员仍保留最终核对，捕获读取后续成员时前一成员变化。

## Android 的热路径不能重复控制面发现

r17 硬件渲染下仍复现 Android 表单发现超时；一次目标发现约 20.764 秒。完整 owner 核对每次经多次 ADB 子进程和官方 AVD 控制台查询，约 14 个宿主进程；冷发现重复调用，原十秒等待被耗尽。r19 改成直接流后基础回归仍 147/150，说明仅减少进程数尚未解决生命周期重复工作。

直接读取 [AOSP shell 协议](https://android.googlesource.com/platform/packages/modules/adb/+/refs/heads/main/shell_protocol.h)与[设备端 shell](https://android.googlesource.com/platform/packages/modules/adb/+/refs/heads/main/daemon/shell_service.cpp)。stdout、stderr、退出状态分别传输；断流不能当成功。`adb_shell.go` 复用现有选定 ADB smart-socket，以 Shell v2 的真实退出状态结束，取消、非零退出和截断不发布部分结果，不失败重试或回落到另一条通道。

r20 将完整硬件/AVD 身份、App UID 和监听 FD 归属绑定到浏览器打开过程；之后每次协议读取前后核对当前原生会话、前台 App、boot、同一 PID 启动时间及监听 inode。进程或监听实例变化后重新完整绑定，不按观察年龄缓存，不把手机 boot 变成整机执行门槛。`webview_transport.go` 和 `webview.go` 承担这条生命周期，普通原生输入没有新增整机重启恢复要求。

r20 实际基础回归中 Android WebView 三项通过，owner 核对中位约 116.730ms、首次 transport 绑定约 378.505ms；r19 对应约 307.157ms/1628.298ms。这是顺序诊断，负载和运行时有波动，不能宣称所有 App 得到相同比例提升。最终稳定性由 r21 同源完整连续运行与基础回归证明。

## 原模拟器渲染对照只改变环境诊断

r16 复杂三轮均通过，后续基础却 147/150；Android iframe/shadow 等待失败。按[Android 官方加速说明](https://developer.android.com/studio/run/emulator-acceleration)和本机 Emulator 帮助，对同一原 AVD、数据、API 35 ATD 镜像、候选和三项用例比较 swiftshader 与 host，没有新建或清数据。查看真实截图，恢复 ATD 的实际绘制开关。

软件渲染为 5/8 检查，随后两次硬件渲染各 8/8。QEMU 平均单核 CPU 约 189.61% 对 100.69%/109.43%，RSS 则约 984 MiB 对 2226/2105 MiB。失败轮次完成的工作量不同，不能用整轮时长算提速比例。官方工具同时警告 macOS 的该 OpenGL 路径已废弃及 API 35 的 GLES 能力约束，因此未将 host 作为产品默认，也不能以环境对照代替代码优化和最终验收。原始证据为 `r16-renderer-comparison-results.json`。

## 窗口坐标必须与实际投递时机一致

r20 基础为 149/150，后台切回用例的错误点击帧中 App 根区域为 `[921,0,1080,2400]`、按钮只露右侧；后续根区域回到 `[0,0,1080,2400]`，计数仍为 0。SDK 完成不能证明业务点击成功，也不能直接认定后台恢复丢失状态。

[AOSP UiAutomation](https://android.googlesource.com/platform/frameworks/base/+/HEAD/core/java/android/app/UiAutomation.java)和[UiAutomationConnection](https://android.googlesource.com/platform/frameworks/base/+/HEAD/core/java/android/app/UiAutomationConnection.java)表明，公开注入会在触摸按下前等待 WindowManager 动画及事务；此前采到的窗口坐标可能在这次等待中移动。隐藏的 syncInputTransactions 没有引入产品。

[UI Automator](https://developer.android.com/training/testing/other-components/ui-automator)有树/图像静默机制；[Playwright](https://github.com/microsoft/playwright/blob/main/packages/injected/src/injectedScript.ts)按显示帧比较位置。Vilox 取按真实帧比较这一原则，限定于窗口位置：公开 Choreographer 下一显示帧比较 App、窗口 ID、根边界和触摸窗口布局，再读取可操作坐标。标题、无障碍焦点和内容变化不参与位置比较，不要求文本或视频停止更新。

树/组合采集仍共用原三秒预算；纯图像新增的位置判断上限为三秒，宿主截止和取消不变。窗口位置判断不保证未来不会变化，原有操作前目标、遮挡、会话和像素核验继续负责当前动作。r21 的 154 项 Android 单测、lint 和 APK 构建通过；背景切回同定义独立 10 次通过，前后基础和三轮复杂运行也通过。执行器 2092 份位置阶段计时中位 46.841ms、P95 176.707ms；不是额外相加的耗时。

## iOS 输入选择：先确认语义，再比较速度

本轮又读取 [Maestro 的具体文本输入源码](https://github.com/mobile-dev-inc/Maestro/blob/3fc4ef3fc408bc70ea9baf0bac0ff3e4b565710c/maestro-ios-xctest-runner/maestro-driver-iosUITests/Routes/Helpers/TextInputHelper.swift)：先以参数 1 输入首字符，再等待 0.5 秒，余下使用参数 30；源码注释说明防止字符丢失。[Appium WebDriverAgent 配置源码](https://github.com/appium/WebDriverAgent/blob/master/WebDriverAgentLib/Utilities/FBConfiguration.m)则读取 XCTest 系统默认最大输入频率，没有配置时回到 60。数值和机制不构成同设备速度或准确率比较。

Vilox 当前通过真实文本事件输入，频率参数为 60；基础回归约 660 个 ASCII 字符的完整输入约 11.664 秒，不是 Engine 排队导致。没有直接照搬首字符等待、提高频率，或换成剪贴板/直接赋值去改变语义。更快候选应在相同模拟器上分别检查 Unicode、追加、清空、焦点、键盘及业务提交，再比较成功率和耗时；目前未宣称更高频率已验收。上游源码快照在 `r21-maestro-text-source.json` 与 `r21-maestro-text-input-0.swift`。

鸿蒙复杂轮的完整 41 字符输入路径约 4.6–4.9 秒，包含焦点、选择、删除、插入和回读，未拆出各 SDK 步骤的独占时间。保留这是尚可继续优化的边界，不能凭总体时间宣称 SDK 无可改进。

## 监听端口与正常模式

本轮还发现 iOS 本地监听器先借用再释放端口造成竞争。真实压力记录分别捕获 Connection refused 与 Address already in use。修正在端口所有者：OS 在实际 bind 分配端口，监听就绪后返回真实端口；占用明确返回失败。移除预选端口与第二个连接探针，不新增设备恢复或重试分支。

最终安装候选的构建、签名、原始流量审计和正常模式均以[现行落实清单（旧入口已撤销）](../../IMPLEMENTATION-MATRIX.md)为准。本轮不是对 124 个项目的重新全仓审计，不是竞争框架基准，也不是通用准确率或极限性能声明。
