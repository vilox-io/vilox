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

- 首页会话或外部宿主需要移动验证时，每次 MCP 调用显式传入所需的工作区和应用。先用 `workspace.list`、`device.list` 和 `plugin.list` 确认上下文，再选择 `task.plan`、`run.start`、`case.*`、`capture.*` 等具体方法。
- 添加扩展源前可用 `catalog.source.preview` 检查提交、条目和问题。插件能力通过 `plugin.invoke`（或 CLI 的 `vilox <namespace> <action>`）调用；插件声明了 `requires.env` 时，凭据从工作区环境变量注入，不要要求用户在每次调用时重复输入。
- 安装/卸载 App、安装证书、准备设备、覆盖用例、安装/更新/启用插件等高风险动作，先给用户看计划并等待明确确认。不要自动执行未确认的动作。
- 开发主循环归 Codex/Pi；Vilox 只提供设备、用例、网络、运行和证据能力。

## 任务入口

- **开发自测或接入宿主**：外部 agent 负责项目代码，通过 Vilox 查看用例、运行回归并取回证据。接口选择、工作区参数和任务方法见[外部 agent 接入](references/agent-access.md)。
- **测试与回归**：从需求确定断言，编写、录制或选择用例，按运行结果定位失败。宿主代写用例时，按[用例与运行](references/testing.md)里的可执行循环走查 `case.list → case.save → case.check → run.preflight → run.start → run.diagnose/triage → run.rerun`，每步都有明确入参和返回。
- **设备与 App**：连接或准备目标设备，观察界面、执行操作或管理安装包时，见[设备与 App](references/devices.md)。
- **网络验证**：配置系统代理和证书、检查流量或设置 Mock 时，见[Mock 与抓包](references/network.md)。

汇报设备运行时给出实际 `runId`、状态和证据路径，失败时指出对应步骤。分别说明静态检查、构建、安装、设备执行和业务验收的结果。设备或权限阻塞时，说明缺少的条件。
