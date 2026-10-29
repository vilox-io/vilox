# Vilox CLI：当前命令与目标目录

修订：2026-10-24。本轮源码已切换正式领域命令与带 `vilox_` 前缀的 MCP 名称；未保留裸命令、任意 `rpc METHOD` 或旧 MCP 工具名。第 1 节描述当前实现，第 2～5 节仍是完整产品的目标目录，不能仅凭命令存在就认定平台验收通过。

CLI 给 Terminal 用户、脚本、CI 和 Agent 使用。Mac、Web、CLI、MCP 使用同一 Engine；`vilox mcp` 运行持续 stdio 服务，工具调用直接访问 Engine，不为每次操作再启动 CLI。

## 1. 当前代码实际提供什么

权威目录是 [`contracts/schema.json`](../contracts/schema.json)，完整的逐项 CLI/MCP/API 对照由生成器输出到[操作总表](../contracts/generated/operations.md)。`vilox help` 列出已登记领域命令，`vilox help device app install` 展示准确参数、权限和项目要求；帮助与版本不启动 Engine。

### 1.1 当前参数与本机命令

全局参数必须放在命令之前：`--state DIR`、`--socket PATH`、`--workspace ID`（或显式 `VILOX_WORKSPACE`）；不从 cwd 推断项目。领域参数放在子命令之后，例如 `--device DEVICE_ID`、`--app-id APP_ID`。复杂对象/数组用 JSON 值，或使用独占的 `--params '{...}'`，两者不能混用。参数均按合同校验后才连接 Engine。

| 本机命令 | 当前行为 |
|---|---|
| `vilox version` | 输出产品/源码/协议身份，不连接 Engine |
| `vilox engine install --runtime DIR` | 校验并安装共同 Runtime，不启动 Engine |
| `vilox engine start [--runtime DIR]` | 启动/复用同一用户实例；终端命令随后结束 |
| `vilox engine recover --runtime-id ID [--runtime DIR]` | 仅在指定旧引擎已退出、独占锁可取得时，从同一状态目录启动恢复；可原子安装指定候选运行包，保留未知输入与资源记录，不重放操作 |
| `vilox engine status` | 只读实际登记与实例，不自动启动 |
| `vilox engine stop [--drain] [--wait]` | 固定实例正常关闭；忙时拒绝或明确 drain，不强杀。drain 统一关闭本实例持有的空闲设备执行器，不逐条索要内部准备 ID。当前来源关闭后，历史未决义务保存在停止收据的 pendingResources；stopped 不等于这些义务已结算 |
| `vilox web open` | 启动/复用并打开实际登记的回环 Web URL |
| `vilox mcp [--runtime DIR]` | 初始化/列表不安装不启动；首次实际调用才连接/按需启动 |
| `vilox exec [--scopes JSON] [--cwd DIR] COMMAND [ARG...]` | 单工作区本地程序；默认只读，显式申请 device/network/run，结束撤销；不是 MCP shell |

共同安装路径与生命周期见[最终架构](FINAL-VILOX-ARCHITECTURE.md)。旧 LaunchAgent 路径已删除。实际 Mac/Web/Codex 安装物验收与设备验收分别记录。

### 1.2 当前领域入口

```sh
vilox help device app
vilox studio status
vilox device list --refresh true
vilox workspace list
vilox device app list --device DEVICE_ID
vilox device app install --device DEVICE_ID --file ./app.apk
vilox device app launch --device DEVICE_ID --app-id example.app
vilox device operation get --operation-id OPERATION_ID
vilox --workspace WORKSPACE_ID run start --definition-hash HASH --device-ids '["DEVICE_ID"]' --kind regression
vilox --workspace WORKSPACE_ID --wait run start --definition-hash HASH --device-ids '["DEVICE_ID"]' --kind regression
vilox --workspace WORKSPACE_ID report get --run-id RUN_ID
vilox --workspace WORKSPACE_ID --output ./report.zip report export --run-id RUN_ID
```

App 管理经独立 `device.app.*` 管理端口调用官方平台工具，不转发 `manual.input`，不创建测试、Node worker 或 UI 接入。无项目时使用受限 store 级设备上下文；有项目时安装文件必须在该项目真实根目录内，拒绝符号链接逃逸。文件先流式固定，再从固定包解析并校验真实 ID、平台和安装条件。

设备占用与手工控制/测试共用，已有 hold 或不确定输入返回 busy。状态依次为 `preparing → dispatching → settled_ok / settled_error / rejected_before_effect / unknown`。校验阶段不持有设备 mutex；校验失败按实际未派发事实释放占用。单次执行源固定绝对截止，在原 RPC 或 Engine 退出后仍只执行原操作一次；新 Engine 导入该源的实际结果，不重放安装。历史 unknown 保留，通过独立 receipt 和 resolution 表达后续核对结果。

`vilox device app recovery plan --operation-id ID` 读取恢复方案；`vilox device app reconcile --operation-id ID` 核对原源及原始回执，不再次派发原操作。只有 `vilox device app recovery execute --plan-id PLAN` 执行明确恢复动作并要求交互人工确认：未派发的 gate 可以关闭；已记录的 Android 安装 transaction 只能核对或退役该 session。源、设备世代、用户、session 或真实终态不明时仍返回未确认；进程或包消失不构成动作成功。上述为源码行为，实际候选验收另行记录。

当前静态实现边界：Android 支持清单、安装、卸载、启动、终止和指定 App URL；iOS 模拟器支持前五项，真机清单/安装/卸载/启动已接官方工具，独立真机按 App ID 终止尚不支持；iOS/Harmony 的指定 App URL 不以系统默认打开冒充成功。Harmony 启动必须明确 `--ability` 和 `--module`。这不是六类设备的实际验收结果；设备检查仍按用户要求暂缓。

`--wait` 目前只用于 `run start`，等待同一 run 封存后返回 verdict；普通提交立即返回资源 ID。报告导出校验分块/完整哈希并落入新文件，不覆盖现有路径。导出直接使用与界面/MCP 相同的原始证据，不再使用 profile、raw-evidence 参数或独立原文审批。

### 当前执行会话恢复

`vilox --workspace WORKSPACE device reset-execution --device-id DEVICE` 对应 `device.resetExecution` / `vilox_device_reset_execution`。它停止并等待当前 SDK 工作，再开放新会话，必要时只替换本项目执行器；不重启手机，不重放原动作，不把中断尝试改成通过。参数的准确拼写以 `vilox help device reset-execution` 为准。

自动化连接恢复只对声明 recovery/baseline 的 case 创建新 attempt，重新运行 fixtures/beforeEach/reset；手工操作和录制不自动补发。操作查询读取 Engine 已存记录，不向手机查询持久动作结果。旧 boot/runtime-proof/reconcile/attest 入口不保留别名。

### 1.3 当前持久 Mock 状态

网络规则的正式入口是 `vilox network rules save` / `network.rules.save` / `vilox_network_rules_save`。保存返回不可变 `revision`，`vilox network apply --revision REVISION --session-ids '["SESSION"]' --expected-generations '{"SESSION":"GENERATION"}'` 将该资产应用到明确目标。`network.review` / `vilox network review` 是可选的只读预览，不分配状态、不作为应用资格。

Mock 规则可声明显式有限序列，例如：

```json
{"id":"checkout","action":"mock","path":"/checkout","state":{"stateId":"checkout-shared","sequence":[{"count":1,"response":{"status":200,"body":"first"}},{"count":2,"response":{"status":201,"body":"next"}}],"exhaustion":"failClosed"}}
```

`state` 缺席时仍为普通静态 Mock；声明时响应仅放在 `sequence[].response`。`count` 为 1～1000000000，每规则最多 128 段。耗尽策略必须明确为 `failClosed`（503）、`passThrough`（转发原请求）或 `repeatLast`。默认状态按 binding 隔离；显式 `stateId` 只在同一工作区、同一已保存修订内共享，相同内容的另一次保存是不同资产。同一 stateId 的多条规则必须采用同一序列与耗尽策略。

| 当前 CLI | API / MCP | 行为 |
|---|---|---|
| `vilox network state get --state-ref REF [--generation GEN]` | `network.mockState.get` / `vilox_network_state_get` | 读取准确代次，省略代次读取 head；返回全域已分配次数 |
| `vilox network state reset --state-ref REF --expected-generation GEN` | `network.mockState.reset` / `vilox_network_state_reset` | CAS 创建新的零计数代次；原 binding、代次、分配和历史证据不改 |

以上命令均需显式 `--workspace WORKSPACE`。重置不会立即切换任何会话；共享 stateId 在下一次明确 Apply 时选择 head，独立状态可通过 Apply 的 `stateSelections: [{sessionId,ruleId,stateRef,generation}]` 指定该会话原状态的新代次。UI 提供序列编辑、状态范围、读取/重置和“选择代次用于下一次应用”入口；未选状态的独立规则在新 binding 上新建状态。Resume 和 Engine 重启恢复原 pin，不追随重置后的 head。

每次有状态命中在发送响应或透传前，经同一个 publisher 的初始 Flow 发布事务，将原始证据、Flow 决定、计数与原分配原子持久化；使用真实 FULL 提交后才返回回执。取消或未知交付不返还已提交序号。状态读取/持久化失败明确关闭该路径，不能用耗尽透传掩盖故障。普通透传/静态 Mock 不做状态分配，原流量捕获仍需要持久化。

报告和网络快照冻结同一读取序号的原规则引用、代次全域计数及此 binding 的分配数；共享全域计数不等于本 binding 次数。归档导出原不可变规则与原决定，不读取实时 head。状态与 binding/flow 元数据一起持久保留，目前没有无引用自动 GC，也没有 TTL 归零。自动运行按冻结 definition、明确 network.scope 与解析后规则固化独立资产；同冻结 scope 可共享，当前不支持作者直接引用手工 saved revision 跨两条入口共享。上述本地源码/测试不代表真实设备代理验收。

### 1.4 MCP、权限与退出码

MCP 名称直接取操作目录：`vilox_device_app_install`、`vilox_device_app_launch`、`vilox_report_brief` 等，不保留旧别名。未选项目时可发现并调用 store 级设备管理；项目选择是 `vilox_workspace_select`，一经选择便固定范围。项目变更设备要求 `mcp.device=true`；设备专用委托不能读取项目、网络、测试、策略或再委托。初始化和工具发现不启动 Engine。

项目工具按 schema 的 `mcpPolicy` 开放；工具发现与 Engine 每次请求共用同一权限判断，不再要求全部经 `verification.submit`。`mcp.device` 开放原生控制会话、定位/操作和准备；`mcp.network` 开放独立抓包、规则应用、快照与关闭；`mcp.run` 开放草稿保存/收集/试跑、回归启动/取消和智能验证。`mcp.freeze` 单独允许接受版本，不由 run 隐式取得。上述变更权限默认关闭，读取默认允许；撤回策略立即约束旧委托，新授权需新连接。内部 `auth.*`、worker `attempt.op`、引擎关闭和需要交互确认的恢复不作为 MCP 工具暴露；版本接受沿用显式 freeze 策略。准确的当前工具名和权限见生成操作总表。

App 变更 stdout 返回操作记录：实际成功（含原 unknown 经真实 receipt 核对为 terminal_ok）=0，明确派发前拒绝或终态失败=1，仍未知、进行中或仅退役而结果未明=2。测试 verdict 为 pass=0、fail=1、undetermined=2、incomplete=3、flaky=4。CLI 自身另有 64 参数错误、69 连接/请求错误、70 内部/响应错误、74 文件或 MCP 流错误、77 当前非交互但需要人工确认；exec 可透传子程序退出码。读取 `device operation get` 命令成功只表示记录读取成功。该入口统一查询 App 管理、原生复合动作和直接操作；返回原 `operationId`、`deviceId`、`state` 与 `result`。公共状态为 `not_sent / running / succeeded / failed / rejected / partial / unknown`，`result` 保留执行源明细。它只读已保存结果，不重新执行原动作。手工操作使用 `--operation-id`，MCP 查询名为 `vilox_device_operation_get`。

客户端错误保留原 requestId、工作区与派发状态；有管理意图时还保留 operationId。结果不明使用 `request status` 和 `device operation get` 查原记录，不能另发同一动作冒充重试。变更成功仅表示动作结算，不能当作需求测试通过。

## 2. 目标命令目录

**本节是完整目标目录；已实现子集见第 1 节，其余仍不能照抄运行。** 命令名按同一领域/动词组织；列出的 `a / b` 表示不同子命令，不是一次调用的多个动作。目标目录覆盖已承诺产品范围；实时网络断点、HTTP/3 透明拦截、流式 gRPC 结构化 patch 等未承诺扩展不在这里伪造入口。

实施时在 contracts 补齐每项参数、返回、权限、effect、能力和 CLI/MCP 映射，再生成逐级帮助与绑定。下表规定产品目录及主要输入/输出，不替代尚待修订的字段 schema；不能先写一份独立 CLI handler 清单形成第二套合同。保留旧名做兼容 alias 不属于方案。

### 2.1 入口、实例与项目

| 目标命令 | 主要输入 | 应得到什么 |
|---|---|---|
| `vilox help [COMMAND...]` | 可选命令路径 | 用法、参数/类型、例子、结果、权限与能力边界；与实际安装版本一致 |
| `vilox version` | 无 | 产品、协议/schema/catalog、组件和来源身份 |
| `vilox doctor` | 可选平台、工作区或资源引用 | 只读检查底座文件、实例、平台工具与准备条件；修复另行明确执行 |
| `vilox engine start` | 当前用户的已登记 Runtime/store | macOS 通过用户级 launchd 启动/复用一实例，核对就绪通知的内核 PID 与 API 身份；返回后保持运行，超时不 kill、不自动重启 |
| `vilox engine status` | 当前用户登记，不启动 Engine | runtime/store/payload、启动上下文、领域 readiness、活动资源、在途请求、地址和 shutdown 阶段 |
| `vilox engine stop` | expectedRuntimeId/requestId，`--drain`、`--wait` 可选 | 有活动资源或在途请求时拒绝；明确 drain 后记录 shutdownId，停止准入/关闭并核对真实退出。当前生产者仍活跃或关闭失败则 needs_attention；历史未决资源保存为 pendingResources，离线 status 仍可读取，不隐式强杀或改写原结果 |
| `vilox mcp` | 安装版本与工作区范围 | 持续 stdio 服务；不把运行日志混入协议 stdout |
| `vilox exec [委托选项] COMMAND [ARG...]` | 显式工作区、请求权限/资源范围、可选程序工作目录 | 以受限本机 API 委托启动自己编写的程序；默认只读，不要求测试/作者目录；结束撤销、崩溃仍有有效期约束 |
| `vilox studio open` | 可选工作区/实体引用，Mac App 须已安装 | 打开/复用 Mac 窗口；共同启动/连接 Engine，导航同一实体，不让 MCP 借 App 执行越权操作 |
| `vilox web open` | 本机已安装共同 Runtime | 启动/复用 Engine，打开登记的准确回环 Web URL；浏览器不单独启动进程，Web 与 Mac 使用同一 UI/数据 |
| `vilox workspace list / create / get / update` | 名称、资产边界、显式配置文件 | 精确 workspaceId、版本和配置；知识根、源码引用、App/保留配置按需补充 |
| `vilox request status REQUEST_ID` | 原请求身份及所属工作区 | 原请求准入/派发/结果，不重新派发变更 |

每 OS 用户一个 Engine/store，不提供并行自有实例；状态根切换遵守恢复目录与关闭合同。查询帮助/版本不启动平台执行器；普通领域命令按需启动或连接准确的 Engine。MCP 只在首个实际 Engine 工具调用启动，initialize/tools/list 不启动；EOF 不取消工作。Engine 保持运行直到显式停止，客户端无需发送生命周期保活；macOS 动态加载一次性用户作业，不安装登录启动项。显式 stop 后 App 不自行拉起，新的明确操作可启动；规则见最终生命周期合同。明确指定实例有误时不偷偷换根目录。

### 2.2 设备与 App

| 目标命令 | 主要输入 | 应得到什么 |
|---|---|---|
| `vilox device list / get / capabilities` | 可选平台/真机或模拟器筛选；精确 deviceId | 实际设备、环境与 supported/unsupported/unknown、准备条件 |
| `vilox device prepare` | deviceId、匹配候选包/准备配置 | 准备进度、接入引用及实际结果；不自动跳过系统信任 |
| `vilox device connection list / reattach / close` | 精确接入引用 | 当前连接世代、重接/资源关闭结果；不关闭其他 owner |
| `vilox device wireless connect` | 平台支持的明确目标与连接材料引用 | 无线连接身份及能力；不声称三端方式完全相同 |
| `vilox device session open / get / close / stop` | deviceId 或已有控制 sessionId | 控制会话、占用、停止与关闭事实；不创建测试任务 |
| `vilox device app list` | deviceId、筛选 | 平台真实 App 清单及完整性声明；不要求 UI 观察 |
| `vilox device app install / uninstall` | deviceId；安装为 `--file` 本机包或 artifact（校验后解析 appId），卸载明确 appId | 管理操作身份、进度、结算/证据；卸载的数据删除范围明确 |
| `vilox device app launch / terminate / open-url` | deviceId/appId 或会话；启动参数或 URL | 实际启动/终止/打开结果；管理与 UI 来源分别校验 |
| `vilox device observe / screenshot / tree` | sessionId、采集选项 | 画面/树、观察身份、时间及完整性；字节保存到明确文件 |
| `vilox device diff` | 两个准确观察引用 | 可比范围内的变化与不可比项；不发原生输入 |
| `vilox device locator resolve / wait` | sessionId、Selector 文件、预算 | 唯一目标/未满足原因；原生等待仍由 Go Device 负责 |
| `vilox device tap / double-tap / long-press` | sessionId、定位条件或当前观察内目标、动作参数 | 同一 Device 准入链的操作/输入身份、真实结算与证据 |
| `vilox device swipe / drag / pinch` | sessionId、范围/两端/缩放及合法时长 | 按平台能力执行；不以截图推断手势已完成 |
| `vilox device type` | sessionId、目标、替换或追加、文字文件 | 实际文本输入结算；保存并执行原始输入 |
| `vilox device key / orientation` | sessionId、按键或方向 | 实际支持与执行结果；不支持的物理键立即说明 |
| `vilox device web pages / observe / resolve / act` | sessionId、真实 WebView/page/frame、DOM 条件 | 独立 DOM 身份与操作结果；不是桌面浏览器控制服务 |
| `vilox device preview open / close` | sessionId、预览选项或 previewId | 有界预览资源与关闭结果 |
| `vilox device record start / stop` | sessionId、录制范围 | 录制事实及可编辑草稿；停止录制不等于测试通过 |
| `vilox device diagnostics` | deviceId、接入或操作引用 | 来源明确的诊断和阻塞原因 |
| `vilox device reset-execution` | deviceId、当前工作区 | 停止旧任务并创建新执行会话；不要求手机重启，不重放原动作 |

已实现的安装入口：`vilox device app install --device DEVICE_ID --file ./app.apk`。一条命令自动连接/按需启动 Engine；MCP/Mac App 同样不要求用户先 start、手工开 hold 或准备 UI 执行器。CLI/MCP 文件输入须在实际授权可读范围内，流式固定 artifact；Mac 原生 picker/CLI 文件仍经 Engine 校验，不让渲染内容指定任意主机路径。包身份来自实际包，不要求预声明测试 App。没有工作区时在受限的 store 级设备管理上下文归档，不要求先选/建项目，不扩大 MCP 权限；活动手工 hold 也返回 busy，先关闭空闲控制会话，不插队。安装要求精确 --device，拒绝非包内容且不回传原文。

App 管理读取不强制开 UI 执行器。安装等变更仍有 Device owner 和持久结算，不能因无需 UI 树便绕过变更准入。基础操作的成功表示该操作结算成功，只有提交 Test 并完成检查后才有测试 verdict。

### 2.3 网络、抓包与 Mock

| 目标命令 | 主要输入 | 应得到什么 |
|---|---|---|
| `vilox network session list / open / get / close / resume` | 捕获/透传配置或 sessionId | 端点、会话状态、范围/配额/缺口；只抓包不要求 Mock 或设备控制 |
| `vilox network route get / apply / restore` | 精确路由槽、目标端点和原配置引用 | 实际接入/恢复结果；冲突不自动抢占手工会话 |
| `vilox network ca status / export` | 会话/CA 引用、输出路径 | HTTPS 抓包所需公有 CA 证书与指纹；不导出 CA 私钥，不静默改变系统信任 |
| `vilox network flow list / get / read / export` | sessionId、筛选或 flowId、方向/分块 | 原文、解码、消息/帧/trailers、终端和完整性；大 body 有界读取 |
| `vilox network flow replay` | 原 flow、编辑文件、明确目标与凭据引用 | 新 flow、originFlowId、差异和实际发送/响应状态；不自动重放未知请求 |
| `vilox network descriptor import / list` | 工作区、proto/descriptor 文件 | 固定版本资产和类型解码条件；无 descriptor 仍可看原始 gRPC 消息 |
| `vilox network mock list / get / save / import / export` | 工作区、规则文件或 MockSet/revision | 不可变规则版本、语法/协议校验与交换文件；保存不自动生效 |
| `vilox network mock preview / apply` | 固定 revision、准确目标会话、预期 binding 版本、状态策略 | 只读命中解释或逐目标生效回执；预览不消费命中状态，也不是必经审批 |
| `vilox network binding list / get / close` | session/binding 引用 | 规则版本、目标、状态引用、实际关闭；不关闭借用的网络会话 |
| `vilox network mock state get / reset` | 准确 state/revision/generation | 命中/顺序状态；显式 reset 创建新世代，不修改旧报告事实 |
| `vilox network snapshot create / list / get / export` | 会话和时间/流量范围，或 snapshotId | 固定流量快照及捕获缺口，供检查、编辑与用例素材复用 |
| `vilox network idle` | sessionId、明确范围和静默预算 | 观测到的网络条件；静默不作为未知输入完成证明 |

同一 Mock revision 可应用给两台或多台设备，各 binding 默认独立状态，显式共享时固定同一 state/revision。多目标应用返回逐目标结果，不承诺同时原子切换。协议具体编辑/重放能力按查询结果披露；历史编辑不会覆盖原证据。

### 2.4 用例、智能验证与执行

| 目标命令 | 主要输入 | 应得到什么 |
|---|---|---|
| `vilox case list / get / save` | 工作区、case/revision 或明确的 Flow 草稿文件 | 草稿、来源、版本与 CAS 结果 |
| `vilox case collect` | 作者文件入口和配置 | TS/Flow 校验、依赖快照和定义身份；需要作者执行工具链 |
| `vilox case plan` | 需求、预期、显式需求/接口/Mock/路径资料 | 模型生成的候选草稿；无模型时明确不可用，不妨碍手工作者用例 |
| `vilox case try / freeze / export-ts` | 准确草稿/收集结果及设备/资源计划，或接受版本引用 | 真实试跑、接受后的不可变版本、单向 TS 导出；不把收集当成通过 |
| `vilox verification submit / status / report` | 需求或已有定义、检查与上下文、目标/资源计划；后续 verificationId | 完整需求验证入口及同一运行/报告引用；复用 case/run 状态，不另造执行器 |
| `vilox explore start` | 目标、边界与设备/网络 | 探索 run/候选；通过 run 查询或取消；探索结束不自动证明业务通过 |
| `vilox run start` | 冻结定义、筛选、数据/平台变体、each_target 或分组 pool、目标/并发、failurePolicy 与资源计划 | 持久 runId 与最终采用计划；未启动 case 不占 worker 或端口 |
| `vilox run list / status / details / watch` | 工作区或 runId | 列表、汇总、attempt/检查细节或增量事件；观看不重复提交 |
| `vilox run cancel` | runId，可选准确 lane/设备范围 | 停止后续派发和真实结算；不把取消写成原生成功 |
| `vilox run retry-failed` | 原 runId、失败子集、failurePolicy 与可恢复资源计划 | 关联原运行的新 run，保持原定义/数据身份和历史；unknown 不直接重发 |

失败子集修好再全量运行，是执行选择，不更改原历史。新需求或修订测试内容产生新定义/版本，不能伪装为同一冻结版本的失败复测。模型只参与需要模型的规划/探索/诊断；确定性回归无需每步调用模型。

### 2.5 报告、证据与设置

| 目标命令 | 主要输入 | 应得到什么 |
|---|---|---|
| `vilox report get / export / brief` | run/verification 引用、导出范围/新文件路径 | 同一报告、校验后的落盘包、带来源的修复 brief；不自动修改被测源码 |
| `vilox evidence list / read / export` | 授权实体/证据引用、分块与输出路径 | 原始或视图数据及长度/哈希/完整性，受准确读取范围约束 |
| `vilox model get / configure / review` | 模型连接、generate/decide/vision/readText 用途分配，或待审版本 | 实际配置/连接条件、模型审查建议；不自封业务真值 |
| `vilox policy get / update` | 工作区和准确配置修订 | 授权/保留/配额配置及 CAS 结果 |
| `vilox baseline accept` | 准确候选和来源 | 显式接受的基线版本；不自动把当前错误画面变成正确结果 |

设置、实例生命周期和本机凭据不是必须全部镜像给 MCP 的“手机工具”。操作目录逐项规定曝光与权限，不能借通用 RPC 或 shell 工具绕过。

模型连接可选 `reasoningEffort`，在 Studio「设置 → 模型」按连接编辑，CLI 的 `model configure` 使用同一字段。省略表示采用服务端默认值，不等于关闭推理。OpenAI Responses 使用 `reasoning.effort`，Chat Completions 使用 `reasoning_effort`；Anthropic Messages 指定程度时使用 `thinking.type=adaptive` 与 `output_config.effort`。OpenAI 格式可选择 `none/minimal/low/medium/high/xhigh/max`，Anthropic 可选择 `low/medium/high/xhigh/max`；具体可用程度取决于模型和兼容服务，拒绝请求时不自动重试或降档。原生 Decisions/Jev 和 RapidOCR 不接受该字段。相同连接分配的生成、视觉、文字提取及 Responses 动作决策用途复用该配置；需要不同程度时建立独立连接。原生 Decisions/Jev 的决定用途支持概率问题；显式分配到 Responses 时仅使用结构化候选动作选择，不生成概率统计，也不自动替代失败的其他供应商。调用记录中的 `requestedReasoningEffort` 仅证明请求配置，不声称兼容供应商实际使用了相应推理量。

参数依据：[OpenAI reasoning](https://developers.openai.com/api/docs/guides/reasoning)、[Anthropic effort](https://platform.claude.com/docs/en/build-with-claude/effort)、[Anthropic thinking](https://platform.claude.com/docs/en/build-with-claude/thinking)。推理程度不增加 Vilox 的 token 预算、调用次数限制或费用配置；模型输出仍按实际契约验证，业务结果仍由运行证据判断。

## 3. 参数、输出与长任务合同

目标命令统一支持全局 `--workspace`（项目资产必须显式指定；基础设备管理可使用受限无项目上下文）、`--format json|text` 和逐级 `--help`；开发用 `--state`/精确 UDS 仅连接唯一登记实例，路径冲突和根切换遵守最终架构，不能隐式另起实例。输出文件属于对应导出/采集命令的参数。当前 flag 位置规则与上述目标不能混用。

领域参数按命令帮助列出，例如 `--device`、`--session`、`--app`、`--artifact`、`--selector-file`、`--input`、`--output`。结构化需求/规则/计划使用有 schema 的文件输入；不是任意方法透传。必填项、合法组合、默认值、单位及来源都由合同生成帮助，不靠 CLI 发明平台默认值。读取请求中的名字/引用不从 cwd 猜项目，文件解析以明确工作区或文件参数的规定基准进行。

目标输出规则：

- JSON 模式 stdout 只写契约结果；进度、提示与错误走 stderr。截图、视频、body、ZIP 不塞入巨型 JSON，返回证据/文件引用，提供分块读取或直接落盘。
- 变更返回请求与 operation/run/session 等资源身份；单次动作包含准入、派发、结算状态。传输失败与业务检查失败分别表示，unknown 不自动重试。
- 长任务提交后返回持久 ID。显式 `--wait` 仅对声明支持的提交/关闭命令追加只读等待；`watch` 读取事件。中断等待/观看只断开客户端，取消使用明确的 cancel/stop。
- 项目实体用 store/workspace/type/id，基础设备管理历史明确 store 级、保留 store/type/id，不伪造 workspaceId；Mac App、CLI、MCP 打开同一实体，不另建报告或设备会话状态机。
- 权限、外部操作授权与当前平台支持逐项校验；本目录不新增通用 `--yes`/`--force` 来绕过未知或审批。测试退出码与命令错误结构分别列入生成合同。

## 4. CLI、MCP、本机 API 怎么对应

下面是**目标映射**，不代表当前工具已上线：

| 同一件事 | CLI | MCP 工具 | Engine canonical 方法 |
|---|---|---|---|
| 列设备 | `vilox device list` | `vilox_device_list` | `device.list` |
| 安装 App | `vilox device app install` | `vilox_device_app_install` | `device.app.install` |
| 启动 App | `vilox device app launch` | `vilox_device_app_launch` | `device.app.launch` |
| 开抓包会话 | `vilox network session open` | `vilox_network_session_open` | `network.session.open` |
| 提交验证 | `vilox verification submit` | `vilox_verification_submit` | `verification.submit` |
| 启动回归 | `vilox run start` | `vilox_run_start` | `run.start` |

全部 MCP 工具由产品目录返回实际 `vilox_` 名称。当前 `network.open` 不因此获得 `network.session.open` 目标命名；旧裸 CLI 与旧 MCP 工具名已删除；切换须先改 authoritative 合同和全部消费者，不保留兼容入口。每项映射显式登记并校验唯一性，不能仅靠下划线/点号机械替换制造歧义。

“第三方程序使用本机 API”指开发者自己写 Python、Go 等程序，经本机认证通道调用相同方法和读取结果，可以只用 Device 或只用 Network。**公开的是有文档的调用合同，不是把电脑控制口开放到公网，也不是额外要求安装 SDK。** 这一路与 CLI/MCP 使用同一权限、工作区和资源归属校验；普通用户不必接触。

具体复用路径分两种：程序调用正式 CLI 命令并读取 JSON；或由 `vilox exec` 按请求范围启动持续调用 API 的程序。后者复用同一授权服务，授权不超过父权限和工作区策略，凭据仅注入子进程环境，不要求手工读取 Keychain 或复制管理 token。`exec` 默认只授予当前工作区读取权限；`--scopes '["device","network"]'` 请求设备与网络能力，`run` 单独申请，不隐式获得版本接受、策略修改或再委托权限。项目 `program.device/network/run` 必须明确开放，且父调用者具备对应能力；不满足时在子程序启动前拒绝，不静默降级。权限资源边界是明确的单一工作区及领域已有 owner 校验，不宣称进程沙箱或逐设备委托过滤。`--cwd DIR` 只决定程序目录，默认调用时目录；允许无作者目录的工作区。实际本机地址、连接身份、工作区和能力列表仅通过 `VILOX_ENGINE_SOCKET/TOKEN`、`VILOX_WORKSPACE_ID`、`VILOX_ENGINE_SCOPES` 注入子进程环境；旧的 `VILOX_*` 环境不会转发。程序结束撤销委托，父权限和项目策略撤回会约束原委托；仍不是 MCP 任意 shell 工具，普通 API 程序不自动启动 Node worker。

## 5. 测试函数、Node 进程与交付检查

“内置测试作者 API”是写测试用的 `test`、`expect`、fixtures/hooks、Locator 等函数。例如把“填入搜索词→点击搜索→检查列表与请求”固化为 TS 或 Flow。它不等于 Engine API，也不是 Mac App/MCP 调用设备的必经层。

“Node worker”是执行作者代码的工作进程：Engine 的 Test 模块在收集/校验作者文件或执行活跃 attempt 时按需启动；Node 运行 TS 编译结果或现有 Flow 执行工具，操作通过受限端口交给 Go Device/Network，Go Test 汇总检查与报告。沿用一套作者执行工具，避免再写第二个 Go Flow runner。它不是 AI 模型、MCP 服务或另一个常驻 Engine。

当前对应 [`worker/`](../worker/package.json)、[`runner.ts`](../worker/src/runner.ts)和 Go [`workersup`](../engine/internal/workersup/supervisor.go)。目标随共同底座提供匹配 Node/工具，不要求用户另外安装全局 Node/npm SDK。普通 App 安装、手工点击和抓包不启动它。数百个待执行 case 不各启动进程；并发与存活时间由有界执行计划和实际关闭记录约束。

作者收集与执行共用进程总预算；初始总并发 3、收集子配额 1，可配置，不能在三条执行 lane 满载时再无限启动收集进程。本轮 runtime/CLI 发行宿主为 macOS，CI 使用具备平台工具与权限的 macOS runner；六类真机/模拟器能力不等于 Windows/Linux 宿主也已支持。

本目录的实施完成条件：

1. schema 操作描述、命令参数/结果、MCP 曝光、平台能力和生成帮助一致；所有已承诺产品操作可发现，旧 alias 和任意 RPC 产品旁路删除。
2. 按真实 CLI 入口验证参数、JSON/文件输出、变更请求丢失查询、长任务等待/中断、取消、文件不覆盖和错误；不能只测试底层 RPC 就称 CLI 完成。
3. Mac App、CLI、MCP 分别独立安装、自动启动/共用底座和同一运行结果可见；普通基础调用不启动 Node/模型/无关代理；验证客户端退出后 Engine 保持运行、跨终端 status/stop、MCP EOF、启动/停止竞态与忙时/drain 停止，显式停止不被 App 自动复活。
4. 管理、UI、网络、测试与恢复按实际平台/真机/模拟器 capability 验证；未支持/未运行/未知分别保留，不凭命令名计为验收通过。

第 1 节随当前实现更新，第 2～5 节仍是目标目录；共同 Runtime 的实现与定向检查不能提升设备、模型、完整命令目录或发行验收状态。


## 可选 CLI 与业务测试插件

统一命令入口为 vilox。平台命令由一个私有 Bilibili CLI 插件提供，不要求测试 workspace 或启动 Engine；Dev 消费这些命令替代对应 Minions 调用。Test Studio 的 Bilibili 测试插件是另一安装物，只提供测试资产。

```text
vilox plugin install --source /path/to/bilibili-cli.vilox-plugin
vilox plugin list
vilox bilibili catalog
vilox bilibili tapd bug get --project PROJECT --id BUG
vilox bilibili fawkes build get --id BUILD
vilox plugin install --source /path/to/bilibili-testing.vilox-plugin
vilox --workspace WORKSPACE plugin case create --id bilibili-testing --version 0.1.0 --template search-content --inputs JSON
vilox --workspace WORKSPACE plugin asset copy --id bilibili-testing --version 0.1.0 --asset ASSET --target fixtures/local.json
```

`plugin install/list/enable/remove` 通过同一 manager 在 CLI 本地执行。`plugin case create` 与资源读写由 Test API 提供，生成后仍走同一 case/run/report。MCP 只投影已登记的测试资源操作，平台插件不会因安装测试包而进入 Test MCP。命名与字段的现状以 `vilox help` 为准。

目录包含一个操作不等于平台已接通：直接 API/MCP 的地址、账号、schema 与读写语义须真实成立。没有配置或服务绑定时明确失败，不自动调用 Minions。


### 智能目标与无需模型复跑验证

`vilox explore start`、作者 `agent.act` 使用同一目标合同。目标提供 `goal`，可选 `inputs`（具名的 `text` 与 `replace`）、`until`（selector/condition/expected）和 `allowVision`。探索仍显式选择 deviceIds；作者调用由运行上下文绑定设备，不再接收旧 hints 或单步 inputId。

```ts
const result = await agent.act("填写账户名称", {
  inputs: { account: { text: "9007199254740993", replace: true } },
  until: [{ selector: { id: "username" }, condition: "text", expected: "9007199254740993" }],
});
```

Engine 从当前实际页面构造有限候选，已知输入直接引用，模型不能生成任意设备命令或替换输入。`completed` 表示独立目标条件满足，`explored` 表示探索结束；它们都不自动授予测试通过或无需模型资格。实际子输入、观察与停止阶段记录在目标过程里。

| 入口 | 参数 | 结果 |
|---|---|---|
| `vilox goal get` / `vilox_goal_get` | attemptId、operationId | 当前目标、真实步骤及终态；未完成的同 ID 不重规划或续点 |
| `vilox goal decide` / `vilox_goal_decide` | attemptId、operationId、decisionId、answers | 只回答当前目标发布的有限问题；不能注入控件或命令，响应不明时读回目标，不重复派发 |
| `vilox case qualify` / `vilox_case_qualify` | caseId、expectedRevision、deviceIds、可选 networkSessions | 新的 qualification run；沿用既有调度/设备/网络所有者 |

资格验证只接受依赖可证明的受控 Flow，要求明确 setup、cleanup 和业务检查，禁止 `act`、引擎模型与宿主决策；当前没有内置OCR。每个适用设备必须完成两次新的完整 attempt；失败、中断和跳过不授予该设备资格。不透明 TypeScript 依赖标为未证明，不通过 Engine 的零调用数猜测其依赖。结果写入已封存报告，绑定用例版本与实际设备覆盖；不自动冻结或接受基线。

Flow 的 setup/cleanup 使用同一套步骤语法，分别在正文前后执行。`until` 保留明确条件，`scroll` 保留容器 selector 和方向，普通原生动作不需要截图。录制数据保存为可编辑输入值，Mock 复制实际绑定使用的不可变规则，不读取后来修改的手工会话规则。

`decisionSource: "host"` 让Codex等宿主回答同一循环的问题，无需给Engine配置决策模型。`run.details`或`goal.get`返回pending中的decisionId、observationId、questions和证据引用；宿主按每个问题的name选择一个已提供的choice后调用goal.decide。宿主决策仍属于首次AI/人工指导，不能把Engine没有模型调用误解成无需AI回归。Engine重启后不会恢复等待或重放旧选择。

目标的可选`web`声明App内明确的`url`、`rootPath`、按平台需要的`debugPort`与DOM `until`（selector/matcher/expected）。标准HTML控件根据实际DOM生成候选；DOM输入只选取`replace: true`的明确输入，不用替换操作冒充追加。原生与DOM预期都来自调用者，探索不会根据看到的结果反写预期。固定DOM Flow使用`web: {scope, selector, action: click|fill|scroll, valueFrom?}`，检查使用`check: {id, web: {scope, selector, matcher, expected}}`；仍通过原作者层和WebView Manager执行，没有第二套DOM解释器或设备所有者。平台要求App开放调试时，现有调试条件仍须满足。
