# T13 Studio 插件页与资源页

## 交付范围

- 改造「插件与技能」页，覆盖已安装管理、多源市场浏览、包内组件、依赖状态、包级搜索和工作区安装。
- 新建「资源库」页，覆盖资源浏览、详情、版本策略、工作区挂载、Case 引用展示和共享发布向导入口。
- 两页均使用独立模块 CSS，并只用 theme token 表达颜色、间距、字号和边框。
- 当前目录与资源数据固定使用 mock 模式，Engine 调用路径已写入代码，切换模式后不会改页面数据模型。

## 页面结构

### 插件与技能

1. 页头说明页面负责管理已安装能力、浏览上游技能包和 Vilox 原生插件。
2. 一级分区为「已安装」和「插件市场」。
3. 两个分区共用搜索框。搜索范围包括包 ID、显示名、简介、分类、包目录、来源名、宿主、组件名、组件路径、CLI 名和账号要求。
4. 插件市场提供来源切换：全部、Personal、Business Ad、Vilox 原生。
5. 切到 Personal 或 Business Ad 时，在结果上方显示可收起的配套工具提示条，列出 CLI 状态、安装方式入口和重新检测入口。「全部」不显示源级提示条，依赖仍在包详情中展示。
6. 包卡显示包名、简介、来源、版本、解析修订、宿主和安装状态。同一来源下同名的 `.claude-plugin` 与 `.agents` 条目归为一张卡，Claude Code 与 Codex 作为两个宿主标记。
7. 详情抽屉按 `skill`、`command`、`cli`、`hook`、`mcp` 分组列出组件。外部依赖分别显示 CLI 状态和账号状态，成功、待处理、缺失、未知使用不同 Badge tone。
8. 抽屉底部提供「安装到工作区」。未选择工作区时按钮禁用并给出原因。

### 资源库

1. 页头提供「发布资源」入口，直接打开 T12 的共享 `PublishWizard`，资源页不实现第二套发布流程。
2. 资源卡显示名称、类型、来源仓、默认或已选版本策略、挂载状态和当前解析修订。
3. 搜索覆盖资源 ID、名称、说明、类型、版本策略、来源仓、目录和引用它的 Case。
4. 详情抽屉显示类型、来源仓、目录、分支、当前解析修订、版本策略和挂载状态。
5. 详情操作提供「挂载到工作区／调整版本策略」「查看引用／收起引用」「打开来源」。
6. 引用区列出 Case 标题和路径。无引用时显示明确空状态。
7. 挂载对话框提供三种版本策略：
   - `fixed`：用户填写完整 40 位提交，适合复现实验和审计。
   - `track-branch`：使用来源声明的分支，目录变化进入更新候选。
   - `follow-build`：从当前被测构建解析资源提交，适合代码与协议随构建联动。
8. `fixed` 且提交不是完整 40 位 SHA 时，挂载按钮禁用并显示「填写完整 SHA」。

## 组件清单

### 插件模块

| 组件 | 职责 |
| --- | --- |
| `PluginCenter` | 页面状态、分区、来源筛选、搜索、刷新、安装与详情选择 |
| `InstalledCard` | 已安装包摘要和详情入口 |
| `MarketCard` | 市场包摘要、宿主、依赖摘要和安装入口 |
| `SourceTip` | Personal／Business Ad 的源级 CLI 提示、安装链接、检测与收起 |
| `DetailDrawer` | 包元数据、组件分组、依赖状态和安装动作 |
| `DependencySection` | CLI 与账号的三态／多态视觉展示 |

### 资源模块

| 组件 | 职责 |
| --- | --- |
| `Resources` | 页面状态、搜索、刷新、详情、挂载、发布入口 |
| `ResourceCard` | 资源摘要、策略、挂载状态和快捷操作 |
| `ResourceDetail` | 来源、修订、挂载状态、引用 Case 与操作 |
| `MountDialog` | 版本策略选择、固定提交输入、挂载提交 |

## 数据流

### 插件目录

1. `PluginCenter` 从 `useStudio()` 读取 `online` 和当前 `workspace`。
2. `loadMarket()` 根据 `MARKET_DATA_MODE` 返回集中 mock，或并行调用 `catalog.list`、`plugin.list`、`plugin.store.list`、`plugin.check`。
3. 页面以 `sourceId + entryId` 作为包身份，将目录包与已安装插件、原生商店条目合并为 `MarketPackageView`。
4. 来源、搜索和分区在前端计算，避免每个筛选动作重新访问 Engine。
5. 安装调用 `installMarketPackage()`。Engine 模式先调用 `catalog.plan`，检查所有 `conflicts` 和 `missingPermissions`，无阻断时再调用 `catalog.apply`。
6. mock 模式只更新当前页面状态，不写工作区，也不伪造 Engine 安装结果。

### 资源目录与挂载

1. `Resources` 从 `useStudio()` 读取 `online` 和当前 `workspace`。
2. `loadResources()` 根据 `RESOURCE_DATA_MODE` 返回集中资源 mock，或调用 `catalog.list` 并筛选 `kind: resource`。
3. 资源详情和引用 Case 从前端资源快照读取。搜索和引用展开不触发 Engine 请求。
4. 挂载时 `bindingFor()` 生成 `ResourceBinding`，保留 `input`、目录引用和三种版本策略。
5. Engine 模式调用 `catalog.plan`，检查冲突和权限后调用 `catalog.apply`。成功后用返回 binding 更新当前页挂载状态。
6. mock 模式返回同一 binding，不写工作区，并在 toast 中明确当前目录为 mock。

## API 对接点

### 插件

| 方法 | 请求 | 用途 |
| --- | --- | --- |
| `catalog.list` | `{ kind: "plugin" }` | 读取插件目录引用 |
| `plugin.list` | `{}` | 读取已安装插件 |
| `plugin.store.list` | `{}` | 读取 Vilox 原生商店插件 |
| `plugin.check` | `{}` | 读取已安装插件的上游更新状态 |
| `catalog.plan` | `{ items, bindings }` | 生成插件安装计划及冲突／权限 |
| `catalog.apply` | `{ plan }` | 应用明确的安装计划 |

### 资源

| 方法 | 请求 | 用途 |
| --- | --- | --- |
| `catalog.list` | `{ kind: "resource" }` | 读取资源目录引用 |
| `catalog.plan` | `{ items, bindings }` | 生成资源挂载计划及冲突／权限 |
| `catalog.apply` | `{ plan }` | 应用明确的挂载计划 |

### 协议缺口

- 当前 Studio 生成协议中的 `CatalogEntryRef` 只有 `sourceId`、`kind`、`entryId`、`revision`、`displayName`、`version`。T03 Engine 内部已有来源、variants、components 和包内布局，但尚未投影到 `catalog.list` / `catalog.get`。因此 Engine 模式只能先构造目录骨架，无法在 Studio 还原完整组件清单、宿主、简介和依赖。
- `catalog.get` 当前返回类型也是 `CatalogEntryRef`，不是包含 variants/components 的完整目录条目。
- 插件 CLI 和账号要求没有正式的只读检测方法。当前 mock 中有状态，源提示条的「重新检测」明确提示待 Engine 方法接入。
- 资源目录详情、工作区已有 bindings、资源引用 Case 列表都没有正式 Studio API。T06 已有 `Manager.Bindings`、`Manager.Sources`，但尚未投影为 `resources.*` 协议方法及 dispatch case。
- 页面导航未由 T13 修改。`App.tsx`、`navigation.ts` 和 T12 的 Market 壳层归 T12/T16，资源页组件已经独立导出待接线；当前 T13 未修改这些边界外文件。
- 「发布资源」复用 T12 向导。向导现有入口默认从「用例」类型开始，用户需在选择类型步骤切到「资源」。若后续需要一键直达资源类型，需要 T12 给 `PublishWizard` 增加初始化类型参数。

## Mock 位置与覆盖

### 插件 mock

- 文件：`studio/src/features/plugins/mock-market.json`
- 加载入口：`studio/src/features/plugins/api.ts`
- 数据来源：T03 两个 GitLab marketplace 的真实清单与包目录、T01 计划样例，以及 blueprint 中已核对的依赖样本。
- 包数量：129，其中 Personal 86、Business Ad 40、Vilox 原生 3。
- 多宿主包：30 张卡已归并 Claude Code／Codex 标记。
- 组件：566 个 Skill、47 个 Command、6 个 CLI、54 个 Hook、6 个 MCP。
- 外部 CLI 依赖：5 个包、8 个 CLI 声明。
- 账号状态：5 个 `pending-config`、3 个 `not-required`、121 个 `unknown`。发布方未声明的账号要求不会显示成「无需配置」。
- 已核对样本：`fawkes-mobile-installer` 的 `fawkes-cli` 待安装、`adb` 已检测；`llmwiki` 的随包 CLI 可用、Business CLI 待安装、账号待配置；`doc-to-zhiliao` 的 Minions CLI 待安装；`business-cli` 的外部程序待安装；`tapd-readwrite` 的 Token 待配置。
- 搜索样例：搜索 `android` 命中 `fawkes-mobile-installer`，同时命中 `ad-client-tool` 与 `offline-cache-diagnose`，证明搜索会进入包内 Skill／Command 名。

### 资源 mock

- 文件：`studio/src/features/resources/api.ts` 中的 `mockResources`
- 参考：T06 的资源引用和版本策略、T03/T15 来源快照。
- 覆盖类型：`code`、`protocol`、`knowledge`、`mock`、`data`。
- 覆盖策略：`fixed`、`track-branch`、`follow-build`。
- 覆盖状态：已挂载与未挂载、已有解析修订与等待构建解析、有 Case 引用与无 Case 引用。

## 验收证据与未验证项

已执行：

```sh
cd studio
npx tsc --noEmit --pretty false
```

结果：退出码 0。

已覆盖的静态验收：

- 同包多宿主归一张卡。
- 包名与包内 Skill／Command 搜索。
- 五类组件分组。
- CLI 与账号状态不同视觉。
- 三种资源版本策略与 fixed 完整 SHA 校验。
- 模块级 CSS 与 theme token。
- mock 状态下安装／挂载交互更新页面并明确未写 Engine。

尚未验证：

- 真实 `catalog.list`、`catalog.get`、`catalog.plan`、`catalog.apply` API 处理器和 dispatch 接线。当前相关 Engine API 由 T03/T06/T16 完成，Studio 模式保持 mock。
- 真实 GitLab 认证、源不可达、目录权限和修订变化。
- CLI 版本／路径检测、账号权限验证和「重新检测」真实结果。
- 真实工作区插件安装、资源挂载、目录 checkout、构建解析和资源读取。
- 资源引用 Case 的正式后端投影。
- 浏览器视觉回归、窄屏布局和交互无设备／无 Engine 场景。
- `Resources` 在 `App.tsx` / `navigation.ts` 中的最终导航接线，以及 T12 发布向导的类型预选接线。
