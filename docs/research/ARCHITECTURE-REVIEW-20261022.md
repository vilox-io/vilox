# Vilox 最终架构讨论与依据

日期：2026-10-22。用户指定 Pi `claude-opus-5-5`、`xhigh`。父线程 Codex GPT 负责需求、源码核对、取舍和文档，Pi 只使用 read/grep/find/ls 做独立规划和审查。最初设计基线及报告均保留；其后版本调整与方案已提交为 `865edb7`。本次续审只改文档，没有产品代码修改、构建、设备/模型验收或服务变更。

唯一目标文档：[FINAL-VILOX-ARCHITECTURE.md](../FINAL-VILOX-ARCHITECTURE.md)。[来源清单](ARCHITECTURE-REVIEW-20261022.sources.json)保存基线、固定 SHA、选读路径、报告哈希和模型配置。原研究总表仍由[调研入口](README.md)管理；项目入表、HEAD 核对、定向源码阅读、全仓审计、运行验证是不同覆盖程度。

## 讨论过程与实际分歧

前三轮均以用户场景和当前调用链讨论，第一轮不读父线程未完成草案。后续反馈传入实际报告和完整需求，不要求赞同预设架构。最终稿另外进行只读 reviewer 审查，由父线程复核；工作进程的 completed_pending_review 本身不算接受。

| 议题 | Pi 的初始意见或争议 | 最终取舍与理由 |
|---|---|---|
| 公共包 | 第一轮建议 `@vilox/client` 子路径，反对三个 SDK，认为会重复 schema/等待 | 父线程指出重复不是拆包的必然结果；第二轮接受两个薄领域 SDK + Wright，复用私有生成组件。满足用户已提出的独立分发需求，不另增加公开 client/rpc 产品 |
| Go runtime | 完整产品保持一个 daemon；第三方是否需要独立最小运行 | 前七轮采用显式领域组合；第八九轮改为同源运行时按需 factory 与组件清单，基础安装不带 UI/Node，SDK attach 或显式自有 child，不拆三个永久后台服务、不宣传 Node 直接嵌入 Go |
| 实例互斥 | 第二轮认为 stateRoot 锁 + 硬件 OS 锁即可，复杂度很小 | 父线程反驳进程死后锁释放不证明原生输入完成；第三轮查源码确认跨 store fence 不可见。增加每硬件持久 owner **引用**，回原 store 恢复，不复制输入日志。路由槽也需跨实例归属 |
| 原文与权限 | 第二轮建议 browser 默认无 raw、查看需确认 | 父线程拒绝每次查看审批。按工作区已授权能力查看原文；面向模型默认安全视图。浏览器有独立 principal，同源检查，不能借 desktop 全权 token |
| 等待/定位 | 第一轮提议新增 ui.waitFor/ui.act，TS 与 Go 各有入口 | 原生 Selector/actionability/wait 统一 Go Device；手工/attempt 只换授权上下文。SDK 构造 AST；滚动独立持久输入，unknown 不重试，不引入别名兜底 |
| 取消/重试 | 第二轮把下发后取消直接记 unknown，认为 draining 后可以自动重试 | 父线程纠正：取消不决定结算。固定同 store/owner/body 且合同允许时重复查询原 ID；不跨新库重派发，不承诺 exactly-once。第三轮确认 planned/not_sent 取消窗口需正式结算 |
| 网络状态 | 第一轮建议可变计数存在内存；第二轮未读到需求原文，暂缓共享语义 | 不可变 Mock revision 与独立持久状态分开，默认 binding 隔离、显式共享 stateKey。序号先可靠分配再发送，交付中断不假装未发生 |
| 知识 | 每模型调用重新读取；随后建议变化即拒绝保存 | 每次规划固定 context bundle，多轮不混版。变化时保留候选和原快照、标 stale/review_required，冻结/执行明确版本；case CAS 冲突仍拒绝，不能混成同一问题 |
| Worker/性能 | 是否池化任意作者代码、是否换代理栈 | 每活跃 attempt 独立 worker，有界并发；不因总用例数常驻几百进程。保留 Go 数据面，按测量优化，不用语言或架构图证明性能 |

父线程还明确拒绝第三轮提出的“原库丢失可人工 forfeited_unknown 后解锁”：人工记录不是原输入终态或旧执行源关闭证明。第三轮“整个 runtime 无 cgo”也不成立；当前 `privacy/keychain_darwin.go` 明确使用 cgo/Security.framework。这两点未进入最终方案。不要把 Pi 报告整体当作事实或批准记录。

第四轮对实际最终稿给出 `changes_requested`：要求补固定 owner 引用位置、版本错配、原库丢失限制、browser human-kind 差距、MCP 默认安全视图，以及 planned 措辞和 Wright 依赖。父线程核对源码后修订，并追加代码组织映射、KeyStore storeId 命名空间、普通透传不加 Mock 状态事务和按需 CA 的差距；修订稿另交 reviewer 复审。审查提到归档文档里旧 iOS 恢复缺口，父线程未把它当当前事实；当前 `runtime_recovery.go` 已有模拟器恢复逻辑，真正未支持的是缺少原 store 的独立接管。

第五轮独立复审给出 `REVIEW_VERDICT: pass`，确认上述修订与目标/现状边界；其本轮源码复核仅覆盖恢复与 Netplane 片段，不等于再次全仓审计。父线程随后发现代码组织表误列了不存在的 `networkcore` 目录，已改为实际 `engine/internal/netplane` 内的协议处理子模块；此项路径校正及本审查记录另做最终增量复审。设计审查通过不代表当前产品、设备、模型或发行验收通过。

第六轮因输出多个 verdict 标记而协议失败，不算有效审查；第七轮重新做限定增量复审，返回 pass。来源清单保留两轮的实际状态、读取范围与报告/结果哈希，不将失败轮次隐去，也不把第七轮扩写为全仓通过。

第二轮任务的两个需求/报告相对路径未被工具找到，所以其需求覆盖不完整。第三轮改为绝对路径，工具事件确认完整读到需求、第一二轮报告及父草案后再讨论；没有把第二轮缺失项算成已审查。每轮请求与实际 outbound payload 均记录 `claude-opus-5-5/xhigh`，不是只改任务标题；这只能证明发出的 model/effort，不能证明提供方内部计算过程。

## 主要源码依据与吸收边界

2026-10-22T07:16:46Z 重新核对 12 个仓库远程 HEAD，固定 SHA 见来源清单。下面是父线程选读、用于本次取舍的调用链；不是宣称全面读完十二个项目。Pi 第一轮自身只选读了 agent-device/MobileNext 的一部分，不能把父线程调研全算成 Pi 审计。

| 来源与固定源码 | 可吸收 | 不照搬/不推断 |
|---|---|---|
| [agent-device client](https://github.com/callstack/agent-device/blob/9935ef51c2e9c06c15b009bbd1cf66ba35afee5c/src/agent-device-client.ts)、[idle reap](https://github.com/callstack/agent-device/blob/9935ef51c2e9c06c15b009bbd1cf66ba35afee5c/packages/daemon/src/sessions/server/daemon-idle-reap.ts) | typed client、精确实例绑定、owned/attach 生命周期、活跃资源判断 | 不照搬所有层级；它有 embedded Node runtime，不意味着 Go 可直接嵌入 Node |
| [MobileNext Go daemon](https://github.com/mobile-next/mobilecli/blob/31e0f7d1ba4d088d945c35aabc90ea8d2a34345c/daemon/server.go)、[mobile-mcp](https://github.com/mobile-next/mobile-mcp/blob/c659f8ee34873a832adea7daca9c69172d887e70/src/mobilecli.ts)、[mobilewright test](https://github.com/mobile-next/mobilewright/blob/9f5db7b0a9a84b505b493d96c1d7d84fd0da1d3d/packages/test/src/fixtures.ts) | 基础设备工具/驱动、MCP 和测试作者层分工；进程可跨命令复用 | mobilewright/test 复用 Playwright Test，不代表 MCP 必须经过它；不照搬每动作同步 shell。独立 cli/mcp 同名仓有占位内容，不能以仓名判断已完成能力 |
| [iCTRL JSON RPC](https://github.com/OpenMinis/iCTRL/blob/874f528759b1b977971a06cc4a3594d169eb77b9/iCTRLKit/JSONRPCServer.swift) | iOS 窄执行服务与自描述调用 | 不照搬私有 API、fallback 或额外配对产品，不认为它含三端测试和 Mock 平台 |
| [Appium main](https://github.com/appium/appium/blob/353e9b11e387ad9ebc3fb7d5b37d9ad84d840c63/packages/appium/lib/main.ts)、[Maestro Orchestra](https://github.com/mobile-dev-inc/Maestro/blob/028c18b9ce7441c117f161da4dfe8007e46fa61d/maestro-orchestra/src/main/java/maestro/orchestra/Orchestra.kt)、[uiautomator2 core](https://github.com/openatx/uiautomator2/blob/bad641e7a8614836833f11ee9a4e07fec1c151c3/uiautomator2/core.py) | 统一 API/平台执行器分开、会话关闭与服务器关闭分开、只收自己创建的进程 | 不因此强制完整 WebDriver/新测试 runner，也不推断三端能力相同 |
| [mitmproxy master](https://github.com/mitmproxy/mitmproxy/blob/f6c166c1e69638f55090bd59da27714c47edba1b/mitmproxy/master.py)、[addon manager](https://github.com/mitmproxy/mitmproxy/blob/f6c166c1e69638f55090bd59da27714c47edba1b/mitmproxy/addonmanager.py) | 转发数据面与交互/扩展分离，流式与整包修改有明确边界 | 不因为成熟就默认把 Python 服务加入 Go 产品；未做当前候选同环境吞吐对照 |

MobileRun、DITING、Google AndroidWorld、Artemis、Midscene、两个 iphone-use、Detox/Espresso、Goblin/Hassan/bmitmproxy、proxypin 与 gradation_air 等较早选读结论见[最新源码复核](CURRENT-SOURCE-REASSESSMENT-20261021.md)、[感知比较](SCREEN-PERCEPTION-COMPARISON.md)和[项目总表](UPSTREAM-TRACKING.md)。本轮没有把它们全量重审，不将其名称当作新决定的直接证据。用户已提供项目的检索边界见[历史项目来源](USER-PROJECT-HISTORY.md)，不假设存在云端聊天遗漏。

## 当前源码的关键差距

父线程亲读入口、合同、权限和下游实现，确认：

- Mac/网页直接调用 Engine，不经 Wright；Go Engine 已含规划/模型/verdict，旧文档的“唯一智能层”错误。
- 唯一 npm 包是 Wright，尚无可独立安装的 Device/Network 包；通用 EnginePort 不等于这些 SDK 已完成。
- `network.open` 必填 deviceId、Netplane listener 按设备索引；Mock rule 哈希不代表命中计数/顺序已实现。
- CLI/MCP 尚无统一自动启动与 idle 退出；DefaultRoot 全局锁阻止多个 stateRoot；不能直接照抄为独立复用机制。
- MCP 的 permits、委托 scope 与 human kind 检查没有完整基础能力闭环；Web self-UDS 使用 desktop token，须正式改造。
- actionability 有 TS 循环和 Go wait，实际 Locator 默认来自 context；不能把 helper 10s 默认值当实际测速。
- RunPlan 的冻结/hash、CaseVersion 的 create-only、accepted baseline 与最终 CAS 已有代码；应保留，不重写成另一个状态机。
- planned/not_sent 在提交后取消的窗口可遗留，重复 ID 返回路径不足以代表成功；属于需要覆盖的状态合同，本文未修产品。
- 当前 KeyStore 默认依赖 macOS Keychain；无头/独立运行和 GC 需要明确组合与错误语义，不允许明文兜底。

历史 r27 有真实候选的 CPU/耗时和适用矩阵记录；没有当前源码与旧版/上游的受控同环境对照。本次只完成设计与静态复核，不复写设备、模型或发行验收结论。完整实施差距、性能实验和验收场景集中于最终文档；不使用“9分/90分”代替它们。

## 第八九轮：产品流程与实施合同续审

在 `main@865edb7` 干净工作区继续讨论。第八轮先独立读完整需求/架构/执行细则，再选读当前 App、CLI/MCP、schema、Device/Network UI 与 Worker 导出；第九轮读取完整第八轮报告、父线程预先形成的缺口清单/草案以及代理端点和退役源码片段。没有进行新的上游全仓审计或设备/模型验证。

- 接受简化：单运行时按需 factory + 实际组件清单，撤回 `device/network/all` 子集实例及升级规则；保留独立安装、显式 child、跨库 owner。
- 补全产品：轻量工作区、资源级 pending、稳定实体导航；工作台聚合已有 verification/run/session，不另立 Task 总状态机；纯 API 测试按资源需求计划，不造设备。
- 接受有界读取：资源/集合失效事件与分页权威快照、游标缺口恢复，替换每事件 full 历史读取；保留原有迟到/读回/权限校验。
- 父线程反驳并修正：review 是技术预览，不是人工审批；scope 不能取代 workspace/owner/CAS/世代；手工 Mock 不要求输入 hold；verification 提交不保证已有 runId；不默认创建本机工作区；App ID 输入并非全部必填；共享计数不跨规则 revision 隐式续用；Flow/TS 不是必须让用户二选一的冲突。
- 操作命名继续统一：命名 RPC/CLI/MCP/SDK 由一个目录生成，内部共用执行链；不因为避免重复 handler 而继续公开旧 raw/manual 输入接口。
- 父线程亲读 `attempt_endpoint.go` 和 `orchestrator/network_endpoint.go`：同 run 端口保留、全历史扫描及 run 末退役不能靠“活跃 listener 少”解释掉。目标改为隔离 attempt/显式共享 scope 退役、有界端口池与活动 claim 索引，记录 App 重启代价及共享证据范围。
- 进一步修正第九轮建议：OS bind 成功不足以接管另一库未退役的 host 地址，持久共享 claim 引用仍必需；编入 Go 的 Netplane/模型客户端不是单独安装服务；Flow 导出不自动写新草稿；已知初始化错误不一律说 unknown；纯 API 来源退役不强迫 Device/App。

最终落点为[产品流程与实施合同](../PRODUCT-AND-IMPLEMENTATION.md)，并同步最终架构、执行合同和能力映射。上述是设计取舍；不是把两份 Pi 报告全文接受，也不是当前产品实施完成。最终候选另做静态一致性复审和父线程实际 diff/链接/生成检查。

第十轮读完六份候选后要求修正：执行细则仍无条件写逐用例关闭入口，取消路径仍写 run 末退役，与显式共享 scope 冲突。父线程同步修正隔离 attempt／共享 scope 的边界，并明确纯 API 不终止设备 App、不受设备 lane 数为零限制。另补网页限制：离线页面只能重连已启动服务，须由 CLI/MCP/Mac 显式启动原实例再打开当前地址，不能从网页凭空启动进程。修订后再做限定静态复审；本记录不提前声明该复审通过。

## 用户确认的后续命名决策

测试作者 SDK 的最终公开名称改为 `@vilox/test`，目标目录 `packages/test`；Device、Network 和 Go Test 的职责不变。历史讨论中的 Wright 保留原文作为当时名称，当前代码仍使用 `@vilox/wright`。实施时同步包清单、导入、锁文件、导出和示例，不增加旧名 alias。本次仅同步目标文档；此前 Pi 静态审查收据绑定此前快照，本次名称修订由父线程另做差异与引用检查。
