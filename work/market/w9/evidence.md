# W9 发布链收口 · 浏览器真实验收

验收时间：2026-12-07（America/Los_Angeles）
施工区：`vilox-market` worktree，分支 `feature/market`，全部改动未 commit。
主仓 `/vilox` 未动，未操作任何设备。真实写操作仅发生在 `xiqiang/vilox-cases` 与 `xiqiang/vilox-market` 测试仓。
执行人：主线程亲自（Sartre 子线程两轮空跑无产出，放弃委派）。

## 总结论

**发布链路三类中两类已用浏览器真实打通并验证到 GitLab 字节级，可以合并。第三类（插件）经核实架构上不存在合法语义，从向导移除。W8 报告的三个发布 bug 全部修复。**

## W8 三个 bug 的修复与验证

| W8 症状 | 根因 | 修复 | 浏览器验证结果 |
| --- | --- | --- | --- |
| 发布插件 `PUBLISH_TARGET_KIND_INVALID` | 前端写死 `gitlab-skill`，后端只接受 `vilox-native`；且根本没有合法的插件发布目标仓 | 从向导移除插件类型（架构决策，见 decision.md） | 向导只剩用例/资源两类，不再出现必然失败的假按钮 |
| 发布资源硬编码 `team-resources` 仓 `PUBLISH_GITLAB_UNREACHABLE` | 前端 PUBLISH_SOURCES 指向不存在的 `vilox/market/resources` | 新增 `catalog.sources` 契约方法，目标源从真实 catalog 源元数据派生（vilox-market） | 资源预览显示 `xiqiang/vilox-market.git`，提交产生 commit `f62be317` |
| 发布用例读 workspace `cases/e2e-hello` 找不到 `OPERATION_FAILED` | 向导列表来自 catalog（别人已发布的），发布读取却来自 workspace | 用例发布内容改为 `case.list` 工作区实时包（新增 publishable/packageId 标注） | 向导列出 w9demo 工作区用例，提交产生 commit `cb1139cb` |

## 端到端真实证据（非编译）

### 用例发布（UI 全流程）

```text
工作区 cases/w9demo/hello/README.md 追加 W9_UI_EDIT_1796642358
  → 浏览器点 发布 → 选用例 w9demo → 目标源 vilox-cases（自动派生）
  → 生成预览（真实后端数据：目标仓/文件清单 add-modify/分支规则/写者 席强）
  → 提交发布 → vilox-cases main 从 583d7702 变为 cb1139cb
```

远端字节级核实：

```text
commit cb1139cb5f1de889854d4941d649aea1bf8a09b7
title: publish case w9demo
author: 席强
cases/w9demo/hello/README.md 内容含 W9_UI_EDIT_1796642358
```

乙视角：`catalog.check` 刷新后 `catalog.list --kind case --search w9demo` 返回该条目。

### 资源发布（UI 全流程）

```text
浏览器点 发布 → 选资源 bapis 协议 → 目标源 Vilox Market（自动派生）
  → 预览 resources/bapis.json:modify → 提交
  → vilox-market main 从 13c70787 变为 f62be317
```

远端核实：`commit f62be317e30bf57b237e9a1bfece3c42cd28b317, title: publish resource bapis`。

### CLI 冒烟（独立于 UI 的后端验证）

catalog.plan/apply 直接 RPC 同样跑通用例发布，commit `583d7702`。证明链路不依赖前端。

## 本次代码改动

### 契约（contracts/generate.py --check exit 0，hash c1cc9a95）

- 新增 `catalog.sources` 方法 + `CatalogSourceInfo` 类型：源 id/kind/name/repository/ref/revision/error/publishes。冷启动源不可达现在透出 error 而不是渲染成真空目录（修 W8 遗留问题 3）。
- `CaseEntry` 增加可选 `packageId`/`publishable`。
- `CatalogEntryRef.sourceId/revision` 放开 minLength：发布工作区新内容时上游身份尚不存在，契约如实表达（此前语义被压缩进非法值）。

### 后端 engine

- `api/catalog.go`：`catalogSources` 编排，预置源标注 publishes 能力（vilox-cases 接受 case，vilox-market 接受 resource+plugin，两个上游 marketplace 只读）。
- `api/publish_ops.go`：case 发布跳过 catalog 条目查找（工作区新用例不在 catalog），目标源从 catalog source 元数据派生。
- `orchestrator/case_scope.go`：`case.list` 用 `caseManifestForEntry` 标注可发布包，严格限定 `cases/<id>/` 结构避免误标独立文件。
- `extensions/workspace.go`：publish 动作的条目校验与 install/upgrade 分离——publish 不要求上游 sourceId/revision。

### 前端 studio

- `PublishWizard`：移除插件类型；用例条目来自工作区 case.list（real 模式），资源来自 catalog；目标源从 `catalog.sources` 实时渲染（上游只读源自动消失）；预览使用后端返回的真实 publishPreview 而非前端伪造。
- `market-data.ts`：新增 listWorkspaceCasePackages/listCatalogSources/publishSourcesForKind。

## 编译证据

| 检查 | 结果 |
| --- | --- |
| `python3 contracts/generate.py --check` | exit 0 |
| `engine/` go build + go vet | exit 0 |
| `engine/` gofmt -l | 无输出 |
| `extensions/bilibili/` go build + go vet | exit 0 |
| `studio/` npm run check + build | exit 0 |

## 截图索引（work/market/w9/shots/，19 张）

- `10` `11`：real 模式市场首页、发布向导入口（只有用例/资源两类）
- `30` `31`：工作区菜单与 W9 工作区选择
- `40`-`46`：用例发布全流程（选 w9demo → 目标源 vilox-cases → 预览 → 提交）
- `50`-`53`：资源发布全流程
- `60`：修复后的真实文件清单预览（修改 badge + 真实路径）

## 诚实边界（未覆盖，非缺陷）

- **资源「新建」**：当前只能更新已有描述符（bapis/kntr）。新建资源需要表单生成描述符 JSON 内容并经契约传给后端，现行 catalog.plan 契约只传 entry ref 不传内容。这是已知的下一步设计点，本次未做。
- **资源更新的编辑价值**：当前资源发布是把 catalog cache 里的现有 JSON 原样重发，用户没有编辑字段的界面。链路本身验证通过，但实用价值依赖后续的资源编辑表单。
- **插件发布**：经核实无合法语义（decision.md），不是「没做完」而是「不该做」。vilox 原生插件跟随 vilox 仓代码分发；上游 skill 包的修改应走上游仓自己的 MR 流程。
- **toast 未捕获**：提交成功后向导关闭但「发布已提交」toast 在截图窗口期外，未留下影像证据。commit 本身是硬证据。
- **我的发布页仍读 localStorage 样例**：W8 遗留问题，本次未改（与发布主链无关）。
