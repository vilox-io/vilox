# T12 Studio 市场页面

施工分支：`feature/market`

可写范围内交付导航、市场入口、资源与插件浏览、用例中心、三步发布向导、我的发布、可更新和运行绑定查看器。页面使用模块级 `market.css`，颜色、间距、字体与边框均复用现有主题变量。

## 导航与页面骨架

`navigation.ts` 在 Studio 一级导航增加「市场」，路由为 `#/market?tab=<tab>`。市场 tab 为：

| tab | 页面 |
| --- | --- |
| `plugins` | 插件 |
| `resources` | 资源库 |
| `cases` | 用例中心 |
| `publishes` | 我的发布 |
| `updates` | 可更新 |

`App.tsx` 的 `market` 路由渲染 `Market`，未带 tab 时落到插件分区。市场页顶部由标题、说明和「发布」主按钮组成，下面是一级分区 tab 与刷新按钮。

## 插件与资源库

插件和资源库共用两列卡片栅格。每张卡显示名称、版本、说明、来源、作者、平台、修订、文件数、依赖数与适用环境。没有本地展示元数据的真实目录卡片明确显示「未声明」，不会伪造文件、平台或依赖。

卡片底部的「在用例中安装」切到用例中心。真实目录模式只调用 `catalog.list`。mock 模式从 T01 的 plan/check 样例建立条目池，再由 Studio 本地元数据补足目录契约没有承载的作者、简介、文件与依赖信息。

## 用例中心

用例中心顶部是搜索框和条目计数。下方卡片显示名称、版本、简介、作者、适用 App、平台、依赖数和文件数。打开卡片或「详情与安装」后从右侧抽屉显示：

- 作者、版本、来源、固定修订
- 适用 App 与平台
- 适用环境
- 文件清单
- 插件和资源依赖
- `catalog.plan` 返回的安装、挂载动作
- 冲突与缺失权限数量

安装计划中任一冲突或缺失权限都会阻止安装。计划无阻断项且工作区可用时，「安装到工作区」调用 `catalog.apply`。成功并收到 toast 后关闭详情并跳到 Studio 现有「用例」页。

mock 模式使用 T01 真实 schema 样例。`ad-feed-exposure` 展示正常的用例、插件、资源三动作计划，`feed-ad-v2` 展示插件版本冲突，`feed-ad-baseline` 展示版本基线冲突。

## 三步发布向导

市场顶部「发布」和「我的发布 → 发布新内容」打开三步对话框。

1. **选择类型。** 插件、资源、用例三张可选卡片。切换类型后通过 `catalog.list` 读取该类型的当前目录内容。
2. **内容与预览。** 显示已选内容，只提供与该类型兼容的市场源。插件源是 `gitlab-skill`，资源源是 `gitlab-resources`，用例源是 `gitlab-cases`。页面显示目标仓库、发布分支和清单路径。
3. **提交。** `catalog.plan` 带 `publishPreview` 返回发布计划。预览显示目标源、文件新增/修改/删除、分支创建规则、冲突和缺失权限。计划有阻断项时不提交。

提交通过 `catalog.apply`。只有 Engine 返回 `publishResult` 时才写入发布记录并切到「我的发布」。返回缺失会直接显示错误，不制造 draft 状态。mock 模式返回 `draft` 与示例 MR，以便离线走通交互。

发布记录写入 `localStorage` 的 `vilox.market.publishes`。

## 我的发布

页面顶部按全部、草稿、已合并、已关闭过滤。每条记录显示标题、来源、类型、时间、提交号、MR 号和状态徽标。右侧链接打开目标市场仓。新发布成功后市场页重新挂载列表，从持久化记录中读取新状态。

状态来自 `PublishResult.status`：

| 状态 | 展示 |
| --- | --- |
| `draft` | 草稿 |
| `merged` | 已合并 |
| `closed` | 已关闭 |

## 可更新

页面调用 `catalog.check`，只把 `status=update` 的条目放进操作列表。每行显示条目、类型、来源、检查原因和三个操作：

- 「查看差异」打开抽屉，显示当前修订、目标修订、上游改动摘要和文件差异。
- 「升级」打开同一抽屉，通过 `catalog.plan` 生成 `upgrade` 计划；无冲突与缺失权限时调用 `catalog.apply`。
- 「保留」把条目移出当前页面的操作列表。

`unreadable` 与 `removed` 不混入更新操作，底部单独提示来源权限或下架问题。

## 运行绑定查看器

`RunBindingsDrawer` 是运行详情可复用组件，入参为 `open`、`runId`、`workspace` 和 `onClose`。打开后读取 `runs/<runId>/bindings.json`，分类显示：

- 本次运行的插件名称、版本、来源与固定修订
- 本次运行的资源输入、版本策略与解析修订
- 本次运行携带的市场用例及固定修订

组件本身没有挂到 `Runs.tsx`。T16 应在 `RunDetail` 的失败步骤区域增加「查看当时协议/资源」按钮和抽屉开关。因为绑定快照按 run 保存，入口可以放在失败步骤标题或失败原因旁，展示的数据仍是这次 run 的完整绑定。

## 数据源与模式切换

环境变量 `VITE_VILOX_MARKET_MODE=real` 时选择真实 Engine 目录。未设置或其他值时选择本地 mock。模式在模块加载时确定，单个请求失败不会自动切到 mock。

| 能力 | 真实调用 | mock 来源 |
| --- | --- | --- |
| 浏览与搜索 | `catalog.list` | `work/market/t01/sample-plan.json`、`sample-plan-conflict.json`、`sample-check.json` 合并出的条目池 |
| 安装与升级计划 | `catalog.plan` | T01 plan 样例与本地组合计划 |
| 安装、升级、发布 | `catalog.apply` | 内存计划结果；发布返回 draft |
| 更新检查 | `catalog.check` | `sample-check.json` |
| 发布预览 | `PublishPreview` 形状 | `publishPreview()` 基于条目和兼容目标源生成 |
| 运行绑定 | `runs/<runId>/bindings.json` | `market-data.ts` 中的 `runBindings` |
| 发布记录 | `publishResult` | `localStorage` 持久化记录 |

目录契约的 `CatalogEntryRef` 只有来源、类型、条目、修订、名称与版本。作者、简介、文件、依赖和适用环境属于 Studio 展示元数据；T16 接入真实目录时需要把它们与 `sourceId + kind + entryId + revision` 关联，不能把它们误塞回目录条目身份。

## T16 接线点

| 页面动作 | 当前入口函数 | Engine 方法 |
| --- | --- | --- |
| 市场浏览 | `listMarketEntries` | `catalog.list` |
| 用例安装预览 | `planInstall` | `catalog.plan` |
| 升级预览 | `planUpgrade` | `catalog.plan` |
| 发布预览 | `planPublish` | `catalog.plan` |
| 应用计划 | `applyMarketPlan` | `catalog.apply` |
| 可更新 | `checkMarketUpdates` | `catalog.check` |
| 运行绑定 | `loadRunBindings` | 读取 `runs/<runId>/bindings.json` |

后端 `catalog.*` handle 与 dispatch case 由 T16 统一接线。Studio 侧方法已经使用 `studio/src/generated/protocol.ts` 的生成契约类型。

## 文件清单

- `studio/src/navigation.ts`
- `studio/src/App.tsx`
- `studio/src/features/cases/Market.tsx`
- `studio/src/features/cases/CaseCenter.tsx`
- `studio/src/features/cases/RunBindingsDrawer.tsx`
- `studio/src/features/cases/market-data.ts`
- `studio/src/features/cases/market.css`
- `studio/src/features/publish/PublishWizard.tsx`
- `studio/src/features/publish/MyPublishes.tsx`
- `studio/src/features/publish/UpdatesPanel.tsx`

## 验证与未验证项

- `cd studio && npm run -s check` 已通过。
- `cd studio && npm run build` 已通过，Vite 仅报告现有 bundle 体积和第三方 `use client` 警告。
- T12 未修改契约，因此不需要重跑契约生成。
- 真实 `catalog.*` 路由尚未进入 Engine dispatch，未对真实后端做端到端请求。
- 发布列表没有对应 Engine 方法，当前由 `localStorage` 保存 `catalog.apply` 返回的发布结果。
- 运行绑定查看器未在 `Runs.tsx` 挂载，留待 T16 在失败步骤旁接入。
- 未进行浏览器截图验收、真实 GitLab 权限验收和真实市场安装/发布验收。
