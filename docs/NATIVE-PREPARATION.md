# 设备准备、执行会话与证据

当前协议为 `2.0.0`。恢复设计见 [设备恢复重审](DEVICE-RECOVERY-REVIEW-20261024.md)，实施与验收结果见 [进度清单](REFACTOR-STATUS.md)。以下描述当前合同；本地测试、构建和实际设备验收分别记录，不引用旧候选成绩验收新源码。

## 准备与设备身份

稳定 DeviceID、当前调试载体和执行 sessionId 分开。USB 重插、ADB transport_id 或 HDC connectKey 改变不等于换设备；普通断线不要求手机重启，也不以 guest boot_id 可读为准入条件。使用原官方模拟器实例，不新建或抹除实例代替修复。

主流程为连接设备→必要准备→观察或运行→停止/重建执行会话→报告。已有健康执行器直接复用，安装、启动和连接是不同步骤，不能每条用例都重复安装。连接 hello 只检查设备、协议、会话和能力，不因手机停在桌面就重装；App 范围、控件树、截图和可操作性在实际读取/输入时检查。

显式指定执行器构建时，平台适配器核对完整产物身份后再决定是否复用。APK/HAP 按单文件识别；iOS 的 xctestrun 只是描述文件，还须比较它实际引用的 Runner、XCTest 和 App 产物集合。描述文件字节相同不代表执行器相同。未指定新构建时复用现有健康连接，不在观察或每次操作中重新扫描安装包。候选引用的文件缺失或不可读应保留原始预检错误，不能将其当作可复用的旧构建。

preparation 持久记录产物、宿主启动器、转发、执行源及临时文件的归属。状态区分 failed（实际平台终态失败）和 unknown（原事务结果无法确认）；后续检查失败不能抹掉已取得的独立安装回执。清理失败准备不重做安装，不修改原历史。

系统调试授权、开发者模式、签名和 HTTPS 抓包 CA 仍按平台要求保留。无自有设备 mTLS、Keychain 连接凭据、一次性配对票据或独立状态心跳。

## 普通 App 管理与断开连接

设备被电脑发现、界面执行器已接入、测试正在占用设备，是三个独立状态。普通 App 清单和安装通过平台管理接口执行，不需要创建测试工作区、接入界面执行器或先手动断开健康的空闲执行连接。正在运行的测试、手工控制或尚未结束的安装事务仍拥有设备；新操作应显示具体占用，不能暗中中断原任务。

Studio 的“断开执行连接”用于主动结束本次执行器接入，关闭明确归属的启动器、连接和临时配置，保留历史操作和测试结果。它不拔除 USB、不卸载被测 App，也不是普通安装的必要前置步骤。活动输入或控制占用期间禁止直接断开。

恢复准备中的 `KeepFenced` 是替换会话发布前的准入策略。恢复会话已发布后，以同一 `CandidateDevice` 记录中的实际发布状态及当前占用为准；资源全部确实关闭且没有 hold 或活动输入时，应撤销该接入的设备绑定。不能仅凭当初的准备策略永久保留隔离，也不能据此把原未知操作改成成功。此结论同样适用于 Engine 重启后的状态收尾。

安装回执丢失与执行器接入关闭分别处理。当前 App 清单能证明某个版本现已安装，不能单独证明原安装事务成功或结束；断开 UI 执行器不能替代原安装结果。需要保留原安装请求和诊断，不自动重发安装、清除数据或重启手机。

普通 App 操作另有明确的人工选择：`vilox device app release-unknown --operation-id ID`，Studio 中为“人工释放占用…”。它只接受结果未知、本地执行源及全部子进程均已结束、没有独立平台事务或安装生产者的原操作；仍活动的执行源和可检查的平台事务不能通过此入口释放。此操作不暴露为 MCP 自动化工具，必须由人确认。

引擎先保存独立的 `app_release_decision`，包含实际操作者和原操作完整快照，再关闭原源的准入门，最后原子释放设备、hold 和资源占用。源日志、原错误和 unknown 状态不变，当前处理状态为 `manually_released`；它不是执行回执，不证明远端操作成功、失败或停止。中途失败保留原占用，重复查询或恢复这次人工请求不会重复安装。原生 UI 输入和测试会话的恢复规则不受此人工 App 管理入口影响。

释放成功时，该人工命令退出码为 0，表示占用已释放；普通 reconcile 仍对原未知效果返回退出码 2。引擎关闭待处理期间允许此资源释放入口，但不允许借此派发新的安装。

iOS 真机安装沿用已准入操作的绝对期限，不另设适配层安装上限，也不重新计算一轮完整期限。命令返回失败时保留原始 `CommandError`，区分期限耗尽、取消及平台失败；它们都不能被当作成功或动作前拒绝。普通安装、测试中的安装和重新安装共用此路径。

成功依据是本次 `devicectl.device.install.app` 原生命令的完整成功结果，核对其 CoreDevice 身份和 `installedApplications` 中的目标包名。成功后不再附加全量 App 清单查询，避免将另一条只读查询的失败变成本次安装未知。模拟器继续使用 simctl 安装及本机可执行文件读回，不把模拟器检查冒充真机安装验收。

## 执行协议与停止

原生端点只有 `/v2/hello`、`/v2/session/open`、`/v2/session/status`、`/v2/session/stop`、`/v2/observe`、`/v2/candidate`、`/v2/app-context`、`/v2/execute`。没有旧端点别名、逐动作持久结果库、result/ack/fence/journal 或整机恢复入口。

变更请求包含 requestId、sessionId 和十进制递增 sequence；回复关联原请求，状态为 completed/failed/rejected/interrupted。sequence 仅在当前执行器内存中保留高水位，不是结果查询或跨重启恢复账本。错误会话的拒绝回显请求的 sessionId，hello 才报告实际会话。

每台执行器只有一个真实 SDK 工作槽，读取和输入都受其准入约束。status/stop 使用独立控制通道；stop 关闭准入并等待实际调用及资源收尾完成，不在 UI 队列后面等待。SDK 完成不明或触点/按键清理失败时返回 restart_required，Engine 只重建明确归属的执行器。停止 ACK 不代表调用已结束，丢响应不代表未执行。

Go 区分实际连接写入前失败和请求写出后丢响应。变更 RPC 从不自动重发；无效 HTTP/JSON/schema/超大响应是确定协议失败，不能用启动轮询掩盖。纯读取可在原预算内重接同一会话并重新读取，不能延长时限或无限等待。

## 读取、采集与 WebView

一次观察保留树、截图、App 和视口的一致关系。原生确认捕获期间变化时返回 `NATIVE_OBSERVATION_CAPTURE_CHANGED`，Engine 丢弃不一致 capture，在原预算和有界次数内重取；无效数据、缺失能力或身份冲突不按画面变化重试。稳定定位和显式断言等待是只读过程，不补发输入。

connection-bound 读取声明 `X-Vilox-Read-Lifetime: connection`。客户端关闭后，排队读取失效；已经进入不可取消的同步 SDK 读取仍保留工作槽直到真实返回，再丢弃响应。普通 HTTP half-close 不等于取消；重复或未知声明拒绝。这项规则不适用于已准入的变更调用。

app-context 是同一原生会话上的轻量前台读取，不重复整树/截图，也不授予输入权限。WebView 的进程/socket/Inspector 归属、DOM 捕获与输入仍独立核对。DevTools 指被测 App WebView 的调试接口，不要求另装 Chrome DevTools；App 自身必须允许相应调试能力。

nodeId 与图片坐标仅在原 capture/session 内有效。语义定位跨观察重新解析唯一目标，不能复用旧节点或自动切换候选。原生执行器检查当前前台和视口；未知属性不当作已知 true/false。实际 SDK 完成与业务值断言分开，受保护字段不能用系统掩码声称明文相等。

## 平台实现

| 平台 | 连接、执行和关闭 |
| --- | --- |
| Android 真机/模拟器 | 解析同硬件/AVD 的当前 ADB transport，直接打开设备 TCP 服务流；UiAutomation 单槽，使用当前原生语义能力；执行期间前台服务显示“Vilox Mobile · 工作中”。关闭本项目 instrumentation/服务，不重启全局 ADB。 |
| iOS 模拟器 | 原 CoreSimulator UUID、本机监听和受管 XCTest Runner；支持普通 HTTP 消息边界与独立控制；关闭原 xcodebuild 后按当前 bundle/container/job 查询本项目 Runner。 |
| iOS 真机 | 官方已配对 CoreDevice 路由，显式真实地址监听，支持 IPv6；在启动计划中固定 Runner bundle/executable，失败 hello 也能按原归属关闭当前 Runner，不依赖保存的旧 PID。 |
| Harmony 真机/模拟器 | 官方 HDC + 自己的 fport；API26 公开 UiTest 与 API22/23 extension 各自实现同一会话合同，由真实 SDK 能力选择，不是旧协议兼容。自己的转发缺失且无冲突时重建后核对当前 hello；不清理其他工具映射。 |

平台后端失败不自动换另一实现。API22/23/26、真机/模拟器分别验收，编译 SDK 版本不等于被测 App 的最低版本。Xcode27 框架本身的最低系统要求仍须运行验证；构建成功不承诺 iOS15/16 可用。

## 恢复与资源边界

`device.resetExecution` 先停止并等待当前作者/原生工作，结束旧会话，必要时仅替换本项目执行器，再开放新会话。prepare 关闭只处理原 owner 的启动器、转发、文件和执行源；当前不存在、端口拒绝或官方 isRunning=false 都不单独证明全部资源已结束。不能杀同包的未知外部进程或用旧 PID 命中其他进程。

自动化只按声明的 recovery 策略恢复完整 case。原 attempt 保留 interrupted；运行 fixture/beforeEach/reset 后创建新 attempt，从 case 开头执行。未声明可重建基线的业务用例不静默重跑。手工输入和探索不补发最后动作，录制草稿保留。关闭一个设备不等待其他设备整轮完成。

独立 App 安装/卸载依赖真实平台事务和工具回执，不是原生动作账本。独立抓包/手工 Mock 不随 UI 断线清空；case 网络状态由自己的 attempt 初始化和关闭。只有明确要求网络时才准备代理和 CA；纯 UI 自动化不受未配置代理阻塞。结束时不接管已有 8899 等服务。

旧执行格式不迁移。正式换包须保存旧状态/证据、关闭旧拥有源，再创建新格式并重建同一测试工作区，禁止直接改数据库清占用。发送前断线、执行中断线、响应丢失、执行器退出、Engine 重启、多设备隔离和性能必须在最终同源安装包上验证；目前状态以进度清单为准。

## 用例与验收

失败复跑使用 `config.run.testIds` 指定原 manifest 中非空、无重复的 ID。Engine 保留原作者包、断言和平台筛选，仅缩小执行矩阵；不修改期待结果让测试通过。定向失败组通过后再跑完整集合。

固定验收使用原 Vilox Demo。目标为三端模拟器加 Android/Harmony 真机，同一工作区、同一用例定义并发执行；iOS 真机和实际模型验收按用户决定后置。每轮记录具体源码/包、适用/跳过、失败原因、单步/用例延迟、活动阶段 CPU/RSS 和连接/进程数量。测试替身、编译、旧包或含空闲采样都不能替代当前设备成绩。

### Harmony installation receipts

Installation uses the official host `hdc install -r` command. The existing
source owns one atomic dispatch decision and reserves each command once before
it starts. Its exact stdout, stderr and exit status are transferred to that
phase's capture and checked against its original intent. No embedded native
installer or second daemon is used. BMS text plus the complete HDC `AppMod finish`
receipt identifies success; exit zero alone does not. Interrupted commands remain
unknown and cannot be submitted again under the same reservation. Original host
stdout, stderr and command diagnostics are durably saved beside the owner’s
frozen artifact before any subsequent identity check or device transfer. This
retains the original evidence even when that later step fails; it does not turn
an interrupted command into a completed installation.

The former remote `bm` invocation with stdout redirected into a file lost output
on system builds which quick-exit without flushing. The official HDC channel has
been checked on the test simulator. Host installation, preparation and native
installation share this command path; callbacks still require their own current
device receipts. A reinstall cannot issue its install phase before the original
uninstall capture is accepted.

Before reservation, identity, artifact and deadline failures leave the system
command undispatched. The source records `not_dispatched` only by winning the
same exclusive command gate as dispatch. It records no fabricated tool output or
exit code. A reinstall whose uninstall completed but whose install never began
therefore ends as a known failure; a phase that already reserved dispatch remains
unknown without its original complete result. Plain BMS success text without the
exact HDC artifact path and completion frame is not accepted.

Complete, exact HDC refusal frames for version downgrade (`9568263`), missing
signature files (`9568320`) and inconsistent signatures (`9568332`) are terminal
installation failures. Their
original bytes and source completion are retained; unrelated errors, truncated
frames, different artifact paths and BMS wait timeouts remain unconfirmed.
Simulator and physical package selection is explicit: this Harmony simulator
uses the unsigned Mobile/Runner artifacts, while ALN-AL80 uses the verified
matching developer signatures. A package-selection error does not authorize
automatic uninstall, altered signatures or an installation replay.
