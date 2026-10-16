# `@vilox/device`

`@vilox/device` 是 Vilox 的三端设备层，提供一个 `Driver` 合同和每个平台唯一实现：

- Android：adb、Vilox Helper、ARTEMIS 语义树；
- iOS：本地构建和签名的 WDA / XCTest；
- HarmonyOS：DevEco SDK HDC 与官方 UiTest。

Driver 负责设备发现、App 身份、启动、观察、受保护动作、可选日志/视频/WebView 和资源关闭。它不包含测试规划、业务 Fixture、verdict、业务 Store 实现或模型逻辑。原生资源只通过最小 ownership journal 端口登记归属与关闭证据。

Android Helper 连接在写请求之前失败时返回 `HELPER_REQUEST_NOT_SENT`，诊断保留 requestId、command 和 connect 阶段；这不是远端动作收据。开始写请求后即保留 native pending，写入成功也不代表远端动作完成。响应丢失时不自动重播；清理须取得原 Helper 实例的归静证明。任一依赖 reader 清理失败时，共享 forward owner 保留通道，当前会话可重试清理；只有依赖全部关闭后才释放剩余 forwards。

可选 `openFrameSource()` 使用统一的新鲜帧合同：调用方用源内 `sequence` 要求下一张更新帧，`receivedAt` 表示主机收到完整图像的时间。iOS 使用每会话随机端口、只绑定 loopback 的 WDA MJPEG；Android 使用包内 scrcpy H.264 和 FFmpeg 解码器。HarmonyOS 未配置连续源时明确使用官方 UiTest 快照；显式选择已签名、已安装的独立 Vilox Helper 后，使用官方 TestKit 连续获取 PNG，经认证 loopback 通道传回。连续指源持续生产图像，不保证视频帧率；采集请求上限每秒 10 次，实际速率取决于设备。单次 Android 观察的截图仍由 Helper 的无障碍截图提供，Android 10 使用 `screencap`。已选源启动失败直接失败，来源、取消与关闭由同一 Driver 管理。

`next()` 默认等待本次调用之后的新帧；指定 `afterSequence` 才能读取较早请求之后保留的帧。`DeviceSession.trackedDriver` 返回的帧源继续使用同一设备队列，原生采集未结束时不会派发其他设备操作或释放租约。MJPEG 断流会清空保留的画面并拒绝后续读取；需要显式关闭并重新打开帧源。

同一 Driver 的 `FrameSourcePool` 让时间窗观察和录像共享一个原生帧源；每个消费者持有独立 lease，关闭观察不会关闭仍在录像的源。最后一个 lease 关闭才释放原生源，失败关闭保留归属并可重试。录像后台快照仍进入设备队列，避免与前台动作交错。

iOS 图像流与主控制端口使用同一个会话令牌，无有效令牌时不发送截图。运行器清单必须声明 `authenticated-loopback-mjpeg` 合同；旧 WDA 产物会在启动前拒绝，需要重新构建对应的模拟器或真机产物。

`elementId` 是一次 `Observation` 内部的原生节点引用，仅供 Driver 在当前观察上
执行原子动作；它不是测试作者可保存的 Locator。ViloxWright 负责把 role、文本、
resource ID、层级和状态组合成稳定 Locator，并在执行前解析成新的 `elementId`。
普通测试作者不直接导入本包。

Android 的 ARTEMIS 语义投影保留窗口归属/层级、绘制顺序、标题角色、输入提示、错误与状态描述；子节点继承其窗口元数据，键盘和高层窗口才能正确参与遮挡判断。输入提示可用 `getByPlaceholder()`，原生标题可用 `getByRole('heading')`。密码节点及其子树的相关文本不会进入模型观察或树证据。

动作绑定当前 observation。Driver 在派发前重新观察，拒绝过期、歧义、不可见、禁用或跨 App 的目标。传输错误保留 unknown outcome，由 Wright 停止后续动作。

WebView 原生端口可用于 Android、iOS、Harmony。Android 需所选 App 暴露调试 WebView；iOS 需 inspectable WKWebView，WebKit Inspector 目标绑定已安装 App 的 native PID。iOS 传输依赖 `appium-remote-debugger@17.5.8`，维护源为 [Appium iOS monorepo](https://github.com/appium/appium-ios/tree/f674d8563c83ddaf61921464dfa6cc4618ef8e5e/packages/remote-debugger)，不是已迁移的旧独立仓库。

Harmony 需 API 20+ 的 `WebviewController.setWebDebuggingAccess(true, PORT)`，并让宿主 `VILOX_HARMONY_WEBVIEW_PORT` 指向同一端口。归属核验要求读取 native App PID/start/UID 与 `/proc/net/tcp{,6}` 中唯一监听 inode；无法核验时拒绝。forward 创建前登记持久归属，关闭只移除仍与记录相符的 route；不部署或替换 agent.so。三端都拒绝过期文档/frame、禁用或遮挡目标；Locator、auto-wait 与断言仍属于 Wright。

WebKit 依赖的许可证按锁定版本检查：双许可按 SPDX 的选择语义评估，Sharp/libvips 的 LGPL 例外逐个记录在 `third_party/license-exceptions.json`。例外通过只代表依赖元数据获准；实际分发仍须包含相应许可、声明及其他适用材料。

`scroll` 是绑定容器 `elementId` 的设备动作。三端先用新观察确认容器，再计算位于可交互区域且不经过嵌套滚动子区域的拖动；Locator 的搜索和停止策略仍属于 Wright。

`appIdentity(appId, {strong:true})` 的 `contentIdentity` 使用 SHA-256 与明确覆盖范围。Android 覆盖全部安装 APK/split APK；iOS 模拟器覆盖整个安装 bundle，包括主程序之外的动态库和资源。两次清单/文件状态核对期间有变化即拒绝发布身份。iOS 真机和 HarmonyOS 的版本元数据不等于内容身份，Wright 不使用它们启用严格回放。

```sh
npm run build -w @vilox/device
npm run check -w @vilox/device
```

安装后的原生资源默认来自本包 `assets`，Desktop 使用外置的 `native-assets`。
`VILOX_DEVICE_ASSETS` 只用于显式覆盖。模拟器 WDA 随包提供；iPhone 的默认产品
目录为当前用户 `~/.vilox/ios-wda/physical`，可通过 `VILOX_IOS_WDA_ROOT` 覆盖。
Workbench 的 `vilox setup ios --device UDID --team TEAM_ID` 使用包内
`assets/ios-wda/source` 构建，只使用用户自己的本机签名，默认不注册设备或
更新 provisioning。个人签名产品不进入通用包，许可证和构建来源随包保留。

原生子进程由创建它的资源所有者登记和关闭；关闭等待实际 close 事件，持久归属记录不能作为直接 kill 某个 PID 的授权。iOS WDA 可通过本次运行的认证 endpoint 请求冷恢复，确认资源退出后才释放设备。

`createRecording(sink, runId)` 无副作用地构造 `Recording`，会话先登记清理，再调用 `start()`。关闭前 `quiesce()` 停止生产新任务，`stop()` 等待在途采集、编码、归档与源关闭，并返回 artifacts、completeness、source 和 mode。Android 原生 MP4 按 180 秒上限自动续段；iOS 模拟器/真机共用认证 WDA MJPEG，Harmony 模拟器/真机共用官方 UiTest 原生帧源，均由受管 FFmpeg 编码。帧日志记录真实收帧/写入时间、序号、尺寸与 hash；配置采样间隔不保证设备达到该速率。MP4 不含音频，产物或写入不完整明确返回 partial。Android 11+ 另有 `audio.probe`：使用包内 scrcpy 服务测量整台设备的播放 PCM，返回 RMS/peak 和实际 sample count；它不提供单 App 的声音归属，也不使用宿主机或麦克风声音冒充设备播放。

`openTunnel(hostPort, devicePort)` 只在拥有会话的 Android/Harmony 创建新的反向 TCP 映射；先落盘归属，核对原生读回，关闭时只删除仍匹配的映射。既有或被替换的路由保留。Network 如何使用该路由由 Product 决定，Device 不拥有代理、证书或协议断言。


### 原生操作与观察

集成端口 `DeviceOperationSchema` / `deviceOperation` 和操作目录由 CLI/MCP 共用；调用方必须持有 `DeviceSession`。`apps.*` 提供清单、身份、安装、卸载、启动和终止。系统端口提供有条件支持的 `logs.read`、`keyboard.*`、`clipboard.*`、`orientation.*`、`permissions.read/set`。支持状态会区分 available / requires_setup / unsupported / unavailable，并列出原生条件；没有跨平台成功占位。

安装回执仅表示原生包管理器确认，不证明安装了某个源码构建。卸载还会核对 inventory；启动核对前台 App。权限管理回执不替代被测 App 的权限 UI 行为断言。Android 旋转设置核对 WindowManager 策略，App 的 manifest 仍可能限制界面方向。

`diffObservation` 通过原生节点身份计算新增、删除、改变、顺序和本地 ID 映射；`applyObservationDelta` 验证基线再重建。三端均支持已观察集合的增量；个别缺失/重复身份节点完整刷新，部分树保留 treeComplete:false。没有共有原生身份、设备/App/方向改变或读取失败时返回全量；removed 不证明元素从整个 App 消失。

iOS `keyboard.hide` 在键盘可见时要求显式的 `dismissKey`，例如已观察到的 `Return`；只允许键盘内唯一匹配的原生 Key/Button，执行后核对键盘消失。该按键可能触发表单提交，因此引擎不会猜测一个按键或盲点空白区域。

`observe({completeTree:true})` 请求当次完整原生可访问范围，默认仍可使用轻量观察。Android 包含不可见节点和全部交互窗口；iOS 接受 WDA 原生深度/子节点/总数回执；Harmony 使用未过滤 UiTest 窗口并校验前后原生上下文。截断、无效节点或上下文变化不能形成完整性证明；零面积节点仍保留，完整范围不包含未加载的 UI。

`tap_point` 可携带归一化 `region`，要求点击位于其中，三端派发前核对该区域全部像素。Device 不判断基线是否业务正确，也不调用定位模型。

Android clipboard 需要 `foreground:true`，临时聚焦同一 Helper 的 Activity 后恢复原 App；确认销毁前不释放 pending 操作或端口。权限通过当前用户的 PackageManager 读取，pm grant/revoke 后再次核对；未确认结果返回 unknown。iOS 模拟器使用 simctl pasteboard/privacy；iOS 真机剪贴板需要 `foreground:true`，临时聚焦本会话 WDA Runner，读取后恢复并核验原 App。Harmony 的 `permissions.read` 核对当前用户、BundleManager App/UID/token 及声明权限状态。iOS 真机权限管理、Harmony 权限修改和剪贴板仍明确 unsupported。

Android 捕获关闭 input/control/clipboard/settings 通道；每次运行拥有唯一远端 JAR、scid 和核验后的原生进程。异常退出恢复仅在本次原生进程与启动 shell 都已结束、远端文件哈希匹配时释放资源；不依据磁盘 PID 杀进程。

Harmony 连续源使用第一方 `dev.vilox.helper` 的已签名 `entry` / `entry_test` 模块，独立于被测 App；被测 App 重启不会终止 Helper。签名源在被测 App 启动前准备，观察、录像和时间窗口共享同一生产者；截图读取必须取得请求之后的新帧，并保留前后 UI 树一致性检查。选定源失败不改走 CLI 截图。Vilox 不部署或替换 `/data/local/tmp/agent.so`。每次采集有随机令牌、官方 TestKit 生命周期、独立缓存文件和经核验的 TCP forward；关闭必须同时确认原生缓存清理回执、宿主进程退出和映射删除，未证实就保留归属。冷恢复不杀磁盘记录的 PID。选择签名 manifest 只证明所选本地 HAP 字节和当前运行身份，不构成被测 App 的强内容身份。

签名产品属于使用者，包内仅分发第一方源码与构建入口。先生成新工程，在 DevEco Studio 中为它自动签名并让 product 选择对应的 signingConfig，再构建新输出目录：

```sh
vilox setup harmony --prepare --output /absolute/new-signing-directory
vilox setup harmony --signing-project /absolute/prepared-project --output /absolute/new-build-directory
```

用公开 App 安装端口显式安装 manifest 的 `entryHap.file` 和 `hap`，执行时设置
`VILOX_HARMONY_SCREEN_RUNNER=/absolute/new-build-directory/manifest.json`。
该配置不会自动签名、安装或改设备权限；包内不含账号证书、profile 或个人 HAP。

iPhone `logs.launch` 必须显式设置 `restartApp:true` 与有界 `follow` 选项。它通过 CoreDevice 重启所选 App、读取 stdout，停止时终止该 App；不依赖 WDA，也不冒充 `logs.read` 的历史日志或统一系统日志。结果保留真实启动 PID、captureId、完整性限制与字节 hash。XCTest 启动失败会保留诊断日志，日志采集子进程和 Unix 进程组均登记退出证据。

`EnvironmentTransaction` 只拥有原生设置的读取、写入与恢复，测试生命周期属于 Wright。Android 支持主题、fontScale、三项 animationScale；iOS 模拟器支持 appearance/contentSize；真机 iOS/Harmony 不提供这些设置的控制。缺失 Android 设置按 absent row 恢复，不发明默认值。部分写失败仍可反序恢复，中途独立改动时保留失败清理。

`appData.reset` 需要 `confirmAppId` 与 appId 完全相同，Wright 另限制为所选被测 App。Android 使用当前用户的 PackageManager clear；iOS 模拟器先核验系统返回的唯一 data container、终止 App、再次确认归属，保留系统 container metadata 后核对清空。iPhone/Harmony 不提供该合同，不能用卸载重装冒充清数据。

`perf.sample` 读取稳定 App/PID/start/UID 绑定的原生内存或 CPU 窗口。Android 使用 /proc 与 PID/App 绑定的 dumpsys meminfo；Harmony 使用 /proc；iOS 模拟器使用原生宿主进程 RSS/CPU 累计时间，iPhone 使用受管 xctrace Activity Monitor 的 RSS 与进程 lifetime reference。iPhone CPU 明确 unsupported，缺失样本或进程变化直接拒绝。

`crashes.list/detail` 要求 App 和显式 UTC 时间窗，detail 以原始记录 SHA-256 定位。来源分别为 Android ApplicationExitInfo、iOS IPS/CoreDevice systemCrashLogs、Harmony 原生 faultlogger；进程、时间、原生方法与 bytes hash 随结果保留。Android 同时报告设备毫秒时钟校准及不确定度；iOS/Harmony 按原生日志 UTC 窗口过滤，未证实宿主偏移。`complete` 只表示本次受限的保留清单未被截断，`historyComplete:false` 永远不能证明历史上没有崩溃。

Passive continuous `next()` waits can reject with `FrameWaitTimeoutError` without closing their source or returning cached pixels. Snapshot capture, native `captureFresh()` barriers, cancellation and producer errors remain failures. A recording or temporal assertion still requires its declared fresh frames; a wait deadline is not complete evidence. Failed last-consumer cleanup retains the original source until an explicit close retry succeeds.

## Existing-owner Android channel reconciliation

The owned Android Driver exposes `connectionState()` and
`reconcileConnection({requestId, expectedGeneration, expectedHelperInstance})`.
Use the original DeviceSession's dedicated reconciliation method, including after
cleanup failure; it never reopens normal input. The default owned-driver scope
persists state in `native-drivers`; manually constructed drivers without that
scope have memory-only state. Service exposes the persistence distinction.

One explicit attempt records intent, allocates a different no-rebind Helper port
and sends one health request. A pending request requires recoveryProtocol 1 to
return exact settlement or an admission fence. Idle health, changed identity,
missing capability or unavailable proof cannot clear it. Known not-sent failures
create no invented native work. Old Helper builds still support normal capture.

A proved receipt binds the health request ID, original Helper/generation,
replacement port/generation, request settlement and old-route retirement.
Duplicate recovery request IDs never dispatch again. Unknown request history and
business results remain; old targets require a new observation, and close/cleanup
needs its separate result. This source stage does not install a Helper or modify
old device journals.


`FrameSourcePool` leases optionally expose `quality()`. Sequence gaps belong to each consumer; a preview reading every source frame does not prove a slower recording saw every frame. Recording persists its own gaps as partial coverage. The first frame establishes a consumer baseline; this metric cannot prove native capture completeness.

`DevicePool` schedules an arbitrary selected device set through per-device acquisition slots, with no special two-device path. Different devices acquire concurrently while each device stays FIFO. Cancellation and shutdown settle admitted work; late lease cleanup failures retain identity for `retryCleanup`, rather than opening a replacement owner. Parameterized 4/5/6/8 host fixtures are not a physical capacity benchmark.
