# W11b 契约请求

当前没有必须修改 `contracts/*.schema.json` 或生成物的缺口。

`resources.Reference.Content` 是 Engine 内部类型，可选内嵌内容已经能表达 `vilox-assets/<id>/asset.json` 的 `content` 字段。现有 `ResourceBinding.versionPolicy` 仍要求调用方提供策略，现有枚举包含 `fixed`；内嵌型挂载会在 `resources.Manager.Mount` 中忽略传入策略并写回 `fixed`。

内嵌型 `ResourceBinding.resolvedRevision` 使用 content 的 `sha256:<64 hex>` 摘要。该字段现有 schema 只要求非空字符串，足以承载固定内容修订，不需要增加新字段。
