---
name: vilox
description: 使用 Vilox 执行 Android、iOS、HarmonyOS 的移动研发验证任务，或让 Codex、Pi 等外部 agent 通过 MCP 或 CLI 验证移动 App 改动并读取运行证据。
---

# Vilox

按当前任务查阅对应说明。普通咨询、架构讨论和静态审查按用户要求从已有资料作答。需要设备时，先核对工作区、目标 App 和 `device.list` 返回的确切设备 ID。

## 产品边界

- Vilox 首页会话是移动验证任务执行 loop：理解目标、选择工作区/设备、调用 Vilox 方法、观察结果并在需要时停下。它不是通用 coding agent，不负责大改仓库代码或 MR 编排。
- Codex、Pi 等外部 agent 负责项目代码；需要验证时，通过 `vilox` MCP 或 CLI 调用同一套能力。
- 业务平台能力（需求管理、知识库、CI、代码托管等）通过插件提供；本 skill 只负责发现和路由，不内嵌这些平台的实现或凭据。
- 插件市场当前是目录源、安装/更新检测和凭据注入，不是完整商城。

## 路由与确认

- 用 `workspace.list`、`device.list` 确认目标。需要业务插件时，在对应工作区用 `plugin.list` 查看。每次 MCP 调用都传入该方法所需的工作区或应用选择。
- 添加扩展源前可用 `catalog.source.preview` 检查提交、条目和问题。插件能力通过 `plugin.invoke`（或 CLI 的 `vilox <namespace> <action>`）调用；插件声明了 `requires.env` 时，凭据从工作区环境变量注入，不要要求用户在每次调用时重复输入。
- 安装/卸载 App、安装证书、准备设备、覆盖用例、安装/更新/启用插件等高风险动作，先给用户看计划并等待明确确认。不要自动执行未确认的动作。
- `plugin.install`、`context.publish`、带 `confirm: true` 的 `plugin.invoke`、发布或安装/升级可执行插件的 `catalog.apply`，以及修改 `workspace.update` 的 `agentDisabled`，只接受本机操作员通过 Studio 或本机 CLI 执行，MCP 调用返回 `HUMAN_REQUIRED`；`guard: confirm` 的动作还必须由操作员传 `expectedVersion`。MCP 只投影带公开 MCP 映射的方法和动作。
- 开发主循环归 Codex/Pi；Vilox 只提供设备、用例、网络、运行和证据能力。

## 空环境首跑

`workspace.list` 为空时，按用户目标创建应用工作区，或在已授权的模拟器上安装 Lab 示例。Android 示例使用 MCP `vilox_workspace` 的 `install-lab` 动作，参数 `{"platforms":["android"]}`。CLI 用 `vilox lab install --json '{"platforms":["android"]}'`。用返回的 `workspace.workspaceId` 指定后续操作。

在 Lab 工作区完成以下步骤。

1. 核对 `platform`、`kind=simulator`、占用信息和准确的 `deviceId`。授权后为 `needsPrepare` 的设备执行 `device.prepare`，确认 `ok=true` 并重查设备就绪状态。
2. 读取 `cases/first-run.vilox.ts` 并运行示例以准备 Lab 应用。用 `device.observe` 的 `projection: "tree"` 确认实际标识和文案。
3. 按用户需求编写独立用例。调用 `case.save`（新文件传 `createOnly: true`）、`case.check`、`run.preflight`。预检返回的 `confirmation` 随启动请求交回；只运行 `ready` 子集时按选中的 `caseId` 与 `deviceId` 过滤 `confirmation.cells`，并保持同一工作区、输入和配对。
4. 用 `run.start` 单格调试。CLI 加 `--wait`，MCP 查询 `run.get`。确定性用例用 `case.qualify` 整文件验证两次。使用视觉判断的用例走普通运行。
5. 失败时使用 `run.diagnose` 和 `run.triage` 读取证据，修正后只复验受影响格。已结束运行可用 `run.get` 的 `includeComparisons: true` 读取逐格比较分段，`run.report` 返回版本化报告 JSON（独立 JUnit 示例见 `sdk/plugin/examples/junit`）。

## 任务入口

- **开发自测或接入宿主**：外部 agent 负责项目代码，通过 Vilox 查看用例、运行回归并取回证据。接口选择、工作区参数和任务方法见[外部 agent 接入](references/agent-access.md)。
- **测试与回归**：从需求确定断言，编写、录制或选择用例，按运行结果定位失败。宿主代写用例时，按[用例与运行](references/testing.md)里的可执行循环走查 `case.list → case.save → case.check → run.preflight → run.start → run.diagnose/triage → run.rerun`，每步都有明确入参和返回。
- **设备与 App**：连接或准备目标设备，观察界面、执行操作或管理安装包时，见[设备与 App](references/devices.md)。
- **网络验证**：配置系统代理和证书、检查流量或设置 Mock 时，见[Mock 与抓包](references/network.md)。

汇报设备运行时给出实际 `runId`、状态和证据路径，失败时指出对应步骤。分别说明静态检查、构建、安装、设备执行和业务验收的结果。设备或权限阻塞时，说明缺少的条件。
