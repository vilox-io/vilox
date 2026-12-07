# W8 市场界面端到端验收

验收时间：2026-12-07（America/Los_Angeles）

工作区：`/Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/vilox-market`

分支与基线：`feature/market`，HEAD `3ced26b321136deb7a8cfc2bf78ae5e84b1fbcb3`。本次改动未 commit。

## 总结论

**市场浏览链路已经能在真实 Engine 上使用，但发布链路不能用，冷启动目录也有阻断，因此不能判定整个市场界面已完成。**

- 插件目录、来源切换、搜索、插件详情、资源详情、挂载对话框、用例详情和安装 plan 都已用真实数据跑通。
- “可更新”真实调用 `catalog.check`，当前目录返回全部 `current`，页面能正确显示空状态。
- “我的发布”能渲染，但记录来自 Studio `localStorage` 的内置样例，不是 Engine 数据。
- 发布向导三类都能进入“内容与预览”，也能列出真实目录条目，但三类预览全部报错，无法生成真实发布预览。
- 干净 Engine 的首次 `catalog.list` 曾返回 HTTP 200 和空数组，同时没有把源访问错误传给前端。随后显式执行 `catalog.check` 才完成真实目录构建。这个错误契约会让首次使用者看到“没有插件”而不是“源不可达”。

## 启动与检查证据

临时目录：

```text
/tmp/vilox-market-w8.0YGr75
```

Engine：

```text
runtimeId=runtime_6b7bc83aeb0f9678727c78fd568baa18
socket=/tmp/dev.vilox.runtime-503/982a379bee1836c4.sock
webURL=http://127.0.0.1:63163
```

Studio：

```text
http://127.0.0.1:5126/
VILOX_UI_BRIDGE=http://127.0.0.1:63163
VITE_VILOX_MARKET_MODE=real
```

`5123` 与 `5124` 当时均被主仓 `/vilox/studio` 的既有 Vite 进程占用。本任务没有停止主仓进程，改用 `5126` 启动当前施工区的同一份 Studio 代码。

真实目录数量：

```json
{
  "plugin": {
    "total": 126,
    "business-ad-skills": 40,
    "personal-skills": 86
  },
  "case": ["e2e-hello", "test"],
  "resource": ["bapis", "kntr"]
}
```

编译与前端检查：

| 检查 | 结果 |
| --- | --- |
| `engine/`: `go build ./cmd/vilox-engine` | exit 0 |
| `engine/`: `go build ./cmd/vilox` | exit 0 |
| `studio/`: `npm run -s check`（修复后） | exit 0 |
| `studio/`: `npm run -s build`（修复后） | exit 0 |

清理核验：

```text
engine stop --drain --wait: exit 0, phase=stopped, inFlight=0
engine status: phase=stopped
PID 94918: 不存在
TCP 5126 / 63163: 无监听
socket 982a379bee1836c4.sock / .operator: 不存在
```

## 页面验收

| 页面 | 结论 | 实际观察 | 截图 |
| --- | --- | --- | --- |
| 市场入口 | 能用 | 左侧导航有“市场”；插件、资源库、用例中心、我的发布、可更新五个 tab 全部存在且可切换。 | `shots/20-market-entry-plugins.png` |
| 插件页 | 部分能用（修复后） | 真实显示 126 条；全部 126、business-ad 40、personal 86 三个来源过滤正确；搜索 `android` 命中 3 条并包含 `fawkes-mobile-installer`；详情能打开并显示 Claude Code 宿主、包目录和组件。真实目录没有 `vilox-native` 来源，因此没有该过滤项；`plugin.store.list` 未配置的红色错误 banner 仍显示。 | `shots/10-plugin-market-all.png`、`shots/11-plugin-source-全部-126.png`、`shots/11-plugin-source-business-ad-skills-40.png`、`shots/11-plugin-source-personal-skills-86.png`、`shots/12-plugin-search-android.png`、`shots/13-plugin-fawkes-detail.png` |
| 资源库 | 能用（修复后） | 真实显示 bapis 协议和 KNTR 源码；两者详情能打开；KNTR 的挂载对话框能打开并显示固定提交、跟踪分支、跟随构建三种策略。来源仓和分支字段为空，目录字段只显示 `resources`。 | `shots/21-market-resources.png`、`shots/22-resource-kntr-detail.png`、`shots/23-resource-kntr-mount-dialog.png` |
| 用例中心 | 能用 | 真实列出 e2e-hello 和 test；test 详情显示 3 个文件、无额外依赖，并真实调用 `catalog.plan` 得到 1 个 install 动作、无冲突、无缺权限。 | `shots/24-market-cases.png`、`shots/25-case-test-detail.png` |
| 发布向导：插件 | 不能用 | 能列出 126 个真实插件并进入预览步骤，但 `catalog.plan` 返回 `PUBLISH_TARGET_KIND_INVALID`。 | `shots/30-publish-plugin-step2.png`、`shots/30-publish-plugin-preview-or-error.png` |
| 发布向导：资源 | 不能用 | 能列出 bapis、KNTR 并进入预览步骤，但目标仍是硬编码的 `team-resources` 仓库，`catalog.plan` 返回 `PUBLISH_GITLAB_UNREACHABLE`。 | `shots/31-publish-resource-step2.png`、`shots/31-publish-resource-preview-or-error.png` |
| 发布向导：用例 | 不能用 | 能列出 e2e-hello、test 并进入预览步骤，但 Engine 从当前工作区寻找 `cases/e2e-hello`，该工作区没有该 case，返回 `OPERATION_FAILED`。向导列的是 catalog 条目，发布读取的却是 workspace case，两者不一致。 | `shots/32-publish-case-step2.png`、`shots/32-publish-case-preview-or-error.png` |
| 我的发布 | 部分能用 | 页面和状态筛选可渲染，有 3 条草稿、已合并、已关闭记录；这些记录来自 Studio 内置样例和 `localStorage`，没有通过 Engine 查询。 | `shots/40-my-publishes.png` |
| 可更新 | 能用 | 真实调用 `catalog.check`，12.3 秒后完成；返回目录条目均为 `current`，页面显示“当前条目都是最新版本”。 | `shots/41-updates.png` |

## 数据通路

浏览器实际发出的请求都进入：

```text
POST /__vilox/rpc
```

Vite 将其代理到 Engine web listener。代表请求与响应：

| 操作 | RPC | 结果 |
| --- | --- | --- |
| 插件目录 | `catalog.list`，`kind=plugin` | 126 个 `CatalogEntryDetail`，HTTP 200 |
| 资源目录 | `catalog.list`，`kind=resource` | bapis、kntr，HTTP 200 |
| 用例目录 | `catalog.list`，`kind=case` | e2e-hello、test，HTTP 200 |
| 用例详情安装计划 | `catalog.plan` | 1 个 install、0 conflict、0 missingPermissions |
| 可更新 | `catalog.check` | 全部 current |
| 发布预览 | `catalog.plan`，publish action | 三类均返回错误 |

没有发现 market 页面在 real 模式继续读取 `mock-market.json`。插件页另有无关的 `plugin.store.list` 错误，已经作为局部状态显示，不再阻止 catalog 数据渲染。

## 发现与处理

| 症状 | 根因 | 处理 |
| --- | --- | --- |
| 插件页真实 `catalog.list` 已返回 126 条，页面仍显示 0 条；浏览器网络证据为 `plugin.store.list -> PLUGIN_STORE_NOT_CONFIGURED`。 | `loadMarket()` 把 `catalog.list`、`plugin.list`、`plugin.store.list`、`plugin.check` 放在同一个 `Promise.all`。未配置本地插件商店时，整个目录结果被丢弃。 | 已修。目录、已安装插件、更新检查仍作为主数据请求；本地商店状态单独请求并把错误明确显示。改动在 `studio/src/features/plugins/api.ts` 与 `studio/src/features/Plugins.tsx`。 |
| 市场“资源库”只有只读卡片，无法打开挂载对话框。 | 完整 `Resources.tsx` 已存在，但 App/市场没有挂载这个组件；市场 tab 使用了另一套简化卡片。 | 已修。市场资源 tab 直接复用 `studio/src/features/resources/Resources.tsx`，保留现有详情、版本策略和挂载实现。改动在 `studio/src/features/cases/Market.tsx`。 |
| 干净 Engine 首次目录请求返回 HTTP 200 空数组，前端显示“还没有可用插件”。 | `catalog.list` 契约只返回 entries；`Catalog.Sources[].Error` 没有进入前端响应，源不可达与真实空目录无法区分。 | 未修。属于后端 catalog 错误契约缺口。显式 `catalog.check` 刷新后目录恢复正常。 |
| 插件来源只有全部、business-ad、personal，没有 Vilox 原生。 | 真实 catalog 只配置了 personal、business-ad、vilox-cases、vilox-market 四个源，没有原生插件 catalog 源。 | 未修。页面描述声称有 Vilox 原生，但真实目录没有可验收数据。 |
| 资源详情来源仓、分支为空，目录显示 `resources`。 | `catalog.list` 的 `CatalogEntryDetail.metadata` 没有源仓库和分支；前端只能从组件路径推导目录。 | 未修。属于后端详情数据缺口。 |
| 发布预览三类全部失败。 | Studio 使用硬编码 `team-*` 目标源；插件 kind 还是后端不接受的 `gitlab-skill`。用例发布又从 workspace 读取，而向导列表来自 catalog。 | 未修。不能只改前端字段名称解决；需要目录源元数据、发布目标源约定和用例发布来源统一。 |
| 插件页显示原始 `PLUGIN_STORE_NOT_CONFIGURED`。 | 干净 Engine 未配置旧插件商店。 | 保留为显式状态，避免静默隐藏。该错误不再阻断 catalog 浏览。 |

## 仍需联调

1. 在 `CatalogEntryDetail` 或独立 catalog source API 中返回仓库、分支、目标源和发布能力，前端不再硬编码 `team-*`。
2. 统一发布向导的“待发布内容”来源：插件、资源从 catalog cache 预览，用例从 workspace 当前包预览，不能混淆 catalog entry 与 workspace case。
3. 将 catalog source 错误纳入 list/check 的可见响应，避免冷启动或源不可达被渲染成真实空目录。
4. 增加真实 Vilox 原生插件 catalog 源，或从页面移除对原生来源的声明。
5. 资源详情补全源仓库、分支、目录和引用关系数据。
6. “我的发布”如有 Engine 持久化接口，应改为读取真实发布状态；当前只验证了本地样例渲染。

## 截图索引

所有截图位于：

```text
/Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/vilox-market/work/market/w8/shots
```

- `00-initial.png`：Studio 首屏，Engine 已连接。
- `01-market-plugins.png`：冷启动目录为空时的插件市场，作为错误契约证据保留。
- `10` 至 `13`：插件来源、搜索、详情。
- `20` 至 `25`：市场入口、资源详情与挂载、用例详情。
- `30` 至 `32`：三类发布向导第二步与预览错误。
- `40` 至 `41`：我的发布、可更新。
