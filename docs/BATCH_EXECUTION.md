# 批次 Mock 回归

固定回归数据不需要逐条重新生成脚本、准备 PB 和建立设备连接。先保存经过审阅的 Plan 与 Scenario，再一次提交执行矩阵。Service 校验完整矩阵、验证冻结的 PB 文件，并预编译本批次需要的全部 Mock。任一 Mock 编译失败时，不派发设备动作。

每个输入可以引用预先保存的 `runtimeBindingId`。用 `vilox_runtime_bind` / `runtime.bind` 为已有 Plan 选择精确设备和现有代理；同一 Plan 可绑定不同运行环境而不改业务定义。借用代理要求登记的精确 `workerId`、`storePath`、`clientIp` 与已冻结 schema 匹配，释放后恢复原 peer Mock，保留监听器。

批次准备在精确设备归属内复用，但每个输入仍检查原生准备身份、安装与运行上下文。任何外部变化停止复用并阻止派发；检查失败或 unknown 不自动重放。每份报告包含不可变执行回执和声明业务覆盖。capture / probe 通过或只执行声明用例子集，都不能标成完整业务验收。

## 准备

一个 Plan 可以配不同的 Scenario；只有操作步骤或断言定义不同才需要另一个 Plan。Scenario 必须属于对应项目并绑定所选用例；Bilibili 的数据绑定断言仍根据本次冻结的 Scenario 编译。

多个请求使用同一个项目时，`plan.batch` / `vilox_prepare_batch` 接受 `{project?, requests: TestRequestInput[]}`，只冻结一次完整 PB 图，包括 imports。`requests` 的 `sourceIds` 使用已经导入的来源。

```sh
vilox prepare-batch --file PLAN_BATCH.json
```

已有 Plan 无需再次准备。新建 Plan 使用已经归属本工作区且 hash 一致的冻结描述文件时，只验证该文件，不再启动 schema 导出 Worker；可变 `.proto` 源码始终重新编译，不能用文件路径缓存代替 import 内容身份。

## 连续执行

`run.batch` / `vilox_run_batch` 接受普通 RunInput 组成的矩阵及明确的整体截止时间：

```json
{
  "timeoutMs": 300000,
  "cleanupTimeoutMs": 30000,
  "stopOnFailure": true,
  "environmentScope": "batch",
  "runs": [
    {"planId": "saved-plan", "deviceId": "android-device", "scenarioId": "saved-preset-a"},
    {"planId": "saved-plan", "deviceId": "android-device", "scenarioId": "saved-preset-b"},
    {"planId": "saved-ios-plan", "deviceId": "ios-device", "scenarioId": "saved-ios-preset-a"}
  ]
}
```

以上 ID 指已经保存的真实 Plan、设备和 Scenario，不是新建定义。实际 Search 用例需要审阅后的输入、提交、广告卡点击、Mock 命中和计费 click 断言；不能只检查前台身份就判定业务通过。

```sh
vilox run-batch --file RUN_BATCH.json
vilox batches BATCH_ID
vilox cancel BATCH_ID
```

同一设备按 `runs` 中的顺序连续执行，不同设备并发。整个批次保留设备租约和原生 Driver，不会在每个输入之间重启 WDA、释放设备或重设 Android 反向代理。每个输入仍重新校验 App 身份、运行环境和当前动作目标；不会缓存强校验结果来掩盖换包或页面变化。App 默认保持暖启动；`restartApp: true` 仍需显式设置。

`environmentScope: "batch"` 将环境设置归属到各设备的批次会话。连续相同的 `runs[].environment` 只应用一次，每个输入开始前仍从原生系统读回确认。遇到不同设置、未声明环境的输入或批次结束时，先精确恢复该组的原值，包括原本不存在的设置；不会把未声明的输入留在上一组环境中。各设备的原值独立。外部设置变动、应用失败或未完成的原生工作会停止后续派发，即使 `stopOnFailure` 为 false。恢复失败使批次无法通过并保留可重试的设备所有权。单例报告标记借用的 batch/group ID，实际恢复回执记录在批次时间线。

默认 `environmentScope: "run"` 保留原来的逐输入恢复合同。明确要求每例结束恢复环境的旧用例继续使用该作用域；允许整批共用环境的固定矩阵选择 `batch`。单次运行的环境生命周期不变，录像和强 App 身份验证仍逐输入独立。

每次激活只发送预编译 Scenario ID。代理在一个锁内切换该设备的配置并返回 `configurationRevision`、`captureGeneration`、`scopeGeneration`；相同 Scenario 重跑也开启独立窗口。原有在途请求继续使用原配置，新用例不会等待后台流量归零，也不会把旧请求重新标成新用例。报告、截图、流量文件和 verdict 仍各自独立。

Android 默认路由每台设备各有一个批次内的环回 Worker。LAN 共享监听器要求每个项目显式设置 `networkRoute.clientIp`，使用相同的监听配置、Profile 与 PB 图，并有有效的 token 或精确 allowlist。不同设备可以选择不同 Mock。不会接管已经被其他会话或常驻代理占用的端口。

网络 Worker 为整个批次保留；先完成的设备不会关闭仍在准备的另一平台所需的共享监听器。批次结束恢复它自己建立的 Android 系统代理／反向映射并关闭自己创建的 Worker。单次运行的原有合同保持不变；代码改动本身不切换外部常驻代理或手机设置。

## 结果与取消

结果返回每个输入的 index、设备、Scenario、reportId、attemptId、verdict 和耗时，以及未派发输入和最终清理状态；不会把所有 Plan、PB、UI 树或流量塞进一次返回。通过 `batch.get` / `vilox_batches` 读取运行中进度，按 reportId 读取和导出所需报告。即使用例各自通过，批次被取消、结果写入失败或最终清理失败时也不会报告整体通过。

`stopOnFailure: true` 在某个输入未通过后停止后续派发。设为 false 可以继续收集已知失败；未知动作结果、未知 Mock 激活结果和未完成清理始终停止后续派发。其他设备已派发的工作保留所有权，等待实际结束或保留待恢复资源，不重放动作。

整体 timeout 包含矩阵准备、设备分配、执行和结果写入的工作阶段。清理使用独立预算：各用例和各设备的收尾等待使用 `cleanupTimeoutMs`，网络 Worker 的原生停止另有终止预算；因此 `timeoutMs` 不是包含全部清理的响应时长上限。RunInput 没有显式清理预算时继承批次 `cleanupTimeoutMs`。原生调用超时并不证明设备已空闲：批次会报告 failed cleanup 并保留所属 session，通过 `vilox_cleanup` 重试。进程退出后的批次标记 interrupted，已有报告和失败记录保留。

`batch_started`、`batch_network_prepared`、`batch_run_started`、`mock_activation_requested`、`mock_activated`、原有 `action_intent`、`batch_run_completed` 与 `batch_finished` 提供统一时间线。可分别测准备时间、切换回执时间和首次输入时间，避免把 Agent 整理资料的间隔归入代理耗时。

## 条件等待与明确失败

已经审阅的固定用例应一次提交完整矩阵，批次结束后集中读取报告和做独立视觉复核。不要在每条输入之间新建脚本、开启 Debug 会话、重新冻结同一份 PB 或导出完整报告。新的业务条件和未解决的设备前提仍需先确认，不能为了连续执行重放结果未知的动作。

`wait_for` 可以声明 `failOn`。每个条件包含独立的 `id`、明确的 `description` 和 `selector`。执行器在同一张当前 App 观察中先检查可见的失败控件，再检查目标；明确失败会结束当前用例、保存观察 ID 和条件，并判为 failed。错误条件由测试作者审阅，Core 不内置某个 App 的报错文案。不可读取、屏幕外或其他 App 的控件不能建立失败；部分树只能依据实际观察到的正向条件，含否定过滤的条件仍要求完整作用域。网络连接失败不会自动重试搜索或其他动作。

```json
{
  "type": "wait_for",
  "selector": {"resourceId": "result_title"},
  "timeoutMs": 20000,
  "failOn": [{
    "id": "network_unavailable",
    "description": "当前用例声明的网络错误页已出现",
    "selector": {"resourceId": "network_error"}
  }]
}
```

上面的资源 ID 是 API 示例；实际用例使用被测 App 当前控件及已审阅的错误条件。等待截止时保留最后的目标、观察、候选与树错误诊断，不再发起一个预算为零的新读取。

等待 Mock 命中或上传到达时，可给 `mock_hit`、`network_count`、`event_count` 设置 `timeoutMs` 和可选的 `pollIntervalMs`，后者默认 250 ms。该能力只接受 `operator: "gte"` 和明确的正整数下界；证据到达后即可继续。事件仍要有明确请求 endpoint、数组路径、当前输入的标记及业务字段，完整请求可证明已上传的数量下界，无需等待无关响应结束。超时和晚到证据保留为未通过，不产生成功结果。

“恰好一次”“不超过一次”“零次”需要完整的声明观察窗，不能使用这种提前成功的等待。视觉检查仍按实际像素和独立 reviewer 验收；Mock 命中不代表计费服务已经处理成功。

代码入口使用同一合同：

```ts
await screen.locator({resourceId: 'result_title'}).waitFor({
  timeoutMs: 20000,
  failOn: [{id: 'offline', description: '声明的网络错误页出现',
    locator: screen.locator({resourceId: 'network_error'})}],
});
await network.expectMock('search', 1, {timeoutMs: 5000});
await network.expectEvents('https://example.test/events', '/uploads', 1, {
  operator: 'gte', filters: {'/marker': 'current-input'}, fields: {'/event': 'click'},
  timeoutMs: 5000,
});
```

## 耗时边界

`vilox_batches` 返回 `phase` 和 `timings`：`preparationMs` 包含矩阵校验、设备枚举、PB 与 Mock 准备；`executionMs` 包含设备分配、用例、报告建档和各设备收尾；`finalizationMs` 包含最终网络 Worker 关闭和结果整理；`totalMs` 是上述服务工作到最终结果保存前的总耗时。调用前的 Agent 准备和调用后的报告分析不包含在这些数字中。取消、准备失败和清理失败同样保留计时。

各输入保持独立的 `durationMs`；报告 trace 中 `locator_wait_started/completed/failed` 记录等待目标、错误条件和耗时，`assertion_samples` 的 `source: "network"` 记录网络采样及证据 ID，`report_persisted` 记录报告建档耗时。可据此区分服务执行、等待证据和 Agent 编排的时间。

同一验证阶段中相邻的即时 `ui_locator` 断言可共用一次新采集的快照；每项仍记录独立断言结果和同一证据 ID。涉及完整树的判据先要求该组完整采集；部分树、其他 App 或过期观察不能通过共享取得缺失证明。带等待预算或窗口的断言独立采样，网络/视觉检查和设备动作会打断共享。同阶段共享不复用上一动作阶段的快照，也不取消动作前的原生目标复核。纯网络最终检查不额外采集 UI。
