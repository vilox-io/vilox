# 模型导航上下文与实际动作

本次依据原鸿蒙真机失败 `run_56c07d477edb8743fc2eaeb95a172402` 和同设备前一轮通过 `run_948e9c332276166ce4f1520e44f5cf60`。保留原失败，修正范围是通用 Goal 上下文与动作说明，不修改 App、场景或完成条件。

## 原始事实

R2 的模型选择 `c14=Back`，执行器完成该动作，前景变为系统桌面，后续 30 项未执行。前两次向上滑动都确实移动了内容；第二次约 85px。R1 的第二次相同滑动没有改变完整 UI，所以该边被排除，随后模型选择向下滑动。两轮最终页面相同，历史和候选集合不同。没有证据支持滑动方向错误、执行器点错或无进展判定错误。

原始控件树还包含不可见的 `vilox-open-hybrid`，边界为零，所属祖先包含列表。旧 `goalDecisionState` 只保留可见投影，删除了这条已采集事实。这不能证明该入口在列表上方或下方，也不能把它作为当前点击目标。原始 HTTP 请求没有保存；已有 parsed decision、真实 observation、实际 input 和重验 capture。离线推导的请求不能冒充原始 wire。

## 拥有层修正

1. `goalDecisionState` 保留当前可见树和文字，另提供只读 `unshownElements`。仅保留原始命名/文本节点及祖先 ID；移除 capture-local handle 和重复子树，保留实际可见性、未知字段和原始边界。不虚构位置、滚动方向或未采集内容。
2. 原始任务和约束放在 `question.instructions`；实际完成动作以结构化 `recentPublicResults` 留在观察状态中，不再拼进任务字符串。Responses 的 developer 指令明确这一区分；各决策协议共享同一份问题和状态。
3. 保留平台声明的 Back 能力，准确说明它可关闭键盘/弹窗、返回上一页，也可能离开 App；仅凭按键支持不能推知目的地或恢复滚动位置。没有全局禁用 Back，也没有 Demo 条件分支。
4. `observedTransitions` 携带对应的原始只读事实。候选动作仍由当前 observation 生成；未来 `Until` oracle 不进入当前页面决策，实际派发仍重新校验原生目标。

这修复了确定的信息缺失与指令分层问题，不保证生成模型永远选对。若新运行信息完整而模型仍选错，应保留为模型决策失败，不能以重试、放宽断言或禁止合法动作掩盖。

## 检查与性能边界

受影响 Goal、history、Responses 的竞态测试及 vet 已通过。完整 model 包竞态检查 47.075s、完整 orchestrator 包竞态检查 300.152s 通过。最初两处测试仍断言旧历史字符串格式；已改为核对实际 HTTP 中的结构化完成记录，其中探索流程单项另跑 12.071s 通过。生成合同核对 21 文件通过。测试格式修正不改变产品代码；未把受控模型检查当成真实模型验收。

独立只读分析使用原 8 次 capture。R2 第三次决策的状态约从 26,226 增至 28,964 字节（+10.44%）；R1 最后一次约从 47,705 增至 51,162 字节（+7.25%）。这是离线派生规模，不是原始请求或新模型耗时。未增加设备采集或额外模型往返，既有状态容量规则没有放宽。

证据入口：`.checks/continuation-2236c40-20261028/phone-window-harmony-back-review-analysis.md`、`navigation-context-tests.log`、`navigation-focused-tests.log`、`navigation-agent-history-tests.log`、`navigation-responses-tests.log`。


## 新包实际模型回归

已安装 `runtime_f9fe82873a4fa9ae9c3ae0e67d589afb` / `install_80b8ac8ee8c97e6ff0bc5d308d654830`，受验收源码快照 `c9778ca1…`。原鸿蒙真机、原 Hybrid 用例、GPT Responses `gpt-6.1-sol` / `high`，Run `run_207dcb11c2f177d4cf5eb7807dffc2b1` 首次执行 38/38，通过且 retry=0。实际打开路线为 up→up→down→down→点击可见入口，随后用页面内关闭按钮返回并点击计数器；两段模型目标均完成。

39 次输入中，29 次 native RPC 均有匹配的 completed 回执，10 次 DOM 操作有原 verified tool receipt；146 份证据可用，无证据问题，required cleanup 全部关闭。主线程重新读取 Engine 的报告、原始输入和导航 capture 复核，没有只采信子线程汇总。原 Back 失败记录保持不变；一次新运行通过不证明模型选择必然正确，也不证明某一条信息修正单独导致了行为变化。

原 iOS 模拟器同包 Hybrid `run_a25635f17f4deb16d7a67ae171d98520` 38/38，原 Android 模拟器 `run_6d00c779ddebc819a0c75bf6f59d3ce6` 38/38。均为 index=0、retry=0，模型实际打开入口，再用页面内关闭按钮返回并点击计数器；Android 三次真实模型调用为 3190/2011/2681ms。主线程从 Engine 重新读取报告，核对模型目标完成、实际输入与 DOM 凭证，不用静态候选列表代替真实模型效果。

iPhone 12 同包 Run `run_78059b6626c6fbb9829ab12c69d8a8c4` 也首次通过 38/38；主线程独立读取实际两段模型目标，分别为点击入口、点击页面内关闭按钮再点击原生计数器，完成条件保持原值。该机全部六组共 317 项检查随后完成并释放本轮执行器；见 `navigation-final-iphone-parent-completed-groups-audit.json` 与 `navigation-final-iphone-parent-closure.json`。

证据：`.checks/continuation-2236c40-20261028/navigation-nullable-harmony-parent-audit.json`、`phone-window-harmony-navigation-final-hybrid-model-evidence.json`、`navigation-final-parent-harmony-android-reports-audit.json`、`navigation-final-sim-parent-completed-groups-audit.json`。模型材料是持久化的 parsed decision 与真实 observation，不是原 HTTP wire 或私有推理。

鸿蒙后续一轮业务另遇真实 USB 传输错误，原中断保持不变；正式关闭原来源并开新来源后，基础、业务和 home/search 各组已分别通过，本轮累计 300 项检查，手机已释放。不能把这些独立组写成原中断 Run 通过，也不能从三次设备运行推导模型必然选择正确；见成熟度验收记录。
