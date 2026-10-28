# Harmony 生命周期完成与焦点条件

## 问题及证据边界

R5 完整矩阵 `run_142c89003b8b972fed6101746884eaf5` 的鸿蒙真机后台切回用例返回 `home_completed_background_unconfirmed`。这次 background 输入约 296.7ms 结束，Home 已发生，尚未再次启动 App，结果为明确的部分失败，并非 Engine 三秒期限耗尽或输入结果未知。其他用例继续执行。原 catch 合并了空窗口、身份读取错误等分支，无法恢复当时的具体 SDK 异常；不把推断写成已经证实的历史根因。

旧流程确实存在可独立复现的语义问题：Home 完成后等待全局事件空闲，再只读一次焦点窗口。全局事件空闲不能证明 Home 之后的新窗口已发布。隔离负对照使用相同的延后焦点 fixture，原 R5 源码在 Home 一次后失败、未执行返回前台；R6 确认真实焦点后完成，Home 和返回前台各一次。这是源码级对照，不代替设备验收。

## 本次读取的官方实现

远端 [OpenHarmony arkxtest](https://github.com/openharmony/testfwk_arkxtest) HEAD 为 `f59296c77aac5037a9335c317af58de3a0c22ecb`。已取回该提交的 [`system_ui_controller.cpp`](https://github.com/openharmony/testfwk_arkxtest/blob/f59296c77aac5037a9335c317af58de3a0c22ecb/uitest/server/system_ui_controller.cpp)，选读 `UiEventMonitor::WaitEventIdle`、`SysUiController::WaitForUiSteady`；原工作副本 `a9a8b470` 未切换。

`WaitEventIdle` 比较当前时间与最近一次事件时间，可能根据此前的空闲直接返回。SDK 的 waitForIdle 表达全局 UI 空闲，不包含“目标应用已经退到后台”的合同。这里只阅读了上述函数和本机 SDK 声明，未运行上游作性能比较。

## R6 的统一实现

在原生执行器的 `AbilityFocus.ets` 集中处理生命周期后的实际焦点条件：

- 前台：复用目标 bundle 与 focused 的组合查询，沿用原五秒期限。
- 后台：Home 只派发一次；在原三秒期限内读取实际 focused 窗口，确认有效 bundle 已不是目标 App，并核对该窗口仍 focused。
- 每次 SDK 读取前后检查当前会话；缺少条件时才作最多 50ms 的只读条件等待，不重发 Home、aa start 或其他输入。
- 时限外才返回的 SDK 读取不能确认成功，仍等待它实际结束；会话停止不能继续后续输入。
- 结果区分已确认、条件未变、读取失败及会话停止。最终 SDK 读取失败保留诊断一次，避免重复日志。Home 已完成而确认失败仍为部分失败。

删除产品接口和两种 Harmony SDK 适配中的 waitForIdle。没有保留 R5 执行分支、Demo 控件或设备型号判断，也未修改用例、断言、重试或期限。新条件只判断生命周期是否完成，不把所有操作改成固定等待或反复整树采集。

## 已验证与仍待验证

R6 源码 `1749816ccd09934f183e116210cbcf364a3923c0c3bcac2ec6c8fbdd32c8ee3f`：Harmony 174 项 Node 检查、两种 bridge ABI 校验、模拟器 default/ohosTest 构建及使用现有签名的真机 default/ohosTest 构建通过。全仓本地检查 `.checks/verification/run-s5wvgz8_/results.json` 的 17 项全部通过，源码前后一致。CLI、Engine、MCP 来源、Studio 均已换装，实际同一 Engine 的六个原生接入已建立；当前 Codex 缓存连接未宣称刷新，独立新 MCP 连接已验证复用共享 Engine。

原鸿蒙 API26 真机的相同后台切回用例连续 10/10、原 API23 模拟器 1/1 通过；每次都是新 Run、index=0、重试零，原断言不变。随后原24条定义的矩阵中，两台Harmony与Android模拟器、iOS模拟器、iPhone均各22/22首次通过；vivo在同轮USB中断，整体未决，其后另一次完整22/22通过。不得拼接成一次六设备全部通过。详细阶段与资源观察见 [R6运行测量](2026-10-27-r6-runtime-measurements.md)。重复窗口与本机全仓检查和其他原生准备有重叠，不作严格性能归因。定向重复通过不能擦除 R5 历史失败，也不是任意 App 或长期稳定性证明。

本次证据目录为 `.checks/execution-reliability-20261027/harmony-focus-r6/`，相邻 sources.json 列出负对照、构建和运行入口。当前产品源码与已安装候选一致；本调研记录在冻结检查及打包之后补充，文档差异单独登记，不把新文档树身份冒称为候选身份。
