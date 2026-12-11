<div align="center">

<img src="docs/brand/vilox-icon.png" width="72" height="72" alt="">

# Vilox

**面向 Android、iOS 和 HarmonyOS 应用的本地验证工作台。**

在设备或模拟器上跑一遍 App 流程，用可控的网络响应复现问题，再用同一次运行的截图、日志和流量定位失败步骤。

[English](README.md) · [安装](#安装) · [快速开始](#快速开始) · [文档](#文档) · [参与贡献](CONTRIBUTING.md)

</div>

## 可以做什么

- **验证真实 App。** 安装和启动 App、检查界面、录制操作，或使用 `@vilox/test` 编写 TypeScript 用例。
- **控制网络条件。** 使用平台系统代理抓包，显式配置 HTTPS 信任，从真实流量创建 Mock 规则，或在用例中声明规则。
- **定位失败。** 查看运行步骤、截图、界面树、设备日志和流量摘要。复现包可在另一个工作区导入用例和 Mock 文件，准备对应的 App、选好目标设备后发起新运行。
- **接入 AI 宿主。** 通过 MCP 或 CLI 运行用例并读取证据。Studio 的任务会话也通过同一 Engine 执行移动端验证。

本地 Runtime 包含 Engine、CLI、MCP 服务、用例 Worker、设备执行器和浏览器版 Studio。
CLI、MCP 客户端和 Studio 共用同一个 Engine 和工作区文件。

### Studio 运行结果

下图是 [Vilox Lab](lab/README.md) 的一次运行。22 条用例在 Android、鸿蒙和 iOS 模拟器上共通过 66 格。
点选一个结果格，可以查看步骤及断言的期望值和实际值。

![Vilox Studio 的 Lab 三端运行矩阵与所选用例的断言结果](docs/images/studio-lab-run-matrix.webp)

## 安装

### 安装发布版

在 Apple 芯片的 macOS 上准备 OpenSSL 3 或更新版本：

```sh
brew install openssl@3
export PATH="$(brew --prefix openssl@3)/bin:$PATH"
curl -fsSL https://raw.githubusercontent.com/vilox-io/vilox/main/scripts/install.sh | sh
```

用 `VILOX_VERSION` 指定版本，或用 `VILOX_BIN` 指定 CLI 安装目录。安装完成后运行：

默认安装目录是 `$HOME/.local/bin`；如果安装器提示补 PATH，先执行：

```sh
export PATH="$HOME/.local/bin:$PATH"
```

```sh
vilox version
vilox web open
```

之后升级到新版 Vilox 时运行 `vilox update`。CLI 会下载当前机器的签名发布包，校验发布者签名，并原位替换已安装 Runtime。

迁移和更新细节见[发布安装与迁移指南](packaging/upgrade.md#install-from-github-releases)。

### 源码构建

开发包构建流程面向 Apple 芯片的 macOS。准备 Go 1.26、Python 3.12 或更新版本、JDK 17，
以及带 iOS 模拟器 SDK 的 Xcode。Android SDK 需包含 Platform 36、Build Tools 36.0.0 和 Platform Tools。

构建鸿蒙执行器需要安装 DevEco Studio，并让构建能找到一份 OpenHarmony SDK。
Vilox 优先使用 `OHOS_BASE_SDK_HOME`，其次尝试本机已安装的 DevEco/OpenHarmony SDK，
最后才回退到仓库内的固定 SDK `.toolchains/ohos-sdk-26`。
`OHOS_BASE_SDK_HOME` 既可以指向 SDK 根目录，也可以直接指向某个 API 版本目录，例如 `/path/to/sdk/26.0.0`。

Vilox 发布未签名的 Android APK、鸿蒙 HAP 和 iOS 真机执行器。准备 Android 设备时，Vilox 使用本机
JDK 和 Android SDK Build Tools 加签。准备 iOS 或鸿蒙真机时，Vilox 使用设备所有者的开发签名材料。
见[设备接入](docs/devices.md)和[真机签名向导](docs/device-signing-setup.md)。

在仓库根目录把 `ANDROID_HOME` 设为 Android SDK 路径，然后运行以下命令。

```sh
export ANDROID_HOME="$HOME/Library/Android/sdk"
python3 scripts/prepare-node.py
python3 scripts/prepare-gradle.py
python3 third_party/scrcpy/build.py \
  --gradle third_party/scrcpy/source/gradlew \
  --android-sdk "$ANDROID_HOME"
python3 packaging/plugin.py build \
  --output .checks/plugin-candidate --unsigned
python3 packaging/plugin.py install-cli \
  --plugin .checks/plugin-candidate/plugin --destination "$HOME/bin/vilox"
export PATH="$HOME/bin:$PATH"
vilox version
vilox web open
```

`--unsigned` 开发包与已安装的签名发布版属于不同的 macOS 代码签名身份。若安装或更新报
`RUNTIME_SIGNING_IDENTITY_CHANGED`，按[开发 Runtime 迁移步骤](packaging/upgrade.md#migrate-a-development-runtime)处理，
不要删除 Studio 数据。

候选包可以复用输出路径。构建会替换该目录，需要保留的文件请放在其他位置。
`vilox web open` 会按需启动本地 Engine，并在浏览器中打开 Studio。

## 快速开始

启动一台 Android 模拟器，并准备一个知道包名和首屏文本的调试 APK。注册一个目录，用来存放 APK、用例和运行结果。

```sh
mkdir -p "$HOME/vilox-demo/cases"
cp /absolute/path/to/app-debug.apk "$HOME/vilox-demo/app-debug.apk"
vilox workspace create --root "$HOME/vilox-demo" --name demo
vilox device list
```

用命令返回的工作区 ID 和设备 ID 替换 `WORKSPACE_ID` 和 `DEVICE_ID`，并把示例包名改成实际包名。

```sh
export VILOX_WORKSPACE=WORKSPACE_ID
vilox workspace update --apps '{"android":"com.example.app"}'
vilox device prepare --device-id DEVICE_ID
vilox app install --device-id DEVICE_ID --path app-debug.apk
```

在工作区中将下例保存为 `cases/example.vilox.ts`，并把 `首页` 换成 App 启动后实际显示的文本。

```ts
import { expect, test } from '@vilox/test';

test('启动后显示首页', { timeoutMs: 60000 }, async ctx => {
  await ctx.app.launch();
  await ctx.ui.observe();
  await expect(ctx.ui.getByText('首页'), '首屏文本').toBeVisible();
});
```

检查用例。

```sh
vilox case check --path cases/example.vilox.ts
```

确认检查返回 `"ok": true` 后，运行用例并打开 Studio。

```sh
vilox run start --cases '["cases/example.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait
vilox web open
```

在 Studio 里选择 `demo` 工作区，打开「运行」，用 CLI 返回的 `runId` 找到记录并查看步骤和结果。
想先用示例 App 试跑，可使用 [Vilox Lab](lab/README.md) 的样例应用、本地测试后端和用例。

## 抓包与 Mock

在 Studio 中打开「抓包」，选择已准备好的设备，点击「开始」。Vilox 会自动设置 Android 系统代理，
并在 HarmonyOS 设备和 iPhone 真机的 Wi-Fi 设置中填写代理地址和端口。
iOS 模拟器抓包期间，Mac 的系统代理会临时指向 Vilox。抓取 HTTPS 时需自行安装并信任 Vilox CA。
具体平台行为见[抓包指南](docs/capture-and-mock.md)。可以把一条真实响应作为 Mock 规则的起点，
也可以通过 `ctx.net.mock()` 声明规则，让它仅在用例于该设备上运行时生效。

下图中，Lab 用例替换了 REST 响应，iOS 模拟器上的 App 显示 `REST: Mock item`。

![Vilox Studio 中 Lab 用例记录的 iOS 模拟器截图，界面显示 REST Mock 数据](docs/images/studio-lab-mock-response.webp)

## CLI 和 MCP

使用 `vilox help` 或 `vilox help run start` 查看命令与参数。MCP 服务通过 stdio 运行。

```sh
vilox mcp
```

如果宿主的 `PATH` 不同，在宿主配置中使用 CLI 的绝对路径。配置示例见 [CLI 和 MCP 指南](docs/cli-and-mcp.md)。

## 文档

| 指南 | 内容 |
| --- | --- |
| [文档索引](docs/index.md) | 入门、功能指南和排障 |
| [设备接入](docs/devices.md) | 模拟器和真机的连接与准备 |
| [设备签名向导](docs/device-signing-setup.md) | Android 本机签名与 iOS、鸿蒙真机签名材料（英文） |
| [编写用例](docs/writing-cases.md) | 用例 API、录制和断言 |
| [抓包与 Mock](docs/capture-and-mock.md) | 代理、证书、流量查看及 Mock 规则 |
| [目录源](docs/catalog-sources.md) | 插件、用例、资源市场的 Git 源配置；开源默认无源，市场为空不是故障 |
| [Vilox Lab](lab/README.md) | 样例应用和设备验收用例 |
| [接口参考](contracts/generated/operations.md) | Engine 方法、CLI 命令和 MCP 工具 |
| [仓库结构](docs/repository-layout.md) | 包清单、MCP 配置、skill、AI 协作规则和构建目录的用途 |

## 参与贡献

欢迎报告问题、改进文档或提交 Pull Request。报告问题时请附上 Vilox 版本、设备平台和复现步骤。
本地检查与设备验收见[贡献指南](CONTRIBUTING.md)。

## 许可证

Vilox 使用 [MIT License](LICENSE)。第三方组件和其他许可信息见 [NOTICE](NOTICE)。
