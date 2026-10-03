# 手机自动化项目筛选与 Vela 吸收记录

研究开始于 2026-10-02，交付于 2026-10-03（America/Los_Angeles）。本轮沿用当前 Codex 执行器；没有启动另一个模型、安装第三方自动化框架或提交 Git。

## 为什么之前漏掉 e2e

已有 `work/mobile-automation-oss-review-20261002/research.md` 和固定版本源码，证明前一轮确实阅读了 MobiAgent、Mobile-Agent、Droidrun、AppAgent 和 mobile-use；其他底座审查也包含 Maestro、agent-device、MobileCLI 等。但前一轮材料没有留下覆盖通用移动 E2E 测试框架的系统检索结果，漏掉了 tester-army/e2e。这是筛选范围和记录方式的问题，不能用“研究过几个热门项目”当作全面检索。

本轮保存了 GitHub API 搜索结果、项目元数据和固定版本源码。先尝试的宽泛 README 查询有大量无关结果，因此改用 `name,description`，分别检索 `mobile automation`、`android agent`、`mobile testing`，再加入近期更新查询。四组定向查询前 30 条结果去重为 **94 个候选**。这是可复核的候选集，不是 GitHub 全库普查。排除手机安全分析、IoT 自动化、广告刷量、学习清单和仅有宣传而无相关实现的项目。

筛选依据是实际平台/设备范围、执行链、近期维护、证据与等待机制、缓存/重放约束、部署成本和许可证。Stars 只用于发现，未用作技术质量评分。

## tester-army/e2e 的原理

固定提交 [`f7c075666672d128f79ef2ec347fda67ea9e42ce`](https://github.com/tester-army/e2e/tree/f7c075666672d128f79ef2ec347fda67ea9e42ce)。源码和 Apache-2.0 许可证已保存。

1. SDK/runner 统一管理用例、步骤、断言、超时、报告和可选模型调用。`agent.act` 提供自然语言步骤，`expect(screen...)` 提供确定性断言。
2. `@e2e-dev/mobile` 使用 **agent-device 0.21.18**。`packages/mobile/src/engine.ts` 将 observe/locate/perform、键盘、会话和截图映射到设备接口；它不是另写一套 ADB 视觉驱动。
3. `surface.ts` 每次观察建立一代引用；执行需要当前引用或重新定位。语义观察按需要采集像素。`options.ts` 声明模拟器、模拟设备以及按名称选择已连接手机；`pool.ts` 为不同 worker 分配不同设备。支持声明不等于本轮已跑过每种真机。
4. `agent/step-cache.ts` 记录已执行动作和终态锚点。缓存先暂存，后续验证及 attempt 结束再确认/淘汰；重复步骤先尝试无模型回放。目标/上下文不匹配、动作未知和终态不一致均有独立处理，缓存不能仅凭一次点击回执入库。
5. `agent/screen-update.ts` 给模型首屏全量，此后发送新增/变化/移除节点，大幅减少重复上下文。屏幕变化较大时返回全量。树没变但图像变了仍需视觉处理。

实际检查：`packages/mobile/src/{engine,surface,options,pool,locate}.ts`、`packages/e2e/src/agent/{step-cache,replay,screen-update,observation-budget}.ts`、`packages/e2e/src/cache/{recorder,trace,decide}.ts`。

Vela 已有冻结用例、已通过运行的受控回放、原始证据、单设备占用和未知动作不重放。因此本轮没有引入 e2e runner，也没有把已有回放重新算成新能力。e2e 的通用定位通过不等于 CMP 广告 Mock、网络上报或原包身份验收。

## 新增候选的源码审查

| 项目、固定提交 | 实际实现与价值 | Vela 取舍 |
| --- | --- | --- |
| [e2e f7c0756](https://github.com/tester-army/e2e/tree/f7c075666672d128f79ef2ec347fda67ea9e42ce) | agent-device 引擎；已验证动作缓存；增量模型输出 | 新增明确基线的语义增量输出；保留既有冻结回放和广告证据合同 |
| [sim-use cd6caf9](https://github.com/lycorp-jp/sim-use/tree/cd6caf9b422433034c7293fb9e060c2069b642da) | Swift CLI + Android AccessibilityService；紧凑 outline 与别名缓存；`OutlineAliasResolver.swift` 明确不做漂移检测 | 学习紧凑输出；不把缓存坐标作为可靠点击依据。Vela 保留当前观察和原生校验 |
| [Arbigent f28f63d](https://github.com/takahirom/arbigent/tree/f28f63d32bb5b1aa5482b26b7cc60e8f89cdd5c8) | Kotlin/Maestro 驱动，任务回放和 Agent fallback；`ArbigentAgent.kt` 明确避免 fallback 再执行 initializers | 对照 Vela 未派发才允许重新规划的规则；不新增可能重复已完成动作的自动恢复 |
| [maestro-runner d3f738f](https://github.com/devicelab-dev/maestro-runner/tree/d3f738f2a378ef72aba02a39db565d627f6be0df) | Go 执行 Maestro YAML；执行/条件等待分层；`interaction_clock_test.go` 区分交互与只读断言预算 | 学习围绕真实交互更新读取边界；本轮减少批次目标等待的首次重复读取，没有移植整个 YAML 引擎 |
| [Argent 0f34176](https://github.com/software-mansion/argent/tree/0f3417627dd079b25f0bf66cc66301c7bf6e050a) | CLI/MCP/tool server；Swift XCTest snapshot 带节点预算；tools-client 有进度与取消接口 | 可参考紧凑树与取消合同。README 明确部分二进制专有；未引入或逆向其二进制。下载全归档达到本轮体积上限后，通过 API 获取固定版本相关源码；不宣称读完全库 |
| [agent-qa 22636e1](https://github.com/vostride/agent-qa/tree/22636e183bb4ee4528bf90db676837369a498e8f) | Android adapter 是 WebdriverIO/Appium；移动 WebView 有上下文选择；上层提供规划缓存 | 不是更快取树的直接替代。`LICENSE.md` 是 FSL-1.1-ALv2，不能仅因公开仓库称为标准开源；本轮没有复制代码或引入依赖 |

每项都实际读过表中所述路径；不是按 README 的速度数字判断。其他项目未运行其安装脚本、模型 API 或性能测试。

## 与前一轮固定源码交叉检查

以下源码快照在同一工作区已有保存，本轮重读了相关路径而未重新安装项目。完整旧版本依据见 `work/mobile-automation-oss-review-20261002/source-evidence.json` 和 `docs/CLI_REFACTOR_SOURCE_AUDIT.md`。

| 类别 | 项目与既有固定版本 | 保留的判断 |
| --- | --- | --- |
| AI 规划/回放 | MobiAgent `4ee7940`；Droidrun `49085db` | 学习重复路径缓存与本地回放；缓存命中不是新业务断言成立 |
| 视觉 Agent | Mobile-Agent `11cea57`；AppAgent `2c19004`；mobile-use `62913c9` | 视觉探索对无法语义定位的页面有用；多模型循环、每步截图和协调成本不能假定更快 |
| 常驻执行/统一 API | agent-device `16e0757`；MobileCLI `03be42d`；Mobilewright `0b59dc2`；Midscene `1ccfa12` | 复用统一设备执行面、明确定位/等待和批次；原生未知结果不重发。相关能力已在 Vela，未计作本轮新移植 |
| 确定性测试底座 | Maestro `bd170e6`；uiautomator2 `657c5d7` | 条件等待和目标更新值得参考；扩大固定 sleep、放宽定位或接受最后位置不适合作为优化 |

补充读取固定提交的元数据与 README：FIRERPA/lamda `a980a38` 是 Android 常驻客户端/服务端控制框架，覆盖 UI、屏幕流及其他调试能力；Detox `d80a574` 通过 React Native App 内部异步活动做同步；Tencent/GAutomator `2d61ec1` 面向游戏 UI，最近推送停在 2023-06-18。三项仅完成初筛，未审查实现或验证其性能。Detox 需要与 App 构建/同步集成，不直接适用于当前原包验收。未把初筛列为完成的源码吸收，也未为增加项目数而替换现有 ADB/XCTest 路径。依据见 `additional-screening.json` 和 `screened/`。

## 本轮实际实现

**批次内复用近期观察**：`packages/device/src/locator.ts` 与 `src/sessions.ts`。已有树在一秒内且没有待确认动作时，可作为目标等待的第一次观察。需要点击的目标仍需一次新的稳定性观察，以及现有原生派发前校验。过期/未来时间、截图单独采集、树错误、恢复要求和动作后未取证状态不能提供可复用起点。没有重发任何变更操作。

**显式语义增量输出**：`src/model-view.ts`、`src/service.ts`、`src/mcp.ts`。observe/act/batch 的 CLI、服务与 MCP 共用 `detail:"changes"` 和 `baseObservationId`。只有基线对应当前会话持有的观察、设备/App/几何/树范围相同且双方有语义证据，才返回可重建的节点变化、从当前发布视图移除的 ID 和完整顺序。基线不匹配、上下文变化、证据缺失、重复节点 ID 或增量更大时返回全量。

增量只影响明确请求该视图的输出，完整树/截图/观察仍归档。`publishedElementsChanged:false` 只表示发布的语义节点未变化，不能证明像素没变、点击没效果或用例通过。截图单独采集不参与语义差分；失败/待审/未知状态仍保留。默认输出不变，消费者先保留基线再显式选择增量。

实现是按 Vela 合同编写的本地代码，没有新增第三方运行依赖。用法见 `skills/vela-verify/references/fast-execution.md`。

用户明确要求理解原理并做出自己的实现。许可证只决定源码/二进制能否直接复用，不决定是否可以研发相应能力。能复用的部分保留来源和所需声明；需要独立实现的部分，以实际行为、接口合同和验收证据为依据。本轮两项新增能力已经落成 Vela 自己的代码，不以列出项目或许可证结束工作。

## 验证与边界

- 42 项针对性检查通过；完整源码回归 703 项，701 通过、2 跳过、0 失败；桌面打包验收 9 项通过。
- 模拟驱动中单次语义点击的读取次数由 4 降至 3，仍含新的目标稳定观察、原生校验和动作后观察。这是读取次数证明，不是真机时间提升百分比。
- 100 对保留的真实设备观察进行只读输出重放：语义全量共 1,155,132 bytes，增量/必要全量共 601,309 bytes，减少 **47.9%**；其中 61 对适合增量。此样本来自近期最多 25 个运行，按保存顺序比较，不是新的手机端、模型端或广告验收耗时测试。
- Android 模拟器通过统一 CLI 与共享服务实际执行三次增量观察，单次约 1,870 bytes 变为约 930 bytes；紧接着的只读目标等待复用当前观察，没有新增主机取树。会话清理完成，未宣称业务通过。首次启动因窗口变化被已有保护阻断，保留 `session_bfc1a08fcecf4374`；确认其 cleanup 完成且没有动作，再读回前台页面后开始新的基础验证，没有重放未知点击。
- 最终差异按本轮备份单独复核，保留此前全局命名和提速改动。完整运行版本、连接读回和新增设备证据以本轮 delivery receipt 为准。

证据目录：`work/vela-open-source-review-20261002/`，含 GitHub 定向搜索、固定提交/源码、`scoped-final.diff`、测试日志、`retained-output-benchmark.json` 及运行交付记录。发现、参考、实现、fixture 验证、实际设备验证分别记录，不混为“已吸收且全面提速”。
