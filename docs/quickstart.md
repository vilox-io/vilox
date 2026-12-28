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
本指南适用于 Vilox 0.6.8。请用 `vilox version` 核对已安装版本，并在 [GitHub Releases](https://github.com/vilox-io/vilox/releases) 查看对应标签下的文档。如需体验开发中的功能，可按[源码构建](../README.zh-CN.md#源码构建)运行主分支。

首次运行的 Lab 示例由 Studio 按所选平台下载官方 [Vilox Lab](https://github.com/vilox-io/vilox-lab) release 资产，并合并安装到受管的 Lab 工作区；Vilox 运行时不预置 Lab App、用例或 Lab 工作区。完整的源码 Lab 及其验收套件仍在独立的 `vilox-lab` 仓库中。

升级或迁移已有安装，见[升级说明](../README.zh-CN.md#升级)。

## 准备模拟器

运行 `vilox engine start` 后，用 `vilox status --platform android` 检查 Android。iOS 和鸿蒙分别使用 `ios`、`harmony`。按输出中的 `fix` 处理缺失项。

运行 Lab 示例时，为每个要验证的平台准备工具链并启动一台模拟器；可以只选一个平台，也可以同时选多个平台。

| 平台 | 从哪里启动 | Vilox 使用的工具 |
| --- | --- | --- |
| Android | Android Studio → Device Manager | Android SDK Platform Tools 中的 `adb`、Build Tools 和 JDK 17。首次准备时在本机生成执行器签名密钥。 |
| iOS | Xcode → Open Developer Tool → Simulator | Xcode 的 `simctl` 和已安装的 iOS 模拟器运行时。 |
| HarmonyOS | DevEco Studio → 设备管理器 | HarmonyOS SDK 的 `hdc`。自定义 SDK 位置可用 `OHOS_BASE_SDK_HOME` 指定。 |

首次使用 HarmonyOS 模拟器时，先等系统完成开机并连接一个 WLAN，再在任意输入框唤起输入法，按个人偏好完成键盘初始化。Celia Keyboard 可选择「Cancel」→「Use Basic mode」，选定键盘布局和外观后点「Done」。若键盘声明遮住输入框，示例会在填写昵称时超时，可从失败步骤的截图确认。

启动后可用 `vilox device list` 检查目标的 `kind` 是否为 `simulator`。若列表为空，查看输出中的 `failures` 和[设备接入指南](devices.md)。

iOS 模拟器抓包期间，Vilox 会临时切换 Mac 系统代理，并将其他流量转给原代理。需要解密 HTTPS 时，请在对应设备上执行一次 `vilox capture ca --device-id DEVICE_ID` 并确认信任证书。鸿蒙无法通过只读接口查询信任状态，`ca.status` 可显示为 `unknown`。详见[抓包与 Mock](capture-and-mock.md)。

## 运行示例

全新安装且没有工作区时，Studio 首页会直接列出要验证的平台：**三端模拟器**（Android + iOS + HarmonyOS）、**Android + iOS**，或自行勾选任意平台组合（至少一个）。Vilox 只下载所选平台对应的官方 Vilox Lab release 资产，校验大小和 SHA-256 后合并安装到同一个受管的 **Lab** 工作区，不会为每个平台单独创建 Lab，也不需要手动下载或解压压缩包、填写目录或 `example.json`。

安装完成后，同一页会显示各平台的模拟器状态。所有所选平台的模拟器都就绪时，Studio 会并发准备所需执行器，并用一条示例用例（`cases/first-run.vilox.ts`）在所选模拟器上发起一次多平台运行。任一已选平台缺少模拟器、模拟器被占用，或缺少对应 SDK/工具时，Studio 会在对应平台给出提示并停止，不会提交半套运行。

运行完成后打开运行详情，可查看多平台列、`Nickname: Vilox` 昵称断言和截图；也可以直接[查看示例截图](../studio/public/lab-nickname.jpg)。示例检查 Lab App 的昵称回显，可离线运行。

要在同一个 Lab 中继续添加平台，在示例页选中缺少的平台并点击 **添加平台并运行**，Vilox 只下载新增平台，已有平台、配置和运行历史都会保留。删除 Lab 工作区后，重启或升级 Vilox 都不会自动恢复；需要时从工作区菜单选择 **安装 Lab 示例** 显式重新安装。

CLI 与 Studio 使用同一 `lab.install` 能力。例如安装 Android 和 iOS：

```sh
vilox lab install --json '{"platforms":["android","ios"]}'
```

`platforms` 可换成 `android`、`ios`、`harmony` 的任意非空数组。

这个轻量的首次运行示例只覆盖模拟器，且只有一条昵称用例。完整的源码 Lab 和验收套件仍在独立仓库中：按 [Lab 指南](https://github.com/vilox-io/vilox-lab#run-cases) 克隆并登记 `vilox-lab` 后再运行完整验收套件。真机仍需单独完成连接、授权、签名和准备，见[使用真机](#使用真机)。

## 使用自己的 App

以 Android 模拟器和一个调试 APK 为例。准备好 [Android 工具](#准备模拟器)、APK 的包名和首屏上唯一可见的一段文字。

首次打开且没有工作区时，也可以直接在 Studio 首页点击 **使用自己的 App** 新建或登记工作区。

在 Studio 左上角工作区菜单选择或新建工作区。新建时选择「托管工作区」可让 Vilox 创建目录，选择「已有目录」可直接登记本地项目。

打开 **设置 → 工作区与应用**，在「当前工作区的应用」中添加或编辑应用：填写应用名称、逻辑应用标识 `appId` 和 Android、iOS、HarmonyOS 包名，也可按真机或模拟器分别覆盖。一个工作区可包含主应用（`appId` 与 `apps`）以及 `applications[]` 中的附加应用。每个已配置应用使用逻辑标识，并与各平台包名或 Bundle ID 分开保存；`android:physical`、`ios:simulator` 这类 `platform:runtimeKind` 目标可覆盖平台默认包名。附加应用必须有名称、唯一逻辑标识和至少一个平台包名。「添加应用」只更新当前工作区，不会新建工作区或移动目录。Studio 会拒绝同一工作区内的重复逻辑标识，以及同一平台上的重复包名或 Bundle ID。

扩展源、工作区选用与启用的插件、插件设置、资源、用例、会话、模型配置、环境变量和凭据按工作区隔离。共享账号保存在本机账号库，绑定到工作区后生效。Studio 正常启动时会恢复上次选择的工作区；URL 显式指定其他工作区时则打开该工作区。

也可以改用下面的 CLI 流程。CLI 用 `workspaceId` 选择工作区，用 `appId` 标识工作区内的逻辑应用。

### 创建工作区并配置应用

使用 CLI 时，选一个新目录，把 `/absolute/path/to/app-debug.apk` 改为实际路径，并在同一终端执行后续命令。`workspace create` 会返回新工作区的 `workspaceId`。如果目录已在 Studio 登记，执行 `vilox workspace list`，按 `root` 找到已有的 `workspaceId`，跳过 `workspace create`，并把下文的 `WORKSPACE_ID` 设为该值。

```sh
vilox_demo_root="$HOME/vilox-demo"
mkdir -p "$vilox_demo_root/cases"
cp /absolute/path/to/app-debug.apk "$vilox_demo_root/app-debug.apk"
vilox workspace create --root "$vilox_demo_root" --name demo --app-id demo
vilox device list
```

这里的 `--app-id demo` 设置主应用的逻辑标识。它和各平台包名分开保存。

通过 `applicationChange.after` 在当前工作区添加一个逻辑应用。编辑时同时用 `before` 传入从 `workspace list` 核对的原应用，移除时只传 `before`。引擎会核对原标识、名称和平台映射。

```sh
vilox --workspace WORKSPACE_ID workspace update \
  --application-change '{"after":{"id":"demo-admin","name":"Demo Admin","targets":{"android":"com.example.demo.admin"}}}'
```

### 准备设备并安装 APK

将 `WORKSPACE_ID` 换成返回的 `workspaceId`，把下文所有 `DEVICE_ID` 换成模拟器的 `deviceId`，将 `com.example.app` 换成 APK 的实际包名。`export VILOX_WORKSPACE=WORKSPACE_ID` 让后续需要工作区的命令使用该工作区，也可以在单条命令中传 `--workspace WORKSPACE_ID`。在 Studio 的「设备」页也可以直接准备设备并安装 APK。

```sh
export VILOX_WORKSPACE=WORKSPACE_ID
vilox workspace update --apps '{"android":"com.example.app"}'
vilox device prepare --device-id DEVICE_ID
```

确认 `device prepare` 返回 `"ok": true` 后，用工作区目录内的相对路径安装 APK。若准备失败，查看 `reason` 和[常见错误码](troubleshooting.md)。多台 Android 设备在线时，先核对目标 `deviceId`，再处理[执行器签名冲突](troubleshooting.md#android_executor_signature_mismatch)。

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
vilox run preflight --cases '["cases/example.vilox.ts"]' --device-ids '["DEVICE_ID"]'
vilox run start --cases '["cases/example.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait
```

运行前检查也可以在 Studio 的「新建运行」中触发。参考用量来自相同用例设备组合和重复数的历史归档，实际用量随截图、日志和请求变化。磁盘写满或超出配额时，Engine 会停止派发该次运行的后续操作，保留已完成的结果。

同一文件可以注册多个 `test()`。只传文件路径会运行其中所有已注册测试；要只跑一个测试，请先列出收集结果，再把返回的 `path` 与 `testId` 拼成 `path#testId`。`testId` 由 Worker 分配，报告、定位失败和复跑沿用同一个 `caseId`。

```sh
vilox case list --collect
vilox run start --cases '["cases/example.vilox.ts#TEST_ID"]' --device-ids '["DEVICE_ID"]' --wait
```

### 查看结果

`result.status` 是整个运行的状态。顶层 `matrix` 按“一个用例 × 一台设备”聚合，用 `attempts`、`passedAttempts` 和 `status` 查看一格的结论。`result.cells` 保存每次执行的原始结果，同一格的执行历史不会被后一次覆盖。在 Studio 切换到 `demo` 工作区并打开 **运行** 页，用 `result.runId` 找到本次记录。运行记录会标明所属逻辑应用。

也可以把 `RUN_ID` 换成 `result.runId`，在终端查看结果。

```sh
vilox run get --run-id RUN_ID
```

运行状态 `passed` 表示业务通过，`failed` 表示业务失败，`unverified` 表示证据或观察不足，无法判定通过或失败，不计入通过或失败且默认复跑会选择它，`unstable` 表示同一格既有成功也有失败的执行记录。`blocked`、`interrupted`、`skipped` 和 `cancelled` 分别表示前置条件阻塞、执行中断、平台不适用和用户取消。另需查看 `run.cleanupErrors` 与 `run.evidenceIncomplete`，它们不会被业务 `passed` 掩盖。

如果用例失败，从顶层 `matrix` 找到需要处理的格，将完整的 `caseId`（含 `#testId`）和 `deviceId` 用 `/` 拼起来作为 `cellId`。默认读取该格的代表记录，`attempt` 从 1 起计数，可指定 `result.cells` 中的某次执行。

```sh
vilox run diagnose --run-id RUN_ID
vilox run triage --run-id RUN_ID --cell-id 'CASE_ID/DEVICE_ID'
vilox run triage --run-id RUN_ID --cell-id 'CASE_ID/DEVICE_ID' --attempt 2
```

triage 返回结构化事实：`facts` 列出失败分类、引用步骤、断言的期望与实际值、网络判定和证据缺口 `gaps`。其中折叠的观察窗口区分断言显式声明的观察（`declared`）与时间上恰好排在失败之前的观察（`preceding`）；相邻出现只表示时序关系，不构成原因。窗口无法聚合时 `aggregationGap` 给出原因，`detailStep` 与 `detailNetwork` 报告单个原始批次的判定，重叠批次不能累加。`authorFailure` 引用归档中同码的作者侧失败，`index` 是阶段内从 0 起的序号，与失败步骤号不同；`messageCode` 只保留开头的严格错误码。`precedingInput` 是前一步输入的执行器回执，只证明输入已下发，不推断命中对象。`--compare-run-id RUN_ID` 指定同工作区中较早的一次运行作对照，返回第一个可验证的差异 `comparison`；省略时自动在最近 20 次运行中寻找可比对的通过记录。网络部分列出各匹配条件的排除维度（host、path、method 等）与候选结果，供判断请求为何不命中。

修复源码后可只复跑需要处理的格。默认 `reproduce` 使用原运行归档的源码和绑定，`current` 使用当前工作区中的用例文件与绑定。跨机复跑可用可选 `deviceMap` 将原设备 ID 显式映射为同平台、同设备类型的本机 ID，`cells` 仍按原设备 ID 选择。

```sh
vilox run rerun --run-id RUN_ID --cells '[{"caseId":"CASE_ID","deviceId":"DEVICE_ID"}]'
vilox run rerun --run-id RUN_ID --cells '[{"caseId":"CASE_ID","deviceId":"DEVICE_ID"}]' --mode current
```

复跑会返回新的 `RUN_ID` 并保留原运行。要带走执行时源码、配置和结果证据，可导出 `.vilox.zip` 复现包，再导入另一个已有工作区。

```sh
vilox run export --run-id RUN_ID
vilox run import --workspace TARGET_WORKSPACE_ID --file path/to/run.vilox.zip
```

`TARGET_WORKSPACE_ID` 是目标工作区的 `workspaceId`。导入将归档恢复到该工作区的 `runs/<全新本机ID>`，返回本机 `runId` 与来源 `sourceRunId`，再用该 `runId` 复跑，并可在目标工作区的运行历史中看到所属逻辑应用。内联资源随包恢复，Git 引用与插件仅保留精确锁，目标工作区须已有对应内容和插件。导入不安装插件，也不启动复跑或执行设备操作。字段和 MCP 映射见 [CLI 与 MCP](cli-and-mcp.md#运行矩阵与历史)。

## 管理工作区、应用与运行记录

在 Studio 左上角工作区菜单可以切换工作区、新建工作区或进入「管理工作区」。新建时选择「托管工作区」可让 Vilox 创建目录，选择「已有目录」可直接登记本地项目。**设置 → 工作区与应用** 的「工作区」区域列出全部工作区并在其间切换，「当前工作区的应用」区域用于添加或编辑逻辑应用并配置 `appId` 和平台包名。

全新安装且没有工作区时，Studio 首页直接显示平台选择以安装 Lab 示例，也可选择 **使用自己的 App** 新建或登记工作区。Studio 正常启动时会恢复上次选择的工作区，URL 显式指定工作区时则打开该工作区。普通工作区在只剩一个时不能移除；Lab 示例工作区作为唯一工作区时可以移除，移除后不会因重启或升级自动恢复，需要时可通过工作区菜单 **安装 Lab 示例** 显式重新安装。

移除工作区前核对工作区名称、路径、用例文件和运行数量。普通移除会清除工作区登记及该工作区的 Vilox 私有配置，包括应用配置、插件选择与设置、会话、模型配置、工作区环境变量与凭据、扩展源状态和抓包范围。本机账号库中的共享插件账号保留。目录中的项目文件、用例、Mock 与运行归档会保留，但不再受自动清理管理。托管工作区还可选择彻底删除目录，包含其中所有用例、Mock、收藏的运行及其他文件。外部目录不会被 Vilox 删除。移除附加应用只会从当前工作区的应用列表中移除该应用，工作区目录、用例、Mock、运行记录、插件和抓包范围都会保留。

```sh
vilox workspace create --name demo
vilox workspace list
vilox workspace preview --workspace-id WORKSPACE_ID
vilox workspace export --workspace-id WORKSPACE_ID
vilox workspace import --path /absolute/path/to/export.vilox-workspace.zip --name demo-copy
```

CLI 的 `workspace` 命令管理的是工作区。`WORKSPACE_ID` 是工作区标识，取自 `workspace create` 或 `workspace list` 的返回。一个工作区可包含主应用（`appId` 与 `apps`）以及 `applications[]` 中的附加应用；每个应用使用逻辑标识并独立保存各平台包名。每个工作区独立保存扩展源、工作区选用的插件与插件设置、资源、用例、会话、模型配置、环境变量与凭据以及运行归档。共享插件账号仍保存在本机账号库并显式绑定到工作区。导出的工作区包（`.vilox-workspace.zip`）包含工作区名称、逻辑应用与平台包名、`vilox.config.ts`、`.vilox.ts` 用例、Mock、这些文件引用的相对依赖，以及工作区捕获范围等配置。它不包含运行归档、扩展源配置、插件选择、资源挂载、模型、环境变量、凭据或签名材料。到新机器后要重新接入扩展源并配置插件选择、资源挂载、环境变量和密钥、模型、签名材料及本地应用包。要搬迁某次运行的证据，请使用前面的 `run export` 导入目标工作区。

Studio 的 **运行** 页显示当前工作区中所有逻辑应用的运行记录。点击设备列头查看进度、阶段用时和慢用例。点击「耗时」可比较设备，点击「趋势」可查看历史波动。运行历史的「管理」支持筛选、收藏和批量删除。收藏可防止自动清理，在取消收藏后才可单独删除该运行。用 CLI 管理某个工作区的运行时，把该工作区的 `workspaceId` 传给 `--workspace`。

```sh
vilox --workspace WORKSPACE_ID run manage --action list
vilox --workspace WORKSPACE_ID run manage --action pin --run-ids '["RUN_ID"]'
vilox device groups --action save --name simulators --device-ids '["DEVICE_ID"]'
vilox device groups --action list
```


## 使用真机

真机需单独[连接并准备设备](devices.md)，完成授权、执行器签名和被测 App 的签名。发布包中的真机执行器在本机加签，Lab 真机包按独立项目的说明准备。首次运行的 Lab 示例只提供模拟器 App，真机上的完整源码 Lab 请按独立项目的说明准备。

- Android 使用 JDK 和 Android SDK Build Tools 签名，后续覆盖安装复用本机密钥。
- iPhone 需要 Apple 开发证书，以及与你的 Runner Bundle ID 匹配且覆盖目标 iPhone 的开发描述文件。
- 鸿蒙真机首装在 Studio 的「设备」页点击「准备设备」，导入 DevEco 为 `dev.vilox.mobile` 生成的 `build-profile.json5`。被测应用使用匹配自己包名的签名材料。

详见[真机签名向导](device-signing-setup.md)和[在真机上运行 Lab](https://github.com/vilox-io/vilox-lab#physical-devices)。

## 社区示例与扩展源

[vilox-io/vilox-community](https://github.com/vilox-io/vilox-community) 是一个统一的扩展仓库，提供 `json-tools` 插件、三个面向 Lab 应用的参考用例包（逻辑标识 `lab`，各平台包名 `dev.vilox.lab`），以及 `sample-users` 资源。
可先阅读[Unicode 昵称输入](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-login-unicode)和[确认弹窗](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-overlay-dialog)。[数据集登录](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-dataset-login)声明了对 `sample-users` 的相对资源依赖。

Studio 的 **「扩展」** 页包含 **「插件」**、**「用例包」**、**「资源」**、**「来源」** 四个标签，显示当前工作区的可用条目和安装状态。切换到已配置 Lab 应用的工作区后，打开 **「扩展 → 来源」**，点击 **「接入 Vilox 社区」**。Studio 只添加或复用一个只读 `repository` 源，ID 为 `vilox-community`，仓库为 `https://github.com/vilox-io/vilox-community.git`，跟踪 `main`，并从仓库根目录同时发现 `plugins/`、`cases/` 和 `assets/`。

- 扩展源按工作区独立保存。接入只修改当前工作区的源配置，不创建其他工作区的源，也不会修改当前工作区的默认发布目标。一个 `repository` 源即可同时发现插件、用例包和资源。添加一次后，这些条目出现在当前工作区的对应标签中。切换工作区后，使用的是该工作区自己的源和安装状态。安装插件、安装用例包或挂载资源也只更新当前工作区。
- 在 **「扩展 → 用例包」** 中浏览当前工作区已配置源中的用例包。用例包按 `case.json` 的 `app.id` 匹配当前工作区的逻辑应用标识。社区包声明 `app.id` 为 `lab`，与 Lab 应用的标准逻辑标识一致。为 Lab 应用使用逻辑标识 `lab`，并将 Android、iOS、HarmonyOS 包名或 Bundle ID 设为 `dev.vilox.lab`；真正安装到设备的包名或 Bundle ID 取自该应用的各平台目标。安装预览会由 Engine 递归展开相对依赖。安装 `lab-dataset-login` 时会自动规划并挂载 `sample-users` 资源，无需单独安装资源或手工绑定。
- `json-tools` 在 **「扩展 → 插件 → 插件市场」** 中安装到当前工作区。`sample-users` 也可以在 **「扩展 → 资源」** 中查看，或挂载到当前工作区。
- 默认发布目标按工作区保存。`catalog.caseSource.get/set`（CLI 为 `vilox catalog case-source get/set`）只读写当前工作区的这个默认目标，可在 **「扩展 → 来源 → 用例发布」** 设置或清除，不决定浏览和安装。发布用例时，可显式选择当前工作区中其他允许发布用例的源。

同样的接入可以通过 CLI 完成。保存前可用相同参数执行 `vilox catalog source preview`，查看提交、条目数和扫描问题。下面的 `--kind repository` 会同时扫描一个仓库或本机路径中的插件、用例和资源。把 `WORKSPACE_ID` 换成目标工作区的 `workspaceId`（可由 `vilox workspace list` 查看）。这条命令只修改该工作区，且不会修改默认发布目标。

```sh
vilox catalog source add --workspace WORKSPACE_ID \
  --source-id vilox-community \
  --kind repository \
  --repository https://github.com/vilox-io/vilox-community.git \
  --ref main \
  --name "Vilox Community"
vilox catalog sources --workspace WORKSPACE_ID
```

MCP 使用同一个 `vilox_catalog` 工具。所有 `catalog.*` 动作都需要工作区上下文。有多个可访问工作区时，每次调用在顶层传 `workspaceId`（也可用 `application` 解析所属工作区）。只有一个可访问工作区时 Engine 会自动选中它。选择不会沿用到下一次请求，`source.add` 也一样。所有插件操作都需要工作区。账号保存在本机，账号字段由当前工作区选用的插件版本决定。通过 Studio 或 CLI 管理和绑定账号。浏览、依赖展开、检查更新和安装计划的完整 CLI 与 MCP 对照见[扩展源与安装计划](catalog-sources.md)。

其他版本请使用对应发布标签中的说明。

## 操作教程与帮助

- [录制和编写用例](writing-cases.md) · [设置抓包 URL、信任 CA 和创建 Mock](capture-and-mock.md) · [接入 CLI 和 MCP](cli-and-mcp.md)
- [文档索引](index.md) · [常见问题与错误码](troubleshooting.md) · [GitHub Issues](https://github.com/vilox-io/vilox/issues)
