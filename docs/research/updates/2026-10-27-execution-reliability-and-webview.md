# 执行可靠性与 WebView 所有者读取复核

本次核对 11 个仓库的远端 HEAD，取回 38 份文件，选读其中27份的指定范围。实际阅读范围和未读文件分别登记在 [来源记录](2026-10-27-execution-reliability-and-webview.sources.json)，不把下载文件数当作深入审计数。未运行这些上游，也没有复现其性能宣传。新增 appium-ios-device 后，项目总表为 141 个项目，不能据此宣称已审完全部项目。

## 判断和取舍

| 上游实现 | 本轮实际观察 | Vilox 的处理 |
| --- | --- | --- |
| [Appium Remote Debugger](https://github.com/appium/appium-remote-debugger/blob/cb98aa8766f71a9baed712ee21e6779d8a812b4e/lib/rpc/rpc-message-handler.ts) | 分开处理连接、App 清单、页面清单和命令响应；初始化先挂监听，连接成功不代表页面可操作 | 对照现有 WIR 生命周期和会话路由。保留原始操作错误日志，等待实际复现；不复制它的多次连接尝试来掩盖当前失败 |
| [Appium iOS Device](https://github.com/appium/appium-ios-device/blob/c0024af01a91d9cd4a085e91039593b66fd98069/lib/webinspector/index.js) | plist 报文的长度帧与物理设备加密连接刷新属于传输责任 | Vilox 已有对应刷新路径；本次不另建传输栈。物理设备存在、CoreDevice 隧道在线和执行器可用分别判断 |
| [Playwright WebKit](https://github.com/microsoft/playwright/blob/a169686c61af856cd1434b4994ef9c3222ee1041/packages/playwright-core/src/server/webkit/wkPage.ts#L241) | 页面初始化、临时目标切换、目标结束均绑定明确的会话；关闭会话时结束待完成请求 | 对照目标结束与回调所有权，不把 Playwright 的浏览器 WebKit 协议直接当作 Apple 手机 WIR 协议 |
| [agent-device 快照](https://github.com/callstack/agent-device/blob/eedc0df3d2168275dcd89ed21613c3362d595731/apple/runner/AgentDeviceRunner/AgentDeviceRunnerUITests/RunnerTests%2BSnapshotAcquisition.swift) | 一次根快照读取属性；超时不能取消已进入系统的 XPC，因此未结束前不接受下一次调用 | Vilox 已有同次快照属性读取和调用结束约束。不能因外层超时假定底层调用已停止，也不追加逐节点远程 getter |
| [agent-device Android 批读](https://github.com/callstack/agent-device/blob/eedc0df3d2168275dcd89ed21613c3362d595731/android/snapshot-helper/src/main/java/com/callstack/agentdevice/snapshothelper/AccessibilityReadBatch.java) | 有界并行读取子节点，返回顺序固定，父节点释放前等待子任务退出 | 并发读可以研究，但它不等于任意并发输入；不照搬把子节点异常归为缺失节点的宽松处理 |
| [Maestro WebView](https://github.com/mobile-dev-inc/maestro/blob/0df4cf3c8cad946e0494f462c6ce4987145cd36f/maestro-client/src/main/java/maestro/android/chromedevtools/AndroidWebViewHierarchyClient.kt) | DOM 是可选的层级增强，超时可回到原生层级 | 可用于探索能力降级；不能用于把必须完成的 DOM 断言改成原生通过。输入 Handler 仅提供调用入口，未据此宣称审完其输入算法 |
| [mobile-next iOS](https://github.com/mobile-next/mobile-mcp/blob/6c945971b6b16832f7fa2a69ae23d33e8b9beb71/src/ios.ts) | 调用 go-ios 与独立执行服务，需要区分隧道和执行状态 | 不复制固定全局端口及每次操作重新扫描版本的开销；沿用设备独立连接 |
| [知乎鸿蒙上下文](https://github.com/zhihu/appium-harmonyos-driver/blob/025ddf92f040d40d300dd73a0febade5a833df68/lib/commands/context/context.js) | 获取上下文，再创建或复用 Chromedriver，按上下文切换代理；活动连接异常会结束会话 | 吸收上下文与连接生命周期边界。Vilox 使用已有 CDP 管理器；不增加第二个会话管理者 |
| [iCTRL 快速输入](https://github.com/OpenMinis/iCTRL/blob/c1e4268859ba858d1579f7b846a56cb40641b7f6/iCTRLUITests/FastActionHandler.swift) | 多点事件可放进一次合成事件；双击的两次按压由同一事件的时间偏移定义 | Vilox 已使用同一 XCTest 事件合成层与每秒 60 字输入。不能仅换函数名就声称提速；组合动作仍需完整结束结果 |
| [iCTRL 页面稳定观察](https://github.com/OpenMinis/iCTRL/blob/c1e4268859ba858d1579f7b846a56cb40641b7f6/iCTRLUITests/ScreenSettle.swift#L319) | 低分辨率图像差异、点击局部区域和有限观察时间分开记录；未观察到变化不总能判定无效果 | 有助于交互探索的反馈，不等于业务断言。当前不把连续截图加入每次原生操作：会增加开销，且视频、轮播、骨架屏均会影响判定 |

iCTRL 的系统静止等待替换与交互状态期限也已阅读。Vilox 此前在同一 iOS 模拟器试验取消额外动画等待，尚未建立收益，代码已撤回；不能因为上游用了类似手段就重新无条件启用。其软键盘路径适用于某些会在虚拟硬件键盘出现时失焦的输入框，但依赖键盘可访问节点和输入法布局，本次没有把这种路径加入产品。

## 当前落地范围

1. **鸿蒙 WebView 所有者读取合并**：原来分别执行进程清单、UID、BundleManager、启动时间、监听端点五条 HDC 查询；现在保留相同事实和硬件前后核对，将后四项放在同一条有分帧、遇错停止的 shell 查询中。进程事实查询从 5 次降至 2 次，包含两次硬件核对的总 HDC 调用从 7 次降至 4 次。没有缓存 App 所有者、跳过端点归属或添加输入重试；分帧不代表 OS 原子快照。源码和 race 测试通过，候选运行对照尚待完成。
2. **iOS 存在与连接分开**：本机真实 iPhone 通过 USB 连接，但 CoreDevice 缓存状态为 disconnected，旧枚举过滤掉该手机。只读官方设备详情查询建立隧道后，原设备立即恢复发现。现增加当前 USBMux 载体读取，与 CoreDevice 的 iOS 设备元数据按 UDID 合并；USB 存在不冒充原生控制可用，不激活所有已配对设备。WebInspector 复用相同的有取消和期限的 socket 工厂，不增加其握手连接次数。断开的配对缓存和仅有 Network 的缓存不当作 USB 在线。
3. **错误可诊断**：公共操作入口现保留原始 cause，鸿蒙启动入口保留官方命令错误；不改写原始历史结果，不把新增日志当作问题已经修好。

这些改动没有 Demo 包名、控件 ID、页面文字、期望结果或设备型号判断。鸿蒙所有者读取测试使用 `com.example.catalog`；缺帧、额外帧、进程或 UID 不匹配、非零退出均失败。iOS 测试模拟真实 USBMux 字节帧，覆盖插线但未激活隧道、断线缓存、Network 缓存及读取失败。它们证明相应边界处理，不等于任意 App 均已验收。

### 批量查询运行取证：HDC 文本边界

首个批量候选 `bc7eeb676d0a` 在原鸿蒙模拟器的五轮对照中，15 条 Hybrid 尝试均因 `HARMONY_WEBVIEW_PROCESS_SNAPSHOT_INVALID` 未完成。失败发生于所有者查询，不能把提前失败的耗时当作提速，也不能以 CLI 成功读取已封存结果的退出码冒充用例通过。

在原 API 23 模拟器和 API 26 真机分别执行只输出三个常量的只读 shell 查询，均确认 HDC 输出丢弃 NUL：预期 `first\0second\0third`，实际字节为 `firstsecondthird`。换用 ASCII Record Separator（0x1E），两端均完整保留两个分隔符。不是手机离线、模型或页面变化。原始字节见 `harmony-framing-readonly-probe.json` 与 `harmony-rs-framing-readonly-probe.json`。

此前测试直接提供预制分帧输出，没有执行生成的 shell 程序，漏掉了这个真实边界。现在成功路径实际执行生成的命令，再经过已观测到的 HDC 文本处理；修正统一使用 Record Separator，没有保留 NUL 回退。用 Go overlay 将生产分隔还原为 NUL、其余代码和新测试保持不变时，新测试实际失败，错误与设备一致，负向对照见 `harmony-framing-negative-control.log`。仍保留命令非零退出、缺帧、额外帧、UID、PID、启动时间及端点核对。修正后的候选仍需重新打包、同设备性能比较和完整回归，结果更新到收尾状态。

## 多设备收尾的实际并发缺陷

后续 `ac3d1b1c40d3` 候选的第二轮五设备运行 `run_e0ffdb77c909d8e26150a8f72f8da511`，110条适用用例均通过，但vivo的网络客户端收尾返回 `INPUT_POLICY_CHANGED`，整轮因4项必需资源未关闭而仍为未确定。鸿蒙真机本轮22条及其收尾均通过，不能把vivo的收尾问题记到鸿蒙的用例结果，也不能把全部用例通过替代整轮资源验收。

实际事件显示，19:42:59.318642Z保存 `app_retire_a4c8e36a9428d6cbad7f01700091981b` 为 `planned/not_sent`；19:42:59.323444Z另一设备注册下一条用例并更新run行；随后收尾准入失败。原输入没有原生回执、未通过派发准入。收尾使用run的完整版本，却未保留用于既有公共准入刷新逻辑的run快照，因而把无关设备进度更新误认为权限变化。没有发现模型或控件查找参与该失败。

修正让收尾与普通输入共用效果发生前的有界所有者版本刷新，不新增原生调用重试。工作区、定义、取消、封存、hold、生产者关闭证明和端点的有效性仍由同一事务核对。确定性测试在第一次输入持久化后插入实际相同的并发事件：修改前失败为 `INPUT_POLICY_CHANGED` 且0次原生调用，修改后通过；定义、工作区、计划或生产者真的变化时仍不派发。旧收尾只有可证明未派发或协议明确拒绝为忙时，才允许新输入身份；原历史及未知输入保持不变。证据分别为 `r2-vivo-policy-race-events.json`、`retirement-race-before.log`、`retirement-race-after.log`、`retirement-race-focused-race.log`。此追加时源码检查、同源候选换装与运行复测尚未全部完成，不能称已交付。

## 鸿蒙文本输入重复读取的候选优化

再次核对 [OpenHarmony当前HEAD](https://github.com/openharmony/testfwk_arkxtest/commit/f59296c77aac5037a9335c317af58de3a0c22ecb)，选读 `ui_driver.cpp` 351–365、648–683和 `frontend_api_handler.cpp` 1144–1176。公开实现的组件查找先等待界面稳定；坐标输入会点击并预留500毫秒供聚焦，追加模式还移动光标并再次等待。此处是上游源码事实，不等于已证明华为API26二进制逐行相同；不直接禁用其内部等待或私改SDK。

Vilox自己的替换输入存在可直接合并的重复：删除后完整读取空值，下一步插入准入又立即完整读取并要求空值。候选删除独立的 `VerifyEmpty` 阶段，把同一空值证明放在真正消费它的插入准入；如果只清空、不插入，由最终读回严格要求空字符串。原捕获身份、控件唯一性、前后台、焦点、几何、会话及完整值核对均保留，没有缓存控件或放宽断言。清空不生效、并发编辑、读回失败及未确认输入仍不能报告成功。169项本地原生测试通过；这不替代设备验证。

同一API23模拟器和API26真机、原“输入可替换和清空”“输入保留占位文本同值、完整长值和追加语义”两条用例、相同配置和重试0，旧候选3轮基线已完成：每端6条、合计12条全部通过，66次输入均完成，原断言和关闭证明通过。基线收据为 `harmony-text-baseline-r1/`；新候选待构建、签名换装后做相同3轮，再比较每端用例及逐输入耗时、CPU/RSS和关闭证明。有失败或没有实际收益时不以减少调用数宣称提速。暂未形成优化结论。

## 当前执行证据与限制

下列为最初研究完成时的快照；后续候选、失败和修正以其固定源码及上面的追加取证、收尾状态为准。

- 已安装的同源候选为 `7c87a8acd4dc`。原三台模拟器完整运行 `run_1102e356eaa3bcedd64ebf6add0a319a`：每台 22/22，66 次适用执行通过，另 6 项平台跳过；运行和父网络资源均关闭。约 351.59 秒，Engine CPU 累计 71.5 秒、RSS 峰值 148.05 MiB。开头与 iPhone 准备重叠，不能用于隔离 A/B。
- 原 Hybrid 表单三模拟器 8 轮为 24/24；随后三模拟器及 iPhone 的三条原 Hybrid 用例各 5 轮为 60/60。iPhone 信任恢复后的原生及 Hybrid 两轮为 32/32。本轮鸿蒙真机已重新构建、签名并接入，正在执行相同原生及 Hybrid 定义。
- 新鸿蒙所有者读取改动尚未装入 Engine。旧实现先在原鸿蒙模拟器单独完成 5 轮、15 次 Hybrid 通过，作为下一候选同设备对照；不以减少命令数代替端到端性能收益。
- 历史 iOS 表单 `OPERATION_FAILED` 与鸿蒙首次 `aa start` 错误的原始原因仍未复现取得。连续通过只是新的运行证据，不能抹掉原失败或宣称已确定根因。
- Provider 及 WebView 受影响范围 race/vet 已通过；当前源码尚未重新完成全仓交付检查与同源换装。

原始证据位于 `.checks/execution-reliability-20261027/`。进度后续更新到 [现行落实清单（旧入口已撤销）](../../IMPLEMENTATION-MATRIX.md)，本报告对应上述源码与本次核对时点。
