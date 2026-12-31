# Vilox 实现导航

供维护者和编码助手按任务进入代码。按入口和符号检索。先读仓库根的 [工作约定](../../AGENTS.md)。本页记录现有实现，[产品与架构方向](product-direction.md) 记录待做的设计决策。

## 五分钟定位改动

1. 用用户能触发的入口定位方法。Studio 的调用在 `studio/src/bridge.ts`，方法、参数、权限、CLI 和 MCP 名称查 [操作目录](../../contracts/generated/operations.md)。CLI 的启动、更新和本地状态等操作另看 `engine/cmd/vilox`。
2. 找到业务事实的写入点，再查调用者。例：运行页显示的失败可能来自尝试、矩阵聚合、后续复跑或证据缺失。先看工作区运行目录里的原始记录，再决定改哪一层。
3. 修改契约源和调用者。当前按单用户、整套升级设计，允许直接替换旧接口，同一次变更完成调用点、生成物、示例和文档迁移。真实数据如果要变形，先用副本验证读写、迁移与恢复。
4. 用真实入口验证结果。涉及异步操作时同时检查取消、目标切换、终态和清理。提交前查看相邻功能的历史提交和实际调用方，避免恢复已删机制。

```sh
rg -n 'run\.impact|ImpactFileRun|planImpact' contracts/schema.json engine/internal studio/src/features
git log -S 'CaseAppID' -- engine/internal/orchestrator
git log --follow -- engine/internal/orchestrator/run_files.go
GOWORK=off go -C engine list -m -f '{{.Version}} {{.Dir}}' github.com/vilox-io/vilox-device
```

## 批量执行维护入口

- `api/app_library.go` 和工作区内查询都走 `orchestrator.FindCases`。精确路径在加载 Worker 前筛选，跨工作区搜索在合并后统一分页。注册失败的编辑器可通过只读文件列表打开源码。
- `worker/src/visual-checks.ts` 解析源检查点，`runner-collect.ts` 绑定注册测试。`orchestrator/readiness.go` 根据包内 PNG、模型能力和 `model.MaxReviewImageBytes` 生成选择。常规执行用 `ready`，用户明确接受证书信任未知时改用 `includingUnconfirmedCa.ready`。作者通过 CLI 或 MCP 使用同用途的 `authoring` 选择。
- `contracts/schema.json` 的 `RunInput` 同时定义预检和普通启动。`studio/src/run-submission.ts` 的 `useRunSubmission` 负责新建运行、精准回归、用例和草稿的检查、失效和提交。保留 Engine 提供的用例、设备顺序和准确配对。`case.qualify` 以整文件和指定设备提交两次确定性执行。
- `run_files.go` 的 `selectedCases` 解析测试与逻辑应用，`scope.go` 的 `resolveCellTarget` 统一解析当前设备的实际应用、安装包和重置方式。`checkRunDependencies` 检查本地依赖，跟随构建的资源缺少明确来源时报告 `BUILD_INPUT_UNCONFIRMED`。插件解析和锁定修订在启动时完成。
- `orchestrator/run_pause.go` 在设备队列与暂停列表之间移交未派发格，`rundir.MoveBatch` 记录阶段数量。当前格完成、设备清理后才可继续。进程中断按归档中的执行记录和尝试目录区分已派发与未派发。
- `trace_facts.go` 读取尝试证据，`runanalysis.FailureFacts` 解释症状，`runanalysis.Groups` 负责分组和排序。`trace_difference.go` 在相同应用、用例和设备的 20 条历史候选中核对绑定与输入。`Runs.tsx` 对顶部复跑和组复验共用设备映射与提交。`currentRunInput` 让本机 `current` 和 `run.impact` 沿用原项目、显式场景和构建选择，解析当前源码、资源与安装包。`reproduce` 读取归档。`ImportedOrigin` 追溯导入来源，`run_replay_artifact.go` 校验目标应用的本地安装包。验证结果按文件和逻辑应用归属。
- `api/rpc.go` 在工作区快照前读取游标，`store/store.go` 在事件事务中裁剪窗口。`api/events.go` 处理全局与工作区游标。`StudioContext.tsx` 收到缺口后刷新订阅及相关查询，手动抓包连接独立，录制前缀用 `case.record.get` 查询。
- `netplane/capture_forward.go` 在 CONNECT 首字节确认协议后匹配解密范围。`CaptureRoute` 与 `CaptureRules` 根据编译后的拦截目标判断证书需求。`planCellCapture` 将结果与动态 HTTPS 声明 `network.requiresTls` 一起交给预检和执行。普通队列和录制前缀共用 `batchCapture` 申请及释放代理。`attempt_execution.go` 按尝试挂载路由，首次挂载前读取流量返回 `NETWORK_CAPTURE_NOT_STARTED`。
- `packaging/plugin.py` 将同一份 `skills/vilox` 打入 Runtime，`cmd/vilox/skill.go` 通过 CLI 帮助与 MCP 资源公开。用空状态的安装包核对发现、写入、单次调试和双次验证。
- `rundir.RerunStatus` 从运行记录和结果推导 `remainingCells`。`run.rerun` 在工作区归档锁内重查剩余格并创建子运行。`rerun_resolution.go` 的关联关系也用于 `retention.go`。自动清理按整组最近的完成时间和总大小选择，收藏保护整组。手动删除须明确选全，独立复审落盘与清理互斥。
- `rundir.Run.FinishQueued` 将同一批次在派发前做出的阻塞、跳过或取消决定一次落盘。已进入执行的尝试仍由 `Cell.BeginExecution` 和 `Cell.Finish` 分别持久化。并发验证要同时检查取消、暂停、磁盘失败与跨设备独立收尾。
- `replay-inputs.ts` 与 `visual-checks.ts` 复用每份源码的一次解析。前者提供导入、数据、Mock 和布局资源，后者按用例与回调定位检查点。跨文件调用沿 esbuild 解析的边关联，行号指向用例侧调用点。
- `casepkg.Collect` 在运行时冻结被引用的依赖，在发布时沿清单边界排除独立交付的包。`casepkg.OpenReference` 统一校验预检、用例预览与冻结输入读取的路径和 PNG 内容。`catalog.referenceChanges` 对照目标目录源声明的参考图与本地用例包。发布预览对比远端内容摘要，`catalog.publishStatus` 经当前工作区的目标源核对分支或合并请求。离线复核时向 `publish.Config.HTTPClient` 注入只在内存应答的客户端。
- 清理归档时，`rundir/retention.go` 最后删除 `run.json`，子目录删除失败后仍可再次清理。批次暂停后累计设备耗时，暂停期间仅增加本轮墙钟时间。

## 一次运行的数据流

```mermaid
flowchart TD
  UI[Studio] --> RPC[Engine API]
  CLI[CLI] --> RPC
  MCP[MCP stdio] --> RPC
  RPC --> Choose[选择工作区、应用、用例和设备]
  Choose --> Check[运行前检查]
  Choose --> Freeze[收集并冻结本次输入]
  Freeze --> Queue[每设备排队与批次占用]
  Queue --> Cell[格与尝试]
  Cell --> Lane[Worker 执行 TypeScript]
  Lane -->|attempt.op| Ops[Engine 操作和证据]
  Ops --> D[Vilox Device provider 与原生执行器]
  Ops --> N[网络代理与 Mock]
  Ops --> Log[运行目录]
  Log --> Matrix[矩阵、诊断与趋势]
  Matrix --> RPC
```

一个工作区可以包含多个逻辑应用。先确定逻辑应用的 `appId`，再按平台和设备类型选实际包。设备列表是实时发现，已准备、可操作、正在占用、画面可用是不同事实。Engine 负责产品内的调度，独立 Device 客户端持有自己的本地会话。两者共用 Device 提供的底层实现。

### 常改路径

下表内 Go 包路径相对 `engine/internal/`，前端路径相对 `studio/src/`，Worker 路径相对 `worker/src/`。符号比行号更适合跨提交定位。

| 任务 | 从哪里追 | 最容易遗漏的检查 |
| --- | --- | --- |
| 新方法、参数或权限 | 根目录 `contracts/schema.json` → `contracts/generate.py` → `api/rpc.go`、`api/dispatch.go`、业务 handler → CLI 的 `catalog.go`、`mcpserver/catalog.go`、`agentloop/policy.go`、Studio `bridge.ts` | 发现列表、直接调用、授权、工作区解析及结果类型分别验证，模型工具还有独立的能力范围 |
| 首跑、工作区、应用 | `features/home/FirstRunSetup.tsx`、`StudioContext.tsx` → `api/workspace.go`、`api/app_library.go` → `orchestrator/project.go` 的 `resolveRunApp` | 多应用、包级声明、设备类型、显式与默认配置冲突；授权要核对最终目标 |
| 用例、录制与补录 | `features/Cases.tsx`、`features/cases/RecordingDrawer.tsx` → `api/recording.go` → `orchestrator/case_scope.go` 的 `ExecuteRecordingPrefix`、`recording/` → Worker `outline.ts` | 录制前缀从原文件和用例包解析逻辑应用，`planMatrix` 选择实际目标，`CellJob.Target` 携带包名、制品和重置策略。运行绑定随临时运行目录释放 |
| 收集、动态资源、重放 | `orchestrator/collect.go` → `workersup/supervisor.go` → Worker `runner-collect.ts`、`project.ts`、`author.ts` → `casepkg/collect.go`、`archiveRunInputs`、`rundir/inputs.go` | 注册时动态引用、运行时字面量和场景有不同来源。核实现场文件变化后归档仍能独立执行 |
| 计划、精准回归与预检 | `features/RunImpact.tsx`、`RunLauncher.tsx` → `api/test.go` → `orchestrator/impact.go`、`preflight.go`、`run_matrix.go`、`run_files.go` | `cells` 省略表示展开矩阵；明确传空必须拒绝。用三用例、三设备只选三格验证预检和派发一致，核对项目、平台和既有同文件测试 |
| 启动、取消、复跑 | `StartFiles`、`RerunFileRun`、`rerunSelection`、`run_remap.go` → `run_queue.go` 的 `executeDeviceBatch` → `attempt_execution.go` 的 `ExecuteCell` | 区分使用原始输入的 reproduce 与当前输入的 current。检查排队中取消、设备重映射、并发复现和清理报告 |
| 设备准备、动作与预览 | `Preview.tsx`、`geometry.ts`、`features/Devices.tsx` → `api/device.go`、`authority/`、`devicestream/`、`orchestrator/ops.go` → Device 仓的 `session.go`、`providers/`、`device/` | 验证源设备、观测帧、旋转、缩放、目标应用和输入结果。手动控制与运行中动作的占用入口不同 |
| Worker 与执行器 | `workersup/lane.go` → Worker `worker-lane.ts`、`runner-attempt.ts`、`runtime.ts`、`operation.ts` → `attempt.op` → `orchestrator/ops.go` | 设备槽与 JS 进程生命周期不同；检查上一次的监听器、回调、取消及未决写入 |
| 抓包与 Mock | `features/Network.tsx`、`features/mock/` → `api/capture.go`、`netplane/capture.go`、`capture_forward.go`、`macproxy.go`；运行看 `orchestrator/scope.go`、`network_ops.go`、`flowmatch/` | 手动与批次的持有者、请求归属、打开与终止边界、HTTPS 信任和代理恢复分别核实。关闭后的观察记录应可重复核查 |
| 视觉验证与参考图 | `worker/src/agent.ts` → `orchestrator/agent_check.go` → `model/visual_review.go`。参考图收集、写入由 `casepkg/reference*.go` 管理，历史入口为 `orchestrator/run_review.go` 和 `features/RunStepReview.tsx` | 核对原步骤的图与树、参考图版本、各项判断、保护范围与未验证原因。首图建立和独立回归分别留证。 |
| 诊断、趋势、资产 | `rundir.Matrix`、`rundir.ApplyRerunResolutions` → `orchestrator/trace_facts.go`、`trace_difference.go`、`history_inputs.go`、`runanalysis/` → `features/RunIssues.tsx`、`RunTrends.tsx`、`RunQuality.tsx` | 单次尝试与汇总的区别、版本标识来源、缺证和清理失败、复跑目标与被恢复格的对应 |
| Agent、模型、任务 | `features/home/` → `api/agent.go` → `agentloop/loop.go` 的 `performTool`、`executeApproved`，`policy.go`、`model/`、`task/` | 预览参数、最终调用、操作者身份、模型输入、取消后回执和草稿引用同一动作 |
| 插件、资源、仓库 | `features/settings/CatalogSources.tsx`、`features/plugins/` → `api/catalog.go`、`catalog_ops.go` → `extensions/`、`resources/`、`publish/`、根目录 `sdk/plugin/` | 来源预览、安装计划、发布与卸载分别核对版本、实际目标、凭据归属、挂载和回滚 |
| 运行存储与清理 | `api/storage.go`、`api/run_manage.go` → `rundir/retention.go`；定时与手动清理共用 `Server.CleanupStorage` | 读策略失败、取消、固定、运行中、目录与 ID 不符、低空间。用临时归档演练 |
| 安装、更新和发布 | `runtimecontrol/`、`selfupdate/`、`handoff/` → 根目录 `packaging/plugin.py`、`device_runtime.py`、`release.py`、`acceptance.py` | 源码树、Device 模块、已安装文件、正在运行的 Engine、候选原包逐层核对。见[发布流程](../releasing.md) |

### 按调用者定位运行事实

| 需要回答的问题 | 生产者与消费者 | 复验方式 |
| --- | --- | --- |
| A、B · 为什么这一格被选中 | `planMatrix` 和 `impact.go` 共享 `currentProviders`。`runanalysis.Providers` 按平台提取声明，`Differences` 用于启动确认和影响分析，`Executed` 再结合实际步骤。`rundir.ReadAttemptSteps` 统一读取归档尝试 | 三台模拟器分别跑 OCR、模板、普通 UI。切换一种模型后分别检查 3/6、3/9、稀疏 1/3，随后检查 `run.triage` 和 `run.get --include-comparisons` 的原始原因 |
| C · 谁解释结果 | `layout.EvaluateRules`、`layout.EvaluateSnapshot` 消费同一帧。`flowmatch.InspectFlow` 判断请求，`Tracer` 保留匹配、未知与排除证据。`runanalysis` 计算分组、差异、版本与资产，资产清单由调用者提供 | 对照同一归档的分组顺序、尝试、证据缺口、独立复核、参考图版本 |
| D · 谁可以运行插件 | `extensions.Manager.PreparePlugin` 的实现位于 `plugin_source.go`，调用构建或制品准备。安装自检用空的临时目录。`extensions.Executor` 执行已绑定版本，`InvokePluginAction` 统一参数校验与端点收尾 | 切换工作区，分别损坏历史版本和活动包，核对安装自检没有工作区密钥、排队请求使用前校验、进程串行和关闭 |
| E · 取消时还剩什么 | `run_queue.go` 管理设备占用和 `batchCapture`，`ExecuteCell` 等待已派发动作，`EndCaptureAttempt` 冻结未决流量。`rundir` 保存最终结果与写入缺口 | 检查部分建立、其他程序接管、未决请求、取消中写入未知、相邻尝试回放和清理错误 |
| F、G · 如何关闭交互会话 | `workspace.update` 的 `agentDisabled` 受操作员约束，`agentloop.Service.StopWorkspace` 收尾。`model/protocols.go` 处理调用协议，`ProjectWebviewPort` 单独读取配置。`App.tsx` 和 `PluginActions.tsx` 按需加载 | 关闭后复查历史、直接 CLI 与 MCP、预检陈旧响应、显式授权的模型断言和同帧定位 |
| H · 报告能读什么 | `exportRun` 共享归档和选格规则。`rundir.Report` 输出 `sdk/types.RunReport`，`sdk/plugin/examples/` 提供 JUnit 和回环通知。发布经 `publish.Publish` 复核远端基线 | 旧归档导入往返、同名与多尝试、缺证、错误优先级、回执丢失和拒绝写入次数 |

### 检查受影响的格

从 `ImpactFileRun` 查 `archivedRegistration` 与 Worker 收集结果。沿用归档中的项目名称，按测试比较生效选项、断言预算和引用的网络规则，按格核对平台包与重置策略。用到相同项目默认值的测试可以有自己的覆盖值。`traceHistory.comparableCell` 使用同一比较逻辑核对参照。缺少注册快照时，预览会报错。

文件变化看 `inspectRunInputs`。场景由 `netplane.InspectRunScene` 编译，启用的响应影响全轮。显式的 `net.mock` 还可以单独引用暂停规则中的响应。根据 `casepkg.Collect` 收集的名称和响应判断受影响入口，动态引用无法定位时保留未知。运行诊断和资产列表读取文件与场景，精准回归还会重新收集 Worker 注册信息。

### 运行与设备的交接点

- `StartFiles` 对新运行收集一次。复现经 `ReadFrozenInputs` 校验原清单，在本次目录物化输入，`AdoptSnapshot` 使用私有副本。旧档缺少抓包目标时在首次复现冻结本次选择，后续复现沿用。收集器和发布预览共用 `worker/src/replay-inputs.ts` 的静态解析结果。共享结构在 `engine/contracts/worker.go`。
- `workersup.Supervisor` 维持设备串行槽。每次尝试拥有自己的 Node 进程，结算并等待退出后释放槽。步骤中写出后失联要保留未知效果，先查 `dispatchNative`、`webview.Manager.Execute` 的发送事实和 `step_trace.go`。取消后只清理批次已经接触的应用。
- Engine 选择目标并持有占用。Device 的 `providers.Prepare` 完成探测后发布绑定，`AgentRegistry.ReleasePreparation` 按设备和准备 ID 清理。处理 Android CA 状态时，读写使用同一用户的信任目录。模拟器上安装新版执行器后，切换宿主前先核对版本。
- `authority.Media` 每台设备共享一个生产者。预览消息包含头长、帧头和一份二进制载荷，输入使用原生尺寸。H.264 从配置和关键帧恢复，JPEG 保留最新帧。交互复核覆盖换向、切机、退出和慢订阅者。
- `planCellCapture` 固定环境、目标和规则。请求开始时 `requestRoute` 固定归属，`AttemptFlows` 区分在途请求与终态。排查录制窗口时先查 `firstSeq` 和 `seq`，再按 `flowId` 查本尝试的证据。网络细节被淘汰后，精确次数仍取自录制窗口。
- CLI 解析出单个 `runtimecontrol.Launch`。显式状态目录约束所选实例。更新先看 `RunsIdle`，再冻结准入并复查。登录项通过 `ExecActive` 执行当前安装，Engine、Worker 和 Studio 的位置来自同一清单。

### 交互确认与重新提交

- 文件编辑经 `case.read` 获取当前版本，`case.save` 用 `expectedVersion` 对照原文，新建用 `createOnly`。补录从 `recording.Target` 带回已读版本。前缀和插入使用同一套 Worker AST 语句边界，关闭抽屉用 `discard`。诊断与提交检查见 `case_scope.go` 的 `SaveCase`。
- 应用管理用 `workspace.update` 的 `applicationChange`，确认授权时用当前应用的范围指纹。网络环境写回经 `mutateWorkspace` 读取最新对象。模型编辑取 `model.get` 的 `revision` 作为 `expectedRevision`，换址后重新指定凭据。
- 复跑先按 `Plan.HasCell` 检查原配对，再检查映射后的会话设备。抓包按 Engine 的 `capture.owners` 事件判断占用和停止权限。MCP 按公开动作表解析，业务调用走受限端点，人工批准使用操作员入口。
- 发布凭据授权目的地与目录源分开配置。`publishPreview` 比对操作员看过的项目、分支、作者、远端基线和待写内容。若收到部分成功回执，先读回远端提交及分支，再处理未完成的步骤。

- 任务确认在 `task.resolvePlanChecks` 校验，`validateAuthoredChecks` 将生成的 AST 步骤与用户已接受的预期逐一比对。启动失败时删除本次创建的文件与 Mock，版本冲突保留后来的编辑。
- 插件采用 `PreparePlugin` 的源码范围和成品检查。挂载预览按输入别名处理，工作区保存由 `ApplyBindings` 提交实际保留的集合。作者字段和宿主注入字段看 `Action.Contract`，离线消费看 [SDK 指南](../../sdk/plugin/README.md)。

### Studio 与外部示例

- 在 `studio/src/ui/CodeEditor.tsx` 检查文档切换与撤销，在 `Drawer.tsx` 和 `Menu.tsx` 检查关闭后的焦点。在运行详情用 `Runs.tsx` 的 `focusStep` 复核直达链接和选中步骤的可见性，同时检查流量详情、耗时、树与截图。
- 首页事件从 `StudioContext.tsx` 到 `features/home/useHomeSessions.ts`。切换工作区或会话后让前一个请求完成，核对响应落点。Mock 编辑和重载在 Engine 的 `mockWriteMu` 下串行处理。
- 从 `features/settings/CatalogSources.tsx` 跟到目录预览与安装计划，分别检查来源只读、条目问题和整体失败。社区用例与插件由外部目录提供。Lab 的下载与升级见 `engine/internal/api/lab_release.go`，发版验收在 `packaging/acceptance.py` 核对源码、运行时与用例集合。
- 应用包在 `ensureRunDeviceAppFresh` 按设备批次交给 Device。鸿蒙同版本码的两个 HAP 也可能有不同页面。复核覆盖安装时要观察页面差异，单看安装后的版本码无法区分。

## 如何读一次失败

按 `workspaceId → runId → caseId/deviceId → attempt → step` 定位。第一个失败、最近一次和矩阵代表尝试可能不同。界面标题与列表位置只能用于展示。

- `runs/<runId>/run.json` 记录计划、环境与设备快照。先检查应用、设备、repeat、选中格和来源。
- `result.json` 保存逐次记录。API 的 `matrix` 提供格级结论。单独核对 `cleanupErrors` 与 `evidenceIncomplete`。
- `inputs/manifest.json`、`inputs/files/`、`inputs/snapshot.json` 和 `bindings.json` 分别回答文件、收集快照及绑定问题。运行时实际生效的配置也要核对。
- `<caseId>/<deviceId>/attempts/NNN/` 里按 `steps.jsonl` 的索引查截图、树、请求、日志和 `failures.json`。缺文件时记录缺口。业务内容、凭据和设备屏幕留在本机。

```sh
vilox --workspace WORKSPACE_ID run get --run-id RUN_ID
vilox --workspace WORKSPACE_ID run diagnose --run-id RUN_ID
vilox --workspace WORKSPACE_ID run triage --run-id RUN_ID --cell-id 'CASE_ID/DEVICE_ID' --attempt 1
vilox --workspace WORKSPACE_ID run impact --run-id RUN_ID
vilox --workspace WORKSPACE_ID run quality --limit 30
```

前 3 条用于查看记录，`run impact` 会收集当前 TypeScript 用例。分组是排查入口。只有具备明确引用、同一版本和可核实执行条件才可报告共同原因。

## 验证选择

在仓库根安装 Worker、Studio 依赖，再按改动面执行以下入口。独立检出使用已锁定的 Device 模块。联调本地 Device 时遵循[集成说明](../device-integration.md)。

```sh
npm --prefix worker ci
npm --prefix studio ci
GOWORK=off make regression
GOWORK=off make check
GOWORK=off python3 contracts/generate.py --check
GOWORK=off python3 scripts/check-layout.py
GOWORK=off python3 scripts/check-sdk-consumer.py
```

`make check` 已包含 `make regression`，按需要择一。布局与独立 SDK 检查使用干净的受控源码。构建、安装、设备运行和公开发布分别留证。Web 页面用有数据、空工作区和窄窗口验证，至少走一遍切换目标、取消、重新打开。实机与模拟器能力分别标明。

直接复查应用、选格和存储三条链路时，先构建 Worker。下面的集成检查使用临时工作区、实际 Worker 或实际存储。补录核对到目标包解析，设备动作仍须另行验收。

```sh
npm --prefix worker run -s build
GOWORK=off go -C engine test -count=1 -run '^Test(WorkerRunInputs|ProjectImpact|WorkspaceRetention)Integration$' ./internal/orchestrator ./internal/api
```
