# Vilox 市场 · T16 集成验收报告

集成基线：`feature/market` 分支，基于 `main@3ced26b3`。所有改动未 commit（按仓库纪律，由主线程统一审后提交）。

## 编译证据（2026-12-07）

| 检查 | 结果 |
| --- | --- |
| `python3 contracts/generate.py --check` | exit 0（20 个契约文件）|
| `engine/`: `go build ./...` | exit 0 |
| `engine/`: `go vet ./...` | exit 0 |
| `engine/`: `gofmt -l ./internal ./cmd` | 无输出 |
| `extensions/bilibili/`: `go build ./...` + `go vet ./...` | exit 0 |
| `studio/`: `npm run -s check` + `npm run build` | exit 0（T12/T13 各自验证）|

## 端到端 smoke test

真实从 GitLab 拉取 `business-marketplace/business-ad`：catalog 编排层正确返回 **40 个插件条目**，首个条目 `agentmemory` 含 1 个宿主变体、17 个组件。证明 catalog.list 的源拉取、清单解析、包归并链路真实可用。CLI/MCP 入口因契约驱动自动接通，无需额外接线。

## 11 个线程交付汇总

| 线程 | 交付 | 状态 |
| --- | --- | --- |
| T01 契约 | 9+1 个契约类型、5 个 catalog 方法、CatalogEntryDetail 详情模型、keep/reuse 动作、requires 依赖声明 | ✅ 已集成 |
| T02 工作区安装 | 本机多版本不可变制品、工作区选择存 SQLite 文档、CatalogPlan/Apply、并发安全 | ✅ 已集成 |
| T03 多源目录 | gitlabsource/catalog、两仓真实格式核实、逐项查新（同仓无关提交不误报）| ✅ 已集成 |
| T04 上游包 | agentpkg 包解析/安装/Claude Code 投射/依赖三态检测 | ✅ 已集成（API 待接）|
| T05 发布 | publish 包全链路 + 真实 GitLab 验证（commit 5543b6c/1536792）| ✅ 已集成（API 待接）|
| T06 资源挂载 | resources 包、protocolsource 工作区化、follow-build 拒绝 fallback | ✅ 已集成 |
| T07 Case 包 | casepkg 收集/打包/安装/三方差异/共享引用计数 | ✅ 已集成（API 待接）|
| T08 运行绑定 | bindings.json 快照、ctx.plugin.call 接线、复跑入口、导出导入携带 | ✅ 已集成 |
| T09-11 拆包 | vilox-bilibili-{ad,protocol,buildsource} 三独立插件 | ✅ 编译绿 |
| T12 Studio 用例中心 | 市场五 tab、CaseCenter、PublishWizard、MyPublishes、UpdatesPanel、RunBindingsDrawer | ✅ check/build 绿 |
| T13 Studio 插件页 | Plugins 改造、Resources 页、129 张 mock 包卡、源级 CLI 提示 | ✅ check 绿 |
| T15 gradair | 迁移转换器（19/34 自动、零裸 sleep、dry-run 双跑通）| ✅ 独立工作树 |

## 我（T16）做的集成接线

1. **`api/catalog.go` + `catalog_ops.go`**：catalog.list/get/check/plan/apply 五方法编排层。懒构建统一目录（4 个预置源：personal、business-ad、vilox-cases、vilox-market），缓存 + check 强制刷新。内部类型 → 契约 CatalogEntryDetail 映射。
2. **`dispatch.go`**：catalog case 接线。
3. **`server.go`**：catalog 缓存字段。
4. **`plugins.go`**：Manager 注入 WorkspaceStore（工作区化）。
5. **`command.go`**：`RunDeclared` 支持按指定版本租用插件（`acquireVersion`），打通精确旧版执行。
6. **`ops.go`**：移除过时的「绑定版本必须等于活动版本」校验（版本精确性现由 RunCommand 保证）。

## 未完成的集成边界（诚实清单）

| 边界 | 状态 | 原因/下一步 |
| --- | --- | --- |
| **resourceInputs 资源注入协议** | ❌ 明确未做 | 深水区。真实形态是 bapis proto 需先编译成描述符集再注入 descriptorBase64，涉及资源加工管线 + injectAs 契约字段 + 注入形式（路径/内容）决策。T08 正确地标为 INJECTION_UNAVAILABLE，需专门一轮设计，不能猜 |
| **publish 接进 catalog.apply** | ⚠️ 部分 | publish 包就绪且真实验证过，但 catalog.apply 的 publish 动作还没调它。publish 的 workspace config 解析（ResolveWorkspaceConfig）需要工作区里配目标源 |
| **agentpkg 接进 catalog.apply** | ⚠️ 部分 | 上游包安装能力就绪，catalog.apply 目前只走 vilox 原生插件路径（T02），上游 agent 包的安装还没接入 apply 流程 |
| **Studio 接真实后端** | ⚠️ mock | T12/T13 页面完成，用 `VITE_VILOX_MARKET_MODE=real` 切换。Engine 未启动验证端到端 |
| **RunBindingsDrawer 挂到 Runs.tsx** | ❌ 未挂 | T12 留了入口，需在 RunDetail 失败步骤旁加按钮 |
| **设备端到端验收** | ❌ 未做 | 规则禁止启 Engine/碰设备，需授权后按架构文档 A-D 验收 |

## 契约缺口修复记录（T01 第二轮）

- CatalogEntryDetail：详情模型（variants/components/dependencies/requires/metadata）
- keep/reuse 动作补全
- requires 依赖声明（插件版本约束 + 权限）

## 已知技术债

- `run_files.go` 与 `casepkg` 存在两套用例收集器（T07 指出），集成时未统一，需后续让 run_files 复用 casepkg。
- T04 的「同一 entryId 只允许一个安装作用域」限制了多工作区装同一上游包，跨工作区共享待扩展。
