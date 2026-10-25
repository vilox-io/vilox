# Vilox 重构当前状态

更新：2026-10-25。此文件只描述当前状态；旧阶段叙述已保存在`.checks/goal-trace-closeout-20261025/status-before-consolidation.md`，不作为当前完成证明。

## 当前推进：性能与跨App通用性复核（2026-10-25）

[整体优化方案](DEVICE-EXECUTION-PERFORMANCE.md)已再次沿上游等待/输入/返回链复核，修正“一律删稳定等待”“持有snapshot天然不可变”“全部读取改长连接”的过宽表述；保留操作级就绪、坐标稳定和当前取消合同。新增来源与具体判断见[深度复核](research/updates/2026-10-25-device-waiting-review.md)。累计9仓45份取回文件，明确函数范围，未执行上游。

此轮源码已实现：作者观察明确投影；属性读取进入独立的native.read，使用实际语义采样、保留值与证据且不产生输入锚点；目标就绪签名与原生派发约束保留原选择器真正依赖的属性，捕获目标仍保持快照绑定。iOS纯树采集去掉图像关联专用的第二轮整树/点击位置采集，候选属性读取不计算整页点击位置；已有焦点的输入不再额外点击。Harmony前台确认去掉额外全局idle，输入阶段去掉重复Component getter。必要的原生目标、上下文、遮挡、坐标与完成检查保留，没有增加输入重放。

已知通用性缺口仍有Harmony有时长后台切回限定singleton。官方任务复用与权限检查已沿系统源码复核，不能用冷启动当恢复；这项尚未解决，也未做跨App设备验收。上述新行为尚未换装和性能复测，下文已通过的三端结果只属于e3088be3基线。

本地检查记录：`.checks/foundation-performance-implementation-20261025/`。R2的Worker155项、打包73项、Harmony171项、Android完整单测/APK、iOS原生函数/Runner及Go全仓vet/race通过。首轮Go检查发现采集编号检查不应依赖目标签名，已修正并复核；R2已签名安装，缓存MCP实际握手vilox-rune/1.1.1并可读取原工作区。

R2三端热点run_be9126c50828a4338ebd083f8072ac77已实际执行并停止于首个失败：三端嵌套列表通过，Android/Harmony输入读取通过；Android长值用例在首次填入占位文本后的读取报OBSERVATION_CAPTURE_CHANGED，尚未到长字符串阶段。整轮为undetermined/cancelled，5个单元格通过，其余未通过或未完成，不能写成9项或完整矩阵验收。没有完整CPU采样，不能据此声称性能目标已达成。

R3修正已在源码完成：将原Observe的有界、仅可信capture_changed允许的重新采集规则统一到capture_read.go，属性读值与Observe共用，不重放输入、不把传输/协议错误当动画；full-facts属性读取也不再发布输入Observation。19.270s定向race通过，完整核心race与签名候选构建正在进行，R3尚未安装和复测。

用户补充要求的执行器命名已清理到源码和产品文档：旧ANDROID_HELPER/HARMONY_HELPER错误码统一为EXECUTOR，不保留别名；实施矩阵从requirements.json重新生成。Android Provider现有测试94.438秒、Harmony 81.695秒通过。上游真实类名、SDK函数与Go测试API不当作Vilox组件命名。该命名修改未换装、未提交；当前运行安装仍是下文e3088be3基线。

## 智能闭环与三端模拟器验收：已完成本轮范围（2026-10-25）

收据与完整报告：`.checks/intelligent-demo-acceptance-20261025/ACCEPTANCE.json`、`ACCEPTANCE.md`、`original-complete-report.json`。用户已恢复真实验收；本轮使用原工作区、原Demo和原三个模拟器（Android5584、iOS27验收实例、Harmony API23），没有新建模拟器、重启手机或清除App数据。

| 场景 | 本轮真实结果 |
| --- | --- |
| 当前Codex宿主有限候选决策 | 三端输入／Enter／提交目标完成；明确条件由Engine独立读取，探索完成不等于业务通过 |
| 同一生成Flow严格复跑资格 | 三端各两次新attempt，6次通过；模型与宿主决策禁止，资格qualified |
| 本轮新造Mock智能搜索 | 三端各4项UI／Mock命中／真实后端未收到搜索检查通过；捕获原文和实际交付body逐字节一致 |
| 固化Mock搜索代码复跑 | 三端通过，没有新Goal或宿主决策；它是TS复跑，不冒充严格Flow依赖证明 |
| 原Demo完整三端矩阵 | 24个注册定义×3台，66次适用执行全通过，6个平台不适用项明确跳过；402个原生输入全部settled_ok，必需清理均closed |

完整矩阵run为`run_2e58c2474d705a5638f68f9c8138d3d7`；Flow资格run为`run_0d7340c72f0cc5ecf012cedecd7ab162`；智能Mock run为`run_25deedc508a8104c6e9183b20751c4a9`。这些结果属于本轮当前执行器和Engine；不是旧五设备报告复用。

实际发现并修复：首条iOS目标的Enter被拒绝OBSERVATION_REQUIRED，尚未派发按键。GoalRunner独立按键分支漏传观察引用；现删除此特例，让key复用既有refreshGoalTarget和Authority，决策后刷新并核对上下文。定向race、orchestrator完整race280.801s、API182.928s和vet通过。CLI／Engine／Studio已按e3088be3…同源签名换装，修复尚未新提交。首条失败探索保留。另有一轮在App launch成功回执前提前开始而prepare_failed，核对原launch完成后新开运行；那是本轮验收编排重叠，没有未知输入重放，失败历史未改写。

完整三端矩阵约595秒；Engine一秒采样CPU中位10.5%、p95 29.1%、峰值104.8%，RSS峰值90.9MiB。另在同一运行中独立代理8并发240个本地HTTP Mock请求全部正确，约159次/秒、p95 82ms，50ms短采样CPU峰值131.6%。百分比按单逻辑核100%计，只统计Engine；不含模拟器、原生Runner或Worker。这个有界负载不是HTTPS／gRPC或吞吐上限证明。

iOS嵌套列表约67.7秒、长文本/追加约62.3秒，仍需性能优化；固定回归没有模型调用，不能把慢归因于模型生成case。真实视觉／文字模型准确率与真机本轮未验。缓存MCP已通过正式插件安装更新；2026-10-25重启后，使用正式engine recover恢复已退出Engine，在同一数据存储上启动当前安装物，当前会话studio.status、workspace.list/select已通过。另一个全新缓存MCP进程实际列出47项只读项目工具并读取这轮完整矩阵为finished/pass；未修改项目权限。收据：`.checks/mcp-cache-closeout-20261025/`。

验收结束时，三个设备网络会话、独立负载代理及临时后端已正常关闭，三台原模拟器保留运行；所有截图均取自真实本轮证据并检查非黑屏。重启后的设备就绪状态未重新作为验收结果。详细资源与单case耗时见同目录`full-suite-performance.json`。

## 通用底座本地交付检查：已通过（2026-10-25）

完整收据：`.checks/final-foundation-acceptance-20261025/DELIVERY.json`；全仓报告：`.checks/verification/run-en5omp2t/results.json`。Go依赖核对／vet／全仓race、Worker154项、Studio368项与构建、打包73项、Rust44项、iOS原生函数/读取生命周期、鸿蒙166项、临时Engine端到端和并发取消全部通过，检查期间源码未变。

首轮完整检查曾因两份测试请求漏projection而失败；鸿蒙测试还绕过了正式schema。失败收据`.checks/verification/run-lh6xjdeu/results.json`保留。修复只改`engine/internal/contracts/protocol_contract_test.go`和`device/harmony/tests/read-cancellation.test.mjs`，生产代码逐文件核对未变。鸿蒙使用正式校验器，并从tree／pixels／combined及candidate的实际SDK调用序列生成全部取消点，不再依赖固定RPC总数；缺少/非法投影必须在SDK接入前被拒绝。

该次交付检查时安装源码快照为9249fb0a…，完整检查快照为d150094b…；两者仅上述两份测试文件不同。CLI／Engine／Studio生产代码与该次检查对应源码一致，因此当时未为测试修正重复换包。CLI和MCP原8条运行逐项一致；Mac和Web均读取同一工作区，Web历史矩阵为24行×5列、110个适用通过单元格和10个平台跳过。该项只读取历史报告，没有重跑设备或模型；后续当前安装与新三端验收见上文。

375个重构文件已提交到本地main（c6edc1c2），未推送；后续目标按键修复与本轮文档尚未提交。真实模型、新目标流程五设备/性能，以及私有业务迁移继续以下方待验收清单为准，不能将本地检查写成这些范围已通过。

## 当前执行范围

GPT主线程实现与复核；没有新增子代理或Opus。分支main，当前HEAD c6edc1c2。后续未提交的目标按键修复保留；本轮没有新提交、推送或改动独立Dev会话。

产品名Vilox Studio，Core／CLI／Engine／Test／手机产品及随包业务扩展的源码版本1.1.1；Dev独立发布，其版本由所属会话维护。协议2.0.0。保留原Vilox Demo（dev.vilox.demo）。Test只读取显式需求/协议资料，不扫描源码或.knowledge；知识与开发解释归Dev。

插件显示名Vilox Test、Skill显示名Vilox Testing；MCP服务名按用户要求沿用vilox-rune，工具前缀仍为vilox_。源码与打包入口已统一，R2已通过正常构建/安装和codex plugin add刷新，缓存中实际初始化已确认为vilox-rune；没有手改Codex缓存。

## 已实现的底座

- Go Engine独占设备输入、调度、网络、证据和结论；Mac/Web、CLI、MCP为客户端，测试作者API及Node Worker复用同一引擎。Mac/Web入口均保留，运行时可启动或复用，不再五分钟空闲退出。
- Engine/native/shared权威合同分开，一条生成管线管理；三端原生执行器实现tree／pixels／combined投影。普通语义定位不强制截图；图像基线只取截图。
- 自然语言探索、agent.act和宿主有限候选决策共用GoalRunner；原生及绑定DOM目标、精确具名输入、明确完成条件、动作证据和取消保持同一执行所有者。
- 轨迹编译为可编辑Flow，保留真实动作、输入、明确UI/DOM检查、Mock和setup/cleanup。非可移植或视觉步骤保留模型依赖。探索结束不等于测试通过；case.qualify通过禁止模型的实际新attempt检查固定产物，不自动接受基线。
- 生成、决策、视觉、文字提取为四用途；Decision／Jev继续走专用有限问题协议，图像输入不会改成通用生成。Jev图像资产需要明确启用；不静默丢图或换模型。
- agent.readText已接真实RapidOCR API及VLM协议，支持已有帧、无缩放ROI、原图坐标、原文和来源证据；OCR保留真实score，VLM不伪造置信度。结果不能直接变成节点或获得输入权。
- 五种只读感知操作共用取消接入边界。query/watch在采集前核对用途，watch复用本次绑定/会话；没有模型绑定不先消耗设备采集。
- 独立App管理、独立抓包/Mock、多设备隔离与共享Mock资产、原始流量/请求字段、gRPC描述符等保留在现有产品内。CLI和testing扩展由同一扩展管理器管理，业务代码不进入通用设备底座。
- Apple Vision专用OCR／screen.read、旧单步ModelAction、旧设备boot恢复和协议兼容分支已移除。没有token套餐/计价/预算、脱敏链、设备配对钥匙串或本地证据加密；抓包CA、平台签名和实际模型服务认证保留。

完整设计：[最终架构](FINAL-VILOX-ARCHITECTURE.md)、[底座升级方案](FOUNDATION-UPGRADE-PROPOSAL.md)、[界面感知设计](SCREEN-PERCEPTION-DESIGN.md)。

## 本轮已收掉的问题

Go轨迹编译器会扫描后续可移植selector，并在setup中自动添加“等待其可见”。这会把未来页面控件提前当作启动条件：例如Back之后才出现的搜索控件，执行Back前便开始等待；模型动作之后的目标也会被提前等待；明确“等待加载消失”还可能被改成相反的可见条件。

已删除这层推测性等待。每步复用Locator／Authority原有的可操作性等待；记录中的显式wait按原条件、原顺序保留，没有放宽超时或修改预期。Go生成的真实Flow由实际Worker parser/executor复现：修复前两种流程失败，修复后通过；显式消失等待也保留。设备和模型回调为受控注入，这不是手机验收。

本轮定向race、orchestrator完整race237.811s、API完整race147.217s及vet通过。最终CLI／Engine／Studio已同源签名安装，MCP读回的8条记录与换包前一致；Studio实际窗口确认在线和原报告。记录：`.checks/goal-trace-closeout-20261025/closeout.json`。

## 当前已安装版本与证据

前轮交付源码快照9249fb0a…覆盖轨迹顺序修正；当前实际安装为e3088be3…，包含上述目标按键修复，安装标识install_3390554dcd3fd51a0cc0bf5e369fa04b。CLI为`~/bin/vilox`，Mac为`~/Applications/Vilox Studio.app`，共用`~/Library/Application Support/dev.vilox.studio`。历史8条运行和原工作区仍保留；本轮新增矩阵与智能闭环收据见上文，当前MCP初始化、显式选择及实际读取本轮矩阵已通过。

| 检查范围 | 已完成证据 | 实际边界 |
| --- | --- | --- |
| 感知路由、文字读取、SDK、界面 | Worker154、Studio368、打包73、相关Go包race/vet通过 | 受控协议和实际HTTP传输，不等于真实模型准确率 |
| 轨迹顺序、取消接入与用途前置检查 | Go产物→实际Worker定向检查；orchestrator完整race237.811s、API147.217s及vet通过 | 代码检查后只修正文档，非文档源码逐项核对未变；安装快照9249fb0a… |
| CLI／Engine／Studio同源安装 | 签名安装与ready、界面和记录读回通过 | 无发行公证；未推送 |
| 可选RapidOCR服务 | 合成中英文、小字、长数字、深浅主题，1/3/5并发字段检查及Go adapter读回通过 | 没有与付费VLM做横评，不是三端业务截图验收 |
| 历史五设备Demo矩阵 | 24个注册定义，每台22个适用执行，历史110次适用执行 | 旧源码/安装物的验收，不覆盖本轮新感知与目标循环 |

主要收据：`.checks/goal-trace-closeout-20261025/closeout.json`、`.checks/perception-implementation-20261025/delivery-status.json`、`.checks/perception-closeout-20261025/closeout.json`、`.checks/device-execution-final-20261024/progress.json`。

## 性能事实与当前限制

- 可选RapidOCR small模型本地合成样图默认线程CPU峰值867%、RSS1.50GB；同模型限制线程降至568%但延迟增加，RSS仍1.48GB。因此只接可选HTTP服务，不捆绑Python／ONNX，不默认常驻加载OCR；临时评测服务已关闭。
- 前一轮无任务Engine短时采样CPU0–0.1%、RSS约36MB。这不是五设备活动负载或真实模型延迟证明。
- 纯文本Jev自动先做OCR再决策的策略没有实现，当前图像Goal需要真正支持图像的决策配置；不把该未来能力算作已完成。
- 真正的快速、稳定、准确仍需用同一组真实场景检查采集/推理/执行分段耗时及CPU/RSS；不能用本机协议测试代替。

## 尚待完成及已后置的验收

1. 外部Decision／Jev／视觉／文字模型准确率与横评：用途仍未配置，未调用付费模型。Codex宿主驱动的本轮智能闭环已通过，不能代替这些后端准确率验收。
2. 真机与更完整性能验收：本轮三端模拟器当前Demo全量及有界代理负载已通过；Android／Harmony真机和iOS真机未执行。iOS真机仍按用户要求后置。iOS较慢case需有针对性的性能改进，HTTPS／gRPC压力测试未执行。
3. 性能优化尚待实施：[设备执行底座性能方案](DEVICE-EXECUTION-PERFORMANCE.md)已按三端基线与7仓当前源码整理；明确读取计划、平台热点、统一操作边界与同基线验收，不等于优化已交付。Codex缓存MCP的本轮只读接入已通过。
4. Bilibili私有业务：当前App协议/定位/预期、剩余244个旧搜索定义迁移和Provider精确绑定不属于通用底座已完成证明。各项最新权限和迁移状态需以私有仓库PROVIDER-STATUS.md核对，本轮没有重新执行内网写入或改Dev。

当前测试、安装、限制和后续工作以此清单为准，不以历史“正在运行”“未安装”的阶段描述推翻后续收据。

## Studio 当前窗口核对（2026-10-25）

主线程按显示名cua.getApp误打开了.checks中的历史候选，导致两个App；已退出历史PID91234，只保留正式安装路径/Users/aeatho/Applications/Vilox Studio.app的PID71045。正式窗口实际显示引擎在线、原工作区以及上述新运行报告。后续只按完整安装路径定位，不能再以名称启动历史构建副本。此项为操作纠正，没有增加第二套连接逻辑或后台服务。

## 当前R4完整重复验收与R5回收整改（2026-10-25）

R4同源签名安装源码64b95c92…在原三台模拟器上连续完成三轮原24定义（66适用执行/6跳过每轮），总198次适用执行、630项检查通过，1195次原生操作全部settled_ok，无额外attempt重试，所有必需run/attempt资源闭合。日志与收据：`.checks/foundation-performance-implementation-20261025/THREE-ROUND-ACCEPTANCE.md`、`three-round-acceptance.json`。

墙钟502.7／486.3／507.8秒，中位502.7秒；Engine CPU峰值75.0／62.5／63.2%单核，RSS峰98.3／84.8／97.8MiB。包含监控CLI读取开销，0.5秒ps累计CPU差采样；与前轮单轮595秒不同采样/负载仅参考约15.5%下降，未满足30%工程目标，不能声称极致性能验收或全部通用性完成。

首轮后Android模拟器退出，第二次start在派发前拒绝，无测试输入；已恢复同一AVD、新接入后完成另两轮。旧Android父代理net_7f993519…跨重启关闭未获确认，保留unresolved，没有清库；后两轮显式选择新独立网络会话和端口。所有当前使用的三父会话已正式关闭。

回收根因在Android proxyAbsenceTransport：只读新承载检查仍绑定旧boot。R5已在同一硬件的新承载上实测并钉住当前boot，完整清单前后核对，不继承旧删除权、不改旧metadata。定向race11.143s，完整Android provider103.823s及proxyroute8.357s通过；R5正常候选构建/签名通过，Studio构建中，尚未安装、尚未通过正式接口关闭旧记录，不能算实际收尾完成。

仍待完成：旧资源实际回收；iOS/Harmony按字段/范围的进一步定向采集与性能目标；Harmony非singleton后台切回；跨App、真实模型与本轮物理设备验收。新命名MCP沿用vilox-rune，当前Mac只运行完整安装路径的一份Vilox Studio。

### R5旧代理回收实际关闭

R5源码f2edb980…已正常签名换装CLI/Engine/Studio/缓存插件。完整Android provider103.823s、proxyroute8.357s检查通过；父级diff核对后，使用正式network.close成功关闭原net_7f993519…，network.route读回原route_f79fe747…为closed并附只读缺失证明，原metadata不改、无直接DB修复。三当前父会话均关闭，合成后端正常停止并核实59786不再监听。当前安装元数据和限度见`.checks/foundation-performance-implementation-20261025/CURRENT-DELIVERY.json`。

正式App按绝对安装路径打开且实际在线，21条原运行可见；没有开启历史候选。此修正只影响Android旧route的只读回收，R4三轮UI通过证据不冒充已在R5重复执行。30%工程性能目标、定向采集、跨App及非singleton通用性仍未完成。
