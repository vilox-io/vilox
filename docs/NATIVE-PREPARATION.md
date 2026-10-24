# 设备准备与证据

准备步骤区分 `failed`（平台已明确返回终态失败）与 `unknown`（结果无法确认）。明确失败必须带原平台回执，并以该回执关闭该步骤的全部资源；后续步骤保持未派发，设备仍不能使用。清理已失败的接入不会重做安装，也不会把失败历史改成成功。宿主退出码、当前包是否存在或人工卸载本身都不能证明先前安装的结果。

每次成功观察消费一次原生 capture，内部包含真实的树前读→截图→树后读。原生端若确认截图前后两份有效快照发生变化，返回 `NATIVE_OBSERVATION_CAPTURE_CHANGED`，不返回失配的树或截图。Engine 丢弃整次 capture，按统一契约最多取三次，在当前请求取消或超时时立即结束，并按工作区保存 `observation.capture_invalidated` 事件。最终观察的时间和序号来自最后成功的 capture；跨输入的状态检查仍覆盖整个请求。三次均变化时明确返回 `OBSERVATION_CAPTURE_CHANGED`。Locator 的稳定等待以及显式设置时限的 UI 等待、断言可在原截止时间内继续只读采集；稳定等待丢弃先前候选，仍须两个真实独立观察一致。普通单次读取不隐式等待。缺失能力、无效数据、身份、连接或真正一致性冲突不会触发重取。此机制不重发原生输入，也不延长已有时限。

当前场景是一台 Mac 同时使用 Android、iOS、HarmonyOS 三台手机。主流程为连接设备→必要系统准备→观察或运行任务→停止或恢复→报告。USB 和 Wi‑Fi 是同一设备的执行载体；无需额外的 Vilox Mobile 配对、二维码、一次性票据、电脑批准或独立状态心跳。没有手机状态服务，也应能完成 USB 观察、真实任务和报告。

系统必需的信任、调试授权、开发者模式和签名仍由各平台要求。原生控制使用已授权的平台调试载体，不再建立 Vilox 自有设备 mTLS、设备证书或手机配对票据。引擎核对实际设备、连接端点、协议与源码 hash、provider/journal/controller 身份和首次观察；其中 controller binding 是日志归属标识，不是认证凭证。设备程序、实际执行能力、载体可达性和可选业务网络分别诊断，不要求用户逐条建立连接。

控制就绪是独立的连接事实，不绑定当前任务或输入 ID。探活只核对同一已接入端点返回的协议、schema/source 与 device/provider/journal/controller/epoch，不周期性扫描完整输入历史；结算和恢复仍分别验证 journal。完整有效的原生观察、匹配的原生日志终态响应可更新同一连接的检查时间，官方安装/启动工具回执或 DOM 回执不能代替它。迟到失败不能覆盖等待期间收到的新原生响应，旧 epoch／接入代次／端点／boot 的响应不能更新新连接；这些事实均不解除围栏、不释放或重放未知输入。

内部 HTTP 的 `observe`／`app-context` 请求声明 `X-Vilox-Read-Lifetime: connection`：客户端保持请求发送方向开放直到收到响应，关闭连接即放弃这次只读请求。iOS 在请求完整解析后监视该连接，声明后的 FIN、连接错误或取消会使排队读取失效，主线程执行前再次检查。普通 HTTP 半关闭没有这项含义，不据它猜测取消；重复或未知的声明值拒绝。若同步 XCTest 读取已经开始，不能中断它或宣称已中断，只在其返回后丢弃该次响应。此合同不适用于原生 input：已经准入的输入仍执行并持久结算，断连不能撤销、重发或改写结果。Wright 的读取预算、Engine 请求和原生请求须传递同一次取消；这项只读优化不改变任何输入时限或恢复条件。

Harmony 的 `observe` 仅在明确声明连接寿命时，将 close／error 视为放弃观察；普通 HTTP FIN 仍允许返回响应。观察共享 preparation 的真实 UiTest 后端与唯一执行通道，每次实际平台调用前检查连接。API 26 公开接口必须等待已经发出的 SDK Promise 真正结束，完整读取并关闭、移除本次沙箱捕获文件后才能释放通道；连接取消不能使 SDK 操作提前结束。低版本 extension 的 HTTP 响应可能先于远端同步调用丢失，因此仍需同一串行桥的 cleaner 响应作为 drain 屏障，包括空句柄账本。清理失败保持 busy；完成清理后再次检查连接，失效观察不保留 frame、不推进 captureSeq、不发布响应。原生 input 不接收观察取消标记。

Android：完成系统 USB 调试授权，安装本工程 Vilox Mobile APK。引擎经受 DUMP/shell UID 约束的 ContentProvider 下发设备身份、监听地址、端口、controller binding 和 App 范围，设备持久提交后读回摘要，再启动同包 instrumentation。执行器只监听设备 `127.0.0.1`，电脑经本次拥有的 `adb forward` 访问 HTTP 窄协议，不直接连接手机 LAN 地址。无线调试使用平台系统配对；配对码经 stdin，不进 argv 或日志。系统无线设置、同一设备身份、拔线、断网与重连必须分别验证，不额外引入 Vilox 配对。

Android instrumentation 启动时先建立本 App 的前台执行服务，收到实际绑定回调后才启动控制端点；系统拒绝启动或绑定时接入失败，不把端口存在当作运行保障。通知明确显示设备自动化正在运行，服务不使用 sticky 重启、定时唤醒或后台续命循环；instrumentation 正常退出时解除绑定并停止服务，准备资源关闭时的本次进程终结同时关闭服务。部分厂商还可能施加独立后台冻结策略，须通过真机切换前后台后的控制响应验收，不能仅凭前台服务声明声称已解决。

Mobile 首页提供通知授权、通知设置、本应用系统设置与系统电池优化设置入口，返回页面时读取实际权限和电池优化状态。Android 13 及更新版本明确声明并由用户申请 `POST_NOTIFICATIONS`；拒绝授权、关闭应用通知或关闭设备自动化通知通道时，页面显示通知不可见，不把前台服务存在当作通知已显示。电池优化豁免与厂商的后台运行限制分别说明，不声称标准设置入口能自动解除 vivo 等厂商的冻结策略。

通知固定显示“Vilox Mobile · 工作中”，点击打开 Mobile；它表示前台执行服务存在，不表示某条用例正在执行或已通过。服务退出时移除通知，任务进度、具体操作与结果统一在电脑端展示。手机不订阅操作进度，不新增通知计时器、连接心跳或页面轮询。

Android 的 `background(durationMs)` 表示 Home 退后台、等待指定时间、恢复原 App 任务并确认实际前台身份，区别于打开最近任务列表。恢复调用通过当前 UiAutomation 执行精确组件、原用户和 `NEW_TASK`／`REORDER_TO_FRONT`／`SINGLE_TOP` 标记的 `am start -W`，保留原入口 action／category，完整消费并关闭输出流，明确收到 `Status: ok` 后仍核对实际前台身份；不 force-stop 或清空 App 状态。服务通知本身不提供后台 Activity 启动权限，普通 App 上下文的 `startActivity` 返回不能代替自动化启动回执和前台读回。缺少回执保持输入未知，不重发启动操作。

Android WebView 的前台核对使用同一连接的 `app-context` 只读请求，与 iOS 共用 `NativeAppContext` 协议及设备、controller、provider、journal、epoch 校验。原生端在空闲输入通道内刷新当前活动根节点，核对允许 App 与前后 epoch；此查询不遍历整棵树、不截图、不递增 capture 序号、不写输入日志。WebView 的进程／socket 所属关系仍独立核对；真正的 DOM 观察和输入仍使用原生帧及原有证据要求。不能为每次前台身份核对重复执行完整画面采集，也不在轻量查询失败后回退到旧采集路径。

Android 接入先只读核对当前用户已安装的 Mobile：唯一 base.apk 与已验签的冻结候选逐字节摘要一致时，记录 `verify_installation` 步骤，并在下发连接配置前再次核对，不创建安装会话。包缺失或内容不同时才记录并执行 `install_create`／`install_write`／`install_commit`；读取失败、多个 split、非法路径或不完整摘要直接拒绝，不能当作未安装而重装。冻结安装副本在创建连接配置之前再次核对真实包名与签名，签名必须与规划一致，避免构建目录被覆盖后混用两份身份。复用不伪造安装成功回执，本次原生进程的正常关闭仍需实际安装／核对步骤完成，并重新核对真实已安装包。

Android 原生接入在规划时从官方 `adb devices -l` 选定唯一 transport，将 `androidTransportId` 与原硬件／模拟器实例、boot、user 和 debug target 一起持久保存。安装会话、bootstrap、forward、instrumentation、诊断和正常清理只使用这个 `-t`，不会按地址重新选设备；缺失绑定的旧记录不能自动补写或继续派发。无线配对与连接仍由平台按明确地址完成；连接成功后只选择一次该地址的 transport，并验证原硬件、boot 与 user，随后无线 forward、native 连接及清理同样固定 `-t`。原 transport 退役、身份或 boot 变化时直接报错，不转移到同地址的新设备。

Android 网络 reverse 路由与原生接入分别关闭。原 transport 消失后，只读关闭检查可以在官方完整清单确认其不存在后选定同硬件、同 boot 的新 transport，前后核对身份并确认原 device port 没有任何替换映射。新连接只用于证明转发缺席，不能删除或创建映射，不能改写旧路由的 transport；映射仍在、被替换、清单不完整或身份变化时继续保留未关闭记录。

安装命令丢失回执且原 USB transport 已退役时，普通 App 安装与 Mobile 接入共享只读历史核对：重新固定同一硬件、同一 boot、同一用户读取原 session 的确切 finalized 历史，并在读取后复核身份；证明只关闭安装源，不改写原未知步骤。新的 transport 不能继承原接入的安装、abandon、bootstrap、forward 或 instrumentation 权限，也不会写回旧 transport 绑定。原 session 仍未终结或身份不一致时继续保留未关闭状态。

ADB 的 `disconnect` 是地址级 `host:disconnect` 命令，`-t` 不提供原子断开语义，因此 Vilox 不自动派发它。关闭无线连接资源时，只有官方完整设备清单证实原 transport 已不存在，才记录其缺席；即使同地址已出现另一设备，也不触碰新连接。原 transport 仍在时返回 `ANDROID_WIRELESS_DISCONNECT_TRANSPORT_UNSUPPORTED`，保留未关闭状态；执行器连接及原 transport 上的确切 forward 可独立关闭。重启恢复可对同硬件的新 transport 进行只读 boot／进程缺席证明，但不能把新 transport 写回旧准备记录、沿用旧 boot 的所有权停止新进程，或重放未知操作。

iOS：真机须信任电脑、开启开发者模式，并使用自己的 Team 签名 XCTest Runner；模拟器使用匹配的 simulator 构建。引擎通过官方 Xcode 工具启动冻结的 xctestrun，并传入本次连接配置。模拟器在本机 loopback 的独立端口提供 HTTP 窄协议；真机只使用 `devicectl device info details` 对精确 UDID 返回的、已 connected/paired 的 CoreDevice tunnel 地址，Runner 绑定该地址，不猜测或接受任意 LAN 地址。用户不需要手输设备 ID、电脑 IP 或票据，也不为状态同步强制多装一个 App。App Group 只服务确有需要且已经验证的本地能力；未配置或未验证时，不声称本地停止可用。开发账户写入按实际授权范围执行；重装不宣称清除钥匙串。

iOS WebView 的前台身份核对使用同一 Runner 的只读 `app-context` 请求。返回值必须与已接入设备的 device/controller/provider/journal/epoch 完全一致；主线程只查询当前允许 App 的 `XCUIApplication.state`，并在前后核对 epoch，忙碌、后台、异常或身份变化均拒绝。该请求不生成截图、控件树、捕获序号或输入权限，不替代原生观察和 DOM 捕获；WebKit 前后身份核对仍保留。模拟器的 Inspector 身份来自精确安装主执行文件中的 `application-identifier`，公开包名保持原值，不能猜测或剥离前缀。

iOS 原生采集保留标准快照前后校验、可见快照前后校验和完整输入值校验。标准快照只对根节点与全部可编辑节点冻结完整属性，其余节点仍完整遍历、冻结原生身份与类型、读取一次 children，并参与全树别名计数；不读取后续不用的属性。可见快照对每个节点的完整属性、visibility、hit point 与结构比较保持不变。该投影只用于标准快照，不改变完整输入值补全或输入前的目标状态读取，也不以隐式缓存复用不同采集时刻的事实。

iOS 配置 App 尚未在前台时仍可读取真实屏幕截图并完成连接，随后显式安装、启动。该分支没有读取可访问层级，因而返回 `appContext=unknown`、`treeComplete=false`，省略 `keyboardVisible`；不把空树当成元素不存在，也不把初始化值当成键盘已收起。未知 App 不授予 UI 输入资格。该表达不等于已经实现真实前台根发现、其他允许 App 的手工切换、多窗口或系统覆盖层归属；不得猜测 SpringBoard、激活 App 或拒绝首次连接来掩盖这些边界。生命周期操作仍由实际原生执行收据结算。

Harmony：使用匹配系统的 Vilox Mobile 主/测试 HAP；真机开发签名使用自己的证书/profile。引擎经已授权 HDC 和官方 `aa test` 启动 TestRunner，传入设备身份、controller binding、App 范围及监听配置。执行器只监听设备 `127.0.0.1`，电脑经本次拥有的 `hdc fport` 访问 HTTP 窄协议；不生成安装密钥、SPKI 或自建 TLS 证书。UiTest 真实完成含义、本地主程序生命周期、HDC 网络鉴权、停止和 reset 各自验证。不能把 resolve、端口或进程死亡当作原生操作终止。

正式设备程序与 Vilox Demo 使用同一平台版本基线：Android 最低 API 24、compile/build tools 36、target 35、Java/JVM 11，取自 KNTR legacy 国内正式 App；iOS 为适配当前 Xcode 27，Mobile、Demo 与自有测试代码最低 15.0，使用本机官方 SDK；Xcode 27 自带的预编译 XCTest Runner 外壳实际最低 17.0，因此当前工具链的原生 UI 执行须使用 iOS 17 或更新系统，不修改 Apple 外壳的版本字段来伪装支持；KNTR legacy 的 14.0 仅作为原始参考，不再强行套到不支持它的工具链。Harmony 最低运行版本为 6.0.2 / API 22、目标为 6.1.0 / API 23，编译 SDK 为 6.1.1 / API 24。编译 SDK、目标 SDK、最低运行版本和被测设备的实际系统版本是不同事实；API 26 的隔离诊断不提高产品最低版本。接入预检分别核对主 HAP、测试 HAP 的最低系统版本及原生库 ABI，不兼容时必须在安装派发之前拒绝，不能把可预见的版本问题留成未知安装效果。构建和产物元数据检查不能替代最低系统版本上的运行验收。

Android 的最低安装版本不等于所有输入原语的可用版本。当前执行器在 API 24–29 缺少精确窗口触控区域，明确不开放指针输入；不能把 APK 最低版本降低当作这部分能力已经补齐。无障碍 hint 元数据通过 AndroidX 读取，旧系统没有提供 hint 元数据时只保留原始无障碍文本，不猜测输入值或占位符；缺失的 hint 字段省略。日志时间使用标准 core library desugaring 保持同一 `java.time` 语义。iOS 直接使用系统 URLSession 异步请求和取消，移除仅为 iOS 14 添加的请求桥接；最低系统版本上的运行仍需独立验收。

公共坐标以捕获画面的物理坐标表示，允许小数。Harmony 的 UiTest message API 对 click、swipe、drag 要求非负整数，因此执行端先验证原坐标位于捕获范围，再向下取整到所在像素；不能四舍五入到画面右边或下边界之外。滑动速度根据实际整数端点计算，原命令和 payload hash 保持不变。Android 与 iOS 保留各自原生坐标精度，公共接口不承担 Harmony 专有的参数转换。

Harmony 准备先读取设备真实系统 API，将选定的 UiTest 后端写入持久 binding 和 bootstrap。API 26 及以上使用测试进程内的公开 typed `Driver`／`UiDriver`：两个门面共用官方模块的同一会话/controller，由一个执行通道和 journal 管理；不提取自制 ELF、不建立内部 37192 转发。低于 API 26 仍显式采用 extension 平台实现，固定桥接产物及进程身份；任何后端失败都不自动切换。Runner 仅在 public 分支动态加载直接实现，避免低版本分支意外启动第二个 SDK daemon。公开后端确认 hello 后，另外从完整 OS 进程与 argv、客户端 PID／UID／出生时间固定 SDK 原始 session token 和 daemon 身份；关闭时分别确认 Mobile 和 SDK daemon 均已退出。App 已关闭或端口失败不能替代 daemon 的退出事实。

Mobile／Runner 使用公开 OpenHarmony SDK 26 编译（`scripts/build-harmony.py --sdk <SDK根目录>`，或配置 `OHOS_BASE_SDK_HOME`），最低 API 22、目标 API 23。SDK 编译版本和手机运行版本分别判断；这不要求 Demo 或任意被测 App 使用相同构建配置。API 22／23 在新编译产物下的实际运行、以及各厂商对 extension 的信任仍需独立验收，最低版本声明不能算设备验证通过。

Harmony 原生树保留完整祖先关系和十进制 AX 身份，包括宽整数 Web 节点；身份始终按字符串保存。数值输入选择器只接受精确的非负 int32，超范围在 SDK 查询前拒绝，不截断、不改用业务 ID／坐标。公开 `BY.id(number)` 跨窗口查询，先按 AX 单独查找全部结果并要求唯一，再核对 inspector key／类型／文字／状态以及前后完整树的窗口与 hash；完整树中其他窗口的相同 AX 也会拒绝。extension 使用其实际 App 作用域。保留原 SDK 句柄完成绑定动作，不声称公开接口直接返回隐藏 window/hash，或提供截图／树／输入的原子事务。Hybrid 网页操作继续使用 DOM 绑定。

Harmony 文本输入每个阶段先按所选后端的精确数值 AX 和实际作用域查找唯一新句柄，再读取目标 App 的第一份树，核对原捕获的 AX／窗口／hash、唯一性与可编辑状态，读取句柄属性后以第二份树、焦点、前台、视口和 epoch 验证。SDK 查找内部会等待 UI steady，首份树不能采在这段等待之前；内部等待不保证稳定，适用于当前动作的守卫或读取失败仍直接拒绝后续动作。两份树均要求目标有正面积；Focus 和普通 `Driver.inputText` 涉及点击，另要求两份 bounds 完全相同。Ctrl+A／Delete／受保护字符按键及纯读回没有坐标参数，允许同一目标的位置变化，其 bounds 相等检查保持未检查状态。没有额外的三秒 HTTP 预算、几何重采样或效果重试。每个 await 后核对 epoch，实际输入继续经过 journal dispatch fence；SDK 无法证明同窗口同 AX 完整复用时的节点出生代号，不把普通属性同值当成该证明。

设备接入使用同一条持久生命周期：预检只读；完整步骤与资源标识先落盘；逐步保存派发意图和真实回执；引擎最后发布可用连接。安装读取本次冻结产物，iOS 仅冻结 xctestrun 指定的产品图。连接配置、转发与启动器归属于本次 preparationId；平台适配器不能擅自覆盖引擎设备连接。配置保存在接入目录的受限文件中，不为每次接入创建电脑 Keychain 设备凭据；关闭时只清理本次拥有的资源并保留记录。

原生连接的唯一持久绑定来自当前 `Device.preparationId` 指向的完整接入记录；设备与该记录在同一事务中发布。建立连接的工作区记录准备资源归属，连接本身是机器设备事实，不再额外维护按设备 ID 写入某个工作区的绑定副本。重新接入和无线切换读取原记录，核对当前 provider/journal/controller/connection generation；原记录未完成、已关闭或身份变化时均不能采用。无线切换在接入声明前再次核对捕获的源连接，并持久记录直接源接入；清理只沿这条已声明的同设备依赖链进行，仍要求当前接入所属工作区和设备无活动输入或占用。

以下机制独立存在，不能混为设备配对：平台调试信任决定 ADB/HDC/CoreDevice 是否可用；开发签名决定设备程序能否安装执行；HTTPS 抓包 CA 只服务可选 MITM；Vilox 不创建持久客户端 Keychain 凭据，也不加密本地证据。HTTPS 抓包 CA 与私钥直接保存在 Engine 数据库；证书安装／信任流程保留。平台授权与执行归属仍决定操作使用哪个设备和连接。

设备是否可测试来自平台枚举和实际原生控制探针，经过存储与工作区事件更新 Studio。成功枚举后缺席的载体必须更新；枚举失败保留“暂时无法确认”，不能判所有手机离线。USB 断开但同一设备已验证 Wi‑Fi 控制链仍可达时，分别记录两个载体，不盲切任意地址。辅助 UI 退后台不等于控制失效；原生 driver 真正失联则禁止新输入。断线识别时间上界必须由最终包实测。

设备归属与事实仍共用同一设备状态锁。后台发现／健康检查使用非阻塞发布，忙设备不会阻塞其他设备；前台控制在已有请求截止内等待该锁，取消时直接退出。短暂事实发布竞争不能变成用户操作的 `DEVICE_FACTS_BUSY`，也不通过重试探针、放宽输入身份或延长操作时限来绕过；取得锁后仍复核连接世代和较新的事实。

输入、launch、terminate、install 和 reset 区分设备日志与官方工具回执。派发前断线与动作可能已生效但回执丢失分别处理；后者保留原 inputId 的未知效果，不自动重放。取消只请求围栏；原命令终止证据及相关关键 closure 闭合后才释放归属。重连、引擎重启或迟到回调不会复活旧控制权。

Harmony 主包／测试包接入安装失败时，原步骤记录保留有界命令捕获 `harmonyInstallDiagnostics`：步骤 ID、stdout／stderr 原始字节、退出码、输出是否完整，以及实际取消或信号信息。字节在 JSON 中以 Base64 无损保存；它只是诊断记录，不能作为安装终结证明，也不解除未知安装资源或允许自动重试。保存诊断不会补写之前已经丢失的输出。

网络抓包和 Mock 是可选独立能力。只有用户打开或用例明确要求时才准备代理和 CA；其未配置不能阻塞纯 UI 自动化。媒体实时画面、任务进度、被测 App 的 WebSocket/gRPC 和实际原生控制各有用途；删除独立状态心跳不删除这些能力。结束时仅清理本次拥有的资源，既有 8899 等服务不接管。

失败用例复跑使用收集配置 `config.run.testIds`，显式给出原 manifest 中非空、无重复的测试 ID。Engine 保留完整作者包、原 ID 和断言，只把选中用例与目标设备写入不可变执行矩阵；设备能力和可选网络准入也只检查选中项。空列表、重复项或不存在的 ID 在取得设备归属前拒绝。省略该字段才运行完整集合；复跑不会改写原报告，且继续受原平台筛选、未知输入围栏和关闭证明约束。

固定原生能力验证使用获准的 Vilox Demo、当前编译来源/runtime 身份、原生事实生产者和引擎判定器；不接受导入 trace 或人工声明替代实际运行。停止、无线、本地围栏、reset 和 boot 证明分别留证，构建与模拟结果不能替代真机。三台之一断开，其余两台应继续；Studio 重启、双载体、派发中断线及未知操作恢复均须在最终源码和安装包上验收。

三端模拟器验收按精确源码与候选记录，结果统一见 `docs/requirements.json` 和对应封存报告，构建与其他平台通过均不能替代。r20 原 Demo 业务并发共 18 次执行：Android 6/6、iOS 6/6、Harmony 4/6，另两次在已完成 focus 后读取超时并明确结算失败；全部必需关闭项已核验，无未知输入。该历史收据不验收后续源码。原有未知输入继续保留并隔离，已有真实释放证明独立核对。`input.planRuntimeRecovery` 只读核查并固定已实现适配器的精确模拟器、原归属、未知输入及当前源码产物；`input.recoverRuntime` 经人工确认后重启该运行环境，量测旧启动进程消失、新进程和新连接，再发布独立释放证明。既有精确实例恢复有真实收据，新增离线来源分支仍须独立运行验收；Runner 退出、重装或截图不能替代这份证明，原未知输入不会改写或重放。Harmony、Hybrid、业务网络、无线与故障恢复仍按各自真实收据验收；本地构建或另一平台通过不能替代。


模拟器运行环境恢复复用同一 RuntimeRecovery owner 和持久阶段。iOS 固定 CoreSimulator UDID、launchd_sim 的 host boot/PID/微秒出生时间及 xctestrun 产品图；Harmony 固定官方 Emulator UUID/name/instancePath、HDC 硬件 UDID、同用户官方可执行文件的真实身份、VM PID/微秒出生时间、实例 userdata 磁盘及 loopback 端口归属，并在读前后复核。Harmony 官方 `isRunning=false`、HDC 失联或 Runner 退出都不是 VM 停机证明；无法读取 guest boot_id 时也不编造 boot nonce。

Harmony 模拟器在 preparation 的首个副作用前持久化上述来源及磁盘的内核 dev/inode/birth/generation，并在真实 native 连接后复核同一 VM、绑定 provider/journal/controller。磁盘数值以十进制字符串持久化，不能经过浮点数转换。模拟器已经退出时，只能使用这份既存来源量测旧进程、磁盘使用者和端口确已消失；缺失来源的记录可保留查看，不能临时补写或降级到旧在线恢复路径。已停机的来源不再次派发 stop；旧 guest 临时文件仍须在新 VM 发布后按原 preparation 精确路径删除并读回，停机本身不等于文件已删除。新 preparation 尚未创建而预检失败时，下一轮只能引用前轮持久发布边界，不伪造新 native 连接。此离线分支的合同测试与实际模拟器验收分别记载。

Harmony 恢复请求必须同时给出主 HAP `artifact` 和测试 HAP `testArtifact`。停掉任何 producer/VM 前，两包均须通过 bundle/module 角色、原始 schema、字节码源码标记、实际系统 API/ABI 检查并完整冻结；半份快照不能续写成成功。停机后只核对冻结副本，不依赖原输出目录或离线 HDC。关闭原执行器后，精确停止唯一官方实例，证明旧 VM、磁盘及端口 producer 消失；官方 coldboot 只派发一次，随后只读验证同一 UUID/path/UDID 的新实例与新执行连接。超时或中断保留原阶段，不重复 start/stop；最终成功证明只解除计划覆盖的恢复围栏（原未知输入或尚未接通的失败接入），绝不改写历史结果或重放动作。该能力的源码/合同测试与最终候选包的真实模拟器恢复验收须分别记录。

冷启动后的 Harmony VM 是用户的正常运行环境，不归执行器 preparation 的清理生命周期。启动保留独立于 preparation 的子进程句柄，但没有另建持久恢复 owner；Engine 请求取消、退出或无关执行器清理不停止 VM。跨 Engine 重启后仍须重新读取官方元数据和内核出生身份，不能凭内存句柄认领实例。只有上述精确恢复计划可以派发官方 stop。

接入过程中尚未发布控制连接、没有 Hold/NativeInput 的未知安装，也属于同一模拟器 RuntimeRecovery 生命周期。`input.planRuntimeRecovery` 明确传入 `subject=preparation` 和当前 `preparationId`；原未知输入恢复使用 `subject=native_inputs`。两者都固定不可变 `roundId`，`input.recoverRuntime` 必须携带它。接入恢复跨工作区检查该设备没有任何活动 Hold、原生调用和未释放未知输入，不伪造占用或原启动 nonce。当前接入安装源退役适配器为 Harmony 模拟器；未具备独立平台证明的场景保持不支持。

同一 owner 先关闭本次宿主 producer，仅把明确归属且结果未知的 Harmony 安装资源延后到运行环境边界；随后正常停止/冷启动精确 VM。新实例以精确的新 host VM 进程身份、磁盘与端口归属、硬件 UDID 和 Runner 缺席事实，前后夹读真实 `hdc shell bm dump -a` RPC，确认新 BMS 已发布。此证明绑定新 VM incarnation，不要求厂商模拟器开放 guest boot_id，也不声称 guest kernel 在两次读取间未重启；物理设备的 kernel boot 证明保持独立。官方 [OpenHarmony 6.1 Release 固定源码](https://github.com/openharmony/bundlemanager_bundle_framework/blob/161dd82173c0fc31472f72f571a4876914c5c2a6/services/bundlemgr/src/bundle_mgr_service_event_handler.cpp#L306-L329) 中，安装异常处理和临时目录清理同步发生在 `RegisterService` 发布 RPC 之前。该发布屏障证明启动恢复处理已走过，不能证明旧安装成功、数据完全清除或 Huawei 镜像与开源实现逐字相同；厂商运行环境须以实际回执验收。不存在或失败的 `bms.scanning_apps.status` 调试参数不参与放行；HDC 连接成功、当前包存在、退出码为零或空/帮助/截断输出都不是屏障。

不可变 boundary proof 先记录精确 Before/After、原接入与宿主关闭摘要、绑定新 VM 身份的 BMS 回执，再据它关闭旧安装资源；旧步骤、原错误和 `unknown` 结果保持原样。只有新 preparation 的冻结产物、真实安装回执、hello、observe 和 journal fence 全部核对后，最终 RuntimeRecoveryProof 才原子发布并解除设备围栏。preparation 类型证明不能释放任何 NativeInput。宿主安装等待为五分钟，覆盖 `bm` 默认至少三分钟的等待与传输/回执余量；超时仍是未知结果，增加等待不能替代恢复。

若新 preparation 再次失败，系统只保留并展示原阶段，不重放准备或重启。显式重新规划须提交原 `roundId` 和当前 `retryPreparationId`，核实新的 Before，并在同一 owner 下创建新轮次、保留上一轮及其证明；旧页面不能执行或取消新轮次。仅 `planned`、没有派发关闭/重启也没有历史轮次的计划可通过 Human `input.cancelRuntimeRecoveryPlan` 显式取消，设备、Hold 和未知结果均不变。取消必须携带当前契约下的精确计划 ID 和非空 `roundId`；不接受旧格式计划或缺失轮次的请求。


Harmony 载体掉线后的 `device.reattach` 接收引擎已核对的完整接入记录，先核原硬件、既有执行源身份及原转发资源的归属。仅在完整 HDC 全局表确认本次 host 端口映射缺失、且端口未被其他 listener 占用时，单次恢复原 `host port → tcp:37191`，随后读回精确映射并核对原 hello/provider/journal/controller；不会重启执行器、改端口、删除冲突转发或重放输入。映射已存在则只验证。失败后的原转发资源仍归原接入清理，不把命令 ACK 当完成回执。

重接和关闭共享原接入生命周期的 reservation：关闭先取消重接并等待其平台调用真正返回，再关闭原资源。状态 CAS 仍阻止旧重接发布 ready；它不能单独替代外部资源恢复期间的生命周期互斥。引擎退出后未完成资源继续保留，不从客户端退出推断转发已关闭。
