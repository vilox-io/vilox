# W3 上游 Agent 包接入 catalog.apply

## 判据

T03 目录中的两类包都可以表现为 `kind=plugin`，不能只按 `kind` 分流。

| 类型 | 目录线索 | 包根线索 | 安装归属 |
| --- | --- | --- | --- |
| Vilox 原生插件 | T03 变体 | 根 `vilox-plugin.json` | `extensions.Manager` / T02 |
| 上游 Agent 包 | `.claude-plugin/marketplace.json` 或 `.agents/plugins/marketplace.json` 变体，host 为 `claude-code` 或 `agents` | 无根 `vilox-plugin.json`，使用 `.claude-plugin/plugin.json`、`.codex-plugin/plugin.json`、`skills/`、`commands/` 等约定 | `AgentPackageManager` / T04 |

当前 `presetCatalogSources` 中 personal 与 business-ad 都是上游包源。原生插件若后续进入 T03，只要包根有 `vilox-plugin.json` 就会继续走 T02。

## 接线

- `catalog_ops.go` 只替换 `catalog.get` 与 `catalog.apply` 两个 dispatch 目标为 W3 包装函数。
- `agentpkg_apply.go` 从 unified catalog 中找到条目，并用 `Store.Root/catalog-cache/<sourceId>/<variant.directory>` 定位 T03 checkout。
- 上游安装调用 `extensions.AgentPackageManager{Root: Store.Root}.Install`。包进入 `Store.Root/agent-packages/packages/<sourceId>/<entryId>/<revision>`。
- T04 的 `Workspace` 选项取工作区 `Root`，因此 Claude Code 投射到 `<workspace>/.claude`。
- 安装完成后把条目写入 T02 已定义的 `Workspace.Policy.extensionSelection`，保存 `Entry.Revision` 为 `InstallBaseline`，并使用工作区文档 revision 做 CAS。`catalog.check` 可直接读取该基线查新。
- `catalog.get` 对已安装的上游包调用 `CheckAgentPackageDependencies`，把 bundled CLI、外部 CLI、账号状态和 host 状态写入详情的 `dependencies`。
- 混合计划把原生条目继续交给现有 `Manager.CatalogApply`，上游条目由 W3 处理，最后按请求顺序合并计划项。

T02 没有导出 selection 写函数，因此 W3 复用其持久化结构与 CAS，但在 `api` 层写同一 `Policy.extensionSelection`。后续如要消除这处跨 owner 写路径，应由 T02 导出一个 selection 更新入口。

## 真实包验证

验证程序：`work/market/w3/verify/main.go`

真实输入：

- `work/market/t03/src-business-ad/plugins/llmwiki`
- `work/market/t03/src-business-ad/plugins/business-cli`

输出：`work/market/w3/verify/result.json`

已验证：

- `llmwiki` 0.1.1 解析出 1 个 skill、3 个 bundled CLI 和 1 个 hook。
- 首次安装内容摘要为 `cf35f94bc40fd98e1a69d7faf8a00e8138f78c2847688acd0f3e83da25615bcb`。
- 同一 revision 再安装返回同一目录和同一摘要，不发生第二份复制。
- `List` 返回 `business-cli` 与 `llmwiki` 两条 enabled 安装。
- `.claude/skills/llmwiki-query` 指向 library 中 `llmwiki/skills/llmwiki-query`。
- `.claude/commands/business-cli/mule-cleanup.md` 指向 library 中 `business-cli/commands/mule-cleanup.md`。
- 依赖报告返回 3 个 ready bundled CLI、1 个 pending-install 外部 CLI `business-cli`，账号状态为 `pending-config`。

## 阻塞与未验证

- **Upgrade 被 T04 单记录 registry 阻塞。** 同一 `sourceId/entryId` 换 revision 实测返回 `AGENT_PACKAGE_REVISION_CONFLICT`。T04 需要把 registry 改为按 revision 保存并原子切换当前活动记录，才能完成 upgrade。W3 的计划会识别 `upgrade`，但当前安装调用会被 T04 拒绝。
- **跨工作区安装受 T04 限制。** 同一 entry 已绑定另一个 workspace 时，现有实现返回 `AGENT_PACKAGE_INSTALL_SCOPE_CONFLICT`。
- **catalog.plan 尚未由 W3 改写。** 本线程只按任务接 `catalog.apply`。Studio 的真实 plan-to-apply 流程仍需确认 T02 计划对上游条目的处理，或后续把同一判据挂到 `catalog.plan`。
- **运行绑定语义未验证。** T02 把 `kind=plugin` 的工作区选择写入 RunBindings。上游 Agent 包没有 Vilox 原生可执行插件制品，后续需要确认 T08 是否应排除或单独处理这些条目。
- **混合计划不是跨子系统事务。** 原生安装和上游安装分别完成，最终计划成功前若后一步失败，前面已完成的 library 安装可能保留。Agent-only 计划在全部包安装完成后才写 selection。
- **W2 publish 协同未验证。** `publish` 项仍交给现有原生路径，W2 接入 `catalog_ops.go` 后需复测 publish 与上游 install 同计划的顺序。

## 检查

```text
cd engine
go build ./internal/api/...
go vet ./internal/api/...
```

以上命令 exit 0，`gofmt -l internal/api` 无输出。
