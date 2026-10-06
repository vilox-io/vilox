# `@vela/device`

`@vela/device` 是 Vela 的三端设备层，提供一个 `Driver` 合同和每个平台唯一实现：

- Android：adb、Vela Helper、ARTEMIS 语义树；
- iOS：本地构建和签名的 WDA / XCTest；
- HarmonyOS：DevEco SDK HDC 与官方 UiTest。

Driver 负责设备发现、App 身份、启动、观察、受保护动作、可选日志/视频/WebView 和资源关闭。它不包含测试规划、业务 Fixture、verdict、业务 Store 实现或模型逻辑。原生资源只通过最小 ownership journal 端口登记归属与关闭证据。

可选 `openFrameSource()` 使用统一的新鲜帧合同：调用方用源内 `sequence` 要求下一张更新帧，`receivedAt` 明确表示主机收到完整图像的时间，并不伪装成设备拍摄时钟。iOS 使用每会话随机端口、只绑定 loopback 的 WDA MJPEG；Android 11+ 使用同一个 Helper 的系统无障碍截图，Android 10 明确使用 `screencap`，原生失败不切换通道；HarmonyOS 使用官方 UiTest 快照。Android 原生截图仍受系统限频限制，不是高帧率视频流。三者共享单一所有者、串行捕获、取消和幂等关闭语义，来源字符串会明确区分连续流与按需快照。

`next()` 默认等待本次调用之后的新帧；指定 `afterSequence` 才能读取较早请求之后保留的帧。`DeviceSession.trackedDriver` 返回的帧源继续使用同一设备队列，原生采集未结束时不会派发其他设备操作或释放租约。MJPEG 断流会清空保留的画面并拒绝后续读取；需要显式关闭并重新打开帧源。

同一 Driver 的 `FrameSourcePool` 让时间窗观察和录像共享一个原生帧源；每个消费者持有独立 lease，关闭观察不会关闭仍在录像的源。最后一个 lease 关闭才释放原生源，失败关闭保留归属并可重试。录像后台快照仍进入设备队列，避免与前台动作交错。

iOS 图像流与主控制端口使用同一个会话令牌，无有效令牌时不发送截图。运行器清单必须声明 `authenticated-loopback-mjpeg` 合同；旧 WDA 产物会在启动前拒绝，需要重新构建对应的模拟器或真机产物。

`elementId` 是一次 `Observation` 内部的原生节点引用，仅供 Driver 在当前观察上
执行原子动作；它不是测试作者可保存的 Locator。VelaWright 负责把 role、文本、
resource ID、层级和状态组合成稳定 Locator，并在执行前解析成新的 `elementId`。
普通测试作者不直接导入本包。

Android 的 ARTEMIS 语义投影保留窗口归属/层级、绘制顺序、标题角色、输入提示、错误与状态描述；子节点继承其窗口元数据，键盘和高层窗口才能正确参与遮挡判断。输入提示可用 `getByPlaceholder()`，原生标题可用 `getByRole('heading')`。密码节点及其子树的相关文本不会进入模型观察或树证据。

动作绑定当前 observation。Driver 在派发前重新观察，拒绝过期、歧义、不可见、禁用或跨 App 的目标。传输错误保留 unknown outcome，由 Wright 停止后续动作。

`scroll` 是绑定容器 `elementId` 的设备动作。三端先用新观察确认容器，再计算位于可交互区域且不经过嵌套滚动子区域的拖动；Locator 的搜索和停止策略仍属于 Wright。

`appIdentity(appId, {strong:true})` 的 `contentIdentity` 使用 SHA-256 与明确覆盖范围。Android 覆盖全部安装 APK/split APK；iOS 模拟器覆盖整个安装 bundle，包括主程序之外的动态库和资源。两次清单/文件状态核对期间有变化即拒绝发布身份。iOS 真机和 HarmonyOS 的版本元数据不等于内容身份，Wright 不使用它们启用严格回放。

```sh
npm run build -w @vela/device
npm run check -w @vela/device
```

本地原生资源由 `VELA_DEVICE_ASSETS` 指定；iOS 真机 WDA 产物由 `VELA_IOS_WDA_ROOT` 指定，不进入通用 Mac 包。

原生子进程由创建它的资源所有者登记和关闭；关闭等待实际 close 事件，持久归属记录不能作为直接 kill 某个 PID 的授权。iOS WDA 可通过本次运行的认证 endpoint 请求冷恢复，确认资源退出后才释放设备。

`createRecording(sink, runId)` 无副作用地构造 `Recording`，会话先登记清理，再调用 `start()`。关闭前 `quiesce()` 停止生产新任务，`stop()` 等待在途采集、编码、归档与源关闭，并返回 artifacts、completeness、source 和 mode。Android 原生 MP4 按 180 秒上限自动续段；iOS 模拟器/真机共用认证 WDA MJPEG，Harmony 模拟器/真机共用 UiTest 采样，均由受管 FFmpeg 编码。鸿蒙采样媒体属于低频画面证据；帧日志记录真实收帧/写入时间、序号、尺寸与 hash。没有音频，产物或写入不完整明确返回 partial。

`openTunnel(hostPort, devicePort)` 只在拥有会话的 Android/Harmony 创建新的反向 TCP 映射；先落盘归属，核对原生读回，关闭时只删除仍匹配的映射。既有或被替换的路由保留。Network 如何使用该路由由 Product 决定，Device 不拥有代理、证书或协议断言。


### 原生操作与观察

集成端口 `DeviceOperationSchema` / `deviceOperation` 和操作目录由 CLI/MCP 共用；调用方必须持有 `DeviceSession`。`apps.*` 提供清单、身份、安装、卸载、启动和终止。系统端口提供有条件支持的 `logs.read`、`keyboard.*`、`clipboard.*`、`orientation.*`、`permissions.read/set`。支持状态会区分 available / requires_setup / unsupported / unavailable，并列出原生条件；没有跨平台成功占位。

安装回执仅表示原生包管理器确认，不证明安装了某个源码构建。卸载还会核对 inventory；启动核对前台 App。权限管理回执不替代被测 App 的权限 UI 行为断言。Android 旋转设置核对 WindowManager 策略，App 的 manifest 仍可能限制界面方向。

`diffObservation` 通过原生节点身份计算新增、删除、改变、顺序和本地 ID 映射；`applyObservationDelta` 验证基线再重建。三端均支持已观察集合的增量；个别缺失/重复身份节点完整刷新，部分树保留 treeComplete:false。没有共有原生身份、设备/App/方向改变或读取失败时返回全量；removed 不证明元素从整个 App 消失。

iOS `keyboard.hide` 在键盘可见时要求显式的 `dismissKey`，例如已观察到的 `Return`；只允许键盘内唯一匹配的原生 Key/Button，执行后核对键盘消失。该按键可能触发表单提交，因此引擎不会猜测一个按键或盲点空白区域。

`observe({completeTree:true})` 请求当次完整原生可访问范围，默认仍可使用轻量观察。Android 包含不可见节点和全部交互窗口；iOS 接受 WDA 原生深度/子节点/总数回执；Harmony 使用未过滤 UiTest 窗口并校验前后原生上下文。截断、无效节点或上下文变化不能形成完整性证明；零面积节点仍保留，完整范围不包含未加载的 UI。

`tap_point` 可携带归一化 `region`，要求点击位于其中，三端派发前核对该区域全部像素。Device 不判断基线是否业务正确，也不调用定位模型。

Android clipboard 需要 `foreground:true`，临时聚焦同一 Helper 的 Activity 后恢复原 App；确认销毁前不释放 pending 操作或端口。权限通过当前用户的 PackageManager 读取，pm grant/revoke 后再次核对；未确认结果返回 unknown。iOS 模拟器使用 simctl pasteboard/privacy；真机和 Harmony 未提供已验证的通用剪贴板/权限端口时仍明确 unsupported。
