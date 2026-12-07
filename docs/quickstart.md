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

同时把 Lab 后端跑起来（用例里的网络断言依赖它）：

```sh
go -C lab/server build -o /tmp/lab-server ./lab/server
/tmp/lab-server --fixture-tls-directory /tmp/lab-tls
```

Lab App 直接访问后端的真实 HTTPS 地址 `https://127.0.0.1:9443`，不使用虚构域名，也不靠 hostsOverrides。后端 CA 要登记给 Engine 做上游信任，Lab 的本机后端也要登记进抓包白名单；iOS 模拟器和 Mac 共用一个系统代理入口，Vilox 只有对白名单主机才解密，避免把 Mac 自己的无关流量卷进来。模拟器经设备侧代理映射到 `127.0.0.1`，真机改填 Mac 的局域网 IP：

```sh
vilox workspace update --environment '{"upstreamCAs":["/tmp/lab-tls/ca.pem"]}'
vilox env hosts --hosts '["127.0.0.1:9443","localhost:9443"]'
```

真机场景把启动参数里的 `127.0.0.1` 换成 Mac 的局域网 IP。只补上游 CA 时也可以用 `vilox env set --upstream-cas '[...]'`，它保留现有环境只换 CA。

再装 Vilox 抓包 CA：Lab App 通过 HTTPS 访问后端，流量经 Vilox 代理解密，设备信任库里没有 Vilox CA 时 TLS 握手就会失败；声明了网络行为的用例还会被直接拒绝（`CA_NOT_INSTALLED`）。模拟器上一条命令完成：

```sh
vilox capture ca --device DEVICE_ID
```

真机只交付证书文件，需要在设备系统设置里手动安装并信任（详见 [capture-and-mock.md](capture-and-mock.md)）。

## 4. 跑通第一条用例

```sh
vilox run start --cases '["tests/forms.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait
```

不需要提前手动开抓包：用例声明了网络行为时，Engine 会在该格自动建立抓包并在结束时不留残余。

`--wait` 让 CLI 等到运行结束并输出最终结果。状态只有 `queued`、`running`、`passed`、`failed`、`skipped`、`cancelled` 六种。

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
