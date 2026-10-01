# Simulator and desktop reacceptance — 2026-09-29

Current Codex GPT implemented and reviewed this continuation directly. No Pi or new subagent execution, physical-device operations, Git delivery, or installed-app replacement. The full Vela product goal remains incomplete.

## Repairs and final source review

- Workbench CLI reuses a compatible authenticated local service. Only connection refusal permits starting a local service; uncertain reset/timeout/auth/version failures remain explicit. Process tests cover refused stale endpoints, no duplicate service after an uncertain response, and release of the workspace owner. This behavior follows mobilecli's owned daemon/lifecycle principle without adopting arbitrary caller action deadlines or mutation retries.
- Independent visual review now receives the selected frozen checkpoint as its entire acceptance scope, including operator, phase and step index. Whole-case `design.dataGoal` is excluded: it can describe future screens and native editability, which are not additional visual requirements at an earlier checkpoint. Frozen fixture facts and observed history remain evidence, not acceptance criteria. The regression captures the actual spawned reviewer's stdin and rejects leakage of later case requirements.
- Session cancellation now propagates an AbortSignal through Service to both host and API visual reviewers. The host reviewer owns its process group, requests TERM, escalates to KILL after four seconds, and waits for process/pipe close before returning. A parent's exit also terminates descendants that retain output pipes. Busy session/lease release follows that confirmation. The process fixtures exercise cancellation, timeout and a descendant that ignores TERM; an independent session test proves a contender cannot acquire the device before review settles. Windows process-tree termination and an operating-system process that cannot be killed are not established by these POSIX fixtures.
- The natural-task harness observes the work while the public CLI remains running, then verifies the terminal CLI result and exit code. It does not impose its former 30-second submission deadline on a command that waits for execution. It records the simulator identity/memory and checks live and archived images decode.

Parent review inspected final affected source and diffs, the CLI handshake and server ownership path, visual prompt/evidence construction, Service → HostSessions → reviewer cancellation, and release/finalization behavior. All new changes were reviewed after the last repair. Source hashes and compiled/package byte comparisons are in `work/vela-enterprise-goal/current-final-20260929/` beside the repository. Earlier dirty work was preserved.

Pinned source comparisons used mobilecli `03be42d41fb8173203498222f24325073fcdf04a` client/daemon protocol, mobilewright `0b59dc25a466ba8539e54be8b9478f1d6ab734e4` locator/poll, Midscene `1ccfa1277914d2d90217e6f4bc8c409278b067bd` aiAssert, and agent-device `16e07572ab28227563fd76ab062cb375c4b7e1db` session-test-runtime cleanup. Scoped assertions, explicit bounded target waits and owned-resource cleanup were retained; first-match ambiguity, accepting unstable targets at timeout, and equating empty missing values with proven empty state were not accepted. This is review of specific pinned paths, not complete upstream coverage or comparative performance acceptance.

## Runtime evidence

All paths below are relative to `work/vela-enterprise-goal/` beside the repository.

| Acceptance | Evidence and result | Limit |
| --- | --- | --- |
| Three-platform public CLI concurrency | `platform-concurrency/run-1790729327133/report.json`: Android, iOS and Harmony simultaneous five-snapshot lanes; Unicode input/empty clearing with fresh readback, competing-client rejection and ownership handoff all passed. Both daemons stopped; cleanupErrors empty | Demo applications; no Bilibili business acceptance or upstream timing comparison |
| Bilibili automatic task | `natural-task/run-1790729460649/report.json`: real CLI analysis, planning, simulator execution, live frontend and terminal reporting passed; one case, all three frozen native checks passed; total 247289ms; CLI exit 0; no page errors; cleanup complete | Not a visual-review trial: checks are input visible, native editable and returned For You text. One initial READ_TIMEOUT recovered by observation; one invalid batch parameter was rejected before dispatch. About four minutes is not efficiency acceptance |
| Real independent visual checkpoint | `visual-checkpoint/run-1790729999802/report.json`: the exact retained `home-search-entry` check from the failed case, with whole-case future goals still frozen, passed on a fresh Bilibili home screenshot; 25441ms including setup/cleanup | Only this checkpoint was executed. Later case checks remain blocked and the enclosing session is cancelled/blocked, correctly; this is not another passed whole case |
| Current packaged desktop environments | `desktop-platform-workspace/run-20260929-parent-final/report.json`: actual rebuilt Electron app switched Android/iOS/Harmony workspaces, discovered connected simulators, honestly blocked missing iOS/Harmony Bilibili applications, zero page errors, closed cleanly | Does not prove Bilibili execution on those two platforms |

The first natural-task attempt at `natural-task/run-1790728761410/` remains failed/blocked. Its visual reviewer added a later editable-input requirement at the home checkpoint; it was not erased or relabeled. Android exit-info also recorded LOW_MEMORY for the helper on the default 2GB emulator. The owned AndroidWorldAvd was restarted with a 6144MB launch override, preserving disk data and AVD configuration; observed MemTotal was 6057228 KiB. That evidence does not classify every tree timeout as low memory.

External CLI wall timings in the concurrent Demo trial include CLI startup and IPC: Android snapshot median 144ms/max153ms; iOS402/max452ms; Harmony811/max959ms. Unicode/clear commands were Android187/181ms, iOS2666/1764ms, Harmony6900/4970ms. Five samples are insufficient for broad tail-latency or endurance claims.

## Final checks and artifact

- TypeScript and web checks passed.
- Full current Node suite: **527 total / 524 passed / 0 failed / 3 environment-dependent skips**. Separately configured context/proxy follow-up: **12 passed / 0 skipped**, including those three checks. These are separate runs, not a single zero-skip full run.
- Go suite passed using cached results. It is not a new production or device proof.
- Visual cancellation/session targeted suite: **21/21 passed**; it uses controlled process and driver fixtures.
- `npm run package:mac` rebuilt `release/desktop/mac-arm64/Vela.app`; current native allowlist contains 242 files plus inventory. Android helper and simulator WDA are staged; retired iOS helper and experimental Harmony HAP are excluded.
- Current package acceptance **7/7** and isolated native staging **12/12** passed. All 10 public Device/Wright exports imported from the archive; local packaged Go worker health and shutdown passed. The packaged visual-review, sessions, service and workbench-cli modules match local compiled bytes.
- Harness syntax and `git diff --check` passed. Logs retained in `current-final-20260929/`.

The directory artifact is unsigned and not notarized. Build emitted Vite chunk-size and missing-author warnings. Full Bilibili advertising Mock/network/exposure autonomy, iOS/Harmony Bilibili simulator applications and cases, broad WebView/overlay/endurance, same-condition upstream benchmarks, crash recovery and the remaining acceptance ledger gates are still outstanding. No enterprise-complete or 10/10 claim is supported.


## Harmony input final repair and measurements

Official UiTest source was inspected at OpenHarmony `testfwk_arkxtest` revision `a9a8b4700b0b79ee0057f36de6e351d7e647a656`: [input/ui_input.cpp](https://github.com/openharmony/testfwk_arkxtest/blob/a9a8b4700b0b79ee0057f36de6e351d7e647a656/uitest/input/ui_input.cpp), [core/ui_driver.cpp](https://github.com/openharmony/testfwk_arkxtest/blob/a9a8b4700b0b79ee0057f36de6e351d7e647a656/uitest/core/ui_driver.cpp), and [release history](https://github.com/openharmony/testfwk_arkxtest/blob/a9a8b4700b0b79ee0057f36de6e351d7e647a656/README_zh.md). Coordinate `inputText` performs another click and a fixed 500ms wait; `text` writes into the current focus. The official release history introduces focus-only text in 5.1.1.1. The simulator reports UiTest6.0.2.3 and advertises both commands.

`HarmonyCliControl` now skips Ctrl+A/Delete and their second verification dump only when a current uniquely focused, correctly located native field explicitly reports an empty string. It uses focus-only text on supported versions. Older documented versions choose coordinate input before any mutation; a failed command is never retried by changing commands. Unknown/malformed versions are rejected before clicking/clearing. Identity, focus, bounds, value stability and final exact readback remain required.

`Element.textAvailable` preserves unavailable native values independently of their display string. Harmony fill/append cannot treat missing native text as an empty value; missing final text cannot prove a clear. The model receives the availability fact, and a text requirement that cannot be decided from readable values remains inconclusive. No normal timeout or identity guard was weakened.

Parent review found and repaired a further dispatch-classification bug: a focus click or clear had already been sent, but later guard failures used ActionRejectedError and could be archived as dispatched:false. Post-focus guard failures now retain ordinary uncertain-action errors, trigger HostSessions recovery and prohibit repeated mutation. An integrated control→driver→session fixture verifies action_error/dispatched:unknown and no second input. Final Harmony/model-view targeted suite:20/20 passed. The full final source suite is the527/524/3 run above; earlier526/523/3 is superseded.

Final public CLI proof: `harmony-input/run-1790731582603/report.json` passed all7 native field/echo/submission checkpoints and released session/daemon. Every required native text value is asserted available. Public command wall times were4777ms Unicode fill,6411ms replacement,5457ms clear; they include runtime waits, pre/post observations and CLI/IPC. The complete final command list took approximately the time recorded in that report; no overall-task speedup is claimed from one trial.

Final interleaved ABBA driver comparison: `harmony-input-comparison/run-1790731700286/report.json`. Each mode has two samples for each initial condition, using the same device/fixture, separate verified resets, fresh target read and exact independent value+echo checks. Timing excludes resets, CLI/model/startup and the following independent verification. Empty field: original control5112/5360ms, current control3498/3535ms; replacement: original5257/5295ms, current4542/4613ms. Empty-field dispatch removes two key commands and one full dump; replacement removes the second coordinate click. These eight trials establish a bounded Demo improvement, not P95/endurance, Bilibili, or upstream superiority. The original comparison report `run-1790730896160` is retained; its operation trace also included the following independent verification capture, explained in trace-analysis.json. The final harness copies the operation list before verification.

Final code/build/package evidence for this increment is in `current-final-20260929-harmony/`, including hashes and exact packaged bytes for Harmony, model-view and oracles as well as the earlier CLI/session/reviewer modules. Current desktop was rebuilt again after the final uncertainty repair. The previous current-final-20260929 evidence directory remains historical; no earlier failure or source evidence was overwritten. Standard packaging still exposes one official Harmony Driver and excludes the experimental HAP path.


## TLS诊断与结果consumer最终复核（2026-09-29）

最新细节见 [TLS诊断验收](TLS-DIAGNOSTICS-ACCEPTANCE-20260929.md)。532/532完整配置Node套件零跳过通过、HostRunner进程夹具13项通过；最初的空闲夹具启动期限失败已保存。最新Mac包7项检查通过，8个后端模块、全部98个网页产物和Go程序逐字节匹配；包内真实历史回读四阶段及三个显式模拟器的工作台检查通过，页面异常为0、正常关闭。TLS检查结果独立保存/展示诊断，不会发送虚假的HTTP请求读取。

Android真实Bilibili抓包仍未解码业务响应，正确保留前置未建立结论，未安装CA；证书授权、iOS/Harmony Bilibili模拟器应用及完整广告自主链路等门槛仍未完成，不能视为完整企业级验收通过。


## 最新WebView与握手边界补充

最终完整配置Node539/539、零失败零跳过；Android Demo实际DOM10项及超时后同文档会话接管通过，cleanupErrors为空。最终Mac包8项、9compiled模块+98网页文件+Go字节对应、包内历史4阶段及3平台环境通过。父级直接复核实际最终源代码和报告；完整目标仍未完成。详细事实与限制以[WebView验收](WEBVIEW-GUARDS-ACCEPTANCE-20260929.md)和[TLS最新增量](TLS-DIAGNOSTICS-ACCEPTANCE-20260929.md)为准。


## 最新共享WebView接口与分发验收

最终共享SDK/CLI/MCP的list/inspect/click/fill接入同一DeviceRuntime/Driver；父级最终源码复核发现的目标前置失败分类与inventory范围问题已修复。548/548完整配置Node零跳过、25项相关检查、源码实际Android14项与原HostSessions10项/实际延迟回调恢复通过。Mac包8项通过，8后端+44device JavaScript+98web+Go字节对应；独立3tgz消费者352文件对应、strict类型通过、安装后的SDK/CLI/MCP实际Android14项通过。当前包内历史4阶段和3平台环境通过，未签名/部署。细节与失败记录见[WEBVIEW-PARITY-ACCEPTANCE-20260929.md](WEBVIEW-PARITY-ACCEPTANCE-20260929.md)，该文档更新了此前SDK/CLI缺失状态；此前报告保留为历史证据。完整目标仍未完成；CA授权、iOS/Harmony Bilibili应用和真实广告自主链路仍未通过。桌面人用DOM面板、长期压力等独立门槛继续推进。


## 最新桌面WebView人用面板验收

同一手动会话的页面列表、明确target、DOM读取、click/fill、空值、Shadow/iframe和受控恢复现已接入桌面侧栏；HTTP仅对真实ActionRejectedError标记派发前拒绝，其他不确定失败阻断修改。父级复核后修正重新读取失败保留旧节点的问题，最终源码与真实Mac包各11阶段通过，549/549完整配置Node零跳过。Mac包8检查、9后端+44device JS+98web+Go逐字节匹配；3平台明确禁用iOS/Harmony WebView且无相应操作，包内历史4阶段再次通过。所有会话/服务/测试准备daemon清理与路由恢复已核对。

详细证据与范围以[DESKTOP-WEBVIEW-ACCEPTANCE-20260929.md](DESKTOP-WEBVIEW-ACCEPTANCE-20260929.md)为准。UI使用隔离readonly展示夹具关联真实Demo会话，产品work.create仍正确拒绝Demo；不得把它当Bilibili产品准入/广告业务验收。完整目标仍未完成；指定CA授权与iOS/Harmony Bilibili应用未收到，文件/日志API、长期压力、崩溃与共享资源、同条件上游比较等总清单继续保留。


## 最新进程崩溃与转发恢复验收（2026-09-30）

以 [进程崩溃与转发验收](DEVICE-CRASH-ACCEPTANCE-20260930.md) 为最新证据。AndroidDriver 的 helper/CDP 转发增加持久化 owner/分配状态与精确三元组清理；真实崩溃复现的6条泄漏已修复，未知分配明确阻断，原生/旧系统/WebView路径不吞掉所有权错误。父级复核发现的问题已修复并重新检查最终状态。当前主机完整配置 Node558/558 零跳过；源码和独立安装后各4个进程故障边界通过，安装后的SDK/CLI/MCP14项与实际Mac包WebView11阶段通过，Mac包8检查通过。9相关后端+45设备JS+98网页+Go逐字节对应，3tgz全部360安装文件与来源对应，未发布/部署。

原菜单目标偶发拒绝、未知分配一键恢复、原生命令子进程/断电/其他平台崩溃、长期压力和同条件上游比较仍未通过。原生菜单失败、分配错误曾被隐藏为超时、构建与子进程并行干扰及所有原始报告均保留，不当作产品通过。真实Bilibili完整广告自主链、指定CA授权、iOS/Harmony模拟器Bilibili应用与文件/日志API等完整门槛不因此通过；完整目标ACTIVE。
