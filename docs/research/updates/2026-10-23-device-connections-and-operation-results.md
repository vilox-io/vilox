# 三端设备连接、无线调试与操作结果恢复

本轮由当前 Codex 主线程核对上游及 Vilox 源码并形成设计。子代理早期材料只作定位线索；结论以主线程选读的固定提交、路径和范围为依据。**这是待实施方案，本轮没有修改产品代码、运行设备或证明性能达标。** 不以项目数量或上游宣传分数宣称优于同类产品。

研究起于 2026-10-23，整理延续至 2026-10-24，America/Los_Angeles；取回记录使用 UTC。逐仓提交、选读范围、判断、当前代码依据及检查边界见 [来源记录](2026-10-23-device-connections-and-operation-results.sources.json)。本报告是连接与结果恢复专项，不替代 [产品总体架构](../../FINAL-VILOX-ARCHITECTURE.md)。

2026-10-24 的最终取舍已收敛到[总体架构 §4.1](../../FINAL-VILOX-ARCHITECTURE.md#41-设备连接与执行最终方案2026-10-24实施中)，已获用户确认，正在实施，尚未完成验收。本报告保留研究过程与事实；具体实施以该节定稿为准，尤其 iOS 复用现有 CoreDevice 优先、Harmony 使用有界文件记录，以及 Go/原生两端配套连接复用，不另维护第二套最终方案。

## 1. 结论与替换边界

保留一个稳定的设备记录、一个设备输入通道和 Engine 操作权威。将现在纠缠在 preparation 中的临时调试连接，改成可自动重建的设备连接；将已有原生结果记录与平台工具结果收敛成同一套操作查询合同。**重建连接不重放动作；查到原操作结果后再决定当前用例如何继续。**

这不需要另起一个设备服务、增加第二个调度者，或让使用者管理连接编号、开机编号。Mac、Web、CLI、MCP 仍访问同一个 Engine；单独安装、启动 App 不要求测试工作区或 UI Runner。三端执行器同步更新，不保留旧协议入口、旧请求分支或两套恢复机制。

需要替换的是连接所有权和结果恢复的组合方式，不是宣布原有能力全部无效：稳定 DeviceID、每设备串行输入、原生动作记录、独立 App 管理和平台执行器都有保留价值。

## 2. 这轮实际查了什么

- 对原有登记及本轮补充共 **134 个公开项目**检查远端默认分支 HEAD，全部取得回执；相对已有可比记录，49 个 HEAD 有变化。登记为 136 条仓库引用，已知别名仍合并，5 项内部／业务参考仍独立保留。没有重新扩大到用户已排除的云端会话。
- 选取 **30 个项目**研究本主题：28 个取回固定提交的归档并筛选源码，Airtest／Poco 的归档下载失败，改取同一固定提交的 7 个选定文件。取回归档不等于读完整个仓库，DITING 本轮仅核对定位。
- 额外取回 Vilox 已固定的 `go-ios v1.3.2` 的 6 个文件，选读 USBMux Connect 和释放底层连接的实现；同时选读较新 HEAD。另取回 `hypium-driver` 的 npm 发布包，阅读 JavaScript 连接／RPC 实现，没有执行其中代码或二进制。
- 没有安装上游工具，没有执行上游测试、改变 ADB/HDC、重启手机或启动新模拟器。这里不产生新的设备验收结论。

### Android 与通用设备框架

| 项目 | 本轮确认的机制 | 对 Vilox 的判断 |
| --- | --- | --- |
| adbutils、uiautomator2 | 经所选 ADB transport 直接打开设备 TCP／localabstract 流；HTTP 不必依赖一个 host forward。uiautomator2 通信失败后会重启服务并重发原 RPC | 采纳直接流和当前 transport 解析；不照搬动作重发 |
| Maestro | 单个 AndroidDeviceConnection 拥有 dadb 与延迟创建的 gRPC 通道；自定义 socket factory 打开设备流；区分设备通道失效和操作失败 | 采纳单一连接所有者、按需通道与错误分类；其 liveness probe 有探测 ADB server 而非目标手机的边界 |
| Appium ADB／UiAutomator2 driver | 显式分配 forward、启动 instrumentation、等待 status；启动重试和动作请求分开。ADB 包装器对部分错误会重发原命令 | 启动与动作恢复分离；不能把文本匹配的重试视为动作未执行证明 |
| ARTEMIS | 按 serial 保存 helper session；transport 变化重建转发，健康服务复用；读取可修复连接后重读，动作在传输错误后不直接重发 | 采纳设备级连接修复和读写区分；不搬入额外 token 流程、停止其他框架服务或全局 ADB 重启策略 |
| AndroidWorld／AndroidEnv | 模拟器环境可以恢复 a11y 读取；部分 gRPC 装饰器重连后重新调用，覆盖状态改变接口 | 吸收读取恢复；不能将模拟器环境重建等同于真机恢复，也不能据此证明不重复输入 |
| Airtest／Poco | Airtest iOS 为多种方法套 session 重试；Poco 探测并复用 instrumentation，也拥有 forward 和保活线程 | 借鉴健康复用；不照搬通用重发、固定 sleep 或杀掉其他执行器 |

直接流的含义是复用 ADB server 提供的服务流，不是在 Vilox 中重写 USB 驱动。它能消除一类 host 端口占用／转发遗失问题，**不能阻止 USB 硬件错误，也不自动证明更低延迟**。[adbutils 实现](https://github.com/openatx/adbutils/blob/2382f08ba9394c6a3410ed25ffb89c02801850ec/adbutils/_device_base.py#L574-L610)、[Maestro 通道](https://github.com/mobile-dev-inc/maestro/blob/436309bdbd0aca29450a3f0c7fcf8bbe9c3ab027/maestro-client/src/main/java/maestro/android/AndroidDeviceConnection.kt#L50-L108)。

### iOS

| 项目 | 本轮确认的机制 | 对 Vilox 的判断 |
| --- | --- | --- |
| libusbmuxd | UDID 与不透明连接 handle 分开；`usbmuxd_connect(handle, port)` 返回服务 socket；iproxy 是可选的本机监听包装 | 可直接持有服务流，无须为每台手机另起 iproxy；连接 handle 不能作为长期设备 ID |
| go-ios | USBMux Connect 可释放为双向连接；CoreDevice/RSD 隧道、用户态隧道、pairing 和 XCTest 启动各有生命周期 | 当前依赖版本已有基础 Connect 能力，不能为采用直接流就先盲目升级；新 HEAD 的隧道策略也不能未经对照就采用 |
| iphone-use | UDID 与 USB／CoreDevice tunnel／Network／LAN 路径分开；区分 `not_sent`、`unknown`，批次保留已完成步骤 | 采纳传输路径与动作结果分离；其 USB 已列出但连接失败时会直接返回错误，并非当次自动切 Wi-Fi |
| iCTRL | 常驻 XCTest 服务，UI 工作串行，非 UI 诊断另走通道；watchdog 回复超时后底层 XCTest 仍可能运行 | 采纳忙闲与诊断分离；不能把超时当取消，也不以方法日志代替按操作 ID 查询结果 |
| Appium XCUITest／WDA | 按 UDID 汇总连接、管理本地转发和 Runner；WDA 点击、输入、启停主要返回当前调用响应 | 借鉴 Runner／路由分层；status 不是设备开机证明，当前 App 状态不是原启停操作的结果回执 |
| idb | SimulatorAX 明确区分 nothing-written、reread-first、idempotent、outcome-unknown | 采纳错误语义；这是所读模拟器模块，不能冒充相同真机实现已经验证 |
| pymobiledevice3／tidevice | 设备识别、USB／Network、隧道和 WDA keeper 分开；可重建通道或重新拉起 Runner | 传输恢复、执行器恢复、手机重启必须区分；PID 或无等待的 kill 调用不是完整终止回执 |

iOS 真机可以走 USBMux 服务流，较新系统还涉及 CoreDevice／RSD 与实际可用隧道；iOS 模拟器走 CoreSimulator／本机端点，不能强套 USBMux。签名、Developer Mode、系统 Trust 仍是 Apple 的平台前提，不能由连接设计取消。[USBMux 公共接口](https://github.com/libimobiledevice/libusbmuxd/blob/93eb168bf6b07472d17781328c21df0c60300524/include/usbmuxd.h#L169-L229)、[Vilox 固定版本中的 Connect](https://github.com/danielpaulus/go-ios/blob/2fb34682ef12db97c9fafdf99f1dd1d3522604ad/ios/connect.go#L40-L55)。

### HarmonyOS

| 层次／项目 | 本轮确认的机制 | 对 Vilox 的判断 |
| --- | --- | --- |
| 官方 HDC host／daemon | host 按 connectKey 维护目标；USB 使用 serial，TCP 使用 IP:port；sessionId 和 channelId 是不同层次的临时标识 | connectKey、session、设备身份不能混为一个值；USB 与 Wi-Fi 同机归并须另有实际设备身份依据 |
| HDC forward | `fport/rport` 管理端点；session 释放会清理对应 forward。USB 自动重新发现；TCP 使用当前端点重新 tconn | 由连接所有者自动检查、恢复本项目映射；不要求用户理解 fport，不重装执行器，不把重连写成重启手机 |
| ArkXtest UiTest | 设备内 CommonEvent／IRemoteObject IPC；接收 API、对象引用和参数，单 transactor 不允许并发 API；对端死亡进入 disconnected | UiTest IPC 与 HDC 不是同一层。同步 IPC 返回不提供断线后按旧动作 ID 查询的历史结果 |
| Appium Harmony driver | session 委托 hypium-driver；自身显式 fport 路径还包含 WebView DevTools | WebView 路由修复不能代表所有 native 操作恢复 |
| hypium-driver 发布包 | JavaScript 初始化 agent、创建 TCP→TCP／localabstract 的 fport、缓存 socket；有 request_id，未见通用原结果查询；设备 agent 为预编译 `.so` | 只借鉴能力选择和暖连接。不能复制其固定等待、全局 killall、首个 data 块即作完整响应等策略；`.so` 的内部语义本轮不可核实 |

HDC 官方公开命令和所读实现提供端点转发；**本轮没有确认一个受支持、可直接交给 Go 使用的“无本机端点设备 TCP 流”公共接口**。HDC 内部存在复用 channel 不等于对外承诺该 API。首选仍是官方 HDC 加受管理的 fport，不为追求表面统一自研私有 HDC 协议。[HDC 转发说明](https://github.com/openharmony/developtools_hdc/blob/8efffcf2fa2f5d4f997f2de8eb287432959417c8/README_zh.md#L202-L222)、[session 释放清理 forward](https://github.com/openharmony/developtools_hdc/blob/8efffcf2fa2f5d4f997f2de8eb287432959417c8/src/host/server.cpp#L483-L514)。

这里的远端 HEAD 不代表本机 HDC 或厂商手机正在运行同一构建。实施时还要绑定所用官方工具版本和实际设备后端，不从上游 host 的代码推断厂商系统中所有 daemon 的行为。

API 26 公共 UiTest 与较低版本 extension 是系统能力适配，不能靠升级构建 SDK 便宣称 API 22／23 已验收。两种后端必须实现同一 Vilox 操作合同，分别列出实际系统版本、执行器包和运行证据；不保留历史请求兼容层。

### 其他连接与会话参考

| 项目 | 本轮选读结论 |
| --- | --- |
| agent-device | 本机 daemon 的 socket→HTTP 自动切换仅允许在明确尚未写请求时发生；写入后取消标记 unknown。名为 dispatch ledger 的实现是请求内存计数，并非持久结果库 |
| MobileNext mobilecli／mobile-mcp | MCP 包装 mobilecli，CLI 复用设备服务；部分 unreachable 错误重建后重发，timeout 不重发。HTTP 非 timeout 错误仍可能发生在派发后，不能据此认定安全 |
| MobileRun／Portal | 明确多机 serial 选择；Portal 反向 WebSocket 能重连，动作可能在旧 socket 关闭后完成而结果发送被跳过。请求相关 ID 与可查询的终态记录是两回事 |
| scrcpy | 流连接建立、reverse→forward 和退出清理明确；连接断开会结束这次流。剪贴板 ACK 不能扩展为每个触摸都有结果 ACK |
| STF | 事件驱动设备发现、每设备 worker、在线时拉起 worker，部分占用可保留；占用恢复不等于旧动作结果恢复 |
| DITING | 当前 HEAD 自述为自主渗透测试工作台。本轮只做定位核对，不拿它充当移动 USB／Wi-Fi 驱动的实现依据 |

## 3. 主线程对现状的核对与纠正

本次现状依据是 `main@10c23dac7f1f9a41fa3588143b15015d4d48fd0a` 的**工作区实际文件**，不是声称 HEAD 已包含全部未提交变更。各相关文件内容指纹保存在来源记录。

| 位置 | 当前事实 | 应保留／替换 |
| --- | --- | --- |
| Android discovery、Authority inventory | 物理设备用平台稳定身份，模拟器用 AVD 实例路径；已有 DeviceID 可复用 | 保留稳定设备记录，不把 transport_id 当手机身份 |
| Android preparation、通用 Reattach | preparation 保存旧 transport／forward；通用 Reattach 只拨原 endpoint 并检查 hello，不负责恢复 Android 丢失的 forward | 替换为独立连接生命周期，避免同一手机返回却只能走重启恢复 |
| Harmony Reattach | 已有明确的本项目 fport 恢复、进程／后端核对 | 保留有效能力并归入连接适配器，不再称三端都没有恢复能力 |
| 三端 Journal | 已有动作接收、派发、完成和重复 ID 检查 | 在原实现上收敛合同、增加定向结果查询，不再堆一套日志或重试表 |
| Android 测试 App 启停 | host ADB 直接执行，再检查 transport；普通 launch／terminate 不属于 `nativeLifecycleOperation` 的持久 producer 路径 | 这是明确缺口。将实际执行 producer 的结果接入共同操作合同，不能只在重连后再执行一次 am 命令 |
| 独立 `device.app.*` | 已有持久 AppOperation 及结果查询，且无需 Test Runner | 保留独立使用能力，统一结果字段／查询语义；不是“所有 App 操作都没有记录” |
| Orchestrator | 持久 unknown 会 fence 设备，调度器检查到 fence 会停止后续同机用例；当前 attempt 的清理仍可继续报错 | 不能再笼统声称没有熔断。采集失败、清理失败和跨设备错误须按 run/attempt 事件分别归因 |
| ProbeControl | 当前 healthy hello 已经不读取完整历史 Journal | 不把旧版全量 heartbeat 的结论安到当前源码 |
| 原生记录热路径 | Android admission 两次遍历历史 JSON；iOS admission 执行 integrity_check 并扫描 entries；完整 journal proof 还包含全量历史与校验 | 定向索引查询、常数级忙闲状态和有界记录；移除与正确执行无关的历史哈希／证明链，不能断言这已解释所有 CPU 峰值 |

另发现并纠正了证据边界：早期源码筛选没有提取 `.gn`，所以“未取到 BUILD.gn”不能写成“上游没有 BUILD.gn”。主线程已从同一归档补读 HDC 根 BUILD.gn：host 为 C++，daemon 按产品配置存在 C++／Rust 分支。本报告不拿 C++ 的内部行为无条件证明所有厂商系统镜像相同。

## 4. 目标分层与唯一所有者

```text
Mac / Web / CLI / MCP / 测试作者运行时
                     │ 同一 Engine API
                     ▼
                  Vilox Engine
       设备记录 · 连接管理 · 操作状态 · 测试与报告
           │                    │
           ▼                    ▼
   每设备一个连接所有者       每设备一个动作通道
   Android ADB 流             UI 原生执行器
   iOS USBMux/CoreDevice      或平台工具 producer
   Harmony 受管 HDC 映射      │
           └────────────── 同一操作 ID 与结果查询

   抓包 / Mock 会话独立管理，不随 UI 载体切换而清空
```

| 对象 | 生命周期与作用 |
| --- | --- |
| Device | 真实手机或模拟器实例；重插、换 IP、正常重启不创建另一台设备 |
| Connection | 可替换的 USB／Wi-Fi 载体、临时 handle、路由和本项目映射；由连接管理器独占创建与关闭 |
| Executor | 实际执行 UI 操作的进程与串行通道；可与连接各自重建。安装／枚举 App 可使用平台工具而不启动 UI Runner |
| Operation | Engine 接受的一次命令及其原始结果；执行 producer 负责真实接收／完成事实，Engine 负责展示和业务判定 |

三端共用连接能力接口和操作语义，不共用一段伪通用的 USB 协议。Go 传输适配器负责解析当前端点、拨流、取消等待和回收本项目资源；不负责业务断言、Mock 状态或测试选择。连接恢复与人工 Stop 使用不同状态，不能每次断网就改变执行取消代次。

## 5. 三端连接与无线调试

| 平台 | 物理设备 | 模拟器 |
| --- | --- | --- |
| Android | 稳定平台身份→当前 ADB transport→直接设备服务流。无线调试复用官方 pairing／connect／发现，不用 IP 当设备身份 | 固定 AVD 实例身份→当前 emulator transport；不把 emulator-端口视为实例身份 |
| iOS | 稳定 UDID→当前 USBMux handle 或经核实的 CoreDevice 路由；可用路径变化后重新拨流。不能默认 USBMux Network 条目能连所有 Runner 端口 | CoreSimulator UUID→当前启动状态／本机 Runner 端点；独立适配，保留本机 XCTest 启动路径 |
| Harmony | 可靠平台身份→当前 HDC connectKey→本项目 fport／服务；旧 session 失效后重建映射。Wi-Fi 使用当前实际 tconn 端点 | 官方实例身份→当前 HDC TCP 目标；端口变化只改变载体 |

设备已重新出现在官方枚举中后，由设备级恢复流程选择路径、建立服务连接、轻量检查执行器、查询悬而未决的操作。一个设备只运行一个恢复流程；新发现事件唤醒重连，避免多个调用同时安装、拉起和建映射。没有原生事件接口时允许有界、退避的官方枚举；不做每个 action 启动多轮全局扫描。

连接回来且执行器仍是原实例：恢复流并查询原操作，之后读取当前界面再进行新的定位操作。执行器重启：从持久操作记录读旧结果，区分旧进程已结束与原动作结果未知。手机正常重启：同一 DeviceID，界面与执行实例变化，原用例通常中断；解锁并准备好后允许新的尝试。不能只因手机重启就要求用户删除记录、重新配 Vilox 凭证。

开机编号只在平台实际可提供时用于诊断执行环境变化；不作为设备身份，不要求用户记忆，也不为缺少编号的平台伪造一个。ADB transport_id、USBMux handle、HDC sessionId 都是可替换的连接参数，不是“你插错手机”的证据。

无线调试不等于绕开平台授权：保留官方 ADB／Apple／HDC 的首次信任。普通重连复用系统已有信任，不新增 Vilox 一次性配对票据或钥匙串设备凭证。手机信任、iOS 开发签名与 HTTPS 抓包 CA 是不同用途；抓包 CA 保留。

## 6. 操作结果合同：断线后先查原任务

以下是建议的内部语义名称，未发布为新 CLI 或 MCP 命令：

1. Engine 在派发前记录一个 OperationID。执行 producer 以该 ID 原子接收命令；UI 执行器在首个可能副作用前持久记录 accepted，才能调用系统 SDK。
2. 同一 ID、同一规范化命令只能得到原记录或原任务状态；同一 ID 换参数明确拒绝。重复 HTTP 请求不再次执行动作，不需要通过每次计算安全哈希实现比较。
3. 真正完成系统调用及必要的输入路径收尾后，producer 保存 succeeded／failed，再返回响应。XCTest watchdog、客户端超时、socket 断开都不假冒原生取消。
4. `QueryOperation(id)` 只查询该 ID，返回 accepted／running／终态及结构化错误。查询与停止控制不排在已卡住的 UI 工作后面；正常单次动作可以直接等终态返回，不强制增加一轮查询 RPC。
5. 响应丢失时重建连接并查询原 ID。running 就等待原任务，终态就接收原结果；不要生成另一个 ID 重做。重新连接不自动重新 launch、不重走 beforeEach，也不自动把整条用例从头运行。
6. not-found 只表示此存储范围当前没找到；必须区分未接收、旧代次已关闭、结果已压缩和存储不可读。不能凭 not-found／当前截图认定动作没执行。只有生产者原子接收和去重合同成立时，同 ID 的提交恢复才可使用；否则保留未知，不包装成通用重试。
7. 执行发生后、终态持久化前崩溃仍可能无法恢复原结果。记录 interrupted／outcome-unknown，不能声称绝对 exactly-once，也不能靠看到目标页面就改写成成功。

操作完成与业务成功分开：设备回执表明 SDK／平台命令执行情况；登录成功、请求正确、Mock 命中、后端无误仍由界面、网络和业务断言判断。只读截图可以重新采集，但新截图不是旧点击的回执。

App 管理也遵循共同结果合同，保留不同执行依据：UI SDK、平台工具回执、包管理器安装事务。可以在实际可执行的设备进程保存启停结果时采用该路径；安装、枚举、执行器尚未启动时的管理继续使用受管理的平台工具 producer，不能为“统一”强制依赖 UI Runner。官方工具没有持久事务能力时，诚实保留它的未知窗口。

Stop 是明确控制命令：停止接收新动作，使尚未执行步骤失效，并等待正在执行的 SDK 返回或取得真实进程退出／输入路径关闭事实。旧 producer 关闭只证明它不能继续输入，**不证明旧业务动作未发生**。之后可在新的执行尝试中重新测试，旧未知记录保留；普通断线不应自动变成要求整台手机重启的流程。

## 7. 有界记录与快路径

结果恢复需要少量可靠记录，不需要在每次点击时读取全部测试历史、做文件／源码指纹、重新算报告哈希、重新读取系统信任或计算完整证明链。

- OperationID 使用主键／索引查询；当前 active operation 直接保存，忙闲判断不遍历全部记录。
- 正常执行的最小持久边界是接收与真实完成；复合手势仅在确实需要区分已发出的步骤或未闭合接触时写必要状态，不为每个动画采样刷盘。具体存储选择须保持所承诺的崩溃语义，不能把异步未落盘当已可靠接收。
- 历史结果在 Engine 确认接收并关闭对应执行代次后有界压缩；保留拒绝旧 ID 的代次边界，避免删记录后把旧动作当新动作再执行。未知结果不因达到容量就变成功或被悄悄删除。
- Android/iOS 既有 SQLite 可用索引和事务改造；Harmony 应先验证可用持久存储、查询和恢复合同，再决定实现。无需为三端“存储相同”而引入不可用的平台依赖。
- 完整性诊断移到打开存储、显式诊断或真正出现 I/O 错误的路径；保留必要错误传播，不把全表审计放在每次输入前。按用户决定移除的脱敏、额外凭证、加密存储及历史哈希链不在新设计中恢复。
- 已知可用连接复用、无新 shell 进程的轻量结果查询是正常路径；重连、重新拉起执行器、换包是故障／维护路径，不在每条用例前无条件执行。
- 定位优先控件树／DOM 的可核实元素；连接恢复后刷新失效定位，不能为省时间继续点击旧坐标。OCR／视觉只在所需场景补充，不给每次查询强制截图和 OCR。
- 每次操作只有一个上层时间预算；连接恢复和查询使用剩余预算。不要靠层层重试、重置超时或放大超时制造稳定表象。达到预算时返回具体层次和原 OperationID，后台未完成任务仍可查询。

## 8. 用户可见行为与多机隔离

正常情况只显示：已连接、连接恢复中、需要解锁／系统信任、执行器不可用、当前用例中断。细节面板可以查看底层 ID，但不要求用户手动选择 transport 或清理十几条 preparation 才能继续。

同一工作区可以用同一定义并发跑五台设备，每台串行自己的动作。某一台掉线只暂停该设备后续派发；其他设备、手工抓包和 Mock 会话继续。已知未知输入已有 fence 的逻辑保留；补足采集失败和未完成清理的错误归因与恢复状态，避免把基础设施错误统称作者代码错误。

网络控制独立：一台自动测试、一台手工抓包、一台只观察流量都成立。USB／Wi-Fi 控制载体切换不能悄悄关闭持久手工代理或清空 Mock；实际抓包路由变化由网络会话检测和恢复，不用错误的 Mac IP 冒充手机请求来源。数百条用例不等于同时启动数百个代理进程。

## 9. 应一次收敛的实现范围

| 范围 | 最终实现要求 | 明确移除的重复机制 |
| --- | --- | --- |
| 设备与连接模型 | 稳定设备、可替换载体、当前执行实例分别建模；同机 USB／Wi-Fi 归并；连接由单一管理器持有 | 把长寿命 preparation 永久绑死临时 transport；多处各自重建 forward |
| 三端传输适配 | Android ADB 设备流；iOS USBMux／CoreDevice 与 Simulator 分开；Harmony 官方 HDC 受管映射 | 每个调用重复启动转发器、私自猜 LAN 地址、跨平台套同一私有协议 |
| 操作与结果 | 统一 Operation 状态／查询语义；保留实际 native、工具与安装事务的事实来源；更新原生合同并重编译 | 测试、手动与 App 管理各定义一套不兼容的恢复判定；第二套 journal／遗留 RPC 兼容入口 |
| 记录与性能 | 定向查询、有界历史、必要事务、清晰错误来源；正常路径不扫描全部历史 | 历史证明哈希链、每次 admission 全表扫描、每个动作完整 integrity_check |
| 调度与界面 | 同一 Engine/工作区可见全部执行；按设备恢复／中断，显示原操作与原错误 | 丢线后继续堆作者错误、切路径后自动重跑整个用例、假成功清占用 |

这是替换现有路径的实施清单，不是添加一个旁路“RecoveryService”来包住所有旧逻辑。改动前应先在合同中固定上述生命周期和结果语义，再更新三端实现、Engine、作者运行时、CLI/MCP 与 Studio 的生产者和消费者。验收前移除未使用旧入口，不靠长期双栈运行。

## 10. 验收与尚未完成的证明

后续先定向验证失败路径，再跑同一用例定义的五设备完整矩阵。原通过与原失败均保留；本研究不把 24 个注册用例或 22 个平台适用用例冒称整个产品已经全覆盖。

| 实验 | 必须证明 |
| --- | --- |
| USB 短断／ADB 或 HDC 载体重建 | 同一 DeviceID，路由自动恢复；不安装、不重启手机、不改写原结果 |
| accepted 前、动作中、完成后响应丢失 | 分别看到真实未接收、原任务运行、原终态；点击计数和文本不重复，未知不能被标成功 |
| UI Runner 崩溃与手机正常重启 | 能区分载体、执行器、系统变化；旧用例中断与新尝试分开，稳定设备记录不变 |
| UI SDK 卡住时查询／Stop | 查询控制不被 UI 队列堵死，Stop 不伪称取消不能取消的 SDK；后续动作不超越未关闭的输入 |
| USB／Wi-Fi 同时可达、换 IP | 同一手机一条记录和一个输入通道；重新选择路径不重复派发 |
| Android/iOS/Harmony 真机与模拟器 | 每个适用后端均用同源执行器和真实原生结果验证；Harmony 较低版本与 API26 分列 |
| 五设备并发与独立抓包 | 单机故障不停止其他设备；CLI/MCP 发起的运行在同一 Studio 中可见；手工 Mock 不被清空 |
| 记录增长与性能 | 同设备、同 App、同用例、同采集模式对照；空历史、千／万条历史测试定向查询及动作 P50/P95/P99，验证不随历史线性增长 |
| 稳定性与资源 | 重复连接故障下无重复副作用、无误报通过；记录恢复时间、CPU/RSS、进程／连接／转发数量，结束后无本项目资源持续增长 |

性能比较必须同时记录 Engine、worker、原生执行器、模拟器和采集开销，区分采集／定位／SDK／持久化／等待。之前宿主事件中，Harmony 真机 type 的中位耗时约 9 秒，依然需要拆开测；只看 Engine CPU 降低不能称输入已够快。现有五设备第二轮也没有全部通过，不能由这份设计报告抹平。

**完成标准是上述实现和可重复验收，而不是“调研了很多项目”。本轮完成的是三端来源核对、结构问题定位与替换方案；连接重构尚未据此实施，最新五设备完整验收仍未通过。**
