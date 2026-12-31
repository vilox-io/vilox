# CLI 与 MCP

## 概念

Vilox 的核心是单进程的 Engine。CLI（`vilox`）和 MCP 共用 Engine 的方法契约，输出 JSON。CLI 还提供本机诊断、安装与服务管理命令。AI 宿主（Codex、Claude 等）通过 MCP 使用 Vilox，所以方法名、字段和错误码都按"能直接读懂"设计。

- Engine：持有设备连接、抓包平面、工作区、运行编排。安装 Runtime 后，CLI 和 MCP 在首次调用需要 Engine 的方法时按需启动，随后复用同一实例。
- CLI：`vilox <资源> <动作>` 调用一个方法，人机和脚本都适用。
- MCP：`vilox mcp` 在 stdio 上启动 MCP 服务，按资源分组暴露 Engine 方法。
- Studio：在浏览器里打开的工作台，使用同一套 Engine 接口。

首页会话是 Vilox 自己的移动验证任务 loop，不是通用 coding agent；Codex、Pi 等外部 agent 负责项目代码，需要验证时再通过同一套 CLI/MCP 调用 Vilox。完整边界见[产品边界](product-boundaries.md)。

平台工具从 `ANDROID_HOME`、`OHOS_BASE_SDK_HOME` 等环境变量发现；登录常驻服务会在 `vilox service install` 时把这些变量写入 launchd plist。

## CLI 用法

内建方法可逐字段传 `--key value`，也可用 `--json` 或 `--params` 传完整对象，两种方式互斥。数组和对象用 JSON 字面量，完整对象也可用 `@path` 从文件读取。`--workspace` 和 `--application` 等全局选择器可与两种方式搭配。插件投影命令的 `--confirm`、`--expected-version` 等控制参数与 `--json` 业务输入分层传递。

参数名从驼峰转为短横线，如 `deviceId` 对应 `--device-id`，也可简写 `--device`。`appId` 对应 `--app-id`，方法另有 `app` 构建描述时，`--app` 专用于该描述，其他方法可用 `--app` 简写应用 ID。`workspace set-data-scope` 使用 `--scope-application` 传单个应用的声明。

```sh
vilox run start --cases '["cases/example.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait
vilox run start --json '{"cases":["cases/example.vilox.ts"],"deviceIds":["DEVICE_ID"]}'
```

需要工作区的方法传 `--workspace WORKSPACE_ID`，或设一次环境变量：

```sh
export VILOX_WORKSPACE=WORKSPACE_ID
```

对滚动容器执行一次手势时，用 `device act` 的 `scroll` 动作，传入 `selector` 和手指滑动方向 `direction`。向上滑动会显示下方内容。

本机代填敏感字段时，向 `vilox device act --json @/dev/stdin` 提供含 `"action":"type"`、`"replace":true` 和 `"sensitive":true` 的参数。录制器会将这次输入标为跳过。请通过本机输入渠道提供值，避免把它写入会话、命令行参数或用例源码。回放前需要单独准备该输入。

帮助不是静态文本，是从契约生成的：

```sh
vilox help                # 全部命令
vilox help run start      # 单个方法的参数、必填性与说明
```

完整方法目录（Engine 方法 ↔ CLI ↔ MCP 工具的对照表）见仓库生成的 [contracts/generated/operations.md](../contracts/generated/operations.md)，本文不手写命令参考。

`vilox version` 查看 CLI 和已安装 Runtime 的版本；Engine 可连接时也会列出它的协议版本和 schema 哈希。`vilox status` 检查本机工具、Engine、设备与 Mac 系统代理。用 `vilox web open` 在浏览器打开 Studio。

升级 Vilox 用 `vilox update`。CLI 会下载当前平台的签名发布包、校验发布者签名后原地替换已安装的 Runtime；`vilox update --runtime DIR` 把本地构建的 payload 发布为已安装 Runtime。完整升级模型见 [packaging/upgrade.md](../packaging/upgrade.md)。

`--state` 指定本次命令使用的状态目录，`--socket` 指定连接的实例。只传 socket 时按该端点连接。显式指定 state 后，已运行实例的目录必须相符，否则返回 `RUNTIME_STATE_MISMATCH`。CLI 与 MCP 共用这套选择规则。

macOS 的登录服务使用 `vilox service install`、`vilox service status` 和 `vilox service uninstall` 管理。`service status` 查看 launchd 注册和运行状态，`vilox engine status` 查看 Engine 实例状态。安装登录服务前先等运行结束并停机。使用自定义目录时，安装时传入 `VILOX_RUNTIME_ROOT`、`--state` 和所需的 `--socket`。登录项保留这些路径，每次启动按当前选中的 Runtime 发布固定路径的 Engine，并使用同一构建的 Worker 和 Studio。此前安装的旧登录项请重新执行一次 `vilox service install`。

全新安装首次启动前，`vilox engine status` 会返回 `ENGINE_NOT_STARTED`。执行 `vilox engine start` 后可查看实例和运行版本。曾经明确停止的实例显示 `phase=stopped`。

主动执行 `vilox engine stop` 会取消活跃运行。要让运行自然结束，先用 `vilox run get --run-id RUN_ID` 或 Studio 确认终态。`--drain` 等待在途请求，`--wait` 等待进程退出并核对停机回执。

已选择工作区时，Studio 的「设置 → 环境变量」可增删工作区变量。CLI 使用 `vilox env vars get` 查看变量名和设置状态，使用 `vilox env vars set` 写入。Engine 使用的本机 SDK 路径由启动环境提供，详见[设备文档](devices.md)。

## 运行矩阵与历史

多应用工作区中，每次预检、调试及 `case.qualify` 都指定同一个 `--application`，MCP 用 `application`。用例已有应用声明时须与选择一致。`run.rerun` 的两种模式均沿用原格的逻辑应用，`current` 从当前工作区解析实际包。

`run start` 返回 `runId`。加 `--wait` 时，CLI 轮询 `run.get` 直到运行进入终态，但不会自动复跑失败格。等待被取消或连接中断时，错误回执保留启动时的 `runId`，`lastObservedRun` 是最近一次成功查询的详情，首次查询成功前为启动回执。用 `run get` 可继续查询。

```sh
vilox run start --cases '["cases/example.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait
vilox run get --run-id RUN_ID
```

`--repeat 2` 在同一格安排两次执行。两次之间退出被测 App，保留应用数据。用例声明重置策略时执行该策略。`run.get` 返回运行计划、逐次记录和结果矩阵。

`run start --scene <场景名或 ID>` 为本次运行指定 Mock 场景，只对本次运行生效，不改变工作区当前活动场景。省略时使用当前活动场景。

- `run` 是运行计划与来源快照，包含用例、设备、App、环境、场景、提交和运行时快照。重新打开历史运行读取归档时，不依赖当前工作区里的同名文件。
- `result.status` 是整个运行的状态。`result.cells` 是原始 attempt 行，同一格执行多次就有多行，`attempt` 从 1 开始。磁盘上的 `result.json` 用 `running` 记录正在执行的尝试，结束时将结果移入 `cells`。`run.get` 合并两者。若返回 `externalExecution: true`，运行由另一个 Engine 执行，需在发起端取消。
- `result.cells[].app` 给出该次尝试的逻辑应用、解析出的 `packageId` 和匹配的声明制品文件名。旧档无法核实时省略。矩阵和诊断分组成员使用代表尝试的绑定。
- 原运行有复跑结论时，`run.get` 和 `run.list` 都返回 `rerunResolution`。`result.status` 保留原始结论。叠加复跑后的 `status` 独立为 `passed`、`failed` 或 `unverified`。`originalFailures` 与 `recoveredFailures` 统计原始失败及其恢复数。`originalUndispatched` 与 `recoveredUndispatched` 统计首轮未派发和其中补跑通过的格数。`originalUnverified`、`recoveredUnverified`、`unresolvedUnverified` 和 `remainingUnverified` 分别记录原始无法判定、复跑后已验证、复跑仍无法判定和最终仍无法判定的格数。`recoveredCells` 列出已恢复格对应的 `caseId`、`deviceId`、复跑 `runId` 和代表 `attempt`。
- `matrix` 是每个 `caseId` 与 `deviceId` 组合的一行聚合。`attempts` 和 `passedAttempts` 给出尝试总数与通过数，其他字段来自矩阵选中的代表 attempt。同格既有通过又有失败时，聚合状态为 `unstable`；真实失败优先于 `unverified`，`unverified` 优先于通过。`deviceStats[]` 的 `unverified` 是独立计数，同时计入 `finished` 和 `total`。
- `result.attachments` 按 `<caseId>/<deviceId>/attempts/<三位 attempt>` 分组。`stepsBytes`、`flowsBytes` 和 `evidenceIncomplete` 描述选中 attempt 或整格的实时证据状态。
- `run.get` 传入 `includeComparisons: true`（CLI 加 `--include-comparisons true`）时，已结束的运行还会返回 `comparisons[]`：逐格给出 `caseId`、`deviceId`、`segment`、`providers` 和 `stable`，无法比较时在 `reason` 中说明原因；`deviceStats[]` 同时给出可比较批次的 `comparisonSegment` 或 `comparisonReason`。未结束的运行不返回比较分段。

运行和格共用以下状态。`queued`、`running` 不是终态，其余为终态。

| 状态 | 含义 |
| --- | --- |
| `passed` / `failed` | 通过或业务失败。 |
| `unverified` | 终态，证据或观察不足，无法判定通过或失败；默认复跑会选择它，不计入通过或失败。 |
| `unstable` | 同一格同时有通过和失败 attempt。 |
| `blocked` | 设备准备、应用安装、抓包或必要上游等前置条件未满足。 |
| `interrupted` | 执行所有权丢失或运行在收尾前意外结束。 |
| `skipped` / `cancelled` | 平台不适用，或由用户取消。 |

`cleanupErrors` 按设备记录 App、WebView、会话和抓包的收尾错误码。即使业务通过，也要核对该数组和证据缺失标记 `evidenceIncomplete`。

### 预检与失败分析

`run preflight` 在发起运行前检查所选测试、在线设备、依赖和主机磁盘空间，不准备设备、不创建运行。检查反映当前状态，不占用或预留设备。

```sh
vilox run preflight --cases '["cases/example.vilox.ts"]' --device-ids '["DEVICE_ID"]'
```

用 `vilox case list --collect true` 查看注册测试。已知文件时可加 `--path cases/shop/cart.vilox.ts`，仅检查和收集这份入口及依赖。通过 `--search cart --limit 20 --offset 0` 按标题、路径、测试 ID、检查点或参考图键检索。分页作用于跨工作区排序后的匹配结果，下一页增加 `offset`。省略 `limit` 时返回所有匹配项。

编译失败或没有注册测试的入口在文件行返回 `diagnostic`，可从编辑器定位后重新检查。每个测试的 `visualChecks` 给出检查点、调用行以及各平台实际选用的图片路径 `images`。在 Studio 的用例属性中预览。窄窗口可点「视觉检查」查看同一份清单。`invalidOn` 表示已存在但无法读取的图片，需修正原文件。

预检返回 `cells`（适用格按重复次数展开后的执行数）、`checks[]`、逐格 `readiness` 和 `confirmation`。`ready` 与 `authoring` 各含 `cases`、`deviceIds`、`cells` 三组选择。`confirmation` 记录本次核对的工作区、项目、场景、应用构建、逐格目标与提供者快照。每条检查给出 `code`、`level`（`ok`/`warning`/`blocked`/`unknown`）和 `message`，设备或用例相关项附 `deviceId`、`caseId`。磁盘检查报告 `availableBytes` 与 `referenceBytes`，参考用量取自最近一次以相同用例设备组合和重复数完整通过的历史归档 `referenceRunId`。Studio 的「新建运行」执行同一检查。可选的 `--scene` 检查本次指定的 Mock 场景。预检会核对工作区已启用的插件包。使用构建或提交定位应用时，在预检中传入与启动时相同的 `app`，缺失插件将标为阻塞。实际构建来源解析留到启动时执行。预检按用例与设备报告 `ready`、`blocked`、`unknown` 或 `authoring`，并附原因。静态检查失败的文件单独列出。运行时计算的 Mock、输入和外部服务仍需核实。查看 `case list --collect true` 的 `visualChecks` 可核对参考图键、源码行、已有图片的平台和本地创作资格。

`confirmation.scene` 记录预检实际选中的场景 ID，包括省略 `--scene` 时生效的活动场景。每个适用格的 `captureDigest` 用于比较抓包目标、有效网络环境、上游根证书、场景规则以及入口和共享函数静态引用的具名 Mock 响应。请原样传回该字段。场景切换或网络输入变化时，Engine 在创建运行前返回 `RUN_PREFLIGHT_CHANGED`。

### 仅运行就绪项

普通运行从用例包读取参考图。Studio 的主按钮在预检后只提交当前选择，运行用例和精准回归都使用准确的格配对。CLI 或 MCP 将 `ready` 中的 `cases`、`deviceIds`、`cells` 一起覆盖到原请求，保留应用、项目、场景和重复数，并把预检返回的 `confirmation` 交回 `run.start`。复用 `confirmation` 要求同一工作区、同一输入（`project`、`app`、`scene`）和同一配对：`confirmation.cells` 按顺序对应所选格，目标包、重置策略和提供者须与预检一致，否则返回 `RUN_PREFLIGHT_CHANGED`，需要重新预检。只提交 `ready` 子集时，按选中的 `caseId` 与 `deviceId` 过滤 `confirmation.cells`；按原请求运行全部格时原样带回 `confirmation`。空选择结束操作。

```sh
vilox --workspace "$WORKSPACE_ID" run preflight --json @request.json > preflight.json
if jq -e '.ready.cells | length > 0' preflight.json >/dev/null; then
  jq -s '
    .[0] as $request | .[1] as $report |
    ($report.ready.cells | map([.caseId, .deviceId])) as $chosen |
    ($request + $report.ready + {
      confirmation: ($report.confirmation | .cells |= map(
        select([.caseId, .deviceId] as $pair | $chosen | any(. == $pair))
      ))
    }) | del(.referenceDeviceId)
  ' request.json preflight.json > ready.json
  vilox --workspace "$WORKSPACE_ID" run start --json @ready.json
fi
```

设备信任状态无法查询时，`CA_READINESS_UNKNOWN` 保留为 `unknown`。如果这是唯一的不确定因素，预检会额外提供 `includingUnconfirmedCa`。它包含按原用例和设备顺序排列的两组选择：`ready` 用于普通运行，`authoring` 用于指定设备创作参考图。使用其中任一组时同样按选中的 `caseId` 与 `deviceId` 过滤 `confirmation.cells`。缺证书、设备忙、动态引用、模型未配置等其他问题仍需单独处理。重新预检后需再次选择。

用户明确选择包含这些格时，使用同一份报告中的 `includingUnconfirmedCa.ready` 或 `includingUnconfirmedCa.authoring`，并把 `confirmation.cells` 过滤为相同配对。

```sh
jq -s '
  .[0] as $request | .[1] as $report |
  ($report.includingUnconfirmedCa.ready // $report.ready) as $selected |
  ($selected.cells | map([.caseId, .deviceId])) as $chosen |
  ($request + $selected + {
    confirmation: ($report.confirmation | .cells |= map(
      select([.caseId, .deviceId] as $pair | $chosen | any(. == $pair))
    ))
  }) | del(.referenceDeviceId)
' request.json preflight.json > selected.json
if jq -e '.cells | length > 0' selected.json >/dev/null; then
  vilox --workspace "$WORKSPACE_ID" run start --json @selected.json
fi
```

`BUILD_INPUT_UNCONFIRMED` 表示有资源需要跟随被测包构建，本次仅能由插件在启动时解析。核对实际应用后，在请求中填写 `app.build` 或完整 `app.commit`，重新预检并沿用到启动。Studio 会在受影响的报告中显示构建依据。`case.qualify` 使用文件路径和设备列表，可以带上同一 `appId`、`app`、`project`、`scene`、`requireDevicesIdle` 和预检返回的 `confirmation`。`case.check` 的 `scopes` 来自实际注册的测试，整文件双次验证要求每台设备都适用。

### 暂停、继续与修复复验

`vilox run pause --run-id RUN_ID` 发出暂停请求。各设备完成当前格的所有尝试，释放日志、代理与设备。运行的 `status` 保持 `running`，`phase` 从 `pausing` 进入 `paused`。最后一格已派发时运行可直接结束。用 `vilox run resume --run-id RUN_ID` 在同一 Engine 沿用冻结输入继续排队。MCP 使用 `vilox_run` 的 `pause`、`resume` 动作，参数为 `{"runId":"RUN_ID"}`。

取消或重启后，`run get` 的 `remainingCells` 给出仍能补跑的格。Engine 按应用、用例和设备核对本地关联归档，排除已派发、其他复跑正在处理以及执行情况不明的格。首轮矩阵中的 `RUN_NOT_DISPATCHED` 保留当时的记录。执行下面的命令会在提交时重新核对范围，以原设备及冻结输入创建关联运行。

```sh
vilox run rerun --run-id RUN_ID --remaining-only true
```

MCP 使用 `vilox_run` 的 `rerun` 动作，参数为 `{"runId":"RUN_ID","remainingOnly":true}`。省略 `cells`、`deviceMap` 和 `mode`。剩余集合为空时返回 `RUN_REMAINING_EMPTY`。修复用例后，按诊断组指定 `cells` 和 `--mode current` 复验。首轮与复跑证据独立保存。

### 用例包的参考图交付

用例作者随包提交脚本、图片与清单。迁移已有用例时，作者可在本地包上显式传 `referenceDeviceId` 预检，只把 `authoring` 的非空格集合、同一设备 ID 和按该集合过滤后的 `confirmation` 交给 `run.start`。业务条件独立成立后才写入缺图，后续另跑一次验证。`requireExisting` 的检查需要单独提供可信参考图。`case.reference` 使用归档步骤中的 `expectedVersion` 更新已有图片，空版本只可在本地作者包中显式新建。

```sh
vilox --workspace WORKSPACE_ID catalog reference-changes --source-id SOURCE_ID
vilox --workspace WORKSPACE_ID catalog publish-status --source-id SOURCE_ID --merge-request 123
```

`catalog.referenceChanges` 刷新目标源并按用例包比较 PNG，可加 `--entry-id PACKAGE_ID` 限定一个包。返回的 `added`、`modified` 和 `missingLocal` 分别列出新增、修改和本地缺失的图片。先处理 `problem`，再用 `catalog.plan` 核对本次提交文件。`catalog.publishStatus` 用合并请求编号或完整提交 SHA 查询已有回执。两个动作都属于 `vilox_catalog`。

### 版本与资产

使用 `vilox --workspace WORKSPACE_ID run quality --limit 30` 或 MCP 的 `vilox_run`、`action=quality` 查看最近已结束的本地运行。默认 30 次，最多 100 次。导入的副本不参与汇总。版本按应用、平台和运行时声明的构建与提交分组，缺少标识的记录按运行分开。每个用例与设备组合计一格，混合结果归入不稳定，取消与中断计入未完成。缺证数与各状态有重叠。

`assets` 按应用和文件列出当前认证状态、窗口内最近一次运行和当时覆盖的用例数。输入变化、证据缺失、当前已移除、窗口内未覆盖分别展示。打开代表运行可检查归档，使用精准回归核实变化。需要长期保存的证据可以在运行管理中收藏。

### 精准回归

在原工作区执行 `vilox --workspace WORKSPACE_ID run impact --run-id RUN_ID`，或调用 MCP 的 `vilox_run`，action 为 `impact`。预览会收集当前 TypeScript 用例。默认只检查原文件，添加 `--include-workspace true` 可查找同一应用的新文件。

逐格查看 `items` 的选择原因和变更路径。正文、依赖或生效配置变化、上次待排查、未核实及新增的适用格会入选。移除和平台不适用的格只列出说明。参照运行只包含部分用例时，已知的未选同文件用例仍在原范围之外。

`options` 表示生效配置有变化，例如所选项目的默认超时、断言预算、测试引用的网络规则、抓包目标、实际生效的网络环境或当前设备的应用包。旧记录缺少冻结的抓包目标时，预览把对应格标为 `unverified` 并选入，首次使用新版本运行后即可按实测配置比较。活动场景与显式指定的场景均按实际启用的响应比较。按名称调用 `net.mock` 时，单独检查用例选择的响应。

参考图新增、修改或缺失时，`run impact` 根据检查点和平台选择受影响格。平台专属图优先，动态检查按文件保守处理。

当 `cells` 非空时，将返回的 `cases`、`deviceIds`、`cells` 和非空的 `appId`、`app`、`scene`、`project` 交给 `run preflight`，核对后用相同参数 `run start`，并把预检返回的 `confirmation` 随最终选择交给 `run start`；只运行就绪子集时按同样规则过滤 `confirmation.cells`。省略 `cells` 会展开整个矩阵，显式空列表会报错。项目来自原始收集快照。原项目被删除或注册清单不可读时，修正输入或显式新建运行。实际执行使用当前工作区内容，输入有改动时应重新预览。

### 运行诊断

`vilox run diagnose --run-id RUN_ID`（MCP 的 `vilox_run`，action 为 `diagnose`）读取已结束运行的归档，比较当前工作区和冻结输入。正文与依赖分别返回 `changed`、`unchanged` 或 `unknown`。设备和应用信息取自运行时快照。旧归档缺少版本时无法确认当前环境是否一致。

`groups` 按受影响格数降序排列，每组第一格为代表。用它的 `caseId/deviceId` 和 `attempt` 查看证据。相同现象可以有不同原因，先检查 `gaps`，再核实 `comparison` 指向的差异。检查历史运行不会执行用例或更新原结论。

`run triage` 解释运行中的一格，不调用模型、不改变结论。`cellId` 由完整 `caseId`（含 `#testId`）与 `deviceId` 用 `/` 拼接，`attempt` 从 1 起计数，默认读矩阵选中的代表记录。

```sh
vilox run triage --run-id RUN_ID --cell-id 'CASE_ID/DEVICE_ID' --attempt 2
vilox run triage --run-id RUN_ID --cell-id 'CASE_ID/DEVICE_ID' --compare-run-id EARLIER_RUN_ID
```

`--compare-run-id` 指定同工作区中较早的一次运行作对照；省略时从同一逻辑应用、用例 ID 和设备 ID 的最近 20 次已结束运行中寻找可比对的成功执行。稀疏计划只计算实际选中的格。参照格须具有完整的通过记录，且构建、运行时、环境、选项和冻结输入必须可比。首个差异步骤和失败步骤可能不同。

- `facts`：失败事实。`category` 分类为 `assertion`、`network`、`device`、`storage`、`execution`、`unverified` 或 `none`，`code` 是错误码，`step` 是引用步骤，`expected`/`actual` 是断言两侧的值，`nativeEffect` 标记该操作实际效果是否落到设备。
- `facts.authorFailure`：当失败未关联到操作步骤时，读取归档失败清单中与判定同码的首条用例异常。`stage` 是用例阶段（`beforeEach`/`body`/`afterEach`/`fixture`/`operation`），`index` 是该阶段内从 0 起的序号，与失败步骤号不是同一编号体系。`messageCode` 只在错误文本开头给出与 `code` 不同的严格错误码时出现，错误文本和堆栈不进入事实。
- `facts.precedingInput`：紧邻失败步之前一次原生输入的执行器回执。`step`、`action`、`effect` 记录执行侧交付事实，`bounds`、`point`、`matchCount` 是已解析目标的几何。仅当 `effect` 为 `applied` 时才有执行器完成输入的回执。接收方和页面变化需要另行验证。
- `facts.network`：有界的网络判定。`conditions` 是请求使用的匹配维度，`examined`/`matched`/`uncertain` 是判定计数，`candidates[]` 逐个候选给出 `outcome`（`matched`/`uncertain`/`rejected`）和排除它的 `dimension`（host、path、method 等）。
- `facts.observations`：折叠的观察窗口。`relation` 区分断言经 `toEqual` 的 `observations` 显式声明的引用（`declared`）与时间上排在失败之前但未声明的观察（`preceding`）。前序观察只表明时序，不构成原因。`aggregationGap` 说明窗口内各批次为什么不能相加（`missing`/`invalid`/`overlap`/`nonContiguous`/`differentConditions`）；`detailStep` 指向最近一条仍含候选证据的有效观察，否则是最近的有效空批次，其计数只描述那一步；`detailNetwork` 携带该单个原始批次的判定，重叠的批次不能累加。
- `facts.gaps` 与 `facts.nextCheck`：证据缺口和下一步建议。
- `comparison`：与对照执行的第一个可验证差异，`status` 为 `different`、`same` 或 `unavailable`，附带差异的 `field`、`before`、`after` 和步骤号。

MCP 在 `vilox_run` 工具中选择 `preflight` 或 `triage`，参数放入 `params`。

```json
{"action":"triage","workspaceId":"WORKSPACE_ID","params":{"runId":"RUN_ID","cellId":"CASE_ID/DEVICE_ID","attempt":1}}
```

自动对照先筛选同一逻辑应用、用例和设备的更早完成记录，再检查最近 20 条候选。输入清单与文件摘要、应用来源与构建、插件和用例包绑定、实际资源修订、运行时与环境都要一致，参照格每次尝试都要通过。`comparison.reason` 说明不可比原因。首个可见差异与失败步骤分开展示。`OBSERVATION_LINK_UNPROVEN` 表示尚无证据把早期差异归为失败原因。

### 历史步骤复核

从 `run get` 获取已结束运行的 `caseId`、`deviceId` 和尝试序号。将两项 ID 用 `/` 拼成 `cellId`。CLI 示例使用归档参考图和当时的实际画面，结果单独保存在原尝试目录。

```sh
vilox --workspace WORKSPACE_ID run review --json '{"current":{"runId":"RUN_ID","cellId":"CASE_ID/DEVICE_ID","attempt":1,"step":6},"expectation":"核对标题、按钮和显示的数量","useArchivedReference":true}'
vilox --workspace WORKSPACE_ID run reviews --json '{"frame":{"runId":"RUN_ID","cellId":"CASE_ID/DEVICE_ID","attempt":1,"step":6}}'
```

MCP 使用 `vilox_run` 的 `review` 和 `reviews` 动作，把上述 JSON 放入 `params`。省略 `useArchivedReference` 可检查单图，指定 `reference` 可选用另一步骤。默认由视觉模型提取描述，决策模型逐项判断。传入 `direct: true` 可用原图联合复核。原运行的断言结果和独立复核分别展示。

### 诊断运行耗时

Studio 的「运行 → 耗时」、CLI 的 `run get` 和 MCP 的 `vilox_run` 读取同一组毫秒数据。先看整轮耗时，再按设备、尝试和步骤定位慢点。

| 位置 | 口径 |
| --- | --- |
| `timingSummary.wallMs` | 从运行开始至收尾结束的实际时间。 |
| `timingSummary.automationMs` | 各设备批量耗时减去本机模型并发占用后的自动化执行累计。并行设备相加，因此可能超过整轮墙钟时间。 |
| `aiTiming.durationMs`、`aiTiming.cumulativeMs` 与 `aiTiming.intervals` | 前者是已完成模型审查时间区间的并集，表示并发墙钟占用；后者是逐次审查耗时之和，并发调用重复计入；`intervals` 保留排序后的原始区间。 |
| `deviceStats[]` | `batchDurationMs` 含准备和收尾，`durationMs` 覆盖首格到末格。`automationStats` 汇总通过和失败的每次尝试，给出样本数、P50、P95、最大值及最慢用例。 |
| `timings[]` | 每设备各阶段的累计时间和可用的逐次分布。阶段可能重叠。 |
| `result.cells[]` | 同一尝试的 `durationMs = automationMs + aiTiming.durationMs`。原始尝试保留重复执行的差异。 |
| `steps.jsonl` | `review.startedAt`、`review.durationMs` 和 `review.failed` 记录一次模型审查的开始、时长及服务结果。`aiTiming.requests` 按审查计数，`review.modelCalls` 逐次记录模型调用、耗时和可用的 Token 用量。 |
| `steps.jsonl` 中的 `evidenceTiming` | 有此字段时，步骤 `durationMs` 包含操作结束后用于取证和归档的 `evidenceTiming.durationMs`。两者之差为操作耗时，包含操作内部的采集和模型等待。 |
| `steps.jsonl` 中的 `transfers[]` | 每次原生观察记录等待响应头的 `waitMs`、读取响应体的 `readMs`、实际接收的 `receivedBytes` 和声明的 `expectedBytes`。等待包含设备端采集。字节数按传输编码计算。 |

`transfers[].stage` 的 `headers` 和 `body` 标明读取中断的位置，`headersStalled` 表示采集在调用截止前未返回响应头。调用方未设截止时间时，默认读取预算为 10 秒。条件等待自身到期记作 `waitExpired`。`bodyStalled` 表示收到响应头后连续 10 秒未读到新数据。`decode` 表示解析未完成，`complete` 表示已读完并解析。没有收到响应头时声明长度为 0，服务端未声明长度时为 -1。Studio 选中步骤后显示合计耗时和数据量，逐次明细随原始步骤导出。操作结束后的补采另计。

设备采集分项以毫秒为单位。`screenRead` 计量系统截屏调用，鸿蒙的系统调用包含 PNG 编码。Android 和 iOS 可单独测量 `screenEncode`。`responseRead` 计量响应体读取，`responseDecode` 计量协议解析，`archiveImage` 包含截图解码、缩放、JPEG 编码及写盘。读取响应体只覆盖响应头返回后的读操作。采集分项可能落在同一观察区间内。

失败诊断的 `evidence.deviceLogStatus` 指向日志状态文件。`recorded` 表示有日志，`empty` 表示采集期间无输出，`unsupported` 表示此设备不提供日志，`failed` 表示采集失败并带有原因码。非空日志的 `evidence.deviceLog` 指向实际文件，扩展名为 `.gz` 时可用 `gzip -dc` 读取。

`evidenceTiming.source` 标明证据来源。`operation` 使用操作所依据的观察，`postOperation` 在操作返回后另行采集，`checkedTree` 表示后续采集失败时保留了断言读取的树。检查 `evidenceError` 和文件引用可确认实际保存结果。补采画面只能说明补采时的状态。缺少来源字段的旧记录无法据此推断采集时机。

模型等待从证据组装完成后的调用开始，覆盖响应解析及格式校验。截图、界面树、证据准备与写盘归入自动化。模型判定业务失败时，断言失败，AI 服务调用仍算成功。服务拒绝、超时或无效输出计入 `aiTiming.failures`。服务返回 HTTP 错误时，步骤中的 `review.httpStatus` 记录状态码。执行中的 `aiTiming.inFlight` 表示正在进行的审查数，完成后计入分布。单格、单设备和整轮都同时保留调用累计 `cumulativeMs` 与并发墙钟占用 `durationMs`：后者按时间区间并集计算，单次延迟按独立样本统计；自动化耗时只扣除并发占用 `durationMs`。

完整导出包含 `result/timings.json`，单格导出只携带对应尝试和步骤。旧记录缺少计时字段时，AI 耗时未知。可用下列命令定位最慢的自动化尝试。

```sh
vilox run get --run-id RUN_ID | jq '[.result.cells[] | select(.automationMs != null)] | sort_by(-.automationMs) | .[:10] | map({deviceId,caseId,attempt,durationMs,automationMs,aiTiming})'
```

### 复跑、查看历史源码与导出

复跑创建新运行，原运行的 `status`、attempt 和证据保持不变。

```sh
vilox run rerun --run-id RUN_ID
vilox run rerun --run-id RUN_ID --mode current
vilox run rerun --run-id RUN_ID --cells '[{"caseId":"cases/example.vilox.ts#TEST_ID","deviceId":"DEVICE_ID"}]'
```

默认的 `--mode reproduce` 使用冻结的 Worker 快照、用例源码、数据、参考图、Mock、场景和资源修订。`--mode current` 读取当前工作区的源码、插件、安装包及资源。本机运行沿用原项目、显式场景和构建选择。原运行省略场景时使用当前活动场景。导入的运行及其派生复跑按本机配置解析目标应用。两种模式都沿用逻辑应用、重复次数、顺序和种子。

复现时，业务插件须同时具备当前工作区授权和可核验的冻结制品。禁用或移除插件后，新运行排除该绑定，使用它的动作返回 `PLUGIN_NOT_BOUND`，独立 UI 格可以继续执行。已授权插件缺少归档制品摘要时返回 `RUN_REPLAY_BINDINGS_MISSING`。

同时省略 `cells` 和 `remainingOnly` 时，复跑矩阵中所有 `failed`、`unstable`、`unverified`、`interrupted` 或 `blocked` 的格。组复验只提交该组的配对。`caseId` 使用运行中显示的 `路径#testId`。原设备离线时，可通过 `deviceMap` 显式选择同平台、同类型的本机设备，`cells` 仍传原设备 ID。

收藏会保护整组归档。手动删除需要选全原运行、复跑和补跑记录，`RUN_RELATED_ARCHIVES_REQUIRED` 会列出未选中的关联 ID。

整次运行结束后才能导出复现包。排队、执行或收尾期间请求导出会收到 `RUN_NOT_FINISHED`。整包保留原运行结论，指定 `cells` 时按所选格的全部尝试重新汇总结论，并保留涉及设备的清理错误。

`run export` 返回 `.vilox.zip` 的本地 `path`，其中包含复现所需的运行计划、冻结输入、绑定、内联资源内容和结果证据。省略 `cells` 时导出所有结果格。指定时传至少一组 `{caseId, deviceId}` 对象，字符串或混合数组会被拒绝。各次执行的步骤、截图、界面树与附件随包导出。设备日志和流量摘要仅随未通过或缺证的执行导出，流量正文保留在本机。

```sh
vilox run export --run-id RUN_ID
vilox run export --run-id RUN_ID --cells '[{"caseId":"cases/example.vilox.ts#TEST_ID","deviceId":"DEVICE_ID"}]'
vilox run import --file path/to/run.vilox.zip
```

导入将归档恢复到当前工作区的 `runs/<全新本机ID>/`，返回新的 `runId`、归档来源 `sourceRunId`、`caseIds` 和 `mocks`。内联资源随包恢复。Git 引用和插件仅保留精确锁，目标环境须具备对应提交与已安装插件。导入不安装插件，也不启动复跑，不执行设备操作或代理写入。返回的 `runId` 可直接传给 `run.rerun`。MCP 使用同一个 `vilox_run` 工具，对应 action 为 `get`、`rerun`、`export` 和 `import`，字段与 CLI 相同。

`run report` 读取已结束运行的版本化报告视图 `RunReport`（`version: 1`）；未结束的运行返回 `RUN_NOT_FINISHED`。省略 `cells` 时覆盖计划中的全部格，指定时按 `{caseId, deviceId}` 精确选择并包含所选格的全部尝试。每个格给出原状态、耗时、脱敏 `errorCode`、`evidenceIncomplete`、`cleanupErrors` 与全部尝试，尝试内只携带相对证据引用，不暴露工作区根路径、断言正文或文件句柄；读取报告不会写入归档或触发对外通知。仓库提供两个独立示例：JUnit 导出消费者 [sdk/plugin/examples/junit](../sdk/plugin/examples/junit/README.md) 只从标准输入读取这份报告 JSON 并输出 JUnit XML，不打开运行目录或访问网络；受控通知示例 [sdk/plugin/examples/notify-loopback](../sdk/plugin/examples/notify-loopback/README.md) 用 `plugin.invoke` 的 `guard: "confirm"` 动作，在操作员确认后逐收件人投递一次，不重试未知回执。MCP 的 `vilox_run` 对应 `report` 动作。

运行结果写入失败会在 `run.get` 和 `run.list` 的 `archiveError` 中标记 `RUN_RESULT_WRITE_FAILED`。已完成的尝试保留原始结论。请对照计划次数、实际尝试与证据完整性检查归档。

### 实时事件与录制

`workspace.list` 返回的 `asOf` 是读取工作区前的事件游标。订阅 `/v1/events?after=序号`，重连时传入已消费的 `Last-Event-ID`。省略游标从保留窗口起点读取。显式游标过期时，`engine.events.gap` 提醒客户端重读当前状态。Engine 每写入 512 条事件裁剪一次，保留最近 16,384 个序号范围，重启时清空实时事件。运行历史保存在工作区的 `runs/` 中。

录制前缀仍在准备时可用 `vilox case record get --recording-id RECORDING_ID` 查询 `preparing`、`recording` 或 `failed` 及错误原因。

## 退出码

RPC、传输和参数错误的输出是 JSON（`error.code` + `message`），退出码按错误分类：64 是用法/参数类，77 是权限类（`FORBIDDEN`/`HUMAN_REQUIRED`），130 是取消，69/70/75 是 Engine 与运行状态类。完整错误码见 [troubleshooting.md](troubleshooting.md)。

「device act」派发失败时会返回 RPC 错误。请读取错误码及可用的执行结果（error.data）。结果为 unknown 时，先核对设备实际状态，避免重复输入。「device prepare」返回 ok=false 或「case record stop」返回 saved=true 且缺少有效 path 时，CLI 保留原始结果并返回 69。

用 `case.save` 新建文件时指定 `createOnly: true`，同路径已存在会返回 `CASE_ALREADY_EXISTS`。编辑和补录已有文件时，传入所依据的 `case.read` 或 `case.save` 结果中的 `version` 作为 `expectedVersion`。文件已被修改或删除会返回 `CASE_VERSION_CONFLICT`，需要保留本地编辑并重新核对。补录可用 `case.record.stop` 的 `discard: true` 取消，`saved: false` 表示没有写入。

## 探索与回放的启动参数

在「设置 → 工作区与应用」中为使用可重置测试数据的应用开启「自主探索」。本机操作员也可以运行 `vilox workspace list`，核对目标工作区的应用包名、后端来源和网络环境。将以下示例中的 `FINGERPRINT` 换成该次结果中对应 `appId` 的 `automationScopes[].fingerprint`。

```sh
vilox --workspace WORKSPACE_ID workspace set-data-scope --json '{"application":{"appId":"shop","enabled":true,"fingerprint":"FINGERPRINT"}}'
vilox --workspace WORKSPACE_ID workspace set-data-scope --json '{"application":{"appId":"shop","enabled":false}}'
```

单项开启或关闭只影响该应用。整体替换授权列表时传入 `applications` 数组，每项包含已核对的 `appId` 和 `fingerprint`。范围变化会返回 `WORKSPACE_DATA_SCOPE_CHANGED`，请重新核对。用 `{"clear":true}` 清空授权。

`workspace.update` 的 `agentDisabled: true` 关闭当前工作区首页 Agent 的交互式回合：该设置只接受本机操作员，已有的进行中交互会话会被停止，界面隐藏新的会话推进入口。归档历史仍可只读查看和取消，模型配置、手动调试、用例中的显式模型断言（如 `ctx.agent.check`）以及 `run.get`、`run.report`、`run.diagnose`、`run.triage` 等只读运行证据各自独立，不受该开关影响。

`agent.get` 的 `draftAvailability` 表示当前轨迹能否生成用例。用 `agent.evidence` 读取同一工作区和会话下的截图、界面树或 DOM 快照，参数为 `sessionId` 和 `evidenceId`。保存新用例时，把原始 `agent.draft` 参数及返回的 `sessionRevision` 放入 `case.save` 的 `draftRequest`，并设置 `createOnly: true`。在 `case.read` 返回的 `draftOrigin` 中可查看该版源码对应的探索来源及是否经过编辑。

在已准备的设备上，`app.launch` 支持字符串映射 `arguments` 和鸿蒙入口 `abilityName`。若需要在模型第一次观察前启动应用，给 `agent.create` 提供 `liveOnly: true`、逻辑 `appId`、固定的 `target.deviceId` 和 `target.app` 包名，并将启动参数放在 `launch` 下。仅使用可写入测试记录的非敏感参数。

每次回放需要不同的账号、实例或运行标识时，在生成草稿的高级选项中填写启动模块，例如 `./fixtures/launch`。CLI 和 MCP 对应参数为 `agent.draft` 的 `launchFixture`。模块路径相对生成的用例文件解析。模块导出名为 `launch` 的 fixture，在每次尝试开始时准备数据并启动目标应用。

```ts
import { randomUUID } from "node:crypto";
import { fixture } from "@vilox/test";

export const launch = fixture<string>("launch", async (context, use) => {
  const runId = randomUUID();
  await context.app.terminate();
  await context.app.launch({ arguments: { runId } });
  await use(runId);
});
```

草稿以 `await context.use(launch)` 替换轨迹开头的启动动作。此选项要求轨迹仅有一次启动且它是第一个执行步骤。请核对草稿的预期值与应用归属。保存并检查后，用 `run.preflight` 选择就绪项单次调试。整份确定性用例可用 `case.qualify` 连续验证两次，含模型检查的用例使用 `run.start`。

如果探索中途由人接管了输入，可以在对应的检查时点添加「本机步骤」。例如，用例需要在点击提交前填入测试密码时，选中填写前的那次观察，指定模块 `./fixtures/sign-in`。CLI 和 MCP 在 `agent.draft` 中传入 `localSteps`，其中的 `observationId` 来自这次会话的观察调用。

```json
{"localSteps":[{"observationId":"call_example","module":"./fixtures/sign-in"}]}
```

模块相对于生成的用例文件，导出 `apply(context)`。生成的用例先执行该时点的断言，再调用这个函数。每个时点可指定一个模块。模块源码会随运行包归档，密码从工作区的秘密变量读取。

```ts
import type { TestContext } from "@vilox/test";

export async function apply(context: TestContext) {
  const value = process.env.QA_PASSWORD;
  if (!value) throw new Error("请配置 QA_PASSWORD");
  await context.ui.locator({ id: "password" }).fill(value);
}
```

## 任务规划输入

`task.plan` 的 `text`、`issue` 和 `mr` 当前都只是文本输入，会作为检索查询和模型提示文本使用。Vilox 不会读取需求单、拉取 MR、读取变更文件或绑定提交；传入编号或链接字符串也不代表已读取对应来源。需要让计划参考需求或 MR 内容时，请粘贴相关原文。Studio 的「AI 修改」当前只通过 `text` 提交输入。

把新建和复用用例分成不同的测试点。计划引入新用例或 Mock 规则时，核对计划后向 `task.start` 提交 `confirm: true`。在 `confirmations` 中按 `pointId` 为缺少依据、依据为 `user` 或仅有需求或知识引用而缺少摘录的新测试点提供 `expected`。复用用例可以只带引用。每个仍为 `suggested` 的检查必须恰好出现在 `acceptedChecks` 或 `rejectedChecks` 之一。首次接受时可用 `checkReviews` 修改预期。

启动失败后用 `task.get` 回读。已确认的预期和检查决定可省略或原值重提，需要改判时请重新规划。每份新用例在发布前按 `checkId` 核对实际断言的类型和预期。启动失败时，任务按 `case.save` 返回的 `version` 和 `mock.save` 返回的 `hash` 分别执行带 `expectedVersion` 的 `case.delete` 和带 `expectedHash` 的 `mock.delete`，保留并报告期间被编辑的内容。

## MCP

启动方式：

```sh
vilox mcp
```

在宿主中看 `tools/list` 返回的工具与参数。`vilox_device` 负责设备准备和观察，`vilox_case` 管理用例，`vilox_run` 运行用例和读取证据，`vilox_capture` 和 `vilox_mock` 负责抓包与 Mock。`vilox_catalog` 用于浏览目录源和条目、生成并应用计划（发布与可执行插件的安装、升级仅限本机操作员）；`vilox_plugin` 用于查看和调用已安装插件的动作。完整映射见[操作目录](../contracts/generated/operations.md)。

MCP 的工具发现和调用共用契约中的公开映射，只投影带 MCP 映射的方法和动作（例如 `plugin.install` 与 `context.publish` 不在 MCP 工具中）。实际业务请求使用受限套接字，以 MCP 身份连接 Engine，调用仍受方法与权限检查约束。

`agent.approve` 和 `workspace.setDataScope` 由本机操作员在 Studio 或 CLI 完成。会话代填 `agent.localInput` 通过 Studio 提交。`plugin.install`、`context.publish`、带 `confirm: true` 的 `plugin.invoke`、发布或安装/升级可执行插件的 `catalog.apply`，以及修改 `workspace.update` 的 `agentDisabled`，同样只接受本机操作员，MCP 调用返回 `HUMAN_REQUIRED`。MCP 宿主遇到等待确认或代填的会话时，应交给用户处理。

用 `vilox_app` 查看模拟器上的已装应用时，工作区选择器与 `action`、`params` 同级。

```json
{"action": "list", "workspaceId": "WORKSPACE_ID", "params": {"deviceId": "DEVICE_ID"}}
```

`action` 通常是方法去掉资源前缀后的名字（如 `vilox_case` 的 `record.start`）。`lab.install` 在 `vilox_workspace` 下使用 `install-lab`；`workspaceId` 和 `application` 只对当次调用生效，不会跨调用记忆，每次调用都要重新传入。每个工具输入 schema 里的 `oneOf` 按 action 给出各自的参数契约。

MCP 遇到设备动作失败时返回 isError=true。通过 structuredContent 读取与 CLI 一致的错误详情。设备准备失败或录制结束后缺少有效路径时，structuredContent 保留原始结果。

### 接入 Codex

在项目或全局 MCP 配置里登记（仓库 `.mcp.json` 即一例）：

```json
{
  "mcpServers": {
    "vilox": {
      "command": "vilox",
      "args": ["mcp"]
    }
  }
}
```

`vilox` 需在 PATH 中，或写成绝对路径。运行 `vilox help` 可找到本机 Runtime 自带的 `SKILL.md`。MCP 宿主通过 `resources/list` 发现同一套说明，用 `resources/read` 读取 `vilox://skill` 及 `vilox://skill/testing`。这两个资源可在创建工作区前读取。

### 接入 Claude Code

同样以 stdio MCP 方式登记（Claude Code 的 `mcp add` 或 settings 里的 `mcpServers`），命令与参数同上：`vilox mcp`。

### 排障

工具调用先查 `isError`、`structuredContent` 和 `content`。JSON-RPC 请求错误查看 `error.code` 和可用的 `error.data`。输入、安装等操作的派发结果未知时，先查会话、设备状态和已有证据，避免重复执行。
