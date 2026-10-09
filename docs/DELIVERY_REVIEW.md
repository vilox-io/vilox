# Vela 产品审查、实施关闭矩阵与交付验收

初审日期：2026-10-07（America/Los_Angeles）；实施状态更新：2026-10-08
初审源码基线：`main@1972f238356675d9347410319f75940ae5fd8a6b`
范围：产品定位、架构与代码组织、三端原生能力、测试语义、智能执行、回放、网络、用户流程及交付。
输入：用户提供的 Opus 5.5 评审、五个方向的独立源码审查、主线程交叉核对和隔离复现。
状态：**1.0.1 本地实现与交付验证收尾，基线为 `main@b88b8e622c96b39bf6f21eb1985cce267b101ac2`，同时复核 `e4d4080568f0837b461d91f70b71a3ef1cccc224`。本版本不能沿用旧版本“已收尾”的结论。进度与原始失败保存在 [1.0.1 验收记录](../output/release-1.0.1/progress.json)。下方 0 节的 247 项回归、三真机与局域网业务结果属于先前版本，原身份见[旧版交付清单](../output/delivery-implementation/closeout.json)。**

**云设备不属于当前产品范围，不参与本轮竞争力评判，不列为缺口、待办或交付条件。**现有 DeviceHost 是连接使用者自有宿主的方式，不扩展为云设备采购、分配或厂商适配。

## 当前 1.0.1 本地交付状态

**结论：1.0.1 已有本地实现和指定业务路径的验收证据；本次继续以 `main@2a1880e591e9053758a8c47811f6fce54948e0fd` 为父提交，删除网络请求记录的 256 条上限及淘汰/归档回填逻辑。此前 358/358 完整回归属于其原始记录的代码与 runtime，不能算作本次修改后的全量回归；本次 Core/Bilibili 两种 Go 全包测试通过，并实际验证有/无归档各 600 条请求全部保留。主线程审查本次最终 diff、网络消费者和失败判定合同。使用者指定收尾只用 GPT，并收敛设备用例；此前三真机 GPT 关键正反例 6/6 判断正确、误通过 0。Android 原始业务证据重新裁决通过，iPhone 本次业务三项通过，鸿蒙保留此前通过记录；这些不构成同一版本、同一轮的全量三端生产验收。**连续六小时工作窗口已完成；时间与数量不作为完成证明。原始失败、身份及范围保存在[进度记录](../output/release-1.0.1/progress.json)。

2026-10-08 晚间复核：电脑代理现为 `10.19.90.68:8899`，Android `10.19.205.40`、iPhone `10.19.208.190`、鸿蒙 `10.19.208.149` 均有被新版 Worker 接受并按 TCP peer 分开的真实流量；旧名单下本机代理请求为 `403`，更新后同请求为 `200`。网络源码重新构建为 Bilibili 版本，SHA-256 为 `2dc56b9b4642044a63a50ccf972b1e3483bf7d6ecfd4b7006f2bea851fa7a533`，Go 全包测试通过；CA、schema、5 条 Mock、端口保持，短时私有归档结束后长驻服务恢复无持续归档。当前版本的[鸿蒙业务轮](../output/release-1.0.1/cmp-current-lan-20261008/run-C5I9NZ/acceptance.json)完整通过；[Android 补验](../output/release-1.0.1/cmp-current-lan-20261008/run-bSnBS9/acceptance.json)的 Mock、广告可见、唯一 click 三项通过，但另有请求在结束时仍在途，报告网络完整性为 `partial`；[iPhone 补验](../output/release-1.0.1/cmp-current-lan-20261008/run-UZ1zO2/acceptance.json)原生观察超过 15 秒预算，结果为 inconclusive。先前[三端通过记录](../output/delivery-implementation/cmp-search/three-physical-lan-acceptance.json)属于另一 Worker／runtime，不能代替当前整轮。经使用者单独授权，iPhone 旧自测锁仅在原宿主、三个本地子进程和设备 WDA Runner 均已确认退出后释放，原失败记录与[释放回执](../output/release-1.0.1/peer-settings-aCdiVl/workspace/manual-recovery-lock_d31b16d6f45841ce/receipt.json)保留；随后新 Vela Demo 观察成功、资源清理为零。当前聊天的旧 MCP 传输在正常关闭后不能原地重连，CLI 可用，需重新连接聊天插件。

2026-10-08 最后补验与纠错：确定性步骤改用原生树读取后，iPhone 真机约 3.26 秒取得完整树，视觉动作和断言仍单独要求截图。早前并发补验确因旧 256 条内存窗口丢失流量，原 inconclusive 记录保留。随后限时归档中的 [Android 原报告](../output/release-1.0.1/final-capture-20261008/cmp-android-7f822585/acceptance.json)把 `creative_id` 判为失败，但原因是外部验收脚本使用 `response.json()`，把大整数 `572016673400938496` 舍入为 `572016673400938500`，并非 App 上传错误。产品 `NetworkWorker.call` 已使用 `parseExactJSON`。按原报告同一组 183 个 Flow ID，从原始 Go 归档精确读取，并逐条核对 ID、peer、Scenario、起止时间和完整性，Mock 与唯一计费 click 均通过，原广告可见检查保留通过。[重新裁决回执](../output/release-1.0.1/closeout-20261008/android-evidence-reassessment/receipt.json)保留原失败报告和 183 份原始流量 hash；它明确是原执行的证据复核，没有增加新设备动作或后续流量。早前 [iPhone 归档轮](../output/release-1.0.1/final-capture-20261008/cmp-ios-13d31c43/acceptance.json)因基线在途拒绝执行的记录也保留。

2026-10-08 无上限实施验收：按现有授权先保存旧 Worker 的留存流量、丢失计数和二进制，再以 SIGTERM 正常关闭及重启这一个 8899 服务；旧 Worker 留有 `owned-child-close` 凭据。新版二进制 SHA-256 为 `5a66960882ee497e755da18101d5a10959909534f5a8074322e487744195f7d6`；[升级回执](../output/release-1.0.1/closeout-20261008/proxy-unbounded/upgrade-receipt.json)核对 CA、Schema、5 条 Mock、端口和五个精确客户端名单均未变，仍无持续磁盘归档。[iPhone 真机补验](../output/release-1.0.1/closeout-20261008/cmp-ios-1ce3a00e/acceptance.json)的 Mock、唯一广告可见、唯一计费 click 三项通过，导出报告校验通过，流量零淘汰；原报告结束时仍有一条请求在途，网络完整性保留 `partial`，不通过后来读回改写原报告。[常驻服务留存证明](../output/release-1.0.1/closeout-20261008/proxy-unbounded/retention-receipt.json)已实际保留 iPhone 的 339 条请求、零淘汰，明确属于执行后的源观察，不替代原报告。


Device / Wright / Product 分层保留：Device 提供原生控制、观察与内容身份事实，Wright 负责 Locator、测试、智能执行与回放，Product 组合 Service、Network、CLI、MCP 和 Desktop。Bilibili 是可选业务扩展；没有增加旧逻辑兼容层或云设备。原生协议版本不匹配明确拒绝。

| 范围 | 最新可核查证据 | 本次证明范围与剩余条件 |
| --- | --- | --- |
| 本次网络收尾 | [Core/Bilibili Go 验证范围](../output/release-1.0.1/closeout-20261008/proxy-unbounded/checks.json)、[常驻服务升级](../output/release-1.0.1/closeout-20261008/proxy-unbounded/upgrade-receipt.json)、[超过 256 条的实际留存](../output/release-1.0.1/closeout-20261008/proxy-unbounded/retention-receipt.json)。 | 条数不设上限；有/无归档各 600 条代理请求全部留存，旧记录不自动淘汰。设备隔离、未知 peer、在途拒绝重置与归档错误判定继续通过；没有重跑全产品或全设备矩阵。 |
| 既有完整回归基线 | [358/358 完整回归](../output/release-1.0.1/checks/frozen-full-tests.log)、[TypeScript 构建](../output/release-1.0.1/checks/frozen-identity-build.log)、[Web 构建](../output/release-1.0.1/checks/frozen-identity-web.log)。类型、生成报告 schema、598 个依赖/8 个来源 pin 和三端归一 Locator 合同核对通过。 | 回归数量不代表任意 App 覆盖率或竞品追平。之前 350/351 的 [负载相关测试失败](../output/release-1.0.1/checks/final-full-tests.log)保留；一秒预算消耗在 Worker 启动，改用测试体真实 deadline/cooperative abort 后复验通过，产品 timeout 没有被放宽。 |
| 发布资产身份 | [实际验证与耗时](../output/release-1.0.1/checks/native-assets-verification-performance.json)、[身份回归](../output/release-1.0.1/checks/native-identity-reviewed.log)。835 个文件、32.35 MB 全部核实际 size/hash、成员与读取漂移，约 116–139 ms。 | runtimeID 绑定实际发布字节；新清单和新原生产品改变身份，仅修改字节而未更新清单会拒绝；等价搬家不改变内容身份。不用 mtime 缓存跳过校验。 |
| WDA 实际启动 | [42/42 Device 回归](../output/release-1.0.1/checks/wda-product-identity-reviewed.log)、[配对原生函数 32/32](../output/release-1.0.1/checks/ios-paired-values-foundation.log)。 | 安装和 XCTest 从经过完整校验的会话私有 Products 副本启动；transport 保留此次实际产物身份，后来换目录不重标旧进程。安装缓存使用完整 Bundle 摘要；实际模拟器与签名真机结果单列。 |
| 原生上下文与回放 | [31/31 回归](../output/release-1.0.1/checks/runtime-context-reviewed.log)、[超时屏障](../output/release-1.0.1/checks/runtime-context-budget-reviewed.log)。 | Device 判定事实是否完整，Wright 在 prepare/环境完成后一次读取并记录，绑定回放 hash。缺失、未知或读取失败禁止缓存；有在途读取或预算结束时不派发后续动作。 |
| 已执行设备旅程 | [run-ldA8XA](../output/release-1.0.1/available-journey/run-ldA8XA/acceptance.json)：iOS 模拟器＋鸿蒙真机 UI **24/24**、占位文字作为真实输入、导出、delta refs、取消诊断附件及取消后复用通过，清理全零。 | 明确是这两个 target，未冒充 Android/iPhone 真机最新产物证明。原生身份修正后的混合轮 [run-YutlMH](../output/release-1.0.1/available-journey/run-YutlMH/acceptance.json) iOS 12/12、鸿蒙 USB 离线 12 项 inconclusive；失败保留。随后单独 [iOS 最终旅程](../output/release-1.0.1/available-journey/run-8LgNot/acceptance.json) 功能 12/12、占位文字、导出、delta、取消及复用全部通过，清理零。 |
| iOS 万字输入 | [run-5XqEHy](../output/release-1.0.1/long-input/run-5XqEHy/acceptance.json)：模拟器完整 10000 UTF-16 单位＋清空通过，26 intents / 26 native completed / unknown 0，清理全零。 | 配对标准/custom/标准全文通道已实测；重复非编辑滚动条不再破坏编辑器全文证明，重复编辑器仍拒绝。最终私有启动副本轮 [run-EyNMIr](../output/release-1.0.1/long-input/run-EyNMIr/acceptance.json) 再次完整输入和清空通过，26/26 native，unknown 0，清理全零。 |
| 三真机与同 Mock 并发 | [run-S0pwJs](../output/release-1.0.1/device-acceptance/run-S0pwJs/acceptance.json) UI **36/36**，但整轮后续 delta failed；[run-Ccqy5c](../output/release-1.0.1/shared-lan/run-Ccqy5c/acceptance.json)三真机 UI＋网络 **3/3**、一 Worker、实际请求重叠 **1935 ms**、每 peer 独立证据、清理零。 | 均为各自记录的 runtime，不能拼成最新全量三真机通过。并发使用独立临时监听器，用户已有 8899 服务、Mock 和设备系统代理保持。 |
| 仓库外安装 | [Core 最终代码消费](../output/release-1.0.1/checks/core-frozen-consumer.json)、[Bilibili 最终代码消费](../output/release-1.0.1/checks/bilibili-frozen-consumer.json)通过；版本均为 1.0.1。 | 同机仓库外、空 npm cache、公共 registry，包含 source collection、服务启动、Core 无模型规划和原生 setup 资源；不等于新机器或公开发布。 |
| 浏览器与模型 | [真实 browser/native screen](../output/playwright/vela-1.0.1-ios/acceptance.json) start/pause/resume/close 通过，关闭后 console errors/warnings 0；[GPT 鸿蒙真机](../output/release-1.0.1/intelligence-gpt-harmony/run-ToqB9b/intelligence.json) **5/5**、false passes 0；[最终 GPT iOS 模拟器](../output/release-1.0.1/intelligence-gpt-ios-simulator/run-HMY5jJ/intelligence.json) 同样 **5/5** 正确、误通过/弃权 0、13 次真实调用、usage 完整。 | Claude provider b 的 [实际失败](../output/release-1.0.1/checks/claude-harmony.log)与[独立 TLS 复核](../output/release-1.0.1/checks/claude-endpoint-recheck.log)均保留，不算模型能力失败或通过；未改凭据/绕过 TLS。 |
| Desktop 交付 | [Core](../output/release-1.0.1/desktop/core-zmnp3f/delivery.json)、[Bilibili](../output/release-1.0.1/desktop/bilibili-6tCyMx/delivery.json) 均 candidate-verified：对应归档空缓存消费与包内启动/原生资源/Worker 5 项检查通过；[真实 Desktop GUI](../output/release-1.0.1/desktop/gui-oFyE9u/acceptance.json) 启动、保存项目、刷新重开、安全退出通过，console/page errors 0、自己的 owner 已释放；[Bilibili GUI](../output/release-1.0.1/desktop/gui-Tt4YSg/acceptance.json) 同条件通过。 | 同机本地候选，未生产签名/公证或公开发布。最初 GUI locator 的[测试脚本失败](../output/release-1.0.1/desktop/gui-4DIUhJ/acceptance.json)保留，修正下拉框定位后原条件补验通过。 |
| Helper 与恢复 | [Helper 37 构建](../output/release-1.0.1/checks/helper37-build.log)、[Demo 10000 构建](../output/release-1.0.1/checks/android-demo10000-build.log)、[诊断状态](../output/release-1.0.1/checks/doctor-readiness-final.log)、[共享 owner 重试](../output/release-1.0.1/checks/network-owner-retry-reviewed.log)。 | 全输入长度受真实字段容量约束，派发前拒绝超限；doctor 不再把不兼容 revision 显示 ready。公开 cleanup.retry 更新整个 shared owner，活租约拒绝、失败保留、旧 owner 不影响 successor。 |

### 持续采集与释放检查

[iOS 30 次实际树/截图](../output/release-1.0.1/checks/frozen-ios-device-benchmark.json) p50 **1005 ms**、p95 **1453 ms**，cold start **9043 ms**，关闭后 active/pending/recovery 全零。[10 轮连续帧](../output/release-1.0.1/checks/frozen-ios-timeline-benchmark.json) 使用 `ios-wda-mjpeg`；每轮请求 10 秒，实际约 10036–10096 ms，12 帧/轮、已保留帧约 **1.09 fps**，关闭后 pendingWork 0。这些数字固定在本机与该模拟器，不是任意硬件或竞品性能成绩，也没有把约 1 fps 写成高帧率。

[15 轮真实获取/释放](../output/release-1.0.1/available-journey/reacquire-ClTrzQ/acceptance.json)每轮重开 Demo、稳定定位、一次 tap 对应一次完成，并确认 session/active/pending/recovery 全零。[3 轮预览 idle 恢复](../output/release-1.0.1/available-journey/preview-qXuSk3/acceptance.json)确认过期后新 streamId 能取得新帧、pause 清空像素与事件、关闭后清理零。Core zip 的[完成解压后启动核验](../output/release-1.0.1/desktop/core-zmnp3f/roundtrip-final.json)5/5 通过；最初在解压仍运行时启动产生的 EACCES 是测试编排错误，原[失败记录](../output/release-1.0.1/desktop/core-zmnp3f/roundtrip.json)保留，未改产品或解压出的文件权限来放行。

### 最新完整 Desktop 用户旅程

[最终 Core Desktop GUI](../output/release-1.0.1/desktop/full-gui-ecrQ6R/acceptance.json)通过：实际界面新建项目；在明确 iOS 模拟器上选择语义元素、填写、提交并添加独立文本断言；关闭当前 owner；重启 App 后重开项目与相同录制；从界面取消已保存用例并等待收束；再次从界面运行；选择通过报告、导出证据包并独立校验；正常退出后 owner 文件消失。console/page errors 0。它补齐了最新 UI 录制入口证据，不冒充 Android/iPhone/Harmony 最新三真机或业务验收。[首轮脚本失败](../output/release-1.0.1/desktop/full-gui-vjrsaM/acceptance.json)保留：脚本在异步断言尚未反映到生成代码时检查，后续以“生成代码出现明确 expect”作为可观察完成条件原流程重跑通过，未修改产品或成功条件。

此前 iPhone 的[启动失败记录](../output/release-1.0.1/iphone-resume-uTJKhQ/acceptance.json)及原生日志确认过 Developer App Certificate 未信任；当轮清理状态全零。[Claude 走现有系统代理的旧复核](../output/release-1.0.1/checks/claude-system-proxy-resume.log)也曾在 TLS 握手失败，未绕过 TLS 或更换供应商。两项现已恢复，最新事实见下一节，旧失败保留。

### 最新三真机与 GPT 收尾

[最终三真机 UI](../output/release-1.0.1/physical-two-final-3ufl2u66/acceptance.json)使用同一冻结 runtime `fd8224fc…541897`、3 个明确 physical target、workers=3、retries=0：Android 12/12、鸿蒙 12/12、iPhone 6 项通过；iPhone 在末尾 clear 前稳定定位等待结束时被拒绝（`TARGET_NOT_READY/unstable`），未派发动作，同文件余 5 项未继续执行，原报告计为 6 项 inconclusive。对应原始观察约 8.9 秒；没有增加预算、重派动作或把结果改为通过。占位值 Android／鸿蒙通过，iPhone 清空前同样无法判定。delta refs Android／iPhone 实际可用；鸿蒙 tap 已 ACK，但紧接着的即时 `Tap count: 1` 断言未通过，仍保留待核查结果。整轮自然退出、清理全零，未继续额外列表、万字输入和取消矩阵。

[最终 GPT 三真机关键正反例](../output/release-1.0.1/intelligence-gpt-critical-physical/run-HKPXYJ/intelligence.json)按使用者最新范围执行：每端视觉点击＋独立 `counter=1` 断言、每端错误期望 `counter=999` 的真实拒绝，共 **6/6 判断正确，false pass／false failure／abstention 全零**。9 次实际调用，58070 输入／1165 输出 token，usage 完整，约 60 秒；未提供价格，费用未知。未跑的其余 9 个模型用例未计入成绩，Claude 最终矩阵由使用者明确排除。报告、截图、原始负例失败、导出完整性和[会后资源复核](../output/release-1.0.1/intelligence-gpt-critical-physical/run-HKPXYJ/post-run-review.json)保留，三台资源正常释放。此前 Claude 接口已恢复，完整 JSON fence 由现有生产解析器支持；独立小型 probe 的裸 JSON 格式失败保留，不需修改生产代码。

[Helper 37 真机安装复核](../output/release-1.0.1/checks/helper37-installed-verified.json)确认实际 APK 匹配构建摘要，无障碍仍启用；[iPhone 当前实际启动](../output/release-1.0.1/iphone-current-xrApWD/acceptance.json)通过并正常关闭。持有人重新开启 USB 调试后，指定 DevEco HDC 恢复鸿蒙 `23EGK24515000121 USB Connected`。旧安装、信任和连接失败不再作为当前阻塞，但原记录保留。

### 剩余的明确门槛

1. 最新完整物理 UI 中的 iPhone 稳定定位／预算和鸿蒙即时读回结果尚未关闭。GPT 独立 Locator 断言在三端通过，只证明所选关键链路，不能抹去完整轮的失败或替代未执行项。
2. 持久 8899 代理已换成当前 Bilibili 网络程序，使用当前电脑和三台手机的精确地址，真实请求按 peer 归属；CA 与 5 条 Mock 保留。当前鸿蒙业务轮通过，Android 结束时仍有在途请求，iPhone 原生观察超时；这两端及同版本三端整轮仍需有完整证据的补验，不能用 TCP 建连、单独检查通过或旧版三端成绩代替。
3. [插件源更新](../output/release-1.0.1/plugin/source-update.json)及正常 `codex plugin add vela@vela --json` 安装已完成。持有人授权的[旧 workspace 重启回执](../output/release-1.0.1/checks/authorized-mcp-restart.json)保留。晚间网络二进制更新后当前聊天的 Vela MCP 检出 runtime 漂移；确认无活动操作与待清理资源后，旧服务正常退出，当前聊天的传输已关闭，需要重新连接插件。CLI 使用当前源码可独立运行，不能将其证明冒充此聊天 MCP 已恢复。

图标按使用者最终选择改为 **C 涂鸦版 V 字标志**，由 `gpt-image-2` 生成、主线程查看后替换 [Skill/Plugin 图标源](../skills/vela-testing/assets/vela-icon.png)，并走正常插件安装流程。[图标替换回执](../output/release-1.0.1/plugin/icon-update.json)保留 prompt、生成路径与摘要；原生 App 产物保持验收时身份。
这里是**本地候选与可核查验收**，没有推送、公开发布、Developer ID 公证或全面替代竞品的成绩声明。版本提交结果保存在进度/提交回执；所有失败、未知和需要用户操作的门槛保留。

## 0. 先前版本的实施结果与交付验收

本节保留上一次交付的结果与边界，不能代表 1.0.1。第 2—4 节保留 `1972f238` 初审时的事实、复现与结论，不能将其中的“未实现”或旧统计当成今天的源码状态；第 5—7、9 节保留已批准的设计与验收合同。**“实现关闭”表示触发路径已修复且有对应回归，不表示最终冻结版本的设备、模型和安装验收全部通过。**先前修改基于 `main@1972f238`，当时的提交 SHA、构建身份和产物哈希保存在旧版交付清单中。

### 0.1 F01—F13 实施关闭矩阵

| ID | 当前实现与合同 | 关键回归或真实证据 | 状态 |
| --- | --- | --- | --- |
| F01 | [共享 Project DTO 与映射](../packages/wright/src/project.ts)贯穿 [Service](../src/service.ts) 和 [桌面表单](../web/src/main.tsx)，不把持久化字段原样回传输入 schema。 | [product-journey](../src/tests/product-journey.test.ts)：真实 HTTP 保存、回读、重新规划。 | 已关闭；实际浏览器保存、重开及完整录制旅程通过。 |
| F02 | [Service](../src/service.ts)绑定计划/运行配置快照；[运行协调](../packages/wright/src/run-coordinator.ts)消费冻结配置。 | [product-journey](../src/tests/product-journey.test.ts)：同 ID 并行 target 的模型、平台、schema 不随项目覆盖而串用。 | 实现关闭。 |
| F03 | [CaseExecutor](../packages/wright/src/case-executor.ts)在首次观察前建立断言截止时间，迟到成功不能通过。 | [wright-delivery](../src/tests/wright-delivery.test.ts)：首个慢采样超过断言预算；[verification-contracts](../src/tests/verification-contracts.test.ts)：视觉派发前新观察核验。 | 已关闭；慢模型新帧/外 App 拒绝回归与实际视觉点击通过。 |
| F04 | [OwnedDeviceAcquisition](../packages/device/src/acquisition.ts)、[DevicePool](../packages/device/src/pool.ts)、[DeviceSession](../packages/device/src/session.ts)跟踪真实获取完成、迟到资源与清理失败；Service 等待清理后才关闭 Store。 | [wright-delivery](../src/tests/wright-delivery.test.ts)、[native-lifecycle-boundaries](../src/tests/native-lifecycle-boundaries.test.ts)、[product-journey](../src/tests/product-journey.test.ts)：迟到 acquire、异步持久化、释放失败及重试。 | 已关闭；三真机取消屏障、清理及复用通过。 |
| F05 | [HarmonyArtifactCapture](../packages/device/src/harmony-official.ts)分离在途关闭/成功关闭，失败后可重试；临时目录创建与路径持久化分离，持久化失败后仍能清理已创建目录。 | [native-lifecycle-boundaries](../src/tests/native-lifecycle-boundaries.test.ts)：HDC 首次失败后重试、目录创建成功而路径 save 失败后真实删除且不重复创建；最后一项已完成独立源码复核。 | 已关闭；最终合同回归通过。 |
| F06 | [TrafficProvider](../src/traffic-provider.ts)和 [NetworkWorker](../src/network.ts)为纯采集/Mock 共用 schema 与 profile 初始化。 | [native-lifecycle-boundaries](../src/tests/native-lifecycle-boundaries.test.ts)：纯采集先 `/schema` 再 `/activate`。 | 实现关闭。 |
| F07 | [NetworkWorker](../src/network.ts)、[Go 生命周期](../network/cmd/vela-network/lifecycle.go)、[恢复入口](../src/recovery.ts)记录副作用前意图、父 stdin EOF、认证关闭及退出证明；不按磁盘 PID 盲杀。 | [network 合同回归](../src/tests/native-lifecycle-network.test.ts)、[真实 Go 宿主异常/EOF/独立恢复](../output/delivery-implementation/network-cold/go-eof-1Nmi1S/acceptance.json)。 | 实现关闭；真实 Go 恢复已通过其记录版本。 |
| F08 | [fixture 作用域](../packages/wright/src/authoring/dsl.ts)、[fixture 管理](../packages/wright/src/authoring/fixtures.ts)使用依赖解析，而非第一次用例的固定依赖快照。 | [wright-delivery](../src/tests/wright-delivery.test.ts)：后续 lazy suite 依赖新增 worker fixture，各关闭一次。 | 实现关闭。 |
| F09 | [检查合同](../packages/wright/src/contracts.ts)与[裁决器](../packages/wright/src/verdict.ts)共享 absent 真值语义，拒绝矛盾组合；不完整树不能证明不存在。 | [wright-delivery](../src/tests/wright-delivery.test.ts)：完整/不完整树、零匹配和矛盾输入。 | 实现关闭。 |
| F10 | [Service](../src/service.ts)持久化录制成果；[桌面](../web/src/main.tsx)分离检查器会话与成果，支持重开、复制、下载和运行，清理重试后同步会话状态。 | [product-journey](../src/tests/product-journey.test.ts)：关闭/Service 重启后成果保留、运行和导出、失败关闭后的清理重试。 | 已关闭；实际浏览器注入关闭写入失败后恢复、重开运行及导出通过。 |
| F11 | [Harmony 树](../packages/device/src/harmony.ts)递归继承 password 语义，清除后代文本及描述。 | [native-lifecycle-boundaries](../src/tests/native-lifecycle-boundaries.test.ts)：预填秘密、子节点自称非 password、普通标签保留。 | 实现关闭；没有据此声称历史真实 App 已泄漏。 |
| F12 | [JSON Patch](../network/jsonpatch_response.go)、[PB Patch](../network/pbpatch_response.go)在全部拒绝/成功替换路径关闭原始 Body。 | [response_lifecycle_test](../network/response_lifecycle_test.go)：原始响应关闭责任。 | 实现关闭。 |
| F13 | [模型预算与计量](../src/model-budget.ts)、[模型事件与工具范围](../src/model.ts)、[模型传输](../src/model-transport.ts)、[suite 报告](../packages/wright/src/authoring/runner.ts)、[评测](../packages/wright/src/authoring/evaluation.ts)、[界面](../web/src/suite-results.tsx)区分实际、估算、缺失和部分计量；未知费用不显示为零。模型传输遵循显式环境代理，macOS 未显式配置时读取系统网络代理，loopback 直连。 | [model-runtime](../src/tests/model-runtime.test.ts)、[wright-delivery](../src/tests/wright-delivery.test.ts)：并发预留、缺失/部分 usage、代理优先级、真实运行后处理失败；GPT 与 Claude 的[实际图像请求](../output/delivery-implementation/models)通过，失败记录仍保留 unknown。 | 已关闭；未知计量展示修正已复核，报告合同回归通过。 |

其余已批准能力也已进入同一产品主链：[有界模型上下文](../packages/wright/src/model-context.ts)、[语义回放与结果锚点](../packages/wright/src/agent-replay.ts)、[活动计划/冻结成功条件](../packages/wright/src/goal-plan.ts)、[执行模块](../packages/wright/src/case-executor.ts)、[显式平台端口](../packages/device/src/driver.ts)、[Core/Bilibili 打包选择](../scripts/pack-product.mjs)。这些源码入口及合同回归证明实现落点，不构成“全面超越开源”的效果结论。

本轮最后复核还修复了：Harmony 路径持久化失败后的清理、桌面未知计量展示、清理后检查器状态、慢视觉模型返回后的新帧验证，以及规划器把单次表单目标拆成过多往返的粒度。同时修复了未注册工具的模型能力声明，以及 WDA 工作目录生产/恢复不一致：WDA 的认证配置位于会话专属私有 runtime 目录，创建与读取均拒绝目录/文件符号链接。HDC 统一通过 `HDC_HOME` 目录发现，显式路径只用于覆盖；本机 shell、launchd 和真实设备枚举均已读回。修复后的 247 项回归通过，iPhone 实际启动/关闭及针对性真实模型补验已完成。

### 0.2 最终证据与真实边界

| 范围 | 当前结果与证据 | 边界 |
| --- | --- | --- |
| 代码与资源合同 | [247/247 回归](../output/delivery-implementation/checks-final/typescript-tests.log)，Core/Bilibili Go race、Go vet、类型、报告 schema 与许可证检查通过。 | 不以测试数量推导任意 App 覆盖率。 |
| Harmony 工具发现 | [HDC_HOME 回执](../output/delivery-implementation/hdc-home.json)：shell 与 launchd 均配置 DevEco `toolchains`，直接 `hdc -v` 为 3.2.0d，且枚举到物理鸿蒙设备。 | 产品只保留 `HDC_HOME`、`PATH` 与 macOS 标准 DevEco 位置，不保留第二套专用路径变量或命令参数。 |
| Codex 插件入口 | 插件名 **Vela**，MCP **Vela Runtime**，Skill **Vela Testing**（`$vela-testing`）；[最终 MCP 握手](../output/delivery-implementation/branding/mcp.json)确认 `vela-runtime/1.0.0` 与 29 个工具，Skill 元数据和 Image 2 图标随包提供。 | 名称对应产品、执行服务、工作流三个层级；仍共用同一 Service，不构成三套实现。 |
| 三真机统一 Demo | [run-MGl5mY](../output/delivery-implementation/ui-physical-final/run-MGl5mY/acceptance.json)：UI **36/36**；CLI/MCP 报告、增量快照、弹窗遮挡拒绝、三端取消清理和取消后复用全部通过。 | 设备为本轮明确选择的三台物理设备；其他 ROM/机型不从该结果外推。 |
| 桌面完整旅程 | [浏览器验收](../output/delivery-implementation/browser-final/acceptance.json)：项目保存/刷新重开、录制填表/提交/断言、关闭写入故障与清理重试、服务重启后重开录制、两次真实运行、报告导出及完整性校验通过。 | UI 使用真实浏览器与 iOS 模拟器；三真机执行另列，未把模拟器冒充真机。 |
| 先前用户业务与 LAN 网络 | [三真机 LAN Mock](../output/delivery-implementation/lan-192/mock-acceptance.json)：当时 **9/9**，每端广告可见、Mock 命中及匹配计费 click 通过。[当时代理回执](../output/delivery-implementation/lan-192/proxy-retained.json)记录 **192.168.1.9:8899**、5 条 Mock、原 CA 和无持续磁盘归档；当前代理与同版本复验状态见本页开头。 | Android/iOS 是 CMP Search；Harmony 是原生 Search。历史成功不代替当前版本整轮；本地 ACK 不代表真实扣费。 |
| GPT 多模态 | 较早[完整轮 15/15](../output/delivery-implementation/intelligence-gpt-physical/run-AZq9yj/intelligence.json)保留；最后[完整轮 13/15](../output/delivery-implementation/intelligence-gpt-delivery/run-MD24wn/intelligence.json)有 HTTP 502/ADB 传输失败；对应[规划补验](../output/delivery-implementation/gpt-android-plan/run-M5M7rX/acceptance.json)及[负向断言补验](../output/delivery-implementation/gpt-android-negative/run-wyjhBI/acceptance.json)均正确、清理完整。模型传输补齐系统代理后，[真实 GPT 图像探针](../output/delivery-implementation/models/gpt-vision-probe-1791473309223.json)通过。 | 原失败未删除；没有合并成单次 15/15 成绩。系统代理地址和凭据不进入项目、模型事件或报告。 |
| Claude 多模态 | [串行完整轮 14/15](../output/delivery-implementation/intelligence-claude-serial/run-fcnAv9/intelligence.json)，iOS/Harmony 各 5/5；Android 的未注册工具请求被拒。能力 schema 收窄后，[Android 原条件补验 1/1](../output/delivery-implementation/claude-android-tool-scope/run-JwYFVk/verification.json)正确，导出与清理通过；[真实 Claude 图像探针](../output/delivery-implementation/models/claude-vision-probe-1791473729043.json)通过。 | 之前并发轮次的超时及全部失败保留。补验脚本曾用错误收集选择计算 sourceHash，已按同一输入/选择重新核对，未改变预期或重放设备动作。 |
| WDA 私有目录与恢复 | [真实 iPhone 启动/关闭](../output/delivery-implementation/wda-runtime-final/run-bA0TaJ/acceptance.json)通过；[恢复合同测试](../src/tests/recovery.test.ts)覆盖一致目录、外部路径及目录/文件符号链接拒绝、已有停止证明后的冷恢复。 | fixture 的 `remoteStopped=true` 是已确认条件，不包装成真实远端 shutdown 故障全链证明。未知原生结果继续保留；两次旧自测租约由用户明确授权释放，历史记录不改写为成功。 |
| 网络进程恢复 | [真实 Go 宿主异常/EOF/独立恢复](../output/delivery-implementation/network-cold/go-eof-1Nmi1S/acceptance.json)通过；最终网络代码另通过 Go race/vet。 | 不据本机进程证明推断所有原生设备故障。 |
| 本地发行产物 | Core 3 包、Bilibili 4 包与 Bilibili Desktop 均有独立消费验收；最后源码和文档的归档、runtime 及 SHA 以[交付清单](../output/delivery-implementation/closeout.json)为准。 | 同机仓库外消费及候选桌面运行，未完成 Developer ID 签名、公证或新机器验收。 |

真实模型成绩按原完整轮次和补验分开，不删除失败样本，不冒称一次同构建全绿。各记录绑定自身 runtime、设备和 App 身份；最后的模型工具范围、WDA 私有工作目录修复分别做受影响路径复验，其余未变化模块沿用已冻结验证。模型/API/USB 不可用时保持失败或不确定，禁止伪造成功。未配置价格时费用保持未知。

### 0.3 保留的早期失败

[Claude 6/15](../output/delivery-implementation/intelligence-claude-closeout/run-Y1zWKh/intelligence.json)、[Claude 并发 11/15](../output/delivery-implementation/intelligence-claude-delivery/run-JfNIEc/intelligence.json)、[旧真机取消屏障失败](../output/delivery-implementation/ui-physical-recheck/run-0O51gq/acceptance.json)、[首次 Core 打包失败](../output/delivery-implementation/packages/core.json)均保留。后续成功用于确认对应修复，不覆盖原记录。

## 1. 产品目标与初审决策

Vela 已形成清楚的产品方向：**面向本地连接的 Android、iOS、HarmonyOS，以 VelaWright 编写和执行测试，将自然语言探索沉淀为可复核回归，并把 UI、协议、动作、断言与恢复证据串在一起。**

当前分层值得保留。Desktop、CLI、MCP 共用 Service；代码测试、计划测试和 Agent 共用主要动作执行链；Device、Wright、Network 与业务 Profile 已有真实边界。没有证据支持为了交付再开一个项目、复制第二套执行器或整体推倒重写。

**初审基线 `1972f238` 的稳定交付判定：不通过。**当时依据是主流程阻断、执行配置串用、断言误判和恢复缺陷，而非源码行数或项目年龄。这些确认问题现已按第 0 节实施关闭；当前 1.0.1 结论和边界见本文开头的收尾状态；第 0 节仅保留先前版本结果，不能继续用旧缺陷描述当前源码，也不把有限样本外推为任意业务的无人看护发布裁决。

Vela 具备自己的产品体系，但成熟度尚未达到全面替代参考项目的程度。市场意义上的“成功产品”还需要实际用户持续使用、稳定性与提效数据；本地 Git、Demo 成绩和模型评价不能证明用户数、采用率或成功程度。

本轮必做范围包括：

1. 统一执行合同：有效运行配置、断言截止时间、fixture 依赖、未知结果和计量完整性。
2. 统一资源生命周期：获取、在途工作、取消、关闭、失败重试和宿主异常后的恢复。
3. 完成 GPT/Claude 通用多模态链路和可替换模型适配合同；补齐长任务输入预算和历史管理。专用 GUI 模型是可选增强。
4. 实现适应动态页面的语义回放、计划修订和检查点，保留动作安全条件。
5. 打通新建/重开项目、规划或录制、三端运行、诊断、恢复、报告导出的完整旅程。
6. 收敛平台能力端口、模块组织、当前构建验收和发行来源说明。

以上通用产品能力是实施要求，不能在后续收尾中降为“可选增强”。按用户后续明确的选型要求，**基础交付只要求 OpenAI/Anthropic 兼容 API 下的 GPT/Claude 完整链路；不要求接入 UI-TARS、AutoGLM 或其他专用 GUI 模型。**

## 2. 初审基线：对 Opus 5.5 评审的核对

本节保留 2026-10-07 初审核对；表中“目前/当前/尚需”均指 `1972f238`，实施后的 Profile 打包、平台端口和 NOTICE 状态见第 0、8 节。

Opus 对维护成本、设备验证和采用摩擦的担忧成立；但部分事实和因果判断不准确，不能照搬其“三件事”优先级。

| 原判断 | 核对结论 | 最终采用的判断 |
| --- | --- | --- |
| 单一执行路径与分层有价值 | 成立 | 保留共同领域模型、Service、CaseExecutor 与原生 Driver 边界；继续检查跨入口语义一致性。 |
| 模型无法写 verdict，类型层完全封死 | 不成立 | actor 的 `done` 不能直接判通过；独立视觉 reviewer 可以返回检查 verdict，源码将其记录为 `model_review`。该结果具有模型判断性质，不能包装成确定性证明。 |
| 可选 Profile 只是文档愿望；没有 Bilibili 就无法运行 | 不成立 | 无 `profileId` 时使用 WrightCorePolicy；未安装 Bilibili 包时默认加载器返回空插件集合。隔离验证已在缺包、未使用禁用开关的情况下运行通用计划并通过。 |
| 插件发现只注册 Bilibili | 事实部分成立，耦合结论过度 | Product 目前只内置一种第一方插件的发现方式；默认构建、打包还包含该插件，但 Core 已可独立运行。运行可选、扩展发现、发行选件是三个不同问题。 |
| 必须分别配置四角色模型 | 不成立 | 一份 `project.model` 可供 planner/actor/reviewer/insight 共用；角色配置可以覆盖默认配置。确定性测试不要求模型。 |
| 所有测试都是 fake，Device 只有三棵树的验证 | 不成立 | 合同测试还执行真实 SQLite、HTTP/TCP、本地子进程、文件与许可证检查；三棵 golden tree 只是一个子集。它们仍不替代设备验收。 |
| 没有任何设备级证据 | 不成立 | 当前磁盘上存在历史三真机 UI、真实模型和原生清理证据；但旧 runtime 的成绩不覆盖当前全部改动。 |
| 测试强转证明 Driver 过宽、无法完整实现 | 推论不足 | Driver 有五项必需成员，已有完整 MockDriver。更具体的债务是生产代码接收 Driver 后强转调用合同外的 shell/adb，应显式声明平台能力。 |
| 拆 runtime.ts 应是最高优先级 | 优先级不当 | 多职责集中影响维护，但先拆文件不能修好配置串用、断言误判和资源遗留。先统一合同，再按职责拆分。 |
| NOTICE 与 PROVENANCE 一起证明当前源码不可开源 | 引用和结论不准确 | 根 NOTICE 保留旧警告，当前 Helper PROVENANCE 声明 revision 36 完整替换旧实现，二者存在权威冲突。需核对来源后统一，不能直接得出法律禁止或授权完成的结论。 |
| Bilibili 域名等同内部源码不可公开 | 证据不足 | 域名证明业务针对性，不自动证明秘密或发布权利。业务实现、协议描述、数据和 Git 历史的来源应分别判断。 |
| 0 用户、没有外部验证 | 无法从当前材料确认 | 不把本地 Git 无法证明的用户、市场和采用情况写成事实。 |

关键源码：[Profile 加载](../src/profiles.ts)、[模型角色配置](../src/model.ts)、[视觉 reviewer 合同](../packages/wright/src/model.ts)、[视觉裁决接入](../packages/wright/src/runtime.ts)、[Driver](../packages/device/src/driver.ts)、[平台传输隐含依赖](../packages/device/src/applications.ts)。

上手要求也应按所选平台和功能分层。Android UI 测试不要求同时安装 Xcode、DevEco 或配置四个模型；CA 信任是 HTTPS 拦截前提，FFmpeg 与特定录像/帧流功能相关。三端原生工具链与签名确有摩擦，但不能把全部可选能力的准备条件累加成每个新用户的最低要求。

## 3. 初审基线：量化事实与历史证据

以下数字和旧结果保留初审口径，未更新为当前工作区统计。当前设备/模型/安装验收见第 0.2 节。

| 项目 | `1972f238` 初审核对结果 | 能证明什么 |
| --- | --- | --- |
| TypeScript 回归 | 17 个测试文件、2925 行；既有最终日志为 192/192 通过 | 附件的 190/2882 在初审时已过时；初审复用同基线日志，未重跑全套。该历史通过记录不表示初审发现不存在。 |
| 五个主要源码目录 | 统一排除测试后约 16,050 行：Wright 4385、Device 4626、Product src 2836、Profile 856、Go 3347 | 不是全仓总量，未包括全部 Web、脚本和原生实现。附件 Go 4891 行包含 1544 行测试。 |
| Git | 66 个 reachable commits；2026-09-24 至 10-07；一个 author identity；本地无 tag | 不证明只有一个实际参与者，不证明零用户或远端没有任何发布活动。 |
| 包状态 | 四个包版本均为 1.0.0；仅根 Workbench 设置 `private:true` | private 不妨碍生成本地 tgz；版本号不代表验收和发布完成。 |
| 类型断言 | 四个 TS 目录内 `as unknown as` 34 次；`as any` 114 次、分布于 90 行 | 生产部分分别为 18/45 次；总量不是接口质量或覆盖率证明。 |
| runtime.ts | 1186 行、9 个类，另有辅助函数 | 有职责集中风险；应按既有职责拆分，而非按行数机械切块。 |
| 超时配置 | suite config 公开 6 项；生产 TS 中 10 种带前缀名称，含通用 timeoutMs 共 11 种 | 未核实“20 个公开旋钮”的统计口径。真正问题是时间责任不一致。 |
| CI | 合同/Go/许可检查，加 macOS Helper/WDA 构建和桌面包检查；没有三真机 job | CI 配置存在不等于当前远程 CI 已通过；没有硬件 job 不等于没有硬件证据。 |

行数、测试数、类型断言数均不作为交付评分，也不据此推导覆盖率。

已核对存在的设备与安装证据：

| 证据 | 已记录的结果 | 边界 |
| --- | --- | --- |
| [三真机 UI](../output/parity-native-20261006/physical-ui-capture-barrier-clear/run-URN6fe/acceptance.json) | 三目标均为 physical；统一 Demo 36/36，含其他入口与取消阶段 | 历史构建；不能外推任意业务或当前 HEAD。 |
| [三真机真实模型](../output/parity-native-20261006/physical-intelligence-capture-barrier-reviewed/run-XDLms8/intelligence.json) | 12/12 correct，误通过、误失败、无法判定均为 0；runtime `4198e46…` | 四类 Demo 场景乘三个真机，不能等同复杂长任务成熟度。 |
| [三端原生清理](../output/parity-native-20261006/physical-native-capture-barrier-reviewed/run-Ser5NO/acceptance.json) | 原生端口 passed，资源 closed，含鸿蒙缓存清理回执 | 仍是历史 runtime。 |
| [较新的真实模型运行](../output/foundation-tools-real-model-final/run-i54jiH/intelligence.json) | 五类场景乘三个模拟器，15/15；45 次调用、455,643 输入 tokens、4,641 输出 tokens | runtime `b598647…`；未配置费用；不是 15 种独立复杂业务任务。 |
| [候选安装包](../build/delivery/1.0.0-candidate-pe3Oxi/delivery.json) | 旧候选包通过同机仓库外、空 npm 缓存安装及桌面资源检查 | 未证明无既有工具链的新机器可用；记录源 HEAD 为 `a7333ba…` 且 sourceDirty=true，不是当前代码的正式发行包。 |

初审时读取到的本地 runtime 为 `167eed1f1b7f39161308989a8c20040a20d7bdc4bfb3449c3cb231658faab3b3`。初审时未找到与其一致的上述三端最终验收记录。历史文档中部分其他路径已清理，本表只保留存在的原始文件；这些本地输出不是 Git 仓库自带的公开证据包。

初审阶段只做源码审查和隔离复现，当时没有操作设备或调用真实模型；192 项回归、Go race/vet、前端构建及许可证门禁为当时背景证据。**后续实施阶段已经运行三真机、GPT/Claude 和实际业务验收，详见第 0.2 节，不能继续将“未操作设备”描述为本轮现状。**

## 4. 初审缺陷原始记录与完成条件

下表保留 `1972f238` 初审发现及原验收要求，**不是当前未修清单**；当前关闭矩阵见第 0.1 节。P1 当时为本地稳定交付阻塞，P2 也全部纳入整改。除注明的源码路径证据外，初审已在该基线隔离复现；不将 fixture 结果描述成真机事故。

| ID | 等级 | 确认的问题与触发条件 | 根因与验收要求 |
| --- | --- | --- | --- |
| F01 | P1 | 桌面回读项目含 updatedAt，保存/规划/探索原样回传后被输入 schema 拒绝。[入口](../web/src/main.tsx) | 输入、持久对象、表单视图未区分。共享 DTO 派生和映射；新建、保存、刷新、重开、再规划/探索全部走真实 Service 验证。 |
| F02 | P1 | 多 target 共用 project.id，不同配置互相覆盖；模型读取实测为 `[A,B,B,B]`。[配置来源](../src/service.ts) | 执行重新读取可变全局项目。运行必须绑定其 target 的有效配置快照；多平台、多模型、并发保存均不能串用。冲突应在有副作用前暴露。 |
| F03 | P1 | 200ms UI 断言，约 506ms 后才取得成功观察，仍 passed。[裁决循环](../packages/wright/src/runtime.ts) | 截止时间和成功采纳不统一。时间从首次采样前起算，迟到观察留证但不能判为预算内成功；UI、截图、视觉检查统一语义。 |
| F04 | P1 | 探索获取设备超时后提前报 cleanup complete，迟到释放失败未进入待清理；异步存储下还能遗失迟到 session。[探索](../packages/wright/src/intelligence.ts) | 取消等待被当成获取完成。跟踪底层获取至最终状态；迟到资源必须接入清理与重试。当前 SQLite 同步写不等于公开异步合同正确。 |
| F05 | P1 | 鸿蒙第一次 HDC 清理失败后，后续 close 永远复用失败 Promise；两次 close 只执行一次清理。[原生采集](../packages/device/src/harmony-official.ts) | 在途关闭与已成功关闭混淆。并发 close 合并；失败后保留归属，下一次真正重试，成功后再释放。 |
| F06 | P1 | 无 Mock scenario 时忽略 project.schemaPath，纯采集只调用 /activate，不加载 protobuf schema。[网络初始化](../src/traffic-provider.ts) | schema 与 Mock 绑定。纯采集/Mock 共用 schema、profile 初始化；真实 gRPC 字段断言必须在两种模式均可执行。 |
| F07 | P1 | 宿主异常退出后可遗留网络代理进程；持久记录只有宿主及停止布尔值，恢复不能核对并回收。[NetworkWorker](../src/network.ts)、[恢复](../src/recovery.ts) | 网络子进程脱离共同归属合同。建立副作用前意图、受保护控制通道、退出证明和冷恢复；不能只信旧 PID 或永远等待旧宿主更新字段。 |
| F08 | P2 | 后续用例才选中的 lazy suite fixture，找不到已创建的 lazy worker 依赖。[作用域生命周期](../packages/wright/src/authoring/dsl.ts) | suite pool 捕获首次依赖快照。使用作用域依赖解析，保持惰性创建和单一关闭责任；验证跨用例、重试和取消。 |
| F09 | P2 | 合同接受 ui_element/absent/expected:false，完整树中零匹配仍 failed。[裁决](../packages/wright/src/verdict.ts) | schema 与运算语义分离。定义运算符真值表，收集/规划时拒绝矛盾组合；合法不存在检查正确通过，不完整树保持 inconclusive。 |
| F10 | P2 | 桌面关闭检查器后清空唯一 generatedCode 展示，完成后无法再取录制结果。[界面](../web/src/main.tsx) | 会话资源状态与用户成果状态混合。关闭设备会话不删除录制成果；支持复制、保存、重开、再运行。 |
| F11 | P2 | 鸿蒙 password 父节点被清空，子节点文本仍进入模型投影。[树投影](../packages/device/src/harmony.ts) | 敏感属性未递归继承。手工/预填未知秘密也须被节点语义保护，不能仅依赖已注册字符串；覆盖树、事件、模型输入及导出。未证明真实 App 已泄漏。 |
| F12 | P2 | JSON/PB Patch 拒绝上游响应时生成新 502，却不关闭原 Body。[JSON](../network/jsonpatch_response.go)、[PB](../network/pbpatch_response.go) | 响应替换未转移关闭责任。所有提前返回都明确处理原 Body；重复异常请求后连接资源可回收。 |
| F13 | P2 | 供应商无 usage 时，已发生一次调用仍报告零 token、按单价算零费用。[汇总](../packages/wright/src/authoring/runner.ts)、[评测](../packages/wright/src/authoring/evaluation.ts) | 未知与零混淆。区分实际、估算、缺失和部分计量，贯穿传输、事件、报告、评测。 |

初审补充事项包括 NOTICE 来源表述冲突、README 旧许可声明/MCP 数量，以及桌面活动操作/取消/恢复/suite 结果入口。当前 NOTICE、README、Service 与界面已有对应修改；最终旅程仍须按第 0 节验收，不能仅凭文档更新关闭。

## 5. 统一设计：保留分层，收敛共同合同

| 层 | 保持的责任 | 本轮要统一的边界 |
| --- | --- | --- |
| Product / Service / Desktop / CLI / MCP | 项目管理、用户入口、模型供应商与存储组合 | 共享输入 DTO、运行快照、活动操作、取消/恢复与成果管理；三个入口调用同一服务能力。 |
| Wright 作者与执行层 | test、fixture、Locator、expect、规划、Agent、回放、证据和报告 | 执行配置与时间责任一致；探索和运行使用共同生命周期；模型家族不能建立第二执行器。 |
| Device | 原生观察、原子动作、能力描述、设备租约、原生资源 | 显式平台能力端口；操作归属、取消、关闭和恢复一致；继续使用 observationId/elementId 的当前合同。 |
| Network | 采集、解码、Mock、协议证据 | schema 与业务 profile 独立于是否 Mock；进程、连接、响应 Body 的归属完整。 |
| Profile | 明确选择的业务规划和判定扩展 | 通用 Core 独立可用；发行范围与业务插件独立选择，不引入内部工具安装依赖。 |

不新增旧 schema 兼容层、迁移 fallback、版本后缀执行路径或平行 runner。结构调整发生在当前合同中，所有生产者、消费者及文档一起更新。现有用户数据不得为解决代码问题而自动重置。

### 5.1 执行配置、断言与 fixture

**运行配置快照。**输入配置、持久项目和有效运行配置分别定义。Run 绑定 target、平台、App、Profile、模型角色、网络路由、预算与源码身份；启动后不再因另一个客户端保存同 ID 项目而变化。记录环境变量名称和所选模型身份，不将凭据值写入快照。长期计划允许哪些配置更新应明确规定，每一次实际运行都保存最终配置身份。

**一个时间责任模型。**suite、case、setup、cleanup 等预算有明确包含关系；断言截止时间在第一次观察前建立，采用单调时间测量耗时。每次观察或模型返回后核对预算，迟到结果不获得成功资格。取消只停止接纳后续工作，在途原生副作用继续由所有者收尾并记录实际结果。已确认或结果未知的输入不得因为超时重发。

**作用域依赖解析。**worker/suite/test fixture 使用同一依赖图和稳定解析规则，不复制第一用例恰好存在的值作为以后所有用例的依赖来源。惰性 fixture 仅在需要时创建；上层不能持有较短生命周期资源；setup、使用、teardown、取消和重试都能定位拥有者。失败 teardown 不被后续重试成功覆盖，报告保留全部 attempt，并统一最终结果。

**断言合同。**每个 kind/operator/expected 组合在公开 schema 和裁决器中有相同含义。不存在、数量、否定和状态未知遵守完整性要求。actor 的 done 只表示动作阶段结束；显式视觉检查可使用独立 reviewer，并在报告中标明模型来源及证据，不能把概率判断说成确定性证明。

### 5.2 资源获取、取消、关闭和恢复

沿现有 DeviceSession、Lease、OwnedNativeProcess 收敛共同状态转换，Run、Explore、Inspector、Helper、独立设备命令及网络都使用它。无设备的证书/网络操作由其操作拥有者登记，不伪造 deviceId。

必需不变量：

- 副作用前写入意图并登记清理；取消获取等待后，原获取任务仍被跟踪。
- 成功、失败和取消都对实际取得的资源负责；状态保存失败不能让已创建资源失去清理者。
- 并发关闭复用同一在途操作；关闭成功可幂等返回，关闭失败保留资源并允许真正重试。
- 只有全部资源得到释放证明，才能写 cleanup complete 和释放租约；保留租约时必须给出可执行的恢复路径或明确未满足的证明条件。
- 宿主退出、桥接断连、响应丢失和进程启动中断分别建模，不靠一次“Helper 空闲”推断整个会话干净。
- 网络 worker 记录启动身份、会话归属和控制通道；用父生命周期信号和受保护恢复机制关闭并确认退出。不依据磁盘 PID 直接杀任意进程，不记录控制凭据到用户报告。
- 响应替换、截图缓存、端口映射、录像编码器和独立采集器都具有明确关闭责任；其他组件替换过的资源不得误删。

公开状态与时间线应能区分：等待获取、执行中、取消处理中、清理中、待恢复、已结束。具体代码类型和字段应从现有合同收敛，不为这些状态再建第二套平台框架。

### 5.3 通用多模态主链、可替换适配、上下文预算与计量

主流程使用用户已有的 GPT 或 Claude 多模态模型。一份默认模型可承担规划、动作决策、视觉定位、查询和独立复核，角色仍隔离上下文。核心按 API 格式适配：OpenAI 兼容 Chat Completions/Responses，Anthropic 兼容 Messages；模型名、Base URL、凭据来源可替换，不绑定供应商。专项 GUI 模型适配不进入基础使用流程或稳定交付硬门槛。

模型传输、模型家族协议与执行策略分层：

- Product 传输层负责供应商请求、响应、取消及安全诊断。
- 模型适配层明确声明 planning/grounding 能力、消息形式、输出语法、坐标尺度、图像预处理和使用参数。
- 选择 UI-TARS、AutoGLM 等可选专用协议时，应覆盖规划、动作解析、继续执行和完成语义；仅解析点击坐标不算完整适配。其真实效果单独记录，不能阻挡未选择该功能的 GPT/Claude 基础交付。
- 适配器统一输出 Wright 的规划/决策合同；唯一动作执行入口仍是 CaseExecutor。非法输出、歧义或未知动作直接拒绝，不猜测执行、不执行模型产生的代码。
- 深定位的搜索与精定位共享预算、原始图像身份和坐标变换；覆盖 DPR、缩放、补边、裁剪、横竖屏及小目标，派发前重新验证目标。
- 所有声明支持的模型族列出实现/真实验收状态、版本和角色；未验收项不能用一个 family 名称冒充成熟支持。

Agent 和探索共同使用有界上下文：当前观察、历史证据引用、已完成副作用、活动计划、待解决问题有清楚身份。完整轨迹留作审计，发给模型的是预算内投影；旧截图和大工具结果按策略压缩，摘要始终能追溯原证据，不能覆盖原始记录或自动升级为事实。

在请求前核算固定提示、观察、历史、图片、工具结果与预留输出的预算。模型窗口来自显式配置/已验证能力，不猜默认容量。达到输入、总用量、时间或用户配置的费用上限后，不再派发新的模型请求及依赖动作。估算必须标为估算；供应商 usage 缺失或不完整时报告未知部分，不能写零费用。

费用控制区分按显式定价计算的**硬准入额度**与**估算观察额度**。硬额度在每次请求前预留有可靠上界的输入、图片及最大输出费用，并发调用共享原子预算；最后一次请求也不能超过剩余额度。完成后按已知计量结算；usage 缺失时保留最坏情况的预算占用，不退回为零。缺少可信价格或请求成本上界时，拒绝启用硬额度并说明缺项，不能悄悄改为估算。报告分别展示计量值、估算值、未结算占用与覆盖程度，不把准入额度冒充供应商实际账单。

一份默认模型配置仍可覆盖四个角色，角色覆盖属于高级能力。角色上下文隔离不因共用供应商而消失，基础确定性用例仍可零模型运行。

### 5.4 动态页面回放、活动计划与检查点

回放记录稳定目标描述、容器/祖先关系、必要前置状态、动作回执和结果锚点。每一步根据当前观察重新唯一定位；元素 ID 不作为跨观察稳定身份。无关时钟、计数或列表插入不应必然使整条轨迹失效，但目标、作用域、遮挡、导航和结果检查不能被忽略。

严格身份复用与语义复用必须有明确策略，不能暗中放宽现有 strict 语义。保留 App、源码、策略和模型身份准入；缺少强 App 身份的平台继续明确拒绝依赖该保证的复用，不能用版本字符串冒充内容身份。冻结为显式语义用例仍是独立可用的回归方式。

语义回放遇到不唯一、作用域变化或证据不足时，停止派发或在明确选择的策略下将已完成前缀交给 Agent。不得用模糊相似度挑“最像”的控件；未知动作结果不允许重试或重新规划后再次执行同一副作用。

现有 GoalPlan 扩展为有修订事件、子目标状态、检查点和恢复位置的活动计划。planner 可调整达到目标的路径，不能修改用户冻结的成功条件；失败检查点保留，不能被后续成功抹去。阶段完成与原始目标的最终核验分别记录。上述能力继续进入 CaseExecutor 和同一报告，不新增并行图执行器。

### 5.5 完整产品旅程

Desktop、CLI、MCP 的功能入口可以适应各自交互方式，但项目合同、运行结果、活动操作、取消和恢复语义必须相同。桌面必须能完成其承诺的旅程，不把普通用户停留在只有错误文本、需要猜命令才能恢复的状态。

必验旅程：

1. 选择一个平台，按需检查工具链、权限、签名和实际能力；准备条件不把其他平台或可选功能一并强制引入。
2. 新建项目、保存、刷新、关闭再打开、修改配置，输入 DTO 保持有效。
3. 使用显式用例，或配置一个默认模型后规划/探索；用户能审查测试目标、成功条件和可能的副作用。
4. Inspector 录制后关闭会话，代码仍可复制、保存、重开和运行；自然语言探索能加入明确检查并冻结回归。
5. 多平台/多配置执行，展示活动操作、每个 target 的真实配置、阶段与最终聚合结果。
6. 遇到慢设备、模型失败、取消、桥接中断或宿主异常，能查明结果、保留证据并从明确入口恢复；恢复不重复已确认的副作用。
7. 导出结果及证据、校验导出内容，修改应用后重复运行并比较真实差异。

公开能力页面区分 available/requires setup/unsupported。unsupported 不计入成功读写或平台通过数。iOS 真机和鸿蒙的系统操作、App 内容身份、连续采集及 DOM 前提按实际能力列出。

### 5.6 模块与发行边界

runtime.ts 按现有职责拆分：计划/场景编译、证据、检查执行与裁决、CaseExecutor、RunCoordinator、报告。保持唯一执行链和稳定公开出口，优先随合同修复移动相关职责；不在尚未确认行为时先做大规模文件搬运。

生产代码需要 shell/adb 等平台能力时，通过显式端口声明、注入和能力检查获得，不再靠通用 Driver 强转。不要为消灭测试强转把所有平台工具硬塞进 Driver；测试使用符合真实合同的最小适配器和少量端到端故障复现。

Profile 的运行可选性已存在，保留并作为独立安装验收项。发行流程允许选择通用产品与业务插件；默认产品包、Go 入口注册与业务材料是否分发一起核对。内部业务域名本身不构成开源禁止，也不替代来源审查。

## 6. 开源实现如何具体吸收

以下为已定位的代码机制。已有实现可复用时，在固定来源和许可允许的范围内复用并保留声明；不满足直接复制条件时，依据公开机制在现有合同中实现。不能只保留名称或 API 外形。

| 参考实现与固定版本 | 已查源码 | Vela 吸收内容与落点 | 必须保持的边界 |
| --- | --- | --- | --- |
| [Mobilewright](https://github.com/mobile-next/mobilewright/tree/b81210f9e544c4e4e686b02f1ec1d9b52e7370ed) | `packages/test/src/fixtures.ts`、`fixture-helpers.ts`；`packages/mobilewright-core/src/locator.ts`、`webview-locator.ts` | Wright fixture/worker 生命周期、实时 Locator、native/DOM 同一测试 step、超时和报告；对应 F03/F08 与完整旅程。 | 不依赖 Playwright 私有方法；不声称兼容整个 Playwright 插件生态；不复制会跳过依赖清理的顺序 finally。 |
| [Midscene](https://github.com/web-infra-dev/midscene/tree/1c2d8f7d0ab1d45d8d60e3ec476d90c6777f8a2b) | `packages/core/src/ai-model/models/ui-tars/`、`auto-glm/` 的 planning/actions/parser/prompt/adapter；`agent/task-builder.ts`、`model-adapter/types.ts` | Product 专用 Planner/视觉协议适配；Wright grounding 和当前观察绑定；完整语法、坐标、阶段与使用量进入共同执行链。 | 不把 Finished 当 passed；不猜单位或动作；不新建视觉 Driver/runner。 |
| [e2e 当前源码](https://github.com/tester-army/e2e/tree/f1a1ac241042c089ae773213c4e4f0da34f2f3d8) | `packages/e2e/src/agent/observation-budget.ts`、`transcript-compaction.ts`、`model/adapter.ts` | 请求前输入准入、历史压缩、图片与工具结果预算；Product transport → Wright event → Report/Evaluation 完整计量，对应 F13。 | 不把字节估算当实际 token；不把摘要代替原证据；不把缺 usage 当免费。 |
| [e2e 固定审查快照](https://github.com/tester-army/e2e/tree/b7ba0097abe950b6cd3da25c45e58087fc77b668) | `packages/e2e/src/cache/relocate.ts`、`anchors.ts`、`trace.ts`；`agent/replay.ts`、`screen-update.ts`、`observation-feed.ts` | Wright 语义轨迹、作用域重定位、结果锚点和已完成前缀恢复；利用 Device 已有差异观察能力。 | 不以简单删除全树 hash 代替安全回放；不选择模糊目标；不重发未知动作。 |
| [agent-device 已审查快照](https://github.com/callstack/agent-device/tree/ff685ad80054e874d1044b2888ffa7fcfe5ae673) | `packages/managed-allocation/src/journal.ts`、`journal-action-runtime.ts`、`journal-action-persistence.ts`、`decision.ts`、`transitions.ts`、`fence.ts`；`src/platform-runtime-resource-cleanup.ts` | DeviceSession/Lease/NativeProcess 的意图、归属屏障、取消、清理和恢复；包括 Network，统一 F04/F05/F07。 | 只吸收生命周期机制；不引入云 provider；保留租约不等于已有可执行恢复路径。 |
| [ARTEMIS](https://github.com/google/artemis/tree/351ca8422f7b5b54e80a9c1ce03a222e02415b6b) | `artemis/agents/planner/planner.py`、`graph/checkpoints.py`、`agents/checker/checker.py`、`memory/transcript.py` | Wright 活动计划、计划修订、检查点账本、上下文与最终核验；Product 展示其证据链。 | 不复制校验异常时绕过校验的行为；模型不能降低预期；不解除预算。 |
| [iPhone-use 0.3.6](https://github.com/zhongerxin/iPhone-use/tree/23b8c73feb4cfdf6e95b3c25081cacbe4a4a4e41) | `server/wda_client.py`、`wda_controller.py`、`wda_setup.py`、`wda_screen.py`、`wda_text.py`、`iphone_use.py`，以及 batch/list/input/screen/setup/recovery 测试；本地 389 项单测通过。 | 吸收为三端产品合同：Device FrameSource 上的 live screen；Wright grapheme-safe 长输入与列表覆盖；Inspector 当前 Locator batch 屏障；共享 LAN Mock 的 per-client 证据隔离。 | 不引入 Python/iOS 第二引擎，不复用归属不明的长期 WDA，不把预览当证据或动作回执当 verdict；本轮未对该上游执行 iPhone 真机验收。 |

同时保留 mobile-mcp 的设备/App/MCP 使用体验及 Mobilerun 的 FastAgent、Manager/Executor、错误反馈作为产品对照。它们的机制需要按 Vela 测试裁决和副作用合同筛选，不整套搬入。两者当前核对 HEAD 分别为 `a13fba6fee9806088b3aae0ba8a9aa5e8916bbaa`、`1935ada390f4e82c93daa97bd2c58f4794fc1699`。

上游 HEAD 核对时间为 2026-10-08。agent-device 当前 HEAD 为 `e7745952282d0c502d99e5d949e5b70206184952`；表中生命周期机制来自已审查固定快照。e2e 最新变更只核对了指定关键模块，并未逐项审完最近全部提交。版本、能力或论文描述不能代替真实同条件效果比较。

本地参考源码位于 `output/foundation-review-20261006/upstream/`。部分当前 e2e 模块在本次临时调研目录取得；实施时须在引用的固定提交重新核对文件、许可与来源记录。

## 7. 实施顺序、改动范围与验收门槛

这些是有依赖的实施批次，不是多个独立版本。不得做完第一批便宣布全产品交付。

| 批次 | 范围与主要代码位置 | 完成条件 |
| --- | --- | --- |
| A：执行合同与当前误判 | `src/service.ts`、公开 Project/Run/Check 合同、`web/src/main.tsx`、Wright `runtime/verdict` 和 `authoring` | F01/F02/F03/F08/F09 关闭；三入口相同配置得出一致结果；并发配置不串用；预算外结果不通过；fixture 所有退出路径有明确结果。 |
| B：共同资源生命周期与网络 | Device `session/lease/native-process/harmony`，Wright `intelligence`，Product `network/traffic-provider/recovery`，Go patch | F04/F05/F06/F07/F11/F12 关闭；超时、取消、重复关闭、宿主异常和迟到资源都可核对；原生密码保护一致；纯采集与 Mock 的 schema 初始化一致。 |
| C：模型协议、预算与计量 | Product `model/model-transport/vision-adapter`，Wright model/observation/grounding/Agent 上下文及报告 | GPT/Claude 在 OpenAI/Anthropic 兼容格式下的多模态主链完成；其他模型可替换，专用协议按可选能力记录；输入与历史有界；F13 关闭；模型 done、query、视觉裁决来源保持区分。 |
| D：动态回放与计划闭环 | Wright `agent/locator/intelligence/runtime`，活动计划和 trace 合同 | 无关页面变化不造成不必要失效，相关变化仍严格拒绝；已完成前缀可正确继续；检查点/最终核验完整；原始成功条件不会被模型修改。 |
| E：用户旅程与当前构建交付 | Desktop/CLI/MCP、Inspector、report、setup/doctor、现有验收脚本 | F10 与界面状态闭环完成；全 F 项有关闭证据；同一源码/runtime/设备组件完成三端和安装验收；文档与结果一致。 |
| 随批次收敛：模块及平台端口 | runtime 职责拆分、ApplicationTransport 等能力端口、Profile 发行选件 | 无第二执行路径；类型与真实能力一致；公共入口/包安装验证不退化。 |

A/B 中无写入冲突的工作可并行；C 依赖预算和事件合同；D 依赖 A/B/C 的身份、动作结果与上下文规则；E 贯穿实现，并在冻结构建上统一验收。每批实际 diff 及上下游合同由主线程审查，修复发现后再复核最终状态。

### 最低验收集合

- **确认缺陷回归**：F01—F13 均有针对其真实触发路径的证据，不用复制实现逻辑的断言堆数量。
- **完整入口**：浏览器/桌面真实操作验证保存、重开、规划、录制成果留存、执行、取消、恢复和导出；CLI/MCP 校验相同合同与结果。
- **运行隔离**：同 ID 不同平台/模型/网络配置、并发修改项目、多 target、串行组及重试分别核对实际配置身份与副作用次数。
- **时间和归属**：慢观察、迟到模型结果、迟到 acquire、清理失败后重试、进程启动中断、宿主崩溃、桥接失败与响应丢失。最终要么有完整关闭证明，要么显式保留可定位的未完成资源；不能虚报 complete。
- **三端真实旅程**：统一 Demo 至少覆盖多页输入提交、动态列表重定位、native/DOM 切换，并包含故意错误期望与歧义目标。声明支持的组合逐端验收；缺少平台前提记未验收/unsupported，不混入通过分母。
- **实际业务**：对用户马上要使用的 App 和成功条件冻结一组代表性旅程，在同一构建上重复运行；报告每次结果、误通过、误失败、无法判定、取消/恢复和资源状态。Demo 不能替代该项。
- **通用多模态模型**：使用用户授权的 RainingDog GPT 和 CC Switch B 的 Claude 接口，完成当前三端支持范围内的正反旅程，核对图片输入、规划/动作、独立复核与报告。可选专用模型的 fixture 不冒充效果验证；未选择专用模型不影响基础验收。
- **长任务与费用**：30—40 次决策、大树和大工具结果下输入保持预算内；缺失/部分 usage 不显示零费用；缺价格/成本上界时硬额度拒绝准入；并发预留不重复消费余额，最后一次超额请求在 HTTP 派发前拒绝；分别报告实际、估算、未结算占用、缺失比例和停止原因。
- **动态回放**：时钟变化、列表插入、布局移动可安全继续；同名目标、容器改变、遮挡、导航改变必须零错误派发；未知结果后零重复副作用。报告命中率和节省的实际模型调用，不只演示一次成功。
- **干净消费者**：当前 tgz/桌面候选包在源码仓库之外启动；Core 在 Bilibili 包不存在时仍完成通用运行；所需原生构建入口和许可材料可定位，包内不含个人签名私钥。

真实模型的成功率、时延和费用阈值应在测试前按所选任务、模型和平台登记；不事后修改预期或排除失败样本。当前没有足够依据制定“任意 App 全通过”或全面优于竞品的承诺。

硬件验收先形成使用者能重复执行的固定流程，再接入合适的自托管回归任务。定时流水线不能替代本次真实旅程验收；实施阶段的代理与证书配置按用户授权执行，不由本文自行扩大授权。

## 8. 本地使用、源码公开与正式发行分别判断

| 目标 | 当前状态 | 所需闭环 |
| --- | --- | --- |
| 使用者本地使用 | 最终代码 358/358、可用 iOS 模拟器旅程、CLI/MCP、仓库外消费和两种 Desktop 候选已有实际通过证据；三真机关键 GPT 验收已通过；完整物理 UI 与当前代理／CMP Search 复验仍有明确限制 | 当前结果及阻塞见开头收尾状态；当前 Core Desktop 的[完整 GUI 旅程](../output/release-1.0.1/desktop/full-gui-ecrQ6R/acceptance.json)已补验通过。先前三真机和业务成功记录不代替最终版本证明。 |
| 本地交付验收 | 最终代码与上下游主线程复核、仓库外消费者、本地提交和三真机所选 GPT 正反例已完成；全范围交付验收尚未关闭 | 持有人最新要求仅 GPT 与有限关键烟测；Claude 矩阵和额外设备矩阵未执行、不计为通过。持久代理已升级，三端真实流量已确认；当前剩余为物理 UI 稳定定位／即时读回、Android 网络窗口完整性、iPhone 原生观察、同版本三端共享 Mock／CMP Search 整轮，以及当前聊天连接刷新。 |
| 公开源码 | 当前 NOTICE 与 Helper 来源说明已统一；特定公开发行仍需核对 | 当前源码、私有 Git 历史、业务材料与第三方许可分别确认；说明一致不等于全部分发权利已获确认。 |
| 正式二进制分发 | 未取得正式发行就绪证明 | 初审未具备 Developer ID、公证和 Android 发行签名配置的完整证明；本轮候选包通过不替代正式发行签名/公证验证，也不是本地 UI 测试的先决条件。 |

本轮最终许可门禁检查通过：598 个锁定依赖条目、14 个明确版本例外、2 个未安装且不适用于本机的 optional 条目跳过、8 个固定来源文件哈希通过。它证明项目许可策略的元数据检查通过，不证明全部来源权利或实际分发义务已经满足。

最终构建、消费者与复核结果见开头的当前证据表及[提交回执](../output/release-1.0.1/commit.json)。这些已完成项不再列为在途工作；最新三真机、真实业务和模型验收仍按第 9 节的完整完成条件执行。

当前来源说明见 [根 NOTICE](../NOTICE)、[Helper PROVENANCE](../android-helper/PROVENANCE.md)、[Device NOTICE](../packages/device/NOTICE)。其中 revision 36 记录的是完整替换早期服务与值归一实现的历史节点；本次当前采集器为 **revision 37**，字段容量适配见[采集器来源说明](../agents/android/PROVENANCE.md)。ARTEMIS/WDA 保留来源和私有历史权利边界继续适用；初审表述冲突保留在第 2、4 节，不作为当前未修事实。

当前 Appium remote debugger 包版本为 17.5.8，安装包 repository 指向 `appium/appium-ios` 的 `packages/remote-debugger`。npm 名称保留 `appium-remote-debugger` 不等于继续使用已迁出的独立仓库开发分支。

## 9. 交付完成定义

只有同时满足以下条件，才能把本文件中的结论改为“当前范围可稳定交付”：

1. F01—F13 和产品入口完整性事项关闭，引用实际最终 diff 与验证结果。
2. OpenAI/Anthropic 兼容的 GPT/Claude 多模态主链、输入/历史预算、真实计量、动态回放、计划/checkpoint 完成其承诺范围的实现及验证；专用 GUI 模型作为可选扩展单独记录。
3. CLI/MCP/Desktop 所承诺的用户旅程可独立完成；失败可诊断、取消有结果、恢复不重复副作用，录制和报告成果可保存。
4. 同一源码、runtime、原生组件和目标 App 构建完成三端及代表性业务验收；失败、补跑、未支持和未验证项全部保留。
5. 当前安装产物通过仓库外消费验证；公开分发另满足其来源、许可、签名和公证条件。
6. 完成基于最终交付状态的主线程复核。通过测试、代理自评或拆分文件都不能替代它。

当前没有全面领先开源项目的同条件证据。完成上述工作后，首先承诺并交付 Vela 的本地三端智能测试体系，再用相同任务、App、设备、模型预算和成功判定比较效果。云设备始终排除本轮。

本文开头记录当前 1.0.1 进行中状态，第 0 节保留先前版本的原始验收；初审和批准方案也继续保留。最终结论只按最终版本的实际证据更新，不能把历史成功或分次补验改写成所有平台、模型、App 或竞品的无条件全量证明。
