# Vela

Vela 是 Android、iOS、HarmonyOS 三端智能测试产品。它可以把自然语言目标或已有用例变成可复核方案，也可以让模型在明确预算内探索真实 App；人工补充并确认检查项后，Vela 将探索轨迹冻结成确定性用例，再通过唯一执行引擎运行、留证、判定和回归。

证据优先是 Vela 的正确性原则。动作模型可以规划和选择受约束的语义动作，其完成声明不代表通过；显式视觉检查通过单独上下文复核，并保留模型判定与证据；代码测试按已选源码实时执行；计划测试按冻结步骤执行。二者的断言都由执行引擎根据实际证据判定。

```text
Vela product (Desktop / CLI / MCP / Store)
└─ @vela/wright             public intelligent testing API and engine
   ├─ @vela/device          discovery, leases and native drivers
   ├─ Vela Network          capture, mock and protocol engine
   └─ optional Profiles     product-specific planning and verdicts
```

测试作者只需使用 `@vela/wright`。`@vela/device` 必须存在，但它是 Wright
下面的设备底座；只有 Driver 或平台集成开发者才直接依赖它。Wright Core
本身就能运行通用测试，不存在需要用户选择的“Generic Profile”。

核心链路：

`TestRequest → TestPlan → RunSpec → RunAttempt → EvidenceBundle → TestReport`

智能探索链路：

`Goal → bounded ExplorationTrace → reviewed checks → frozen TestPlan → deterministic run`

## 为什么选 Vela

AI 驱动的 UI 测试普遍能生成动作，但很少能在 CI 里被信任——因为完成声明不是通过，模型推断不是证据。Vela 的目标不是“又一个 agent”，而是“AI 测试到 CI 可复现、verdict 可审计、evidence 可签名”的三端引擎。

|                                            | Vela | Playwright | Mobile-MCP | Midscene | Appium |
| ------------------------------------------ | :--: | :--------: | :--------: | :------: | :----: |
| 三端原生（含 HarmonyOS）                   |  ✅  |     ❌     |     ❌     |    ❌    |  部分  |
| 4 态 verdict（含 inconclusive）            |  ✅  |     ❌     |     ❌     |    ❌    |   ❌   |
| Agent trace 可复放缓存（fingerprint 校验） |  ✅  |     ❌     |     ❌     |    ❌    |   ❌   |
| unknown outcome 禁重放                     |  ✅  |     ❌     |     ❌     |    ❌    |   ❌   |
| EvidenceBundle 四态 completeness           |  ✅  |    部分    |     ❌     |    ❌    |   ❌   |
| 协议级 MITM（protobuf Any/oneof patching） |  ✅  |     ❌     |     ❌     |    ❌    |   ❌   |
| Desktop / CLI / MCP 共用单一 Service       |  ✅  |     ❌     |     ❌     |    ❌    |   ❌   |
| 跨 Service 崩溃的 DeviceSession 恢复       |  ✅  |     ❌     |     ❌     |    ❌    |   ❌   |

对比的不是功能数量，是**可信任承诺**。verdict=inconclusive 时 trace 能指出哪一帧 observation 的 fingerprint 变了导致 replay miss；completeness 四态分别追踪 device/screenshots/network/video 的采集完整度；unknown outcome 的用例永远不会被当作 pass 再跑一次。这些机制合起来是开源 AI 测试工具链目前没有的类目。

## 三十秒上手

```ts
// vela.config.ts
import {defineConfig} from '@vela/wright';
export default defineConfig({
  testDir:'./tests',
  targets:[{name:'android',project:{appId:'com.example.app',platform:'android'}}],
});

// tests/login.vela.ts
import {expect,test} from '@vela/wright';
test('登录流程',{tags:['smoke']},async({screen})=>{
  await screen.getByTestId('username').fill('demo');
  await screen.getByTestId('submit').tap();
  await expect(screen.getByTestId('welcome')).toHaveText('Hello, demo');
});
```

```sh
npx --no-install vela test
```

跑完产出 `TestReport` + `EvidenceBundle`：`verdict` 四态、每步 observation 带 fingerprint、断言附带截图/UI 树证据、cleanup 状态可审计。失败时 `vela report ID --trace` 在 Workbench 里打开时间线，可直接点出 fingerprint 变化点。Agent/规划/探索可选：`vela plan --file request.json` 让模型根据项目源码生成 TestPlan，`vela explore` 做有界探索再 `vela freeze` 冻结成确定性用例，模型跑在显式配置的 planner / actor / reviewer / insight 四角色里，证据与裁决始终由执行引擎根据实际 observation 判定。

## 快速开始

交付包面向 macOS arm64，包含桌面 App、四个 npm 包、原生资源、许可证、
SBOM、验收记录和 SHA-256 清单。解压桌面 zip 后将 `Vela.app` 放入
Applications；CLI 和 MCP 可以独立安装在自己的测试项目中，无需源码仓库、
内部工具或旧测试项目。在交付包目录执行：

```sh
mkdir my-tests
cd my-tests
npm init -y
npm install ../vela-device-1.0.0.tgz ../vela-wright-1.0.0.tgz ../vela-profile-bilibili-1.0.0.tgz ../vela-workbench-1.0.0.tgz
npx --no-install vela doctor
npx --no-install vela debug devices
```

需要 Node.js ≥22.18。Android 需要 Android SDK 的 adb，并通过 Vela 安装/授权
Helper；iOS 需要 Xcode，真机另需 iproxy、Developer Mode、UI Automation 和
用户自己的 Apple Development 签名；HarmonyOS 需要 DevEco SDK 的 HDC/UiTest。
录像、连续帧解码需要 FFmpeg；`vela doctor` 显示实际缺失项。安装包不包含签名私钥。

iOS 模拟器 Runner 已随包提供。iPhone 首次接入从安装包中的源码构建：

```sh
npx --no-install vela setup ios --device YOUR_UDID --team YOUR_TEAM_ID
```

产物保存在当前用户 `~/.vela/ios-wda/physical`，CLI、MCP 与 Desktop 自动使用
同一份产物。只有显式添加 `--provision` 才允许 Xcode 更新 Apple provisioning
和注册设备。`--output` 指定其他目录时需显式设置 `VELA_IOS_WDA_ROOT`。
个人签名的真机 Runner 不会进入通用交付包。

在自己的项目中编写 `vela.config.ts` 和 `*.vela.ts`，只从 `@vela/wright`
导入 `defineConfig`、`test` 和 `expect`，然后运行 `npx --no-install vela test`。
现有示例在 Workbench 包的 `examples/wright`；示例使用统一 Vela Demo，
自己的 App 应配置实际 App ID 和断言。自然语言规划/Agent 另需在 Project
中显式配置模型及 `apiKeyEnv`，Vela 不读取其他工具的模型账号。

MCP 客户端将 `command` 设为 `node`，`args` 设为安装后的绝对路径
`/YOUR_PROJECT/node_modules/@vela/workbench/dist/cli.js` 和 `mcp`。
项目 Skill 在同一包的 `skills/vela-verify`，不依赖旧插件或其他内部工具。

主要 CLI：

```sh
vela list --config vela.config.ts
vela test --config vela.config.ts
vela doctor
vela profiles
vela plan --file request.json
vela explore --file exploration.json
vela freeze --file freeze.json
vela run --plan PLAN_ID --device DEVICE_ID
vela regress --plan PLAN_ID --device DEVICE_ID --baseline REPORT_ID
vela report REPORT_ID
vela inspect --device DEVICE_ID --app-id APP_ID
vela codegen --device DEVICE_ID --app-id APP_ID --file COMMANDS.json --output flow.vela.ts
vela debug devices
vela mcp
```

Desktop、CLI 与 MCP 调用同一个 `Service` 和同一套领域合同。MCP 当前暴露
19 个产品工具，涵盖环境、设备、代码测试、检查器、Profile、规划、探索、
冻结、执行、回归、报告和受约束调试。

共享设备宿主可启动 `vela host --token-env VELA_DEVICE_HOST_TOKEN --port 4310`，
凭据由调用方通过该环境变量提供（32–512 个可打印 ASCII 字符）。另一客户端
用 `vela test --host http://127.0.0.1:4310 --token-env VELA_DEVICE_HOST_TOKEN --config /HOST/vela.config.ts`
连接；MCP 同样支持 `mcp --host URL --token-env NAME`。config、测试及安装的 App
路径属于宿主；`vela report ID --host URL --token-env NAME --output /CLIENT/new-report`
把认证且校验字节的报告下载到客户端新目录。连接丢失不会重发操作。
LAN/公网宿主必须显式指定 `--bind ADDRESS --public-url https://HOST:PORT --tls-key KEY --tls-cert CERT`；
客户端使用正常证书信任链。token 持有者是可执行宿主测试代码的可信调用方，
不适合作为不可信多租户沙箱。此入口复用原有租约、调度、取消与清理。

## 当前边界

- `@vela/wright` 是测试作者的唯一导入入口，提供 test/fixtures/Locator/expect、
  Inspector/codegen、Agent、独立视觉定位、冻结截图基线、规划、探索、执行、判定与报告。
- `@vela/device` 提供三端唯一 Driver、发现、租约、原生观察与原子动作，不拥有
  Locator、auto-wait、expect、用例、Agent 或报告。
- Vela Network 的核心只处理通用 HTTP、JSON、gRPC/PB、WebSocket、Mock 和证据归档；业务协议通过 Profile 注入。
- `@vela/profile-bilibili` 是可选依赖，独立提供广告位、Fixture、Bilibili
  协议扩展和业务判定；只有显式设置 `profileId: "bilibili"` 的项目使用它。
- 三端支持网络捕获与 Mock；Android 可自动接入系统代理，三端也可显式配置 `Project.networkRoute` 与 App 代理。HTTPS 仍需被测 App 信任 Vela CA，证书固定不会被绕过。
- Android 时间窗口使用包内 scrcpy H.264 连续流，MP4 使用原生自动分段录像；iOS 使用认证 WDA 连续帧。HarmonyOS 默认使用官方 UiTest 快照，显式配置独立签名的 Vela Helper 后使用官方 TestKit 连续 PNG；观察、录像和时间窗口共用采集源，iOS/Harmony 由 FFmpeg 编码。Android 原生播放音频可通过 `audio.probe` 测量；鸿蒙连续源的实际帧率由设备决定。
- 1.0 只读取当前合同和当前 workspace，不包含旧 schema、迁移器或兼容运行时。
- 三端 DOM 混合测试需被测 App 显式开放调试：Android debuggable WebView、iOS inspectable WKWebView、Harmony API 20+ TCP port。统一 Demo 已在三端模拟器运行；新 iPhone/Harmony DOM 及跨宿主 TLS 尚未实测。当前 Appium 可选图片依赖触发许可证门禁，新的公开分发检查尚未通过。
- Android Helper 的服务、观察、目标校验和输入由 Vela 使用公开 Android API 实现；无需安装内部工具或旧测试项目。固定第三方来源、许可证和哈希随包提供，正式发行签名仍由发行方完成。
- `release:candidate` 生成并验证本地验收包；`release:mac` 要求正式 Android 签名、
  Developer ID 与 Apple 公证，并核对 Gatekeeper。缺少正式凭据直接停止，不转为开发签名。
  当前签名准备情况使用 `npm run release:check` 查看；发布命令的外部公证提交需发行方明确执行。

## 文档

- [产品设计](docs/PRODUCT.md)
- [架构、分层与代码组织](docs/ARCHITECTURE.md)
- [哔哩哔哩 Profile](docs/BILIBILI_AUTOMATION.md)
- [开发与三端验证](docs/DEVELOPMENT.md)

三端验收使用 `npm run test:platforms -- --target android=ID --target ios=ID --target harmony=ID --hdc-path /Applications/DevEco-Studio.app/Contents/sdk/default/openharmony/toolchains/hdc`，依次运行统一 UI/CLI/MCP、完整原生观察/截图回归/视觉 Guard/系统回读、真实代理与 Mock、媒体与取消清理；加 `--long` 检查 Android 跨原生录像分段。先安装同一版本的三端 Demo 和所需原生资源，入口不会自动安装或替换设备。
