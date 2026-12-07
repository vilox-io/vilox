# W10d 集成缺口

## 本地插件目录发布

当前 publish 流程没有“读取本地插件源码目录并作为发布输入”的 Engine 方法。`catalog.plan` 的 plugin publish 由 `engine/internal/api/publish_ops.go` 从 catalog 缓存中的已发布条目读取目录，`CatalogPlan` 请求也没有本地目录或文件列表字段。

本线程已经恢复插件类型，按 `catalog.sources[].publishes` 选择目标源，并在 Engine 返回的真实 `PublishPreview.files` 中检查 `plugins/<entry-id>/vendor/modules.txt`。缺失时向导显示「缺少 vendor/，请先运行 go mod vendor」并禁用提交。

还需要一项集成，才能支持发布尚未进入 catalog 的本地插件源码目录：

- 建议 T05 在 publish 能力中增加 workspace plugin 输入，复用 `publish.PluginDirectoryInput`，并从 workspace 中读取明确的插件目录。
- 建议 T01 为 `catalog.plan` 增加本地发布源参数及文件清单结果，避免 Studio 只验证浏览器选中的目录而 Engine 发布另一份 catalog 缓存。
- 建议 W10b/T16 接线并关闭本缺口。

## 发布前试编

当前 publish 流程只生成 GitLab 发布计划和预览，没有本地 `go build ./...` 试编入口，也没有可复用的通用 workspace 命令方法。本线程没有发明第二套 build 机制。

建议 T05 在 workspace plugin publish 输入落地时增加显式试编阶段，使用 `GOFLAGS=-mod=vendor go build ./...`，失败时返回编译错误并阻止计划进入提交。具体方法名和契约由 T01/W10b 决定。

## 安装按钮阶段文字

安装按钮、市场卡片和安装状态位于 `studio/src/features/Plugins.tsx`，该文件不在 W10d 可写边界内。W10d 的 `studio/src/features/plugins/api.ts` 已复用 `bridge.subscribe` 监听事件，并在事件期间显示「编译中…」「安装中…」提示。

如需把提示同时写进当前安装按钮，需要 T13/集成线程在 `Plugins.tsx` 中接收 `installMarketPackage` 的 phase callback，或渲染 `features/plugins/` 导出的进度组件。当前 W10d 没有越界修改该文件。
