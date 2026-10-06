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

## 快速开始

```sh
npm ci
npm run check
npm test
npm run test:network
npm run build
```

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

## 当前边界

- `@vela/wright` 是测试作者的唯一导入入口，提供 test/fixtures/Locator/expect、
  Inspector/codegen、Agent、独立视觉定位、冻结截图基线、规划、探索、执行、判定与报告。
- `@vela/device` 提供三端唯一 Driver、发现、租约、原生观察与原子动作，不拥有
  Locator、auto-wait、expect、用例、Agent 或报告。
- Vela Network 的核心只处理通用 HTTP、JSON、gRPC/PB、WebSocket、Mock 和证据归档；业务协议通过 Profile 注入。
- `@vela/profile-bilibili` 是可选依赖，独立提供广告位、Fixture、Bilibili
  协议扩展和业务判定；只有显式设置 `profileId: "bilibili"` 的项目使用它。
- 三端支持网络捕获与 Mock；Android 可自动接入系统代理，三端也可显式配置 `Project.networkRoute` 与 App 代理。HTTPS 仍需被测 App 信任 Vela CA，证书固定不会被绕过。
- Android 使用自动分段的原生 MP4；iOS 使用认证 WDA 连续帧，HarmonyOS 使用官方 UiTest 截图采样，两者由 FFmpeg 编码。鸿蒙采样录像不能当作高帧率录屏。
- 1.0 只读取当前合同和当前 workspace，不包含旧 schema、迁移器或兼容运行时。
- 公开发布前仍需完成 `android-helper/PROVENANCE.md` 记录的内部来源权利确认，
  或替换该组件；其余固定第三方来源由许可证与哈希检查覆盖。

## 文档

- [产品设计](docs/PRODUCT.md)
- [架构、分层与代码组织](docs/ARCHITECTURE.md)
- [哔哩哔哩 Profile](docs/BILIBILI_AUTOMATION.md)
- [开发与三端验证](docs/DEVELOPMENT.md)

三端验收使用 `npm run test:platforms -- --target android=ID --target ios=ID --target harmony=ID --hdc-path /Applications/DevEco-Studio.app/Contents/sdk/default/openharmony/toolchains/hdc`，依次运行统一 UI/CLI/MCP、完整原生观察/截图回归/视觉 Guard/系统回读、真实代理与 Mock、媒体与取消清理；加 `--long` 检查 Android 跨原生录像分段。先安装同一版本的三端 Demo 和所需原生资源，入口不会自动安装或替换设备。
