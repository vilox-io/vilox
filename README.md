# Vilox

Vilox 是 Android、iOS、HarmonyOS 三端智能测试产品。它可以把自然语言目标或已有用例变成可复核方案，也可以让模型在明确预算内探索真实 App；人工补充并确认检查项后，Vilox 将探索轨迹冻结成确定性用例，再通过唯一执行引擎运行、留证、判定和回归。

证据优先是 Vilox 的正确性原则。动作模型可以规划和选择受约束的语义动作，其完成声明不代表通过；显式视觉检查通过单独上下文复核，并保留模型判定与证据；代码测试按已选源码实时执行；计划测试按冻结步骤执行。二者的断言都由执行引擎根据实际证据判定。

```text
Vilox product (Desktop / CLI / MCP / Store)
└─ @vilox/wright             public intelligent testing API and engine
   ├─ @vilox/device          discovery, leases and native drivers
   ├─ Vilox Network          capture, mock and protocol engine
   └─ optional Profiles     product-specific planning and verdicts
```

用户界面统一使用三层名称：**Vilox** 是产品和插件，**vilox-rune** 是 MCP
执行服务，**Vilox Testing** 是可调用的 `$vilox-testing` 工作流 Skill。

测试作者只需使用 `@vilox/wright`。`@vilox/device` 必须存在，但它是 Wright
下面的设备底座；只有 Driver 或平台集成开发者才直接依赖它。Wright Core
本身就能运行通用测试，不存在需要用户选择的“Generic Profile”。

核心链路：

`TestRequest → TestPlan → RunSpec → RunAttempt → EvidenceBundle → TestReport`

智能探索链路：

`Goal → bounded ExplorationTrace → reviewed checks → frozen TestPlan → deterministic run`

## 产品定位

Vilox 将设备控制、测试作者 API、智能探索和执行证据串成同一条移动测试流程。Android、iOS 和 HarmonyOS 使用统一用例合同；各平台的实际能力、权限与原生资源条件仍须分别确认。

自然语言探索可以生成待审查的用例，再冻结为回归计划。模型负责规划和建议，执行引擎根据实际观察与断言给出结果；证据不足时返回 `inconclusive`，未知的原生动作结果保留归属并禁止盲目重放。Desktop、CLI 和 MCP 共用 Service，报告可以串联 UI、协议、动作、断言与清理记录。

这些是 Vilox 的产品机制。竞争力需要在相同任务、设备、模型预算和成功判定下实测；不能由 API 名称、单测数量或 Demo 成绩推导全面领先。Midscene 已支持 Android、iOS 和 HarmonyOS，其他上游的具体能力与差异见 [产品设计](docs/PRODUCT.md)。

## 测试作者入口

```ts
// vilox.config.ts
import {defineConfig} from '@vilox/wright';
export default defineConfig({
  testDir:'./tests',
  targets:[{name:'android',project:{id:'example',name:'Example App',appId:'com.example.app',platform:'android'}}],
});

// tests/login.vilox.ts
import {expect,test} from '@vilox/wright';
test('登录流程',{tags:['smoke']},async({screen})=>{
  await screen.getByTestId('username').fill('demo');
  await screen.getByTestId('submit').tap();
  await expect(screen.getByTestId('welcome')).toHaveText('Hello, demo');
});
```

```sh
npx --no-install vilox test
```

跑完产出 `TestReport` + `EvidenceBundle`：`verdict` 四态、每步 observation 带 fingerprint、断言附带截图/UI 树证据、cleanup 状态可审计。`vilox report ID --trace` 返回时间线 JSON；Workbench 报告页展示对应的截图、动作、断言和回放原因。Agent/规划/探索可选：`vilox plan --file request.json` 让模型根据项目源码生成 TestPlan，`vilox explore` 做有界探索再 `vilox freeze` 冻结成确定性用例，模型跑在显式配置的 planner / actor / reviewer / insight 四角色里，证据与裁决始终由执行引擎根据实际 observation 判定。

固定 Mock 数据矩阵可使用 `vilox prepare-batch` 与 `vilox run-batch`，在同一批次里复用设备、PB 和网络会话。不同设备并发执行，每个输入保留独立激活回执和报告；详见 [批次 Mock 回归](docs/BATCH_EXECUTION.md)。

`vilox status` 和插件 `vilox_state` 默认返回完整的在途操作、设备归属、待清理与恢复状态，以及每类历史最多 20 条摘要。`history.counts` 是保存总数，`history.pages` 提供明确的 `nextCursor`；分页只限制一次读取，不限制历史和证据保存。使用 `vilox_state({collection:"plans",cursor:"...",limit:20})` 继续浏览，`vilox_state({collection:"plans",id:"PLAN_ID"})` 读取一个完整记录。CLI 对应 `vilox status --collection plans --cursor CURSOR` 和 `vilox status PLAN_ID --collection plans`。历史目录是实时视图，更新后的记录可能改变排序；需要冻结验收证据时使用报告导出与完整性清单。桌面已有的 `workspace.state` 全量合同保留，轻量目录使用 `workspace.overview`，详情使用 `workspace.record`。

## 快速开始

交付包面向 macOS arm64。默认 Core 包含桌面 App、Device / Wright / Workbench
三个 npm 包、原生资源、许可证、SBOM、验收记录和 SHA-256 清单。
解压桌面 zip 后将 `Vilox.app` 放入 Applications；CLI 和 MCP 可以独立安装在自己的测试项目中，无需源码仓库、
内部工具或旧测试项目。在交付包目录执行：

```sh
mkdir my-tests
cd my-tests
npm init -y
npm install ../vilox-device-1.3.0.tgz ../vilox-wright-1.3.0.tgz ../vilox-workbench-1.3.0.tgz
npx --no-install vilox doctor
npx --no-install vilox debug devices
```

需要 Node.js ≥22.18。Android 需要 Android SDK 的 adb，并通过 Vilox 安装/授权
Helper；iOS 需要 Xcode，真机另需 iproxy、Developer Mode、UI Automation 和
用户自己的 Apple Development 签名；HarmonyOS 需要 DevEco SDK 的 HDC/UiTest。
录像、连续帧解码需要 FFmpeg；`vilox doctor` 显示实际缺失项。安装包不包含签名私钥。

1.3.0 的 `vilox doctor` 默认只读取主机工具和设备库存。`vilox doctor --device DEVICE_ID --platform android --timeout 15000` 才读取这台设备的公共准备配置，不创建 forward、Driver、会话或 Runner。`observed` 表示配置已读取，`needs_verification` 表示原生运行仍须在拥有的会话验证；不会凭无障碍已开启判断 Helper 健康。操作错误的 `nextActions` 提供有证据要求的建议，均为 `automatic:false`；未知输入仍禁止重放。

OCR 正向等待首帧立即识别，命中立即返回；只在未命中后按显式间隔读新帧。`screen.texts(queries, {config}).waitFor({timeoutMs, pollIntervalMs})` 要求全部文字在同一帧成立，并记录采集、识别、清理和持久化耗时。返回的 `status` 必须检查；`screen.text(query, {config}).present({timeoutMs, pollIntervalMs})` 是显式正向断言。同配置的连续即时断言复用一次识别。未匹配不证明文字不存在、图片加载完成或业务通过；当前 OCR 仍限 macOS Apple Vision 主机与 Android 新鲜采屏。详见 [Wright 文字条件 API](packages/wright/README.md)。

iOS 模拟器 Runner 已随包提供。iPhone 首次接入从安装包中的源码构建：

```sh
npx --no-install vilox setup ios --device YOUR_UDID --team YOUR_TEAM_ID
```

真机默认使用稳定签名身份 `dev.vilox.WebDriverAgentRunner`，设备上的 Runner 为
`dev.vilox.WebDriverAgentRunner.xctrunner`；重复 setup 会覆盖同一身份，不会按 Team
派生另一个需要重新信任的 App。确有独立签名命名要求时才显式传 `--bundle-id`。
iPhone 首次运行仍需在「VPN 与设备管理」中信任本次构建实际使用的 Apple
Development 身份；用于 HTTPS 抓包的 Vilox CA 不提供这项 App 信任。

产物保存在当前用户 `~/.vilox/ios-wda/physical`，CLI、MCP 与 Desktop 自动使用
同一份产物。只有显式添加 `--provision` 才允许 Xcode 更新 Apple provisioning
和注册设备。`--output` 指定其他目录时需显式设置 `VILOX_IOS_WDA_ROOT`。
个人签名的真机 Runner 不会进入通用交付包。

在自己的项目中编写 `vilox.config.ts` 和 `*.vilox.ts`，只从 `@vilox/wright`
导入 `defineConfig`、`test` 和 `expect`，然后运行 `npx --no-install vilox test`。
现有示例在 Workbench 包的 `examples/wright`；示例使用统一 Vilox Demo，
自己的 App 应配置实际 App ID 和断言。自然语言规划/Agent 另需在 Project
中显式配置模型及 `apiKeyEnv`，Vilox 不读取其他工具的模型账号。

Bilibili 业务扩展单独选择：发行方使用 `--profile bilibili` 生成包含第四个
`@vilox/profile-bilibili` 包、业务适配器和匹配 Network 二进制的交付包。使用者
安装这套包后，为项目设置 `profileId: "bilibili"`；只把 Profile tarball 加到
Core 安装中不会补齐产品适配器和网络扩展。通用测试不需要 Profile。

MCP 客户端将 `command` 设为 `node`，`args` 设为安装后的绝对路径
`/YOUR_PROJECT/node_modules/@vilox/workbench/dist/cli.js` 和 `mcp`。
该服务显示为 **vilox-rune**。项目 Skill 在同一包的 `skills/vilox-testing`，显示名为 **Vilox Testing**，
不依赖旧插件或其他内部工具。

主要 CLI：

```sh
vilox service status
vilox service start
vilox service stop
vilox list --config vilox.config.ts
vilox test --config vilox.config.ts
vilox doctor
vilox profiles
vilox plan --file request.json
vilox explore --file exploration.json
vilox freeze --file freeze.json
vilox run --plan PLAN_ID --device DEVICE_ID
vilox regress --plan PLAN_ID --device DEVICE_ID --baseline REPORT_ID
vilox report REPORT_ID
vilox inspect --device DEVICE_ID --app-id APP_ID
vilox codegen --device DEVICE_ID --app-id APP_ID --file COMMANDS.json --output flow.vilox.ts
vilox debug devices
vilox mcp
```

Desktop、CLI 与 MCP 调用同一个 `Service` 和同一套领域合同。MCP 暴露
产品工具，涵盖环境、设备、项目设置、代码测试、持久化套件结果与录制、
Profile、规划、探索、冻结、执行、回归、报告、取消和清理。Inspector 支持
当前 Locator 的有界 batch；`vilox_screen` 为现有会话提供三端内存实时画面。

本机 Service 在独立 owner 进程中运行，关闭客户端不会结束共享服务。需要停止
时使用 `vilox service stop`，按收据确认该 owner 的清理和 lease 归还；未知结果
不重发请求，清理失败时保留控制入口与资源归属。`service status` 不启动服务。

共享设备宿主可启动 `vilox host --token-env VILOX_DEVICE_HOST_TOKEN --port 4310`，
凭据由调用方通过该环境变量提供（32–512 个可打印 ASCII 字符）。另一客户端
用 `vilox test --host http://127.0.0.1:4310 --token-env VILOX_DEVICE_HOST_TOKEN --config /HOST/vilox.config.ts`
连接；MCP 同样支持 `mcp --host URL --token-env NAME`。config、测试及安装的 App
路径属于宿主；`vilox report ID --host URL --token-env NAME --output /CLIENT/new-report`
把认证且校验字节的报告下载到客户端新目录。连接丢失不会重发操作。
LAN/公网宿主必须显式指定 `--bind ADDRESS --public-url https://HOST:PORT --tls-key KEY --tls-cert CERT`；
客户端使用正常证书信任链。token 持有者是可执行宿主测试代码的可信调用方，
不适合作为不可信多租户沙箱。此入口复用原有租约、调度、取消与清理。

## 模型配置

GPT / Claude 的多模态能力是默认路线；不需要另装专用视觉 Agent。
在桌面项目设置中选择 API 格式、模型 ID、Base URL 和凭据环境变量名。
一个默认模型即可用于 planner / actor / reviewer / insight；需要时再单独覆盖角色。
复核角色只获得期望和当前证据，不接收动作角色的历史或操作工具。

| API 格式 | `model.provider` | 图片与凭据 |
| --- | --- | --- |
| OpenAI Responses | `openai` | 原生 `input_image`，Bearer 凭据 |
| OpenAI Chat Completions | `openai-chat` | 原生 `image_url`，Bearer 凭据 |
| Anthropic Messages | `anthropic` | 原生 base64 image；默认 `x-api-key`，兼容网关可显式选 `authentication: "bearer"` |

`provider` 表示 API 格式，不是供应商品牌。`baseUrl` 指向该协议的 API 根路径
（通常以 `/v1` 结尾），`model` 使用供应商实际支持的模型 ID，`apiKeyEnv`
只保存环境变量名。模型和网关必须实际支持图片与所需输出格式；Vilox 不按名称
推断能力或静默更换协议。`reasoningEffort` 当前只用于 Responses，不能直接
当作 Claude 的推理设置。

模型请求优先遵循进程的 `HTTP_PROXY`、`HTTPS_PROXY` 和 `NO_PROXY`；macOS
进程未显式配置时使用当前系统网络代理。loopback 默认直连。代理地址和凭据不写入
项目、模型事件或报告。

UI-TARS / AutoGLM 动作协议及 Qwen / Doubao 视觉协议是高级可选扩展；
配置它们时需声明坐标、图像变换及请求参数，不影响普通 GPT / Claude 的使用。

模型调用在同一次操作内共享预算。硬 token 限额需要显式图片 token 上界；
硬费用限额另需价格及图片 token 或费用上界。用量缺失保留为未知及未结算预留，
不记成零费用。配置价格得到的是预算核算，实际账单仍以供应商为准。

## 当前边界

- `@vilox/wright` 是测试作者的唯一导入入口，提供 test/fixtures/Locator/expect、
  Inspector/codegen、Agent、独立视觉定位、冻结截图基线、规划、探索、执行、判定与报告。
- `@vilox/device` 提供三端唯一 Driver、发现、租约、原生观察与原子动作，不拥有
  Locator、auto-wait、expect、用例、Agent 或报告。
- Vilox Network 的核心只处理通用 HTTP、JSON、gRPC/PB、WebSocket、Mock 和证据归档；业务协议通过 Profile 注入。
- `@vilox/profile-bilibili` 是可选依赖，独立提供广告位、Fixture、Bilibili
  协议扩展和业务判定；只有显式设置 `profileId: "bilibili"` 的项目使用它。
- 三端支持网络捕获与 Mock；Android 可自动接入系统代理，三端也可显式配置 `Project.networkRoute` 与 App 代理。HTTPS 仍需被测 App 信任 Vilox CA，证书固定不会被绕过。
- Android 时间窗口使用包内 scrcpy H.264 连续流，MP4 使用原生自动分段录像；iOS 使用认证 WDA 连续帧。HarmonyOS 默认使用官方 UiTest 快照，显式配置独立签名的 Vilox Helper 后使用官方 TestKit 连续 PNG；观察、录像和时间窗口共用采集源，iOS/Harmony 由 FFmpeg 编码。Android 原生播放音频可通过 `audio.probe` 测量；鸿蒙连续源的实际帧率由设备决定。
- 1.0 只读取当前合同和当前 workspace，不包含旧 schema、迁移器或兼容运行时。
- 三端 DOM 混合测试需被测 App 显式开放调试：Android debuggable WebView、iOS inspectable WKWebView、Harmony API 20+ TCP port。能否用于某个 App，需在该 App、系统和设备上验收；普通 UI 或 Demo 通过不代替混合页面验收。
- Android Helper 的服务、观察、目标校验和输入由 Vilox 使用公开 Android API 实现；无需安装内部工具或旧测试项目。固定第三方来源、许可证和哈希随包提供，正式发行签名仍由发行方完成。
- 当前只提供本地连接的设备与模拟器，以及可信自有宿主连接；云设备、云厂商接入和多租户服务不在范围内。
- `release:candidate` 生成并验证本地验收包；`release:mac` 要求正式 Android 签名、
  Developer ID 与 Apple 公证，并核对 Gatekeeper。缺少正式凭据直接停止，不转为开发签名。
  默认分发 Core；两种命令均可显式追加 `-- --profile bilibili` 选择业务交付包。
  当前签名准备情况使用 `npm run release:check` 查看；发布命令的外部公证提交需发行方明确执行。

## 文档

- [产品设计](docs/PRODUCT.md)
- [架构、分层与代码组织](docs/ARCHITECTURE.md)
- [开发与三端验证](docs/DEVELOPMENT.md)

业务使用说明只随 Bilibili 交付包提供，路径为 `docs/BILIBILI_AUTOMATION.md`。

先将 `HDC_HOME` 设为 DevEco SDK 的 `openharmony/toolchains` 目录，并把它加入 `PATH`。三端验收使用 `npm run test:platforms -- --target android=ID --target ios=ID --target harmony=ID`，依次运行统一 UI/CLI/MCP、完整原生观察/截图回归/视觉 Guard/系统回读、真实代理与 Mock、媒体与取消清理；加 `--long` 检查 Android 跨原生录像分段。先安装同一版本的三端 Demo 和所需原生资源，入口不会自动安装或替换设备。
