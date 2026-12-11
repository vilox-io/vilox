# 常见问题与错误码

错误输出是 JSON：`error.code` 是稳定契约，`message` 是诊断细节，可能带更具体的原因。CLI 用退出码分类（64 用法、77 权限、130 取消、69/70/75 Engine 状态）。遇到未列出的错误先看 message，再按来源文件查。

## 设备与准备

### `DEVICE_KIND_UNKNOWN`

来源：`engine/internal/orchestrator/run_files.go`。

设备发现了但平台适配器无法确定它是真机还是模拟器，跑用例被拒。message 里会带上同平台各发现工具（adb/hdc/simctl）报告的失败原因。

处理：检查对应平台工具本身能否看到设备（`adb devices` / `hdc list targets` / `xcrun simctl list`），线材、授权弹窗、开发者模式；恢复后重新 `vilox device list` 再 `vilox device prepare`。

### `HARMONY_HDC_UNAVAILABLE`

来源：`engine/internal/providers/tools.go`、`engine/internal/providers/harmony/discovery.go`。

没有可用的 OpenHarmony `hdc`，或找到的 `hdc` 不是官方工具链（缺少 `oh-uni-package.json`，或混入 HMS Core 的 external bridge）。把 `OHOS_BASE_SDK_HOME` 指向 OpenHarmony SDK 根目录（例如包含 `26.0.0/toolchains/hdc`）；没有本地 SDK 时，运行 `vilox status --fix` 安装受管 toolchains。

按需启动的 Engine 从启动它的进程继承 SDK 路径。macOS 登录服务则在执行 `vilox service install` 时把该路径写入 plist。修改路径后，等当前工作结束，再从已导出新值的终端重新安装登录服务。`HDC_HOME` 仍可作为指向 `hdc` 所在目录的输入，新环境统一用 `OHOS_BASE_SDK_HOME`。

### `ANDROID_EXECUTOR_SIGNATURE_MISMATCH`

来源：`engine/internal/providers/android/preparation_install.go`。

设备上已装的 `dev.vilox.mobile` 与当前本地签名密钥不同，Android 包管理器拒绝覆盖。用已安装版本的签名密钥可以原位升级。若从使用另一把密钥的旧版本迁移到本机签名，确认执行器状态可以丢弃后，显式执行 `adb uninstall dev.vilox.mobile` 或 `vilox app uninstall --device DEVICE_ID --app dev.vilox.mobile`，再重新 `vilox device prepare`。

### `IOS_RUNNER_AUTOMATION_MODE_TIMEOUT`

来源：`engine/internal/providers/ios/connect_diagnostics.go`。

Apple XCTest 在执行器启动前等待系统进入 UI 自动化模式超时。解锁 iPhone，在「设置 → 开发者」检查「启用 UI 自动化」，在手机上确认系统提示，然后重新 `vilox device prepare`。

### `IOS_RUNNER_CERTIFICATE_NOT_TRUSTED`

Apple 拒绝启动已安装的执行器。在 iPhone 上打开「设置 → 通用 → VPN 与设备管理」，选择给执行器签名的开发者并点「信任」，然后重新 `vilox device prepare`。抓包 CA 的信任设置位于「设置 → 通用 → 关于本机 → 证书信任设置」。见 [iOS 本机签名](device-signing-setup.md#on-device-trust)。

### `DEVICE_BUSY`

来源：`engine/internal/occupy/occupy.go`。

设备正被另一个属主占用——通常是一个正在运行的批次。等设备空闲，或 `vilox run list` 找到占用中的运行后用 `vilox run cancel` 取消。

### `DEVICE_OBSERVATION_EXECUTING`

来源：`engine/internal/authority/device_ops.go`。

设备正在执行用例，`device observe` 不能抢设备端唯一的界面读取槽；当前执行格也还没有产生可展示的校验观察证据。等执行产生证据后，同一接口会返回 `source=run-evidence`、`stale=true` 的快照；等运行结束后会恢复实时读取。

### `CASE_NOT_FOUND`

来源：`engine/internal/orchestrator/run_files.go`。

`run start --cases` 里的路径在工作区根下不存在。传入工作区相对路径，例如 `cases/example.vilox.ts`。错误消息会给出工作区根供核对。

### `RECORDING_ALREADY_ACTIVE` / `RECORDING_FROM_STEP_INVALID`

来源：`engine/internal/recording/recorder.go`。

同一工作区同一台设备同时只能有一个录制会话；先 `case record stop` 停掉前一个。`fromStep` 必须是不小于 -1 的整数。

## 抓包与 CA

### `CA_NOT_INSTALLED`

来源：`engine/internal/netplane/ca_status.go`。

`device list` 的 `ca.status` 为 `needs_setup`：设备信任库里没有 Vilox CA，或同名校验值对不上。在用例声明了网络行为（`requires` 含 `network`、用例内 `ctx.net` 规则、或工作区配了 captureHosts）时这会直接拒绝该格运行，message 里带提示 `vilox capture ca --device-id <id>`；手动 `capture start` 不强制检查，但 TLS 解不了密。

`unknown` 不是同一类故障：iOS 真机、HarmonyOS、未 root 的 Android 真机没有只读信任库查询路径，`unknown` 属正常；Android 模拟器和 iOS 模拟器可读，能明确返回 `ready` 或 `needs_setup`。

处理：`vilox capture ca --device DEVICE_ID`（所有 capture 命令都需 `--workspace WORKSPACE_ID` 或 `VILOX_WORKSPACE`）。Android 真机只把证书推到 `/sdcard/Download/vilox-ca.crt`，需要在系统设置里手动安装；iOS 真机不推文件到设备，用 AirDrop 或浏览器打开 `vilox.ca` 下载，安装后到 设置 → 通用 → 关于本机 → 证书信任设置 开启完全信任；Harmony 由 Engine 自动驱动系统证书管理器导入。Android 模拟器或 iOS 模拟器装好后重新看 `device list` 的 `ca` 字段应为 `ready`；平台本身读不到信任库的设备仍会是 `unknown`。

### `ANDROID_PROXY_UNREACHABLE` / `ANDROID_PROXY_NOT_APPLIED`

来源：`engine/internal/providers/android/device_proxy.go`。

Android 自动代理写入后，`ANDROID_PROXY_NOT_APPLIED` 表示系统设置没有实际变成目标值；`ANDROID_PROXY_UNREACHABLE` 表示设备侧探测不到 Vilox capture 监听。探测只证明设备能连到 capture 监听，不证明被测 App 会使用系统代理；普通 App 可能忽略全局 `http_proxy`，此时需要在 Wi-Fi 设置里手填 `proxy.address`。

处理：确认真机和 Mac 在同一 Wi-Fi 网段、Mac 局域网 IP 未变化；重新 `vilox capture start --device DEVICE_ID`。真机抓不到流量时检查 App 是否走 Wi-Fi 代理。

### `CAPTURE_IOS_SIMULATOR_EXCLUSIVE`

来源：`engine/internal/netplane/capture.go`。

iOS 模拟器抓包共用唯一的 Mac 系统代理入口，Engine 无法把同一端口上的连接归因到具体模拟器，所以同一时间只允许一台 iOS 模拟器抓包；第二台会失败，而不是静默丢失流量证据。

处理：停止前一台的 `vilox capture stop --device DEVICE_ID`，或等其运行结束后再启动第二台。

### `HARMONY_PROXY_*` / `HARMONY_CERT_*`

来源：`engine/internal/providers/harmony/device_proxy_setup.go`、`engine/internal/providers/harmony/device_ca_setup.go`。

HarmonyOS 代理和 CA 都由 Engine 驱动系统界面自动完成：`HARMONY_PROXY_*` 表示 WLAN 代理导航、输入或保存失败，`HARMONY_CERT_*` 表示证书管理器导航或文件选择失败。

处理：不要假定固定菜单路径；先确认设备已 prepare、屏幕未锁、系统语言在已支持集合内，再重试。若系统 UI 布局不同导致节点缺失，把完整错误码和当时界面树一起反馈。

### `MAC_PROXY_TAKEN_OVER`

来源：`engine/internal/netplane/capture.go`。

iOS 模拟器抓包期间，Mac 系统代理被别的程序（如代理软件）改走，不再指向 Vilox。Vilox 不抢回。

处理：抓包期间不要操作其他代理软件；恢复后 `vilox capture stop` 再 `capture start`。如果你的日常工作流依赖某个 Mac 代理，注意 iOS 模拟器抓包会临时接管系统代理，结束才恢复。

### iOS 模拟器抓包期间 Mac 网络中断

用 `scutil --proxy` 检查 Mac 是否仍指向 Vilox 的 `127.0.0.1:9100`，用 `pmset -g log` 检查同一时间是否进入合盖休眠。Mac 唤醒并恢复联网后，可重跑受影响的用例。共用代理的范围见 [抓包边界](capture-and-mock.md#边界与代价)。

### `CAPTURE_UNAVAILABLE`

来源：`engine/internal/orchestrator/network_ops.go` 等。

抓包平面不可用：Engine 没有网络能力（`o.Net == nil`），或 WebView 脚本拿不到 capture 快照。跑用例本身不需要提前手动 `capture start`——用例声明了网络行为时 Engine 会自动建立抓包。

处理：确认 Engine 正常在跑（`vilox engine status`）；若是手动抓包场景，先 `vilox capture start --device DEVICE_ID`。

### `NETWORK_UPSTREAM_CA_INVALID`

`env set --upstream-cas` 给的 PEM 路径读不出有效证书。核对路径是 PEM 格式 CA 文件。

## 元素定位与操作

### `LOCATOR_UNAVAILABLE` / `LOCATOR_AMBIGUOUS`

来源：`engine/internal/orchestrator/ops.go`。

选择器没有匹配到任何节点（UNAVAILABLE），或匹配到多个（AMBIGUOUS）。

处理：用 `vilox device observe --device ID --tree true` 看当前界面树核对选择器；多个匹配时用 `filter`/`nth`/`getByTestId` 收窄；元素是异步出现的，用 `waitFor` 或断言的自动重试而不是手工延时。

### `TIMEOUT`

来源：`engine/internal/orchestrator/ops.go`（`errActTimeout`）。

在操作自己的 deadline 内目标一直没有稳定下来（界面一直在动，或目标始终没出现）。此时输入尚未派发。

处理：确认页面没有持续动画挡住目标；加大该操作的 `timeoutMs`；如果目标本来就不会出现，那是用例逻辑问题。

### `TEST_TIMEOUT`

来源：`worker/src/context.ts`。

整条用例的时间预算耗尽。在 `test(..., { timeoutMs })` 或 `vilox.config.ts` 的 `run.timeouts.test` 里调整；先检查是不是用例在等一个永远不会出现的状态。

### `TARGET_NOT_RENDERED_AT_AX_FRAME`

来源：`device/ios/Runner/NativeExecutor.swift`。

iOS 特有：无障碍树给出了目标的位置，但屏幕像素上该位置还没有真实渲染出目标内容（AX 帧滞后于实际绘制），在执行期限内未收敛。

处理：这一般是页面还在加载或动画中。确认 App 本身在这个页面没有无限加载；用例应在内容就绪的 UI 状态上等待后再操作。

### `OBSERVATION_SYSTEM_DIALOG`

来源：`engine/internal/orchestrator/ops.go`。

系统弹窗（权限请求等）盖住了目标 App。用例可以用 `ctx.ui.handleInterruption` 声明处理策略，或在选择器里显式匹配系统弹窗的包名。

## 用例编写

### `AUTHOR_COLLECTION_ERROR` / `AUTHOR_REGISTRATION_ERROR` / `AUTHOR_EXECUTION_ERROR`

收集/注册/执行阶段的用例侧失败。常见于：重复标题（`Duplicate test title/row`）、在收集完成后注册、`vilox.config.ts` 不合法（伴随 `INVALID_PROJECT_CONFIG`）。message 里带具体文件和原因。

### `ASSERTION_FAILED`

来源：`engine/internal/orchestrator/perception.go`、`agent_check.go`、`backend_check.go`、`visual.go`。

断言在预算内始终未满足。message 带实际值（`element did not satisfy the expectation: <actual>`）。这是正常的用例失败信号，不是底座问题：看 `runs/<runId>/` 里该步的截图和界面树确认是当时 UI 不对还是选择器/期望值写错。

### `NETWORK_ASSERTION_RESULT_INVALID` / `INVALID_ASSERTION_TIMEOUT`

断言参数问题。断言 `timeoutMs` 必须是正整数；不手写超时则继承 `run.timeouts.assertion` 预算。

## Mock

### `MOCK_FILE_CHANGED`

来源：`engine/internal/netplane/mock_library.go`。

`mock save` 携带的文件哈希与磁盘当前内容不一致——规则文件在上次读取后被改动了（手工编辑或另一个客户端）。重新 `mock list` 读取最新内容再改再存。

### `MOCK_SCOPE_MISSING` / `UNSCOPED_MOCK_RULES_UNSUPPORTED` / `INVALID_MOCK_SCOPES`

来源：`worker/src/runner-collect.ts`、`engine/internal/workersup/supervisor.go`。

用例 `network.scope` 引用了项目配置里不存在的具名 Mock scope（MOCK_SCOPE_MISSING）；或 Mock 规则没有放在具名 scope 里——项目配置和 MockSet 不支持顶层 rules；或 scopes 结构本身不是"具名规则数组"的对象。核对用例的 `network.scope` 与 vilox.config.ts 中的 scopes 定义是否一致。

## Engine 与权限

### `ENGINE_HANDSHAKE_FAILED`

来源：`engine/cmd/vilox/main.go`。

CLI 和正在运行的 Engine 契约版本不一致——通常发生在升级其一而未重启/重装其二。

运行 `vilox version`，比较 CLI 与 `daemon` 的 `protocolVersion` 和 `schemaHash`。确认当前使用的 CLI 与目标 Runtime 来自同一构建。已有本地载荷时，可用 `vilox update --runtime DIR` 发布该版本。随后再用 `vilox version` 核对运行实例。

### `ENGINE_BUSY` / `ENGINE_CLOSING` / `ENGINE_STOPPED` / `RUNTIME_IN_USE` / `RUNTIME_NOT_INSTALLED`

- `ENGINE_BUSY`、`ENGINE_CLOSING` 或 `RUNTIME_IN_USE`：用 `vilox engine status` 确认实例状态，等待占用资源的操作结束。
- `ENGINE_STOPPED`：实例已停止，普通命令会保留停止状态。确认恢复使用后，运行 `vilox engine start`。
- `RUNTIME_NOT_INSTALLED`：用 `vilox version` 检查 Runtime 登记。有本地载荷时，运行 `vilox engine install --runtime DIR` 安装，再执行原命令。

### `RUNTIME_SIGNING_IDENTITY_CHANGED`

已有 Runtime 使用开发证书签名，而候选发布的签名身份不同；安装器会保留旧 Runtime，不会用另一套代码身份覆盖 macOS 隐私授权。若是开发版迁移到公开版，先停止 Vilox，把 `$HOME/Library/Application Support/dev.vilox.runtime` 备份并移开，再重新安装。不要移动 `dev.vilox.studio`（工作区、会话和模型数据）或用户工作区；迁移后 macOS 权限需要重新授权。完整步骤见[安装与更新](../packaging/upgrade.md#migrate-a-development-runtime)。

### 更新后 macOS 再次请求访问「文稿」

macOS 用 Engine 的代码签名识别文件权限。使用 ad-hoc 签名的构建以二进制哈希作为签名要求，换包后可能在首次访问「文稿」等受保护目录时重新请求授权。本机构建可以通过 `packaging/plugin.py build --sign-identity` 使用同一个 macOS 代码签名身份。手机执行器的签名由各平台的设备准备流程管理。

### `RUNTIME_DIRECTORY_UNSAFE`

Runtime 目录必须是当前用户拥有、权限为 `0700` 的真实目录，不能是符号链接。修正目录 owner 后运行 `chmod 700 <runtime-directory>`，再重试。不要用递归删除来“修复”权限。

### `FORBIDDEN` / `HUMAN_REQUIRED`

来源：`engine/internal/authz/authz.go`。

该操作需要人类显式授权或当前上下文无权执行（退出码 77）。在 Studio/授权流程里确认后再试。

### `WORKSPACE_REQUIRED`

该方法需要工作区。传 `--workspace WORKSPACE_ID` 或设置 `VILOX_WORKSPACE`。

`vilox capture` 系列命令都属于这类方法；缺工作区时 Engine 侧也可能返回 `CAPTURE_WORKSPACE_REQUIRED`。

## 无线连接

### `WIRELESS_PAIRING_UNSUPPORTED` / `DEVICE_PAIRING_ADDRESS_REQUIRED`

配对码方式只支持 Android；给了 `pairingCode` 就必须同时给 `pairingAddress`。

### `IOS_WIRELESS_NOT_CONNECTED` / `IOS_EXPLICIT_COREDEVICE_TARGET_REQUIRED`

iOS 无线：没有发现已配对且连上的局域网 iOS 设备，或发现多台需要显式指定 `--address`（CoreDevice 标识）。先用 Xcode 配对并确认设备在同一局域网。

### `DEVICE_ADDRESS_REQUIRED` / `EXPLICIT_DEVICE_NETWORK_ADDRESS_REQUIRED`

Android/Harmony 无线连接必须给 `host:port` 形式的地址。
