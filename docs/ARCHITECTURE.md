# Vela 架构、分层与代码组织

## 总体分层

```mermaid
flowchart TB
  Author["Test author"]
  Product["Vela Product<br/>Desktop · CLI · MCP · Service · Store"]
  Wright["@vela/wright<br/>test · locator · agent · run · report"]
  Device["@vela/device<br/>discover · lease · Android · iOS · HarmonyOS"]
  Network["Vela Network<br/>capture · mock · JSON · gRPC/PB · WebSocket"]
  Profile["@vela/profile-bilibili<br/>placements · fixtures · protocol hooks · business oracles"]

  Author --> Wright
  Product --> Wright
  Product -. "composition · doctor" .-> Device
  Product --> Network
  Product --> Profile
  Wright --> Device
  Profile --> Wright
  Profile -. "implements ProtocolProfile" .-> Network
```

依赖方向保持单向：

- Product 是组合根，选择 Project 的 `profileId`，注入 Store、Model、Device、Traffic 和 Profile。
- 测试作者只使用 Wright。Wright 只知道通用测试合同、Device 合同和
  `TestProfile` 接口，不知道 Bilibili、SQLite、Electron 或模型供应商。
- Device 不知道 Wright、Network、Profile 和业务规则。
- Network 核心不知道 Bilibili；二进制入口把可用 `ProtocolProfile` 注册进去，激活时按 `profileId` 选择。
- Bilibili Profile 依赖 Wright 的公开合同，不反向依赖 Product 源码。

## `@vela/wright`：唯一智能测试引擎

Wright 是测试作者唯一需要导入的包。Core 直接提供通用测试能力，不要求
`profileId`，也不对外暴露一个“Generic Profile”。业务 Profile 只扩展明确的
业务规则。

| 类或模块 | 职责 |
| --- | --- |
| `test` / fixtures / hooks | 将 TypeScript 测试源码收集为唯一 `TestCase` 合同 |
| `Locator` / `expect` | 组合语义定位、auto-wait 与确定性检查 |
| Inspector/codegen | 将观察内临时节点转成稳定 Locator 和可编辑测试代码 |
| `TestPlanner` | 把显式用例或 `PlanningModel` 输出冻结为 `TestPlan` |
| `ExplorationCoordinator` | 在设备、时间、决策和动作预算内驱动智能探索 |
| `freezeExploration` | 将干净探索轨迹与人工检查冻结为确定性计划 |
| `FixtureCompiler` | 核对 Profile、Case、Scenario 和 Mock 绑定 |
| `RunCoordinator` | 核对身份、获取资源、安排执行、清理、证据和报告 |
| `CaseExecutor` | 启动 App、执行唯一语义动作、采集检查点，禁止 unknown 重放 |
| `EvidenceCollector` | 保存 observation、动作事件和大文件引用 |
| `VerdictEngine` | 先委托业务 Profile，再执行通用确定性检查 |
| `ReportBuilder` | 汇总 verdict 并计算基线变化 |
| Suite runner/reporters | 设备调度、过滤、分片、有限重试和版本化报告 |
| `PlanningModel` / `ExplorationModel` | 模型端口；供应商实现留在 Product 层 |
| `TestProfile` | 业务规划、Case/Scenario 校验、检查绑定、业务判定和流量摘要端口 |

规划、探索和确定性运行共用一套 `CaseExecutor` 动作路径。仓库中没有第二 runner。模型输出必须通过 Zod 合同；Driver 仍会重新观察并核对语义定位。

代码位于 `packages/wright/src/`：

- `contracts.ts`：当前领域对象和跨层 schema。
- `intelligence.ts`：探索与冻结。
- `runtime.ts`：规划、执行、证据和报告。
- `profile.ts`：Profile 端口与无业务依赖的 Core policy。
- `verdict.ts`：通用确定性判定。
- `scenarios.ts`：通用 Scenario 和 JSON/PB Patch 合同。
- `model.ts`：模型端口。
- `locator.ts`：Locator 代数、auto-wait 和稳定 Locator 建议。
- `inspector.ts`：Inspector 命令与 VelaWright 代码生成。
- `agent.ts`：语义轨迹身份、缓存和 replay 合同。
- `authoring/`：测试 DSL、配置、runner 和 reporters。

## `@vela/device`：三端设备层

Device 拥有发现、`LocalDeviceAllocator`、独占租约和 `Driver`。Driver 公开小而稳定的端口：App 身份、启动、观察、受保护动作、可选日志/视频/WebView 和关闭。每个平台只有一个实现：

- Android：adb、Vela Helper、ARTEMIS 语义树。
- iOS：本地签名 WDA 与 XCTest。
- HarmonyOS：指定 DevEco SDK 的 HDC 与官方 UiTest。

所有目标动作绑定当前 observation。`elementId` 只是这次 observation 内的原生
节点引用，不是公开 Locator。Wright 先用 Locator 在新观察上唯一定位，再把
`observationId + elementId` 交给 Driver。Driver 会重新观察，并拒绝过期、歧义、
不可见、禁用或跨 App 的目标。网络传输失败代表结果未知，调用方不会自动重放。

代码位于 `packages/device/src/`。平台原生源码和构建脚本分别位于 `android-helper/`、`agents/android/`、`vendor/WebDriverAgent/`、`scripts/`。

## Vela Network：通用网络引擎

`network/` 是 Go 模块，负责：

- HTTP(S) MITM、HTTP/2、gRPC/PB 和 WebSocket 捕获；
- replace、overlay、JSON Patch、PB Patch；
- descriptor 加载、请求身份匹配、完整流量归档；
- TLS 拦截失败诊断和有界资源控制。

`network.ProtocolProfile` 是业务扩展端口，拥有 Header metadata、业务 rule mode、业务 Patch Guard 和请求匹配。`network/providers/bilibili/` 实现 Bilibili 协议；Network Core 源文件中没有 Bilibili endpoint、Header 或广告字段。

Product 层的 `GoTrafficProvider` 拥有 Network 子进程和 Android 代理租约，并在激活 Scene 时传入 Project 的 `profileId`。

## `@vela/profile-bilibili`：独立业务包

该包拥有：

- 广告位目录与 recipe；
- Fixture 读取、Baseline 构造和本地 bapis snapshot；
- Bilibili Patch 语义和 Network Protocol Profile；
- View、Feed 与 wise 曝光关联；
- Bilibili `TestProfile` 的规划提示、Case/Scenario 校验和业务 verdict。

Wright Core 和 Network Core 都不会硬编码这些内容。Product 的 `profiles.ts`
只注册已安装的可选 Profile，`service.ts` 只负责把扩展能力接到产品操作。

## Product 组合层

| 路径 | 内容 |
| --- | --- |
| `src/service.ts` | Desktop、CLI、MCP 的唯一应用入口 |
| `src/model.ts` | OpenAI Responses 的 `WrightModel` 适配器 |
| `src/profiles.ts` | Profile 注册和选择 |
| `src/traffic-provider.ts` | Wright `TrafficProvider` 到 Go Network 的适配 |
| `src/store.ts` | 当前 SQLite records/events 与 artifact 文件 |
| `src/network.ts` | Network 子进程生命周期和管理 API |
| `src/workbench-cli.ts` | CLI 命令 |
| `src/mcp.ts` | 15 个 MCP 产品工具 |
| `web/src/main.tsx` | Desktop 工作台 |
| `electron/` | Desktop 主进程和安全桥接 |

Desktop、CLI 和 MCP 先通过 workspace lease 找到同一个 Service owner。所有入口使用同一合同和 Store，不复制 Wright 逻辑。

## 开源能力吸收

- Android 语义树基于固定 commit 的 Google ARTEMIS（Apache-2.0）做 Vela 适配；原始文件、License、哈希和改动说明保存在 `third_party/`、`third_party/source-lock.json` 与 `agents/android/PROVENANCE.md`。
- iOS Driver 基于固定 commit 的 Appium WebDriverAgent，并保留上游 License、源码和 `vendor/WebDriverAgent/VELA_PATCHES.md` 中的安全改动说明。
- Mobilewright（Apache-2.0）的 Locator、expect、auto-wait、allocator 与 session
  原理落实在 Wright/Device 的公开边界中；代码由 Vela 自己实现。
- e2e（Apache-2.0）的 runner、reporter、replay 与 golden-tree 思路落实在
  `authoring/`、版本化报告、Agent trace 与 `conformance/` 中。
- Arbigent（Apache-2.0）的 DAG、可复用流程、replay 和停滞保护思路落实为
  `dependsOn`、`defineFlow`、语义 trace 和连续拒绝保护。
- SimUse（Apache-2.0）保留为后续 iOS provider benchmark 候选；当前唯一 iOS
  Driver 仍是已固定并加固的 WDA，不存在运行时旁路。
- MobileRun 的公开 MIT 部分用于接口比较，但关键本地 core 源链不完整，因此
  没有作为 Vela 依赖或复制来源。FSL 项目只用于产品比较，不复制实现。

Vela 自己拥有 Project/TestPlan/ExplorationTrace/RunAttempt/EvidenceBundle/TestReport 合同、三端一致的失败语义以及 Profile 边界。开源发布时可以发布通用 Product、Wright、Device 与 Network；Bilibili Profile 可作为独立包单独决定发布范围。

## 运行、证据与失败语义

一次运行依次获取设备租约、Driver、可选 Network 和可选视频，最后反向清理。清理失败会写入 `RunAttempt.cleanup`，原有 passed 会降为 inconclusive。

动作事件顺序为 `action_intent → action_completed`。Driver 明确拒绝时 blocked；派发结果不明时写 `action_failed` 和 `action_unknown`，剩余 case 不再执行。

Store 只有 1.0 的当前 records/events schema，并用 SQLite `application_id` 拒绝其他或旧 workspace；截图、UI 树、视频和完整网络流放到 `artifacts/<attempt>/`。1.0 不读取或迁移旧 workspace。
