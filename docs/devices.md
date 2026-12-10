# 设备连接与就绪

Vilox 的设备列表是 adb、hdc、simctl/devicectl 当下读到的实时结果：设备离线即从列表消失，没有持久化设备、恢复或重连接管。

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
- HarmonyOS：`OHOS_BASE_SDK_HOME` 指向 OpenHarmony SDK 根目录。例如 `hdc` 位于 `/path/to/sdk/26.0.0/toolchains/hdc` 时，设置 `export OHOS_BASE_SDK_HOME=/path/to/sdk`。未设置时再查 `DEVECO_SDK_HOME`、PATH 和 Vilox 受管工具目录；`vilox status --fix` 会把固定版本的 toolchains 安装到 Vilox 受管目录。`HDC_HOME` 可作为指向 `hdc` 所在目录的输入，但不再是推荐配置。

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

## 执行器就绪：`device prepare`

设备端只有执行器，第一次使用（或升级 Engine/设备端之后）需要准备：

```sh
vilox device prepare --device DEVICE_ID
```

准备过程安装并启动设备端执行器、建立执行通道；进度和逐步成败通过 `vilox engine events` 的事件流发布。`state` 为 `needsPrepare` 的设备跑用例前必须先 prepare。

## 执行器签名：本机加签模型

Vilox 发布的鸿蒙和 iOS 真机执行器**都是未签名产物**。这不是省略，而是模型本身：签名身份必须属于设备的使用者，不可能属于 vilox 的发布者。任何拿到 vilox 的开发者，用自己在 DevEco/Xcode 里已有的开发材料，在本机给执行器加签后装入自己的设备。Apple 和华为的私钥永远不离开使用者的机器，不进入仓库、CI、载荷或任何上传产物。

鸿蒙真机首次使用时，可以在 Studio 选择设备，点击「准备设备」，导入 DevEco 项目的 `build-profile.json5`。Vilox 在本机验证并保存执行器签名配置，再签装发布包里的两个 HAP。iOS 及手动配置鸿蒙签名的步骤见[真机签名向导](device-signing-setup.md)。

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
    "profile": "~/.ohos/config/your-app.p7b",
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

**iOS**：真机执行器（Runner）未签名发布。`identity` 是 keychain 里的 Apple Development 证书名（用 Xcode 登录开发者账号后即存在），`profile` 是覆盖目标设备的开发描述文件：其 `application-identifier` 必须精确是 `<team>.dev.vilox.automation.xctrunner`，`ProvisionedDevices` 含目标设备 UDID，且证书被描述文件授权。用 Xcode 的 automatically manage signing 在一台已登记设备上跑一次任意 App 即可让 Xcode 生成这些材料，或手动在 developer.apple.com 创建精确 App ID 的描述文件。prepare 把冻结副本重签并验证，载荷原件永不修改；描述文件过期、不含该设备、App ID 不匹配或证书未被授权时报 `IOS_SIGNING_PROFILE_DEVICE_NOT_COVERED` 等具体错误码。

**Android**：执行器由 vilox 固定 release key 统一签名，设备端不需要任何签名材料。versionCode 与执行器源码身份绑定：同一源码重复构建保持同号，prepare 直接跳过安装；执行器真的变化时才单调 +1。旧 debug key 安装不能跨签名覆盖，prepare 报 `ANDROID_EXECUTOR_SIGNATURE_MISMATCH`，需显式卸载 `dev.vilox.mobile` 后重新 prepare，vilox 不会自动卸载。

**模拟器**：iOS 模拟器执行器用 ad-hoc 签名（不需要任何材料）；Android 不需要签名材料；鸿蒙模拟器遵循华为平台规则，直接安装未签名执行器 HAP，也不需要任何签名材料。只有鸿蒙**真机**才需要配置上述材料并走本机加签。

鸿蒙执行器准备时会核对设备上 `entry` 和 `entry_test` 各自的版本。两者相同且与发布包一致时，直接启动执行器；需要升级时，用同一签名身份将两个 HAP 交给包管理器成组覆盖安装，并读回确认两个模块的版本。安装被系统拒绝时，设备页会展示拒绝原因。

改了 Engine 或设备端源码后必须重新打包安装，然后对设备重新 prepare，再上设备跑用例。

## 手工查看和操作

```sh
vilox device observe --device DEVICE_ID --tree true    # 截图 + 界面树
vilox device screen --device DEVICE_ID                 # 实时画面 MJPEG URL
vilox device logs --device DEVICE_ID                   # 设备日志 SSE URL
vilox device act --device DEVICE_ID --action tap --x 320 --y 680
vilox device act --device DEVICE_ID --action type --text '你好'
vilox device act --device DEVICE_ID --action key --key enter
vilox device rename --device DEVICE_ID --name '我的 Pixel'
```

`device act` 的 action 有 `tap`/`swipe`/`type`/`key`/`longPress`/`back`/`home`；可以给 `--selector`（先匹配 testTag/accessibilityId，再匹配可见文本）或 `x,y` 坐标。这些是单次手动操作，用例编写请走 [writing-cases.md](writing-cases.md) 的作者 API。

## App 管理

```sh
vilox app list --device DEVICE_ID
vilox app install --device DEVICE_ID --path <包路径>
vilox app launch --device DEVICE_ID --app com.example.app
vilox app stop --device DEVICE_ID --app com.example.app
vilox app uninstall --device DEVICE_ID --app com.example.app
```

## 占用

一台设备同一时间只属一个属主：运行中的用例会占住设备，手动操作遇 `DEVICE_BUSY` 说明设备正被运行占用，等运行结束或用 `vilox run cancel` 取消。

`device list` 会在本 Engine 进程内如实标出运行占用：`occupiedRun` 是持有设备的 run，`occupiedCase` 是当前执行到的工作区用例，`ready` 表示这台设备在本进程里已经装好执行器并有存活执行会话。准备跟设备走，不绑定工作区；自动化用例的 App 授权仍由工作区的 `apps`/`allowedApps` 在每次分发前校验。

运行占用期间 `device observe` 不再向设备执行器争用界面读取槽。若当前用例已经产生校验观察，返回该证据帧并标记 `source=run-evidence`、`stale=true`、`capturedAt`、`observationId`、`runId`、`casePath`/`caseId`；它只是执行证据快照，不是实时画面。若还没有任何证据帧，返回 `DEVICE_OBSERVATION_EXECUTING`，表示设备正在执行用例、暂时无可展示快照。

证据帧可能只有截图或只有界面树：`tree=true` 时要的界面树缺失不会报错，只返回现有内容（此时 `tree` 缺省）；只有既无截图也无界面树时才返回 `DEVICE_OBSERVATION_EXECUTING`。
