# 常见问题与错误码

错误输出是 JSON：`error.code` 是稳定契约，`message` 是诊断细节，可能带更具体的原因。CLI 用退出码分类（64 用法、77 权限、130 取消、69/70/75 Engine 状态）。遇到未列出的错误先看 message，再按来源文件查。

本文档跟随 `main` 更新。安装器会取得最新公开稳定版，版本专属错误与字段请结合对应发布标签排查。0.2.0 之前记录的运行使用 `captureCleanupErrors`，并且没有 `evidenceIncomplete` 与尝试级矩阵字段。

## 设备与准备

### `DEVICE_KIND_UNKNOWN`

来源：`engine/internal/orchestrator/run_files.go`。

设备发现了但平台适配器无法确定它是真机还是模拟器，跑用例被拒。message 里会带上同平台各发现工具（adb/hdc/simctl）报告的失败原因。

检查平台工具能否看到目标设备（Android Studio Device Manager、`hdc list targets` 或 `xcrun simctl list`），并核对线材、授权弹窗和开发者模式。恢复后用 `vilox device list` 确认目标，再执行 `vilox device prepare --workspace WORKSPACE_ID --device-id DEVICE_ID`。

### `HARMONY_HDC_UNAVAILABLE`

来源：`engine/internal/providers/tools.go`、`engine/internal/providers/harmony/discovery.go`。

没有可用的 OpenHarmony `hdc`，或找到的 `hdc` 不是官方工具链（缺少 `oh-uni-package.json`，或混入 HMS Core 的 external bridge）。把 `OHOS_BASE_SDK_HOME` 指向 OpenHarmony SDK 根目录（例如包含 `26.0.0/toolchains/hdc`）；没有本地 SDK 时，运行 `vilox status --fix` 安装受管 toolchains。该命令同时按需安装 Android Platform-Tools（adb）、受管 Go 工具链，并触发 Xcode Command Line Tools 安装。

按需启动的 Engine 从启动它的进程继承 SDK 路径。macOS 登录服务则在执行 `vilox service install` 时把该路径写入 plist。修改路径后，等当前工作结束，再从已导出新值的终端重新安装登录服务。`HDC_HOME` 仍可作为指向 `hdc` 所在目录的输入，新环境统一用 `OHOS_BASE_SDK_HOME`。

### `ANDROID_EXECUTOR_SIGNATURE_MISMATCH`

来源：`engine/internal/providers/android/preparation_install.go`。

设备上 `dev.vilox.mobile` 的签名与本次准备使用的密钥不同。同版校验和跨版覆盖安装都可能发现冲突，例如从 v0.0.8 发布者签名迁到 v0.0.9 本机签名，或换了 Mac。优先使用原密钥原位升级，保留执行器数据和权限。

**只有决定换签名密钥，且接受删除当前 Android 用户的执行器数据和权限时，才手动卸载执行器。** 多台设备在线时，用 `vilox workspace list` 按目录核对 `workspaceId`，用 `vilox device list` 按名称、平台和真机或模拟器类型核对 `deviceId`。切换目标后重新核对两项 ID。

准备失败时，`reason` 会给出带这两个 ID 的命令。也可将下例的 `WORKSPACE_ID`、`DEVICE_ID` 换成目标值。

```sh
vilox app uninstall --workspace WORKSPACE_ID --device-id DEVICE_ID --app-id dev.vilox.mobile
```

卸载成功后，在同一台设备、同一 Android 用户下重新准备，确认返回 `"ok": true`。详见[更换 Android 签名密钥](device-signing-setup.md#changing-the-android-signing-key)。

```sh
vilox device prepare --workspace WORKSPACE_ID --device-id DEVICE_ID
```

### `IOS_SIGNING_*` / `HARMONY_SIGNING_*`

- iPhone 真机需要 Apple Development 证书和开发描述文件。遇到 `IOS_SIGNING_PROFILE_APP_ID_MISMATCH`，核对团队注册的明确 Runner Bundle ID。遇到 `IOS_SIGNING_PROFILE_DEVICE_NOT_COVERED`，核对目标 iPhone 的 UDID。[iPhone 签名步骤](device-signing-setup.md#part-1--ios-physical-device)
- 鸿蒙真机首装在 Studio「设备 → 准备设备」导入 DevEco 项目根目录的 `build-profile.json5`。导入后的执行器身份独立保存在 `~/.vilox/harmony-runner-signing.json`，优先用于 `dev.vilox.mobile`；被测应用优先读 `~/.vilox/harmony-signing/<bundle>.json`，缺少该文件才回退 `~/.vilox/device-signing.json` 的全局 `harmony` 及其 `profiles`。
- `HARMONY_SIGNING_CERT_PROFILE_MISMATCH` 表示本机选择的 `certPath` 叶子证书与所选 `.p7b` 内嵌开发证书不配对。该错配在签装前于 Mac 上检出，卸载设备上的旧包无效。用 AppGallery Connect 给同一证书和对应包名重新申请 debug profile，更新适用文件后重试。排查入口是错误里的稳定 code/message、本机对应签名 JSON 的路径与字段、以及[鸿蒙签名材料读取顺序](device-signing-setup.md#where-vilox-reads-harmonyos-signing-material)。[鸿蒙首装步骤](device-signing-setup.md#first-install-in-studio)

### `IOS_RUNNER_AUTOMATION_MODE_TIMEOUT`

来源：`engine/internal/providers/ios/connect_diagnostics.go`。

Apple XCTest 等待系统进入 UI 自动化模式超时。解锁 iPhone，在「设置 → 开发者」检查「启用 UI 自动化」，在手机上确认系统提示，然后用 `vilox device prepare --workspace WORKSPACE_ID --device-id DEVICE_ID` 准备目标设备。

### `IOS_RUNNER_CERTIFICATE_NOT_TRUSTED`

Apple 拒绝启动已安装的执行器。在 iPhone 的「设置 → 通用 → VPN 与设备管理」核对给 Runner 签名的开发者，确认身份后由设备所有者决定是否信任，再在 Studio 点「准备设备」。抓包 CA 的信任设置位于「设置 → 通用 → 关于本机 → 证书信任设置」。见 [iOS 本机签名](device-signing-setup.md#on-device-trust)。

### iOS 软件键盘可见性

只有断言 `keyboardVisible` 的用例需要此设置，普通 UI 点击、输入和断言不需要。Xcode 27 中打开 **Device Hub → Device → Keyboard**，关闭 **Simulate Hardware Keyboard**；聚焦输入框后，按需使用 **Toggle Software Keyboard**。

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

### 抓包清理异常

运行结束时，释放代理、反向映射或监听端口可能失败。**用例通过时也可能出现清理异常。** 在 Studio「运行」中查看「抓包清理异常」提示，或用原工作区和运行 ID 查询。

```sh
vilox run get --workspace WORKSPACE_ID --run-id RUN_ID
```

`result.cleanupErrors` 是数组，每项为
`{deviceId, resource, code}`，`resource` 是 `app`、`webview` 或
`capture`。任一项存在都代表收尾失败，即使用例全部通过也不能验收。
显示「收尾中」（`phase: finishing`）时，等运行结束后再核对。手动抓包则看
「停止抓包失败」提示或 `capture stop` 返回的错误。

| 出错的设备 | 核对位置和错误含义 |
| --- | --- |
| Android | `ANDROID_PROXY_RESTORE_NOT_APPLIED` 表示全局代理读回值与原值不符。把 `SERIAL` 替换为目标设备的 ADB 序列号，用 `adb -s SERIAL shell settings get global http_proxy` 只读检查。模拟器还可用 `adb -s SERIAL reverse --list` 核对映射。 |
| iPhone | 在抓包时使用的 Wi-Fi 详情里核对「配置代理」。`IOS_PROXY_NETWORK_CHANGED` 表示网络已变，`IOS_WIFI_NETWORK_IDENTITY_UNVERIFIED` 表示无法核实网络身份。 |
| 鸿蒙 | 在原 WLAN 详情里核对代理。`HARMONY_PROXY_RESTORE_NETWORK_CHANGED` 表示已切换网络，`HARMONY_PROXY_RESTORE_NOT_APPLIED` 表示读回时仍是抓包地址。 |
| iOS 模拟器 | 用 `scutil --proxy` 核对 Mac 的 HTTP、HTTPS 和 SOCKS 代理。若仍指向 Vilox，按[恢复 Mac 代理](#恢复-mac-代理)处理。 |

iPhone 和鸿蒙真机按设备和 Wi-Fi 名称在本机保存待恢复的代理。抓包中途切换网络时，旧网络可能仍指向原来的抓包地址。结束原会话后，可以在新网络上独立抓包。下次连回旧网络时，解锁并准备好设备，在原工作区执行以下命令，再核对该网络的代理。

```sh
vilox capture stop --workspace WORKSPACE_ID --device-id DEVICE_ID
```

恢复时只处理当前网络上仍匹配 Vilox 写入值的代理。若已手动修改，保留新值。若问题持续，记录
`runId`、`deviceId`、`resource` 和 `code`。

### `CAPTURE_OWNER_CONFLICT` / `CAPTURE_WORKSPACE_CONFLICT`

按错误中标明的工作区和会话来源操作。Studio 发起的抓包在原页面停止，CLI 手动发起的抓包用原工作区和设备 ID 停止。运行正在使用该代理时，等对应设备批次结束。若运行借用了仍在使用的手动抓包会话，结束后由原会话负责停止。

```sh
vilox capture stop --workspace WORKSPACE_ID --device-id DEVICE_ID
```

### `CA_NOT_INSTALLED`

来源：`engine/internal/netplane/ca_status.go`。

用 `vilox device list` 查看目标设备的 `ca.status`。`needs_setup` 表示信任库缺少 Vilox CA 或证书不匹配，会阻止需要抓包的用例格。检查工作区的抓包 URL、Mock、网络环境和用例声明。手动抓包即使启动成功，解密 HTTPS 仍需客户端信任 Vilox CA。

`unknown` 表示无法只读确认信任状态，常见于 iPhone、鸿蒙和 ADB 没有 root 权限的 Android 设备。可读的信任库通过校验后显示 `ready`。

运行用例只检查 CA。需要安装时，由用户在 Studio 显式操作，或执行 `vilox capture ca --workspace WORKSPACE_ID --device-id DEVICE_ID`。Android 真机由用户手动安装推送到 `Download` 的证书，iPhone 需传入返回的 `file` 所指证书并在系统中确认信任。各平台操作见[抓包 CA 指南](capture-and-mock.md#ca)。

### `ANDROID_PROXY_UNREACHABLE` / `ANDROID_PROXY_NOT_APPLIED`

来源：`engine/internal/providers/android/device_proxy.go`。

`ANDROID_PROXY_NOT_APPLIED` 表示系统全局代理写入后读回值与目标不同。`ANDROID_PROXY_UNREACHABLE` 表示设备侧探测无法连到 Vilox。模拟器用 `adb -s SERIAL reverse --list` 检查反向映射，真机检查到 Mac 局域网地址的连通性。

切换设备后，在 `vilox device list` 中按新 `deviceId` 核对该设备的 `proxy.address`。设备端口分别分配。探测通过但抓不到流量时，核对工作区 URL 和 App 是否使用系统代理。部分 App 只读取 Wi-Fi 接入点的代理，详见[各端代理设置](capture-and-mock.md#各端代理怎么设置)。

### `CAPTURE_IOS_SIMULATOR_EXCLUSIVE`

来源：`engine/internal/netplane/capture.go`。

iOS 模拟器共用 Mac 系统代理入口，一次只能有一台抓包。用例批次会排队使用该入口。若手动抓包发生冲突，在原会话停止前一台的抓包，或等占用入口的运行结束。

### `IOS_PROXY_USER_CONFIGURATION_PRESENT`

iPhone 当前 Wi-Fi 已有自动代理，或手动代理地址、端口与本次目标冲突。Vilox 会保留用户配置。核对设备、网络及 `proxy.address`，由设备所有者决定是否使用该网络抓包。

### `HARMONY_PROXY_*` / `HARMONY_CERT_*`

来源：`engine/internal/providers/harmony/device_proxy_setup.go`、`engine/internal/providers/harmony/device_ca_setup.go`。

启动抓包时，Engine 通过系统界面设置当前 WLAN 代理。`HARMONY_SETTINGS_NAVIGATION_FAILED` 或 `HARMONY_WLAN_DETAIL_NOT_REACHED` 表示未到达目标设置页。确认已准备设备、屏幕解锁、WLAN 已连接。若系统布局导致导航失败，提供错误码和脱敏后的界面树。

`HARMONY_PROXY_RESTORE_PENDING` 表示原 WLAN 仍保留上次的代理，且本次目标地址已变化。按[抓包清理异常](#抓包清理异常)核对原网络。`HARMONY_CERT_*` 则发生在显式安装 CA 时，检查系统证书管理器和文件选择步骤。

### `MAC_PROXY_TAKEN_OVER`

来源：`engine/internal/netplane/capture.go`。

iOS 模拟器抓包期间，其他程序更改了 Mac 系统代理。Vilox 会保留新值。用 `scutil --proxy` 核对当前代理，在原会话结束抓包。停止时 Vilox 只恢复仍指向本轮监听地址的代理项。

### 恢复 Mac 代理

`MAC_PROXY_RESTORE_UNCERTAIN` 表示 macOS 在写回代理地址或开关时报错，读回结果无法确认恢复。请在系统设置中核对错误列出的代理项，尤其是抓包前已关闭、但仍保存了地址的代理。确认原设置后，在原工作区显式停止抓包。

结束 iOS 模拟器抓包时，Vilox 会等 macOS 的有效代理设置更新后再关闭监听。`MAC_PROXY_RESTORE_NOT_PROPAGATED` 表示检查超时时仍有代理项指向 Vilox。此时抓包已停止，Engine 暂时保留监听，供其他流量转发。

若后续启动报 `MAC_PROXY_RESTORE_PENDING`，使用错误消息中标明的**原工作区和原设备**显式完成上次的停止操作，再核对 Mac 系统代理。

```sh
vilox capture stop --workspace WORKSPACE_ID --device-id DEVICE_ID
scutil --proxy
```

### iOS 模拟器抓包期间 Mac 网络中断

用 `scutil --proxy` 检查 Mac 是否仍指向 Vilox 的 `127.0.0.1:9100`，用 `pmset -g log` 检查同一时间是否进入合盖休眠。Mac 唤醒并恢复联网后，可重跑受影响的用例。共用代理的范围见 [抓包边界](capture-and-mock.md#边界与代价)。

### `CAPTURE_UNAVAILABLE`

来源：`engine/internal/orchestrator/network_ops.go` 等。

抓包平面不可用：Engine 没有网络能力（`o.Net == nil`），或 WebView 脚本拿不到 capture 快照。跑用例本身不需要提前手动 `capture start`——用例声明了网络行为时 Engine 会自动建立抓包。

处理：确认 Engine 正常在跑（`vilox engine status`）。手动抓包时，用 `vilox capture start --workspace WORKSPACE_ID --device-id DEVICE_ID` 指定工作区和设备。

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

### 迁移旧版独立 CLI

v0.0.8 和 v0.0.9 的旧安装器复制了独立可执行文件。`vilox update` 切换 Runtime 后，旧 CLI 和 MCP 宿主仍可能使用旧契约。使用独立 CLI 时，更新结果中的 `cliMigration` 会提示迁移。

从 v0.1.0 起，官方安装器提供受管启动器。准备好 OpenSSL 3 或更新版本，选一个 **Runtime 目录之外的空目录**作为 `VILOX_BIN`。以下示例适用于已使用正式包 v0.0.9、希望保留该版本的用户。若示例目录已占用，请换一个新目录。

```sh
export VILOX_BIN="$HOME/.local/vilox/bin"
curl -fsSL https://raw.githubusercontent.com/vilox-io/vilox/main/scripts/install.sh | VILOX_VERSION=0.0.9 sh
export PATH="$VILOX_BIN:$PATH"
command -v vilox
vilox version
```

安装输出应包含 `installed with the managed launcher`，`command -v vilox` 应指向新目录。将该目录放在 shell 启动配置的 `PATH` 最前面。将 MCP 宿主的命令设为启动器的绝对路径，参数为 `mcp`。后续通过 `vilox update` 升级，更新后重启已打开的 MCP 进程。[安装与迁移指南](../packaging/upgrade.md#migrate-a-standalone-cli-once)

### `ENGINE_HANDSHAKE_FAILED`

CLI 或 MCP 调用 Engine 时会同时校验 `protocolVersion` 和 `schemaHash`。即使两边协议版本都是 `2.0.0`，契约哈希不同也会导致握手失败。

1. 用 `command -v vilox` 核对入口。用 `vilox version` 比较 `version` 和 `runtime.version`。若命中旧独立 CLI，按[一次性迁移步骤](#迁移旧版独立-cli)切换到启动器。
2. Engine 可连接时，比较顶层 `protocolVersion`、`schemaHash` 与 `daemon` 中的同名字段。刚升级且 Engine 仍有任务时，等请求和设备会话结束，再检查交接结果。缺少 `daemon` 时用 `vilox engine status` 查看实例状态。
3. 用 `vilox workspace list` 验证 CLI。MCP 宿主重启进程后，调用 `vilox_workspace` 并传入 `{"action":"list"}` 验证连接。`tools/list` 只读取客户端本地目录。

### `UPDATE_ENGINE_NOTIFY_FAILED` / `UPDATE_SELECTION_CHANGED`

`UPDATE_ENGINE_NOTIFY_FAILED` 表示新版 Runtime 已在本机选中，Engine 交接尚未确认。`UPDATE_SELECTION_CHANGED` 表示另一项安装更改了当前选择。用 `vilox version` 核对 `runtime.version`、`runtime.buildId` 和 `daemon` 的契约。`restarted: false` 表示 CLI 没有直接重启 Engine，正在运行的 Engine 会自行交接。[检查更新结果](../packaging/upgrade.md#check-the-selected-runtime-and-engine)

### `ENGINE_BUSY` / `ENGINE_CLOSING` / `ENGINE_STOPPED` / `RUNTIME_IN_USE` / `RUNTIME_NOT_INSTALLED`

- `ENGINE_BUSY`、`ENGINE_CLOSING` 或 `RUNTIME_IN_USE`：用 `vilox engine status` 确认实例状态，等待占用资源的操作结束。
- `ENGINE_STOPPED`：实例已停止，普通命令会保留停止状态。确认恢复使用后，运行 `vilox engine start`。
- `RUNTIME_NOT_INSTALLED`：用 `vilox version` 检查 Runtime 登记。有本地载荷时，运行 `vilox engine install --runtime DIR` 安装，再执行原命令。

### `RUNTIME_SIGNING_IDENTITY_CHANGED`

已有 Runtime 使用开发证书签名，候选包的 macOS 代码签名身份不同，安装器会保留原 Runtime。开发构建可继续使用原签名身份。决定从开发版迁到公开版时，先等现有工作结束，停止 Vilox，再按[开发 Runtime 迁移步骤](../packaging/upgrade.md#migrate-a-development-runtime)备份并移开 `dev.vilox.runtime`。保留 `dev.vilox.studio` 和工作区原目录。迁移后可能需要重新授予 macOS 权限。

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

运行 `vilox device discover --platform ios` 检查 Apple 返回的状态。`unpaired` 时先用数据线连接并在 Xcode 中配对。已配对但显示 `unavailable` 时，解锁手机，确认 Mac 和手机所在的网络允许相互发现，再刷新设备。`usb` 表示 Apple 当前通过数据线调试。多个无线目标同时可用时，用 `--address` 指定目标的 `target`。

### `IOS_RUNNER_CERTIFICATE_NOT_TRUSTED` / `IOS_RUNNER_AUTOMATION_MODE_TIMEOUT`

前者表示 iOS 拒绝启动执行器。请在「设置 → 通用 → VPN 与设备管理」核对执行器的开发者并确认信任。后者表示 XCTest 等待启用自动化模式超时。检查「设置 → 开发者」中的 UI 自动化开关并处理系统提示，然后重新准备设备。

### `IOS_PROXY_SAVE_UNCONFIRMED` / `IOS_PROXY_UNREACHABLE`

保存结果未知时，先在当前 Wi-Fi 详情核对代理模式、服务器和端口。若仍指向 Vilox，在原工作区停止抓包。代理探测失败时，检查设备详情中的计划地址、Mac 与手机能否互访，并在 Mac 上运行 `route -n get <手机 IP>` 查看回程接口。若回程走隧道，请核对网络策略。仅凭探测失败无法确定原因。

### `DEVICE_ADDRESS_REQUIRED` / `EXPLICIT_DEVICE_NETWORK_ADDRESS_REQUIRED`

Android/Harmony 无线连接必须给 `host:port` 形式的地址。
