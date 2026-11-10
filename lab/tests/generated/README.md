# AI 生成 Lab 用例

这九条作者来自既有 AI 规划或真实探索草稿，独立于常规 Lab suite 的手写作者；没有用常规 suite 的通过代替这些生成源的验收。各文件顶部及 `generated-case-origin` 附件保留原 caseId、revision 和原 source SHA。标题仅增加来源与短 caseId 前缀，后面完整保留原标题，方便九条合并到同一正式定义。

| 文件 | 原 caseId | 修订 | 含义 |
|---|---|---|---|
| `explore-dialog.vilox.ts` | `case_a60d7831bdae7233baeabdaa012186c5` | 1 | 探索：打开并确认 Dialog |
| `explore-nickname-ios.vilox.ts` | `case_d73842422fd1fbdc0e425486b74ac594` | 1 | 探索：Nickname→Dialog→Sheet，原两个最终检查 |
| `explore-nickname-r12.vilox.ts` | `case_d7747334972d2f1263a926bbfe4c868f` | 2 | 探索 R12：Nickname 中途回显、Dialog、Sheet |
| `explore-nickname-r5.vilox.ts` | `case_6403e8e3d5639ad17536b6cae64c8004` | 2 | 探索 R5：Nickname 中途回显、Dialog、Sheet |
| `explore-shop-r16.vilox.ts` | `case_9fadf4720c431210c8232ba25c79b366` | 1 | 探索 R16：登录→商城→两件加购→订单 |
| `explore-shop-r40.vilox.ts` | `case_1d156403763bc83105120878d3080300` | 3 | 探索 R40：登录→商城→两件加购→订单 |
| `plan-dialog-confirm.vilox.ts` | `case_adc6826486cdbbb05b1a554ed5fb9081` | 1 | 规划：处理业务确认弹窗后继续 |
| `plan-open-login.vilox.ts` | `case_241e0bb7e3c518f1a984e7e3cbc9ac58` | 1 | 规划：进入 Login & Forms 并核对标题 |
| `plan-unicode-nickname.vilox.ts` | `case_d5264039f08639f720ed80c84463bc82` | 2 | 规划：Unicode Nickname 输入、回显及长度 |

从当前 `lab/tests` 工作区一次收集以上九个 `generated/*.vilox.ts` 入口，复用当前有效的 `labPreparation`。含商城的组合定义使用明确的 HTTP 抓包环境，不传 `tlsFixture`；独立 UI/TLS 验收仍可使用原有严格 fixture TLS 配置。SDK hooks 按作者文件隔离，九个标题互不重复；不需要分别创建九个定义。

最终验收必须实际运行 Android、iOS、Harmony 三个模拟器的 27 格，保留真实 UI 证据及原必需检查。两条商城各自的四项检查完整保留：`goal-check-1`（精确订单 UI）、`loginTraffic`（登录请求）、`productsMock`（原产品 Mock 命中）、`backendOrders`（唯一 O-0001、p03 两件、2380 分）。两条保留 `open(..., network: true)`，使用当前按 run 隔离的 fixture 和 `/qa/orders?run=`，不使用全局 reset。

本轮已实际收集、冻结并完成三模拟器并行运行：`run_6783012975920a2b88155bba96568f0d`，Android、iOS、Harmony 各 9/9，共 27/27 通过，原必需检查 69/69 通过，零重试。父线程已读取并核对 153 份证据的 SHA-256；282 条原生输入全部结算，234 项用例资源全部关闭。

原失败运行 `run_09d66ccb239fe188500649ffd64ead4b` 保留为 25 通过、2 未定。修复 Android 弹层入场时过早拒绝及跨设备进度导致的 Mock 清理冲突后，另开上述运行，没有覆盖原记录。完整结果见 [本地封存报告与父审索引](../../../.checks/visible-workspace-rerun-20261110/ai-generated-r8/README.md)；这些结果仅覆盖本目录九条生成源。
