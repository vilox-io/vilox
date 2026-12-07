# Vilox 市场施工 · 线程分工与文件边界（唯一真相来源）

施工区：`/Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/vilox-market`，分支 `feature/market`，基线 `main@3ced26b3`。
所有线程在同一个 checkout 写代码，**只许写自己名下的文件**。越界改动会被集成验收打回返工。
主仓 `/vilox` 任何线程都不许碰（另一个对话在验证）。gradair 专线在 `/vilox-gradair` 工作树，不进本 checkout。

## 通用纪律

- 不 commit、不启停 Engine、不碰设备、不新增测试文件、不写 inline 注释、不加 retry/fallback/防御性兜底。
- 开工第一件事：报告实际 cwd，读仓库根 `AGENTS.md`，再读本卡。
- 全树 `go build`/`npm run check` 可能看到别的线程的半成品。能跑定向检查就跑定向的（`go build ./internal/extensions/...` 这类），跑不了就在回报里写「未验证，待集成」。
- 改 `contracts/*.schema.json` 只有 T01 能做；其他线程需要的契约字段，在回报里提需求，不许自己改。
- 遇到方案没覆盖的问题，停下回报，不扩大范围。

## 文件边界表

| 线程 | 可写 | 只读参考 |
| --- | --- | --- |
| T01 契约 | `contracts/*.schema.json`、`contracts/schema.py`、`contracts/generate.py`、`contracts/generated/`、`engine/internal/contracts/`、`engine/internal/extensions/manifest.go`、`work/market/t01/` | 其余全部 |
| T02 工作区安装 | `engine/internal/extensions/manager.go`、`store.go`、`update.go`、`update_check.go`、`command_ownership.go`、新建 `engine/internal/extensions/workspace*.go`、`work/market/t02/` | contracts 生成物 |
| T03 多源目录 | 新建 `engine/internal/extensions/gitlabsource.go`、`catalog*.go`、`work/market/t03/` | `source.go`、`store.go` |
| T04 上游包安装 | 新建 `engine/internal/extensions/agentpkg*.go`、`work/market/t04/` | T03 产出 |
| T05 GitLab 发布 | 新建 `engine/internal/publish/` 整目录、`work/market/t05/` | T03 产出 |
| T06 资源挂载 | `engine/internal/protocolsource/manager.go`、新建 `engine/internal/resources/`、`work/market/t06/` | sources.go |
| T07 Case 包 | 新建 `engine/internal/casepkg/`、`work/market/t07/` | orchestrator/run_files.go |
| T08 运行绑定 | `engine/internal/orchestrator/ops.go`、`run_files.go`、`engine/internal/rundir/`、新建 `engine/internal/orchestrator/bindings*.go`、`work/market/t08/` | worker/src/context.ts |
| T09 广告插件拆包 | 新建 `extensions/bilibili/cmd/vilox-bilibili-ad/`、`extensions/bilibili/plugins/ad/`、`work/market/t09/` | internal/bilibili/*.go |
| T10 协议插件拆包 | 新建 `extensions/bilibili/cmd/vilox-bilibili-protocol/`、`extensions/bilibili/plugins/protocol/`、`work/market/t10/` | 同上 |
| T11 构建定位插件 | 新建 `extensions/bilibili/cmd/vilox-bilibili-buildsource/`、`extensions/bilibili/plugins/buildsource/`、`work/market/t11/` | sources.go、fawkes.go |
| T12 Studio 公共入口 | `studio/src/App.tsx`、`navigation.ts`、`studio/src/features/cases/`、`studio/src/features/publish/`（新建）、`work/market/t12/` | 其余 studio |
| T13 Studio 插件/资源页 | `studio/src/features/plugins/`、`Plugins.tsx`、`studio/src/features/resources/`（新建）、`work/market/t13/` | 其余 studio |
| T14 打包发行 | `packaging/`、新建 `extensions/bilibili/build-split.py`、`work/market/t14/` | 三个插件包产出 |
| T15 gradair | `/vilox-gradair` 工作树内 `extensions/bilibili/internal/bilibili/gradair*.go`、`cmd/vilox-bilibili/main.go`、`vilox-plugin.json`、`work/audit/gradair_migration_design.md` | gradation_air 源码 |
| T16 集成 | 主线程自己做 | 全部 |

## API 接线

`engine/internal/api/` 下新增处理函数由 owner 在自己的新文件里写（`catalog.go`、`publish.go`、`resources.go`、`casepkg.go` 各自新建），`dispatch.go` 的 case 接线只由 T16 在集成时统一加——每个 owner 在回报里给出函数签名，T16 照单接线。这是本表最重要的防打架规则。

## Studio 样式

`studio/src/style.css`、`ui/` 是另一个设计线程在主仓改的对象，本施工一律不动。T12/T13 新建页面用模块级 css（`features/publish/publish.css` 这类自建文件），不改共享样式文件。
