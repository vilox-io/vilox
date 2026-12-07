# T08 运行绑定验证

## 定向检查

在 `engine/` 执行：

```sh
go build ./internal/orchestrator/... ./internal/rundir/...
go vet ./internal/orchestrator/... ./internal/rundir/...
```

两项退出码均为 `0`。

## 临时验证

`work/market/t08/verify/main.go` 使用临时状态根、临时工作区、已安装 CLI 插件、Case 包、固定资源挂载和一份 run 目录。完整输出在 `work/market/t08/verify/output.txt`。当前运行产物位于 `work/market/t08/verify/run-701509414/`。

验证结果：

| 场景 | 证据 |
| --- | --- |
| 三类绑定完整解析 | `plugins`、`resources`、`cases` 均非空，资源含 `resolvedRevision=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa` |
| 快照写读 | `writeReadEqual=true` |
| 按 runId 解析原绑定 | `replayMissing=[]` |
| 制品移除后报告缺失修订 | `missingAfterRemove=["plugin:binding-plugin@1.0.0"]` |
| 启动前缺插件依赖失败 | `RUN_BINDING_PLUGIN_NOT_SELECTED: missing-plugin` |
| 失败不创建 run 目录 | `runDirectoryCreated=false` |
| 导出携带绑定 | zip 内存在 `bindings.json`，`exportContainsBindings=true` |
| 导入后可读原绑定 | `importBindingsEqual=true` |

`run.import` 的封闭响应契约未改，导入后从 `imported/<runId前缀>/bindings.json` 读取并解码。

## 未覆盖

- 真实 Worker、真实设备队列和真实 Engine 生命周期未启动。
- 当前 `extensions.RunDeclared` 忽略调用方传入版本，内部始终租用 registry 活动版本。T08 在设备占用前拒绝绑定版本与活动版本不一致，但精确旧版执行仍需 `extensions` 提供按版本租用与执行 API。
- `PluginOperation.resourceInputs` 没有运行时注入协议。声明资源输入的调用在绑定存在时明确返回 `PLUGIN_RESOURCE_INPUT_INJECTION_UNAVAILABLE`，未猜测插件 stdin 格式。
- 历史复跑只校验插件版本、当前资源挂载和 Case 选择。资源 Git 对象在当前挂载之外是否仍可从远端读取，资源层没有精确修订可用性查询。
