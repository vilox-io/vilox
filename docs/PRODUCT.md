# Vilox 产品设计

当前实施与验收进展以 [交付审查与实施记录](DELIVERY_REVIEW.md) 为准。
下文带日期的对照及通过记录只对应其源码/runtime 基线，不代表当前修改已整体验收。

## 三端连接与无线执行

Mac 的“设备接入与 Run”、CLI `vilox wireless --file ...` 和 MCP `vilox_wireless`
使用同一设备连接合同。请求选择 `platform: android | ios | harmony`、操作
`discover | pair | connect | forget`，以及支持的平台的 `transport: usb | network`。
未指定平台的旧请求仍表示 Android。设备的稳定身份、当前传输端点、系统授权、原生健康和
App 代理/TLS 分别验证；连接成功不会启动一次测试或证明业务通过。

Android 沿用无线 ADB、精确硬件序列号、独立配对/连接端口及 Helper 39。iOS 连接先核对
Apple CoreDevice 和同一 UDID 的所选 usbmux 路由，网络使用 `iproxy -n`、USB 使用 `-l`。
选择网络后不会回落到 USB；Apple 必须实际报告网络开发连接。签名、开发者模式、首次及当前
解锁、原 Runner 停止证明仍是独立准入。鸿蒙首次从已授权 USB 连接键取得官方
`bm get --udid` 身份，再核对 TCP 端点返回同一 UDID；普通后续网络控制无需 USB。
连接管理不隐式执行 HDC `tmode`、重启手机/服务或开启 root。

例如连接已完成首次授权的设备：

```json
{"platform":"ios","operation":"connect","deviceId":"IPHONE_UDID","transport":"network"}
```

```json
{"platform":"harmony","operation":"connect","deviceId":"FIRST_AUTHORIZED_USB_KEY","transport":"network","address":"192.168.1.20:10178"}
```

连接记录包含原生身份、端点、验证时间和绑定代次。同一手机 USB/网络共用稳定设备租约；会话
持有自己的连接快照。更换保存的地址不改变在途动作，也不重定向旧资源清理。鸿蒙 UI、App、
截图、日志、WebView、转发及冷恢复都消费原绑定，并在原端点核对 UDID；未知结果仍保留责任。

能力按平台和子通道呈现。iOS WebKit 在建立连接前后及 DOM 输入前核对当前选定连接，
要求该 UDID 只有这一条 usbmux 路由；同时存在 USB/网络时明确拒绝 DOM 输入，避免底层
客户端选择其他传输。原生 WDA UI/截图/预览独立固定所选的 iproxy 通道。
OCR 复用 Mac Apple Vision，要求 Android 的原生 rotation、iOS XCTest 的稳定方向/窗口/PNG
几何，或鸿蒙独立 WindowManager 屏幕上下文；缺少本平台证据时不填默认方向。
iOS/鸿蒙不宣称提供 Android Run 的手机本地 Stop 按钮；Host 取消、原生停止与清理收据分别记录。

源码实现、模拟器/合同检查和当前真机验证在交付记录中分开列出；其他平台的通过收据不能替代
本平台无线、TLS、Mock 或业务验收。

鸿蒙独立截图/OCR遵从显式选择的签名 TestKit 帧源，不会在该后端已选定时另起 CLI
`screenCap`。完整原生树的动作复核保留原观察范围，避免将不同树投影的祖先误判为控件变化。
截图停止 ACK 丢失会返回 `HARMONY_CAPTURE_STOP_UNCONFIRMED` 并保留原会话。
只有原 owner 已退出、无未知 UI 输入、精确旧绑定及用户明确选择卸载第一方
`dev.vilox.helper` 时，`vilox cleanup harmony-helper --file ...` /
`vilox_harmony_recover` 才允许一次原生卸载。它保留意图、OS 卸载 ACK 与包缺席读回，
另记恢复证明，不伪造 Runner 的 CLOSED 回执；ACK 丢失不重发。之后必须重新安装原签名组件。
原始 HDC 回包先持久化再解析。若旧请求仍不确定，可显式使用
`cleanup harmony-helper-reconcile` / `vilox_harmony_reconcile` 只读核对原生卸载终态：
要求本平台支持的系统接收器、原请求时窗中唯一的精确包移除事件、当前设备时钟与包库存一致。
核对保留原 unknown 快照，另记系统事件证明，不重建丢失的 stdout、不再次卸载或启动 Runner。
原生终态事件是历史事实：若系统环形日志已轮转，操作方可显式提交先前实际采集并审查来源的
原生日志文件与固定 SHA256；要求原只读命令、同一完整连接绑定、采集时窗和当前原生身份一致。
此入口不自动选择旧文件，不接受截图或另台设备的日志代替原生事件，当前包库存与系统接收器仍须新读。

## 产品定位

Vilox 是三端智能测试产品，不是只针对某个 App 的脚本集合。用户可以输入自然语言目标、结构化用例、XMind、Word 或表格材料，Vilox 将它们变成可复核、可冻结、可执行、可回归的测试资产。

当前范围是本地 Android、iOS、HarmonyOS 真机/模拟器与可信自有宿主；云设备、云厂商分配与计费不在本轮产品范围，也不列为待补齐项。

Vilox 用证据约束智能能力：模型负责理解目标、生成候选用例或在受控设备上选择下一步；Driver 负责真实动作与观察；Wright 用冻结检查和实际证据形成 verdict。动作模型不能在运行时改写预期或凭 done 宣布测试通过。显式 `agent.check` 使用独立上下文复核最新画面，模型判定单独标注；证据不足返回 inconclusive。

## 产品工作流

整体观察、执行、恢复、观看与验收的重构顺序见 [整体演进](EVOLUTION.md)。源码实施与已安装版本的验收分别记录。

条件等待在第一次观察满足时立即结束；未满足时按同一原始预算继续采样。`pollIntervalMs` 表示采样开始之间的最小间隔，采集与识别耗时不再额外叠加一整段固定等待。报告分别显示采样判断与调度等待。显式等待、动画观察、精确/零计数仍按声明窗口执行；文字或静止画面不能替代图片加载和业务后置条件。

### 1. 编写与录制

代码用例在独立 Worker 中实时执行；CLI/MCP/桌面仍共享同一个设备所有者和执行合同。测试作者从 `@vilox/wright` 导入 `test` 和 `expect`，用 `screen`、`device`
和 `agent`、`network` fixtures 编写测试。Locator 支持 role、文本、resource ID、层级、
过滤、组合与位置选择，并在动作前 auto-wait。Inspector 可以在真实设备上选择
元素、执行受保护动作，并生成同样 API 的可编辑代码；临时 `elementId` 不进入代码。

`agent.locate` 用独立 insight 从当前 App 画面返回唯一目标的归一化边界；找不到或歧义时明确拒绝。`agent.tap` 等于定位后执行一次动作。目标绑定观察和图像身份，Wright 与三端 Driver 都会核对整个选定区域；目标变化时重新定位，不自动重放。定位本身不提供 verdict。

`expect(screen).toHaveScreenshot` 对声明在 `config.inputs` 的 PNG 基线做确定性像素比较，在明确预算内等待当前画面匹配。尺寸不缩放，阈值和遮罩必须显式配置，不自动改基线；失败报告保留 baseline/actual/diff、逐次观察与 hash。

`agent.query` 使用单独的 insight 模型从当前观察提取 Zod 约束的结构化数据。它没有 actor 历史或动作权限，返回结果会在代码子进程里再次校验；查询本身不是断言，不能凭模型输出把用例判为通过。

`agent.watch` 对 Android、iOS、HarmonyOS 采集一个有上限的屏幕时间窗口，并由 insight 模型返回 Zod 约束的结构化结果。Android 使用内置 scrcpy 3.3.3 H.264 连续流，经受管 FFmpeg 解码；iOS 使用 WDA MJPEG 连续帧；HarmonyOS 默认使用按需 UiTest 快照，显式配置独立签名 Helper 后使用官方 TestKit 连续 PNG。帧序号、主机收帧时间、hash、实际来源和去重关系进入证据；最终语义树在窗口后采集。时间窗口结果也不是 verdict，测试仍需确定性断言。

`agent.waitFor` 对一个预声明视觉期望重复获取新 observation，并由 reviewer 逐次独立判断；它不会要求 actor 继续点击来“尝试成功”。到期结果保留最后一帧的 failed 或 inconclusive 证据。

### 2. 规划

显式用例可直接冻结，不依赖模型。自然语言目标由配置的 `WrightModel` 生成候选 `TestCase`，保留来源、限制和未解决前置条件。包含 `preconditions` 或 `unresolved` 的用例不会被静默执行。

### 3. 智能探索

用户指定项目、真机或模拟器、目标和预算。探索总时限与 allocation/setup/cleanup 预算彼此独立，超时后的在途原生工作仍保留设备归属。`ExplorationCoordinator` 每轮只向模型提供当前 App 身份、带截断标记的语义树与截图、已完成动作和剩余预算。模型可返回受保护的语义动作、绑定当前截图的视觉动作、重新观察、`done` 或 `blocked`。

所有动作都复用 `CaseExecutor` 的新鲜观察、唯一定位、动作预算和 unknown-outcome 保护。探索产生 `ExplorationTrace`，不产生业务 verdict。

视觉小目标可请求最多两层 bounded focus crop。每次裁剪绑定当前 observation 和 image hash，保存为证据；后续局部坐标由运行时映射回原图，冻结计划不会保存模型可伪造的局部坐标系。

冻结计划中的 `agent` 步骤会保存语义轨迹。回放绑定 TestBundle、安装 App 身份、平台环境、模型角色和执行版本。直接模式可零模型 replay；planned 模式仍独立复核检查点。轨迹过期时根据 strict/semantic/fallback/off 策略阻塞或重新规划。模型调用次数、
耗时和 token 用量进入运行事件，连续拒绝的动作会触发停机保护。semantic 必须核对唯一目标、祖先与动作结果锚点；树不完整或结果不符不能放宽为成功，已派发动作不交回模型重发。

### 4. 冻结

只有状态 completed、资源清理完整且至少包含一个已确认动作的探索可以冻结。用户必须提供明确检查项；Vilox 再生成确定性的 `TestRequest` 和 `TestPlan`。空探索、未知动作结果或模型自己给出的“通过”结论不能成为用例。

### 5. 执行与留证

`RunCoordinator` 核对项目、计划、Profile、App、设备和 Scenario 身份，获取独占设备租约，按冻结步骤执行。每个 case 独立获得时间和动作预算；重试重新获得完整 case 预算。设备获取、Driver/Network/录像准备和最终清理使用各自预算，`suiteTimeoutMs` 只在用户显式配置时作为整套保险丝。每个动作先写 intent，成功后写 completed；传输失败视为 unknown，后续动作停止且不重放。

设备观察、截图、UI 树、网络流、动作回执和清理结果进入 `EvidenceBundle`。不支持或不完整的证据会形成 blocked、inconclusive 或 unsupported，不会伪装成 passed。

超时只停止等待和继续派发，不会把仍在执行的原生调用当成已清理。DeviceSession 会继续持有租约，直到在途调用结束、Driver 与附属资源确认关闭；超过清理预算时报告 cleanup failed，并进入可重试清理列表。

### 6. 判定与回归

通用检查由 Wright Core 的确定性 `VerdictEngine` 判定；业务检查委托给
显式选择的 `TestProfile`。没有 `profileId` 时无需 Profile。`TestReport` 保存各
case verdict 和证据身份。回归运行使用同一冻结计划，并与明确选择的基线报告比较 verdict 变化。

## 核心对象

| 对象 | 作用 |
| --- | --- |
| `Project` | App、平台、Profile、设备偏好、模型和预算 |
| `TestRequest` | 用户目标、限制和来源 |
| `TestPlan` | 复核后冻结的步骤、检查和项目身份 |
| `ExplorationTrace` | 受预算约束的智能探索动作与观察 |
| `Scenario` | 不可变网络 Fixture 与用例绑定 |
| `RunSpec` | 一次运行的计划、设备、场景和采集选项 |
| `RunAttempt` | 实际执行、结果、错误和清理状态 |
| `EvidenceBundle` | 设备、动作、网络、视频和文件证据索引 |
| `TestReport` | 最终 verdict、各 case 结果和回归差异 |

## 产品入口

Android Run 提供真实 peer/session/task 状态、停止当前任务、禁止/重新允许新任务，以及持久化的精简原生诊断。连接心跳只代表当前通信活性；本地停止或租约过期后禁止继续输入，原生在途结果和最终清理分别记录。手机代理探针只验证所选电脑 HTTP 代理可达，不替代目标 App 的 HTTPS 信任和 Mock 命中。

总览的“设备接入与 Run”可检查和更新执行端、打开手机权限/诊断页，并完成 Android 无线服务发现、系统配对、预期硬件身份校验和连接登记。配对端口与连接端口分别填写。USB 和已登记的无线地址映射到同一硬件身份，继续使用机器级设备租约。

独立代理提供 `vilox proxy status/start/stop/scene/evidence` 及 MCP `vilox_proxy`。它由独立运行包托管，程序升级不删除其 CA、schema、手动场景和流量库。手动场景在窗口/聊天退出后继续运行；自动化按 NetworkSession 借用精确范围并恢复原配置。显式停止通过原 owner 收据结算。监听、场景激活、HTTP 可达、目标 App 流量和业务通过分别显示。

Project 可显式冻结文字感知策略：当纯完整文字的 tap/fill 原生定位在子预算内不足时补 OCR，沿用原步骤总预算和当前图像/坐标检查。资源 ID、角色/范围/复合 Locator 和计数断言保持原生语义。Mac 提供语言和识别模式选项，无需编辑 OCR 配置 JSON。当前支持范围仍为 Android 屏幕＋macOS Apple Vision。

Desktop 提供总览、测试方案、智能探索、执行和证据报告。CLI 适合本地与 CI，MCP 适合编码 Agent 调用。三者都通过同一个 `Service`，不维护第二套业务逻辑。

共享 Service 独立于客户端运行。关闭 Mac 窗口、结束 CLI 或断开 MCP 后，其他
客户端和已有会话继续使用同一个 owner。`vilox service start/status/stop`
用于明确启动、检查或停止本机服务；停止会等待当前 owner 的资源清理，并返回
带 owner 和 request ID 的收据。清理失败或结果未知时保留归属和证据，不能把
客户端退出或新 owner 出现当成设备恢复。MCP 仍由插件交付。

MCP 提供环境、设备、项目保存、suite 结果、持久化录制、规划/探索/冻结、执行、报告/导出、取消与清理等入口，具体目录以当前 `tools/list` 为准。模型调用这些工具时仍受相同的合同、设备租约和证据边界约束。

计划运行、回归、智能探索、Inspector 和代码测试都默认 `restartApp: false`：激活已有 App，未运行时启动，保留当前页面。冷启动需要明确选择：CLI `run/regress --restart`、MCP `restartApp: true`、桌面的冷启动勾选项，或代码测试 target 的 `restartApp: true`。重启不清除 App 数据。独立用例按 target 策略启动；串行组仅在组首应用冷启动策略，后续用例接续同一 App 状态。每次 `app_launched` 事件记录实际参数及 Driver 回执；`activated` 表示执行了原生激活操作，不证明整个测试期间进程 PID 不变。

手动设备会话另有明确的当前窗口连接入口：Service `debug.attach`、MCP `vilox_debug` 的 `operation: "attach"`，或 CLI `vilox debug observe/run --attach --device DEVICE_ID --app-id APP_ID`。它们使用同一设备租约和动作校验，但不调用目标 App 的启动、激活或重启；必须读回当前原生窗口身份与指定 `appId` 一致。Android 的系统弹窗没有 Launcher，也可以按其原生包名连接。iOS 使用不指定 `bundleId` 的 WDA 控制会话，HarmonyOS 连接当前 UiTest 窗口；系统 UI 的可操作范围仍以各端实际原生观察为准。`attach` 不接受重启参数，无法连接时不会改为启动 App。

连接后，`debug.act` 仍要求当前 `observationId`，核对原生实例、前台身份、边界和遮挡；动作结果未知时不重放。关闭系统弹窗后若前台已回到业务 App，返回 `requiresObservation: true` 并保留已确认的动作回执；关闭该系统窗口会话，再按业务 App 的包名连接，不能继续使用旧控件。`debug_started` 和会话列表记录 `connection: "attach"`，不把连接记录成 App 启动。这个入口属于手动调试，Inspector 录制和自动测试仍使用其既有的 App 启动合同。

CLI 的 `debug run --attach` 收到 `requiresObservation: true` 时输出已完成步骤及观察错误，以退出码 2 结束并清理会话，不继续执行文件中的剩余步骤。点击已获得原生回执与后续窗口已确认是两个不同结果，报告保留各自状态。

`debug.start/attach/observe/act` 按请求的 `Observation.coverage` 判定观察是否满足：结构化返回中的树不可用、完整范围不足或图像不可用也会保留 `requiresObservation: true` 和原观察诊断，不能仅凭采集函数正常返回继续输入。新的满足请求的观察才能解除这一阻断；独立 screen 请求保持独立权威，未知输入不会因重新观察而恢复。Inspector batch 在动作完成但后续请求观察未满足时停止，保留已派发、已完成和已录制前缀，不重放该动作。完整树和动作 ACK 仍不能替代业务后置条件。

`debug run --complete-tree` 对动作后的观察也要求完整 App 原生范围；`--tree-only` 保持无图像采集，否则仍要求对齐图像，不会在动作后降为默认窗口范围。

连接已有本机工作区的 CLI/MCP 客户端在每次新请求前读取该工作区的当前服务记录。服务正常重启后，只有新地址通过认证且 runtime 与原连接完全一致，客户端才将这次新请求发送给新服务；服务记录缺失、身份不符或连接期间归属又改变时直接拒绝，不另建服务。已经发出的请求若丢失回执，不会被重定向或重试。远程 DeviceHost 仍固定使用调用者明确选择的地址；连接重建不恢复旧服务的内存会话。

默认 Core 分发只有 Device、Wright、Workbench 三包。显式 `--profile bilibili` 才生成第四个业务包、产品适配器及匹配的 Network 扩展；通用项目无需 Profile。

## 三端能力

| 能力 | Android | iOS | HarmonyOS |
| --- | --- | --- | --- |
| UI 树、截图、语义动作 | Vilox Helper / ARTEMIS | WDA / XCTest | HDC / 官方 UiTest |
| 真机 | 支持 | 支持，WDA 需本机签名 | 支持 |
| 模拟器 | 支持 | 支持 | 支持 |
| App 身份核对 | APK / PackageManager | Simulator 或 CoreDevice | BundleManager |
| 网络捕获与 Mock | 自动系统代理或显式 App 代理 | 显式 App 代理 | 显式 App 代理与受管反向端口 |
| 视频 | 原生 MP4 自动续段 | WDA 连续帧 + FFmpeg | UiTest 快照或显式签名 TestKit 连续 PNG + FFmpeg |

三端 Demo 使用同一包名 `dev.vilox.demo`、同一语义标识和同一功能合同，用于验证 Device 层。真实业务包用于验证业务 Profile；两类结果分别报告。

### 网络路由合同

电脑局域网地址支持自动识别。`vilox network address`、MCP 的
`vilox_proxy_address` 和桌面总览中的“手机代理连接地址”使用同一份实时网卡信息，
不保存电脑 DHCP 地址。自动识别排除 loopback、USB link-local 和默认的虚拟/VPN
网卡；按设备所在子网、当前系统默认网卡和唯一候选依次确定地址。多个候选无法
确定时要求选择 `interface`，网卡断开时显示不可用，不继续显示旧地址。

LAN 项目可配置 `host: 'auto'`，不需要写电脑 IP：

```ts
networkRoute: {
  mode: 'app-proxy',
  host: 'auto',
  port: 8899,
  // interface: 'en0', // 多网卡无法确定时显式选择；仍会跟随该网卡的 DHCP 地址
  clientIp: '192.0.2.20', // 手机当前精确地址，用于共享代理时隔离设备证据
  allowedClients: ['192.0.2.20', '192.0.2.21'],
}
```

自动路由实际监听 `0.0.0.0`，因此电脑 IP 变化不需要重新绑定监听器；报告中的
`proxy_attached.address` 是启动当前运行时解析出的手机连接地址。监听地址与
手机连接地址分别处理，手机不能填写 `0.0.0.0`。精确访问名单模式下，电脑自身
地址通过 `--proxy-local-clients` 按当前网卡实时授权，移除的地址立即失去这项授权，
不会放开整个网段。`tokenEnv` 模式仍要求原代理认证；仅 token 的模式不额外限制
客户端 IP。现有运行的 device scope 不随 DHCP 改写，避免不同设备的请求混入
同一证据。手机自身 IP 变化需要更新它的 `clientIp` / `allowedClients` 后开始新运行。
电脑地址变化后，手机系统中的数字代理地址也需要更新；自动识别电脑地址不等于
未经授权改写三端手机的 Wi-Fi 设置。

Android 不设置 `networkRoute` 时使用已拥有的系统代理租约。三端可以选择显式 App 代理：

```ts
networkRoute: {
  mode: 'app-proxy',
  host: '127.0.0.1',
  port: 18990,
  devicePort: 18990, // Android/Harmony；iOS 不设置
}
```

该配置启动 Network listener，并为 Android/Harmony 创建受管 reverse tunnel。App 必须明确配置为使用该地址，`proxy_attached` 只证明监听/映射成立，不证明请求经过代理。iOS 模拟器可直接连接宿主 loopback；iOS 真机使用可达的宿主 IPv4 地址，并显式配置 App 或设备 Wi-Fi 代理。非 loopback listener 必须指定 `tokenEnv`，环境中的凭据为 32–512 个可打印 ASCII 字符；代理认证用户名 `vilox`，密码为该环境变量值，认证头不会进入网络归档。引擎不会自动修改 iOS/Harmony 系统代理或安装/信任证书；HTTPS 需要被测 App 信任 Vilox CA，固定证书不绕过。

多台真机可以并发使用同一个 LAN listener 和相同 Mock 内容。每个 target 的
平台 Project 配置同一 `host` / `port` / `tokenEnv`，并声明该设备当前唯一的
`clientIp`：

```ts
networkRoute: {
  mode: 'app-proxy',
  host: '192.168.1.9',
  port: 8899,
  tokenEnv: 'VILOX_LAN_PROXY_TOKEN',
  clientIp: '192.168.1.13', // 该 target 对应的 Android；iOS 使用自己的地址
}
```

规则、strict hosts、Schema 和 Profile 相同的 Scenario 共用一个 Network
Runtime；各平台仍保留自己的 Scenario ID。Go 采集层以 `net/http` 提供的真实
TCP peer 绑定 client scope，不信任 Forwarded Header。Flow、in-flight、完整性状态
和 TLS 握手失败在源头按 scope 分开，case 再建立自己的时间基线。重复 client IP、
不同 Mock 内容抢占同一端口、运行中修改 scope、设备 IP 漂移、无法归属的 Flow 或握手失败都会拒绝或令
网络证据不完整，不能把另一台设备的 click 算入当前报告。省略 `clientIp` 时仍是
单运行独占 listener；两个独占运行不能绑定同一固定端口。

网络请求记录不设条数上限，也不自动淘汰旧 Flow；是否开启磁盘归档不影响
内存快照保留全部请求。只有显式切换 Scenario、重置对应 client scope 或结束
Worker 才会清除其记录。请求与响应的单条 body 采集预算独立于记录条数，
超出 body 预算仍明确标记截断；在途、归属未知和采集失败也继续如实报告。

代码套件还必须给出并发 worker 和每个平台自己的 Scenario：

```ts
export default defineConfig({
  workers: 2,
  targets: [
    {name: 'android', scenarioId: 'scene_android', project: androidProject},
    {name: 'ios', scenarioId: 'scene_ios', project: iosProject},
  ],
});
```

两个 Scenario 可以从同一份 Mock 数据生成；只要最终 rules / strictHosts、Schema
和 Profile 相同，就共用 `8899` 并同时运行。`workers: 1` 仍会按 job 顺序执行，
因为显式并发预算优先于已连接设备数量。

Network 回归使用两个不同的真实 TCP peer 同时命中一个 listener，并在两边均为
in-flight 时读到独立 scope；Product 回归另验证共享 Worker、引用释放和各 attempt
归档。它证明宿主并发与隔离合同，不替代特定业务 App 的三真机代理接入验收。

三端已用统一 Demo 验证 HTTP 代理、真实 Mock 命中、协议字段/次数和 UI 回读；这不等于任意业务 App 的 HTTPS/固定证书接入已验证。

### 原生离线 Mock 预检

`vilox-network --validate-scene` 从 stdin 接收一份版本 1 JSON：`protocolVersion`、原生 `scene`、其精确 JSON 字节的 `sceneInputSha256`，以及可选的 `expectedNativeBinarySha256`。Scene 必须显式选择该构建实际注册的 Profile；需要 PB 图的规则必须同时提供绝对 `compiledDescriptorPath` 和冻结图的 `schemaHash`，纯 JSON 规则可省略两者，结果明确标记 `schemaMode: not_required`。此入口复用运行期 Scene 验证器，在 CA、数据库、代理和 worker 生命周期启动前完成预检。控制字段错误、冲突参数、超限或准入失败均输出安全的 rejected JSON、空 receipt 和非零退出码，不回显响应或请求中的私密值。

成功 receipt 记录实测图（若需要）、Scene 输入、Profile 和可执行文件 hash 及每条规则的验证范围。Scene 输入 hash 与 SDK `Scenario.hash` 是不同身份；可执行文件 hash 是当前 `os.Executable` 路径的稳定文件读回，不是内存代码度量。`pb_patch` 只证明准备阶段的语法、Profile 和请求身份约束，应用到真实上游消息仍须验证。预检不访问设备，也不证明 TLS、Mock 实际命中或业务通过；运行期准备门禁继续执行。Service、SDK、CLI、MCP 和 Mac 共用保存的准入合同。

### 同帧观察快照

已有 Debug/Inspector 会话可通过 MCP `vilox_snapshot` 或 CLI `vilox debug snapshot --file SNAPSHOT.json` 明确请求一次观察。文件形如：

```json
{
  "sessionId": "已有会话ID",
  "timeoutMs": 5000,
  "observation": {
    "request": {"tree": {"scope": "app", "completeness": "complete"}, "image": "screen"}
  }
}
```

可在 observation 中加 `screenText` 配置数组（最多四份；配置字段和支持平台见 [Wright SDK](../packages/wright/README.md#显式观察会话)）。同一帧的重复配置只识别一次，每次调用仍采新观察。返回组合快照、不可变附件路径及原 nativeSessionId，报告显示采集/识别/复用次数；暂停、清理与原始超时继续生效。该调用不创建或启动设备会话，不替代 `debug.observe` 的恢复检查，不清除未知输入；`captured` 只说明采集完整，不能作为业务通过。它也不会自动加速尚未改用此入口的旧脚本。当前源码阶段的验证和安装边界见 [第二阶段交付](../output/observation-session-20261014/DELIVERY.md)。

### 屏幕文字与 OCR 输入

现有 Debug/Inspector 会话可用 `debug.screen-text` 读取新采集的原始屏幕，CLI 为 `vilox debug text --file SCREEN_TEXT.json`，MCP 为 `vilox_screen_text`。输入必须提供 `sessionId`、显式识别配置和 `timeoutMs`；暂停的预览不提供识别。Mac Inspector 单独显示原始图片、文字框、置信度和截断标记；OCR 不添加原生节点，也不解除未知动作或树覆盖检查。

SDK `screen.text(query, {config})` 提供 read、locate、tap、fill 和正向 present 检查。匹配必须显式指定 literal exact/contains、最低置信度和可选区域；重复文字和截断文字框不能授权输入。点击前重采画面核对整个目标区域，目标仅可消费一次；fill 还要求唯一、可读、非密码的原生输入框包含完整文字框，每段输入保持同一字段身份并回读。动作已确认而结果读取失败时停止，不重放输入。秘密输入后禁止 OCR；未确认 OCR 进程清理时也禁止后续识别和输入。

tap/fill 可声明 `ocrFallback`：先在 `nativeTimeoutMs` 内解析原生 Locator，找不到时才读取 OCR，只有显式配置的视觉模型才可继续 VLM。Agent 的 OCR 工具要求 cache off，使用本次执行颁发的目标 ID。当前实现使用打包的 Apple Vision helper，要求受支持的 macOS 主机；应用层 capture 目前只接受实测 Android 旋转合同，iOS/Harmony 的 OCR 路径尚未开放。没有识别到文字不能证明页面为空，OCR/动作 ACK 也不能替代独立业务断言。

### 媒体证据合同

录像生命周期是先登记归属再启动，关闭前停止生成新任务，最后确认原生资源、编码器和帧源关闭。明确请求的视频不足或写入失败会使原本 passed 的运行降为 inconclusive。Android 使用原生 180 秒上限并自动续段；iOS 模拟器与真机共用认证 WDA MJPEG；Harmony 使用所选 UiTest 快照或签名 TestKit 连续 PNG，受管 FFmpeg 编码为 MP4。采样/连续来源、主机收帧时间、hash、尺寸和末帧保持进入证据，不以文件存在冒充完整性。

Harmony 未配置独立签名 Helper 时使用官方 UiTest 快照采样；显式配置后使用官方 TestKit 连续 PNG 源。声明连续生产不保证高帧率，也不足以证明短暂闪烁或动画检测质量；实际帧间隔、解码帧数和设备范围见 DEVELOPMENT.md。iOS/Harmony 均需要支持 libx264 的 FFmpeg。MP4 不含音频；Android 11+ 的 `audio.probe` 可采集设备播放 PCM 并返回 RMS、peak、sample count。它是整台设备的播放流，不能据此把声音归属某个 App，iOS/HarmonyOS 没有对应的播放音频后端。媒体源可与 `agent.watch` 共存，关闭时间窗消费者不会中止录像。

## 1.0 版本策略

Vilox 1.0 只保留当前产品合同。代码和 workspace 不读取旧 schema，不提供迁移器、
v2/v7 分支、旧命令别名或第二执行引擎。研究材料可以保留在独立 research 目录，
但不会参与运行时依赖。

## 执行能力与当前边界

- 测试代码运行在独立 Node 子进程，设备操作通过 IPC 回到唯一 Service。进程受设备资源记录管理，确认关闭后才释放租约；这不是运行不可信代码的安全沙箱。
- TestBundle 覆盖实际导入模块、配置、最近 package 元数据、锁文件、声明 inputs 和 Wright/Device 运行时。每次执行前拒绝文件漂移；任意运行时文件 I/O 不会被自动冻结。
- DevicePool 使用真实设备租约分配设备，支持本地排队、取消、超时、多台匹配和按条件公平分配。默认同目标串行；fullyParallel 明确开启独立用例调度，依赖用例保留在同组。
- test / worker fixture、按需 fixture、嵌套 test.step、附件和有界 stdout/stderr 共用一次尝试的证据；设备清理与代码清理分别报告。
- Agent planned 策略先给出子目标，每个检查点与最终目标均重新观察并独立复核。未解决前置条件会阻断；相同画面下重复派发同一变更默认被拒绝。
- 主用 GPT / Claude 多模态模型，支持 OpenAI Responses、OpenAI Chat Completions、Anthropic Messages 三种 API 格式。一个默认模型可供 planner / actor / reviewer / insight 使用，按需覆盖角色，复核上下文仍独立。UI-TARS / AutoGLM 动作协议及 Qwen / Doubao 定位协议已作为可选适配器实现，不是基础使用前提；协议回归不证明专用模型的实际效果。
- 桌面时间线连接观察、动作、断言、模型调用、附件和协议流身份；CLI 可导出离线报告及完整性清单。评测使用独立 ground truth 和相同源码 hash，未知结果不会计入正确结果。

原生能力按 `vilox device capabilities` 实时返回的操作目录判断。App 安装、卸载、枚举、身份、启动和终止已贯通三端；日志读取支持 Android/Harmony 与 iOS 模拟器，iOS 真机的 `logs.launch` 显式重启所选 App 并采集有界 stdout，结束时终止该 App，不冒充历史统一日志；键盘读取覆盖三端，收起覆盖 Android/Harmony 及有明确 dismissKey 的 iOS；旋转控制覆盖 Android/iOS；剪贴板覆盖 Android 显式前台 Helper、iOS 模拟器和显式前台 WDA 的 iOS 真机；临时聚焦助手后会核验并恢复原 App；Android 权限通过原生 PackageManager 读取与写后核验，Harmony 按当前用户的 BundleManager 清单只读回读已声明权限，iOS 模拟器权限按 simctl 的明确列表控制。Harmony 官方 CLI 的 pinch、旋转与其他未提供的系统控制仍明确不可用；网络与媒体按上述接入条件及来源声明判断。

## 竞争力验收

历史基线 `db6fd3e`（runtime `4198e46a…`）的三真机 Demo 判定为 12/12：9 个正例通过、3 个错误期望正确失败；当时的四包分发也有仓库外安装及桌面运行证据。它们不替代当前 Core 三包和修改后 runtime 的验收；本轮模型、消费者和桌面结果统一记录在 [DELIVERY_REVIEW.md](DELIVERY_REVIEW.md)。复杂业务 App、长任务、跨主机接入、三端长期稳定性与同条件性能对照仍待验收，不能据此宣称全面替代 Mobile Next、agent-device、e2e、Mobilerun、ARTEMIS 或 Midscene。

Android 的原生截图与 ARTEMIS 语义现在贯通 Device、Wright Locator、模型观察和回放身份：输入提示、表单错误和窗口层级不再在中间层丢失。原生快照仍有系统限频，Harmony 的完整观察按需使用未过滤窗口树，并由前后原生 App/视口读数校验；这些限制不能用降低一致性检查来掩盖。具体本地结果与验收范围见 `DEVELOPMENT.md`。

嵌套回收/懒加载列表、原生弹窗遮挡、页面过渡、三端同时取消与设备复用已进入同一个自动化验收入口。CLI/MCP 操作同一个 Service，测试失败的结构化诊断能进入可导出并核验的时间线。回放必须有已验证的 App 内容身份；当前 HarmonyOS 与 iOS 真机不能用版本号开启严格回放。

下面统一记录对照能力、实现和设备证据。真实模型对照必须固定模型、预算、App 与设备，独立统计误判、成功率和成本。

## 底座对照、差距与完成条件（2026-10-07）

以下是 2026-10-07 的对照结论，验收仅适用于文中指定基线：Vilox 已有可用的三端移动智能测试主链，当日落实此次确定的四项扩展：测试生命周期、native/DOM 作者 API、声明式视觉模型适配与深定位、设备环境事务与原生诊断。功能、平台支持和设备证明分别记录；仍没有同条件竞品运行结果，不能宣称全面追平或超越。

本次重新读取七个仓库的固定版本源码，HEAD 回读时间为 **2026-10-07 05:47 UTC**。Vilox 对照基线为本地提交 `db6fd3e`，不只检查单个历史提交或 README。完整下载归档及 SHA-256 保存在本地 `output/foundation-review-20261006/source-archives.json`，HEAD 清单为同目录 `upstream-heads.json`；公开复核使用下面的固定提交链接。本轮排除打包、签名和发布问题。

| 上游 | 固定提交 | 本次核对的实际实现 |
| --- | --- | --- |
| mobile-next/mobile-mcp | [8793e415][mcp-head] | MCP 工具、mobilecli 边界、本地/远程分配、批量、录屏及崩溃入口 |
| mobile-next/mobilewright | [b81210f9][mw-head] | Screen/Locator、原生与 DOM 桥、设备池和 Playwright fixtures/expect |
| callstack/agent-device | [ff685ad8][ad-head] | 会话/资源管理、原生设置、日志、性能、鸿蒙动作支持范围 |
| tester-army/e2e | [b7ba0097][e2e-head] | 收集、串行组、超时/重试、调度中止、reporter 与移动引擎限制 |
| google/artemis | [351ca842][artemis-head] | Android 语义采集、截图、原生 Operator 与 Validator 动作合同 |
| droidrun/mobilerun | [1935ada3][mobilerun-head] | FastAgent、Manager/Executor、工具注册、轨迹及宏回放分歧处理 |
| web-infra-dev/midscene | [1c2d8f7d][midscene-head] | 模型家族定位适配、DeepLocate、typed actionSpace、Android/iOS/Harmony Device |

### 按完整执行链判断

每一行都区分已有实现和可复现的功能缺口；功能相近不代表方法名、插件或配置可以直接互换。

| 底座方向 | 上游值得吸收的实现 | Vilox 实现与 2026-10-07 验收基线 |
| --- | --- | --- |
| 设备所有权、会话和调度 | agent-device 的平台运行时准入与受管资源；Mobilewright 的设备池；mobile-mcp 的远程分配入口 | `device/session.ts`、`pool.ts`、`native-process.ts` 与唯一 Service 提供独占租约、设备匹配/排队/取消、在途动作排空和关闭凭据。`vilox host` 将同一 Service 暴露给远程 CLI/MCP，强制认证和 runtime 绑定，公网/LAN 绑定要求 TLS。该历史基线的三端模拟器通过远程组合测试及资源收回，跨宿主 TLS 未验收；云设备创建、计费和厂商接入排除于当前范围。 |
| 观察、实时 Locator 和动作 | Mobilewright 的实时定位/auto-wait；ARTEMIS 的原生语义采集；agent-device 的平台动作和快照 | 已有角色/正则/组合/作用域定位、嵌套与回收列表、窗口遮挡、完整范围证明、delta 重建、原生再核验和 unknown 禁止重放。此次修复父容器中心落入可点击子控件的误触，touch 使用独立落点，读/滚动保留布局范围。新修复只有宿主合同验证，未借用旧真机结果。 |
| 原生与 WebView 混合测试 | [Mobilewright WebViewLocator.page()][mw-webview] 连接原生 Locator 与 Playwright Page/expect；实际可用性取决于 Driver 的 bridge | `screen.webview` 提供三端 DOM Locator/expect、同源 frame、open shadow root 与显式重绑定，复用 CaseExecutor 和报告。角色/无障碍名称使用维护中的 MIT dom-accessibility-api 0.7.1，支持标签、文本/正则、作用域、first/last/nth、状态读取/等待和列表文本断言；每次操作都在绑定文档中重新解析。Android 使用 CDP；iOS 使用 Appium 当前 monorepo 发布的 WebKit Inspector 传输并绑定 native App PID；Harmony 使用官方 API 20+ 显式 TCP 调试端口并核对 App PID/start/UID 与唯一监听 inode。三端核对文档/frame 身份、禁用/遮挡/焦点和预算，unknown 不重放；统一混合 Demo 已在三端模拟器验收，新 iPhone/Harmony DOM 后端尚未做真机验收。 |
| 测试生命周期与 CI | [e2e registry][e2e-registry] 的组/用例配置、串行单元；[scheduler][e2e-scheduler] 的 maxFailures；Mobilewright 复用 Playwright 生命周期与 reporter 生态 | 已补用例/组 timeout/retry 继承、串行组原子选择/分片/恢复/重试、maxFailures、suite fixture/beforeAll/afterAll 和冻结源码的独立 reporter 进程。maxFailures 停止新作业，排空已准入运行；suite hook 只使用 suite/worker fixture，不拿已结束用例的设备端口。自定义 reporter 与内置报告共享不可变最终结果及完整尝试历史。 |
| 智能任务与视觉定位 | [Midscene 模型适配][ms-adapter] 和 [DeepLocate][ms-deep]；[Mobilerun ToolRegistry][mr-tools]、FastAgent/Manager/Executor 的反馈循环 | 已补声明式定位格式、坐标尺度/轴序与缩放/补边，默认先搜索再精定位。当前主用 Responses/Chat/Anthropic 三种格式；可选专用适配器声明动作语法、坐标与图片变换，Qwen/Doubao 请求参数显式配置。`defineAction` 现在可通过显式 tools 集合进入模型决策：描述/schema → 冻结 Worker 回调 → 同一 CaseExecutor 原生端口 → 结果反馈 → 独立断言。工具声明 read/device/external，取消撤销操作权限并保留末尾审计；未知外部副作用禁止整例重试，工具必须 cache:off。当前已有可选 UI-TARS/AutoGLM 动作协议实现；专用模型实际效果与竞品对照尚无在线结论，不能用协议回归或 GPT/Claude Demo 代替。 |
| 探索沉淀与可信回放 | [Mobilerun 宏分歧转 Agent][mr-replay]；e2e 的 agent 录制/回放；ARTEMIS 的动作/轨迹合同 | Vilox 同一 CaseExecutor 负责探索与回归；预期、检查点、语义/像素目标和源码身份冻结，结果由独立观察复核。Android 与 iOS 模拟器可绑定已安装内容；真机 iPhone/Harmony 当前无强内容身份，严格回放明确拒绝。回放 fallback 策略必须显式选择，不能用版本号替代内容身份。 |
| 原生环境与故障诊断 | [agent-device Android 设置][ad-settings] 的主题/字号/动画/清数据；[Android][ad-perf-android]/[iOS][ad-perf]/[Harmony][ad-perf-harmony] 性能采集的 native 方法；mobile-mcp 崩溃清单/详情入口 | 已补环境准备/精确恢复事务、所选 App 清数据、`perf.sample`、`crashes.list/detail` 和失败时间线。Android 支持主题/字体/动画，iOS 模拟器支持主题/字体分类；Android/Harmony 性能绑定 PID/start/UID，iOS 模拟器绑定宿主进程，iPhone 内存使用受管 xctrace。崩溃绑定原生 App/时间窗/内容 hash；保留清单不证明全历史无崩溃。不支持的环境写入、iPhone CPU 和 iPhone/Harmony 清数据明确拒绝。 |
| 媒体、协议与报告 | Midscene 时间窗观察与 action/report；agent-device 原生日志/录屏；e2e 事件与 reporter | Android scrcpy 连续帧/播放 PCM、iOS 认证 WDA MJPEG、Harmony 可选签名 TestKit 连续 PNG 均有统一生命周期。UI、真实 HTTP Mock/协议断言、媒体、动作、模型和附件进入同一次运行的证据/时间线，可离线导出及校验。三端 Demo 已验收；HTTPS 固定证书、业务接入、高频/长期稳定和同条件性能仍不能从 Demo 推断。 |

Vilox 对应实现集中在 `packages/device/src/{session,pool,viewport,target,scroll,frames,system-operations,applications,webview,environment,diagnostics}.ts`、`packages/wright/src/{locator,runtime,intelligence,agent,grounding,vision,timeline}.ts`、`packages/wright/src/authoring/` 以及 Product 的 `src/{service,model,model-transport,vision-adapter,mcp,diagnostics}.ts` 和 Network。修复及扩展沿这些职责推进，不新增第二执行引擎，也不把 Locator/Agent 逻辑放进硬件控制入口。

### 已核实的平台范围，避免错误对标

- agent-device 的 [Harmony 动作后端][ad-harmony-input] 同样拒绝 pinch/multitouch 与 orientation，其 [Interactor][ad-harmony-interactor] 拒绝 clipboard。这些是当前公开后端共享的边界，不能仅凭总功能表说它已在鸿蒙完成全部能力。Vilox 的能力目录仍必须准确声明自己的支持范围。
- e2e 的 [移动引擎合同][e2e-mobile] 明确不提供 `test.setup` 保存会话和 `session:`。浏览器能力不能算作已经验证的移动优势；它的串行单元、超时/重试及 reporter 设计仍值得借鉴。
- Midscene 的 [iOS 帧源][ms-ios] 是 opt-in MJPEG，默认截图；[Harmony Device][ms-harmony] 读取原生截图。三端支持不等于三端都有高帧率连续语义采集。Vilox Harmony 的实际 PNG 间隔必须继续公开，不以“连续”保证动画捕获质量。
- agent-device 的 [真机 Apple 日志][ad-console] 使用 CoreDevice console。Vilox 真机 `logs.launch` 也是需要显式重启的有界 stdout 采集，不是历史统一日志。iOS/Harmony 播放音频缺失也不能自动推导为所有上游已有。
- mobile-mcp 的远程设备和部分新系统/崩溃能力通过外部 mobilecli 调用。Mobilerun 的 `mobilerun-core-local` 0.6.1 已在 PyPI 公开，MIT 源码包 SHA-256 为 `e27becfc1cfb12b99bf82d1daad89b975c0e4e16923a318e26dfe472abd2c8ec`；本轮核对 Driver supported 声明、Android ADB/Portal、iOS Portal HTTP/WDA 的坐标和失败路径。其 iOS local 明确不支持 uninstall，Android ADB drag 仍未实现，Portal 输入失败可以转 ADB；Vilox 保留自己对未知修改禁止重发的合同。其云入口仍委托 mobilerun-sdk；Vilox 当前不提供云设备。源码对照也不等于已运行竞品三端验收。

### 自己的产品方向与有限的底座交付项

Vilox 的产品主线是 **三端智能移动测试：自然语言探索沉淀为可回归用例，UI 与协议独立核验，失败可沿同一时间线定位**。测试作者通过 Wright 入口完成任务；Device 管理原生设备与资源，Network 提供协议证据，业务 Profile 可选。优秀上游的语义与算法按这条主线吸收，不靠扩大命令数量或重新命名制造竞争力。

把已确认的功能差距收敛为以下四项，每项以真实行为验收，不能以接口声明和单测数量结项：

| 交付项 | 所属层 | 完成条件 |
| --- | --- | --- |
| 完整测试生命周期 | Wright | 用例/组超时与重试继承清楚；串行组按一个单元恢复和重试；maxFailures 停止新调度并排空已有设备工作；suite fixture/hook 清理有证据；自定义 reporter 与内置报告共享最终结果，不能重新实现另一套执行器。 |
| 原生 + DOM 作者 API | Wright 作者入口 + Device DOM 端口 | 同一份测试组合三端 native 和 DOM 定位/断言；目标、窗口/frame、导航身份和 actionability 显式核验；统一 Demo、禁用输入和页面重启后的旧引用在三端模拟器分别验收；未开放调试或不可核验归属的 App 明确拒绝。 |
| 可扩展视觉智能 | Product 模型适配 + Wright | GPT/Claude 通过声明的 OpenAI/Anthropic 兼容 API 处理图片；专用动作/定位协议作为可选扩展；定位支持有预算的区域搜索再精定位；模型可调用的 typed action 明确 schema、描述、作用类型、设备所有权、派发结果和反馈证据；Actor 完成不代替独立验收；用相同任务/模型预算统计误判、成功率、延迟和成本。 |
| 可复现环境与原生诊断 | Device 能力 + Product 证据 | 每项设置有明确支持范围、读回和恢复；清数据仅作用于所选 App；崩溃/性能绑定 App、PID/进程身份、时间窗及原生方法，拒绝缺失/变化数据；结果串入失败时间线。可信自有 DeviceHost 复用同一 lease/cleanup 合同；云厂商分配不在范围内。 |

四项实现共用现有 Wright/Device/Product 合同，具体 API 见各包 README，可重复验收入口及结果见 DEVELOPMENT.md。已完成串行状态/suite 清理、原生性能读取、三端模拟器 native/DOM/frame/shadow、陈旧引用拒绝、真实 Demo 崩溃与真实模型正反例。远程 CLI、MCP、三端调度、认证报告下载及字节校验共用同一 Service。环境事务的部分写入恢复、外部改动拒绝已通过受控传输验证；设备环境写入/恢复及清数据验收仍等显式授权。新后端不套用此前真机的成绩。

2026-10-07 的历史构建完成三端模拟器的语义 DOM、远程 CLI/MCP、拒绝与报告导出验收；真实 `gpt-6.1-sol` 完成五个场景 × 三端共 15/15 正确判定（12 正例、3 正确反例），其中注册工具必须实际执行，结果再由独立原生断言核验，误通过/误失败/无法判定均为 0。最终 runtime 为 `b5986472f7f9c81ba99f863f8d34826f1af7251c4940bd690a636bae23edc6ca`；原始供应商失败、显式补跑和真机连接失败均保留，详见 DEVELOPMENT.md。小样本证明这些链路可运行，不能推广为专用模型质量、长任务成功率或竞品排名。

竞争力判断仍需相同 App、设备、源码、模型/预算与任务集的对照运行，分别报告确定性回归、真实 Agent 成功率/误通过、观察/动作延迟、成本、取消清理和长期稳定；不能用本机 microbenchmark 或统一 Demo 成绩宣称“更快/更准”。该历史基线未覆盖跨宿主 TLS、新 iPhone/Harmony DOM 真机及专用视觉模型的实际效果；云设备不属于本轮范围。当前实施验收与历史记录分开。打包问题另行处理；Appium 的双许可使用 SPDX 选择语义检查，Sharp/libvips 的 LGPL 例外固定到具体包与版本；元数据门禁通过不等于分发义务已完成，不把旧包的许可证结果套用给新依赖。

`db6fd3e` 的三真机验收入口为 `output/parity-native-20261006/delivery-acceptance-reviewed.json`：UI 36/36、真实模型判定 12/12（9 正例、3 正确反例）、媒体 6/6、原生 7/7、网络 3/3。其冻结 runtime 为 `4198e46a6d5307037aef98548350c0fe75b436f8b14bd088e38c273488297490`。2026-10-06 独立触摸区域修复的 TS 编译及相关合同回归 **91/91** 通过，日志在 `output/foundation-review-20261006/contracts.log`；使用 fake native transport 核对三端派发和拒绝，尚未重跑修改后真机，不能套用旧 runtime 的设备结果。

[mcp-head]: https://github.com/mobile-next/mobile-mcp/tree/8793e415a4e0bba68cff8b91d3c5637fae7c2b9e
[mw-head]: https://github.com/mobile-next/mobilewright/tree/b81210f9e544c4e4e686b02f1ec1d9b52e7370ed
[ad-head]: https://github.com/callstack/agent-device/tree/ff685ad80054e874d1044b2888ffa7fcfe5ae673
[e2e-head]: https://github.com/tester-army/e2e/tree/b7ba0097abe950b6cd3da25c45e58087fc77b668
[artemis-head]: https://github.com/google/artemis/tree/351ca8422f7b5b54e80a9c1ce03a222e02415b6b
[mobilerun-head]: https://github.com/droidrun/mobilerun/tree/1935ada390f4e82c93daa97bd2c58f4794fc1699
[midscene-head]: https://github.com/web-infra-dev/midscene/tree/1c2d8f7d0ab1d45d8d60e3ec476d90c6777f8a2b
[mw-webview]: https://github.com/mobile-next/mobilewright/blob/b81210f9e544c4e4e686b02f1ec1d9b52e7370ed/packages/mobilewright-core/src/webview-locator.ts
[e2e-registry]: https://github.com/tester-army/e2e/blob/b7ba0097abe950b6cd3da25c45e58087fc77b668/packages/e2e/src/collect/registry.ts
[e2e-scheduler]: https://github.com/tester-army/e2e/blob/b7ba0097abe950b6cd3da25c45e58087fc77b668/packages/e2e/src/run/scheduler.ts
[ms-adapter]: https://github.com/web-infra-dev/midscene/blob/1c2d8f7d0ab1d45d8d60e3ec476d90c6777f8a2b/packages/core/src/ai-model/models/ui-tars/adapter.ts
[ms-deep]: https://github.com/web-infra-dev/midscene/blob/1c2d8f7d0ab1d45d8d60e3ec476d90c6777f8a2b/packages/core/src/agent/task-builder.ts
[mr-tools]: https://github.com/droidrun/mobilerun/blob/1935ada390f4e82c93daa97bd2c58f4794fc1699/mobilerun/agent/tool_registry.py
[mr-replay]: https://github.com/droidrun/mobilerun/blob/1935ada390f4e82c93daa97bd2c58f4794fc1699/mobilerun/macro/replay.py
[ad-settings]: https://github.com/callstack/agent-device/blob/ff685ad80054e874d1044b2888ffa7fcfe5ae673/packages/platform-android/src/settings.ts
[ad-perf]: https://github.com/callstack/agent-device/blob/ff685ad80054e874d1044b2888ffa7fcfe5ae673/packages/platform-apple/src/core/perf.ts
[ad-harmony-input]: https://github.com/callstack/agent-device/blob/ff685ad80054e874d1044b2888ffa7fcfe5ae673/packages/platform-harmonyos/src/input-actions.ts
[ad-harmony-interactor]: https://github.com/callstack/agent-device/blob/ff685ad80054e874d1044b2888ffa7fcfe5ae673/src/core/interactors/harmonyos.ts
[e2e-mobile]: https://github.com/tester-army/e2e/blob/b7ba0097abe950b6cd3da25c45e58087fc77b668/docs/reference/mobile.mdx
[ms-ios]: https://github.com/web-infra-dev/midscene/blob/1c2d8f7d0ab1d45d8d60e3ec476d90c6777f8a2b/packages/ios/src/device.ts
[ms-harmony]: https://github.com/web-infra-dev/midscene/blob/1c2d8f7d0ab1d45d8d60e3ec476d90c6777f8a2b/packages/harmony/src/device.ts
[ad-console]: https://github.com/callstack/agent-device/blob/ff685ad80054e874d1044b2888ffa7fcfe5ae673/packages/platform-apple/src/logs/coredevice-console.ts
[ad-perf-android]: https://github.com/callstack/agent-device/blob/ff685ad80054e874d1044b2888ffa7fcfe5ae673/packages/platform-android/src/perf.ts
[ad-perf-harmony]: https://github.com/callstack/agent-device/blob/ff685ad80054e874d1044b2888ffa7fcfe5ae673/packages/platform-harmonyos/src/perf.ts
# 离线 Mock 检查

`scenario.admit` 通过同一个 Service 消费保存的 TestDefinition 与 Scenario，检查选中用例绑定、该方案拥有的冻结 PB 描述图和原生 Scene 编码。SDK `admitMock`、CLI `vilox admit-mock --file ADMISSION.json`、MCP `vilox_admit_mock` 与 Mac 运行页的“离线检查 Mock”均使用此入口。输入为 `{planId,scenarioId,caseIds?,timeoutMs?}`，默认预算 10 秒；不需要设备，不启动代理、编译图谱、生成 CA 或激活规则。

结果绑定方案/Scenario/运行时/图谱/Profile/Scene 原始字节与可执行文件 SHA；可执行文件身份不等于内存度量。取消、超时、畸形输出、身份变化和未确认清理均不会颁发准入收据。清理失败保留原进程 handle 和 journal，由 `cleanup.retry` 重试，不能对保存 PID 直接发信号。带 Scenario 的单次运行自动准入；batch 在发现或占用任何设备前准入整个输入矩阵；code suite 在设备预约前准入。可通过 `mockAdmissionId` 复用同一冻结定义的收据，消费时仍重新核对运行时、可执行文件和图谱；准入引用贯通 RunSpec、RunAttempt、事件与 execution receipt。离线准入仍要求实际运行时的 prepare/activate；上游 patch 约束、当前 TCP peer、真实 Mock 命中及业务验收不由该检查替代。

连续预览的 `debug.screen` 在原等待预算内没有新帧时返回 `waiting: {code: "FRAME_WAIT_TIMEOUT", afterSequence, timeoutMs}`，不附带 frame、不改变 streamId、不重启采集。桌面明确标记最近一次接收的参考画面；新帧到达才更新图像收据。真正的帧源故障返回 `FRAME_SOURCE_FAILED` 并停止自动重启；清理未确认返回 `RECOVERY_REQUIRED`、保留原归属并阻止恢复。显式恢复或关闭由用户发起。5 秒 lease 只约束无请求的空闲源，进行中的读取不触发关闭。此状态不放宽录制或时序断言的新帧与完整观察窗合同。


### N 设备执行与过程可解释性（源码演进）

并发按实际选中的设备集合动态分组，支持 4、5、6、8 等数量，不把“两台对照”做成产品限制。同一设备独占排队，不同设备可独立获取；失败、取消、Mock、观察和报告证据归各自设备/运行。实际实体容量仍受 USB、网络、编码和模型资源影响，当前宿主样本不承诺任意数量真机的吞吐。

实时观看显示预览交付质量、当前工作、操作结果未知和待清理状态；画面不是业务通过证明。无人值守 Agent 到达预算、无进展或前提缺失时保存明确停止回执和下一步。动作 done、独立检查和最终清理分别显示；完整业务通过要求当前运行的独立检查证据齐全。源码和宿主验证见 [最终三阶段交付](../output/evolution-final-stages-20261014/DELIVERY.md)，未改变现有安装身份。


### 独立代理与无线 Run

代理运行包、CA、冻结场景和流量存储分开管理。macOS 安装使用独立 LaunchAgent；正常停止关闭接纳，之后从 Mac、CLI 或 MCP 启动仍使用同一个系统托管入口。退出客户端不会停止常驻手动 Mock。就绪必须经过原 CA、schema、选中场景和原生 worker 校验；管理连接失败保留原归属，不能启动第二个 owner。Mac 可导出网络证据；CLI 使用 `vilox proxy evidence`，MCP 使用 `vilox_proxy` 的 `evidence` 操作。证据导出不等于业务通过。

Android 无线连接经官方配对与硬件序列号校验后保存。显式连接无线地址后，即使 USB 仍在，下一次执行也使用该无线地址；已在执行的会话保持原绑定。移除连接记录不会撤销 Android 系统中的信任。不同设备的连接变更各自受机器级租约保护，不能越过正在使用同一台设备的任务。

代码测试可正常从项目中导入 `@vilox/wright`；项目与 Service 中的同版本 SDK 使用一个公开 DSL 入口。两处版本不同会在设备派发前明确拒绝；源码和包身份继续进入冻结清单。
