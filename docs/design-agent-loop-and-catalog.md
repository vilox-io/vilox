# Agent loop 与插件目录契约决策

本文记录 2026-12-05 的 agent loop 与插件目录契约设计决策。下列决策已在当前实现中落地。

## 已落地的决策

### Agent loop：采用 `agent.*` 命名，已完整实现

当前方法和 MCP 映射见[操作目录](../contracts/generated/operations.md)。`vilox_agent` 提供会话管理、探索、草稿和证据读取。操作员通过 Studio 或本机 CLI 审批，通过 Studio 填写会话所需的本机输入。

若同一页有多个受保护输入框，调用方可以在固定设备和应用的 `liveOnly` 会话中声明字段用途。例如，任务为“填写账号和密码”时，可在 `agent.create` 中提供以下参数片段。

```json
{
  "localInputFields": {
    "account-field": "账号",
    "secret-field": "密码"
  }
}
```

键是本机可定位的稳定控件 ID。字段名须来自脱敏后的任务原文，每个名称只对应一个控件。声明映射后，决策模型用 `localInputLabel` 请求字段，本机只在当前画面中查找同名且唯一的可输入控件。若滚动后原字段已离开屏幕，应先让它重新可见。调用方核对 `pending.data.localInput` 的字段名、观察 ID 和节点编号，再用 `agent.localInput` 提交本机值。无法唯一定位时需操作者确认，字段顺序不能证明目标身份。

在平台无法区分普通编辑框和密码框时，测试作者可以给已命名的非秘密测试字段提供 `agent.localInput.expectedText`。它表示本次输入完成后整个字段的预期文本。例如验证输入长度上限时，先填入达到上限的文本，再追加一个字符，两次分别与作者给出的预期全文比较。比较使用本次操作紧随的界面树，保留 `localInputCallId` 及 `localTextCheck` 结果。只有 `matched` 表示全文相等。`mismatched` 表示实际文本不同，`unavailable` 表示证据不足。密码等敏感数据不得使用此选项。

与本稿原建议（`session.*`）的差异及理由：

- 命名用 `agent.*` 而非 `session.*`：contract、CLI（`vilox agent`）、MCP（`vilox_agent`）与实现统一演化成本最低；"会话"语义由 Session 结构体承载，方法域名叫 agent 不产生歧义。
- 不新增 `session.events`：复用 `engine.events`，事件 data 携带 `sessionId` 与 `status`（见 `agentloop.Service.put`）。
- 确认粒度：高风险写入先对单次操作授权；只读观察不逐次审批。`agent.approve` 必须带上 `sessionId`、当前 `approvalId` 和布尔值 `approved`。同意插件操作时，Engine 按确认时的插件版本和参数执行。
- `agent.cancel` 只停 loop，不级联取消它已发起的 run；取消运行走 `run.cancel` 显式操作。
- `agent.approve` 要求本机操作员身份。MCP 不暴露审批和代填入口。等待批准时核对当前请求，已消费或已失效的批准不能再次使用。

本机调用方可在某个已命名字段的最后一次 `agent.localInput` 中传入 `finalForField: true`。只有动作成功，Engine 才会在当前用户轮次内停止为该字段请求输入。其他字段和下一轮任务仍可正常填写。这个标记只说明本轮输入已用完，提交结果仍需依据新观察核验。

### 插件市场：catalog 接管浏览、安装与更新

2026-12-07 最终落地：

- 插件、用例与资源统一由 `catalog.list` 浏览，由 `catalog.plan` / `catalog.apply` 安装或升级，由 `catalog.check` 检查工作区基线对应的更新。
- `plugin.install` 只接受本地目录或包路径 `source`，继续进入 `Manager.Install` 的验证与不可变版本目录管线。
- 已安装插件的运行时能力由 `plugin.list`、`plugin.invoke`、`plugin.enable`、`plugin.remove` 和 `plugin.settings.*` 提供。
- 老 GitLab 插件商店的 RPC、下载/更新检查实现、专属契约类型，以及仅服务于它的 `InstalledPlugin.upstream` 来源追踪字段已一并删除。更新检查统一由 `catalog.check` 基于工作区安装基线完成。

### 已删除的违规面

旧插件商店的浏览、源聚合、更新检查与升级 RPC 均已删除；当前 plugin 域保留的方法全部有 contract 背书。

## 会话和证据

Studio 的 `HomeSessionAdapter` 对接 `agent.*`。探索中的截图、界面树和 DOM 快照由 `PutDurable` 保存。读取时向 `agent.evidence` 提供工作区、会话和证据 ID，Engine 核对会话引用和工作区归属。
