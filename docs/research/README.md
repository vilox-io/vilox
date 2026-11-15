# Vilox 调研与上游跟踪入口

> 本目录均为有日期的研究或历史证据。文中的“最终方案”“采用”“下一步”“待实施”仅表示当时判断，不能覆盖现行 [产品方案](../PRODUCT-PLAN.md) 和 [落实清单](../IMPLEMENTATION-MATRIX.md)。本次收敛的阅读范围和清理依据见 [2026-11-01 审计](2026-11-01-product-consolidation.md)。


桌面「Vilox 开源调研」快捷方式指向本目录。这是长期入口；后续继续更新本目录，不另建一份脱离仓库的清单。

| 要找的内容 | 文档 |
| --- | --- |
| 六端连接、无线／扫码与抓包准备：固定选读、历史项目覆盖与实现／验收边界 | [本轮源码与取舍](updates/2026-11-11-device-connections-and-capture.md) · [固定提交、实际行范围与边界](updates/2026-11-11-device-connections-and-capture.sources.json) |
| iOS／Harmony 输入与定向读取小基准、SDK 成本和本轮方案取舍 | [本轮实测](updates/2026-10-29-native-input-and-read-costs.md) · [精确来源](updates/2026-10-29-native-input-and-read-costs.sources.json) |
| Android 启动过渡坐标失效、输入面同步与本轮验收 | [修正与实际边界](updates/2026-10-29-android-input-surface.md) · [来源及运行记录](updates/2026-10-29-android-input-surface.sources.json) |
| 最新 iOS 原生可见性对照、读取周期实现与当前验收边界 | [本轮研究与实测](updates/2026-10-29-ios-visibility-and-polling.md) · [精确源码范围](updates/2026-10-29-ios-visibility-and-polling.sources.json) |
| 最新执行源码扩围：MobileNext／Mobilerun／iCTRL／Google／Appium／Poco／鸿蒙，以及明确采用与否 | [主线程研究与取舍](updates/2026-10-28-execution-source-breadth.md) · [远端提交和实际选读范围](updates/2026-10-28-execution-source-breadth.sources.json) |
| 当前读取优化、A/B/A 及最终候选重复验证 | [读取成本与实测](updates/2026-10-28-executor-read-costs.md) |
| 模型 Back 原始失败、已采集非可见事实丢失、任务约束分层、通用动作域及请求开销 | [导航上下文](updates/2026-10-29-goal-decision-context.md) |
| iPhone 长文本修正首次通过，复杂业务暴露 secure nullable 回读问题；最新修正待换包 | [文本后置条件](updates/2026-10-29-ios-text-value-postconditions.md) · [固定来源](updates/2026-10-29-ios-text-value-postconditions.sources.json) |
| 鸿蒙 API 26 真机的完整输入序列、53 次 SDK 调用成本、最新 arkxtest 核对与尚未实施的取舍 | [真机输入成本](updates/2026-10-29-harmony-physical-input-costs.md) · [固定来源](updates/2026-10-29-harmony-physical-input-costs.sources.json) |
| GPT 完整动作选择、实际界面反馈与无进展循环的根因及采用边界 | [模型动作与进展](updates/2026-10-28-model-action-progress.md) |
| Xcode 27／Device Hub 键盘对照、Harmony 安装期限冲突与真实回归边界 | [原模拟器复核](updates/2026-10-28-simulator-keyboard-and-install-lifetime.md) |
| Engine 启动后遗留 Worker 的原进程组核验与正式收尾 | [启动恢复复核](updates/2026-10-28-worker-startup-recovery.md) |
| iOS 遮挡复核、单目标投影／全树预取否定结果与原生采集阶段成本 | [本次同模拟器实验](updates/2026-10-28-ios-actionability-followup.md) · [固定来源及选读范围](updates/2026-10-28-ios-actionability-followup.sources.json) |
| 当前执行链计时、三端同模拟器 A/B、最新源码深读与尚未完成项 | [方案对照](updates/2026-10-25-execution-pipeline-comparison.md) · [固定来源](updates/2026-10-25-execution-pipeline-comparison.sources.json) |
| 再次复核等待/输入完整调用链与跨App通用性；明确待整改的生命周期缺口 | [深度复核](updates/2026-10-25-device-waiting-review.md) · [固定来源与选读范围](updates/2026-10-25-device-waiting-review.sources.json) |
| 设备底座性能：三端实测、iOS采集拆分、7仓最新源码选读与整体优化（待实施） | [整体优化方案（历史研究摘录）](history/excerpts/DEVICE-EXECUTION-PERFORMANCE-研究摘录.md) · [专项研究](updates/2026-10-25-device-execution-performance.md) · [固定来源](updates/2026-10-25-device-execution-performance.sources.json) |
| OCR/视觉最终分工、按需路由、后端候选、性能与实际缺口；最新设计未等同新后端已实现 | [现行产品方案（旧入口已撤销）](../PRODUCT-PLAN.md) · [本轮来源](updates/2026-10-25-perception-routing.md) |
| 智能测试底座升级：11仓、41份历史研究来源；实施及补充决定以当前方案/状态为准 | [现行产品方案（旧入口已撤销）](../PRODUCT-PLAN.md) · [现行落实清单（旧入口已撤销）](../IMPLEMENTATION-MATRIX.md) · [专项研究快照](updates/2026-10-24-decision-driven-testing.md) · [固定来源](updates/2026-10-24-decision-driven-testing.sources.json) |
| Android 执行器宿主候选、本轮失败探针与未采用边界 | [宿主核对与只读探针](updates/2026-10-24-android-executor-host-probe.md) |
| 全部项目、分类、上游版本、来源与吸收状态 | [项目跟踪总表](UPSTREAM-TRACKING.md) · [机器可读登记](UPSTREAM-TRACKING.json) |
| 最新三端连接／无线调试／原操作结果恢复：主线程源码核对、现状纠正与待实施替换方案 | [三端连接与操作结果](updates/2026-10-23-device-connections-and-operation-results.md) · [逐仓提交、选读范围与边界](updates/2026-10-23-device-connections-and-operation-results.sources.json) |
| 这次回查会话的范围、补录与未确认项 | [历史会话补录](USER-PROJECT-HISTORY.md) |
| CLI / MCP / SDK 应怎样统一，当前到底缺什么 | [接口一致性分析](CLI-MCP-SDK-CONSISTENCY.md) |
| Opus 从需求独立设计、再对照与争论的原稿和结论 | [独立设计与父级复核](independent-design-20261022/README.md) |
| 最新三路审查、17 项发现、整改顺序与逐项验收标准（当前仅文档） | [整体复核与整改清单](FOUNDATION-AUDIT-20261023.md) |
| 前次 Go 包边界、历史增长热点、定向修复与未完成项 | [Go 底座审计](FOUNDATION-AUDIT-20261022.md) |
| 最新执行底层：15 仓远程 HEAD、55 份明确选读范围、99.1 归属与快路径设计 | [执行机制深读](EXECUTION-MECHANISMS-20261022.md) · [逐仓来源与采用判断](EXECUTION-MECHANISMS-20261022.sources.json) |
| 前次底层源码研究、产品差距和验收边界 | [源码复核与实施差距](CURRENT-SOURCE-REASSESSMENT-20261021.md) |
| 原 79 条引用、77 个项目的历史基线 | [历史清单](OPEN-SOURCE-INVENTORY.md) · [原始登记](OPEN-SOURCE-INVENTORY.json) |
| 旧报告纠错及来源边界 | [来源更正](SOURCE-ERRATA.md) |
| 历史：网页唯一 GUI 的 Opus 续审（已被 Mac 决定替代，不代表当前方案通过） | [网页产品与底座续审](WEB-PRODUCT-AUDIT-20261022.md) · [来源/覆盖](WEB-PRODUCT-AUDIT-20261022.sources.json) |
| 历史：Mac App＋CLI＋MCP 共同运行时讨论；其中五分钟空闲退出已取消，当前以最终架构为准 | [当时修订](updates/2026-10-22-mac-runtime-lifecycle.md) · [当时来源/检查](updates/2026-10-22-mac-runtime-lifecycle.sources.json) |
| 原收敛版 v3 的 Opus 复核与未验证边界（不覆盖后续安装修订） | [收敛版复核](OVERALL-PLAN-REVIEW-20261022.md) · [内容与读取指纹](OVERALL-PLAN-REVIEW-20261022.sources.json) |
| CLI/MCP/Mac 调用与共同底座安装的后续修订 | [入口与安装对比](updates/2026-10-22-entry-and-installation.md) · [本次固定来源](updates/2026-10-22-entry-and-installation.sources.json) |

## 后续怎样跟踪和吸收

收到「跟踪这些项目的新提交」时，以 `UPSTREAM-TRACKING.json` 为项目入口，按需要选择相关领域。先记录远程 HEAD、默认分支和检查时间，再与上次检查／实际读过的提交比较；不以本地旧克隆或 README 代替最新实现。

每项吸收记录应包含：**上游提交及具体路径 → 解决的问题 → 采用／调整／不采用的理由 → Vilox 实际改动 → 验证与剩余限制**。取回源码、读过调用链、决定采用、写入代码和验收通过是不同状态。尚未逐项确认的历史吸收状态保持待核对，不凭项目名补写「已完成」。

后续记录放在 `updates/YYYY-MM-DD-主题.md`，并更新总表的最后检查版本和状态。旧回执不覆盖，新提交不自动照搬。跨平台、网络、客户端、智能测试和用例维护分别按实际问题比较；有更合适的项目可以继续补入。10月23日的三端连接研究检查134个公开项目的远端HEAD，选读其中30个项目；10月24日本次智能测试专项另核11仓，取回41份文件。各轮数字不相加充当全仓审查或设备验收，具体范围以专项来源记录为准。

2026-11-14 的连接／抓包研究接回必须保留四组互不替代的数字：`142` 是 2026-10-29 历史登记基线，不是深读仓数；`30` 是 10 月 23 日实际选读项目；`17` 是其中未被 11 月 11 日文档显式接回的衔接缺口，不代表从未研究；`21` 是本次直连账本，包含该 17 项与另 4 个固定对象，证据分为本轮 fresh `11` 与历史固定证据 `10`。Nov-11 的 3 个基础公开来源与 10 个追加公开定位另按 13 次出现、10 个唯一仓库对账。文档仓、闭源产品 README、仅固定 locator、公开客户端和核心实现分别标记，失败的 license/官方页抓取保持失败，不把旧证据冒充本轮读取。精确账本见[设备连接研究更新](updates/2026-11-11-device-connections-and-capture.md)及其 sources JSON。

这里只建立可持续维护的登记和文档入口；没有创建定时任务，也没有自动拉取执行上游代码。

- [2026-10-26 原生失败链复核](updates/2026-10-26-native-failure-root-causes.md)：iPhone 后台、WebInspector、IPv6 代理与未派发关闭请求的收尾。
