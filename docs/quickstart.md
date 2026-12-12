# 第一次用 Vilox 跑用例

[安装发布版](../README.zh-CN.md#安装发布版)需要 Apple 芯片的 Mac 和 OpenSSL 3 或更新版本。安装后在终端执行以下命令。

```sh
vilox version
vilox web open
```

`vilox version` 显示 `version`（CLI）和 `runtime.version`（已安装的 Runtime）。`vilox web open` 在浏览器中打开 Studio。

- **0.1.0 发行包**自带 Lab 工作区，可在 Studio [运行示例](#运行示例)、预览报告或[一键接入社区](#社区示例与目录源)。
- [从源码构建](../README.zh-CN.md#源码构建)时，先单独打包示例，再用 `--example-workspace DIR` 将它加入开发包。
- 使用 **v0.0.9** 时，可[用自己的 Android APK 验证首屏](#使用自己的-app)、先看[一次 Lab 实跑的断言和截图](../README.zh-CN.md#studio-运行结果)，或按[旧版说明手动添加目录源](#社区示例与目录源)。

安装器默认下载 GitHub 最新正式包。已有 v0.0.8 或 v0.0.9 独立 CLI 时，指定 Runtime 之外的空目录作为 `VILOX_BIN`，[重跑一次安装器](troubleshooting.md#迁移旧版独立-cli)。之后用 `vilox update` 升级。

## 准备模拟器

运行示例只需启动一台模拟器。选择已有工具链的平台即可。

| 平台 | 从哪里启动 | Vilox 使用的工具 |
| --- | --- | --- |
| Android | Android Studio → Device Manager | Android SDK Platform Tools 中的 `adb`、Build Tools 和 JDK 17。首次准备时在本机生成执行器签名密钥。 |
| iOS | Xcode → Open Developer Tool → Simulator | Xcode 的 `simctl` 和已安装的 iOS 模拟器运行时。 |
| HarmonyOS | DevEco Studio → 设备管理器 | HarmonyOS SDK 的 `hdc`。自定义 SDK 位置可用 `OHOS_BASE_SDK_HOME` 指定。 |

启动后可用 `vilox device list` 检查目标的 `kind` 是否为 `simulator`。若列表为空，查看输出中的 `failures` 和[设备接入指南](devices.md)。

## 运行示例

在 Studio 切换到 **Lab** 示例工作区，打开首页「运行第一个示例」。已有同名工作区时，查找「Lab（示例）」。

1. 选择空闲的模拟器。刚启动的模拟器可以点「刷新设备」查找。
2. 点击 **「运行示例」**。Vilox 按需准备执行器、安装 Lab App，随后打开运行详情。
3. 点开结果格，在「步骤」中找到文本断言。[用例](../lab/example/first-run.ts)打开登录表单，输入 `Vilox`。期望值和实际值都应是 `Nickname: Vilox`。

这是一次离线界面验证，无需配置模型、启动 Lab 后端或安装抓包 CA。
手边没有设备时，点 **「查看示例报告」** 可预览[一次 Android 模拟器运行的截图](../studio/public/lab-nickname.jpg)和断言，不会执行用例或创建运行记录。要回看自己的结果，点击「查看上次运行」或打开「运行」。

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

`result.status` 为 `passed` 表示用例通过。在 Studio 选择 `demo` 工作区，打开「运行」，用 `result.runId` 找到本次记录。点选结果格查看步骤、截图和断言。

也可以把 `RUN_ID` 换成 `result.runId`，在终端查看结果。

```sh
vilox run get --run-id RUN_ID
```

如果用例失败，从 `result.cells` 中找到失败格，将它的 `caseId` 和 `deviceId` 用 `/` 拼起来，查看失败摘要。

```sh
vilox run triage --run-id RUN_ID --cell-id 'CASE_ID/DEVICE_ID'
```

## 使用真机

真机需单独[连接并准备设备](devices.md)。发布包中的真机执行器在本机加签，示例工作区只附带模拟器用的 Lab App。

- Android 使用 JDK 和 Android SDK Build Tools 签名，后续覆盖安装复用本机密钥。
- iPhone 需要 Apple 开发证书，以及与你的 Runner Bundle ID 匹配且覆盖目标 iPhone 的开发描述文件。
- 鸿蒙真机首装在 Studio 的「设备」页点击「准备设备」，导入 DevEco 为 `dev.vilox.mobile` 生成的 `build-profile.json5`。被测应用使用匹配自己包名的签名材料。

详见[真机签名向导](device-signing-setup.md)和[在真机上运行 Lab](../lab/README.md#physical-devices)。

## 社区示例与目录源

[vilox-io/vilox-community](https://github.com/vilox-io/vilox-community) 提供三个面向 `dev.vilox.lab` 的用例。
可先阅读[Unicode 昵称输入](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-login-unicode)和[确认弹窗](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-overlay-dialog)。
[数据集登录](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-dataset-login)还需要安装并绑定 `sample-users` 资源。

使用 **0.1.0** 时，选择 Lab 工作区，打开 **「设置 → 目录源」**，点击 **「接入 Vilox 社区」**。Studio 从社区仓的 `main` 分支添加或复用三个只读源。

| 类型 | 仓库目录 | 目录源 ID |
| --- | --- | --- |
| 插件 | `plugins/` | `vilox-community-plugins` |
| 用例 | `cases/` | `vilox-community-cases` |
| 资源 | `assets/` | `vilox-community-assets` |

接入前和写入绑定前，所选工作区的用例源都为空时，Studio 才会绑定社区用例源。已有绑定时沿用原选择，未选工作区时只接入目录源。
要手动切换，在「用例中心绑定」选择 `Vilox Community Cases`。插件需在市场单独安装。

**v0.0.9** 用户可按[社区仓说明](https://github.com/vilox-io/vilox-community#use-this-repository-as-a-catalog-source)手动添加三个[目录源](catalog-sources.md)，再为 Lab 工作区绑定用例源。数据集用例依赖的资源目录源 ID 为 `vilox-community-assets`。

## 操作教程与帮助

- [录制和编写用例](writing-cases.md) · [设置抓包 URL、信任 CA 和创建 Mock](capture-and-mock.md) · [接入 CLI 和 MCP](cli-and-mcp.md)
- [文档索引](index.md) · [常见问题与错误码](troubleshooting.md) · [GitHub Issues](https://github.com/vilox-io/vilox/issues)
