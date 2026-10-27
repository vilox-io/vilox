# Vilox 执行底座收尾状态

更新时间：2026-10-27（本机时间）。分支 `perf/execution-pipeline`，验收起始提交 `0120ca13e402f389709e0a904d6011319a7e20a6`。收尾快照提交以该分支 Git 记录为准；未推送远程。产品 1.1.1，协议 2.0.0。

## 当前结论

最终候选源码 `09eab9560a7d2f34444af589879fdd8eee7300beac1160ad3145b2f77631d740` 已构建、开发签名并安装。CLI、插件、唯一 canonical Studio 和共享 Engine 来自同一候选，原工作区及历史记录保留。Android 真机按用户最新指令使用 vivo X80，未再向 ANA 派发测试；三台模拟器沿用原实例。

原 24 条注册用例已在六台设备上连续完整执行两轮。每轮每台 22 条适用用例，两轮 **264/264 次执行、840 项检查通过**，另外每轮 12 项明确按平台跳过。普通失败不会取消剩余用例。本轮没有失败或未知输入，也没有新增用例尝试；1602 次原生输入完成，另有 4 次 SDK 明确确认的动作前目标变化拒绝，原记录保留。两轮 1764 项必需尝试资源、12 个父网络会话全部经正式接口关闭。此前 vivo 三条原 Hybrid 用例还连续三轮通过，共 9 次重点执行。

两轮完整运行分别为：

- `run_e614c97a4fd64cdf68aec212bb555664`
- `run_f9b00a0aae9a4219f3e527ed47341ca0`

**本轮执行底座优化、六设备重复验收和最终全仓源码检查均已通过。** 当前 17 项检查的[完整收据](../.checks/verification/run-782uue3c/results.json)确认检查前后源码一致；主线程已复核受影响合同、实际安装及运行证据。当前状态见 `.checks/execution-pipeline-20261025/CURRENT.json`。AI 模型真实服务验收依用户决定后置，不包含在本轮设备通过结论中。

## 实施边界与根因修正

- 一个 Go Engine 持有设备执行通道、运行状态、网络和证据。CLI、stdio MCP、Studio 使用同一运行事实；当前实际确认一个 canonical Studio、一个共享 Engine。作者进程按活动设备创建，两轮峰值均为 6 个；完成后不遗留本轮作者进程。
- 原生树与属性读取由选择器依赖和调用用途规划字段，保留必需的结构事实；不是无条件整树截图，也没有宣称所有平台都已实现原生单节点查询。本轮修正没有 Demo 包名、控件 ID、预期值或业务 App 特判。
- iOS 作者 RPC 继承原用例绝对 deadline。XCTest 主队列实际执行时准入，未退出的读不会与后续输入重叠；不扩大原 3 分钟用例和 30 秒动作期限。只读文本属性不额外索取无关可见性及全文信息。
- Android 保留窗口、焦点和真实内容变化的采集失效规则；仅光标选区变化不误伤内容快照。滚动定位在目标被横向窗口裁剪时先重新采集，不猜测错误方向，也不增加滑动次数。
- Harmony 键盘读取与原生读取共用原调用期限；保留 API 23 与 API 26 的平台适配，不引入另一套业务控制路径。
- WebView 只保留 Engine 发布后的单一时效；渲染端仍同步核对真实 document/root、同一唯一节点、当前可编辑状态及遮挡。Android 将 ps/stat/status/unix/fd 五次只读 ADB 往返合为一次有界分帧读取，保持原硬件、前台及进程归属核对。
- ADB 转发监听属于电脑 ADB server，不能用已消失的设备 transport 阻塞“转发已不存在”的清单证明；只有删除仍存在的转发时，才验证原 transport。新 Engine 取得宿主独占锁并撤销旧作者后，核对遗留转发，再关闭旧宿主的本地 WebView 来源。该修正已通过真实旧记录恢复和 vivo 连续验收，不重启手机、不重放输入、不改写封存的失败报告。
- Store 移除正常启动时重复扫描历史、重建已维护索引和校验整库的工作；索引随原文档事务维护。历史同一数据库副本的打开阶段从两次 17.17/16.35 秒降为 3.80/5.11 毫秒；这不是整机启动时间。

## 按设备的实测

下表执行结果合计两轮，阶段列为首轮 P50，单位毫秒。原生 RPC 包含 SDK 与传输往返；操作混合输入、手势及生命周期，不能解释为纯点击耗时。嵌套阶段不可相加。

| 设备 | 两轮结果 | 候选读取 | 完整观察 | 原生操作 | Engine 选择器 |
| --- | ---: | ---: | ---: | ---: | ---: |
| Android 原模拟器 emulator-5584 | 44/44 | 22.50 | 12.63 | 63.91 | 0.06 |
| vivo X80 真机 | 44/44 | 74.86 | 65.20 | 367.80 | 0.06 |
| iOS 27 原模拟器 | 44/44 | 328.15 | 482.83 | 1029.85 | 0.13 |
| iPhone 12 真机 | 44/44 | 665.17 | 1061.85 | 1045.37 | 0.13 |
| Harmony API 23 原模拟器 | 44/44 | 70.43 | 58.27 | 694.83 | 0.04 |
| Harmony API 26 真机 ALN-AL80 | 44/44 | 360.63 | 335.90 | 737.42 | 0.05 |

Engine 的原生队列阶段处于微秒量级。模拟器原生分阶段日志还显示：iOS 可见性读取 P50 约 252 ms、命中点读取约 145 ms；Harmony SDK 点击约 116 ms、文字输入约 1959 ms。具体数值和计数见 `forward-recovery2-six-full-{ios,harmony}-sdk-timings.json`；这些为模拟器的 SDK 日志，不冒充真机内部耗时。

目前主要时间在平台 SDK 调用、采集与传输，不能靠放宽断言、缓存旧目标或改超时制造提速。保留共享 Engine 和每设备执行通道；后续优化应以新阶段证据为依据。本轮不宣称已达到性能极限。

## CPU、内存与并发

| 运行 | 全程秒数 | Engine CPU 秒 | 平均单核 CPU | 采样峰值 CPU | RSS 峰值 MiB | 采样次数 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 第1轮 | 567.68 | 142.92 | 25.12% | 111.36% | 186.64 | 539 |
| 第2轮 | 561.85 | 146.60 | 26.02% | 95.30% | 189.47 | 535 |

100% 表示一个逻辑核。Engine 为六台共享，CPU 不按设备均分；模拟器整机、作者进程与原生 Runner 的开销分别采样。两轮采样均覆盖创建及封存，没有源码测试或打包重叠。它证明本轮负载与重复运行结果，不是数小时内存泄漏证明，也不把以前失败的六台轮次当作等量工作 A/B。

早期同模拟器替代方案已独立核对：四份实际运行收据使用同一定义、相同三台模拟器及测试 ID，每轮 9 次执行、60 项检查通过，无未知输入。两轮平均累计设备时间：iOS 120.64→108.29 秒、Harmony 75.49→68.36 秒、Android 55.20→56.68 秒；Engine CPU 12.76→14.30 秒。该实验保留墙钟收益和 CPU 代价，不把不同 Harmony 实例或不同候选的绝对数字当严格 A/B。

## 交付检查与限制

最终全仓检查在两轮设备性能采样和父网络关闭之后启动，17 项全部通过，源码始终为 `09eab956…`：全 Go 模块完整 vet/race、Worker、Desktop、Rust、打包、契约、原生会话与读取生命周期、主机二进制开发签名、UDS 贯通和并发取消检查。该检查脚本不派发真机输入，也没有再次编译原生包；原生实际安装产物的验收由上述两轮六设备记录单独证明，不借用旧候选全仓结果。

新安装的 stdio MCP 已实际验证 17 个 bootstrap 工具、显式工作区选择、当前完整运行的状态读取及正常 EOF；EOF 后同一个 Engine 继续 ready。当前 Codex 已打开的旧连接没有冒称自动刷新。canonical Studio 已实际显示本轮六台矩阵、设备名称与通过结果。

真实 AI 模型服务、额外业务 App 验收依用户决定后置。Harmony 定时后台切回仍明确限于 singleton；未使用会新建实例的替代调用、未验证私有 ABI 或系统权限来冒充恢复。同一模拟器的硬件键盘配置曾影响 iOS 观察，已通过 DeviceHub 的官方开关核对；没有在产品中保留无效的键盘最小化实验。

历史未知输入、失败尝试、报告和已退役设备记录仍保留。此次通过不会覆盖它们，也未直接修改数据库释放设备。后续其他 App 或系统版本仍应各自验收。

## 证据入口

- `.checks/execution-pipeline-20261025/CURRENT.json` 与 `GOAL-REQUIREMENTS.json`：当前状态和任务要求。
- `forward-recovery2-six-{full,repeat}-{details,verification,performance,stage-metrics}.json`：两轮结果、逐设备阶段及采样。
- `forward-recovery2-six-{full,repeat}-network-closure.json`、`forward-recovery2-post-full-devices.json`：父网络关闭、六台无 hold/活动输入/隔离状态。
- `forward-recovery2-runtime/build-receipt.json`、`forward-recovery2-studio/build-receipt.json`、`forward-recovery2-{plugin,cli,studio}-install.json`：源码、开发签名、构建、实际安装。
- `forward-recovery2-fresh-mcp-verification.json`：真实新 stdio MCP 会话及原 Engine 复用。
- `forward-recovery2-parent-final-review.json`、`forward-recovery2-final-checks.json`：主线程最终合同与交付复核、当前源码 17 项检查；`forward-recovery2-final-studio-ui.json`：实际 Studio 封存报告显示。
- [上游执行流程与取舍](research/updates/2026-10-25-execution-pipeline-comparison.md)、[原生失败根因](research/updates/2026-10-26-native-failure-root-causes.md)。调研为固定版本、关键流程的深入选读，不宣称覆盖全市场或复现宣传准确率。

此前滚动状态说明完整保存在 `.checks/execution-pipeline-20261025/REFACTOR-STATUS-before-final-09eab956.md`；旧运行的原始收据也保留。
