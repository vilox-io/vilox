# 第一次用 Vilox 跑用例

[English](quickstart.en.md)

[安装发布版](../README.zh-CN.md#安装发布版)需要 Apple 芯片的 Mac 和 OpenSSL 3 或更新版本。
`PATH` 中没有 OpenSSL 3 时，先按 README 安装 Homebrew 和 OpenSSL。安装后在终端执行以下命令。

```sh
command -v vilox
vilox version
vilox web open
```

`command -v vilox` 应指向安装器放在 `$VILOX_BIN` 或 `$HOME/.local/bin` 中的受管启动器。
`vilox version` 显示 `version`（CLI）、`runtime.version` 和 `runtime.buildId`。`vilox web open` 在浏览器中打开 Studio。
本文档跟随 `main` 更新，安装器会取得最新公开稳定版，版本专属步骤见对应发布标签。

发布包自带 Lab 工作区，可在 Studio [运行示例](#运行示例)、预览报告或[接入社区扩展源](#社区示例与扩展源)。[从源码构建](../README.zh-CN.md#源码构建)时，先单独打包示例，再用 `--example-workspace DIR` 将它加入开发包。

升级或迁移已有安装，见[升级说明](../README.zh-CN.md#升级)。

## 准备模拟器

运行示例只需启动一台模拟器。选择已有工具链的平台即可。

| 平台 | 从哪里启动 | Vilox 使用的工具 |
| --- | --- | --- |
| Android | Android Studio → Device Manager | Android SDK Platform Tools 中的 `adb`、Build Tools 和 JDK 17。首次准备时在本机生成执行器签名密钥。 |
| iOS | Xcode → Open Developer Tool → Simulator | Xcode 的 `simctl` 和已安装的 iOS 模拟器运行时。 |
| HarmonyOS | DevEco Studio → 设备管理器 | HarmonyOS SDK 的 `hdc`。自定义 SDK 位置可用 `OHOS_BASE_SDK_HOME` 指定。 |

首次使用 HarmonyOS 模拟器时，先等系统完成开机，在任意输入框唤起输入法，按个人偏好完成键盘初始化。Celia Keyboard 可选择「Cancel」→「Use Basic mode」，选定键盘布局和外观后点「Done」。若键盘声明遮住输入框，示例会在填写昵称时超时，可从失败步骤的截图确认。

启动后可用 `vilox device list` 检查目标的 `kind` 是否为 `simulator`。若列表为空，查看输出中的 `failures` 和[设备接入指南](devices.md)。

## 运行示例

在 Studio 切换到 **Lab** 示例工作区，打开首页「运行第一个示例」。Vilox 仅在工作区列表为空时自动创建示例。已有项目时，升级或重启会沿用现有工作区。

1. 选择空闲的模拟器。刚启动的模拟器可以点「刷新设备」查找。
2. 点击 **「运行示例」**。Vilox 按需准备执行器、安装 Lab App，随后打开运行详情。
3. 点开结果格，在「步骤」中找到文本断言。[用例](../lab/example/first-run.ts)打开登录表单，输入 `Vilox`。期望值和实际值都应是 `Nickname: Vilox`。

这是一次离线界面验证，无需配置模型、启动 Lab 后端或安装抓包 CA。
手边没有设备时，点 **「查看示例报告」** 可预览[一次 Android 模拟器运行的截图](../studio/public/lab-nickname.jpg)和断言，不会执行用例或创建运行记录。要回看自己的结果，在首页运行记录点击「查看这次运行」，或打开「运行」。

## 使用自己的 App

以 Android 模拟器和一个调试 APK 为例。准备好 [Android 工具](#准备模拟器)、APK 的包名和首屏上唯一可见的一段文字。
在 Lab 首页点击「使用自己的 App」可新建工作区。下面用 CLI 完成从创建工作区到查看结果的全过程。

### 注册工作区

选一个新目录，把 `/absolute/path/to/app-debug.apk` 改为实际路径。在同一终端执行后续命令。
如果已在 Studio 注册这个目录，将 `workspace create` 那一行换成 `vilox workspace list`，按 `root` 找到对应工作区。

```sh
vilox_demo_root="$HOME/vilox-demo"
mkdir -p "$vilox_demo_root/cases"
cp /absolute/path/to/app-debug.apk "$vilox_demo_root/app-debug.apk"
vilox workspace create --root "$vilox_demo_root" --name demo
vilox device list
```

### 准备设备并安装 APK

将 `WORKSPACE_ID` 换成返回的 `workspaceId`，把下文所有 `DEVICE_ID` 换成模拟器的 `deviceId`。将 `com.example.app` 换成 APK 的实际包名。

```sh
export VILOX_WORKSPACE=WORKSPACE_ID
vilox workspace update --apps '{"android":"com.example.app"}'
vilox device prepare --device-id DEVICE_ID
```

确认 `device prepare` 返回 `"ok": true` 后，用工作区相对路径安装 APK。若准备失败，查看 `reason` 和[常见错误码](troubleshooting.md)。多台 Android 设备在线时，先核对目标 `deviceId`，再处理[执行器签名冲突](troubleshooting.md#android_executor_signature_mismatch)。

```sh
vilox app install --device-id DEVICE_ID --path app-debug.apk
```

### 检查首屏文字

把下面的用例保存为 `$HOME/vilox-demo/cases/example.vilox.ts`，将 `首页` 换成 App 启动后显示的完整文字。

```ts
import { expect, test } from '@vilox/test';

test('启动并看到首屏文本', { timeoutMs: 60000 }, async ctx => {
  await ctx.app.launch();
  await ctx.ui.observe();
  await expect(ctx.ui.getByText('首页'), '首屏文本').toBeVisible();
});
```

先检查用例文件。

```sh
vilox case check --path cases/example.vilox.ts
```

检查返回 `"ok": true` 后，运行用例。`--wait` 会等待运行结束。

```sh
vilox run start --cases '["cases/example.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait
```

### 查看结果

`result.status` 是整个运行的状态。顶层 `matrix` 按“一个用例 × 一台设备”聚合，用 `attempts`、`passedAttempts` 和 `status` 查看一格的结论。`result.cells` 保存每次执行的原始结果，同一格的执行历史不会被后一次覆盖。在 Studio 选择 `demo` 工作区，打开「运行」，用 `result.runId` 找到本次记录。

也可以把 `RUN_ID` 换成 `result.runId`，在终端查看结果。

```sh
vilox run get --run-id RUN_ID
```

运行状态 `passed` 表示业务通过，`failed` 表示业务失败，`unstable` 表示同一格既有成功也有失败的执行记录。`blocked`、`interrupted`、`skipped` 和 `cancelled` 分别表示前置条件阻塞、执行中断、平台不适用和用户取消。另需查看 `run.cleanupErrors` 与 `run.evidenceIncomplete`，它们不会被业务 `passed` 掩盖。

如果用例失败，从顶层 `matrix` 找到需要处理的格，将完整的 `caseId`（含 `#testId`）和 `deviceId` 用 `/` 拼起来。默认读取该格的代表记录，也可指定 `result.cells` 中的 `attempt`。

```sh
vilox run triage --run-id RUN_ID --cell-id 'CASE_ID/DEVICE_ID'
vilox run triage --run-id RUN_ID --cell-id 'CASE_ID/DEVICE_ID' --attempt 2
```

修复源码后可只复跑失败的格。默认 `reproduce` 使用原运行归档的源码和绑定，`current` 使用当前工作区。跨机复跑可用可选 `deviceMap` 将原设备 ID 显式映射为同平台、同设备类型的本机 ID，`cells` 仍按原设备 ID 选择。

```sh
vilox run rerun --run-id RUN_ID --cells '[{"caseId":"CASE_ID","deviceId":"DEVICE_ID"}]'
vilox run rerun --run-id RUN_ID --cells '[{"caseId":"CASE_ID","deviceId":"DEVICE_ID"}]' --mode current
```

复跑会返回新的 `RUN_ID` 并保留原运行。要带走执行时源码、配置和结果证据，可导出 `.vilox.zip` 复现包，再在另一个工作区导入。

```sh
vilox run export --run-id RUN_ID
vilox run import --workspace TARGET_WORKSPACE --file path/to/run.vilox.zip
```

导入将归档恢复到 `runs/<全新本机ID>`，返回本机 `runId` 与来源 `sourceRunId`，再用该 `runId` 复跑。内联资源随包恢复，Git 引用与插件仅保留精确锁，目标须已有可用内容。导入不安装插件，也不启动复跑或执行设备操作。字段和 MCP 映射见 [CLI 与 MCP](cli-and-mcp.md#运行矩阵与历史)。

## 管理工作区与运行记录

打开左上角工作区菜单，在项目旁点「管理」。新建时选择「托管工作区」可让 Vilox 创建目录。选择「已有目录」可直接注册本地项目。

移除前核对项目名、路径、用例文件和运行数量。普通移除会清除注册、私有设置、会话和实时抓包，保留目录及归档。托管工作区还可彻底删除，包含所有用例、Mock、收藏的运行及其他文件。外部项目可以在运行管理中选择要删除的归档。至少保留一个工作区。

```sh
vilox workspace create --name demo
vilox workspace list
vilox workspace preview --workspace-id WORKSPACE_ID
vilox workspace export --workspace-id WORKSPACE_ID
vilox workspace import --path /absolute/path/to/export.vilox-workspace.zip --name demo-copy
```

工作区包用于搬迁用例、Mock 和项目配置。新机器上要重新配置扩展源、插件选择、资源绑定、密钥、签名材料和本地应用包。要搬迁某次运行的证据，请使用前面的 `run export`。

在「运行」页面点击设备列头查看进度、阶段用时和慢用例。点击「耗时」可比较设备，点击「趋势」可查看历史波动。运行历史的「管理」支持筛选、收藏和批量删除。收藏可防止自动清理，在取消收藏后才可单独删除该运行。

```sh
vilox --workspace WORKSPACE_ID run manage --action list
vilox --workspace WORKSPACE_ID run manage --action pin --run-ids '["RUN_ID"]'
vilox device groups --action save --name simulators --device-ids '["DEVICE_ID"]'
vilox device groups --action list
```


## 使用真机

真机需单独[连接并准备设备](devices.md)。发布包中的真机执行器在本机加签，示例工作区只附带模拟器用的 Lab App。

- Android 使用 JDK 和 Android SDK Build Tools 签名，后续覆盖安装复用本机密钥。
- iPhone 需要 Apple 开发证书，以及与你的 Runner Bundle ID 匹配且覆盖目标 iPhone 的开发描述文件。
- 鸿蒙真机首装在 Studio 的「设备」页点击「准备设备」，导入 DevEco 为 `dev.vilox.mobile` 生成的 `build-profile.json5`。被测应用使用匹配自己包名的签名材料。

详见[真机签名向导](device-signing-setup.md)和[在真机上运行 Lab](../lab/README.md#physical-devices)。

## 社区示例与扩展源

[vilox-io/vilox-community](https://github.com/vilox-io/vilox-community) 是一个统一的扩展仓库，提供 `json-tools` 插件、三个面向 `dev.vilox.lab` 的用例包，以及 `sample-users` 资源。
可先阅读[Unicode 昵称输入](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-login-unicode)和[确认弹窗](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-overlay-dialog)。[数据集登录](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-dataset-login)声明了对 `sample-users` 的相对资源依赖。

Studio 的 **「扩展」** 页包含 **「插件」**、**「用例包」**、**「资源」**、**「来源」** 四个标签。选择 Lab 工作区，打开 **「扩展 → 来源」**，点击 **「接入 Vilox 社区」**。Studio 只添加或复用一个只读 `repository` 源，ID 为 `vilox-community`，仓库为 `https://github.com/vilox-io/vilox-community.git`，跟踪 `main`，并从仓库根目录同时发现 `plugins/`、`cases/` 和 `assets/`。

- 当前工作区尚未绑定用例源时，接入操作会自动将 `vilox-community` 绑定为用例源。已有绑定保持不变。未选择工作区时只添加扩展源。
- 在 **「扩展 → 用例包」** 中选择并安装用例。安装预览会由 Engine 递归展开相对依赖。安装 `lab-dataset-login` 时会自动规划并挂载 `sample-users` 资源，无需单独安装资源或手工绑定。
- `json-tools` 在 **「扩展 → 插件 → 插件市场」** 中单独安装。`sample-users` 也可以在 **「扩展 → 资源」** 中查看或单独挂载。
- 需要改绑或解绑时，在 **「扩展 → 来源」** 的 **「用例中心绑定」** 选择来源或「未绑定」。

同样的接入可以通过 CLI 完成。把 `WORKSPACE_ID` 换成当前工作区 ID。

```sh
vilox catalog source add \
  --source-id vilox-community \
  --kind repository \
  --repository https://github.com/vilox-io/vilox-community.git \
  --ref main \
  --name "Vilox Community"
vilox catalog case-source set --workspace WORKSPACE_ID --source-id vilox-community
```

MCP 使用同一个 `vilox_catalog` 工具，分别调用 `source.add` 和带 `workspaceId` 的 `caseSource.set`。浏览、依赖展开、检查更新和安装计划的完整 CLI 与 MCP 对照见[扩展源与安装计划](catalog-sources.md)。

v0.0.9 及更早版本请使用对应发布标签中的说明。

## 操作教程与帮助

- [录制和编写用例](writing-cases.md) · [设置抓包 URL、信任 CA 和创建 Mock](capture-and-mock.md) · [接入 CLI 和 MCP](cli-and-mcp.md)
- [文档索引](index.md) · [常见问题与错误码](troubleshooting.md) · [GitHub Issues](https://github.com/vilox-io/vilox/issues)
