# Vela 架构与代码组织

## 分层

```mermaid
flowchart LR
  CLI[CLI / MCP / Desktop] --> Service
  Service --> Planner[TestPlanner]
  Service --> Coordinator[RunCoordinator]
  Coordinator --> Compiler[FixtureCompiler]
  Coordinator --> Executor[CaseExecutor]
  Executor --> Device[DeviceProvider]
  Executor --> Traffic[TrafficProvider]
  Executor --> Evidence[EvidenceCollector]
  Evidence --> Verdict[VerdictEngine]
  Verdict --> Report[ReportBuilder]
  Compiler --> Bili[BilibiliAdapter]
  Device --> Drivers[Android / iOS / Harmony Driver]
  Traffic --> Go[Go proxy and PB codec]
  Service --> Store[(SQLite + artifacts)]
```

领域层只有当前合同，不读取或迁移历史 schema。应用层由七个职责明确的类组成：

- `TestPlanner`：把明确用例或 ModelProvider 输出冻结成 `TestPlan`。
- `RunCoordinator`：核对项目、设备与资源所有权，安排执行和清理。
- `CaseExecutor`：按顺序执行确定性步骤；未知结果立即停止且不重放。
- `FixtureCompiler`：把用例与唯一 Scenario 绑定，拒绝未绑定的 Mock。
- `EvidenceCollector`：把大文件写到 artifacts，把索引和事件写到 SQLite。
- `VerdictEngine`：只依据固定检查与实际证据判定。
- `ReportBuilder`：生成报告并比较基线 verdict。

端口与适配器：

- `DeviceProvider`：发现、占用并打开唯一平台 Driver。
- `TrafficProvider`：拥有 Go 网络子进程和 Android 代理租约。
- `ModelProvider`：可选 OpenAI Responses 结构化方案生成器。
- `ArtifactStore`：当前 SQLite schema 与证据文件。
- `BilibiliAdapter`：广告位、场景绑定和业务约束。

## 代码组织

| 路径 | 内容 |
| --- | --- |
| `src/contracts.ts` | 当前领域 schema 与跨层合同 |
| `src/automation.ts` | 核心应用类和端口 |
| `src/service.ts` | CLI、MCP、桌面的唯一用例入口 |
| `src/model.ts` | 可选 ModelProvider |
| `src/scenarios.ts`、`src/*fixtures*`、`src/*recipes*` | Bilibili 数据构造 |
| `src/oracles.ts`、`src/ad-exposure.ts` | 确定性判定 |
| `src/network.ts`、`network/` | Go 网络进程与协议处理 |
| `packages/device/` | 三端 Driver 与定位器 |
| `web/src/`、`electron/` | 桌面工作台 |
| `src/tests/`、`network/*_test.go` | 第一方高价值合同测试 |

## 运行资源

一次运行按顺序获取设备租约、Driver、可选网络进程和可选录像。清理按相反边界完成，并把失败写入 `RunAttempt.cleanup`。清理不完整时原本的 passed 会降为 inconclusive。

同一 workspace 只有一个 Service owner。桌面、CLI 和 MCP 先核对运行时 build ID，再连接现有 owner；没有存活 owner 时才创建新的本地 Service。关闭时先停止 HTTP 接入并等待在途请求结束，再释放 Driver、设备租约和 workspace lease。

动作先写 `action_intent`。Driver 返回后才写 `action_completed`；传输失败写 `action_failed`，状态保留为 unknown，后续不会自动重放。定位等待只做观察，不派发动作。

`TestPlan` 同时冻结项目的 App ID、平台和业务 profile。项目配置变化后，旧方案必须重新审查和生成，不能直接套到另一包或另一平台。

## 数据存储

当前 workspace 只有两个 SQLite 表：`records` 和 `events`，`user_version=1`。计划、运行与报告按 kind/key 存储；截图、UI 树、录像和网络归档放到 `artifacts/<attempt>/`。程序不读取或迁移旧 schema。

## 平台边界

Android Driver 使用 Vela Helper 快速 UI 树并保留 adb 系统校验；iOS Driver 使用本地构建的 WDA；Harmony Driver 使用官方 UiTest。`Driver` 只包含启动、观察、动作、身份、日志、采集、Android 调试 WebView 和关闭。
