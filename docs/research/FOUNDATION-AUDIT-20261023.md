# Vilox 整体复核与整改清单（2026-10-23）

## 结论与本轮边界

**17 项确定发现均已进入整改，源码实现与设备验收分开记录。** Go Engine、平台执行器、网络领域、作者 Worker、CLI/MCP 与 Mac/Web 的相关生产者和消费者已同步调整；17 项的实现与主线程源码复核已完成，定向回归和三端构建已有结果；统一检查另发现本机 OCR 集成阻塞，详见文末，尚未宣布整体验收通过。下文 A/B/C 描述发现时的基线，当前状态以文末为准。

不需要因此另起项目、另建 Engine，或恢复旧请求兼容。需要在既有领域内重新划清安装任务、关闭任务、观察事务、规则编译和字节传输的责任。增加超时、重复尝试、增加一层包装不能代替这些整改。

本轮由三个 Codex GPT 子线程分别只读审查 Go/网络、原生执行器、产品交付，主线程逐项读取相关生产者、消费者和合同复核。以下汇总 17 项发现；“源码确认”不表示设备已复现，也不表示修复已完成。这不是全仓穷尽证明，不据此宣称达到 90 分或工业级验收。

- 审查分支：`main`；HEAD：`865edb7868df7c0dbb2a5597dada148e4cc8b23b`。审查对象包括当时工作区已有的 690 项变更，不能只用 HEAD 代表所读代码。
- 审查阶段源清单：`28a95fc362e534226d58293b7236a817cae9370742269abc6a90471e77d1d45e`。本报告及后续文档编辑不是该清单的组成部分；交付必须重新绑定最终候选。
- 审查完成后，用户明确授权“确认有问题的，你都去整改落实啊，全部都要”。当前正在实施与主线程复核；之前的“仅文档”暂停已解除。此前工作区改动继续保留，未提交或推送。
- 下列发现描述审查时的基线；实施状态单列在文末，不将基线问题描述误当当前源码，也不把测试通过改称设备验收。

## A. 确定缺陷与恢复能力缺口

### A1 · P1 · 鸿蒙真机安装回执丢失后无法正常恢复

**已确认：** `install` / `install_test` 只解析当次 HDC 返回；回执丢失即保留未知。关闭安装资源一律返回 `HARMONY_INSTALL_EFFECT_COMPLETION_REQUIRED`，而运行环境恢复仅支持模拟器。无活动 Hold 或原生输入也可能永久挡住后续接入。安装已返回成功、随后身份读取失败时，也没有独立保存已经取得的安装终结事实。

**依据：** [Harmony provider](../../engine/internal/providers/harmony/provider.go#L251)、[安装回执](../../engine/internal/providers/harmony/install_receipt.go)、审查时的 `engine/internal/authority/runtime_recovery.go:299`（已由 v2 执行会话替代）、[接入关闭](../../engine/internal/authority/preparation.go#L528)。

**需要重构：** 在同一 preparation/step 下管理安装任务。派发前固定任务身份及设备、包关联，终结回执能在连接恢复后按原任务读取；安装结果、执行源是否结束、设备是否可重新准备分别记录。后续身份读取失败不能抹掉独立成立的安装终结事实。不得新建第二套恢复 owner。

**验收：** 在安装派发前、传输中、系统安装中、终结响应返回前分别断连，验证原任务只执行一次、可对账、未知历史保留；覆盖 Engine 重启后的对账。缺少原任务绑定时保持未确认，不能据包存在、日志里出现 SUCCESS 或人工确认就自动解锁。

当前 API 26 真机的 `prepare_a0a98949d0f8cf21c49cd4e75d6e882e` 属于此阻塞。已经取回 HDC/BMS 原始结束日志，但原记录没有预先保存可校验的任务绑定；这些取证尚不是正式接口接受的关闭证明。本轮未重放安装、修改数据库或释放该占用。

### A2 · P1 · 首次停机失败会被永久缓存

**已确认：** `shutdownOnce` 包住取消、等待和最终核验，使用首次调用的 context。首次超时或读取失败后，后续调用只返回缓存的 `shutdownErr`，无法观察任务后来已结束。外层仍允许从 `needs_attention` 再请求关闭，形成可点击重试但不能重新核验的状态。显式关闭的两分钟预算也短于内部六分钟排空预算。

**依据：** [Orchestrator.Close](../../engine/internal/orchestrator/shutdown.go#L83)、[Runtime 停机](../../engine/internal/runtimecontrol/lifecycle.go#L133)。

**需要重构：** 关闭任务拥有独立生命周期，调用者只取消自己的等待；关闭准入、取消派发、等待排空和核验终结分清责任。同一关闭任务后续查询能读取新事实，不重新派发业务输入。统一预算是辅助工作，不能只把两分钟改大。

**验收：** 首次等待超时后实际排空，再次查询/等待成功；并发 stop 共用同一关闭任务；真实未关闭资源仍拒绝宣布退出成功。

### A3 · P2 · Android/Harmony 的 Escape 实际发送 Back

**已确认：** 合同分别声明 Escape、Back，Android 将两者映射到 `KEYCODE_BACK`，Harmony 将 Escape 交给返回操作。请求 Escape 的用例可能意外退出页面。

**依据：** [Android 按键分支](../../device/android/app/src/main/java/dev/vilox/mobile/NativeExecutor.kt#L165)、[Harmony 按键分支](../../device/harmony/entry/src/main/ets/native/NativeExecutor.ets#L592)、[公开按键合同](../../contracts/schema.json#L3285)。

**整改：** 使用实际 Escape 原语，或明确报 unsupported；保持 Back 独立。验收 fixture 必须让 Escape 与 Back 产生不同可观察结果，不能只检查 supportedKeys 列表。

### A4 · P2 · 鸿蒙键盘状态混用了其他显示屏

**源码确认的条件缺陷：** WM 解析器读取了 DisplayId，计算键盘是否显示时却未使用；原生采集固定 display0。其他显示屏上的 IME 可污染当前观察。尚未在多屏真机上复现。

**依据：** [键盘解析](../../engine/internal/providers/harmony/keyboard.go#L103)、[采集显示屏](../../device/harmony/entry/src/main/ets/native/DirectUiTest.ets#L93)。

**整改与验收：** 将键盘事实投影到实际采集显示屏及前台范围；不支持的多屏组合明确报告未知。用双显示屏相反 IME 状态的 WM fixture 验证，并单独验收多屏能力。

### A5 · P2 · 原生启动后的来源身份保存得太晚

**源码确认的恢复缺口：** Harmony 公共 SDK 的执行源身份只在 hello、观察、进程核验和控制探测均通过后保存。执行源已启动但这些读取失败时，关闭流程可以停止 Mobile，却无法证明原 SDK 源已结束；普通真机接入无法恢复。

**依据：** [native_connect](../../engine/internal/providers/harmony/provider.go#L329)、[源关闭核验](../../engine/internal/providers/harmony/uitest_process.go#L189)、[Mobile 关闭](../../engine/internal/providers/harmony/preparation_probe.go#L55)。

**需要重构：** 将“能识别并清理已启动源”与“具备完整测试控制能力”分开。尽早保存实际取得的来源描述，即使控制资格核验失败也能继续核对原源终结；不能用进程名缺席代替身份与关闭事实。

**验收：** 覆盖启动成功后 hello 失败、观察失败、USB 中断及厂商来源格式不符；没有任何测试输入的失败准备也应有可说明、可验证的恢复路径。

## B. 性能与资源责任

以下为审查时确认的成本结构。整改后的本地代理实测见文末；不将局部微基准或回环数据当作端到端设备吞吐保证。

| 编号 | 问题及依据 | 整改方向 | 验收标准 |
| --- | --- | --- | --- |
| B1 / P2 | 一次 WebView targets，Manager 和 CDP 各做 before/after，共四轮平台 owner 扫描；Harmony 每轮又读硬件、前台、进程、包 UID 和 socket。[Manager](../../engine/internal/webview/manager.go#L191) · [CDP](../../engine/internal/webview/cdp.go#L158) · [Harmony owner](../../engine/internal/providers/harmony/webview.go#L82) | 由一个明确层级负责一次观察事务，内部传递同次有类型的事实；保留当前进程和作用域校验，消除重复跨进程读取。 | 正常 inventory 的平台读取次数下降；查询中 App/进程变化仍拒绝。重新量测原 Hybrid 发现和 DOM 操作耗时，不加大等待超时。 |
| B2 / P2 | TLS 隧道整个存活期给连接 active 加一，内层请求另计数；空闲 HTTPS keepalive 切换规则时也可能等满默认五秒。[CONNECT](../../engine/internal/netplane/proxy.go#L422) · [切换排空](../../engine/internal/netplane/netplane.go#L384) | 分开隧道/handler 存活与业务 request/stream 活跃计数。保持 binding producer 完整关闭，用通知唤醒等待，避免固定间隔轮询。 | 空闲 HTTPS 立即完成合理关闭；有活动流时正确排空或记真实终结。不能以删除 CONNECT 的全部生命周期计数实现“提速”。 |
| B3 / P2 | 启动对每个历史 run 重读全部 closure，对每个 attempt 重读全部 principal，成本约 O(R×C + A×P)。[Recover](../../engine/internal/orchestrator/orchestrator.go#L919) · [资源恢复](../../engine/internal/orchestrator/execution_resources.go#L81) · [撤销查询](../../engine/internal/authz/authz.go#L116) | 按真实未决义务和 owner 查询、批量恢复及索引；避免重复解码全历史。不能跳过仍有未决义务或缺报告的 sealed run。 | 大量已完成历史加少量未决记录时，耗时与待恢复集合关联；核对读取次数、分配、启动耗时及遗漏资源。 |
| B4 / P2 | 固定 protobuf/gRPC Mock 每次命中重新编译 schema；typed Mock 的预算按 body 估计，没完整涵盖编译成本。[mockBody](../../engine/internal/netplane/rewrite.go#L71) · [patch](../../engine/internal/netplane/rewrite_http.go#L104) · [CompileProto](../../engine/internal/netplane/proto.go#L27) | 在不可变 binding 接纳时生成 compiled plan，复用 descriptors 和静态 wire bytes；编译有界，释放归原 binding。 | 同规则重复命中不重复编译；并发负载量测 CPU、分配、RSS、延迟；旧 revision 不污染新规则且退休后可释放。 |
| B5 / P2 | Android 30–32 的临时 AX 树没有节点释放 owner，保留帧与临时遍历混用可选 ledger。[临时遍历](../../device/android/app/src/main/java/dev/vilox/mobile/NativeCapture.kt#L398) | 明确借用 retained target 与新取得 root/child 的责任；异常路径也释放 owned 节点。 | 不双重回收或失效保留目标；在实际支持的 30–32 环境做长循环分配/内存比较，Android 16 的结果不能替代。 |
| B6 / P2 | iOS 候选也为每个可见启用节点读取 hitPoint；完整观察的前后两次采集重复这一工作。[节点事实](../../device/ios/Runner/NativeEvents.m#L314) · [候选](../../device/ios/Runner/NativeEvents.m#L742) | 将廉价候选、可见性事实、最终目标可操作性和最终证据分层；先限定真正需要 hitPoint 的目标，同时保持精确目标绑定。 | 复杂页面测每阶段耗时、节点访问及 XCTest 调用数；遮挡、动态替换和重叠节点仍不得误点。尚未确认当前候选中的实际性能收益。 |

## C. 最终方案尚未落实的产品链路

| 编号 | 当前差距与依据 | 需要落实什么 |
| --- | --- | --- |
| C1 / P2 | Mac/Web 无工作区时挡住设备主体，界面没有 `device.app.*` 调用；CLI/MCP 已有独立管理。[App](../../desktop/src/App.tsx#L573) · [picker](../../desktop/src/native-picker.tsx#L3) | 基础设备/App 管理不依赖测试项目；接入已有管理端口、包选择、operation 结果和占用状态，不另造控制路径。 |
| C2 / P2 | 报告逐块走 RPC/base64 后全部留在 React，最终拼最高 1 GiB Blob；与原生流式导出目标直接冲突。[下载实现](../../desktop/src/report-download.ts#L52) · [目标合同](../FINAL-VILOX-ARCHITECTURE.md#34-mac-薄桥项目文件与大数据) | Mac 用 Rust 有界流式落盘，Web 使用受范围限制的字节下载通道；保留取消、背压、读取 reservation 和真实保存完成回执。验收看峰值内存和中断后的资源/文件状态，不只看能下载小报告。 |
| C3 / P2 | 规则应用仍 required `reviewId`，API 只有 ApplyReview，UI 用 validReview 锁定应用；已确认方案要求可选预览。[合同](../../contracts/schema.json#L11277) · [API](../../engine/internal/api/network.go#L107) · [产品要求](../PRODUCT-AND-IMPLEMENTATION.md#只抓包编辑和-mock) | 输入固定 revision，在 apply 内完整校验和逐目标 CAS；预览独立只读。切换合同、生成目录、CLI/MCP 和 UI 后删除旧资格链，不留旧请求兼容。 |
| C4 / P2 | 多会话共享规则内容已有；共享命中次数、顺序响应状态及状态世代没有合同和实现。[apply](../../engine/internal/netplane/netplane.go#L547) · [selectRule](../../engine/internal/netplane/proxy.go#L333) | 规则 revision、binding 与可变状态分开。默认隔离，显式共享固定工作区/状态/revision，分配持久化且 reset 生成新世代。此项是较高级的目标缺口，不否定已有“同一固定 Mock 应用到两台手机”能力。 |
| C5 / P2 | Mac/Web 没有 engine.stop/shutdownStatus 交互；空闲自动退出已取消，只用 GUI 的用户缺显式结束入口。[Settings](../../desktop/src/features/Settings.tsx#L199) · [生命周期合同](../FINAL-VILOX-ARCHITECTURE.md#3-运行时生命周期与跨入口可见性) | 接已有实例状态、busy 资源、stop/drain 和同一 shutdownId 查询；成功后保持 stopped，不被刷新自动拉起。后端 A2 先修。 |
| C6 / P2 | README 曾展示已删除的裸 run/report/export 命令。[CLI 解析](../../engine/cmd/vilox/catalog.go#L26) | **本次仅文档修正**为当前领域命令和命名参数；不恢复旧 alias。参考文档和 schema 一致，不把目标目录当当前已有命令。 |

## D. 交付状态与验收不足

- 审查时 `requirements.json` 的 currentAcceptance/releaseCandidate 仍绑定旧源 `18f6ff09…`，已不能代表本轮源码。该旧账本现已单独保留，最新字段改为实际候选与未通过状态；安装的旧 Engine/App 不能当作新源码。历史收据继续证明其自身候选，不因工作区变化全部作废，也不能继承到当前候选。
- Android vivo 有原始 22 条通过记录，但对应当时的源码/安装包。本轮没有重新跑 Android。
- Harmony API 26 的上一个候选完成 13 条原生；第一条 Hybrid 未完成后停止，3 条 Hybrid 与后续 6 条业务尚未整体验收。只读目标发现诊断不是 DOM 输入通过；最新候选因安装占用而未复测。
- Harmony API 22/23 当前包仍缺实测；编译 SDK26、min22/target23 或旧模拟器成功不能替代。
- iOS 当前源码的真机完整验收没有建立；签名、构建和历史模拟器记录不等于当前真机通过。
- Android API24–29 的 pointer/type 限制是 HEAD 和文档已有的显式能力边界，不应仅凭 minSdk24 判定为本轮回归。最低可安装版本与完整执行能力需要分别公开。
- 原 Demo 仍在：注册总表与每个平台适用项不同。原生注册 15 项，单平台适用 13 项，另有 Hybrid 3 项和业务展开 6 项，因此单平台验收是 22 项，不把全部注册数直接当每端必跑数。
- 当前没有新的六环境并发压力、长时间稳定性、百/千用例资源规模、真实派发中的断线/取消，以及复杂页面性能验收。低 CPU 不能证明低延迟；历史按用例监测的数字不等于全产品压测。
- 真实 AI 模型闭环按用户决定稍后验收；不作为确定性底座已通过的证据，也不为等待模型阻塞其他底座工作。

## E. 恢复实施后的顺序与完成标准

1. **先补能恢复、能停止的生命周期。** A1/A5 处理安装与启动源的早期绑定、原任务终结回读；A2 修同一停机任务的重查。当前遗留占用保留，不用数据库修改、猜测日志或重复安装换取可用状态。若需新的物理运行环境恢复能力，先完成正式设计与证明，再申请具体重启授权。
2. **纠正操作语义。** A3/A4 修真实按键与显示屏事实。测试必须观察不同按键效果和正确屏幕，不用能力列表或测试替身充当设备验收。
3. **统一热点责任。** B1/B2/B4 先解决重复平台检查、错误活跃计数和重复编译；B3/B5/B6 做历史规模、AX 所有权和 iOS 观察分层。每项先确认调用次数/分配，再量测实际改善，不能以延长 timeout 代替。
4. **完成产品入口与规则流转。** C1/C3/C5 共用现有 Engine API；C2 接真实字节通道；C4 单独验收有状态规则，不能混称固定规则复用。协议修改从 schema 生成所有消费者，不手写第二套映射。
5. **同一最终候选收尾。** 先复跑失败用例，全部通过后跑对应完整集合；分别记录三端、真机/模拟器、系统版本、原生/Hybrid/网络业务。输出 P50/P95、冷/热启动、采集/操作/断言/关闭耗时，以及 Engine 和原生进程 CPU/RSS、FD/线程/端口、长跑增长。最后更新来源绑定和交付状态。

完成的判据是：具体问题已修、主线程已复核最终差异、对应回归与设备证明成立、最终候选和文档一致。子线程报告、自测、编译通过或旧包的通过都不能单独替代这些条件。**目前实施进行中，尚未达到整轮完成判据。**

## 审查来源与限制

详细分报告位于本地 `.checks/parallel-final-audit-20261023/`：`engine-review.md`、`native-review.md`、`product-review.md`，分别保留路径、行号和覆盖范围。它们是本轮工作记录；本文包含可独立阅读的结论与整改标准。

主线程已复核以上 17 项关联源码、合同与关键上下游，并检查原生记录的通过边界。当前已经进入实现后的逐项复核，不能用实现子线程报告代替主线程检查。新增检查与实施报告分别记录于同一 `.checks/parallel-final-audit-20261023/` 目录，最终候选尚未建立，因此不继承旧包的设备结果。

## 本轮实施与验证状态

下列状态覆盖当前工作区整改；最终统一检查的原始输出保存在 `.checks/parallel-final-audit-20261023/` 和 `.checks/verification/`。这些目录中的旧检查只证明各自的源码检查点，不能替代最后一次源清单与构建结果。

| 项目 | 已实施的产品逻辑 | 验证及仍缺的边界 |
| --- | --- | --- |
| A1 | Preparation、独立 App 管理、Native install/reset 共用一个鸿蒙安装源。原 owner 在准备副作用前持久保存原任务，在唯一 decision 前持久保存真实 ready；恢复只读取原任务。原始终结记录先保存，再分别核对 producer 退出和材料关闭。 | 协议、故障注入、适配器、Native owner、阶段聚合回归及主线程源码复核完成；Authority 最终全包 race 通过（468.133 s）。四轮真机仅资格探针，无 BMS，不算产品安装验收。旧无源绑定的未知安装不迁移、不重放，仍未解除。 |
| A2 / B3 | 关闭 owner 与各调用者等待分离；后续 Close 重新核对真实完成状态，不缓存首次等待失败。恢复按待处理 owner 查询及索引，批量读取原授权义务。 | 定向 race 已通过；最终统一检查另记。真实大历史启动耗时、内存和停机仍须量测。 |
| A3 / A4 / B5 | Escape 与 Back 使用各自原语；鸿蒙键盘事实限定采集 display0；Android 临时 AX 遍历明确 owned/borrowed，异常路径释放 owned 节点。 | 平台 fixture、Android 单测/lint/构建通过；API30–32 长循环、多屏和当前候选实际按键验证仍缺。 |
| A5 | 匹配 hello 后观察或控制资格失败仍保留仅用于收尾的来源绑定，不发布可用设备；来源无法核对时保持未知。 | 身份错配、观察失败、关闭限定回归通过；真实设备失败/关闭链仍待当前包验证。 |
| B1 | 单次 WebView inventory 返回同次 owner，删除重复外层扫描，保留库存前后及 Attach/DOM 身份核对。 | WebView race、实际 Chromium 两项测试通过，无 skip；手机复杂页面耗时待测。 |
| B2 / B4 | 空闲 TLS tunnel 与业务 request/stream 活跃数分离；绑定接纳时生成不可变编译计划，复用 protobuf descriptors 和静态 wire bytes，预算及释放归绑定。 | 定向关闭/H2/gRPC/预算与整改后 netplane 全包 race 通过（292.152 s）。不可将本地代理数据当六环境验收。 |
| B6 | iOS readiness 候选省去全树 hitPoint；clickable 表达式预先选择完整采集，签名投影不改原始事实，最终目标校验保留。 | production fixture、selector/Authority race、iOS Runner/Demo 模拟器构建通过；复杂页面时延、遮挡/动态替换真机验证仍缺。 |
| C1 / C5 | Mac/Web 基础 App 管理不依赖工作区，原请求定位在派发前保存；准入拒绝显式返回，已接受请求保留原 operation。接现有 stop/drain/status；Mac 离线核对不自启。 | API、客户端与 Rust 回归通过；实际 Mac/Web 界面及回执丢失验证待最终候选。 |
| C2 | React 整包 Blob 移除；Mac 有界分块落盘，Web 同源字节流。流注册先于停机准入，取消中断阻塞写，归档收尾后释放 reservation。原生 picker 回调保留真实所有权。 | 取消、背压、写失败、重复消费、停机竞态及 Rust 桥回归通过；实际大报告峰值 RSS、保存窗和中断验收仍缺。 |
| C3 | 应用不可变 saved revision；preview 仅只读辅助，不作资格门槛。合同、CLI/MCP、API 和 UI 同步切换，无旧 ApplyReview 兼容。 | canonical 生成检查与相关回归通过；最终统一检查另记。 |
| C4 | 默认 binding 隔离，显式 stateId 共享同工作区/revision/program；分配持久化，reset 新 generation，旧绑定固定旧 generation。原始 Flow、计数与 allocation 在既有 publisher 同一个 FULL 事务提交；无独立分配事务。报告/归档冻结 revision 和原始 decision。 | 并发、耗尽、Delay、取消、重启、reset、配额/savepoint、SQL 失败与归档回归通过。当前未引入跨手工会话/作者 DSL 的 saved revision 引用新语法；状态元数据按现有持久记录保留，无自动 GC。 |
| C6 | README 和 CLI 参考改为实际领域命令及命名参数，删除过期示例，不恢复旧 alias。 | 最终目录、生成和链接检查另记。 |

### 已测的性能改善及其范围

同一 Mac、本地回环代理、真实 FULL SQLite、固定 1 KiB Mock、200 请求/8 并发，三次非 instrumented 测量：有状态 Mock 总时长由约 1960–2076 ms 降至 839–859 ms，P95 由约 114–145 ms 降至 43–45 ms。实际 SQLite hook 计数中，独立 allocation 提交 200→0、总提交约 301→51、Flow 写入 600→400；证据条目数保持不变。

静态 Mock 观察到的时延基本相当，但分配中位数约增加 6.9 KB/请求与 111 次分配；有状态分配字节约减少 4.7 KB/请求。数据是局部代理测量，不代表 Engine 整体 CPU、峰值 RSS、手机操作速度或长期稳定性已经验收。完整参数和原始日志见本轮 `c4-performance-implementation.md`。

### 交付原则

Android 单测/lint/APK/Demo、iOS Simulator Runner/Demo、Harmony Mobile/Runner/Demo 构建均已有本轮通过记录；最终候选仍须绑定统一源清单、完整检查和实际打包结果。构建不等于手机测试。旧安装的 Engine/App/MCP 不因源码已修改而自动成为当前版本；本轮未通过覆盖运行中的二进制或修改设备数据库绕过升级。

当前仍不能宣布六环境完整验收、API22/23 实测、真实 AI 模型闭环或长期压测全部完成。主线程最终检查与候选结果以实际收据为准，不继承旧包的成功。


## 统一检查新发现：本机 Apple Vision OCR 阻塞

本轮统一检查中，原 OCR 正向集成再次失败。没有通过降低识别精度、修改 revision、放宽断言、跳过用例、增加生产 timeout 或重跑求通过消除这条失败。

已经完成的隔离取证如下；默认参数均为原 700×180 PNG、en-US、accurate、revision3，识别期望不变：

| 对照 | 结果与能说明的边界 |
| --- | --- |
| 原整套运行 | 18.09 s 返回通用 `SCREEN_TEXT_RECOGNITION_FAILED`；原 NSError 已被旧桥丢弃，不能补造该次错误域。 |
| 原参数独立/整包诊断 | 30 s 原预算到达后真正取消；实际 native 退出约 32–34 s，原 NSError 为 `Swift.CancellationError/1`。 |
| 公开 computeStage 选择 CPU | 系统报告支持 CPU、已选中并读回 CPU，仍约 33.9 s 后取消；系统日志仍有 E5 模型编译。没有证明 CPU 策略可修复。 |
| 旧公开 usesCPUOnly 接口 | 读回 true，仍约 33.5 s 后取消；没有采用这一策略。 |
| 仅隔离探针将观察上限设为 90 s | 34.45 s 自然失败，`cancelled=false`、`TextRecognition.CRImageReaderError/1`。不是 90 s 到期，不能据此放大生产预算。 |
| 同流程移到非主线程 | 确认 `mainThread=false`，仍约 32 s 后随原 30 s 预算取消；没有采用线程搬移策略。 |

两份原生调用栈落在 TextRecognition → Espresso E5 AOT → ANECompiler 模型编译/核验。它们证明这些调用的实际耗时位置，不证明 Apple 私有错误码1的更细原因，也不能把不同 domain 的 code1混为一类。探针不改变产品，所有已结束，未驱动设备。

**已修的代码缺陷是错误诊断丢失：** Cgo 现在保留原 NSError 的有界 domain 与精确十进制 code；Go 保持原公开操作码及取消错误链；API 在 `error.data` 提供同源诊断。缺失、矛盾或无效识别输出不能成为“已知空文字”。原 Cgo/取消回调仍共同完成后才释放 owner。此修改没有伪称模型识别故障已修。

**尚未解决的验证阻塞是本机原 OCR 模型的识别失败。** 本轮最终候选可以构建、签名和交付检查，但不能因此改记全量本地验收或完整产品通过。继续处理这项需要对宿主 SDK/模型作进一步明确方案；不能静默换后端、改调用者已固定的模型配置或把错误降级成成功。实际记录位于 `.checks/parallel-final-audit-20261023/ocr-error-probe/`，与17项整改及设备验收分开。
