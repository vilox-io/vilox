# W10b 契约请求

## 目标

`kind=resource` 的更新检测以 `resources/<id>.json` 的 `version` 为准。commit 或描述符内容摘要只作为已安装制品和来源修订，不再单独触发“可更新”。

## 字段

| 位置 | 字段 | 类型 | 要求 |
| --- | --- | --- | --- |
| `CatalogEntryDetail` | `version` | `string` | `kind=resource` 时必填，使用 semver，值来自 `resources/<id>.json` 的 `version` |
| `CatalogEntryRef` | `version` | `string` | 资源工作区基线和资源 check 结果中带已安装版本；`kind=resource` 时参与 check，不参与条目身份 |
| `catalog.check` 返回项 | `currentVersion` | `string` | 可选；命中资源条目时返回来源当前版本，便于 Studio 直接展示版本变化 |

`kind` 继续使用现有枚举 `plugin | resource | case`。vilox 原生 Go 插件使用 `plugin`，目录形状由 catalog 扫描适配区分。

## check 语义

集成侧调用 `extensions.Catalog.CheckVersioned(baseline, installedVersion)`。`installedVersion` 取工作区选择的 `WorkspaceEntry.Entry.Version`。没有工作区基线、需要检查全部目录时，使用当前条目自身的 `Version`。

对 `kind=resource`：

- 已安装版本缺失或目录当前版本缺失时返回 `unreadable`。
- 版本相同返回 `current`，即使 commit 或描述符内容摘要变化。
- 版本不同返回 `update`。
- 条目移除、来源不可达等既有状态保持 `removed`、`unreadable`。

`plugin` 和 `case` 继续使用现有 commit/内容摘要比较。

## 集成接线

1. `engine/internal/extensions/gitlabsource.go` 的 `readGitLabCatalog` 在现有 `switch` 前调用 W10b 适配入口：

```go
if entries, handled, err := ReadViloxSourceCatalog(root, sourceID, kind); handled {
	return entries, err
}
```

2. `engine/internal/api/catalog.go` 的 `catalogCheck` 在构造工作区基线时同时读取 `entry.Entry.Version`，并调用 `Catalog.CheckVersioned`。该文件当前由 T03 持有，W10b 未越界修改。

3. `catalog.check` 返回资源项时，将基线版本写入 `entry.version`，将来源当前版本写入 `currentVersion`。如果契约侧暂不增加 `currentVersion`，至少在 `reason` 中保留旧、新版本。

## 已确认的源格式差异

当前 `cm-mobile/vilox-assets` 的 `resources/hello-asset.json` 是：

```json
{
  "id": "hello-asset",
  "kind": "mock-rules",
  "name": "Hello Asset",
  "version": "0.1.0",
  "description": "Smoke-test asset for the vilox-assets catalog source",
  "content": {
    "rules": []
  }
}
```

它没有 T06 旧格式要求的 `repository` 和 `defaultVersionPolicy`。W10b 的 catalog 扫描适配支持该格式，但 `engine/internal/resources.RemoteCatalog` 仍是旧格式读取器，集成时必须决定资源挂载如何读取 `content`；这不在 W10b 文件边界内。
