# 使用自己的测试 App 上手

本例在 Android 模拟器上安装你自己的测试 APK，验证首屏文本，并在 Studio 查看运行结果。[设备指南](devices.md)介绍 iOS 和 HarmonyOS 的连接方式。

## 1. 构建并安装 CLI

在 macOS 上按 README [准备打包工具链](../README.md#构建并安装)，安装 Xcode，再从 Vilox 仓库根目录运行以下命令。

```sh
python3 packaging/plugin.py build --output .checks/plugin-candidate --unsigned --without-ios-physical
python3 packaging/plugin.py install-cli --plugin .checks/plugin-candidate/plugin --destination ~/bin/vilox
export PATH="$HOME/bin:$PATH"
vilox version
```

## 2. 注册工作区并安装测试 App

在 Android Studio 启动一台模拟器。`vilox device list` 会按需启动 Engine，并返回目标设备的 `deviceId`。

```sh
vilox device list
```

选一个新目录作为工作区，把 APK 复制进去并注册工作区。

```sh
vilox_demo_root="$HOME/vilox-demo"
mkdir -p "$vilox_demo_root/cases"
cp /absolute/path/to/app-debug.apk "$vilox_demo_root/app-debug.apk"
vilox workspace create --root "$vilox_demo_root" --name demo
```

将 `WORKSPACE_ID`、`DEVICE_ID` 和 `com.example.app` 分别替换成返回的工作区 ID、设备 ID 和测试 APK 的包名。`app install --path` 接收工作区相对路径。

```sh
export VILOX_WORKSPACE=WORKSPACE_ID
vilox workspace update --apps '{"android":"com.example.app"}'
vilox device prepare --device-id DEVICE_ID
vilox app install --device-id DEVICE_ID --path app-debug.apk
```

要验证 HTTPS 请求时，按[抓包指南](capture-and-mock.md)配置代理、抓包域名和设备 CA。

## 3. 编写并运行首屏用例

在工作区创建 `cases/example.vilox.ts`，把 `首页` 换成测试 App 首屏实际显示的文本。

```ts
import { expect, test } from '@vilox/test';

test('启动并看到首屏文本', { timeoutMs: 60000 }, async ctx => {
  await ctx.app.launch();
  await ctx.ui.observe();
  await expect(ctx.ui.getByText('首页'), '首屏文本').toBeVisible();
});
```

检查用例后运行。`--wait` 等待结果，输出包含 `runId`。

```sh
vilox case check --path cases/example.vilox.ts
vilox run start --cases '["cases/example.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait
```

## 4. 查看结果

```sh
vilox run get --run-id RUN_ID
vilox web open
```

在浏览器中的 Studio 选择 demo 工作区，在运行列表中查看对应运行的步骤、截图和断言。失败时可用 `vilox run triage --run-id RUN_ID --cell-id CELL_ID` 查看该格的失败摘要。

## 下一步

- [编写和录制用例](writing-cases.md)
- [抓包和 Mock](capture-and-mock.md)
- [连接真机](devices.md)
- [接入 AI 宿主](cli-and-mcp.md)
