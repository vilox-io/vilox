# 评论蓝链广告 / 蓝链广告快路径

2026-10-03。沿用当前 Codex 执行器，在 Vela 源码、统一 CLI 和共享 `~/.vela` 上落地。未提交、推送或修改 CMP 产品代码、Mock 和已有用例预期。

## 已定位的耗时

cmp comment 的 `15-pasteboard / session_9fc5a7e95a9b472b` 全程 376.443 秒，实际 12 步本地批次仅 18.823 秒。导航结束到记录目标有 189.576 秒，目标记录到提交批次有 154.344 秒。主机准备、工具调用、看图和决策之间的空档是本轮主要问题；记录没有测出每段模型推理时间，不能全部归因于模型。

已有外部流程会逐次启动 Python/PIL、独立注册目标、检查后重复截图，并临时组装步骤。一次 14 步提交超过既有 12 步上限，派发前拒绝后又返工。PNG 的毫秒级优化没有消除这些回合。

## 一次请求准备目标并执行

`vela_batch` / `session.batch` 支持 `visualTargets:[{name,observationId,x,y,searchRadiusPx?}]`。本请求的视觉步骤以 name 作为 anchorId 别名。服务先检查全部步骤、冻结 check IDs、别名、完成条件、同一运行的当前参考与容量，再持有原批次所有权采集新图，校验 App、尺寸、明确旋转及每个目标的精确局部像素。全部匹配后才记录目标并执行。

参考图可以超过 30 秒，因为此入口强制重新采集并校验；它仍必须是同一运行当前持有的截图，不能跨运行或显式恢复复用。默认 radius=0，显式小范围搜索仍要求唯一精确匹配。每次点按保留原生新帧校验，保留原参考以防累计漂移。12 步、45 秒、取消、冻结检查及未知动作结果不重放的合同保持不变。

响应提供 `preparedVisualTargets` 和 `targetPreparationMs`，事件归档 `batch_visual_targets_prepared`。检查已有 evidenceIds 直接指向归档截图，无需每个检查再独立拍图。视觉待审仍为 inconclusive。

## 固定业务流程

Bilibili profile 新增 `vela_blue_link_cycle`，仍映射原 `session.batch`，复用其任务/run 授权及执行器。CLI 使用同一方法，输入 `blueLinkCycle`；不能同时混入自由 steps 或 visualTargets。当前限制为 Android Bilibili 运行。

场景显式选择 `comment_blue_link_ad`（评论蓝链广告）或 `blue_link_ad`（蓝链广告）。输入绑定已观察的 link、明确 close、opened / returned / reopened 三个 readiness，以及三个不同的冻结 after-step check IDs。没有内置文案、坐标、视频、未知页面推断或业务通过结论。

固定十一段：点蓝链、等待打开内容、opened、关闭、等待评论恢复、returned、再次点蓝链、等待重开内容、reopened、关闭、等待恢复。finish=true 按原机制执行最终检查并清理；continueOnVisualReview=true 只允许继续采集完整待审证据。执行回执带 recipe 名称和版本，另存 `blue_link_cycle_result` 事件。

返回就绪条件不能直接复用同一蓝链 selector / anchor / 参考点。评论输入区等原先被面板遮挡的区域可从当前截图明确选出；完整 returned 截图仍需核对关闭效果，局部匹配不是整页面板已关闭的证明。第一次打开才发现新的关闭控件时，先观察并记录它，再执行已知段。要求 X 的用例使用明确 X；Back 不自动代替它。

可复用输入和说明见 [fast-execution.md](../skills/vela-verify/references/fast-execution.md)。这条固定流程不等于已验收的跨运行 replay，不保存原坐标或旧锚点冒充新一轮目标。

## 真机与验证记录

第一阶段的 `11-mall-shop / session_f700e60d24ec4239`：全程 **62.695 秒**；11 步请求含结束检查和清理的 CLI 用时 **18.686 秒**，本地批次事件用时 **15.944 秒**，其中目标准备 **1.510 秒**。与原 `session_b0ae752df38b42a4` 的 235.672 秒样本核对，设备、同一 APK buildBinding 和冻结 contractHash 完全相同。冻结 hash 为 `4e7ff42d65e85902eca369f6a99acdc1f0c3a5a4c96698af19bb007a355715ac`。

这是单次样本，尚非受控多轮 A/B；用户选出的 376.443 秒属于 15-pasteboard，不能与店铺样本直接计算性能提升百分比。新样本的三个视觉检查仍待审；returned 截图底部仍显示收起中的店铺标题。这个证据限制被保留，并促成本轮固定流程使用独立评论恢复区域，而非仅等待蓝链出现。

此前真机准备被 vivo 系统侧栏阻断的 `session_c1a973279087496f` 保留，未派发该轮导航动作，cleanup complete。单独的系统 UI 准备会话 `session_cb7d154f1f824b33` 对已观察侧栏仅执行一次受控 Back，重新读回 Bilibili 后取消并完成清理；原业务项目配置未修改。这些准备时间不算入 62.695 秒样本，也不能被称为业务通过。

本轮新增固定流程的独立动画 fixture 验证：蓝链已出现而评论区域仍未恢复时继续有界等待；全部冻结检查/截图保留；显式关闭控件不产生 Back；错误配置、冲突步骤、非 Bilibili/Android、非冻结检查在派发前拒绝；未知派发回复停止且不重放。

固定流程针对性检查 **41 项通过**；完整源码 **724 项：722 通过、2 跳过、0 失败**；CLI **4 项通过**。首次新增测试误把截图证据当 JSON 读取，保留失败日志，改为读取实际归档 PNG 后通过，未放宽生产保护。

最终固定入口运行包为 `4177371ecba0590ef0dbbcdc425f14819f757fede8162dd245213f24f5926280`，统一 CLI / `~/.vela` 已读回；MCP generic 57 / Bilibili 67 项工具读回新入口，关闭附着客户端未停止共享服务。桌面包 9 项检查通过，6 个受影响编译文件与打包和活动 runtime 完全一致，安装指南与源码字节一致。

真机 `session_baae5de04c22424d` 通过固定入口完成 11 步采集：全程 **97.580 秒**，本地执行 **21.408 秒**，含最终检查/清理的 CLI 请求 **24.150 秒**，目标准备 **1.917 秒**。设备、APK buildBinding 和上述冻结 contractHash 与原店铺样本相同。导航完成到提交循环仍有 **62.490 秒**，包括当前会话读取新图、明确选择蓝链与独立评论区域并提交请求；这些时间全部计入总耗时。本轮没有证明首次目标识别已被自动化，也不能把 24 秒称为整轮耗时。

人工读取实际三张归档截图：opened / reopened 是同一店铺面板；returned 已看到完整评论输入区且没有上一样本底部收起中的店铺标题。正式三个视觉 verdict 仍为 inconclusive，没有注入通过判定。既有透明容器问题、其他面板失败、X 关闭与 CMP/原生一致性不因本次固定入口验证而得到解决或通过。

打包、当前运行包身份、真机结果及最终 diff 审查以 [delivery-receipt.json](../../work/vela-batch-target-preparation-20261003/delivery-receipt.json) 为准；第一阶段 `6a7f4bf6…` 和新固定入口分别记账，历史样本不重标为新运行包结果。

Google UI Automator 的常驻测试进程和有界原生等待属于设备执行层；此处已知流程批量执行属于上层快路径。MobiAgent 的 action cache / AgentRR、Droidrun macro 也是此前研究的流程复用机制。本轮沿 Vela 合同独立实现，没有引入第三方运行框架或隐藏模型。
