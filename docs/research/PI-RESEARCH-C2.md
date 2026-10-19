# C 报告续篇：C05–C30

先说明证据范围。下文全部来自本轮按需重读的固定 SHA 源码，属于静态阅读，没有执行任何上游代码、命令、构建、测试或设备，也没有可用性、性能或真机结论。C01–C04 和 28 行 SHA/许可表沿用原报告，这里不重抄。原报告结论里引用的 C07、C08、C14、C18、C24–C28 编号，以本篇的新编号为准。

## 0. 对原报告的三处修正

1. 原结论 4 写的是"所有 LLM 框架都没有独立业务 oracle"，改为有限定的说法：本次读过的链路里（UI-TARS action_parser、Mobile-Agent-E、AppAgent task_executor、android_world_benchmark 的 SimpleClaude/finish_task、agent-qa LLMVerifier、jev-mobile goal gate），完成判定都来自模型或另一个模型/打分器。MobileAgent v3/v3.5/GUI-Critic、mobile-jev 的 agent 循环、AppAgent self_explorer 都没读，这些部分不下结论。AndroidWorld 本身有程序化 oracle，见 C17。
2. 许可证判断改为：
   - pymobiledevice3 根 LICENSE 是 GPL-3.0。GPL 允许嵌入和分发，但要满足相应的源码提供和传染条件。本产品如果不打算满足这些条件，就不引入它的代码，只参考协议行为。原 C04 写的"不能嵌入代码"作废。
   - Kea2 的 LICENSE 第 6–8 行原文是只许内部使用、不得向第三方分发。Fastbot 是同类 Revised 许可，本轮没有逐行复读。
   - agent-qa 和 mobilecli 是 FSL-1.1-ALv2：限制 Competing Use，两年后转 Apache-2.0（agent-qa LICENSE.md 第 1、28–32、90 行）。
   - hmdriver 和 swiftclicker 根目录没找到 LICENSE，这只代表本归档里看不到授权，不代表作者没有其他授权。默认不复用，需要时向作者确认。
   - 以上都是按原文摘录做的工程取舍，不是法律意见。
3. 原 C03/C04 的启发需要收紧：
   - "不用 xcodebuild 拉起预装 runner"不等于免签名、免构建或免首次准备。runner 仍要先签名、安装、信任，还要配对，Developer Mode/RSD 等主机和系统版本前提也要验证。
   - runner 的 PID 和 testmanagerd 连接都在，只能说明通道还在，不能证明某次输入已经在设备上执行完。
   - go-ios 最后调用 killTestRunner，只代表发出了 kill，没有回读确认。
   - C05 是一个反例：mobilecli 注入的 agent 在 LLDB detach 后还驻留在 App 里，结束 WDA 或 runner 并不能终止它。
   - 强制接管的前提，是先证明旧的输入通道已经终止（进程消失加端口不再响应，或者设备端注销确认）。只留一条记录不算安全接管。

## 2. 机制发现（续）

### A. mobilecli（续）

**C05 iOS 真机注入的 agent 是"按 UDID 缓存加固定端口复用"，不认 App 身份**
- 实现事实：
  - `ensureIOSDeviceAgentReady` 按顺序尝试三种方式：进程内 UDID→端口缓存；设备固定端口 12008 上已经活着的 agent；重新注入。
  - 重新注入的路径是：WDA 查前台 App 的 pid（pid 为 0 直接报错）→ RSD 的 `debugproxy`（要求 Developer Mode）→ `lldb expr`（超时 120 秒）→ 转发本地端口 → 3 秒内等就绪。
  - 任何 RPC 失败只把缓存端口清零，下一次调用会重新注入。
  - 源码注释承认：前台 App 换了、但旧 App 还在运行时，可能连到旧 App 的 agent。
- 位置：`devices/ios_device_agent.go` 第 38、73–83、85–108、110–134、137–182、223–224 行。
- 链接：https://github.com/mobile-next/mobilecli/blob/8d1203d5dd5049665c22e9bc4cfed43e9024c600/devices/ios_device_agent.go#L85-L134
- 失败与释放：没有显式卸载或停止 agent 的路径（本轮在这个文件里没找到）。agent 随 App 进程存亡，失败后不会确认旧 agent 已停止。`agents/ios-real/agent.m` 没读。
- 启发：不采用"固定端口探活即复用"。注入式通道必须把目标进程身份（bundleId 加 pid 加注入 nonce）绑定到每次响应上，否则可能把输入发进错误的 App。注入还依赖调试权限，只能作为显式授权的白盒路线。

**C06 远端 fleet 有服务端 session，本地 daemon 只有连接级取消**
- 远端分配：`FleetAllocateCommand` 先用 REST 创建 session，再在这个 session 下分配设备。注释说明，这样做是因为 WebSocket 的分配不带 sessionId，在 sessions 列表里看不到（`commands/remote.go` 第 67–83 行）。
- 远端释放：要先分页扫完账户下所有 session，按 serial 和非 released 状态找到所属 session，再调用释放接口。原因是 `fleet.release` 和 `devices.list` 都不返回 sessionId（第 170–213 行）。
- 本地 daemon：
  - 监听 unix socket 并 chmod 0600（`daemon/server.go` 第 79–83 行）。
  - 空闲超时退出，`Busy` 返回 true 时不退出（第 101、152–176 行）。
  - 每个连接一次请求，`cancelOnDisconnect` 在读到任何数据或读出错时取消 ctx，但连接保持打开以便回写结果（第 186–252 行）。
- 链接：
  - https://github.com/mobile-next/mobilecli/blob/8d1203d5dd5049665c22e9bc4cfed43e9024c600/commands/remote.go#L170-L213
  - https://github.com/mobile-next/mobilecli/blob/8d1203d5dd5049665c22e9bc4cfed43e9024c600/daemon/server.go#L239-L252
- 边界：fleet 服务端闭源。ctx 取消能不能传到设备端、正在进行的手势会不会被打断，本轮没读到 dispatch 下游。
- 启发：负面推论改写为"归属可以存在于服务端，但客户端没有拿到句柄，释放只能靠反查"。新设计里，分配接口必须把租约 ID 返回给调用方，后续所有动作和释放都带上这个 ID。本机 broker 的 0600 socket 加断连取消可以采用，但它只是连接级的取消，不是设备级互斥。

### B. Android 控制（UIA2 家族）

**C07 openatx/uiautomator2：RPC 失败会重启 server 再原样重发**
- 实现事实：
  - `jsonrpc_call` 捕获 HTTPError 或 UiAutomationNotConnectedError 后，先 `stop_uiautomator`，再 `start_uiautomator`，然后用同一个 method 和 params 再调一次。没有请求 ID，也不判断方法是不是幂等。
  - 启动时识别输出里的 "already registered"，抛 AccessibilityServiceAlreadyRegisteredError；进程意外退出抛 LaunchUiAutomationError。
  - stop 的流程是 kill 后轮询 `/ping`，最多 10 秒，直到不再 pong；超时直接返回，不报错。
- 位置：`uiautomator2/core.py` 第 241–255、282–306、315–326、328–336 行。
- 链接：https://github.com/openatx/uiautomator2/blob/bad641e7a8614836833f11ee9a4e07fec1c151c3/uiautomator2/core.py#L328-L336
- 限制：如果第一次请求在设备上已经执行、只是响应超时或丢失，重发就是重复输入。HTTPTimeoutError 是不是 HTTPError 的子类决定超时会不会触发重发，本轮没读 exceptions.py。u2.jar 的设备端源码不在本仓。
- 启发：不采用透明重发。会改变状态的动作失败后，标记为"结果未知"，先观察再决定，由上层决定要不要重试。

**C08 swiftclicker：Swift 写的 Android 客户端，杀掉同类进程后重起，手势拆成多次 RPC**
- 实现事实：
  - 它是 macOS 上的 Swift 包，通过 adb 控制 Android，跟 iOS 和模拟器都无关。
  - `connect` 先 ping 现有 server 并调一次 `deviceInfo`，成功就复用，不核对 server 属于谁。
  - 新起 server 的流程：`pkill -f uiautomator` → `nohup app_process com.wetest.uia2.Main` → 固定 sleep 3 秒 → forward → ping。
  - `click`、`longPress`、`swipe` 都拆成 down、多次 move、up 的独立 `injectInputEvent` RPC，中间用客户端 sleep。
  - stop 同样是 pkill 加移除 forward。
- 位置：`Sources/SwiftClicker/Device.swift` 第 70–110、151–162、197–224 行；`ServerManager.swift` 第 132–158、255–262 行。
- 链接：
  - https://github.com/autodevice/swiftclicker/blob/bc38bfc4ce7610a6b9852b8758ca51edaa87fc2b/Sources/SwiftClicker/Device.swift#L197-L224
  - https://github.com/autodevice/swiftclicker/blob/bc38bfc4ce7610a6b9852b8758ca51edaa87fc2b/Sources/SwiftClicker/ServerManager.swift#L132-L151
- 限制：
  - `pkill -f uiautomator` 会杀掉设备上任何匹配的进程，包括别的工具的会话。
  - 中途抛错会留下只有 down、没有 up 的半截手势。源码里没有补发 up。
  - 没找到 LICENSE。
- 启发：手势应该在设备端作为一个原子事务执行，或者至少保证失败时补发 cancel/up。启动前不能盲目 pkill 抢占，必须先识别出所有者。

**C09 autodevice-js：公开实现只有云端客户端**
- 实现事实：`runs.wait` 每 3 秒轮询 `GET /test-suite-runs/{id}`，直到 status 为 completed 或 failed，默认 600 秒后抛超时。设备分配、执行和判定都在服务端。
- 位置：`packages/sdk/src/resources/runs.ts`，wait 函数在第 38–55 行附近（≈）。
- 链接：https://github.com/autodevice/autodevice-js/blob/e7dc45dc5fe998e6e8191262beb9003d40720beb/packages/sdk/src/resources/runs.ts#L38-L55
- 边界：公开代码不足，不能推断它的设备路线。和 swiftclicker 同属一个组织，不代表云端用的就是 swiftclicker。
- 启发：客户端超时只说明客户端不再等，不代表远端 run 已经停止。新设计的超时必须伴随显式的远端取消和回执。

### C. iOS 模拟器（idb，只读了模拟器投递链）

**C10 idb 的 Indigo HID：确认投递 ≠ 输入生效，已知会失效时直接拒绝**
- 实现事实：
  - transport 是 actor，发送串行。
  - `acknowledged()` 只表示"迄今为止发出的消息都已被确认投递"。
  - 源码注释说，Xcode 27（CoreSimulator-1155.4）以上，button 和 keyboard 字节投递正确但没有效果，touch 会不可预测地丢失，而且"从这里观察不到投递成功和被丢弃的区别"。所以在 `legacyInputSuppressed` 时直接抛 `legacyInputSuppressed`，不报成功，改用 DTUHID 绕过。
  - tvOS 的 touch 和显式指定 display 都直接拒绝。
- 位置：`FBSimulatorControl/HID/SimulatorIndigoHIDTransport.swift` 第 34–37、77–80、82–96、113–127 行。
- 链接：https://github.com/facebook/idb/blob/ae6f25256f48bfa48a0f302801cbc682914c2c4b/FBSimulatorControl/HID/SimulatorIndigoHIDTransport.swift#L113-L127
- 边界：FBDeviceControl 的真机链和 DTUHID 实现都没读。Xcode 27 的行为是源码注释的说法，我没有验证。
- 启发：采用"传输回执和效果确认分成两层"的结构。已知会静默失效的通道，应当在能力层直接报"不支持"，不能报成功再靠观察去补。

### D. HarmonyOS（HDC 加 5 个社区 wrapper）

**C11 HDC daemon 鉴权：安全开关决定是否直接放行**
- 实现事实：
  - `HandDaemonAuth` 在连接校验没开、`authEnable` 为假时直接 `UpdateSessionAuthOk`。
  - 客户端版本低于 3.0.0b 就拒绝。
  - 之后按状态机走 AUTH_NONE → PUBLICKEY → SIGNATURE，编译开启 `HDC_SUPPORT_ENCRYPT_TCP` 时还有可选的 TLS-PSK。
  - `persist.hdc.auth_bypass=1` 可以绕过鉴权（第 849–855 行）。
- 位置：`src/daemon/daemon.cpp` 第 849–903 行。
- 链接：https://github.com/openharmony/developtools_hdc/blob/8efffcf2fa2f5d4f997f2de8eb287432959417c8/src/daemon/daemon.cpp#L857-L903
- 边界：host 端 server 的多客户端复用模型、USB 层和 uitest 本体都不在本仓。
- 启发：鸿蒙设备的信任状态取决于设备属性，并不是一定安全的。产品需要把"本设备的 HDC 鉴权是否开启"作为准备检查项展示出来，不能默认已经加密。

**C12 hmdriver：自签 ohosTest HAP 里的 ArkTS UiTest 服务，socket 加 uuid 匹配，重连会重启 runner**
- 实现事实：
  - 用 `aa test -b … -s class ActsAbilityTest#uiTestProcess{port} -s timeout 86400000` 拉起测试 HAP，再 fport 加 hello 握手。
  - 每次请求生成新 uuid，按 uuid 过滤响应。
  - 但 `request` 外层会 `for rr in range(2)` 重试，遇到 SocketError 就 `reconnect_socket`（停掉再启动 test runner），然后用新 uuid 再发一次。`socket_send` 自身还会最多重试 3 次。
- 位置：`HMDriverClient/client.py` 第 74–131、133–180 行。
- 链接：https://github.com/mrx1203/hmdriver/blob/1736d48305995fa4acd1e6a9a31e42591cb80516/HMDriverClient/client.py#L124-L180
- 限制：uuid 只能防止串号，挡不住重复执行，因为重发换了新 uuid。另外每次重连都重启 runner。根目录没有 LICENSE。
- 启发：请求 ID 必须在重试之间保持不变，设备端还要按 ID 去重，才算真正的幂等。

**C13 hadice：官方 `uitest start-daemon singleness` 加外部 agent.so，读错误不清理连接**
- 实现事实：
  - `InitDevice` 先查 uitest 版本，选择匹配的 `uitest_agent*`（新版要求 ≥1.2.1），推到设备，启动 `uitest start-daemon singleness`。新版改用 `localabstract:uitest_socket`。
  - 写失败时会关闭并清空 rpcSock；读出错时直接 `return` 错误，既不关闭也不置空 rpcSock。
  - 完整性判断是"能解析成 JSON 并且包含 result 或 exception"，不匹配 request_id。
  - `RestartUiTest` 执行 `pkill -9 uitest`。
- 位置：`backend/hypium/device.go` 第 61–118、250–295、371–409、474、517–549 行。
- 链接：https://github.com/HuolalaTech/hadice/blob/c81d1bfb59292c1fcc34ba06958db380c1ef2ea1/backend/hypium/device.go#L371-L409
- 限制：读超时以后，迟到的响应会留在同一条连接里，被下一个请求读到，形成错位。这是我从代码推出来的风险，没有运行验证。agent.so 是外部二进制。
- 启发：响应必须按请求 ID 关联。读超时后应当废弃整条连接，并把该请求标为结果未知。

**C14 hmnextauto：同一个 singleness 底层，单次 recv，release 幂等**
- 实现事实：
  - `_UITestService.init` 先 `kill -9` 所有 singleness 进程，再推 `/data/local/tmp/agent.so` 并启动 daemon。
  - `_recv_msg` 只调一次 `recv(4096)`，源码自己标了 FIXME；超时返回空串。
  - `_invoke_tracked` 用时间戳当 request_id，加 `_io_lock` 串行，但不校验响应的 ID。
  - `release` 用 `_released` 保证幂等。解释器正在退出时只关 socket，跳过 `fport rm`。
- 位置：`hmnextauto/_client.py` 第 70–86、104–124、148–196、203–281 行。
- 链接：https://github.com/ziguiway/hmnextauto/blob/18f2cd59c4c8ea561c49f2c9f7e99f4cd58cc7e2/hmnextauto/_client.py#L70-L124
- 启发：采用"幂等 release"，同时要让未完成的清理（比如被跳过的 fport rm）显式可见。

**C15 appium-harmonyos-driver：核心在外部 npm 包**
- 实现事实：`createSession` 调用 `UiDriver.connect(caps)`，`deleteSession` 调用 `this.driver?.disconnect()`，都来自 `hypium-driver`。
- 位置：`lib/driver.ts` 第 15、217、246 行。
- 链接：https://github.com/zhihu/appium-harmonyos-driver/blob/025ddf92f040d40d300dd73a0febade5a833df68/lib/driver.ts#L205-L246
- 边界：重试、去重、身份这些都在 hypium-driver 里，本仓没有，不做判断。

**C16 hon-cli：无常驻 agent，每个动作一次 `hdc shell uitest …`**
- 实现事实：
  - `layout` 和 `screenshot` 把结果写到带 pid 和时间戳的远端临时文件，`recv` 拉回后在 `finally` 里删远端和本地临时文件。
  - `tap` 先 dump 布局、解析节点，再执行 `uiInput click`。
  - `wait` 每 250ms 重新 dump 一次。
- 位置：`src/session.mjs` 第 9–12、23–44、51–63、65–86、88–97 行。
- 链接：https://github.com/mao026/hon-cli/blob/ec8a1af074800b08eb35dda3aa8697b14cb75f81/src/session.mjs#L23-L63
- 限制：dump 和 click 之间有时间差，界面可能已经变了；没有设备端会话可供释放。
- 启发：无状态 CLI 路线清理简单，没有残留 daemon，但慢，而且不是原子操作。适合作为低频观察和兜底通道。

鸿蒙部分归并：
- hadice、hmnextauto，以及大概率 appium-harmonyos-driver（经 hypium-driver，未证实）走的是同一个 `uitest start-daemon singleness` 加 agent.so 的 hypiumApiHelper 协议，只是同一底层的不同 wrapper。
- hmdriver 是另一条路线：自签测试 HAP 里调用 @ohos.UiTest。
- hon-cli 是第三条：直接调 uitest CLI。
- 三条路线都依赖 HDC 信任（C11）。前两类在启动时都会 kill 掉现有的 uitest，属于独占式抢占。

### E. Benchmark 与 oracle

**C17 AndroidWorld：程序化 oracle 依赖 adb root 和 App 私有数据库**
- 实现事实：
  - TaskEval 定义了 `initialize_task`、`is_successful`（返回 float）、`tear_down` 三个钩子（`task_evals/task_eval.py` 第 142、166、182 行）。
  - expense 任务的数据在 `/data/data/com.arduia.expense/databases/accounting.db`（`single/expense.py` 第 32 行）；初始化时表不存在就执行 `ExpenseApp.setup`（第 63–66 行）。
  - SMS、VLC、OpenTracks、Calendar 等任务同样读 `/data/data/...`。
  - `set_root_if_needed` 先 `whoami`，不是 root 就 `adb root`（`env/adb_utils.py` 第 1752–1769 行）。拉文件也要先拿 root（`utils/file_utils.py` 第 309、335 行）。
- 链接：
  - https://github.com/google-research/android_world/blob/30583e22b9fbb8f32f109d3214153517b6f9b8e4/android_world/env/adb_utils.py#L1752-L1769
  - https://github.com/google-research/android_world/blob/30583e22b9fbb8f32f109d3214153517b6f9b8e4/android_world/task_evals/single/expense.py#L63-L66
- 限制：`adb root` 只在 userdebug/eng 镜像或模拟器上可用，而且要求知道 App 的 schema。sqlite_validators 的比对逻辑和 snapshot reset 只抽样读了。
- 启发：采用"oracle 是独立于 agent 的程序化检查器"这个结构，但证据来源要按权限分级：App 白盒钩子、后端 API、root 数据库，各自标明前提。在普通真机和第三方 App 上，这类 oracle 默认不可用。

**C18 android_world_benchmark：finish_task 只是模型自述**
- 实现事实：`finish_task(success: bool)` 只返回字符串 `Task completion acknowledged: Success/Failed`。
- 位置：`task_completion_server.py` 第 20–27 行。
- 链接：https://github.com/babelcloud/android_world_benchmark/blob/f788f4eb3cb91213b532112c9874e7d1d7eb796a/task_completion_server.py#L20-L27
- 边界：run.py 有没有另外调用 AndroidWorld 的 `is_successful` 做外部评分，本轮没读，不能断定最终分数就是模型自报。
- 启发：模型的 finish 只能算一条事件，不能当作结论。

### F. 探索与传统测试

**C19 Kea2：属性测试，前置条件由静态检查器判断，执行按概率和次数上限抽样**
- 实现事实：
  - `getCheckableProperties` 把一个静态 u2 驱动注入测试对象，逐个执行 `@precondition`。找不到节点视为不满足，其他异常抛 KeaRuntimeError。
  - 然后取一个随机数 `u ~ U(0,1)`，过滤掉 `@prob < u` 的属性，以及执行次数达到 `@max_tries` 的属性。
- 位置：`kea2/keaUtils.py` 第 594–642 行；LICENSE 第 6–8 行。
- 链接：https://github.com/ecnusse/Kea2/blob/a294f566527aacf629a0793c53e70fb020824d0e/kea2/keaUtils.py#L594-L642
- 边界：invariant 的执行、teardown.py、和 Fastbot 的联动只看了入口。
- 启发：这是一条和 LLM 不同的路线：前置条件、交互、后置断言都由人写成可执行属性，探索器只负责到达状态。新产品可以把"业务不变量"做成一等公民。许可只限内部使用，不复用代码。

**C20 Fastbot：覆盖导向的 SARSA 探索，模型可跨轮复用**
- 实现事实：
  - 奖励 = 动作到达未访问 activity 的概率除以 `sqrt(动作访问次数+1)`，再加上新状态期望除以 `sqrt(状态访问次数+1)`。不在复用模型里的新动作奖励记为 1。
  - N 步 = 5。
  - 有 `loadReuseModel` 和 `saveReuseModel`。
- 位置：`native/agent/ModelReusableAgent.cpp` 第 62–96、443、508 行。
- 链接：https://github.com/bytedance/Fastbot_Android/blob/d057b99115caf0c315d2b3bd6950326f3a51045c/native/agent/ModelReusableAgent.cpp#L62-L96
- 限制：目标是 activity 覆盖，不判断业务对错。状态抽象和 monkey 层没读。
- 启发：探索阶段可以用覆盖奖励，不调用模型，而且能复用。但"覆盖了"不能被当作"通过了"。

**C21 SoloPi：录制回放，错误交给 provider 决定是否中止**
- 实现事实：`stepAction` 从 provider 取步骤（null 视为结束）→ `processOperation`，返回非 null 字符串即为错误 → `provider.reportErrorStep` 决定是否阻塞。CHECK_NODE 是显式的检查动作。
- 位置：`CaseReplayManager.java` 第 704、765–799 行。
- 链接：https://github.com/alipay/SoloPi/blob/65a31a8a2266de1f8f786654d8cdf35c58b69d84/solopi-app/app/src/main/java/com/alipay/hulu/service/CaseReplayManager.java#L765-L799
- 边界：无障碍注入层和录制端没读。
- 启发：录制出的步骤加显式检查节点，是确定性回放路线。"失败后继续还是中止"应该是用例策略，而不是隐藏在执行器里。

**C22 GAutomator：游戏引擎内的 SDK 白盒，socket 出错会重发**
- 实现事实：`send_command` 发送带长度前缀的 JSON 到引擎 SDK 端口 27018。`socket.timeout` 会重连后抛 WeTestSDKError，不重发；`socket.error` 会 sleep 1 秒、重连，然后在循环里重发，共 2 次。
- 位置：`GAutomatorAndroid/wpyscripts/common/socket_client.py` 第 20、101–127 行。
- 链接：https://github.com/Tencent/GAutomator/blob/2d61ec1487e1790ea11634e2fd69de6631b16e2b/GAutomatorAndroid/wpyscripts/common/socket_client.py#L101-L127
- 边界：引擎侧 GAutomatorSdk 和 iOS 的 wt-wda 没读，LICENSE.txt 也没读完。
- 启发：白盒 SDK 能拿到引擎对象树，这是截图和无障碍树都拿不到的东西，但要求被测 App 集成 SDK。超时不重发、连接错误重发，这个区分是对的，只是连接错误本身也可能发生在服务端已经执行之后。

### G. 模型与 agent 框架

**C23 UI-TARS：仓库只有动作解析**
- 实现事实：`parse_action_to_structure_output` 把模型文本解析成结构化动作，`parsing_response_to_pyautogui_code` 把 `finished` 映射为字符串 `DONE`。
- 位置：`codes/ui_tars/action_parser.py` 第 146、279、493–494 行。
- 链接：https://github.com/bytedance/UI-TARS/blob/582f3a7ea5d285ee8ed9e2e84048d1ab01453c49/codes/ui_tars/action_parser.py#L486-L494
- 边界：公开实现不足，没有执行器、权重和评测。

**C24 Mobile-Agent-E：成功由 Planner 的子目标文本决定**
- 实现事实：
  - Reflector 把每个动作打成 A（符合预期）、B（错误页）、C（无变化），其他值抛 ValueError（第 939–972 行）。
  - 连续 B/C 达到阈值会升级给 Manager，或者终止（第 599–601、706–711 行）。
  - `current_subgoal` 里出现 "Finished" 时写 `finish_flag: success` 并返回，同时用模型更新 tips 和 shortcuts（第 753、799–818 行）。
- 链接：https://github.com/X-PLUG/MobileAgent/blob/11cea575561fb7800b5fb6b6cafa56f7a91de11f/Mobile-Agent-E/inference_agent_E.py#L799-L818
- 边界：v3、v3.5、GUI-Critic、UI-S1 没读。
- 启发：A/B/C 动作反思可以作为结构化观察信号；"Finished" 字符串不能作为通过依据。

**C25 AppAgent：FINISH 动作直接置完成**
- 实现事实：循环最多 `MAX_ROUNDS` 轮，模型输出 `FINISH` 就把 `task_complete` 设为 True（`scripts/task_executor.py` 第 110–112、142、219–220、286 行）。
- 链接：https://github.com/TencentQQGYLab/AppAgent/blob/2c1900422caf6f9e94e96d5dd984b530e5a5fbf8/scripts/task_executor.py#L142-L220
- 边界：self_explorer 生成的控件文档链路没细读。

**C26 droidrun/mobile-jev：本地 studio 只做同源防护，设备在云端**
- 实现事实：
  - `checkRequest` 只允许 Host 为 localhost 或 127.0.0.1，拒绝跨站 Origin，POST 必须带 Origin。没有用户鉴权。
  - `createStore` 用 spawn 起 web-runner 子进程。
  - `MobilerunDevice` 默认 `https://api.mobilerun.ai/v1`。
- 位置：`apps/jev-engine/server/store.mjs` 第 12–25 行；`scripts/mobile-agent/device.mjs` 第 191–215 行。
- 链接：https://github.com/droidrun/mobile-jev/blob/395fc222beac4f059f9a0beb337d114a2b066e99/apps/jev-engine/server/store.mjs#L12-L25
- 边界：mobile-agent 的循环、input-verification 和完成判定没读，所以不对它的 oracle 下结论。
- 启发：本机 UI 的 Host/Origin 检查可以作为最低限度的防 DNS rebinding 措施，但不能代替本地鉴权。

**C27 jev-mobile：DONE 必须经过独立 goal gate**
- 实现事实：
  - gate 判定 `satisfied=True` 时，就算模型想继续也结束（`done_by_goal_gate`）。
  - 模型输出 DONE 但 gate 判 False 时，执行 WAIT 后重判，最多否决 2 次（`MAX_DONE_VETOES`）。
  - gate 本身是 Jev 模型输出的 `goal_probability`。
- 位置：`jev_mobile/aw_agent.py` 第 32、356–371 行。
- 链接：https://github.com/xinwang-nwpu/jev-mobile/blob/6e42e119120166a53351e7bf00e0ac9b1e098f26/jev_mobile/aw_agent.py#L356-L371
- 限制：否决次数用完之后怎么处理，以及 device.py 里"语义比较后才接受 DONE"的逻辑，本轮没读完。
- 启发：这是本批里唯一把"执行者说完成"和"判定者认为达成"分开的实现，但判定者仍然是模型。新产品应当在这一层接入程序化 oracle，模型判定作为补充。

### H. 设备管理与产品底座

**C28 STF：设备端 group 插件实现所有权的 join、keepalive 和自动 leave**
- 实现事实：
  - `join` 记录 owner 和超时时间（默认 `groupTimeout`）。
  - `keepalive` 续约。
  - `leave(reason)` 取消订阅，并广播 `LeaveGroupMessage`。
  - channel 超时触发 `leave('automatic_timeout')`，设备消失触发 `leave('device_absent')`。
- 位置：`lib/units/device/plugins/group.ts` 第 60–125、207–214 行。
- 链接：https://github.com/DeviceFarmer/stf/blob/be79c0c9546ceb2da761c9ff2ada29d68c1f5f23/lib/units/device/plugins/group.ts#L97-L125
- 边界：原报告说 API 层 5 秒内收不到 Join 就返回 504，本轮在 `lib/units/api` 下没有 grep 到 504 或 JoinGroupMessage，这条未复核，作为未证实处理。画面、输入插件、provider 和 VNC 都没读。
- 启发：所有权放在设备侧，并带租约超时，这一点采用。STF 是多用户农场（ZeroMQ 加数据库加 provider），整套架构不适合本机产品。

**C29 lamda：公开的只有客户端锁 API**
- 实现事实：`LockStub.acquire_lock(leaseTime=60)`、`refresh_lock` 和 `release_lock` 只是转发 gRPC 调用；docstring 写"忙则抛出"。
- 位置：`lamda/client.py` 第 2084–2110 行。本轮 grep 没有找到 Servicer 实现。
- 链接：https://github.com/firerpa/lamda/blob/a980a38130ba00711311e509e3009301e8ff705a/lamda/client.py#L2084-L2110
- 边界：服务端闭源，或者在本归档中没有。租约语义、互斥和断连后的行为都没法验证。
- 启发：API 形状（带租期获取、续约、释放）可以参考，可靠性证据为零。

**C30 agent-qa：本地 Appium 加 LLM 逐步验证，步骤失败即中断，teardown 必跑**
- 实现事实：
  - iOS 会话连接 `AGENT_QA_APPIUM_URL`，默认 `http://localhost:4723`（`packages/ios/src/session.ts` 第 9 行）。
  - `LLMVerifier.verify(step, before, after, action, screenshot)` 用结构化输出让模型判定，`maxRetries: 0`，空输出直接抛错（`packages/core/src/agent/verifier.ts` 第 23–80 行附近）。
  - live-session 里步骤结果是 failed 或 cancelled 就 break，teardown 钩子总会执行；最终状态为 cancelled，或 failed（步骤失败或 teardown 失败），否则 passed（`packages/dashboard-server/src/live-editor/live-session.ts` 第 1060–1095 行）。
- 链接：https://github.com/vostride/agent-qa/blob/22636e183bb4ee4528bf90db676837369a498e8f/packages/core/src/agent/verifier.ts#L23-L80
- 边界：asserter.ts、hooks 和 dashboard 的 Appium 所有权管理只看到了测试文件名，没细读。许可是 FSL，只读，不复制实现。
- 启发：teardown 失败也算整体失败，这条采用。逐步由 LLM 验证只能算模型判定。

## 3. 对第一版（偏 WDA/LLM/宿主）设计的影响

### 真正不同的控制路线

| 路线 | 代表 | 前提 | 关键风险 |
|---|---|---|---|
| 测试框架 runner（XCTest 或 UiAutomation/UiTest 服务） | WDA（Appium、go-ios、pymobiledevice3）、u2.jar（uiautomator2、swiftclicker）、uitest singleness（hadice、hmnextauto）、ohosTest HAP（hmdriver） | 签名或安装 runner；开发者模式、配对、信任；iOS 在 macOS 外需要预装加 RemoteXPC | 静默重发、半截手势、启动时 pkill 抢占（C07、C08、C12–C14） |
| 无常驻 CLI | hon-cli | 只需 HDC 信任 | 慢，非原子 |
| 进程注入白盒 | mobilecli iOS agent | 调试权限，debugproxy | 连错 App；detach 后残留（C05） |
| 集成 SDK 的白盒 | GAutomator | 被测 App 集成 SDK | 只覆盖自家 App |
| 模拟器 HID | idb | 只限模拟器 | 投递成功不等于生效（C10） |
| 云端或农场 | autodevice、mobilecli fleet、Mobilerun、STF | 远程账户和网络；数据出本机 | 超时不等于停止，句柄缺失（C06、C09） |

同一底层的薄 wrapper 不能算多种能力：
- Android 的 uiautomator2 和 swiftclicker 是同一底层。
- 鸿蒙的 hadice、hmnextauto，大概率还有 appium-harmonyos-driver，是同一底层。
- iOS 的 go-ios 和 pymobiledevice3 驱动的都是同一个 XCTest runner。

公开实现不足的：autodevice-js、lamda、UI-TARS（只有 parser）、appium-harmonyos-driver（在外部包），以及 mobilecli、Mobilerun 的服务端。

### 判定路线

| 判定来源 | 代表 | 前提 |
|---|---|---|
| 程序化 oracle | AndroidWorld | root 加 App schema |
| 人写属性/不变量 | Kea2 | 白盒知识，许可只限内部使用 |
| 录制检查点 | SoloPi CHECK_NODE | 稳定的选择器 |
| 覆盖奖励 | Fastbot | 不判断对错 |
| 模型自述或模型判定 | MobileAgent、AppAgent、UI-TARS、benchmark、agent-qa、jev-mobile 的 gate | 无额外前提，但不独立 |

### 对第一版的反驳

1. WDA 不是 iOS 唯一的底座。注入和模拟器 HID 是不同路线，只是权限前提更高。即使继续用 WDA，准备阶段也必须单独建模签名、安装、信任和版本检查（修正 3）。
2. 宿主层可以有归属：mobilecli fleet 和 STF 都有。问题在于句柄没有回到调用方，以及只在连接级取消。新 broker 应当发租约 ID，在设备侧续约，并在接管前证明旧通道已终止。
3. 宿主层不能透明重试。请求 ID 跨重试保持不变，加设备端去重，否则状态变更类动作失败一律记为结果未知。
4. 以 LLM 为中心的完成判定，需要让位给分级 oracle：App 白盒钩子、后端 API 或 root 数据库这类程序化检查优先，其次是属性和检查点，最后才是模型判定，并且每一级都标注它的前提。

## 4. 下一轮设计输入（只列合同，不实施）

- 范围：本机 broker、能力探测与准备、动作通道、oracle 分级。
- 合同：
  - lease：acquire 返回 leaseId；之后每个动作带 leaseId 和 requestId；takeover 必须附带旧通道已终止的证据。
  - action 回执分三种状态：已投递、已观测生效、结果未知。
  - oracle 结果必须写明证据来源和权限前提。
- 主要风险：
  - iOS 准备链依赖平台版本。
  - 鸿蒙的 singleness 抢占不可协商。
  - 程序化 oracle 在第三方 App 上缺位。
  - 第 0 节里的许可限制。
- 验收检查：
  - 静态阶段：每个通道适配器都有"重试是否重发"和"失败是否释放"的明确表述。
  - 动态阶段：等真机验收恢复后再做（已延期），本轮不宣称通过。

C_CONTINUATION_COMPLETE
