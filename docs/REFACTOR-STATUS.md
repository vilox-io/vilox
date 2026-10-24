# Vilox 重构进度与续接清单

最后更新：2026-10-24T18:33:14.241883+00:00

## 当前结论

本轮五设备完整矩阵、设备名称/报告显示整改、构建签名及实际换包已完成。不能宣称整个产品已经达到极致性能或全部重构收尾：鸿蒙真机输入和端到端耗时仍有明显优化空间；OCR曾出现一次尚未定位根因的超时。真实AI模型闭环和iOS真机按用户要求后置。

当前主线程单独执行，无活动子代理/Opus。分支main，提交前HEAD 10c23dac7f1f9a41fa3588143b15015d4d48fd0a。用户已授权将全部本地代码、测试和文档统一提交，包含原有8个暂存文件；实际提交SHA以git log为准，本次不推送远程。

## 当前产品和执行边界

- Engine拥有设备会话、用例调度、网络/Mock、证据和报告。执行器只处理当前原生调用、读取、停止及资源收尾，不持久保存逐动作账本、不理解case。
- 普通重连关闭旧执行源并重建本项目会话，不要求手机重启。未知动作不重放；具备重置前置条件时，可重试完整attempt。
- 保留原Vilox Demo（dev.vilox.demo）。Mac/Web/CLI/MCP、独立App管理及独立抓包/Mock仍在产品内；无新旧协议双实现、整机boot恢复或隐式旧状态迁移。
- 产品0.0.2，Android/Harmony code2，原生协议2.0.0。HTTPS CA、平台签名和系统调试信任保留；无产品Keychain凭证、加密存储或脱敏链。
- 用户已改用vivo并停止ANA排查，不再对ANA发指令，也不能将ANA结果算成vivo结果。

## 五设备完整运行：已通过

工作区workspace_18c1934ce6ec70f8a56dc770e64c5862，名称「Vilox 五设备并发验收 0.0.2」，根fixtures/cases。
完整定义8afac5d601a1d140b7e60436ed666bf052fb4e58d4cef2fb8abb760d12565fbf。
run_3c682e17bc202647b66dc9c805b1e450，kind=draft，已封存pass。是实际原生运行，不是冻结回归库发布或AI生成闭环验收。

| 编号末尾 | 实际目标 | 适用通过 | 平台跳过 |
| --- | --- | --- | --- |
| 22fc09a2 | vivo X80/V2183A真机，10AC5710QH0014Q | 22/22 | 2 |
| 15b825d4 | Android模拟器emulator-5584 | 22/22 | 2 |
| cba2137f | iOS27模拟器56F741E8-4DEB-4AD1-B49F-6B32303CDC28 | 22/22 | 2 |
| 1255354b | 原鸿蒙模拟器127.0.0.1:13585，API23 | 22/22 | 2 |
| fb241c6c | 鸿蒙ALN-AL80真机23EGK24515000121，API26 | 22/22 | 2 |

原始24条注册用例覆盖native15、Hybrid3、首页4、搜索2；110个唯一test/device组合全部通过，无重试，另10项明确跳过。675条原生输入、53条run资源及733条attempt资源；本轮run/attempt资源全部closed，报告无缺失证据。

封存payload与清单核对通过，最终换包后仍逐字节相同。报告保留运行当时的设备快照，不以当前别名回写历史；设备页与以后运行使用已配置的五个可读别名。

收据统一位于.checks/device-execution-final-20261024/observe-repair：final-five-report.json、final-five-summary.json、summary-report-retention.json。

## 已实际安装的最终包

源码db109d0d9c3cfc83f630ca0bd23bf3a6dbf34b531a45c7fef705529963653911。

- Mac：/Users/aeatho/Applications/Vilox Studio.app，0.0.2，现有Apple开发证书签名，旧包备份保留。
- CLI：/Users/aeatho/bin/vilox；插件源：/Users/aeatho/plugins/vilox，同源0.0.2。当前Codex会话缓存未刷新，不宣称本会话MCP进程已换好；新包的独立MCP握手/工具目录校验通过。
- Engine：runtime_434159bb36262c454d37c29c8d691976，PID54849，仍使用~/Library/Application Support/dev.vilox.studio。由新版Mac自动启动，无需手动start。
- Web：http://127.0.0.1:58888；首页及入口JS与当前安装物逐字节一致。
- LiveRun/报告/原生时间线共用设备标签函数，优先别名/型号，无名称时显示平台、已知类型和短编号。表头title保留完整ID。
- 报告675条原生记录默认折叠，矩阵直接可见；实际CUA界面和截图已确认。原始记录没有删除，展开可查看。

五设备通过时的安装物为557c9cc5…；到最终源码只变化3个UI文件与架构文档，Engine/三端执行器源码未变，没有为显示改动重复安装手机。source delta收据：final-native-engine-unchanged.json、final-report-summary-source-delta.json。

插件构建与Studio构建均同源稳定，收据分别为candidate-002-report-summary/build-receipt.json、candidate-002-report-summary-studio/build-receipt.json；DMG位于dist/Vilox-0.0.2-macos-arm64-candidate.dmg。是本地开发签名，不是Developer ID公证发行。

## 本轮底层整改及检查

1. 三端hello遗漏observe能力已补齐；Android/Harmony回归、三端构建、五设备实际接入和完整运行通过。
2. Android进程表按首列PID及剩余完整NAME解析，支持有空格的内核线程名，精确进程归属不变。
3. Android采集预算耗尽归为既有capture_changed，不延长预算、不重放输入。
4. 目标/窗口变化且SDK尚未输入时，原生明确rejected_before_effect/NATIVE_TARGET_CHANGED；Engine只对该事实在原动作预算内重新定位。新capture/子请求ID保留拒绝历史，SDK失败、未知或会话变化不重发。原后台切回失败项复测通过。
5. 纯UI用例即使选择网络会话，也不再创建本轮代理端点。网络义务或显式network.scope才激活；独立手工网络会话保留。五设备全量已实际覆盖。
6. 设备页五台目标已在无hold/activeInput后通过正式device.alias配置可读别名。报告时间线默认折叠，旧ACK文案去除。

首轮冻结全仓检查.checks/verification/run-mvejvtuc/results.json：源码f751f2d1…未变化，除Orchestrator一项实际Apple Vision集成30秒超时外，其余检查及Go包通过。原失败收据保留，不改成绿色。

原配置独立OCR复测2.460秒通过，Orchestrator整包race复验210.207秒通过；未修改识别模型/质量/配置/超时，超时根因仍未确认。随后仅改报告折叠UI和文档，最终UI构建及367项测试通过；Go二进制构建签名、本机UDS端到端和并发取消检查通过；contracts/layout、requirements81条映射和生成检查通过。Worker151、打包69、Rust及原生会话/读取生命周期检查已有本轮通过收据。不能把这些复验写成首轮全仓一次通过。

父线程已复核会话/重连/完整attempt恢复、Android未生效拒绝重定位、按需网络激活及显示链；审查范围/实际证据见parent-final-review.json。未声称所有仓库历史行都经过一次完整人工审阅。

## 实际性能与后续工作

334个活动ps样本：Engine CPU峰值59.7%，RSS峰值139.94MiB。这是OS滚动采样，不是正式吞吐或长稳压测，不与此前截图直接换算提速倍数。

端到端用例中位：vivo20.19秒、Android模拟器18.09秒、iOS模拟器25.81秒、Harmony模拟器25.98秒、Harmony真机50.46秒。树采集中位分别0.359/0.109/0.766/0.401/1.595秒；Harmony真机原生文本输入中位8.458秒。数据见five-final-engine-performance.jsonl及final-five-latency-breakdown.json。

剩余事项：

- 根据已录时间拆分定位Harmony输入/采集及整体用例耗时，完成受控压测；不能称极致性能已达标。
- 查明OCR那次间歇性超时；独立和整包复验通过不等于已找到并修复根因。
- 前次网络准备失败没有保存完整stage/cause，诊断保留仍需完善；不补造旧原因。
- 真实AI模型闭环、iOS真机由用户明确后置；iOS15/16、所有手机gRPC协议场景以及API22/23真机并未由本轮矩阵验收。
- 当前旧ANA的net_6ff50582ef500998dde6575c762035e4和route_44f872d7075902d531ed28e96b52fbed:route仅保留未决描述。用户已停止ANA排查，不能假称删除或结算。本轮Engine两次正式drain均正常退出，没有手机重启/强杀。

旧v1状态完整归档在~/Library/Application Support/dev.vilox.studio.before-v2-20261024T151954Z，无旧DB兼容或改库解锁。上游当前跟踪137仓库引用/135公共项目；历史79条inventory是2026-10-18快照。shell宿主仅调研/自写只读探针且exit137，未采用，生产仍单一instrumentation路径。

本次全部本地变更的提交已有用户明确授权，不推送远程。后续新Git交付、恢复子代理或Opus、删除旧记录和改库解锁仍须遵守用户授权范围。后续以本文件与.checks/device-execution-final-20261024/progress.json续接。
