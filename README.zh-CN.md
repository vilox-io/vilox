<div align="center">

<img src="docs/brand/vilox-icon.png" width="72" height="72" alt="">

# Vilox

**把一句「帮我测一下」，变成下次发版还能跑的测试。**

在 Mac 上用自然语言描述目标，让 Vilox 在 Android、iOS 或 HarmonyOS 的模拟器或真机上探索应用。确认预期、审阅生成的 TypeScript 用例，再独立回放。哪一步出了问题，打开 Studio 就能对照那一步的期望值、实际值、截图和界面树。

[English](README.md) · [安装](#安装发布版) · [Lab 示例](#运行-lab-示例) · [首条用例](#使用自己的-app) · [运行证据](#studio-运行结果) · [CI](#ci) · [文档](docs/index.md)

</div>

<a id="安装"></a>

## 安装发布版

[安装器](scripts/install.sh)在配备 **Apple 芯片的 Mac** 上下载并验证 [GitHub 最新正式包](https://github.com/vilox-io/vilox/releases)。
安装器需要 **OpenSSL 3** 或更新版本，先在 `PATH` 中查找，再探测 Homebrew 的 `openssl@3` 安装位置。
两者都没有时，先从 [brew.sh](https://brew.sh) 安装 Homebrew，再执行下面第一条命令。已有 OpenSSL 3 时从 `curl` 开始。

本文适用于 Vilox 0.6.9。安装器下载的是最新正式包。安装后运行 `vilox version` 核对版本。版本不同时，请查看对应发布标签下的 README，或按[源码构建](#源码构建)体验本次修订。


```sh
brew install openssl@3
curl -fsSL https://raw.githubusercontent.com/vilox-io/vilox/main/scripts/install.sh | sh
export PATH="${VILOX_BIN:-$HOME/.local/bin}:$PATH"
command -v vilox
vilox version
vilox web open
```

`vilox version` 显示 CLI 与 Runtime 版本以及 `runtime.buildId`。`vilox web open` 按需启动本地 Engine，在浏览器中打开 Studio。
安装指定正式版本可设置 `VILOX_VERSION`，自定义启动器目录可设置 `VILOX_BIN`。要运行当前源码树，请[从源码构建](#源码构建)。

## 快速开始

启动 Engine 后，运行 `vilox status --platform android` 检查目标平台。可将 `android` 换成 `ios` 或 `harmony`。需要补齐该平台工具时再加 `--fix`。

要运行 Lab 示例，选择一个或多个平台，在 Mac 上装好对应工具，并为每个所选平台启动一台模拟器。下表列出快速入门使用的模拟器基线。Vilox 执行器最低要求为 Android API 24+、iOS 16+、HarmonyOS API 22+。Lab 示例 App 自身要求 Android API 26+、iOS 16+、HarmonyOS API 20+。

| 平台 | 本机工具 | Lab 模拟器 |
| --- | --- | --- |
| Android | SDK Platform Tools（`adb`）、Build Tools（`aapt2`、`apksigner`）、JDK 17（`keytool`） | Android Studio → Device Manager，API 26+ |
| iOS | Xcode 的 `xcrun simctl` 和已安装的模拟器运行时 | Xcode → Open Developer Tool → Simulator，iOS 17+ |
| HarmonyOS | DevEco Studio 和 OpenHarmony SDK 的 `hdc` | DevEco 设备管理器，API 22+。首次运行前先连接 WLAN，并完成输入法设置（Basic 模式）。 |

执行 `vilox device list`，找到 `kind` 为 `simulator` 的设备。若目标缺失，查看 `failures` 和 [SDK 路径配置](docs/devices.md#工具发现)。自定义安装位置可设置 `ANDROID_HOME` 或 `OHOS_BASE_SDK_HOME`。

iOS 模拟器抓包期间，Vilox 会临时切换 Mac 系统代理，并将其他流量转给原代理。需要解密 HTTPS 时，请在对应设备上执行一次 `vilox capture ca --device-id DEVICE_ID` 并确认信任证书。鸿蒙无法通过只读接口查询信任状态，`ca.status` 可显示为 `unknown`。详见[抓包与 Mock](docs/capture-and-mock.md)。

### 运行 Lab 示例

全新安装且没有工作区时，Studio 首页会直接让用户选择要验证的平台：**三端模拟器**（Android + iOS + HarmonyOS）、**Android + iOS**，或自行勾选任意平台组合。Vilox 只下载所选平台对应的官方 [Vilox Lab](https://github.com/vilox-io/vilox-lab) release 资产，校验大小和 SHA-256 后合并进同一个受管的 **Lab** 工作区。不会为每个平台单独创建 Lab，也不需要手动下载或解压压缩包、填写目录路径或准备 `example.json`。

安装完成后，同一页会显示各平台的模拟器状态。所有所选平台的模拟器都就绪时，Studio 会并发准备所需执行器，并用一条示例用例在所选模拟器上发起一次多平台运行。任一已选平台缺少模拟器、模拟器被占用，或缺少对应 SDK/工具时，Studio 会给出该平台的提示，不会提交半套运行。打开运行详情可查看多平台列、`Nickname: Vilox` 昵称断言和截图；没有设备时也可以先看[示例截图](studio/public/lab-nickname.jpg)。

要在同一个 Lab 中继续添加平台，在示例页选中缺少的平台并点击 **添加平台并运行**，Vilox 只下载新增平台，已有平台、配置和运行历史都会保留。删除 Lab 工作区后，重启或升级 Vilox 都不会自动恢复；需要时从工作区菜单选择 **安装 Lab 示例** 显式重新安装。

CLI 与 Studio 使用同一 `lab.install` 能力。下面示例安装 Android 和 iOS；`platforms` 可换成 `android`、`ios`、`harmony` 的任意非空数组：

```sh
vilox lab install --json '{"platforms":["android","ios"]}'
```

这个轻量的首次运行示例只覆盖模拟器，且只有一条昵称用例。真机仍需单独完成连接、授权、签名和准备，见[使用真机](#使用真机)。完整的源码 Lab 及其验收套件仍在独立仓库 [`vilox-lab`](https://github.com/vilox-io/vilox-lab#run-cases) 中；克隆并登记该目录后可运行完整验收套件。

### 把一次探索变成回归用例

跑通 Lab 示例后，在当前工作区打开 **设置 → AI 模型**。可以先用一个连接完成规划和设备操作。需要检查图片时，再选择支持图像输入的视觉模型。在首页选中模拟器，输入下面的任务。

> 打开 Vilox Lab，进入 Login & Forms，把昵称替换为 Vilox，检查页面是否显示“Nickname: Vilox”。

在会话中点 **审阅用例**，选中输入后的观察时点，给 `lab-login-nickname-echo` 填写预期文本 `Nickname: Vilox`。核对生成的 TypeScript，特别是每次运行前如何回到应用首页。点 **保存并检查**，再点 **验证并查看运行**，查看重置后连续回放两次的结果。

## 使用自己的 App

用 Android 模拟器和一个调试 APK 跑首条用例。在 Studio 左上角工作区菜单选择或新建工作区。新建时选择「托管工作区」可让 Vilox 创建目录，选择「已有目录」可直接登记本地项目。

打开 **设置 → 工作区与应用** 管理当前工作区及其应用。一个工作区可包含主应用（`appId` 与 `apps`），也可在 `applications[]` 中保存附加应用。每个已配置应用使用逻辑应用标识，与 Android 包名、iOS Bundle ID、HarmonyOS 包名分开保存；`android:physical`、`ios:simulator` 这类 `platform:runtimeKind` 目标可覆盖平台默认包名。附加应用必须有名称、唯一逻辑标识和至少一个平台包名。「添加应用」只更新当前工作区，不会新建工作区或移动目录。Studio 会拒绝同一工作区内的重复逻辑标识，以及同一平台上的重复包名或 Bundle ID。Studio 正常启动时会恢复上次选择的工作区；URL 显式指定其他工作区时则打开该工作区。扩展源、工作区选用与启用的插件、插件设置、资源、用例、会话、模型配置、环境变量和凭据按工作区隔离。共享账号保存在本机账号库，绑定到工作区后生效。

也可以改用下面的 CLI 流程。它创建工作区并返回 `workspaceId`，后续用它选择工作区。将下方 APK 源路径换成实际路径，在同一终端复制 APK。

```sh
mkdir -p "$HOME/vilox-demo/cases"
cp /absolute/path/to/app-debug.apk "$HOME/vilox-demo/app-debug.apk"
vilox workspace create --root "$HOME/vilox-demo" --name demo --app-id demo
vilox device list
```

将 `WORKSPACE_ID` 换成返回的 `workspaceId`，所有 `DEVICE_ID` 换成模拟器的 `deviceId`，`com.example.app` 换成 APK 的实际包名。`--workspace` 与 `VILOX_WORKSPACE` 用于选择工作区。`appId` 标识工作区内的逻辑应用，与各平台包名分开保存。

```sh
export VILOX_WORKSPACE=WORKSPACE_ID
vilox workspace update --apps '{"android":"com.example.app"}'
vilox device prepare --device-id DEVICE_ID
```

通过 `applicationChange.after` 在当前工作区添加一个逻辑应用。编辑时同时用 `before` 传入从 `workspace list` 核对的原应用，移除时只传 `before`。引擎会核对原标识、名称和平台映射。

```sh
vilox --workspace WORKSPACE_ID workspace update \
  --application-change '{"after":{"id":"demo-admin","name":"Demo Admin","targets":{"android":"com.example.demo.admin"}}}'
```

准备结果为 `"ok": true` 后，用工作区目录内的相对路径安装 APK。

```sh
vilox app install --device-id DEVICE_ID --path app-debug.apk
```

将下面的用例保存为 `$HOME/vilox-demo/cases/example.vilox.ts`。把 `Home` 换成启动后首屏上唯一可见的一段完整文字。

```ts
import { expect, test } from '@vilox/test';

test('Shows the home screen', { timeoutMs: 60000 }, async ctx => {
  await ctx.app.launch();
  await ctx.ui.observe();
  await expect(ctx.ui.getByText('Home'), 'Home screen text').toBeVisible();
});
```

执行 `vilox case check --path cases/example.vilox.ts` 检查文件。返回 `"ok": true` 后运行用例。

```sh
vilox run start --cases '["cases/example.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait
```

同一文件可以注册多个 `test()`。只传文件路径会运行其中所有已注册测试；要只跑一个测试，请先收集测试，再把返回的 `path` 与 `testId` 拼成 `path#testId`。`testId` 由 Worker 分配，报告和复跑沿用同一个 `caseId`。

```sh
vilox case list --collect true
vilox run start --cases '["cases/example.vilox.ts#TEST_ID"]' --device-ids '["DEVICE_ID"]' --wait
```

### 使用真机

发布包中的真机执行器未签名。Vilox 在[准备设备](docs/devices.md)时在 Mac 上加签。被测 App 需使用匹配自身包名的[签名材料](docs/device-signing-setup.md)。

- **Android** — 授权 USB 调试。Vilox 在本机生成密钥，升级时复用。
- **iPhone** — 在 Xcode 中配对（`devicectl`）并开启开发者模式。签名需要 Python 3、Apple 开发证书和匹配团队专属 Runner Bundle ID、覆盖目标手机的开发描述文件。
- **HarmonyOS** — 授权 `hdc` 连接。首装时在 Studio 点击「准备设备」，导入 DevEco 为 `dev.vilox.mobile` 生成的 `build-profile.json5`。

## Studio 运行结果

`--wait` 返回完整报告。查看 `result.status` 是否为 `passed`。在 **demo** 工作区打开 **运行** 页，按 `result.runId` 找到记录，点选用例与设备交叉的结果格，再点开断言或失败步骤查看截图和界面树。每条运行记录会标明所属逻辑应用。图中是[另一次 Lab 运行](https://github.com/vilox-io/vilox-lab)在三台模拟器上的结果。

![Studio 运行矩阵与选中的 Android 文本断言](docs/images/studio-lab-run-matrix.webp)

将 `RUN_ID` 换成 `result.runId` 可重新查看报告。定位失败时，从 `result.cells` 的同一行复制完整 `caseId`（含 `#testId`）和 `deviceId`。`triage` 返回失败步骤和已有证据的路径，路径相对于工作区的 `runs/RUN_ID/`。

```sh
vilox run get --run-id RUN_ID
vilox run diagnose --run-id RUN_ID
vilox run triage --run-id RUN_ID --cell-id 'CASE_ID/DEVICE_ID'
```

[报告模型](docs/cli-and-mcp.md#运行矩阵与历史)在 `matrix` 中按用例与设备各保留一行聚合，并在 `result.cells` 中保留每次原始执行。可在上面的命令后追加 `--attempt 2` 查看第二次执行。即使 `result.status` 为 `passed`，也要检查 `run.cleanupErrors` 和 `run.evidenceIncomplete`。

## CI

在 Mac 运行节点按上述步骤准备工作区、设备和 App。把 `VILOX_WORKSPACE` 设为工作区 ID，将 `report.json` 保存为作业产物。即使用例失败，`--wait` 成功取回终态报告时也会返回退出码 0。用 `jq` 检查每次执行的结果及当前构建提供的清理字段。

```sh
vilox run start --cases '["cases/example.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait > report.json &&
  jq -e '.result.status == "passed"
    and (.result.cells | length > 0 and all(.status == "passed"))
    and (.matrix | length > 0 and all(.status == "passed" and .attempts > 0 and .attempts == .passedAttempts))
    and (.run.cleanupErrors | length) == 0
    and .run.evidenceIncomplete != true' report.json
```

0.2.0 之前记录的运行使用 `captureCleanupErrors`，其 `matrix` 也没有上述 `attempts` 和 `passedAttempts` 聚合字段。处理这些运行记录时，请沿用对应发布标签中的工作流。[工作流示例](.github/examples)使用已登记的工作区 ID。用例按项目运行时，填写 `vilox.config.ts` 中的项目名。

参与 Vilox 开发时，[PR CI](.github/workflows/ci.yml) 检查仓库布局、契约、Engine、Worker 和 Studio。[发布工作流](.github/workflows/release.yml)在配备 Apple 芯片的运行节点构建 Runtime 发布载荷；Lab 从独立仓库发布。另见[本地检查](CONTRIBUTING.md#local-checks)和[设备验收](CONTRIBUTING.md#verify-device-behavior)。

## 社区示例

公开社区仓 [vilox-io/vilox-community](https://github.com/vilox-io/vilox-community) 有三条针对 Lab 应用的参考用例，逻辑标识为 `lab`，各平台包名为 `dev.vilox.lab`。

- [Unicode 输入](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-login-unicode)验证含中文和表情的昵称能否准确回显。
- [弹窗交互](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-overlay-dialog)定位对话框并检查确认结果。
- [数据集登录](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-dataset-login)从 `sample-users` 资源读取昵称。

在 Studio 切换到已配置 Lab 应用的工作区，打开「扩展 → 来源」，点击「接入 Vilox 社区」。扩展源、插件选用与设置、已安装用例包和资源挂载均按工作区隔离。接入只添加或复用当前工作区的只读 `repository` 源，不会修改当前工作区的默认发布目标。同一个源即可同时发现插件、用例包和资源。进入「用例包」后，用例包按 `case.json` 的 `app.id` 匹配当前工作区的逻辑应用标识。社区包声明 `app.id` 为 `lab`，与 Lab 应用的标准逻辑标识一致。为 Lab 应用使用逻辑标识 `lab`，并将 Android、iOS、HarmonyOS 包名或 Bundle ID 设为 `dev.vilox.lab`；真正安装到设备的包名或 Bundle ID 取自该应用的各平台目标。安装 `json-tools`、安装用例包或挂载 `sample-users` 只更新当前工作区。安装数据集登录示例时，安装计划会自动包含 `sample-users`。`catalog.caseSource.get/set` 只读写当前工作区的默认用例发布目标。发布用例包时，可在当前工作区中显式选择其他允许发布用例的源。
来源布局与安装规则见[扩展模型](docs/extension-model.md)。

## 抓包与 Mock

按[抓包指南](docs/capture-and-mock.md)设置目标 URL、代理和 HTTPS 信任。在「抓包」中选中已准备的设备，点击「开始」。
可以从真实响应创建 Mock 规则，也可以在用例中调用 `ctx.net.mock()`。下图中，iOS 模拟器上的 Lab App 读到了替换后的 `REST: Mock item`。

![Vilox Studio 中 Lab 用例记录的 iOS 模拟器截图，界面显示 REST Mock 数据](docs/images/studio-lab-mock-response.webp)

## 文档

- [操作教程](docs/quickstart.md)（[English](docs/quickstart.en.md)） · [录制与编写用例](docs/writing-cases.md) · [抓包与 Mock](docs/capture-and-mock.md) · [文档索引](docs/index.md)
- [CLI 和 MCP](docs/cli-and-mcp.md) · [接口参考](contracts/generated/operations.md) · [仓库结构](docs/repository-layout.md)
- [常见问题与错误码](docs/troubleshooting.md) · [GitHub Issues](https://github.com/vilox-io/vilox/issues)

Studio、CLI 和 MCP 共用本地 Engine 和工作区文件。`vilox help run start` 可查看命令参数，`vilox mcp` 通过 stdio 接入 MCP 宿主。

## 扩展

Go 插件使用 [Go 插件 SDK](sdk/plugin/README.md)，基于仓库根模块
`github.com/vilox-io/vilox` 和单一产品发布标签 `vX.Y.Z` 独立构建可执行文件。
Engine 是本地宿主，管理设备、会话、抓包与 Mock、扩展进程和运行证据。

[扩展模型](docs/extension-model.md)定义扩展源如何以同一个仓库与 ref 提供插件、用例和资源，并说明依赖规划、安装与资源生命周期。

## 升级

使用受管启动器时，`vilox update` 会下载并验证最新正式包，将它发布为选中的 Runtime，再通知运行中的 Engine 在设备任务结束后切换。

```sh
vilox update
vilox version
```

需要控制切换时机时，先在 Studio 或用 `vilox run get --run-id RUN_ID` 确认各次运行已到终态，再停机更新。主动停机会取消仍在排队或执行的运行。`--drain` 等待在途请求结束，`--wait` 确认 Engine 进程退出及其最终状态。

```sh
vilox engine stop --drain --wait
vilox update
vilox engine start
```

Runtime 更新后，在每台设备下次运行前重新准备设备。重启已打开的 MCP 进程，让它加载新的工具目录。
让 shell 和 MCP 宿主都指向受管启动器。
遇到 `ENGINE_HANDSHAKE_FAILED` 时，[核对 CLI 与 Engine 的契约](docs/troubleshooting.md#engine_handshake_failed)。

## 源码构建

在 Apple 芯片的 Mac 上准备 Go 1.26+、Python 3.12+、OpenSSL 3 和 Xcode。
构建脚本按 `engine/go.mod` 选择同版本的 Device 签名资源包。
本地联调和未发布版本的构建方式见 [Device 集成说明](docs/device-integration.md)。

设备执行器和设备锁也以独立的 [`vilox-device`](https://github.com/vilox-io/vilox-device) 模块发布，供 Go 程序和本地 stdio MCP 客户端直接做设备自动化。需要工作区、用例、运行、抓包和 Studio 时使用本仓库的 Vilox；程序只需要列设备、准备、观察和操作时，使用 `vilox-device`。

```sh
export GOWORK=off
go -C engine mod download github.com/vilox-io/vilox-device
python3 scripts/prepare-node.py
```

构建开发版 Runtime，构建会替换 `--output` 指定的候选包目录。

```sh
python3 packaging/plugin.py build --output .checks/plugin-candidate --unsigned
```

验证候选包。如果 Engine 正在运行，安装前先等各次运行结束，再用 `vilox engine stop --drain --wait` 停止引擎。

```sh
python3 packaging/plugin.py verify --plugin .checks/plugin-candidate/plugin
python3 packaging/plugin.py install-cli \
  --plugin .checks/plugin-candidate/plugin --destination "$HOME/bin/vilox"
export PATH="$HOME/bin:$PATH"
vilox engine start
vilox version
vilox web open
```

`--unsigned` 指 Mac 上的开发包。设备执行器在准备设备时按平台要求加签。
遇到 `RUNTIME_SIGNING_IDENTITY_CHANGED` 时，按[开发 Runtime 迁移步骤](packaging/upgrade.md#migrate-a-development-runtime)处理。

## 参与贡献

欢迎报告问题、改进文档或提交 Pull Request。报告问题时请附上 Vilox 版本、设备平台和复现步骤。
本地检查与设备验收见[贡献指南](CONTRIBUTING.md)。

## 许可证

Vilox 使用 [MIT 非商业许可证](LICENSE)：个人、学术、教育和社区用途免费；任何形式的商业使用需另行取得版权持有人的书面授权。第三方组件和其他许可信息见 [NOTICE](NOTICE)。
