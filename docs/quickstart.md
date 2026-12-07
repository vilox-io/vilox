# 10 分钟上手

目标：从源码构建 Vilox，打开一台模拟器，装上仓库自带的 Lab 示例 App，跑通第一条用例，并在 Studio 里看到结果。

前提：macOS、Go 1.26、Node 24；跑哪一端就装哪一端的 SDK（Android SDK / Xcode / DevEco Studio）。以下命令都在仓库根目录执行。

鸿蒙运行时依赖 `hdc`。Vilox 以 `OHOS_BASE_SDK_HOME`（指向 OpenHarmony SDK 根目录）发现它；没有本地 SDK 时，运行 `vilox status --fix` 由 Vilox 安装固定版本的 OpenHarmony toolchains。旧配置的 `HDC_HOME` 仍可读取，但新环境统一用 `OHOS_BASE_SDK_HOME`。

## 1. 构建并安装 CLI

```sh
python3 packaging/plugin.py build --output .checks/plugin-candidate --unsigned
python3 packaging/plugin.py install-cli --plugin .checks/plugin-candidate/plugin --destination ~/bin/vilox
```

`install-cli` 安装受管 Runtime 并生成 `vilox` wrapper。把 `~/bin` 放进 PATH 后验证：

```sh
vilox version
```

首次运行需要 Engine 的命令时，CLI 会按需启动已安装的 Runtime。

## 2. 打开一台模拟器

用各平台自带工具打开一台模拟器，然后确认 Vilox 能看到它：

```sh
vilox device list
```

输出里找到目标设备的 `deviceId`。第一次使用前先做执行器准备（安装并启动设备端执行器）：

```sh
vilox device prepare --device DEVICE_ID
```

准备进度会出现在 `vilox engine events` 的事件流里。

## 3. 装 Lab 示例 App

仓库 `lab/` 是受控演示靶场：三个平台的 demo App、一个确定性后端和一批 `.vilox.ts` 用例。以 Android 为例构建 APK：

```sh
.toolchains/gradle-8.13/bin/gradle -p lab/app/android :app:assembleWebviewAcceptance --no-daemon
```

产物在 `lab/app/android/app/build/outputs/apk/webviewAcceptance/app-webviewAcceptance.apk`。

用 `webviewAcceptance` 而不是 `release`：网络用例要走 Vilox 代理做 TLS 解密，Vilox CA 装在设备的用户证书库，而 Android 只有 debuggable 的 App 才信任用户证书（`debug-overrides`）。`webviewAcceptance` 与 release 同一份签名和代码，只是开了 `debuggable`，所以能被 Vilox 抓包；`release` 不可调试，TLS 握手会在代理处失败。

用 `lab/` 作为工作区根创建工作区，再把包装到设备上：

```sh
vilox workspace create --root "$PWD/lab" --name lab
export VILOX_WORKSPACE=<上一步返回的 workspaceId>
vilox app install --device DEVICE_ID --path app/android/app/build/outputs/apk/webviewAcceptance/app-webviewAcceptance.apk
```

`--path` 是工作区相对路径（这里工作区根是 `lab/`）。

Lab App 通过设备的系统代理访问 `https://lab.vilox.test:9443`。Lab 运行脚本为该工作区登记域名映射、抓包范围和上游 CA。真机在网络代理里填 `vilox device list` 给出的 Mac 局域网地址和端口。

再装 Vilox 抓包 CA：Lab App 通过 HTTPS 访问后端，流量经 Vilox 代理解密，设备信任库里没有 Vilox CA 时 TLS 握手就会失败；声明了网络行为的用例还会被直接拒绝（`CA_NOT_INSTALLED`）。模拟器上一条命令完成：

```sh
vilox capture ca --device DEVICE_ID
```

真机只交付证书文件，需要在设备系统设置里手动安装并信任（详见 [capture-and-mock.md](capture-and-mock.md)）。

## 4. 跑通第一条用例

```sh
python3 lab/run.py --device DEVICE_ID --case tests/forms.vilox.ts --output /tmp/lab-first-run.json
```

脚本使用 `VILOX_WORKSPACE`，启动 Lab 后端，在本轮运行结束后关停。Engine 为用例建立和撤销抓包。

脚本等待运行结束并输出最终结果。状态包括 `queued`、`running`、`passed`、`failed`、`skipped`、`cancelled`。

每次运行在工作区的 `runs/<runId>/` 下留下证据：`run.json`、`result.json`、每一步的 `steps.jsonl`、截图、界面树、设备日志和流量摘要。查看：

```sh
vilox run get --run-id RUN_ID
vilox run triage --run-id RUN_ID --cell-id CELL_ID   # 失败时看摘要
```

## 5. 在 Studio 里看结果

在浏览器里打开 Studio：

```sh
vilox web open
```

里面能看设备画面、用例列表、每次运行的步骤、截图、断言和抓包流量。

## 6. 录制你自己的第一条用例

```sh
vilox case record start --device DEVICE_ID
# 在设备上真实操作一遍
vilox case record stop --recording-id RECORDING_ID
vilox case list
```

录制产物是 `cases/` 下的普通 TypeScript 文件，之后按 [writing-cases.md](writing-cases.md) 编辑维护。

## 下一步

- 写用例：[writing-cases.md](writing-cases.md)
- 抓包和 Mock：[capture-and-mock.md](capture-and-mock.md)
- 接真机：[devices.md](devices.md)
- 接入 AI 宿主：[cli-and-mcp.md](cli-and-mcp.md)
