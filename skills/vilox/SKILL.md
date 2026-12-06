---
name: vilox
description: 使用 Vilox 规划和执行 Android、iOS、HarmonyOS 的设备测试，或让 Codex、Pi 等外部 agent 通过 MCP 或 CLI 验证移动 App 改动并读取运行证据。
---

# Vilox

按当前任务查阅对应说明。普通咨询、架构讨论和静态审查按用户要求从已有资料作答。需要设备时，先核对工作区、目标 App 和 `device.list` 返回的确切设备 ID。

- **开发自测或接入宿主**：外部 agent 负责项目代码，通过 Vilox 查看用例、运行回归并取回证据。接口选择、工作区参数和任务方法见[外部 agent 接入](references/agent-access.md)。
- **测试与回归**：从需求确定断言，编写、录制或选择用例，按运行结果定位失败。见[用例与运行](references/testing.md)。
- **设备与 App**：连接或准备目标设备，观察界面、执行操作或管理安装包时，见[设备与 App](references/devices.md)。
- **网络验证**：配置系统代理和证书、检查流量或设置 Mock 时，见[Mock 与抓包](references/network.md)。

汇报设备运行时给出实际 `runId`、状态和证据路径，失败时指出对应步骤。分别说明静态检查、构建、安装、设备执行和业务验收的结果。设备或权限阻塞时，说明缺少的条件。
