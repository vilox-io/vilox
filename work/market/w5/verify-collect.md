# W5 Run Export 收集器统一验证

验证日期：2026-12-07。

## 修法

比较两套收集器后选择 `casepkg.Collect` 作为唯一静态收集实现。它覆盖：

- ES module `from/import`
- `require(...)`
- 相对 helper 递归
- `data.json/data.csv/asset/context.net.replay`
- `expect.visual` baseline
- 静态 Mock 与 `mocks/scenes.json`
- 工作区根边界、符号链接逃逸和动态路径确认项

`run_files.go` 删除 `collectCaseSources`、`resolveLocalImport`、`collectMockSources` 和两份正则，改为 `collectRunSources` 调 `casepkg.Collect`。归档内路径重新按工作区相对路径写入，`run.export` 的 zip 布局、run、result、bindings 和各格证据保持不变。

## 一致性验证

验证程序：[main.go](./verify-collect/main.go)

完整输出：[result.json](./verify-collect/result.json)

样例使用 `work/market/t07/example-cases`，包含入口、相对 helper、helper 引用的 JSON 数据和根级 Mock。

| 收集集合 | 文件 |
| --- | --- |
| 统一前预期 | `cases/market-example/feed.vilox.ts`、`helpers/feed.ts`、`data/feed.json`、`mocks/market-feed.mock.json` |
| 统一后实际 zip | 同上 |
| 差异 | `equal=true`，`extraSources=[]` |

实际导出 zip 路径记录在 `result.json.exportPath`，并可由 `unzip -l` 复核。

## 编译

在 `engine/` 执行：

```text
go build ./...
go vet ./...
gofmt -l internal/orchestrator/run_files.go internal/casepkg
```

前两项退出码为 `0`，`gofmt -l` 无输出。

## 文件

- `engine/internal/orchestrator/run_files.go`
- `engine/internal/casepkg/`（统一实现，未新增测试文件）
- `work/market/w5/verify-collect/main.go`
- `work/market/w5/verify-collect/result.json`

## 仍需联调

本次验证覆盖静态文件收集和真实 `ExportFileRun` 产物。未启动 Engine，未执行 Worker 用例或设备运行。
