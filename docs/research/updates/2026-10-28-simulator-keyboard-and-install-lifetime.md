# 原模拟器键盘与安装期限复核

本轮沿用原工作区和三台原模拟器；iPhone、Android 真机由用户使用，没有操作这些真机。电脑端已换装 R12，后续 Harmony 修正需重新打包换装，不能冒充 R12 已包含。

## iOS：焦点、输入成功和软键盘可见是不同事实

R12 原生／Hybrid 首轮 18 条注册、16 条适用：15 条通过，唯一失败是「输入按键和 Locator 读取」中的 `keyboardVisible === true`。同一用例的完整输入、退格、回读、焦点、几何、截图与清空检查都通过，三个 Hybrid 用例也通过。不能把焦点或输入成功直接当成键盘可见。

最新上游 [appium/appium-ios](https://github.com/appium/appium-ios/tree/a41e1a5c4b0b4419a75b7cfb45f20b2f2f81293c) 的 [模拟器说明](https://github.com/appium/appium-ios/blob/a41e1a5c4b0b4419a75b7cfb45f20b2f2f81293c/packages/simulator/README.md#hardware-keyboard) 与 [设置实现](https://github.com/appium/appium-ios/blob/a41e1a5c4b0b4419a75b7cfb45f20b2f2f81293c/packages/simulator/lib/extensions/settings.ts#L393) 确认，Xcode 27 使用 Device Hub，硬件键盘模拟设置属于宿主全局偏好，不支持不同模拟器同时设置相反值。旧的 Simulator.app 路径和偏好位置不能直接套用；旧独立上游仓库也已迁入此 monorepo。

实际打开本机 Device Hub 的原 iOS 模拟器窗口，经「Device → Keyboard → Simulate Hardware Keyboard」切换后，原样失败用例通过；再切换一次的负对照仍仅键盘可见检查失败。随后恢复通过时的设置，原失败项连续3/3通过，原生／Hybrid完整回归再连续两轮32/32适用执行、98项检查通过，160次输入全部确定完成；必需关闭证明已逐项复核。没有改断言、时限、执行器读取逻辑或引入 Demo 特判；具体复测完成状态以收据为准。设置文件受 macOS 容器访问保护，本轮没有绕过权限直接读写，操作通过 Device Hub 界面完成。

证据位于 `.checks/execution-reliability-20261027/native-readiness-probes/` 下的 `r12-original-native-hybrid-r1`、`r12-ios-keyboard-toggle-r1`、`r12-ios-keyboard-negative-control` 和 `r12-ios-keyboard-restored`。上游提交与实际选读源码保存在 `r12-worker-recovery/ios-keyboard-environment/`。

## Harmony：安装期限应由操作所有者确定

原 API23 模拟器已在清理授权范围内的废弃构建缓存后启动，没有新增实例、下载镜像或清空数据。当前执行器成功接入；独立 Demo 安装却在开始准备时返回 `HARMONY_INSTALL_SOURCE_DEADLINE_INVALID`。

完整调用链发现，Authority 的安装期限为 15 分钟，传给 Harmony 安装计划后，适配层又以 600 秒上限拒绝。原准备流程给 5 分钟，因此既有短期限单测和准备接入无法覆盖这个冲突。真实请求暴露了测试条件偏离产品入口的问题。

修正在 Harmony 安装责任层删除重复的上限判断，继续拒绝已过期计划，继续使用所有者的同一绝对期限约束命令、安装记录与结束。没有增加期限、重试或并行安装路径。回归检查改为使用管理入口实际的 15 分钟期限，仍核对只执行一次官方安装命令、原始证据先于清理落盘，以及清理失败不能当作成功。修改前复现同一错误；修改后定向 race、整个 Harmony 适配包 race（126.392 秒）与 vet 通过。

第一次安装的未知记录保留。实际读取原模拟器的唯一安装源目录，确认仅有 `claim/retired`，尚无 job、prepared、ready 或安装阶段记录；此前恢复确实封闭了原入口，却仍返回 ROOT_NOT_CREATED，未形成可消费的关闭证明。

源码补齐未准备安装源的完整收尾：读回同一目录的退休记录、所有者与入口状态，确认未创建可派发安装的执行源后发布 `retired_before_effect`；不伪造 job／ready／done 或安装结果。若封闭回执丢失，新的显式清理先读取原源的真实关闭证据，再以新的清理记录收尾，不重放或改写前一次恢复。安装结果与本地材料清理仍分开落盘。定向检查覆盖封闭确认丢失、所有者改变、已启动执行源、未知记录保留，以及只读规划不得派发命令；Harmony、providers、appsource、authority 四个模块的完整 race／vet 已通过；随后新增直接执行实际 shell 检查语句的正负对照，用于拒绝已有派发／就绪记录却误判未开始的情况，定向 race 通过。最终 Harmony 整包复查和产品换装继续进行。

用户已明确授权释放并继续新安装。换装修正版、实际恢复／新安装与原用例回归仍须逐项验收，不能只用单测宣布完成。

## 仍然适用的边界

Android 同源 R12 原生／Hybrid 已连续两轮 32/32 适用执行、98 项检查通过。这不包括另六条业务／网络定义，也不作为真机验收或长期稳定性证明。iOS 动态遮挡导致系统命中事实不可靠的独立反例仍未解决，不能归入这次键盘配置问题。

进程采样含模拟器启动、缓存清理与部分本地检查的重叠窗口，只能报告该窗口内 Engine 的实际 CPU／RSS，不能据此宣称独立设备性能提升或对上游的优势。

## R13 实际换装发现的遗漏与后续修正

R13 已同源换装 CLI／MCP／Engine／Studio，并沿用原 Store。正式恢复取得原封闭入口证据后，将 `app_f9e7d2f…` 解析为 `not_dispatched` 并释放占用，原未知结果未改写。新安装在设备端 start 阶段再次被拒绝；原始命令输出 `SOURCE_DEADLINE_INVALID`，其余准备步骤已有回执，尚未派发 BMS 安装。

前一轮只删除 Go 层600秒限制，遗漏嵌入 shell 中同一限制，属于实现和验证覆盖缺口。新增测试直接执行嵌入脚本 start 分支，以工具替身只记录启动参数：修复前900秒场景实际失败，修复后原900秒和1秒期限传给启动器，0秒和过期期限仍拒绝。它不是设备验收。

同一状态机补齐 prepared 已持久化、start 失败、ready 未产生的原安装收尾。只有原退休决定已封闭入口、原目录／claim 匹配、实际没有 ready／worker-owner／阶段输入，才提供 `before-ready` 证明。不能把本地命令结束或未取得 ready 单独当作关闭证明；不伪造执行源PID、done或安装成功。待恢复任务的脚本身份从原 job 和绑定读取，绝不用新 Engine 的嵌入脚本替换原执行源。这是同一安装源在重启／换包后的生命周期，不增加第二套业务协议。

R14 定向竞态检查已通过；完整相关模块检查、实际清理、新安装和原模拟器用例验收仍待完成。原始新失败记录保留在 `r13-deployment/harmony-demo-install.json`，实际五条命令及输出保留在原 app-source 日志，新增脚本复现与检查位于 `r13-worker-recovery/`。
