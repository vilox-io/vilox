# 移动自动化执行机制深读与 Vela 实现

日期：2026-10-03，America/Los_Angeles。承接上一轮 94 个候选的筛选，本轮沿用当前 Codex 执行器，继续读实现并修改 Vela，没有引入第三方运行框架或调用隐藏模型。源码快照、基准、交付记录在 `work/vela-efficiency-deep-dive-20261003/`。

## 目标与验收口径

要提高的是实际验证效率：已知路径在本地批次执行，重复目标尽量不用重新问模型，失败与未知派发结果不产生额外点击，证据采集有截止。保持 App/构建、冻结用例、Mock 和原生校验。不同框架的宣传速度不是可比基准，研究和移植不能替代同设备、同包、同用例的耗时记录。

本轮明确实现两个热点改进：优化 PNG 解码，并增加显式范围内的唯一精确视觉目标重定位；同时将已确认的无截止日志采集问题修正到安装技能的执行指导。

## 实际读到的机制

| 项目与固定提交 | 本轮读过的实现 | Vela 的吸收与判断 |
| --- | --- | --- |
| [Airtest d729c63](https://github.com/AirtestProject/Airtest/tree/d729c631d2032521be1e2168a249a2a89d79af2a) | `airtest/core/cv.py`、`aircv/template_matching.py`。多策略模板识别；OpenCV 匹配后以阈值接收最优结果，也支持多匹配 | 吸收当前截图中重新找目标的机制。本轮独立实现局部精确匹配，必须唯一，不接受相似度最优猜测；不引入 OpenCV 或其安装链 |
| [MobiAgent 4ee7940](https://github.com/IPADS-SAI/MobiAgent/tree/4ee794021bb34a8de4d00c52ca8fa6f0065a45ff) | `agent_rr/action_cache/tree.py:target_elem_changed`、`action.py:UIElement.__eq__`。截取目标区域；不同尺寸可缩放，SSIM > 0.9 视为相似；其他分支比较内容 | 学习目标区域复用和减少再次规划。Vela 本轮仍要求同尺寸、逐像素一致，新的坐标来自当前截图；没有缓存用例通过结论 |
| [Droidrun 49085db](https://github.com/droidrun/droidrun/tree/49085db55461c2f95f132f52f0c22df6fdbed79b) | `mobilerun/macro/{replay,matcher}.py`。执行前比较状态，用 node Jaccard 和 package/activity 加权；不匹配时交给剩余流程，某些滑动还有固定 2 秒等待 | 保留受控本地重放，但不能把加权总分当成 App 身份证明。Vela 对设备、App、几何、旋转分别校验，不放宽目标保护来换取缓存命中 |
| [uiautomator2 657c5d7](https://github.com/openatx/uiautomator2/tree/657c5d791075945cc21e78e125b220461c8ae99c) | `uiautomator2/{core,__init__,_selector}.py`。常驻设备服务，ADB socket 上的 HTTP；目标等待在设备侧；截图通常为 JPEG/Pillow；RPC 通道异常可重启服务并再调用原 RPC | 常驻传输和本地条件等待值得保留。Vela 已有对应底座，不重复新增框架。无法确认变更操作结果时，不能照搬再次调用原 RPC 的恢复方式 |
| [FIRERPA/lamda a980a38](https://github.com/firerpa/lamda/tree/a980a38130ba00711311e509e3009301e8ff705a) | `lamda/client.py`。gRPC 二进制截图/局部截图、设备侧选择器与等待、独占锁和续租；客户端配置所有 RPC 的 UNAVAILABLE 重试策略 | 适合研究常驻执行、传输及资源所有权。本次只审查公开客户端，未取得服务端实现或验证实际性能；不会把通道重试配置视为未知动作可安全重发的证明 |
| [Detox d80a574](https://github.com/wix/Detox/tree/d80a57405142839dfe47ae95de6a191c42c3a7be) | `StabilizedIdlingResource.kt`、`NetworkIdlingResource.kt`、`BridgeIdlingResource.kt`、`UIModuleIdlingResource.kt` 和同步文档。通过 App 内部网络、JS Bridge/UI 活动与连续 idle 读数控制执行 | 借鉴对真实条件和连续稳定性的等待，不以固定 sleep 代替。React Native/Espresso 集成需要目标 App 内部配合，不适合直接替换当前原 APK 验收；页面稳定也不等于广告内容正确 |
| [agent-device 16e0757](https://github.com/callstackincubator/agent-device/tree/16e07572ab28227563fd76ab062cb375c4b7e1db) | 既有快照中的 `session-snapshot-freshness.ts`。将可比较的宽范围基线与操作后的新鲜性窗口区分，限制只读恢复预算 | 发布的局部树不能凭“没变”证明整个路由没变。Vela 已有近期树与增量输出，本轮保留原合同，不将它们重新计作新能力 |
| [maestro-runner d3f738f](https://github.com/devicelab-dev/maestro-runner/tree/d3f738f2a378ef72aba02a39db565d627f6be0df) | `pkg/driver/devicelab_ios_legacy/commands.go` 的截图 settle 与交互后缓存边界。截图变化等待在设备侧进行；该 best-effort wait 到期限后仍可继续 | 学习按变更操作更新缓存和本地截图比较。不能把 best-effort 等待结束当成加载成功证据；Vela 本轮修复视觉目标等待在截止后才返回匹配帧仍被接受的情况 |

Airtest、uiautomator2、FIRERPA/lamda 和 Detox 按固定 SHA 通过 GitHub API/原始文件获取；其他沿用已有固定源码快照并重读表中路径。没有运行上游安装器、自动化程序或模型接口，未宣称取得每个仓库的完整实现。代码许可决定直接复用的条件；有用机制可以按 Vela 合同独立研发，本轮生产代码均为独立实现，没有复制上游代码或加入依赖。

## 新实现的合同

### PNG 校验热点

`packages/device/src/pixels.ts` 原先每个像素字节都计算左、上、左上以及 Paeth 三项距离，即使该行实际采用 None/Sub/Up 滤波。现在先按每行的滤波类型分支：None 使用 Buffer 行拷贝；Sub/Up/Average 只计算所需预测；仅 Paeth 行计算其距离。

输入编码、尺寸/内存限制、解压长度、非法行滤波拒绝，以及原有局部逐像素一致判定均保留。没有通过缓存旧图或扩大相似度容忍来提速。RGB/RGBA、五种滤波、混合滤波、多 IDAT、边界坐标、截断/不支持/同字节非法图均有检查。

### 显式视觉目标重定位

`vela_remember_visual_target` 的 `target.searchRadiusPx` 默认为 0，保持固定位置。调用者明确给 1..256 像素才允许小范围搜索；它定义横纵两个方向的最大位移。

记录时要求该 97x97 区域完整在图内，并在给定范围内唯一。使用时先读取当前截图，独立检查原 App、尺寸和旋转，再找完整区域的唯一精确平移匹配。选择横向变化较多的参考行只用于加速候选发现；最终仍比较区域内每一行。重复匹配、内容变化、超出预算、未知编码均不能派发。

找到位置后使用该新观察 ID 和新坐标进入原 `tap_point` 执行链，保留原生重新截屏和目标像素校验。`visual_target_relocated` 保存参考/当前观察与新位置。视觉等待超过期限时即使帧匹配也不进入下一步。锚点仍不跨会话、设备、构建或恢复，也不能成为无人值守的已验证回放。默认视觉待审和所有业务检查不变。

这是对小位移的精确定位，不是 OCR、缩放匹配或一般视觉理解；目标区域有动画或内容改动仍需当前会话重新决定。

### 实际截图暴露的显示状态问题

首次模拟器验证在 `session_971e3343cbb043c9` 被已有保护阻断：截图没有明确旋转，锚点未记录、没有派发动作，cleanup complete。读取真实 WindowManager 输出后确认，只有一个当前显示，但旧正则把配置和历史 TaskSnapshot 内的旋转也计入，产生五个候选。

`packages/device/src/index.ts` 改为读取当前 DisplayRotation 自有行中的 `mRotation=`；不再把历史对象的内嵌值当成当前显示状态。仍要求单一几何与单一当前旋转，缺失、重复或多显示状态继续保持未知。补充真实格式的数字/枚举旋转及缺失/歧义测试，不设默认旋转，也不取消保护。

## 实测与检查

读取本地保留的 18 张真实手机 PNG，全部为 1080x2400。相同帧和相邻帧两组各有 90 次计时，交替运行新旧实现以减小顺序影响。所有结果均与保存的旧实现一致。

| PNG 目标校验 CPU 时间 | 旧 p50 / p95 | 新 p50 / p95 | p50 降低 |
| --- | --- | --- | --- |
| 相同 PNG | 30.86 / 37.16 ms | 22.10 / 30.89 ms | 28.4% |
| 相邻 PNG | 61.24 / 78.39 ms | 43.78 / 64.87 ms | 28.5% |

这是当前电脑上对真实截图的 CPU 对照，不能把它称为手机总耗时减少 28% 或优于所有框架。可复跑脚本 `scripts/bench-visual-guard.mjs`；输入清单、图片哈希和逐样本时间在 `visual-samples.json`、`visual-guard-benchmark.json`。

本轮针对性检查 56 项通过；最终完整源码回归 **712 项：710 通过、2 跳过、0 失败**，以文件并发数 4 执行；桌面验收 **9 项通过**。增加旋转 fixture 后的首轮失败记录保留：新 fixture 未处理驱动退出时的 forward 列表读取，已修复；另一个既有进程启动时限测试在高并发负载下未启动 fixture，单独复查与限制文件并发的完整运行均通过，未修改其时限或省略检查。

移动目标的实际派发链先用独立图像 fixture 验证：默认固定模式阻断位移，明确范围的模式发送新位置，重复/错误/越界/上下文变化均不发送；过时匹配帧不能开启下一次点击。

最终 `ac14b21040ed4283227e57cda7c890ae949dc5c01baeac4fd763e1ea760dc559` 在统一 CLI/共享 `~/.vela` 服务中读回。Android 模拟器 `emulator-5560` 的 `session_dfc707eb754f46e4` 实际从当前截图记录 32px 搜索范围目标，并在新的截图中完成只读匹配等待；该 batch 的 CLI 调用耗时 413.83 ms。没有点击或宣称移动目标的真机验收，owned run cleanup complete。MCP 57/66 工具目录均读回新的参数，关闭附着客户端未终止共享服务。具体记录见 `live-visual-search-check.json` 和 `final-mcp-check.json`。

## 比代码热点更大的执行问题

本轮读取 cmp comment 的实际记录，发现一次前台 `adb logcat -T 1` 没有停止条件，直到 637,982 ms 后才被中断。这是单条命令阻塞超过十分钟，不能归因于 PNG 或模型。已将“日志通过有 timeout、时长和字节预算的 Vela snapshot/follow API 采集”写入安装技能指导，并告知该会话。

近期已保存运行的基础耗时见 `recent-run-timings.json`。它们是不同用例的现状排查，不能作新旧性能 A/B。设备观察、动作执行与步骤耗时分别统计；观察到动作意图的间隔包含主机会话、工具和决定时间，不能全部认作模型推理时间。

要进一步减少完整验证耗时，应将已知导航/目标复用/取证合入一段本地 batch，在分支变化、需要新目标或检查失败时才返回会话。精确重定位能在目标小位移的已知段内避免再次截图、问模型、再派发的回合；其端到端收益必须在相同用例上另行量化，不能从 fixture 次数外推百分比。

本轮保持原 APK、Mock、原始失败和视觉待审记录。新功能、CPU基准、模拟器基础验证及 CMP 业务验收在回执中分别记录。

## 共享服务切换的实际影响

切换前检查了存储中的运行状态，并协调 cmp comment 暂停，但最终版本切换仍中断了店铺用例 `session_570118b69d604b73`。原记录保留为 cancelled / blocked，错误为“应用退出，运行被中断”，cleanup complete。状态读取不能视为覆盖进行中启动请求的原子空闲保证；确切时序和原因尚未诊断。

cmp comment 已确认使用最终 `ac14b210…` 版本，重跑 `session_b0ae752df38b42a4` 已 completed，cleanup complete，正式 verdict 仍为 inconclusive。该会话继续剩余场景，不能把此次重跑称为业务通过。上述中断、清理及重跑的最小状态证据记录在 `shared-service-promotion-impact.json`；本轮不再重启或切换共享服务。
