# 决策模型、智能测试与用例沉淀：源码复核

日期：2026-10-24（America/Los_Angeles）。状态：**研究与设计，未实施、未调用付费模型、未执行设备测试**。

输入是当前 Vilox 侧聊的主题交接，不是逐字导出的聊天日志。主线程重新读当前实现、核对官方协议、查询11个远程 HEAD，并取回41份固定提交文件；取回不等于全文深审。除侧聊选取的决策项目，还独立复核iCTRL、Mobilewright、Maestro、Midscene、ARTEMIS及AndroidWorld的执行、缓存和判定机制。本文是底座升级的来源记录，[最终建议版在这里](../../FOUNDATION-UPGRADE-PROPOSAL.md)。

## 1. 先纠正现状

当前基线为1.1.1，Dev独立3.0.0：

- Test 的 LoadContext 已改为显式 documentRefs；没有自动读取 .knowledge。侧聊中的旧上下文描述不能照用。
- Gateway.Decide 仍是普通生成请求；原生 Jev/OpenAI Decisions 未接入。
- agent.act 仍是单轮动作；explore 已有循环，但输出 requires 为空，不能称完整测试用例已自动沉淀。
- 每次 Authority.Observe 都采集/保存树与截图；模型 HTTP 连接每次创建后关闭。它们是本次性能设计的明确源码依据，不是从模型宣传推断的瓶颈。
- 单一 schema 还向手机生成 Workspace、PlannedCase、ModelConfiguration，存在电脑端与原生端合同耦合。
- 现有视觉目标和 odiff 基线比较值得保留。screen.read才显式调用本地OCR，普通Locator并不隐式执行它。因此独立复核后建议保留按需OCR，撤回初稿“删除OCR”的取舍；没有执行删除。

## 2. 固定版本与实际读取范围

| 项目 | 本轮 HEAD | 读取范围 | 边界 |
| --- | --- | --- | --- |
| tester-army/e2e | 69e123b17e04ed624df16d32f3b1ef95ce22c083 | decision 的 executor/types/model/questions/decide/locator/filter，观察 feed、mobile surface、相关说明 | 选读目标循环、输入/目标选择、完成检查、视觉定位、模型校验、筛选和采集路径；不是全仓审计 |
| droidrun/mobile-jev | 395fc222beac4f059f9a0beb337d114a2b066e99 | policy.mjs 和 README | 条件问题批量、精确输入片段、只消费选中分支 |
| perixtar/jev-e2e | 509f6376797563cf8ce140a3eb21b74a82c4f668 | providers.ts、assertions.ts、README | 规划/决策分工、真实控件候选和确定性断言 |
| codeceptjs/CodeceptJS | 0597db80b4e85e5f0f591ed18f3009e5e5c95d88 | lib/helper/Decision.js | 语义/视觉断言、批量问题及 report/skip 行为 |
| vercel/eve | 9f73f9dbe5841253657b9037614cb43887937fe8 | README、package.json | 仅定位与文件组织核对，未深审执行栈 |
| OpenMinis/iCTRL | 874f528759b1b977971a06cc4a3594d169eb77b9 | ActionHandler、FastActionHandler、ScreenSettle | 重点选读截图文字、坐标来源、复用画面和稳定判断；非完整执行器审计 |
| mobile-next/mobilewright | ae41e9e97ab8faa855501814593ab711bcdf2c29 | locator.ts | 实时层级解析、可操作性、等待到期分支 |
| mobile-dev-inc/maestro | da0f0f2b7ad32fc6f9b0b66cd3a36424892dd3e4 | Maestro.kt、AndroidDriver、IOSDriver | 层级/截图独立入口、点击后等待、无变化重试分支 |
| web-infra-dev/midscene | 5ba6f2382c1c8020c8538850900a88cb831cad13 | Agent、TaskCache、Jev规划/决策、grounding、缓存失效测试、HarmonyAgent | 重点选读动作候选、生成委派、计划缓存/重规划、图像坐标转换；Harmony只核公共Agent装配，未验证HDC执行 |
| google/artemis | 351ca8422f7b5b54e80a9c1ce03a222e02415b6b | README、perception、FlashRunner、Validator执行循环、ActionSession | 选读单步/连续动作区别、感知入口和单设备会话所有权；未复现上游基准 |
| google-research/android_world | 55ddaf5edc6f6c25673aed343907d5b9dca66f84 | README、suite_utils、task_eval | 重点选读initialize→run_episode→is_successful→teardown；不是完整任务集评估 |

Eve 相比侧聊登记的697741e已变化；本轮以新HEAD核对定位，不把旧结论当成新代码审计。e2e本地旧0.16副本没有更新、运行或作为当前事实来源。逐文件URL与指纹见[来源清单](2026-10-24-decision-driven-testing.sources.json)。

Mobilewright相较总表上次c346c608、Maestro相较436309bd也已变化；新记录与旧记录并存。总表新增此前未登记的jev-e2e、CodeceptJS、Eve三项，只标本轮调研来源，不伪造为用户贴过的精确链接。全表数量不代表本轮审过全部项目。

## 3. 吸收与不采用

| 来源 | 吸收进设计 | 调整或不采用 |
| --- | --- | --- |
| [e2e executor](https://github.com/tester-army/e2e/blob/69e123b17e04ed624df16d32f3b1ef95ce22c083/packages/decision/src/executor.ts) | 同一目标多轮观察/选择/执行；完成声明另行检查；明确取消和预算 | 在 Go Engine 内统一原有两条路径，不引入第二个运行器；允许有实际像素依据的纯视觉模式 |
| [e2e model](https://github.com/tester-army/e2e/blob/69e123b17e04ed624df16d32f3b1ef95ce22c083/packages/decision/src/model.ts) | 在配置边界区分 decision model 与普通 language model，核对能力 | 不引入 Node AI SDK 仅为转发决策；Go适配官方协议 |
| [e2e questions](https://github.com/tester-army/e2e/blob/69e123b17e04ed624df16d32f3b1ef95ce22c083/packages/decision/src/questions.ts) | 候选包含none；问题有明确依赖；统一图像/viewport坐标 | 不为普通控件定位强制多轮图像网格评分；可先构造完整合法动作候选 |
| [e2e decide](https://github.com/tester-army/e2e/blob/69e123b17e04ed624df16d32f3b1ef95ce22c083/packages/decision/src/decide.ts) | 保存供应商实际统计 | 不采用缺分布补概率1、缺confidence补0作为可比较把握度 |
| [e2e filter](https://github.com/tester-army/e2e/blob/69e123b17e04ed624df16d32f3b1ef95ce22c083/packages/decision/src/filter.ts) | 影响分析可供Dev推荐范围与顺序 | 不默认减少用户要求的全量矩阵；Test不因此读取源码diff |
| [mobile-jev policy](https://github.com/droidrun/mobile-jev/blob/395fc222beac4f059f9a0beb337d114a2b066e99/scripts/mobile-agent/policy.mjs) | 给定值直接输入；同一观察的假设目标可批量，但只消费选中分支 | 大候选集合须明确截断/分层状态，不将静默截取后的none当作全页不存在 |
| [jev-e2e assertions](https://github.com/perixtar/jev-e2e/blob/509f6376797563cf8ce140a3eb21b74a82c4f668/src/assertions.ts) | 操作语义与确定性检查分离；数值/目标歧义明确失败 | Web专用、特定业务导航限制不搬进三端通用底座；不复制它的代理端点 |
| [CodeceptJS Decision](https://github.com/codeceptjs/CodeceptJS/blob/0597db80b4e85e5f0f591ed18f3009e5e5c95d88/lib/helper/Decision.js) | 语义与视觉判断作为按需能力；多个独立判断合并 | 不采用skip默认通过或report错误不影响验证结论的语义 |
| [Eve](https://github.com/vercel/eve/blob/9f73f9dbe5841253657b9037614cb43887937fe8/README.md) | 可读、可编辑的资产组织 | 不引入其运行时或另建文件/DB双向同步；Case服务保留单一版本所有权 |
| [iCTRL识字](https://github.com/OpenMinis/iCTRL/blob/874f528759b1b977971a06cc4a3594d169eb77b9/iCTRLUITests/ActionHandler.swift#L7170) / [复用截图](https://github.com/OpenMinis/iCTRL/blob/874f528759b1b977971a06cc4a3594d169eb77b9/iCTRLUITests/ScreenSettle.swift#L103) | 原生元素与OCR来源明确区分；同一张已捕获画面可复用 | 保留Vilox已有显式OCR，不强制所有页面先识字，也不假定文字框有原生元素身份；不照搬整套稳定启发式 |
| [Mobilewright Locator](https://github.com/mobile-next/mobilewright/blob/ae41e9e97ab8faa855501814593ab711bcdf2c29/packages/mobilewright-core/src/locator.ts#L429) | 查当前树、检查可见/启用/几何变化，读条件等待 | 当前实现取首匹配，预算到期可以接受未稳定目标；不以它替换Vilox唯一性与真实目标检查 |
| [Maestro交互](https://github.com/mobile-dev-inc/maestro/blob/da0f0f2b7ad32fc6f9b0b66cd3a36424892dd3e4/maestro-client/src/main/java/maestro/Maestro.kt#L443) | 层级与截图的采集/变化判断有不同用途 | 可配置的无变化重按不能证明前次未执行；测试不能因此重复提交业务输入 |
| [Midscene Jev](https://github.com/web-infra-dev/midscene/blob/5ba6f2382c1c8020c8538850900a88cb831cad13/packages/core/src/ai-model/models/jev/planning-decision.ts) | 以实际支持动作构造选择；不支持参数生成时显式委派 | complete不是独立业务成功证明；Jev Box实验性和生成委派成本须在Vilox配置/报告中明确 |
| [Midscene缓存](https://github.com/web-infra-dev/midscene/blob/5ba6f2382c1c8020c8538850900a88cb831cad13/packages/core/src/agent/agent.ts#L1320) | 记录可读计划、失效缓存不能继续冒充有效资产 | 缓存失败后可重规划，故缓存命中不是无模型回归资格；Vilox原用例失败与新修订分开 |
| [ARTEMIS执行循环](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/agents/validator/execution_loop.py) / [会话](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/mcp/action_session.py) | 同一设备操作有唯一所有者；普通单步与连续动作分别说明 | 不照搬无中间截图/检查的burst作测试默认；其单设备内存MCP串行队列不是Vilox五设备全局串行队列，也不移植其Python取消修补 |
| [AndroidWorld判定](https://github.com/google-research/android_world/blob/55ddaf5edc6f6c25673aed343907d5b9dca66f84/android_world/suite_utils.py#L223) | 起始条件、代理执行、环境成功判断分离 | 只取职责分离；Vilox失败/取消分支也必须执行自己的收尾，不照搬异常早返回的具体实现 |

上游的脱敏、加密、供应商回退和额外常驻进程不因调研自动成为 Vilox 需求。三端原生/网络数据面继续保留自身所有权。

## 4. 官方接口结论

TypeSafe Jev 的 /v1/systemone 接收 state 和命名 questions；Choice/Noul/Score支持不同的统计语义。Images/Box当前要求显式实验header，官方说明尚未达到production标准；Box没有not-found答案，目标不存在也返回框。[协议](https://docs.typesafe.ai/api/system-one)、[Choice](https://docs.typesafe.ai/primitives/choice)、[Images](https://docs.typesafe.ai/images)、[Box](https://docs.typesafe.ai/primitives/box)

OpenAI /v1/decisions 当前支持gpt-6-luna，接受文本/图像/JSON，提供predicate/choice/score；每次1–400个问题，Choice要求2–255个选项，问题可单独返回refusal。它不替代任意JSON对象生成。[指南](https://developers.openai.com/api/docs/guides/decisions)、[请求/响应](https://developers.openai.com/api/reference/resources/decisions/methods/create)

这些边界用于适配器设计。未调用两家的真实推理，不比较真实准确率、费用或完整任务延迟，也不将官方“10x”描述写成 Vilox 提速结论。

Compose也不能只靠Demo标识推断覆盖。Android官方说明UiAutomator可通过暴露的语义定位，而testTag需相应配置才能作为resource ID暴露。需另验语义合并、无testId和自绘场景。[官方互操作说明](https://developer.android.com/develop/ui/compose/testing/interoperability)

## 5. 当前不应作出的结论

- 没有证明Jev或OpenAI一定更适合全部三端任务。
- 没有证明所有自然语言过程都可以变为零模型case。
- 没有用原View Demo证明Compose适配完成。
- 没有读取Eve整个运行时，也没有重新深审全部历史登记项目。
- 没有重新加入Test源码/知识库依赖，没有执行OCR删除或协议改造。
- 没有把上游Android、iOS或Web的结果延伸为鸿蒙运行通过；Midscene的HarmonyAgent装配选读不等于其底层与Vilox鸿蒙行为完全相同。
- 没有把本地OCR称为完全无推理；无AI服务回归与严格零模型分别登记。

这次真正增加的是可实施、可验证的升级设计。实施完成与否以未来具体改动和运行收据登记，不在当前表里提前标“已吸收完成”。
