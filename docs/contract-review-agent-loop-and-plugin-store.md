# Agent loop 与插件商店契约审阅

审阅日期：2026-12-05。本文最初是契约设计前的建议稿；**2026-12-05 主线程已按下列拍板落地，本文档已更新为决策记录**。

## 已拍板并落地的决策

### Agent loop：采用 `agent.*` 命名，已完整实现

最终契约方法（已进 `contracts/schema.json` 并生成）：`agent.create` / `agent.get` / `agent.list` / `agent.message` / `agent.step` / `agent.approve` / `agent.cancel`。MCP 映射为 `vilox_agent`。

与本稿原建议（`session.*`）的差异及理由：

- 命名用 `agent.*` 而非 `session.*`：contract、CLI（`vilox agent`）、MCP（`vilox_agent`）与实现统一演化成本最低；"会话"语义由 Session 结构体承载，方法域名叫 agent 不产生歧义。
- 不新增 `session.events`：复用 `engine.events`，事件 data 携带 `sessionId` 与 `status`（见 `agentloop.Service.put`）。
- 确认粒度：先只做单次 `once`——`agent.approve` 对一个 pending approval 批准/拒绝，无 turn/session 级授权。
- `agent.cancel` 只停 loop，不级联取消它已发起的 run；取消运行走 `run.cancel` 显式操作。
- approve 的人类闸门语义依赖部署拓扑：operator socket 是同用户 Unix socket，UI 的批准动作就是人类操作；autonomous agent 走 MCP 时 `vilox_agent` 的 `agent.approve` 在 scope 上属 `run`，是否收紧为 human-only 留待真实多宿主场景再评估。

### 插件商店：复用 `plugin.install`，不新增独立安装方法

按本稿"更小 API 面"选项落地：

- `plugin.install` params 增加 `storeId` 与 `confirm`，与 `source` 互斥（恰好一个必填，dispatch 层校验）；store 安装必须 `confirm: true`。
- store 安装实现：index 条目 → 按 pinned commit 下载 repo archive → 提取 `entry.Path` 子目录 → 进入与本地安装完全相同的 `Manager.Install` 验证管线。只有一条安装实现。
- scan gate：`scanStatus: failed` 的条目拒绝安装（`PLUGIN_SCAN_FAILED`）；`warnings` 放行，因为 operator 已 confirm。
- 新增 `plugin.store.sources`（只读）：聚合 GitLab store 与本地源（`VILOX_PLUGIN_LOCAL_SOURCE`）的索引、安装状态、更新可用性与缺失凭据，单条目类型 `PluginSourceStatus`。
- 商店 token 继续留在 Engine 进程环境（`VILOX_PLUGIN_STORE` / `GITLAB_TOKEN`）：这是 operator 级部署配置，不进 workspace `env.vars`；不做 Engine 级凭据存储（过度设计）。
- 本地源安装同样走 `storeId`：local source index 中的条目与 store 条目同一语义，store 优先、local 回退。

### 已删除的违规面

`plugin.sources` / `plugin.installLocal` 曾作为未进 contract 的裸 dispatch 分支存在，已删除；能力分别由 `plugin.store.sources` 与 `plugin.install(storeId)` 覆盖。当前 plugin 域全部方法均有 contract 背书。

## 遗留待办（未拍板/未实现）

1. 首页 UI adapter：`HomeSessionAdapter` 对接 `agent.*`（进行中，见 `desktop/src/features/home/`）。
2. `plugin.check` 无绕过缓存的强制重检参数，UI"检查中"态依赖 12h 缓存语义，是否需要 `refresh: true` 参数待评估。
3. evidence 目前为进程内 transient 存储，Engine 重启后 agent 会话中的证据引用可能失效；持久化方案待设计。
