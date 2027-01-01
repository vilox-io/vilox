# 工作区、运行产物与趋势

Studio、CLI 和 MCP 通过同一套 Engine 契约读写工作区和运行数据。验收场景见[验收记录](acceptance.md)。

## 工作区

工作区分托管和外部登记两类。

| 类型 | 创建方式 | 根目录 | 文件所有权 |
| - | - | - | - |
| 托管 | `workspace.create` 不传 `root` | Engine 状态目录下的 `managed/workspace-*` | `workspace.remove` 可选择删除整个目录 |
| 外部 | `workspace.create` 传入已有项目 `root` | 用户给定的项目目录 | 移除时只删除登记，项目文件保留 |

创建和彻底删除前会解析符号链接，并检查工作区根之间不能互相包含。托管工作区的彻底删除还要求根目录是 Engine `managed/` 的直接子目录。

工作区名称是显示属性。`workspace.update` 可以重命名、修改被测 App 和抓包范围，不移动项目目录。

`workspace.preview({workspaceId})` 返回 `workspaceId`、`root`、`managed`、`cases`、`mocks`、`runs`、`flows`、`bytes` 和 `busy`。各计数为整数。

| 字段 | 口径 |
| - | - |
| `cases` | `runs/` 之外、路径非隐藏且不在 `node_modules/` 中的 `*.vilox.ts` 文件数 |
| `mocks` | `mocks/` 下以 `.mock.json` 结尾的文件数 |
| `runs` | `runs/` 的直接子目录数，排除隐藏目录 |
| `flows` | Engine 当前抓包缓冲区中该工作区的实时流数量 |
| `bytes` | 托管工作区统计目录内全部普通文件。外部工作区只统计 `runs/`、`mocks/`、用例文件和根目录 `vilox.config.ts`。符号链接不计 |
| `busy` | 存在运行、抓包、录制、任务或未结束的 Agent 会话 |

`workspace.remove({workspaceId, deleteFiles})` 默认只移除登记。`deleteFiles=true` 仅适用于托管工作区，并在提交前检查最后一个工作区和忙状态。最后一个普通工作区返回 `WORKSPACE_LAST`。受管的 Lab 示例工作区允许单独移除，即使它是唯一的工作区。启动、重启和升级都不会自动创建或恢复 Lab；只有用户显式通过 `lab.install` 或 Studio 安装入口才会重新创建。占用期间返回 `WORKSPACE_BUSY`，对外部工作区彻底删除返回 `WORKSPACE_NOT_MANAGED`。

托管目录彻底删除采用两阶段提交。先把项目目录改名为 `managed/removing-*`，再删除登记。登记提交前失败会恢复原目录。登记提交后若最终文件删除失败，工作区已不可见，残留目录留在 `managed/` 下，调用返回 `WORKSPACE_FILES_DELETE_FAILED`。

## 工作区迁移

`workspace.export({workspaceId})` 返回 `{path}`，ZIP 写入 Engine 的 `exports/`，权限为 `0600`。归档清单版本为 `1`，保存名称、App 映射、后端来源、抓包范围和系统弹窗的 `manual` 标记。默认的 `accept` 策略无需写入清单。

归档包含用例、已安装用例包的 `case.json` 及清单声明的文件（包括独立正式基线）、Mock 与场景、根目录 `vilox.config.ts`，以及用例和配置可静态解析到的依赖文件。导出排除 `runs/`、`node_modules/`、`.vilox/`、隐藏路径，以及密钥、证书和描述文件扩展名。导入接受的清单文件总量上限为 2 GiB。

`workspace.import({path, name?})` 校验清单、路径、文件大小、额外文件和符号链接，总是创建一个新的托管工作区，源工作区保持原状。未指定名称时使用清单名称。导入不覆盖已有工作区，不自动安装或运行 App，也不建立代理会话。

导入回执的 `missingCaseBindings` 会列出需要在目标工作区重新选用的用例包 ID。运行未绑定的包会返回 `CASE_BINDING_NOT_SELECTED`。旧版散文件归档仍按散文件读取。

工作区迁移不携带运行历史、插件选择、完整环境变量、允许 App、设备映射、资源绑定、自主探索授权和设备准备状态。依赖发现通过源码字符串引用的正则扫描完成，覆盖常见 `import`、`require`、`asset`、`data.json`、`data.csv` 和 `context.net.replay` 用法。运行复现包使用独立的 `run.export` 和 `run.import`，与工作区迁移是两条链路。

## 设备组合

设备组合是 Engine 全局的操作员偏好，保存在 Engine Store，不绑定工作区。后端保存组合名称和非空、去重后的设备 ID。同名保存覆盖原组合。

分组保存静态设备 ID，不连接设备，也不创建或保留离线设备。应用组合时，Studio 只选择当前存在且可执行的设备，缺失、离线和未准备设备会跳过，并显示跳过数量。

编辑组合时，当前设备清单中不存在的 ID 会从草稿移除，保存后从组合中消失。设备组合不进入工作区导出，也不参与工作区删除。

## 存储管理

存储策略是 Engine 全局设置，默认保留 7 天、容量上限 10 GiB。保留天数允许 1 至 3650，容量下限为 1 MiB。Engine 启动时执行一次清理，之后每小时执行一次。`engine.storageCleanup` 可立即执行同一策略，`engine.storageStatus` 只扫描并返回当前状态。

扫描范围是所有登记工作区的 `runs/` 直接子目录。工作区 `runs/` 根必须为真实目录，符号链接不跟随。多个登记指向同一个物理 `runs/` 时只计一次。

占用字节按运行目录内普通文件递归求和，符号链接不计。运行详情中的分类按附件、`step-*.jpg` 截图、`tree-*.json` 界面树、`flows.jsonl` 或 `flows/` 流量、`*.log` 日志和其余文件依次归档。

自动清理将原运行和它的所有复跑、补跑视为一组。组内所有运行均已结束、可读且未被收藏或占用时才可清理。整组最近的 `finishedAt` 早于 `now - retentionDays × 24h` 时过期。容量超限时按各组最近的结束时间从早到晚清理。组中有结束时间无法核实时，只在容量清理中排在有时间记录的组之后。

最近一次清理会记录评估时间、删除运行数和释放字节。周期清理即使删除数为零也会更新该记录。

`run.manage` 支持 `list`、`pin`、`unpin` 和 `delete`。手动删除会在执行前检查整批目标。只选中一部分关联记录时，`RUN_RELATED_ARCHIVES_REQUIRED` 列出还需一并选择的运行 ID。Studio 可在删除预览中补选并检查总大小。保留项超过容量上限时，实际占用可以高于上限。

## 运行时长

| 指标 | 计算口径 | 缺失或实时行为 |
| - | - | - |
| 运行墙钟 | 运行中按 `startedAt` 到当前时间。结束运行按 `startedAt` 到 `finishedAt`。结束时间支持纳秒精度 | 运行中缺少 `startedAt` 时从 `createdAt` 起算。结束运行的汇总字段缺少时回退 `result` 字段。仍缺少有效时间时不显示 |
| 单次 attempt | 从 `BeginExecution` 到 `Finish`，包含执行准备、用例执行和 attempt 收尾 | `durationMs` 以毫秒记录 |
| 格耗时 | 排队格不计时。运行格从开始时间滚动到当前。终态格优先使用结束减开始，其次使用 `durationMs` | 缺少有效时间时不显示 |
| 设备执行墙钟 | 该设备所有格的最早开始到最晚结束。设备仍有运行格时结束取当前时间 | 按时间轴首尾相减，多个格耗时不相加 |
| 分阶段耗时 | `timings.json` 包含准备、代理、启动、截图、界面树、组合观察和清理。观察内可单列设备截屏、图片编码、响应体读取、解析，截图归档另计 | 同一阶段多次测量相加。父阶段包含子阶段，缺少测量的阶段隐藏 |
| 设备日志 | 每台设备在批次内共享一条日志流，按设备时间戳归入对应尝试，尝试之间的输出丢弃。批次收尾时在 `device-log-status.json` 记录结果 | 日志达到 256 KiB 后使用 gzip 无损压缩。采集异常与业务判定独立，部分日志可读 |

`run.get.deviceStats` 按设备返回矩阵格数、各状态计数和两个时间区间。`durationMs` 覆盖首格开始至末格结束，包括同一格的全部尝试。`batchDurationMs` 从设备开始准备一直计到资源释放，包含设置代理和还原代理。设备在最初排队时不计入批次时间。Studio 列头优先显示批次总耗时，详情展示用例执行区间。早期归档只有用例区间时按原始尝试计算，缺失的阶段不补零。

`batchPhase` 表示准备、执行或收尾。设备可以在用例全部通过后继续清理。准备和收尾可发生在用例区间之外，启动和采集也可能处在其他已计时区间内，阶段耗时不能相加得到总时间。

手动 A/B 对比按设备 ID 对齐，使用 Engine 给出的设备可比段，核对计时范围、稳定执行格、有效输入和重复次数。差值达到基线的 ±5% 时标色，便于浏览变化。自动趋势使用更高的回退阈值。

### 步骤观察与取证

`steps.jsonl` 的 `transfers` 按请求顺序记录操作内观察。每项包括响应阶段、等待响应头、接收响应体和解析耗时，以及压缩传输时的实际收包字节数与声明长度。提前中断的读取保留当时的阶段与进度。Studio 在选中或失败的步骤展示累计等待与接收，另列末次读取详情。

UI 断言以最后可判定的一帧保存实际值、截图和界面树，包括空文本。属性不可用时该帧无法判定。轮询结束时若所有帧都无法判定，断言标为未验证。操作直接归档的原始帧可通过 `evidenceTiming.transferId` 关联，操作结束后另行取证的读取单列在 `evidenceTiming.transfers`。

鸿蒙读取用 `transferId` 对应设备日志中的 `VILOX_NATIVE_CONNECTION`。响应头中的 `deviceMs` 分解了等待期间的观察、序列化和实际发生的压缩。发送耗时见同一 ID 的 `request_settled` 事件，可能与主机接收重叠。查 HDC 链路中断时，结合主机的 `receivedBytes`、`expectedBytes` 和设备的 `sendCompleted` 判断。

Android 设备日志用 `captureSeq` 标识同一执行会话内的采样。步骤的 `inputCaptureSeq` 指向输入绑定帧，`evidenceTiming.captureSeq` 指向取证帧。设备确认收到命令后仍可在第一次触摸前拒绝输入，`inputSent` 表示命令已发送，`nativeEffect` 记录操作效果。窗口路由变化时，绑定的滑动路径仍可达会返回 `TARGET_NOT_STABLE`，路径被遮挡会返回 `TARGET_COVERED`。日志 `bound_gesture_rejected` 记录判断时的两组边界。

采集时读不到根节点，Android 的 `capture_snapshot` 记录 `root_unavailable`，`rootFailure` 标出应用窗口缺失或窗口存在但根节点不可读。键盘状态此时未知。整个等待期间都无法判断条件时返回 `OBSERVATION_WAIT_UNVERIFIED`。至少一次有效观察确认条件未满足时，正常到期才返回 `OBSERVATION_WAIT_TIMEOUT`。

## 历史趋势

趋势读取最近已结束的运行，并按 `testId || caseId` 与设备 ID 连接同一行。设备 ID 按字面值匹配，不使用设备显示名称。

同一行按 `run.get` 返回的 `comparisons[].segment` 连续分段。Engine 核对设备、应用版本、工作区环境、网络与场景、运行时及归档依赖，按尝试核实 OCR 和模板的实际使用。两次完整记录都能证明某条件分支没有执行时，该分支的提供者变化不影响对比。缺少构建、步骤或可核实输入的记录独立显示原因。

平均耗时取当前环境段内已完成 attempt 的 `durationMs` 算术平均。用于计时的状态为 `passed`、`failed`、`unverified` 和 `unstable`。其中 `unverified` 单独计数。趋势标记还显示格状态、通过 attempt 数、证据不完整标记和复跑来源。

每次通过的耗时取该次运行该格已完成 attempt 的平均值。没有 attempt 样本时回退到矩阵代表格的 `durationMs`。

耗时回退仅检查最新环境段。最新一轮稳定通过时，比较该段最近两次由 Engine 核实的稳定通过样本。最新一次增加至少 1000 毫秒且增幅至少 20% 时显示“耗时回退”。

失败原因聚类读取 `failed`、`unstable`、`blocked` 和 `interrupted` 格。原因首行以大写错误码开头时按错误码聚类，否则按原因首行聚类。

趋势为首跑和复跑各保留一次运行结果。两条记录均已加载时，按原运行的 `rerunResolution.recoveredCells` 显示“同格复跑通过”，点击可查看 Engine 认定的运行和尝试。复跑链须逐格匹配逻辑应用、用例和设备。取消、中断、证据缺失、该设备清理失败或重复次数未完整通过均无法验证恢复。

设备级 `cleanupErrors` 会应用到该设备在该运行中的所有格。清理错误独立于业务状态，趋势中的清理提示按设备和运行聚合。

`run.quality` 按声明的应用、平台、构建和提交汇总版本趋势和用例资产。缺少版本标识时各次运行分开处理。用 `run.impact` 预览输入变化影响的格，把同一组非空 `cells`、用例、设备和配置交给 `run.preflight` 与 `run.start`。省略 `cells` 表示运行整个矩阵。

## 运行诊断

`run.triage` 对指定运行的单个格生成确定性摘要。默认使用矩阵代表 attempt，也可用 `attempt` 指定一次执行。摘要在存在对应步骤时给出失败步骤、动作、目标和错误文本，并返回格标识、截图、界面树、设备日志和抓包的现有证据路径。除格标识外，文件不存在时对应路径为空。

矩阵代表 attempt 按状态严重程度选择，顺序为 `running`、`failed`、`unstable`、`unverified`、`interrupted`、`blocked`、`cancelled`、`passed`、`skipped`。同一格既有通过又有失败时，聚合状态为 `unstable`，并保留 `passedAttempts`。

Studio 仅将本次尝试内由 `expect.rejection` 确认的错误标为预期，其他错误保留告警。同轮后续尝试和单独提交的复跑分别展示。

业务判定与取证完整性分别记录。通过格存在缺证时，`run.diagnose` 列出证据问题，`run.triage` 以首个缺证步骤定位现有证据，`failedStep` 仍表示业务失败。默认选中的通过尝试完整而同格早先尝试缺证时，诊断返回缺证的实际尝试号。显式指定尝试时只查看该次记录。

`run.triage.facts.evidenceGaps` 和 `run.report` 的每次尝试可列出缺证步骤号、原因码和缺少的文件类型。报告还核对步骤引用的文件是否存在。诊断读取已有步骤和证据文件，不调用模型，不修改业务结论，也不执行复跑。

## 边界与限制

| 范围 | 当前限制 |
| - | - |
| 外部工作区预览 | `bytes` 只覆盖 Vilox 用例、Mock、运行和配置，项目源码和构建依赖不计入 |
| 托管彻底删除 | 登记提交后的文件删除失败不会恢复工作区，残留目录需要按返回错误清理 |
| 工作区迁移 | 不携带运行历史、插件、资源绑定、设备准备状态和完整运行环境。依赖扫描仅覆盖静态字符串引用 |
| 设备组合 | ID 为静态值。设备清单缺失时编辑并保存会修剪该 ID。组合不随工作区迁移 |
| 自动清理 | 只处理直接位于 `runs/` 下的终态运行。pin 和非终态运行会阻止容量目标完全达成，不可解析的 `run.json` 会使该次评估失败 |
| 运行墙钟 | 初始排队只计入尚未开始时的实时值，结束运行从真实开始时间起算 |
| 分阶段耗时 | 来自多次测量的累计值，旧运行没有 `timings.json` 时不可恢复 |
| 历史趋势 | 只统计当前已加载的最近运行，不提供全库统计。不同设备 ID 不会合并身份 |
| 趋势平均与回退 | 平均值为 attempt 耗时的算术平均。回退提示只比较同段最近两次稳定通过并使用固定阈值 |
| 验收指标 | Studio 趋势尚未实现 P50、P95 等分位统计 |
| 失败诊断 | `run.diagnose` 分组展示同次运行的症状。`run.triage` 可用 `compareRunId` 比较历史执行，差异需要结合原始证据判断 |
| 清理归因 | 设备级清理错误会作用于该设备的全部格，不能据此定位到单次 attempt |
