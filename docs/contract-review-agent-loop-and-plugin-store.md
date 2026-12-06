# Agent loop 与插件商店契约审阅

审阅日期：2026-12-05。审阅对象：`contracts/generated/operations.md`、`contracts/schema.json`、`engine/internal/task/task.go`、`engine/internal/extensions/store.go`、`engine/internal/api/plugins.go`。本文只给主线程决策建议，不修改 schema 或生成物。

## 现状

- 已有 `task.plan` / `task.start` / `task.get` / `task.list`，但 `task.plan` 是一次性测试计划，`task.start` 直接创建运行；没有可恢复的多轮首页会话状态。
- 已有 `model.get` / `model.set` 和 `engine.events`，但没有把模型轮次、工具调用、待确认动作和证据串起来的会话契约。
- 已有 `plugin.store.list`、`plugin.check`、`plugin.update`，但 `plugin.install` 只接受本地目录或包路径；没有从商店条目直接安装的契约。
- 商店索引从 Engine 进程环境读取 `VILOX_PLUGIN_STORE` / `GITLAB_TOKEN`；插件运行凭据来自工作区 `env.vars` 并通过 `requires.env` 注入。两者当前不是同一套凭据边界。

## 建议新增的 agent loop 方法

| 方法 | 用途 | 读写 | 工作区 | 高风险 |
| --- | --- | --- | --- | --- |
| `session.create` | 创建持久首页任务会话，绑定工作区、可选 App/设备和模型；返回 `sessionId` 与初始状态。 | 写 | 必需 | 否 |
| `session.send` | 追加一轮用户消息并启动或继续 loop；返回 `turnId`/状态，进度走 `engine.events`。loop 不直接执行未确认的高风险动作。 | 写 | 必需 | 条件式 |
| `session.get` | 读取消息、当前计划、工具调用、待确认动作、`runId` 和证据路径；供网页刷新和外部宿主恢复。 | 读 | 必需 | 否 |
| `session.list` | 列出当前工作区的会话摘要。 | 读 | 必需 | 否 |
| `session.approve` | 对 loop 提出的一个待确认动作批准或拒绝；参数含 `approvalId`、`decision`、可选 `scope`。必须由人类触发。 | 写 | 必需 | 是，作为高风险动作的授权闸门 |
| `session.cancel` | 停止 loop；可选是否同时取消它发起的运行。 | 写 | 必需 | 否 |

不建议新增 `session.events`：复用 `engine.events`，在事件里补 `sessionId`、`turnId`、`toolCallId` 和 `approvalId` 即可。`task.plan` / `task.start` 继续作为 loop 内的测试计划与派发原语，不复制成第二套执行器。

MCP 映射建议：新增 `vilox_session`，或把 session actions 挂到现有 `vilox_task`；不要同时维护两套入口。`session.approve` 必须保留人类确认语义，不能让 autonomous agent 自己批准自己。

## 建议新增或调整的插件商店方法

| 方法 | 用途 | 读写 | 工作区 | 高风险 |
| --- | --- | --- | --- | --- |
| `plugin.store.install` | 按商店条目的 `pluginId`、`version`/`ref` 下载、校验 manifest 与扫描结果，再进入不可变版本目录；必须要求 `confirm: true`。 | 写 | 可选 | 是 |
| `plugin.store.source.get` | 读取当前插件源 URL、ref、认证变量名和是否已配置，不返回 token。 | 读 | 可选 | 否 |
| `plugin.store.source.set` | 设置插件源 URL/ref/认证变量名；不接收原始 token。 | 写 | 可选 | 是，属于安全敏感配置 |

如果主线程希望保持更小的 API 面，也可以让 `plugin.install` 增加与 `source` 互斥的 `storeId`/`version` 参数，由同一套安装实现复用，不必新增 `plugin.store.install`；但不能同时保留两条独立安装实现。

## 待主线程拍板

1. 商店 token 是继续留在 Engine 进程环境（`VILOX_PLUGIN_STORE` / `GITLAB_TOKEN`），还是新增 Engine 级凭据存储；不能直接塞进工作区 `env.vars`，因为当前 `VILOX_` 前缀被保留。
2. 首页会话的确认粒度：一次确认只放行一个动作，还是允许 `once` / `turn` / `session` 三档；建议先只做 `once`。
3. `session.cancel` 是否默认取消 loop 发起的运行；建议默认只停 loop，取消运行需显式参数。
