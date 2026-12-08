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
