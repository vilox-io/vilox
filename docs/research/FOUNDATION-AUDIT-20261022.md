# Go 底座审计：2026-10-22

本轮覆盖包依赖、命名与职责、观察/输入准入、历史数据增长、代理入口退役、维护查询和验证证据。它是当前工作区的源码审计与定向修复，不是整次重构或三端设备验收通过证明。

最新进展：三端原 Demo 输入专项均完成 20 轮、80 次真实输入，共 240 次；完整作者用例尚未通过。空闲连接按需核验已安装并通过实际任务提交。作者回归随后暴露鸿蒙候选读取缺键盘状态、跨工作区停止确认记录冲突，两处已修复并通过定向竞态检查，失败滚动项已在安装候选上通过，随后三端完整回归为 27 个执行单元通过、鸿蒙横向滚动因键盘元数据不可用而停止；另两项由取消中断。横向滚动单项及输入／键盘／横向滚动五个适用执行单元复跑通过，但不足以宣称偶发问题消失。以下早期“待验证”段落保留对应时点，不能覆盖本段的最新边界；详细实测见文末。

## 基线与评审范围

- 分支 `main`，HEAD `865edb7868df7c0dbb2a5597dada148e4cc8b23b`。开始时已有大量未提交实现；它们保留，没有重置、暂存或提交。
- 开始时源树 SHA-256：`fcc0da3c7cf488d3f6e99564e589e50e1a89573f7d82ea58c2358658348d45b9`，1030 个源文件。回执在仓库 `.checks/foundation-audit-20261022/source-before.json`。仅凭 HEAD 不能标识本次脏工作区。
- 主线程检查真实生产调用链及最终 diff，新增文件也直接读取。后续已构建、安装匹配的候选 Engine，并在原 Demo 上进行三端模拟器检查；下文分别记录源码修复和实际设备结果。未执行真机或模型验收。上游源码研究不能替代 Vilox 行为验证。

## 已修复的问题

### 观察与输入准入随历史增长

旧路径在每次观察、读校验和动作准入时读取 owner 的全部 input，反序列化、再次序列化并哈希；历史越多，CPU 和分配越多。相同内容被改动后恢复，也可能重新得到相同历史摘要。

现在 [Store.InputState](../../engine/internal/store/input_state.go) 在一次 SQLite 读快照内取得 owner/device 世代、未知输入存在性和最后 input。世代由 canonical input 文档的事务触发器推进，包括删除及作用域移动；回滚同时回滚世代。它只是派生索引，没有第二份输入事实源。观察前后及最终动作准入仍检查连接、hold 与真实未知输入，不添加老哈希兼容分支。

审计时的事务与查询单测 `engine/internal/store/input_state_test.go` 覆盖回滚、改回原值、删除、移入/移出作用域、重启及查询计划。Authority 单测 `engine/internal/authority/observation_admission_test.go` 覆盖原观察不能复活，以及其他设备不会被误伤。两份源码可在删除单测前的 `5f8e8e91^` 查阅。

### 代理端口分配扫描全部历史，退役判断不一致

原分配路径读取全部 endpoint 再筛选；原准入路径只检查 reclaimable 标签，没有同时核实 closed 和退役证明。现在 [endpoint 索引](../../engine/internal/store/network_endpoints.go) 用同一完整条件查询仍未退役的来源，按 attempt/run/device 定位。缺少事实的入口继续保留，当前 run 的地址仍按既有合同保留至 run 退役，未改变实际客户端终止证明的要求。

审计时的单测 `engine/internal/store/network_endpoints_test.go`（见 `5f8e8e91^`）覆盖缺失证明、未关闭、缺状态、跨工作区查询及真实退役更新后的索引变化。

### 纯解析依赖设备执行器

原 selector 解释器放在 authority，workersup 为了校验 selector 语法不得不导入整个设备领域。现移到 [internal/selector](../../engine/internal/selector/parse.go)，只有 contracts 依赖；authority、orchestrator、workersup 共用同一解释器。Resolve/Validate/ValidatePortable 命名依包语义读取，原 authority 别名和转发方法已删除；解析与捕获树求值分文件，未知事实、唯一性、真实祖先和 RE2 预算语义保持一致。

无调用方、只有 contracts.Event 别名的 internal/events 包已删除。其他 canonical DTO 别名并不构成老协议兼容，不按字符串匹配滥删。新增 [依赖边界检查](../../scripts/check-layout.py) 防止解析/存储重新依赖执行领域，或原生领域反向依赖测试/模型 owner。

### 定时清理反复加载已释放 manual hold

[ManualHoldsForSweep](../../engine/internal/store/runtime_resources.go) 使用现有活跃资源部分索引，仅读取仍需检查的 manual owner。released 历史、run/management owner 和等待人工恢复的 needs_attention 不进入过期扫描；未知状态继续保留。没有缩短过期时间或自动恢复未知操作。

### 监测范围跟随当前设备 owner

[ControlledDevices](../../engine/internal/store/runtime_resources.go) 经活跃 hold 索引与设备当前 `holdId` 关联，只选仍持有设备的 manual/run owner。管理操作、已释放和被替换的历史 owner 不激活监测。存在未知操作的当前 owner 仍保留；没有通过漏掉未知设备减少监测。

[Monitor](../../engine/internal/authority/monitor.go) 只发现这些设备所属的平台，只更新当前范围；原生控制探测也只针对该范围内已准备好的设备。控制事实仍按 15 秒新鲜度准入，下一次探测由真实 `checkedAt` 推算，预留 3 秒探测和 2 秒重试；实际输入/观察已刷新事实时不重复探测。状态事件只唤醒重算范围和到期时间。最后一个 owner 退出或连接范围变化时取消并等待已有观察者结束。

定向 race 覆盖当前 owner/历史 owner 区分、无关平台缺工具、空闲设备不探测、忙设备隔离，以及最后 owner 释放后阻塞探测真正退出。回执：`.checks/foundation-audit-20261022/candidate-acceptance/monitor-scope-race.log`（authority 17.033 秒、store 2.369 秒）。这是源码与定向检查通过；当前已安装候选尚未包含本段监测改动。

### 已结束抓包会话错误阻止 Engine 退出

资源索引曾将网络终态写为 `closed`，而真实合同与 Netplane 写入的是 `ended`；于是结束的会话仍被算作活跃资源。现统一排除 `ended` 和已暂停监听的 `paused`，实际活跃、未知状态及独立的关键关闭义务仍保留。派生索引只在定义变化时事务重建，避免旧条件继续生效，也不在每次启动重扫历史。

定向检查通过真实无设备 `network.open` / `network.close` 验证：没有请求的活跃监听仍阻止普通停止；正常关闭后可停止。Store 还验证终态、未知、缺状态及索引重建后不再重复重建。Store/API/Orchestrator 相关 race 分别 2.044/2.075/15.948 秒；这不是已安装候选的自动退出验收。

### Android 放弃安装的接收回执不能证明安装源已终结

安装清理原先在 `pm install-abandon` 返回 `Success` 后立即写关闭证明。系统验证仍占用 staging 时，abandon 可以延迟终结；现只对本次已记录的 session 发出放弃请求，再读取它的历史终态，必须同时有 destroyed 和非 pending finalStatus。仅收到请求、会话消失、其他 session 完成均不能当作已关闭，也不重放安装或暗中等待至成功。

真实进程形式的命令夹具覆盖已完成、放弃后完成、接收后仍活跃、记录丢失、其他 session、pending/未 destroyed，连同准备 transport 与 commit 拒绝检查 race 通过（8.140 秒）。它证明解析与清理边界，尚未代替 Android 设备清理验收。

## 命名、组织与边界结论

| 范围 | 判断与处理 |
| --- | --- |
| Go module 与产品身份 | 保持 `dev.vilox/engine`；产品 Vilox Studio 与设备 `dev.vilox.mobile`、原 Demo `dev.vilox.demo` 各有含义，不为本轮审计再改名。 |
| authority / providers | 前者拥有设备控制与输入结算，后者实现平台执行。职责名称可以解释；不再增设 DeviceService/EngineOnlyService 空壳。 |
| netplane / proxyroute | 网络会话/协议与设备到代理的路由分工有意义；独立网络能力的实际缺口见下表，改包名不能解决。 |
| selector | 从设备 owner 提取纯规则解释器，消除反向依赖；没有复制一套 SDK 解释器。 |
| store | 持久化记录和派生索引；不负责判设备动作成功，不把 SQL 查询包装成业务执行层。 |
| workersup | 运行作者进程，不是设备 owner；总量/编译子额度、取消排队、真实进程组退役已实现；重复运行环境扫描已删除。 |
| runtimecontrol / api / cmd | 分别是本机进程寿命、传输/授权和终端入口。CLI/MCP 不重新实现设备操作，Mac/Web 不需要套用作者 SDK 才能调用 Engine。 |
| 历史兼容检索 | 未找到需要保留的旧 TS Service/旧请求执行链；检查中的 OS ABI 适配、外部 OpenAI 协议适配、Mock 默认规则不是历史产品兼容，不机械删除。 |

## 按用户最新要求删除的运行开销

- 删除整个脱敏、截图遮罩、隐私分类／指纹、SecretRef、Keychain 和本地加密链。原始内容直接进入存储、读取、界面和导出；保留 HTTPS／TLS gRPC 抓包 CA。
- Worker 不再扫描依赖树／Node／bootstrap，不再启动 Node --version；冻结安装包读取保留实际文件类型与长度检查，不在每次安装重新哈希整包。
- Runtime 使用构建 ID 与安装 ID，启动复用不读取整套产物内容。安装仍执行真实文件复制与原子发布。
- 证据读取只由底层校验一次内容身份，删除上层重复 SHA；基线与 Proto 解码复用已验证的元数据，不再重算相同字节。
- 原始读取不再每次写单独审计；backend/model 已有持久事件，不再重复写相同 audit 文档；删除 SQLite secure_delete 数据覆写。
- 输入去重、用例／资产版本、内容寻址去重和真实资源关闭继续保留。它们防止重复操作及失控增长，不能靠删除正确性获得速度。

## 尚未解决、阻止“底座已全部收尾”的问题

以下根据当前源码确认，不能因为本轮局部测试通过而清零：

| 级别 | 问题 | 实际源码与需要完成的闭环 |
| --- | --- | --- |
| P1 | Go 原生等待/动作/滚动/采集源码已迁移，待最终集成 | [native_wait](../../engine/internal/authority/native_wait.go) 唯一解释候选稳定性和原始截止，最终完整采集复核同一条件，再调用原生 Input。复合操作持久记录请求、实际子输入和引用，重复请求只查询，不续跑。Worker Locator/collect 为单 RPC 门面，TS 原生执行循环已删除。定向 Authority/Orchestrator/API/selector 和 Worker 151 项通过；完整包 race 与最终候选三端验收尚须完成。 |
| P1 | 独立网络会话及探索入口已通过检查 | listener 已按 sessionId 索引，deviceId 可选。无设备 HTTP/TLS/Mock 原文、同设备独立监听、实际端口冲突及显式借用检查通过。explore.start 已把显式选择经 API 校验、冻结定义传到 Run 和真实借用/归还；不选不接管邻会话。主线程复核了最终调用链和测试；完整 Orchestrator race 221.712 秒、API race 108.914 秒通过，模型使用受控 HTTP 夹具，不是外部模型验收。 |
| P1 | App 单次执行源与恢复源码已接入，待父审和最终候选 | [apps](../../engine/internal/authority/apps.go)、[appsource](../../engine/internal/appsource/source.go)、[app_recovery](../../engine/internal/authority/app_recovery.go) 已接通原源落盘、固定 deadline、RPC 取消只分离等待、原始 receipt 导入与明确恢复命令。Android 保留实际 installer session，退役须真实 final history；未知历史不改写成功。定向 race 已通过，最终源码与全链检查仍进行。物理 iOS terminate 不以不存在的能力替代。 |
| P1 | 作者进程预算和退役源码完成，待同源集成 | 共享准入总量 3、收集/编译子配额 1、等待队列 64；进程组实际退出后才归还。旧未闭合作者来源阻止新作者执行，取消等待可退出。主线程审过最终生产代码、恢复 guard 与真实 detached-output 测试；最终 workersup 全包 race 27.428 秒通过。脱离进程组的任意作者代码不属于 OS sandbox 保证，不能把父进程 Wait 当全源退出。 |
| P2 | 活动监测范围已修复，待同源整体验证 | 当前 owner 索引、按平台发现、到期探测和取消 join 的定向 race 通过；见上节。尚未对新源码安装候选后复测。 |
| P2 | UI 权威分页已通过最终源码检查 | 已按真实 SQL keyset、集合 revision 与单一刷新协调器实现；当前 preparation/hold 精确关联读取。主线程复核了并发翻页的公平调度、真实集合版本失效、历史创建键正规化和精确引用。最终 Store race 114.807 秒、API race 111.117 秒、Desktop 372 项、TSC/vet 通过；没有在实际安装状态库启动分页半成品。 |

## 定向性能证据与限制

同一 Apple M5 主机，非 race 的 SQLite 微基准，历史规模 100/1000/10000；旧算法仅保留为 benchmark reference，不进入产品。

| 查询，10000 条历史 | 修改后 | 被替换算法参考 | 修改后每次分配 |
| --- | --- | --- | --- |
| 输入状态（含最后输入/未知状态） | 19.53 µs | 45.15 ms | 1344 B / 27 allocs |
| 代理保留地址（5 个未退役） | 18.87 µs | 34.04 ms | 4624 B / 40 allocs |

三个规模下新查询分别约 18–22 µs 与 19–24 µs，未随总历史线性增长；EXPLAIN 检查命中作用域/活跃索引。回执 `.checks/foundation-audit-20261022/history-benchmarks.log`。这只证明查询/分配改善，不能推导整次测试速度、真实设备准确率、CPU 200% 已解决或任意规模性能保证。启动初始化仍需扫描既有输入，不属于本表的热查询。

## 本轮验证

初轮受影响 store/authority/netplane 全域竞态检查通过；纯 selector 与全部直接消费者的定向检查通过。最终源码全量 Go race、vet、模块与文档/layout 校验结果以本轮 results.json 为准，尚在生成时不能引用旧回执替代。

已安装候选的原 Demo 输入专项：iOS 20 轮、80 次实际输入全部 `settled_ok`；鸿蒙 20 轮、80 次实际输入全部 `settled_ok`，另有各自一轮 smoke。iOS 20 轮 493.43 秒；共享 Engine 465 个采样点平均 CPU 3.84%、峰值 14.14%、RSS 峰值 78.31 MiB，CPU 以一个核心 100% 计，同期有鸿蒙工作，不能称作隔离压测。iOS 单次观察仍约 2–5 秒，尚不能宣称达到极速。回执分别为 `candidate-acceptance/ios-acceptance-summary.json` 和 `harmony-acceptance-summary.json`。

Android 首个输入在触碰前因 `touch_windows_changed` 被正确拒绝：启动动画中窗口随后移动 2 像素，没有派发原生输入，也没有自动重放。修复在原 3 秒采集总预算内检查连续 100 毫秒几何稳定；最终截图仍有完整前后采样与输入前重验。持续采集变化分支增加有界可取消的读取间隔，避免立即拒绝时 CPU 空转。修后 85 个 Android JUnit 与 Mobile/原 Demo APK 构建通过，实际失败用例复测仍须完成。

上述是指定输入专项，不是完整 authored Demo/Hybrid/业务集合、所有管理能力、真机或智能模型验收。候选安装后又有监测、网络和作者进程改动，已运行结果不绑定这些更新后的源码。

存储格式改为 `vilox-original-evidence-v1`，不解密／兼容旧格式，也没有修改或删除已有用户状态目录。发布安装前须使用新状态目录；旧加密数据不能伪装成新原文读取。


轻量原生读取正在收尾：新增 `/v1/candidate`，候选无 PNG、保留输入帧或证据引用；最终完整 Observe 和原生输入前重验仍保留。三端候选共享各自原 captureSeq 与读取 lane，真实上下文变化与永久失败保持不同 typed error。Provider 的真实 HTTP 边界与几何校验 race 通过，Android 单测/APK 与 iOS Runner 编译通过；App 合同补充后须统一重新构建，以上中间构建不冒充最终安装产物。Go 唯一等待/动作/滚动/收集迁移已通过定向检查，完整 race 和最终候选验收尚未完成，不能称端到端性能达标。

### 采集证据交接与返回体预算

证据引用统一沿原有未释放 hold → observation.origin.holdId → treeRef/screenshotRef 保留，覆盖普通手工观察、只读等待、复合动作及结果交给 attempt 前的窗口；没有新增每种操作的保留 owner。观察写入和引用 revision 在同一事务完成后才释放 publication pin。回收只在实际过期/配额压力下按活跃 hold 与 observation 索引投影 ID，不扫描已关闭历史，也不为回收复制整树或采集结果。最终 attempt 接收引用后才关闭 hold，封存后继续遵循既定保留期限。

采集结果限制为 8MiB，完整原始字段不截断；达到限额返回 partial/max_bytes 和已确认的有序行，不等到 Worker 传输断开再变成未知。字段匹配只在真实 row 子树使用同一 canonical selector，标准 JSON 单值长度用于增量预算，别名复用读取结果和编码长度。最终整个结果仍用标准编码核对。以上已有定向回归，尚非三端采集规模压测结论。

### 安装候选的重复操作与多入口冲突

源码 `b54db3c347d23ff664f0be20ece5692d60edb235a0e7d0b9cb427ab57c8f4c06` 的完整本地检查、三端构建、CLI/MCP 运行与 Mac 打包通过，实际安装后针对原 Demo 并发执行中文填入、替换、提交、清空及逐步读回。Android 完成 20 轮、80 次输入；鸿蒙完成 15 轮后，下一轮输入已有成功原生回执，但随后观察失败。按用户要求关闭剩余 iOS 手工会话；iOS 此前完成 14 轮，下一次操作因会话正常关闭未准入，不能算 iOS 原生失败或完整压力通过。

三端共同活跃窗口内，Engine 83 个按进程 CPU 时间差计算的采样点平均约 10.98%、峰值 19.41%，RSS 峰值 55.63 MiB。窗口后续曾打开 Mac 设备页，因此整轮并非严格隔离的无界面基准。当前结果没有复现 200% CPU，不能据此承诺任意场景上限。iOS 原生采集 207 次阶段日志平均 2126 ms，其中两次完整可见性快照合计约 1433 ms；速度仍需优化，不能以 Engine CPU 较低冒充动作快速。

只读诊断复现：直接向同一鸿蒙原生源并发两个观察请求，一个正常完成，另一个立即返回 `NATIVE_OBSERVATION_BUSY`。原失败响应只保留了外层错误码，无法据此断言当次失败的唯一原因；但桌面设备页当时会自动观察、续约同一操作者的全部手工会话，且原生读取与输入没有统一调度，构成已确认的多入口并发缺陷。

修正边界是 Authority 原有每设备 lane：状态锁继续用于短事务，独立的可取消 native turn 串行化该设备完整观察、候选读取、截图预览和输入；排队取消发生在输入准入前，不重发操作。Stop、Fence、Journal 保持独立控制通道，其他设备不排队等待。桌面仅展示已有会话时不读取或续约；明确点击手工控制或更新画面后才加入。同一轮同时清除 UI 六处已删除的 `evidence.read.raw` 请求参数，使用实际 TypeScript 调用对象与权威 schema 核对契约。

以上修正需要重新验证并生成同源安装候选。原失败记录保留；复测先针对失败项，随后再跑完整矩阵。证据位于 `.checks/foundation-audit-20261022/candidate-acceptance/final-native-action-runtime/`，手工重复操作不能替代作者用例、真实模型或真机验收。

### 多入口修正的定向复测与安装阶段

安装候选 `67ce82c373e380d3402fc6c2fc29d52b06bf761c04bb51662551cec121dd8166` 后，鸿蒙与 iOS 各一轮中文输入、替换、提交、清空及读回通过。向同一鸿蒙手工会话同时发起四条实际 CLI 观察，全部成功，得到四个独立递增的原生 captureSeq，没有重试或原生输入。更新后的 Mac App 停在设备页 12.6 秒，CLI 会话的 renewedAt 未变；前后两条主动 CLI 读取之间 captureSeq 仅增加一次，证明仅查看设备页没有额外采集或续约。对应证据在 `candidate-acceptance/native-lane-runtime/`。这些定向结果尚不等于完整重复压力矩阵通过。

Desktop 375 项测试、构建通过。Go 检查发现三个旧夹具要求在原生读取返回前同步完成另一条输入，已改为独立并发输入的真实顺序，或在采集中通过独立日志控制通道核对原操作结果；保留代次失效、未知结果不重放、控制通道可达等断言。没有为测试增加可重入生产通道或放宽输入准入；完整 Authority race 复核另行记录，不使用中止的诊断运行当作通过。

本轮三台模拟器接入均经产品 API 关闭。旧鸿蒙安装的三条未决资源仍保留，并阻止正常 Engine drain；没有将其改成成功或删除历史。按已授权的旧服务关闭范围确认原进程退出后，使用精确 runtimeId 恢复同一 store。候选首次恢复出现 `RUNTIME_START_UNCONFIRMED`，进程日志显示就绪管道已被启动者关闭；直接复用已经安装的相同载荷则正常就绪。源码确认文件安装与进程就绪错误地共用一次 20 秒期限。修正为安装阶段响应取消，载荷准备完成并启动新进程后单独计算原有 20 秒就绪期限；MCP 首次安装使用相同阶段划分，未修改原生动作或测试期限。最终候选还须验证首次安装、复用和三端重复操作。

### 三端输入专项完成与空闲任务准入

候选源码 `bb76319c8373c4047520b06ec02fe54be71998daf91426cd72beb8b813a2122e`、buildId `65d11436d1a44418904225185ae04819` 上，Android、iOS、Harmony 各完成 20 轮、80 次动作和 100 次完整观察。各平台的 80 个 operationId、inputId 均唯一，中文填入、替换、提交、清空和逐步字段/回显/提交结果读回全部成功，没有未知输入或关闭失败。Mac 设备页同时打开，没有加入或续约 CLI 的手工会话。证据在 `candidate-acceptance/native-lane-runtime/qualified-{android,harmony,ios}20/summary.json` 与 `qualified-summary.json`。

| 实际平台 | 单动作均值 / p95 | 完整观察均值 |
| --- | --- | --- |
| Android 模拟器 | 0.661 / 0.861 秒 | 0.420 秒 |
| Harmony 模拟器 | 3.631 / 5.927 秒 | 0.589 秒 |
| iOS 模拟器 | 5.493 / 6.874 秒 | 4.197 秒 |

三端同时活跃的 88 个一秒采样点，Engine 进程 CPU 均值 13.23%、峰值 21.47%，RSS 峰值 55.41 MiB；100% 表示一个核心。整个压力窗口 CPU 峰值 23.36%，RSS 峰值 55.75 MiB；包含压力开始前负载的完整采样会话 RSS 峰值 78.81 MiB，不能只报较低子窗口。手工动作没有启动 Node 作者进程，也不是无界面隔离测试，不推导作者并发或任意负载的性能上限。

iOS 原生日志确认 80 次完整采集因 `XCTest screenshot AX occurrence count changed` 丢弃后重新读取；261 次采集尝试中 181 次有效。两次可见性快照与属性复核占主要耗时，完整 CLI 观察还包含丢弃的尝试。当前日志不能证明变化的唯一来源，未删除截图前后校验、隐藏变化或放宽超时；该性能问题继续保留。

同一安装的独立 MCP stdio smoke 通过 initialize、工具列表、项目选择和 studio.status：版本 0.0.1，18 个初始化工具、44 个项目工具均使用 `vilox_` 前缀，复用原 Engine，EOF 正常退出。它不是 Codex 已缓存连接刷新证明。

随后原 `demo.vilox.ts` 收集成功，作者运行提交在创建 run/hold/input 前返回 `DEVICE_CONTROL_UNCONFIRMED`。根因是空闲监测停止后控制事实按 15 秒期限过期，而任务入口只检查缓存，缺少需求驱动的实际核验。修复复用 Authority 的 pinned control probe：只对所选过期/离线且已准备的连接核验一次，保持空闲零后台探测；最终准入仍在设备状态锁内复核连接、占用和控制事实。取消、围栏和替换连接不会被核验结果覆盖，重复 operation/input 请求仍只查原日志。没有用延长有效期、恢复全设备轮询或调用截图热身绕开问题。

新增直接测试覆盖单设备范围、已新鲜零探测、真实离线、未准备/围栏、取消、核验期间连接替换、复合动作唯一输入、重复请求零原生 I/O，以及作者准入不创建执行状态。最终定向 race 通过（Authority 29.057 秒、Orchestrator 3.834 秒），主线程检查最终调用链和差异。该修复的新候选完整作者矩阵、Hybrid、业务及真实模型/真机验收仍未完成，不将此前 240 次输入绑定成新修复的验证结果。


### 作者回归暴露的候选读取和跨工作区停止缺陷

源码 `647c29929adb34adb8a3cd175bc2174f7d06ad505245c8c22797c469a1886745` 的实际三端作者 run `run_ab80a31f59306ec7a6d260d6de555f29` 在空闲事实过期后直接提交成功，没有预热观察。鸿蒙“列表末项可滚动定位”报 `KEYBOARD_STATE_UNAVAILABLE` 后立即取消后续执行；该轮不是完整通过。完整 Observe 的主机适配器补充了实际 WindowManager 键盘状态，继承的候选读取却绕过了该适配器。现在两种读取共用各自捕获前后的完整窗口清单与硬件/原生来源核验；候选仍不传 PNG、不保留输入帧，不使用旧观察或默认 false。真实 HTTP 边界检查覆盖显示、隐藏、清单缺失/变化、身份变化、取消和无额外完整读取。

取消后的鸿蒙原生日志可完整读取，249 条输入均为原生终态，主机却持续报 `INPUT_RECONCILE_STOP_FAILED`。诊断日志和只读 SQLite 元数据确认，原生停止已生效，持久化失败原因为 `revision conflict`：`fence` 以设备 ID 为唯一键，却使用停止工作区作为不可变 scope；该设备之前在另一个工作区执行过停止。现在记录键同时包含无歧义编码的工作区和设备，恢复只读取该工作区的精确记录，继续核对原生身份、日志实例与实际代次。没有跨 scope 覆盖、旧记录回退、重放输入或修改旧失败记录。检查覆盖工作区 A → B → A 的同设备停止/恢复、旧工作区记录不变和错误工作区不能释放当前 holder。

定向 `-race` 检查通过：键盘、两处失败夹具所在检查，以及停止/隔离/恢复集合。回执分别为 `candidate-acceptance/failed-first-repair-race.log` 和 `fence-scope-repair-race.log`。此前完整 Go 检查的模块核验和 vet 通过，race 中两个夹具失败；永久错误检查原来把数据库准入和首次读取都压在 40ms 内，历史查询检查原来在活跃作者的 20 秒期限内构造 2048 条历史。现分别使用正常操作预算并区分缺失目标的等待次数、先建立历史再启动真实作者；产品期限和断言语义未放宽。完整 Go 与最终安装候选的作者回归仍须另行通过，不能用这些定向结果替代。


## 窗口变化与元数据不可用的错误分类

三端作者回归 `run_2be13a1575648d9a99e1607a807fff82` 在鸿蒙横向返回滚动时返回 `KEYBOARD_STATE_UNAVAILABLE`，监测脚本随即取消整轮；27 项通过、1 项未完成、2 项取消，绝不记为整体通过。被取消的 iOS 输入收到 epoch 改变的原生终态，不是另一次自动重放。对应窗口状态读取的具体失败原因未被旧适配器记录，不能从这一次公开错误断言是超时或窗口变化。

只读窗口采样观察到真实的键盘显示／隐藏、窗口焦点和 App 窗口变化。代码审查另确认一个确定性分类缺陷：两份完整窗口表发生变化时，适配器与“读不到窗口表”一样返回空键盘状态，导致上层把可确认的画面变化视为永久缺失事实。现将完整表变化返回既有 typed `NATIVE_OBSERVATION_CAPTURE_CHANGED`；唯一的原生等待器可以在原截止内重新读取，不增加超时，不重放输入。读失败、缺权限、身份未确认仍保持未知并记录前后失败分类；不能猜成键盘隐藏。完整观察和轻量候选使用同一规则。

回归覆盖完整表中的键盘状态变化、相同键盘布尔值下的焦点／几何变化，以及永久不可用和来源变化的区别；这些检查不是三端设备验收。旧候选上单项横向滚动 `run_3e8c73cb9c0b3b23752f9e3e589ebdf9` 和顺序／并发复现 `run_607ece016107e04e629f098f16f47cbc`（5 个适用单元）均通过，未重现原偶发错误，因此新分类修复还需新候选完整回归验证。

修复前完整 Go 模块验证、vet、全包 race 通过，authority 470.893 秒、orchestrator 304.321 秒；其回执 `candidate-acceptance/fence-scope-go-all-race.log` 不绑定本段之后的变更。该轮三端作者执行窗口 206.54 秒、187 个采样点，Engine CPU 均值 9.96%、采样峰值 20.78%、RSS 峰值 86.17 MiB；同时运行 Go race 检查，且执行因功能失败而取消，不能称最终压力验收。

## 原 Demo 原生与 WebView 完整回归

候选 `ae128b4f670cc6e52d7d72b4338b1d548d8cde38cd8fd8285d236d67a27f1c6c` 上，先复验之前失败与取消相关的 5 项，随后原生完整矩阵 `run_a98e59ba04ae15f31fe765663cdcdbdc` 的 39 个适用单元全部通过，6 个平台不适用单元分别标记。Android / Harmony / iOS 各 13 项通过，220 条原生输入全部 `settled_ok`，78 条 attempt 关闭义务全部 closed。总窗口 405.73 秒；Engine PID 15937 的 377 个一秒进程 CPU 差分采样均值 9.49%、p95 24.64%、采样峰值 35.21%，RSS 峰值 82.78 MiB，100% 表示一个核心。Mac 与 Web 同时连接，未并行构建／Go race；不是无界面基准，也不能排除采样间瞬时峰值。

原 Demo WebView 的真实表单输入、frame / shadow root 绑定与禁用控件拒绝，`run_079b353c4c5c3284ad5588ee4ffe0939` 三平台共 9 项全部通过。Mac / Web 显示同一 CLI 运行，Web 报告实际显示矩阵、回执与证据入口。回执位于 `candidate-acceptance/delivery-full-summary.json`、`delivery-hybrid-summary.json`。这些都是草稿实际执行，不等于冻结用例发布、真机或外部模型验收。

业务验证的前置阶段还发现鸿蒙反向路由强制读取 guest boot ID，导致已被官方清单确认为模拟器、但系统不开放该字段的设备无法建立代理。现在模拟器路由复用已有只读 VM 实例核验，记录宿主 boot UUID、进程出生、官方实例、磁盘与监听归属；真机继续使用实际内核 boot ID。创建、核验、关闭共用相同身份分支，没有猜测 boot 值、自动重放、旧格式回退或放宽输入结算。定向检查覆盖可用模拟器、进程出生变化、宿主重启、硬件变化、清单缺失及错误归属，不能以此代替实际代理业务验收。

报告生成器、前端 DTO 与显示同时移除旧脱敏政策 notice。旧封存内容不重写。上述路由／报告修改发生在 `ae128…` 验收之后，需按受影响范围重新检查和生成安装候选；不把旧矩阵声明为这些新修改的运行证明。iOS 完整采集仍有明显原生快照成本，不能宣称极速或优于上游。

## 续审：MCP 领域入口与工具目录成本

整仓入口核对发现，CLI 已登记的设备控制、网络和直接作者操作仍被 MCP/Engine 两处旧白名单排除，schema 却给内部委托、worker 输入和人工恢复生成了工具名。此次按既定最终架构替换：每项操作在 schema 声明 `mcpPolicy`，生成目录/绑定；同一个授权函数用于 MCP 发现、委托范围和 RPC 准入。`device`、`network`、`run`、`freeze` 分开；设备准备使用设备控制域，不要求测试运行权限。内部、引擎关闭及交互恢复不暴露为工具，不保留旧工具别名。

另发现 `MethodSchema` 每次反序列化全协议，并把全部 `$defs` 重复附到每个工具。改为一次生成只含可达类型的独立投影；返回独立副本，CLI 添加元数据不会修改后续工具。对全部方法的 schema 字节比较为 11,862,169 → 93,878，减少 99.21%；这是相同操作目录的 schema 体积，不是设备执行提速比例或整个 MCP 响应大小。全部投影在禁止外部加载的校验器中编译通过，原生动作样本与权威参数校验一致。

验证覆盖实际 stdio→项目委托→Engine RPC→HTTP 原样透传/Mock/关闭；同一网络集成测试分别使用桌面和 MCP 身份完成 HTTPS、原文及分页读取，并核对旧委托不能绕过网络权限撤回。原生定位/动作/滚动/采集使用隔离测试提供者经真实 RPC 验证；不记作模拟器或真机验收。最终包尚须绑定本轮源码和对应检查，不用旧安装物的成功替代。

## 本地程序委托与 Android 新接入边界复核

`vilox exec` 原先强制使用工作区作者目录并隐式授予 view/run，导致只用 Device/Network 的第三方程序仍依赖测试配置。本次改为默认只读、显式 device/network/run 领域及独立 --cwd；委托仍使用既有 Principal、单工作区和领域资源 owner，项目 program 策略与父权限限制有效能力，不引入 SDK、第二套资源锁或 MCP shell。公开参数取 contracts，拒绝未获授权领域后才启动子进程。环境只注入实际委托，程序结束撤销，旧委托不能绕过父能力或项目读取/变更策略的撤回。逐设备委托过滤和进程沙箱不在本实现承诺中。

六设备验证还发现 Android 新准备误把上次接入的 boot 当作新准备前置条件：模拟器重新开机后，硬件仍匹配却在读取当前 boot 之前拒绝。修复仅改变新准备的规划：先固定精确硬件与 ADB transport，再观测并绑定当前 boot，派发前再次核对。原接入重连、清理、App 管理及无线切换仍要求原 owner 的 boot；不改历史设备/准备记录或放开旧操作跨 boot 执行。回归覆盖旧接入拒绝、新接入接受当前 boot、只读规划和规划后再重启拒绝。

这两项实现的定向检查不代表更新已安装，也不覆盖 iOS 历史孤儿 journal 的失败接入恢复缺口；六设备实际结果另见独立运行证据。
