# W5 Agent Package 多版本与跨工作区验证

验证日期：2026-12-07。

## 修法

`AgentPackageManager` 的 `installed.json` 顶层 key 仍是 `sourceId/entryId`，记录内新增 `versions`。每个 revision 独立保存内容摘要、文件清单和 `workspaces` 映射，映射值是该工作区使用的 Claude 投射根。

- 同一 revision 装到第二个工作区时复用同一个共享制品目录，只增加工作区引用。
- upgrade 先创建新 revision 和投射链接，再删除当前工作区对旧 revision 的引用。
- 旧 revision 仍有其他工作区引用时保留，最后一个引用切换后才删除制品目录。
- 旧格式单 revision `installed.json` 在读取时迁移到 `versions`。
- 切换链接前核对现有 symlink 确实指向旧包；失败时重建旧链接并删除未提交的新目录。

## 编译

在 `engine/` 执行：

```text
go build ./...
go vet ./...
gofmt -l internal/extensions/agentpkg.go internal/extensions/agentpkg_claude.go internal/extensions/agentpkg_dependencies.go
```

前两项退出码为 `0`，`gofmt -l` 无输出。

## 真实包验证

验证程序：[main.go](./verify-agentpkg/main.go)

完整输出：[result.json](./verify-agentpkg/result.json)

使用真实输入：

- `work/market/t03/src-business-ad/plugins/llmwiki`
- `work/market/t03/src-business-ad/plugins/business-cli`
- W3 留下的旧格式 registry：`work/market/w3/verify/run-657868601/library/agent-packages/installed.json`

| 场景 | llmwiki | business-cli |
| --- | --- | --- |
| 同 revision 装到两个工作区 | `sharedDirectory=true` | `sharedDirectory=true` |
| 第一个工作区升级，第二个仍使用旧 revision | `oldKeptWhileUsed=true` | `oldKeptWhileUsed=true` |
| 中间 registry 同时存在两个 revision | 是 | 是 |
| 第二个工作区也升级后清理旧 revision | `oldRemovedAtEnd=true` | `oldRemovedAtEnd=true` |
| 最终 `List` 记录 | 2 个工作区引用 | 2 个工作区引用 |

中间 registry 中，`llmwiki` 的两个 revision 分别引用 workspace A 和 workspace B。两个工作区都升级到 `66af1893...afdfc` 后，最终 registry 只保留该 revision，四个安装视图对应两个包乘两个工作区。

旧格式 registry 的 `List` 同时解析出 `llmwiki` 和 `business-cli`，revision 均为 `66af1893...afdfb`，说明迁移兼容现有安装。

## 文件

- `engine/internal/extensions/agentpkg.go`
- `engine/internal/extensions/agentpkg_claude.go`
- `work/market/w5/verify-agentpkg/main.go`
- `work/market/w5/verify-agentpkg/result.json`

## 仍需联调

- `catalog.plan` 对上游 Agent 包仍走 W3 未改写的 T02 原生规划入口。T04 的 `Install` 已支持 upgrade，但 Studio 先 plan 后 apply 的 Agent 包安装路径仍需要 API owner 把同一判据接到 `catalog.plan`。
- `catalog.get` 的 API 适配层目前用 source/entry 从 `List` 取第一条安装。当两个工作区有意选择不同 revision 时，registry 能正确保留两份引用，但 API owner 需要把 workspace 传给查询，避免详情取到另一工作区的 revision。

本次未启动 Engine，未做设备验收。
