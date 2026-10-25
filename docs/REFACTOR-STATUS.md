# Vilox 重构当前状态

更新：2026-10-25。此文件只描述当前状态；旧阶段叙述已保存在`.checks/goal-trace-closeout-20261025/status-before-consolidation.md`，不作为当前完成证明。

## 通用底座本地交付检查：已通过（2026-10-25）

完整收据：`.checks/final-foundation-acceptance-20261025/DELIVERY.json`；全仓报告：`.checks/verification/run-en5omp2t/results.json`。Go依赖核对／vet／全仓race、Worker154项、Studio368项与构建、打包73项、Rust44项、iOS原生函数/读取生命周期、鸿蒙166项、临时Engine端到端和并发取消全部通过，检查期间源码未变。

首轮完整检查曾因两份测试请求漏projection而失败；鸿蒙测试还绕过了正式schema。失败收据`.checks/verification/run-lh6xjdeu/results.json`保留。修复只改`engine/internal/contracts/protocol_contract_test.go`和`device/harmony/tests/read-cancellation.test.mjs`，生产代码逐文件核对未变。鸿蒙使用正式校验器，并从tree／pixels／combined及candidate的实际SDK调用序列生成全部取消点，不再依赖固定RPC总数；缺少/非法投影必须在SDK接入前被拒绝。

当前安装生产源码快照仍为9249fb0a…，完整检查快照为d150094b…；两者仅上述两份测试文件不同。CLI／Engine／Studio生产代码与检查对应源码一致，因此未为测试修正重复换包。CLI和MCP原8条运行逐项一致；Mac和Web均读取同一工作区，Web历史矩阵为24行×5列、110个适用通过单元格和10个平台跳过。此项只读取历史报告，没有重跑设备或模型。

本轮本地交付检查已收尾；当前尚未Git提交或推送。真实模型、新目标流程五设备/性能，以及私有业务迁移继续以下方待验收清单为准，不能将本地检查写成这些范围已通过。

## 当前执行范围

GPT主线程实现与复核；没有新增子代理或Opus。分支main，Git基线b1c43927。当前未提交的重构源码保留，本轮没有提交、推送或改动独立Dev会话。

产品名Vilox Studio，Core／CLI／Engine／Test／手机产品及随包业务扩展的源码版本1.1.1；Dev独立3.0.0。协议2.0.0。保留原Vilox Demo（dev.vilox.demo）。Test只读取显式需求/协议资料，不扫描源码或.knowledge；知识与开发解释归Dev。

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

最近已完成交付的源码快照为9249fb0a…，包含本轮轨迹顺序修正和文档边界纠正。CLI为`~/bin/vilox`，Mac为`~/Applications/Vilox Studio.app`，共用`~/Library/Application Support/dev.vilox.studio`。之前8条运行和原工作区逐项核对未变；当前已安装MCP通过初始化、显式工作区选择及读取相同8条记录，Codex当前会话旧MCP热切换未验证。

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

1. 真实模型闭环和视觉/文字准确率：当前用途未配置，用户已决定后置；未调用付费模型。
2. 新感知和目标循环的五设备业务/性能验收：本轮未执行。iOS真机仍按用户要求后置，不据旧Demo结果宣称新功能通过。
3. Bilibili私有业务：当前App协议/定位/预期、剩余244个旧搜索定义迁移和Provider精确绑定不属于通用底座已完成证明。各项最新权限和迁移状态需以私有仓库PROVIDER-STATUS.md核对，本轮没有重新执行内网写入或改Dev。

当前测试、安装、限制和后续工作以此清单为准，不以历史“正在运行”“未安装”的阶段描述推翻后续收据。
