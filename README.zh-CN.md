<div align="center">

<img src="docs/brand/vilox-icon.png" width="72" height="72" alt="">

# Vilox

**在 Mac 上测试 Android、iOS 和 HarmonyOS 应用。**

在模拟器或真机上跑一遍 App 流程。点开 Studio 中的步骤，对照预期和实际显示的内容，查看同一次运行的截图、日志和流量。

[English](README.md) · [安装](#安装) · [快速开始](#快速开始) · [社区示例](#社区示例) · [操作教程](docs/quickstart.md) · [帮助](docs/troubleshooting.md)

</div>

<a id="安装"></a>

## 安装发布版

[GitHub 发布包](https://github.com/vilox-io/vilox/releases)适用于配备 **Apple 芯片的 Mac**。
若 `PATH` 中已有 **OpenSSL 3** 或更新版本，可从 `curl` 那行开始执行。已安装旧版独立 CLI 的用户请先看[一次性迁移](#升级)。

```sh
brew install openssl@3
export PATH="$(brew --prefix openssl@3)/bin:$PATH"
curl -fsSL https://raw.githubusercontent.com/vilox-io/vilox/main/scripts/install.sh | sh
export PATH="${VILOX_BIN:-$HOME/.local/bin}:$PATH"
vilox version
vilox web open
```

`vilox version` 显示 CLI 和已安装的 Runtime 版本。`vilox web open` 按需启动本地 Engine，在浏览器中打开 Studio。
开发者可直接看[源码构建](#源码构建)。

## 快速开始

`main` 上的安装器默认下载 GitHub 正式包，当前为 **v0.0.9**。可以[用自己的 Android APK 验证首屏](docs/quickstart.md#使用自己的-app)，或先看[已有的 Lab 运行结果](#studio-运行结果)。

**本次源码版本为 0.1.0**，新增一键接入社区和 Lab 示例首页。下一个发布包计划附带示例工作区。[本地构建](#源码构建)时需通过 `--example-workspace DIR` 附带示例。

### 运行 Lab 示例

1. 用[对应平台的工具](docs/quickstart.md#准备模拟器)启动一台 Android、iOS 或鸿蒙模拟器。
2. 在 Studio 的 **Lab** 示例工作区首页选中这台模拟器，点击 **「运行示例」**。Vilox 会按需准备执行器、安装 Lab App。
3. 在打开的运行详情中查看断言。[示例用例](lab/example/first-run.ts)在登录表单输入 `Vilox`，检查页面是否准确回显 `Nickname: Vilox`。

这条用例可离线运行，无需配置模型、启动 Lab 后端或安装抓包证书。
点 **「查看示例报告」** 可预览 [Android 模拟器截图](studio/public/lab-nickname.jpg)和断言，不占用设备，也不创建运行。
点 **「使用自己的 App」** 可打开新建工作区窗口。

### Studio 运行结果

下图来自另一次 [Vilox Lab](lab/README.md) 运行，22 条用例在三台模拟器上共通过 66 格。
点选 Android 结果格，右侧步骤里可以看到期望值和实际值都是 `Bio: 2000/2000`。

![Studio 中 Android、鸿蒙和 iOS 模拟器的 Lab 运行矩阵与文本断言详情](docs/images/studio-lab-run-matrix.webp)

## 使用自己的 App

按[自有 APK 教程](docs/quickstart.md#使用自己的-app)注册工作区、安装 App、检查首屏文本，再按 `runId` 查找截图和断言。
Android 模拟器和真机都需要 `adb`、Android SDK Build Tools 和 JDK 17。Vilox 在本机生成并复用执行器签名密钥。

真机执行器以未签名形式发布。iPhone 需要你的 Apple 开发证书，以及匹配团队专属 Runner Bundle ID、覆盖目标设备的开发描述文件。
鸿蒙真机首装在 Studio 点「准备设备」，导入 DevEco 为 `dev.vilox.mobile` 生成的 `build-profile.json5`。
被测 App 按自己的包名准备签名。详见[设备接入](docs/devices.md)和[真机签名向导](docs/device-signing-setup.md)。

## 社区示例

公开社区仓 [vilox-io/vilox-community](https://github.com/vilox-io/vilox-community) 有三条针对 Lab App（`dev.vilox.lab`）的用例。

- [Unicode 输入](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-login-unicode)验证含中文和表情的昵称能否准确回显。
- [弹窗交互](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-overlay-dialog)定位对话框并检查确认结果。
- [数据集登录](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-dataset-login)从 `sample-users` 资源读取昵称。

使用 **0.1.0 源码构建**时，在 Studio 选择 Lab 工作区，点击 **「设置 → 目录源 → 接入 Vilox 社区」**。
Studio 会添加或复用 `main` 分支上的三个只读目录源，分别对应插件（`plugins/`）、用例（`cases/`）和资源（`assets/`）。
仅当当前工作区尚未绑定用例源时，Studio 才会绑定 `vilox-community-cases`。插件需在市场单独安装。

使用 **v0.0.9** 时，按[社区仓说明手动添加目录源](https://github.com/vilox-io/vilox-community#use-this-repository-as-a-catalog-source)，再为 Lab 工作区选择[用例中心绑定](docs/catalog-sources.md#用例中心绑定)。

## 抓包与 Mock

按[抓包指南](docs/capture-and-mock.md)设置目标 URL、代理和 HTTPS 信任。在「抓包」中选中已准备的设备，点击「开始」。
可以从真实响应创建 Mock 规则，也可以在用例中调用 `ctx.net.mock()`。下图中，iOS 模拟器上的 Lab App 读到了替换后的 `REST: Mock item`。

![Vilox Studio 中 Lab 用例记录的 iOS 模拟器截图，界面显示 REST Mock 数据](docs/images/studio-lab-mock-response.webp)

## 文档

- [操作教程](docs/quickstart.md) · [录制与编写用例](docs/writing-cases.md) · [抓包与 Mock](docs/capture-and-mock.md) · [文档索引](docs/index.md)
- [CLI 和 MCP](docs/cli-and-mcp.md) · [接口参考](contracts/generated/operations.md) · [仓库结构](docs/repository-layout.md)
- [常见问题与错误码](docs/troubleshooting.md) · [GitHub Issues](https://github.com/vilox-io/vilox/issues)

Studio、CLI 和 MCP 共用本地 Engine 和工作区文件。`vilox help run start` 可查看命令参数，`vilox mcp` 通过 stdio 接入 MCP 宿主。

## 升级

v0.0.8 和 v0.0.9 的旧安装器复制了独立 CLI，升级 Runtime 后，CLI 仍可能停在旧版本。
将 `VILOX_BIN` 设为 Runtime 之外的空目录，[重跑一次 `main` 上的官方安装器](packaging/upgrade.md#migrate-a-standalone-cli-once)，迁移到受管启动器。
看到 `installed with the managed launcher` 后，把这个目录放在 `PATH` 最前面，再用 `command -v vilox` 和 `vilox version` 核对路径和版本。

之后用 `vilox update` 升级。使用 MCP 时，将宿主命令设为启动器的绝对路径，参数为 `mcp`，更新后重启 MCP 进程。
遇到 `ENGINE_HANDSHAKE_FAILED` 时，[核对 CLI 与 Engine 的契约](docs/troubleshooting.md#engine_handshake_failed)。

## 源码构建

在 Apple 芯片的 Mac 上构建完整 Runtime 需要三个平台的工具链。准备 Go 1.26、Python 3.12+、JDK 17、带 iOS 和模拟器 SDK 的 Xcode、
Android SDK Platform 36、Build Tools 36.0.0、Platform Tools，以及 DevEco Studio 和 OpenHarmony SDK。
SDK 在自定义位置时，可将 `OHOS_BASE_SDK_HOME` 指向 SDK 根目录或 API 版本目录。

在仓库根目录执行，按实际位置修改 `ANDROID_HOME`。

```sh
export ANDROID_HOME="$HOME/Library/Android/sdk"
python3 scripts/prepare-node.py
python3 scripts/prepare-gradle.py
python3 third_party/scrcpy/build.py \
  --gradle third_party/scrcpy/source/gradlew \
  --android-sdk "$ANDROID_HOME"
```

以下两种构建方式选一种。构建会替换 `--output` 指定的候选包目录。

**普通开发包**（默认不附带 Lab 工作区）

```sh
python3 packaging/plugin.py build --output .checks/plugin-candidate --unsigned
```

**带 Lab 示例的开发包**（新版源码）

[构建 Lab App](lab/README.md#build-the-demo-apps) 还需要 Swift 6.1+ 和 `PATH` 中的 `xcodegen`。
先把三端模拟器 App 和用例打包到一个新目录或空目录，再在构建时通过 `--example-workspace DIR` 附带这份工作区。

```sh
export PATH="$PWD/.toolchains/gradle-8.13/bin:$PATH"
python3 lab/package-example.py --output .checks/lab-example
python3 packaging/plugin.py build --output .checks/plugin-candidate --unsigned \
  --example-workspace .checks/lab-example
```

验证候选包。如果 Engine 正在运行，安装前先用 `vilox engine stop --drain --wait` 等待当前任务结束并停止引擎。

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

Vilox 使用 [MIT License](LICENSE)。第三方组件和其他许可信息见 [NOTICE](NOTICE)。
