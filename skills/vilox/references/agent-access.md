# 外部 agent 接入

Codex、Pi 等宿主负责理解需求、阅读或修改项目代码。需要验证改动时，宿主用 MCP 或 CLI 调用 Vilox，读取运行结果和证据，再决定如何修改或交付代码。按任务需要选择已配置的接口。

## 调用方法

用 `vilox help` 或 `vilox help <资源> <动作>` 查看当前 CLI 的方法和参数。CLI 用空格分隔资源和动作，驼峰转成短横线，例如 `case.record.start` 对应 `vilox case record start`。参数可写成 `--key value` 或 `--json '{...}'`，数组与对象用 JSON。用 `vilox workspace list` 取得工作区 ID，需要工作区的方法传 `--workspace WORKSPACE_ID` 或设置 `VILOX_WORKSPACE`。

MCP 服务 `vilox` 通过 stdio 运行 `vilox mcp`。先从宿主发现当前工具与参数，再按资源调用。例如 `vilox_workspace` 的 `list` 获取工作区，`vilox_case` 的 `list` 查看用例：

```json
{"action":"list","workspaceId":"WORKSPACE_ID","params":{}}
```

同一 MCP 连接会复用最近传入的 `workspaceId`，切换工作区时显式传新值。`engine.events` 通过 CLI 或 SSE 提供事件，MCP 调用者用 `run.get` 查询运行状态。

## 模型、任务与知识

- `model.get` 读模型设置(连接列表 `connections` 和绑定 `bindings`,API key 永不
  返回,只有 `apiKeySet` 布尔);`model.set` 可更新 `provider`、`baseUrl`、`model`、
  `apiKey`、`apiKeyEnv`、`reasoning`(`none/minimal/low/medium/high/xhigh/max`)。
- `task.plan` 从文本、外部引用(`issue`,如 `PROJ-123` 或链接)或 MR 起草测试任务,`task.start --task-id` 启动
  (计划引入新用例或新 Mock 规则时要求 `confirm: true`),`task.get/list` 查看。
- `context.sources` 列出已声明的协议、代码和知识来源;`context.search` 搜索,
  `context.read --ref` 读具体引用;`context.publish` 把测试结论发布为知识条目。
- `engine.status` 读 Engine 状态;`engine.stop` 停止 Engine。
