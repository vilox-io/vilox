# T07 验证记录

## 定向检查

在 `engine/` 执行：

```text
gofmt -l ./internal/casepkg
go build ./internal/casepkg/...
go vet ./internal/casepkg/...
```

三项退出码均为 `0`。检查只覆盖新增 `casepkg` 包，不代表全仓 Engine 构建或设备验收。

## 端到端临时验证

验证使用一个临时 Go 驱动，从空临时目录生成；驱动已删除，终端输出和生成状态保留：

- 一个入口、相对 helper、JSON 数据和根级 Mock。
- 两个独立工作区的安装。
- 基线包、本地工作区、上游包的三方差异。
- 同名文件本地修改后的重装冲突。
- 两个包共享 Mock 的逐包移除。
- 动态 Mock 名和动态数据路径的 `authorConfirmation`。
- `example-cases/cases/market-example` 的清单读取、摘要和安装。

完整 JSON 位于 `work/market/t07/verify/output.json`，标准输出位于 `work/market/t07/verify/run-output.txt`，两个模拟工作区位于 `work/market/t07/verify/runtime/`。完成安装记录与共享引用修正后的回归输出位于 `work/market/t07/verify/final-regression.json` 和 `work/market/t07/verify/final-regression.txt`。

关键输出：

| 场景 | 结果 |
| --- | --- |
| 基线包摘要 | `sha256:463043a4cbf5ebee2d86dbda2ca01d5fc6716c631778a25f33fd237730bd6144` |
| 上游包摘要 | `sha256:c0b2621ec95fab38841092946bc04caf4083391fcc9f90606a08768cc8a62aac` |
| 本地净改 | `helpers/feed.ts`，`modified` |
| 上游净改 | `data/feed.json`，`modified` |
| 双方冲突 | `feed.vilox.ts`，双方均为 `modified` |
| 工作区 1 安装 | 6 个文件写入，0 冲突 |
| 工作区 2 安装 | 6 个文件写入，0 冲突 |
| 本地改 helper 后重装 | `CASE_INSTALL_CONFLICT: cases/verify-case/helpers/feed.ts` |
| 移除首个共享包 | Mock 和 scenes 保留，`kept` 命中 |
| 移除最后一个引用者 | Mock 和 scenes 删除 |
| 动态引用 | 动态 Mock 第 6 行、动态数据路径第 7 行进入 `authorConfirmations` |
| 示例包 | 清单校验、内容摘要和安装均成功 |

`case.list` 的真实 Engine API 未启动验证。安装产物已位于工作区根的 `cases/<stable-id>/`，满足当前 `ListCases` 从工作区根递归扫描 `.vilox.ts` 的路径条件，但最终 API 端到端仍待 T16 启动 Engine 后验证。
