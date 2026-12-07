# W10d 安装进度事件请求

Studio 已按下面的形状监听 `catalog.apply` 安装 Go 插件期间的事件。事件复用 `engine.events` SSE 通道。

```json
{
  "seq": "123",
  "workspaceId": "workspace-id",
  "kind": "catalog.install.progress",
  "subjectId": "plugin-entry-id",
  "data": {
    "type": "catalog.install.progress",
    "workspaceId": "workspace-id",
    "entryId": "plugin-entry-id",
    "phase": "compile",
    "detail": "go build -mod=vendor -o ... ."
  },
  "at": "2026-12-07T12:00:00Z"
}
```

## 字段约束

| 字段 | 要求 |
| --- | --- |
| `kind` | 固定为 `catalog.install.progress` |
| `subjectId` | 与 `data.entryId` 相同 |
| `data.type` | 固定为 `catalog.install.progress` |
| `data.workspaceId` | 与当前 `catalog.apply` 请求的工作区相同 |
| `data.entryId` | 与 `CatalogEntryRef.entryId` 相同 |
| `data.phase` | `compile` 或 `install` |
| `data.detail` | 当前阶段可展示给用户的命令或状态说明 |

## 时序

1. 缓存未命中并开始编译时发送 `phase=compile`。
2. 编译完成并把产物交给现有 Install 流程时发送 `phase=install`。
3. 缓存命中并直接进入 Install 流程时发送 `phase=install`。
4. 非 Go 插件、普通技能包和失败事件不需要发送 `catalog.install.progress`。

事件写入 `contracts/*.schema.json`、generated 协议和 Engine event union 的工作属于 W10b/契约 owner。本线程没有修改 contracts 或 engine。
