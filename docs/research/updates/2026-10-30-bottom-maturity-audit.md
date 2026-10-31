# 执行底座成熟度整改

本轮审计围绕 `author → Engine → Authority → provider → native executor → device` 全链路展开。三台真机的最终通过记录证明完整用例可以跑通，但不能证明单次并发运行长期稳定；iOS 的完整运行与 Android/Harmony 的完整运行来自不同 Run，原始混合 Run 的中断和准备失败仍保留。

## 已确认的问题

未准备设备也可以先取得 manual hold。此前 `Stop` 无条件设置 `Fenced`，随后 `Release` 因设备 fenced 拒绝，`ResetExecution` 因没有 session 拒绝，新的 `Prepare` 又因 hold 仍在拒绝。这个状态在 Authority 隔离回归中复现。现在没有 native session、preparation 或 active input 时，Stop 不改变 fence，hold 可以正常关闭，设备回到可准备状态。

Worker 原实现把所有本地 Engine socket 错误都当作 native effect 未知并 fence。第一版候选改用 `finish` 事件，判断仍不正确：真实 Unix socket 反例证明对端可以收到完整请求并断开回复，而本地尚未触发 `finish`。该候选已改为只将系统明确的 `connect` 失败认定为未送达；写/读失败和缺失回复仍为未知，后续输入被拦截，不重放原操作。缺失 socket 和接收后丢回复两条路径均已验证。

此前“WebKit 初始 deadline 误关长连接”的结论撤回，候选改动已撤销。原实现 `defer stop()` 先于 `defer cancel()` 执行，正常返回时已移除关闭回调。实际失败测试走 Chrome CDP，在约 0.68 秒的 Bind 阶段报错，尚未进入慢读。隔离诊断六次中两次捕获原始 `Runtime.callFunctionOn` 的 `-32000 / Cannot find context with specified id`；测试只等调试端口出现就绑定 document，初始导航可能仍在替换上下文。现让测试页面通过 load 事件报告已就绪后再做一次 Bind，原慢读和目标变化检查连续六次通过。没有增加产品重试、放宽断言或修改 WebKit。

Harmony 的文本输入曾把跨窗口复用的数字 accessibility ID 误判为原输入框歧义。只放宽最终回读仍不完整：已经聚焦的控件和完成绑定后的编辑阶段也不再进行数字查找。现将完整身份/目标事实检查与数字 SDK 查找条件分开；编辑与读回核对原窗口/hash，真正调用数字查找的路径继续要求全局唯一。已有两个原失败反例和数字查找歧义、完整身份重复、焦点/前台变化等反例验证，51 项定向检查通过。

Android carrier 断连和 Harmony reverse route 丢失属于连接所有权问题。Android provider 已按稳定硬件身份重新选择当前 ADB transport，旧 input 不重放；Harmony route 在缺少 HDC reverse 映射时拒绝网络准备。两者都保留原始失败证据，恢复后从新准备／新 session 运行。

## 失败语义

原 `nativeOperation` 仅因存在 InputRefs 就标记 partial，导致未发送和生效前拒绝也被报为部分执行。现根据已确定完成的子输入或原生 partial 回执判断，并保留原执行器错误码。四类原失败反例覆盖 rejected、无效果的失败、有部分效果的失败和 connect 前失败；相关 Authority 原生动作/目标/采集/滚动竞态检查通过。输入确实未知时仍为 interrupted。

Proxy route 的 listener/carrier 验证失败现保留原错误链；准备失败证据记录所有包装/合并原因及实际命令输出。准备、普通失败继续下一 case、未知输入不得继续派发等定向检查通过。输入传输异常的完整持久诊断与更广的队列/恢复复核仍在进行。

诊断链对外报告采用有限的公开错误码链，底层错误文本不会直接进入 `NativeInputDiagnostic`、`Run.deviceFailures` 或 Studio。原始 provider/命令细节只留在受作用域的日志/证据层；报告只显示稳定 code 和 `CAUSE_UNAVAILABLE` 等摘要。

App 管理的 artifact 生命周期也补上了一个缺口：冻结 APK/IPA/HAP 后，先把 `app_source` 的 `artifactState=ready`、hash 和 size 持久化，再调用平台包身份解析和 source provider。Engine 在这个窗口退出时，启动恢复能判断已拥有的临时包并做正式未派发结算；不会把准备中状态永久留在设备上，也不会因为恢复而重放安装。旧的 `preparing/creating` 事务已用当前 Engine 启动恢复为 `rejected_before_effect / ENGINE_RESTARTED_BEFORE_APP_DISPATCH`，新路径有对应回归测试。

`NATIVE_TARGET_CHANGED` 表示输入尚未生效，允许在当前操作预算中重新读取目标；`NATIVE_EXECUTION_INTERRUPTED` 表示请求可能已经产生 effect，必须隔离且禁止重放；`settled_error` 表示平台给出了确定错误；`prepare_failed` 表示设备或网络前置条件未满足；断言失败只表示业务检查不成立。报告必须同时保留 effect certainty、设备可用性和业务 verdict，不能把这些状态压成一个“执行失败”。

网络准备失败只影响声明网络依赖的 attempt；UI 用例和其他设备继续。每个 preparation failure 都保留 stage 和原始 evidence，业务 author 不会被错误启动。

本轮进一步收敛了运行调度边界：`run` 只冻结计划、汇总设备结果和封存报告；每台设备由独立 lane 负责 Acquire → ConfirmControl → network borrow → install → attempts → finalization。设备忙、控制不可用、目标代际变化和网络借用失败都写入 `Run.deviceFailures`，不会在 run admission 阶段提前中止其他设备。网络准备失败会让声明网络依赖的 attempt 进入 `prepare_failed` 并保存原因；同一设备上没有网络依赖的用例仍可继续。已新增两台隔离设备、慢控制、另一任务占用网络和探索准备失败的真实编排测试。

设备占用释放与原生执行权限也已分开：输入未知或 critical producer 未关闭时仍不能 Release；仅有已经关闭的 preparation 或已解析的 native fence 时，Release 可关闭 hold，但保留 `Fenced`，下一次显式 Prepare 才能重新打开输入。这样不会把业务 owner、执行器安全隔离和下一次连接准备混成一个状态。

## 性能结论

最终三端完整运行的输入耗时分解显示，Android 用例墙钟 183.18 秒，其中原生 input 98.98 秒；iOS 382.45 秒，其中 122.31 秒；Harmony 367.01 秒，其中 129.34 秒。其余时间来自 author、准备、观察、WebView、网络、后端和收尾。Harmony `type` 中位约 2.80 秒，iOS 约 1.42 秒，Android 约 0.13 秒。优化方向应先减少重复观察和生命周期等待，不能只优化 tap 或把全局 timeout 调大。

## 验收边界

上一安装物的固定定义包含 24 条注册定义、每端 22 条适用。其逐设备审计为 Android 22/22、iOS 22/22、Harmony 22/22，共 210 项必需检查；原始 evidence、unknown input、连接断开、代理失败和控件身份失败全部保留。该结果和同源/关闭证明不覆盖当前未提交候选。

当前候选插件/runtime source `370db71793fca09fefed32f45cc9bdea351fa36ca0286383638e97204f4e92cc`，本地最终收据 `.checks/verification/run-0ybsrzg0/results.json` 通过，插件 build `4119bce8662541ce88667639deef8908`，`nativeQualificationAccepted=false`。检查证据位于 `.checks/maturity-repair-20261031/`；失败前后的原生汇总日志、CDP 原因、设备 lane/网络隔离、报告诊断、App 安装恢复和就绪后的重复检查均已保留。Android vivo 已用当前 Mobile APK 准备成功，Demo 当前安装成功；完整 24 定义仍需新的 active network session 才能覆盖六条网络用例。iPhone 物理 XCTest 仍缺当前源码匹配的 presigned xctestrun，Harmony 真机仍缺 SDK26，三台真机完整矩阵尚未执行，不能借用旧包成绩。
