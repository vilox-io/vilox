# 设备连接与就绪

Vilox 的设备列表是 adb、hdc、simctl/devicectl 当下读到的实时结果：设备离线即从列表消失，没有持久化设备、恢复或重连接管。

## 手机上的 Vilox Agent

在电脑上选择设备并点「准备设备」，测试期间保持设备解锁。开始、取消、查看进度和查看报告都在电脑上完成。设备端页面只显示引导和已安装版本，连接状态以 Studio 设备页或 `vilox device list` 为准。

iOS 的 Vilox Agent 由 XCTest 启动。首次使用、退出执行器进程或重启设备后，从电脑重新准备设备。直接点图标无法建立测试会话。Android 额外提供系统电池优化和本应用设置入口。

## 查看设备

```sh
vilox device list
```

每台设备的关键字段：

- `deviceId`：Vilox 内使用的稳定 ID，后续所有命令都引用它。
- `platform`：`android` / `ios` / `harmony`。
- `kind`：`physical`（真机）/ `simulator`（模拟器）/ `unknown`（发现失败，见下方错误码）。
- `state`：`idle` / `running` / `needsPrepare` / `error`。
- `ca`：抓包 CA 就绪状态，见 [capture-and-mock.md](capture-and-mock.md)。
- `proxy`：该设备抓包时应使用的代理地址和提示。

列表同时返回 `failures`：各平台发现工具（adb/hdc/simctl）报错时，错误带着来源出现在这里。

## 工具发现

- Android：`adb` 从 `ANDROID_HOME`、`ANDROID_SDK_ROOT`、PATH 和 Vilox 受管工具目录发现。
- HarmonyOS：`OHOS_BASE_SDK_HOME` 指向 OpenHarmony SDK 根目录。例如 `hdc` 位于 `/path/to/sdk/26.0.0/toolchains/hdc` 时，设置 `export OHOS_BASE_SDK_HOME=/path/to/sdk`。未设置时再查 `DEVECO_SDK_HOME`、PATH 和 Vilox 受管工具目录；`vilox status --fix` 会把固定版本的 toolchains 安装到 Vilox 受管目录。`HDC_HOME` 可作为指向 `hdc` 所在目录的输入，但不再是推荐配置。`vilox status --fix` 还按需补齐 Android Platform-Tools（adb）、受管 Go 工具链，并触发 Xcode Command Line Tools 安装。

## 连接方式

### 模拟器

用平台工具启动即出现在列表里：Android Emulator、iOS Simulator（`xcrun simctl boot`）、DevEco 的鸿蒙模拟器。USB 连接的真机同样自动出现。

### 无线调试

```sh
vilox device connect --platform android \
  --address 192.168.1.10:5555 \
  --pairing-address 192.168.1.10:37000 \
  --pairing-code 123456
```

- Android：`address` 是无线调试端点（host:port）；首次配对加 `--pairing-address` 和 `--pairing-code`（配对端点端口通常不同）。配对只支持 Android。
- HarmonyOS：`--platform harmony --address host:port`，端点是设备上 hdc 的无线调试端口。
- iOS：`address` 是已配对 CoreDevice 标识；当局域网内恰好只有一台已配对并连接的 iOS 设备时可以省略。iOS 配对本身在系统里完成（Xcode/设备上的开发者模式），不在 Vilox 内。

Android 和 HarmonyOS 真机同时连接 USB 与无线调试时，设备列表只显示一行。首次准备优先使用已连接的无线通道。准备完成后，Vilox 沿用本次准备的通道。拔线或切换网络后，原通道如果已断开，在设备页重新准备即可。

在 Studio 的「设备 → 添加设备 → 无线 → iOS」中刷新 Apple 设备清单，或运行 `vilox device discover --platform ios`。`pairingState` 表示配对状态，`connectionState` 表示当前连接状态，`transport` 表示调试通道。已配对的手机即使暂时不可用也可能出现在发现结果中。选择已配对、已连接且通道为 `network` 的设备。多台设备时，命令行的 `--address` 使用发现结果里的 `target`。

iPhone 的调试通道由 Apple 管理。拔线后运行 `vilox device list`，核对目标设备的 `connection` 为 `network`。`ready` 表示执行器已准备，`launcherExited` 为真表示上一次准备的启动进程已退出，需要重新准备设备。

## 执行器就绪：`device prepare`

设备端只有执行器，第一次使用（或升级 Engine/设备端之后）需要准备：

```sh
vilox --workspace WORKSPACE_ID device prepare --device-id DEVICE_ID
```

准备过程安装并启动设备端执行器、建立执行通道；进度和逐步成败通过 `vilox engine events` 的事件流发布。`state` 为 `needsPrepare` 的设备跑用例前必须先 prepare。

### Android 真机切到目标应用后超时

部分手机会冻结后台的 Vilox Agent。打开 Android 版 Vilox Agent，点「电池优化设置」可查看系统优化列表，点「本应用设置」可进入本应用详情。系统优化豁免与厂商后台运行权限各自生效。如果准备成功，切到目标应用几十秒后操作却开始超时，请在系统的应用电池设置中为 Vilox Agent 选择「允许后台耗电」或「允许后台运行」。打开一次 Vilox Agent，切回目标应用，再执行上面的准备命令。

在提供「应用启动管理」的华为 Android 手机上，进入「设置 → 应用和服务 → 应用启动管理」，搜索 Vilox Agent。将该应用切换为手动管理，开启「允许后台活动」并确认。即使系统已豁免电池优化，也要单独检查这一项。

让目标应用保持在前台。等过此前发生超时的时间点，运行以下命令，确认能读取当前截图和界面树。

```sh
vilox --workspace WORKSPACE_ID device observe --device-id DEVICE_ID --projection combined
```

## 执行器签名：本机加签模型

Vilox 发布未签名的 Android APK、鸿蒙 HAP 和 iOS 真机执行器。Android 准备设备时生成本机签名身份，鸿蒙和 iOS 真机使用设备所有者在 DevEco 或 Xcode 准备的开发材料。密钥保留在运行 Engine 的 Mac 上。

鸿蒙真机首次使用时，在 Studio 选择设备，点击「准备设备 → 下载执行器项目」。解压后用 DevEco 打开 `harmony` 目录并生成调试签名，再回到 Studio 导入项目根目录的 `build-profile.json5`。Vilox 在本机验证并保存执行器签名配置，再签装发布包里的两个 HAP。已签名的被测应用可以直接安装。未签名的应用在工作区配置包名后，使用设备菜单的「导入应用签名」选择该应用的 DevEco 配置。iOS 及手动配置鸿蒙签名的步骤见[真机签名向导](device-signing-setup.md)。

手动配置写在 `~/.vilox/device-signing.json`（权限 0600）。Studio 导入的鸿蒙执行器配置单独保存，优先用于执行器：

```json
{
  "ios": {
    "identity": "Apple Development: Your Name (TEAMID)",
    "profile": "/absolute/path/to/Vilox_Automation.mobileprovision"
  },
  "harmony": {
    "storeFile": "~/.ohos/config/your-app.p12",
    "storePassword": "密钥库密码或 DevEco 加密值",
    "keyAlias": "debugKey",
    "keyPassword": "密钥密码或 DevEco 加密值",
    "certPath": "~/.ohos/config/your-app.cer",
    "profiles": { "dev.vilox.mobile": "~/.ohos/config/your-app.p7b" },
    "signAlg": "SHA256withECDSA",
    "materialDir": "~/.ohos/config/material"
  }
}
```

**HarmonyOS**：执行器由 `entry` 和 `ohosTest` 两个未签名 HAP 组成。材料用 DevEco Studio 生成：File → Project Structure → Signing Configs，勾选自动生成后，`.p12`/`.cer`/`.p7b` 落在 `~/.ohos/config/`，描述文件覆盖的设备 UDID 由你在 AppGallery Connect 或 DevEco 设备管理里登记。`storePassword`/`keyPassword` 支持两种写法：明文，或直接从 DevEco 的 build-profile.json5 里拷贝的加密 hex 值（此时必须同时给出 `materialDir`，vilox 按 hvigor 相同的派生方式在本机内存里解密，不落盘）。推荐直接拷加密值——它和 DevEco 自己保管密码的方式一致，避免一份新的明文密码。

prepare 时 vilox 先验证描述文件本身，再做五项检查：类型必须是 debug、`bundle-name` 精确等于执行器包名 `dev.vilox.mobile`、目标设备 UDID 在 `device-ids` 里、在有效期内，且 `certPath` 的叶子开发证书必须等于所选 `.p7b` 内嵌的 `development-certificate`。然后对两个 HAP 的冻结副本调 `hap-sign-tool sign-app` 本机加签成对安装，载荷原件永不修改。校验或签名失败报具体错误码：`HARMONY_SIGNING_CONFIG_REQUIRED`（未配置）、`HARMONY_SIGNING_PROFILE_TYPE_INVALID`（不是 debug 描述文件）、`HARMONY_SIGNING_PROFILE_DEVICE_NOT_COVERED`（描述文件不含该设备）、`HARMONY_SIGNING_PROFILE_EXPIRED`、`HARMONY_SIGNING_PROFILE_BUNDLE_MISMATCH`、`HARMONY_SIGNING_CERT_PROFILE_MISMATCH`（证书和描述文件不配对）、`HARMONY_SIGNING_KEYSTORE_PASSWORD_INVALID`/`HARMONY_SIGNING_KEY_PASSWORD_INVALID`（密码错误）。

**被测应用加签**：鸿蒙 debug 描述文件只授权一个包名，所以执行器的 `dev.vilox.mobile` 描述文件签不了被测应用。运行在真机上安装或刷新被测应用时，vilox 用该应用**自己包名**登记的描述文件加签：在 `device-signing.json` 的 `harmony.profiles` 里按包名各配一个 `.p7b`，密钥库、证书、密码全部复用同一份——你只需在 AppGallery Connect 为每个包名多申请一个描述文件，不用重新生成密钥。单 `profile` 字段继续签执行器，老配置无需改动；`profiles` 里的条目对它的包名优先。被测应用没有配对应描述文件时，真机安装报 `HARMONY_SIGNING_PROFILE_NOT_CONFIGURED`；模拟器直接装未签名包、不需要此配置；已签名的应用（如 release 内网包）按原样安装、跳过加签。签名是纯本机操作，在停止或卸载设备上的旧副本之前完成，签名材料失败不会留下装了一半的应用。

证书和描述文件必须配对：`hap-sign-tool sign-app` 不会替你检查这一点，错配时它仍可能提示签名成功，但真机安装会被系统按不受信任来源拒绝。vilox 因此在签名前先比对 `certPath` 叶子证书和所选 `.p7b` 内嵌的 `development-certificate`；不一致时报 `HARMONY_SIGNING_CERT_PROFILE_MISMATCH` 并停止。修复方向不是在 DevEco 里重新 Generate Key and CSR——那会再次换证书；应在 AppGallery Connect 用同一份 debug 证书为该包名重新申请 debug profile，下载新的 `.p7b` 并更新 `harmony.profiles`（执行器包名则是 legacy `profile` 或 `profiles["dev.vilox.mobile"]`）。

密码传递的边界如实说明：hap-sign-tool 只接受两种密码输入——命令行参数，或交互式终端。后台 Engine 没有终端，所以 vilox 用文档化的非交互命令行模式；签名进程存活的约一秒内，密码对同机其他用户的进程列表可见。配置文件保持 0600 权限就是这个原因。这是华为工具的固有限制，与 DevEco 构建时完全相同。

**iOS** 真机执行器（Runner）使用 Keychain 里的 Apple Development 证书和团队自己的开发描述文件。描述文件须授权一个明确的 Runner Bundle ID、所选证书及目标设备 UDID。准备设备时，Vilox 从描述文件读取 Bundle ID，再对 Runner 副本加签。续签和覆盖升级时复用同一团队和 Bundle ID。申请步骤与失败码见[设备签名向导](device-signing-setup.md#part-1--ios-physical-device)。

**Android** 的 prepare 用本机 JDK 和 Android SDK Build Tools 生成并复用签名身份。执行器源码变化时 `versionCode` 单调递增，同版本会校验已安装包的签名。遇到 `ANDROID_EXECUTOR_SIGNATURE_MISMATCH` 时，优先使用原签名密钥给当前版本的执行器 APK 加签，再指定该文件进行覆盖升级。

```sh
vilox --workspace WORKSPACE_ID device prepare \
  --json '{"deviceId":"DEVICE_ID","artifact":"/absolute/path/to/signed-executor.apk"}'
```

如果原密钥不可用，例如旧版由发布者签名，更换身份需要先卸载 `dev.vilox.mobile`。卸载会删除执行器本地数据并撤销其权限。接受这一影响后再卸载，然后重新准备设备。

**模拟器**：iOS 模拟器执行器使用 ad-hoc 签名，Android 模拟器复用本机 Android 签名身份，鸿蒙模拟器直接安装未签名执行器 HAP。

鸿蒙执行器准备时会核对设备上 `entry` 和 `entry_test` 各自的版本。两者相同且与发布包一致时，直接启动执行器；需要升级时，用同一签名身份将两个 HAP 交给包管理器成组覆盖安装，并读回确认两个模块的版本。安装被系统拒绝时，设备页会展示拒绝原因。

改了 Engine 或设备端源码后必须重新打包安装，然后对设备重新 prepare，再上设备跑用例。

## 手工查看和操作

```sh
vilox device observe --device DEVICE_ID --projection tree      # 仅界面树
vilox device observe --device DEVICE_ID --projection combined  # 截图与界面树
vilox device screen --device DEVICE_ID                 # 实时画面 WebSocket URL（模式见 mode）
vilox device logs --device DEVICE_ID                   # 设备日志 SSE URL
vilox device act --device DEVICE_ID --action tap --x 320 --y 680
vilox device act --device DEVICE_ID --action type --text '你好'
vilox device act --device DEVICE_ID --action key --key enter
vilox device rename --device DEVICE_ID --name '我的 Pixel'
```

`device act` 的 action 有 `tap`/`scroll`/`swipe`/`type`/`key`/`longPress`/`back`/`home`；可以给 `--selector`（先匹配 testTag/accessibilityId，再匹配可见文本）或 `x,y` 坐标。`scroll` 用容器 `--selector` 和手指方向 `--direction up|down|left|right`。这些是单次手动操作，用例编写请走 [writing-cases.md](writing-cases.md) 的作者 API。

## App 管理

```sh
vilox app list --device DEVICE_ID
vilox app install --device DEVICE_ID --path <包路径>
vilox app launch --device DEVICE_ID --app com.example.app
vilox app stop --device DEVICE_ID --app com.example.app
vilox app uninstall --device DEVICE_ID --app com.example.app
```

## 占用

Engine 与独立的 Vilox Device 使用同一把跨进程设备锁。遇到 `DEVICE_BUSY` 时先核对占用来源，等待持有方释放。当前 Engine 的运行可用 `vilox run cancel --run-id RUN_ID` 取消。

`device list` 会在本 Engine 进程内如实标出运行占用：`occupiedRun` 是持有设备的 run，`occupiedCase` 是当前执行到的工作区用例，`ready` 表示这台设备在本进程里已经装好执行器并有存活执行会话。`device prepare` 调用本身需要在工作区上下文中发起，但准备出的状态按设备持有、跨工作区复用，换个工作区不需要重新准备；自动化用例的 App 授权仍由工作区的 `apps`/`allowedApps` 在每次分发前校验。

运行占用期间 `device observe` 不再向设备执行器争用界面读取槽。若当前用例已经产生校验观察，返回该证据帧并标记 `source=run-evidence`、`stale=true`、`capturedAt`、`observationId`、`runId`、`casePath`/`caseId`；它只是执行证据快照，不是实时画面。若还没有任何证据帧，返回 `DEVICE_OBSERVATION_EXECUTING`，表示设备正在执行用例、暂时无可展示快照。

`projection` 可选 `pixels`（默认）、`tree` 或 `combined`。查找选择器时用 `tree`，省去截图传输。证据帧按请求返回实际可用的字段，例如仅有截图时，请求界面树仍会标明 `stale=true` 和运行来源，`tree` 字段缺省。缺失的树无法证明控件不存在。
