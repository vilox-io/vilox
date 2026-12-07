# W11a 契约请求

当前 `contracts/schema.json` 的 `catalog.plan` 参数已包含 `publishLocalPath`，字段定义为 optional absolute path，生成协议 schema 中也已出现该字段。W11a 不需要追加契约字段。

集成时 `engine/internal/api/catalog_ops.go` 的 `catalog.plan` 与 `catalog.apply` 调用改传 `r.Params`：

```go
s.catalogPublishInput(ctx, requested, r.Params)
```

`publishLocalPath` 从请求参数读取，作用于 `entry.sourceId` 为空且 `action=publish` 的 workspace-local 插件项。
