# W5 Studio 运行绑定与真实市场模式验证

验证日期：2026-12-07。

## RunBindingsDrawer 挂载

`studio/src/features/Runs.tsx` 的失败结果详情在 `failedStep > 0` 时显示“查看当时绑定”按钮。按钮挂载 `RunBindingsDrawer`，传入当前 `workspace` 和 `runId`。

`RunBindingsDrawer` 的真实模式读取：

```text
runs/<runId>/bindings.json
```

切换 run、case 或设备时关闭旧 drawer，下一次打开重新读取对应 run 的快照。mock 模式继续返回 T12 样例。

## 模式与字段对齐

以下三处统一读取 `VITE_VILOX_MARKET_MODE`：

- `studio/src/features/cases/market-data.ts`
- `studio/src/features/plugins/market.ts`
- `studio/src/features/resources/api.ts`

未设置或非 `real` 时使用 mock，`real` 时调用 Engine。

| Engine `CatalogEntryDetail` | Studio 字段 |
| --- | --- |
| `sourceId/kind/entryId/revision/displayName/version` | `CatalogEntryRef` |
| `description/author` | 条目详情 |
| `components[].type/name/path` | 组件和文件列表 |
| `variants[].host/path` | host、manifest、目录 |
| `requires[].entry` | 安装依赖 |
| `metadata.apps/platforms/environments/updateSummary` | 详情元数据 |
| `dependencies[].kind/name/hint` | CLI 与账号状态 |

`catalog.get` 在缓存缺失时按 identity 和 revision 拉取详情。资源条目把原始 `sourceId` 保存在 `ResourceView.entry`，挂载计划不再把真实源错误写成 mock 的 `team-resources`。

## 验证

在 `studio/` 执行：

```text
npm run -s check
npm run -s build
VITE_VILOX_MARKET_MODE=real npm run -s build
```

三条命令退出码均为 `0`。普通 build 与 real build 只有现有 bundle 体积和 `lucide-react` directive 警告。

## 文件

- `studio/src/features/Runs.tsx`
- `studio/src/features/cases/RunBindingsDrawer.tsx`
- `studio/src/features/cases/market-data.ts`
- `studio/src/features/plugins/api.ts`
- `studio/src/features/plugins/market.ts`
- `studio/src/features/resources/api.ts`

## 仍需联调

- `catalog.plan` 尚未按 W3 同一 Agent 包判据分流，Studio 对上游 Agent 包的先 plan 后 apply 流程仍需 API owner 接线。
- `catalog.list` 没有返回完整 source 配置。发布页的 repository、branch、manifestPath 仍来自 `PUBLISH_SOURCES` 样例，不能从现有 catalog 契约可靠推导。
- Engine 未启动，因此未做真实 `runs/<runId>/bindings.json` 页面视觉验收，也未做 mock/real 的浏览器交互回归。
