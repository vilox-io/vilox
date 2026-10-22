# 设备准备与证据

每次成功观察消费一次原生 capture，内部包含真实的树前读→截图→树后读。原生端若确认截图前后两份有效快照发生变化，返回 `NATIVE_OBSERVATION_CAPTURE_CHANGED`，不返回失配的树或截图。Engine 丢弃整次 capture，按统一契约最多取三次，在当前请求取消或超时时立即结束，并按工作区保存 `observation.capture_invalidated` 事件。最终观察的时间和序号来自最后成功的 capture；跨输入的状态检查仍覆盖整个请求。三次均变化时明确返回 `OBSERVATION_CAPTURE_CHANGED`。Locator 的稳定等待以及显式设置时限的 UI 等待、断言可在原截止时间内继续只读采集；稳定等待丢弃先前候选，仍须两个真实独立观察一致。普通单次读取不隐式等待。缺失能力、无效数据、身份、连接或真正一致性冲突不会触发重取。此机制不重发原生输入，也不延长已有时限。

当前场景是一台 Mac 同时使用 Android、iOS、HarmonyOS 三台手机。主流程为连接设备→必要系统准备→观察或运行任务→停止或恢复→报告。USB 和 Wi‑Fi 是同一设备的执行载体；无需额外的 Vilox Mobile 配对、二维码、一次性票据、电脑批准或独立状态心跳。没有手机状态服务，也应能完成 USB 观察、真实任务和报告。

系统必需的信任、调试授权、开发者模式和签名仍由各平台要求。原生控制使用已授权的平台调试载体，不再建立 Vilox 自有设备 mTLS、设备证书或手机配对票据。引擎核对实际设备、连接端点、协议与源码 hash、provider/journal/controller 身份和首次观察；其中 controller binding 是日志归属标识，不是认证凭证。设备程序、实际执行能力、载体可达性和可选业务网络分别诊断，不要求用户逐条建立连接。

控制就绪是独立的连接事实，不绑定当前任务或输入 ID。探活只核对同一已接入端点返回的协议、schema/source 与 device/provider/journal/controller/epoch，不周期性扫描完整输入历史；结算和恢复仍分别验证 journal。完整有效的原生观察、匹配的原生日志终态响应可更新同一连接的检查时间，官方安装/启动工具回执或 DOM 回执不能代替它。迟到失败不能覆盖等待期间收到的新原生响应，旧 epoch／接入代次／端点／boot 的响应不能更新新连接；这些事实均不解除围栏、不释放或重放未知输入。

内部 HTTP 的 `observe`／`app-context` 请求声明 `X-Vilox-Read-Lifetime: connection`：客户端保持请求发送方向开放直到收到响应，关闭连接即放弃这次只读请求。iOS 在请求完整解析后监视该连接，声明后的 FIN、连接错误或取消会使排队读取失效，主线程执行前再次检查。普通 HTTP 半关闭没有这项含义，不据它猜测取消；重复或未知的声明值拒绝。若同步 XCTest 读取已经开始，不能中断它或宣称已中断，只在其返回后丢弃该次响应。此合同不适用于原生 input：已经准入的输入仍执行并持久结算，断连不能撤销、重发或改写结果。Wright 的读取预算、Engine 请求和原生请求须传递同一次取消；这项只读优化不改变任何输入时限或恢复条件。

Harmony 的 `observe` 仅在明确声明上述连接寿命时，将 close／error 视为放弃观察；普通 HTTP FIN 仍允许返回响应。观察的局部读取接口共享本次 preparation 的真实 driver 和句柄账本，每次实际 RPC 前检查连接。已经发出的 UiTest 调用必须等返回并登记句柄，再由原接口完成不受取消影响的清理；空账本也通过同一原生串行桥的 cleaner 响应确认读取已离开该执行通道。清理失败保持 busy，等待真实 producer 关闭／重新接入；不能假称 drain。完成清理后再检查连接，失效观察不保留 frame、不推进 captureSeq、不发布响应。这个屏障不能恢复回复丢失的未知对象引用，也不代表业务操作成功；原生 input 不接收观察取消标记。

Android：完成系统 USB 调试授权，安装本工程 Vilox Mobile APK。引擎经受 DUMP/shell UID 约束的 ContentProvider 下发设备身份、监听地址、端口、controller binding 和 App 范围，设备持久提交后读回摘要，再启动同包 instrumentation。执行器只监听设备 `127.0.0.1`，电脑经本次拥有的 `adb forward` 访问 HTTP 窄协议，不直接连接手机 LAN 地址。无线调试使用平台系统配对；配对码经 stdin，不进 argv 或日志。系统无线设置、同一设备身份、拔线、断网与重连必须分别验证，不额外引入 Vilox 配对。

iOS：真机须信任电脑、开启开发者模式，并使用自己的 Team 签名 XCTest Runner；模拟器使用匹配的 simulator 构建。引擎通过官方 Xcode 工具启动冻结的 xctestrun，并传入本次连接配置。模拟器在本机 loopback 的独立端口提供 HTTP 窄协议；真机只使用 `devicectl device info details` 对精确 UDID 返回的、已 connected/paired 的 CoreDevice tunnel 地址，Runner 绑定该地址，不猜测或接受任意 LAN 地址。用户不需要手输设备 ID、电脑 IP 或票据，也不为状态同步强制多装一个 App。App Group 只服务确有需要且已经验证的本地能力；未配置或未验证时，不声称本地停止可用。开发账户写入按实际授权范围执行；重装不宣称清除钥匙串。

iOS WebView 的前台身份核对使用同一 Runner 的只读 `app-context` 请求。返回值必须与已接入设备的 device/controller/provider/journal/epoch 完全一致；主线程只查询当前允许 App 的 `XCUIApplication.state`，并在前后核对 epoch，忙碌、后台、异常或身份变化均拒绝。该请求不生成截图、控件树、捕获序号或输入权限，不替代原生观察和 DOM 捕获；WebKit 前后身份核对仍保留。模拟器的 Inspector 身份来自精确安装主执行文件中的 `application-identifier`，公开包名保持原值，不能猜测或剥离前缀。

iOS 原生采集保留标准快照前后校验、可见快照前后校验和完整输入值校验。标准快照只对根节点与全部可编辑节点冻结完整属性，其余节点仍完整遍历、冻结原生身份与类型、读取一次 children，并参与全树别名计数；不读取后续不用的属性。可见快照对每个节点的完整属性、visibility、hit point 与结构比较保持不变。该投影只用于标准快照，不改变完整输入值补全或输入前的目标状态读取，也不以隐式缓存复用不同采集时刻的事实。

iOS 配置 App 尚未在前台时仍可读取真实屏幕截图并完成连接，随后显式安装、启动。该分支没有读取可访问层级，因而返回 `appContext=unknown`、`treeComplete=false`，省略 `keyboardVisible`；不把空树当成元素不存在，也不把初始化值当成键盘已收起。未知 App 不授予 UI 输入资格。该表达不等于已经实现真实前台根发现、其他允许 App 的手工切换、多窗口或系统覆盖层归属；不得猜测 SpringBoard、激活 App 或拒绝首次连接来掩盖这些边界。生命周期操作仍由实际原生执行收据结算。

Harmony：使用匹配系统的 Vilox Mobile 主/测试 HAP；真机开发签名使用自己的证书/profile。引擎经已授权 HDC 和官方 `aa test` 启动 TestRunner，传入设备身份、controller binding、App 范围及监听配置。执行器只监听设备 `127.0.0.1`，电脑经本次拥有的 `hdc fport` 访问 HTTP 窄协议；不生成安装密钥、SPKI 或自建 TLS 证书。UiTest 真实完成含义、本地主程序生命周期、HDC 网络鉴权、停止和 reset 各自验证。不能把 resolve、端口或进程死亡当作原生操作终止。

Harmony 当前最低运行版本为 6.1.0 / API 23，编译和目标 SDK 为 6.1.1 / API 24；Vilox Demo 使用相同版本边界。接入预检分别核对主 HAP、测试 HAP 的最低系统版本及原生库 ABI，不兼容时必须在安装派发之前拒绝，不能把可预见的版本问题留成未知安装效果。

公共坐标以捕获画面的物理坐标表示，允许小数。Harmony 的 UiTest message API 对 click、swipe、drag 要求非负整数，因此执行端先验证原坐标位于捕获范围，再向下取整到所在像素；不能四舍五入到画面右边或下边界之外。滑动速度根据实际整数端点计算，原命令和 payload hash 保持不变。Android 与 iOS 保留各自原生坐标精度，公共接口不承担 Harmony 专有的参数转换。

Harmony 的官方 UiTest 连接只由本次准备拥有的单个 extension 进程持有；App 执行器通过该进程采集层级、截图与派发原语，仍独立持有原生输入日志和本地停止边界。准备时固定桥接产物、源码标识、完整启动参数及已观测的 PID／出生时间；清理须读回进程和转发确已消失。单纯关闭回执、端口失败或截断的进程命令行不能作为关闭证明。主／测试 HAP 均完整编译，并检查实际字节码的源码及协议标识，防止增量缓存混入旧执行器。模拟器和真机仍分别验收。

Harmony 原生树保留平台的完整祖先关系和十进制 AX 身份，包括 Web 可访问节点的宽整数 ID；身份以字符串保存，不能经过 JavaScript 数值舍入。官方 `On.accessibilityId` 的 int32 限制只在实际绑定原生输入时检查，超范围目标在发送 SDK 查询前拒绝；不能因此丢弃整个观察，也不截断 ID、改用业务 ID 或坐标。Hybrid 的网页操作仍使用独立 DOM 绑定。

Harmony 文本输入每个阶段先用官方 `On.accessibilityId(...).inWindow(app)` 查找唯一新句柄，再读取目标 App 的第一份树，核对原捕获的 AX／窗口／hash、唯一性与可编辑状态，读取句柄属性后以第二份树、焦点、前台、视口和 epoch 验证。SDK 查找内部会等待 UI steady，首份树不能采在这段等待之前；内部等待不保证稳定，适用于当前动作的守卫或读取失败仍直接拒绝后续动作。两份树均要求目标有正面积；Focus 和普通 `Driver.inputText` 涉及点击，另要求两份 bounds 完全相同。Ctrl+A／Delete／受保护字符按键及纯读回没有坐标参数，允许同一目标的位置变化，其 bounds 相等检查保持未检查状态。没有额外的三秒 HTTP 预算、几何重采样或效果重试。每个 await 后核对 epoch，实际输入继续经过 journal dispatch fence；SDK 无法证明同窗口同 AX 完整复用时的节点出生代号，不把普通属性同值当成该证明。

设备接入使用同一条持久生命周期：预检只读；完整步骤与资源标识先落盘；逐步保存派发意图和真实回执；引擎最后发布可用连接。安装读取本次冻结产物，iOS 仅冻结 xctestrun 指定的产品图。连接配置、转发与启动器归属于本次 preparationId；平台适配器不能擅自覆盖引擎设备连接。配置保存在接入目录的受限文件中，不为每次接入创建电脑 Keychain 设备凭据；关闭时只清理本次拥有的资源并保留记录。

原生连接的唯一持久绑定来自当前 `Device.preparationId` 指向的完整接入记录；设备与该记录在同一事务中发布。建立连接的工作区记录准备资源归属，连接本身是机器设备事实，不再额外维护按设备 ID 写入某个工作区的绑定副本。重新接入和无线切换读取原记录，核对当前 provider/journal/controller/connection generation；原记录未完成、已关闭或身份变化时均不能采用。无线切换在接入声明前再次核对捕获的源连接，并持久记录直接源接入；清理只沿这条已声明的同设备依赖链进行，仍要求当前接入所属工作区和设备无活动输入或占用。

以下机制独立存在，不能混为设备配对：平台调试信任决定 ADB/HDC/CoreDevice 是否可用；开发签名决定设备程序能否安装执行；HTTPS 抓包 CA 只服务可选 MITM；电脑 Keychain 中的 Engine 客户端 token、工作区证据加密密钥等保护本机权限和存储。设备端自建 mTLS 的移除不删除这些机制，也不使 HTTP 窄协议成为通用远程控制入口。

设备是否可测试来自平台枚举和实际原生控制探针，经过存储与工作区事件更新 Studio。成功枚举后缺席的载体必须更新；枚举失败保留“暂时无法确认”，不能判所有手机离线。USB 断开但同一设备已验证 Wi‑Fi 控制链仍可达时，分别记录两个载体，不盲切任意地址。辅助 UI 退后台不等于控制失效；原生 driver 真正失联则禁止新输入。断线识别时间上界必须由最终包实测。

输入、launch、terminate、install 和 reset 区分设备日志与官方工具回执。派发前断线与动作可能已生效但回执丢失分别处理；后者保留原 inputId 的未知效果，不自动重放。取消只请求围栏；原命令终止证据及相关关键 closure 闭合后才释放归属。重连、引擎重启或迟到回调不会复活旧控制权。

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
