# 外部 agent 接入

Codex、Pi 等宿主负责理解需求、阅读或修改项目代码。需要验证改动时，宿主用 MCP 或 CLI 调用 Vilox，读取运行结果和证据，再决定如何修改或交付代码。按任务需要选择已配置的接口。

Vilox 自己的首页会话是移动验证任务 loop，不是通用 coding agent；它和外部宿主共用同一套 method contract。会话中的高风险动作（安装/卸载 App、安装证书、准备设备、覆盖用例、安装或更新插件）必须先由用户确认。

业务平台能力通过插件提供。先用 `plugin.list` 查看已安装插件，用 `plugin.invoke`（或 CLI 的 `vilox <namespace> <action>`）调用声明过的 action；插件凭据由 manifest 的 `requires.env` 声明并从工作区环境变量注入，不要在每次调用时要求用户重复输入。声明 `guard: "confirm"` 的动作必须由本机操作员传 `confirm: true` 与 `expectedVersion`，MCP 调用带 `confirm: true` 会得到 `HUMAN_REQUIRED`；`plugin.install` 与 `context.publish` 只接受本机操作员，MCP 不提供。

## 调用方法

用 `vilox help` 或 `vilox help <资源> <动作>` 查看当前 CLI 的方法和参数。CLI 用空格分隔资源和动作，驼峰转成短横线，例如 `case.record.start` 对应 `vilox case record start`。参数可写成 `--key value` 或 `--json '{...}'`，数组与对象用 JSON。用 `vilox workspace list` 取得工作区 ID，需要工作区的方法传 `--workspace WORKSPACE_ID` 或设置 `VILOX_WORKSPACE`。

MCP 服务 `vilox` 通过 stdio 运行 `vilox mcp`。在支持资源的宿主中先读取 `vilox://skill` 与 `vilox://skill/testing`。从宿主发现当前工具与参数，再按资源调用。例如 `vilox_workspace` 的 `list` 获取工作区，`vilox_case` 的 `list` 查看用例：

```json
{"action":"list","workspaceId":"WORKSPACE_ID","params":{}}
```

选择工作区时，`workspaceId` 或 `application` 与 `action`、`params` 同级，只对本次调用生效。例如 `vilox_app` 的调用参数为 `{"action":"list","application":"lab","params":{"deviceId":"DEVICE_ID"}}`。审批和可重置数据授权经 Studio 或本机 CLI 完成，会话代填在 Studio 完成。MCP 的工具和动作来自契约公开映射，只投影带 MCP 映射的方法，不提供 `agent.approve`、`agent.localInput`、`workspace.setDataScope`、`plugin.install` 或 `context.publish`；发布或安装/升级可执行插件的 `catalog.apply`、带 `confirm: true` 的 `plugin.invoke`，以及修改 `workspace.update` 的 `agentDisabled` 只接受本机操作员，关闭首页 Agent 不影响显式模型断言与只读运行证据。`engine.events` 通过 CLI 或 SSE 提供事件，MCP 调用者用 `run.get` 查询运行状态，用 `run.report` 读取版本化报告。

## 模型、任务与知识

- `model.get` 返回连接列表 `connections`、绑定 `bindings` 和 `revision`。每次 `model.set`
  必传编辑开始时的 `expectedRevision`（来自 `revision`），冲突后重新读取并核对。
  新建用 `newConnection: true`，从结果取新 `connectionId`。编辑时只传变更字段。
  更换 `provider` 或 `baseUrl` 会清空凭据，须为新目标明确指定 `apiKey` 或 `apiKeyEnv`。
  单改 `model`、`reasoning` 会保留凭据。密钥仅返回 `apiKeySet` 状态。
- `model.probe` 用当前工作区已保存的连接发公开合成样例,不改设置或绑定。传
  `connectionId`(CLI `vilox model probe --workspace WORKSPACE_ID --connection-id
  CONNECTION_ID`;MCP `vilox_model` 的 `probe`,参数
  `{"connectionId":"CONNECTION_ID"}`)。返回 `generate`、`decide`、`vision` 三个
  角色的 `status` 和逐项 `checks`;`generate`、`decide` 各验证结构化 JSON,
  `vision` 验证 `image_input`、`image_text`、`region_grounding`,三项全部 verified
  才算 vision verified。`verified` 只表示本次合成样例得到预期结果;`unverified`
  包括请求失败、超时或回答不符;`unavailable` 表示协议不支持该角色。检查项带
  `durationMs`,并随网关记录带 `errorCode`、`httpStatus`、`inputTokens`、
  `outputTokens`,探测调用计入 `model.call` 用量。
- `task.plan` 接受 `text`、`issue`、`mr` 文本输入起草测试任务；`issue`/`mr` 当前只是文本输入，不会读取需求单或 MR，`task.start --task-id` 启动
  (计划引入新用例或新 Mock 规则时要求 `confirm: true`),`task.get/list` 查看。按 `pointId` 提交 `confirmations`，为缺少依据或依据为 user 的新点填写 `expected`，将每个 suggested 检查恰好一次列入 `acceptedChecks` 或 `rejectedChecks`。
- `context.sources` 列出已声明的协议、代码和知识来源;`context.search` 搜索,
  `context.read --ref` 读具体引用;`context.publish` 把测试结论发布为知识条目（只接受本机操作员，需 `confirm: true`，MCP 不提供）。
- `engine.status` 读 Engine 状态;`engine.stop` 停止 Engine。
