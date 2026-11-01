# 历史研究摘录：vilox-v2-goal-20261031

本文件保留原日期的源码观察、实测或来源。原提案的“采用/推荐”只表示当时研究判断，不是当前实施义务。现行方向只见 [产品方案](../../../PRODUCT-PLAN.md) 与 [落实清单](../../../IMPLEMENTATION-MATRIX.md)。未重跑这些历史实验。

原文 SHA-256：57572000c5454218dfaac6188d08fae9337f5766a00a03d8e149b0747f203a5b。

## 完成内容

- 以唯一 TypeScript 作者源连接草稿、录制、模型计划、探索、SDK 收集、冻结和执行，删除旧 Flow runtime 与第二套解释器。模型输出结构化数据，由编译器生成实际 SDK 调用。
- Locator→三端 Act 在执行器内完成定位、等待、操作、校验及采集；显式 App 与平台真实能力贯穿整条链路。
- unknown 只查询原 session/action，不重放；完整原输入哈希绑定独立对账证明，持久化包含 device/input/owner/generation CAS。截图和完整差异进入正式 Evidence，SQL/事件保留 metadata 与引用。
- attempt 作用域动态 Mock、请求断言、capture、取消和清理走真实代理流量；报告与 ZIP 保留不可变规则快照及实际应用顺序。
- 独立 B 站 CLI decoder 连接所属流量/完整证据、子进程结果 Schema 和 Studio 显式选择。通用底座不嵌入业务实现。
- CLI/MCP 正式执行入口、权限过滤、资源生命周期，以及离线 Trace/对账证明/证据保留接通。
- Studio 工作台连接真实 run.start，补齐状态隔离、迟到响应、取消、离线报告和生成类型边界；未描述的结果保持 unknown。
- Lab 包含多类真实组件、媒体与闪屏。通用服务路由与代理共享原子端口所有权；准备器按 route→collect→freeze→run→sealed→close 执行，未结算取消和未知启动保留路由。

详细实现与边界见仓库 `docs/V2-PROGRESS.md` 第 8 节。


## 验证结果

| 项目 | 结果 |
|---|---|
| Go race | 首轮覆盖 39 包，33 通过、3 失败、3 无测试；修复后 contracts/authority/netplane/orchestrator 四个整包复验全部通过。汇总 36 通过、3 无测试、0 失败 |
| Go 构建与静态检查 | build、vet、模块 tidy/verify、生成合同、布局与需求链接检查通过 |
| Worker | 严格 TS、规范构建、161/161；真实 Worker 资格及原文保真链通过 |
| Studio | 严格 TS、生产构建、393/393；9 项真实 React/Chromium，截图已父审 |
| Lab | Unix HTTP 生命周期 22 项、实际收集 35 用例、本地后端及协议检查通过 |
| 打包/Rust | 打包 75 项、来源清单后续 6 项、Rust 44 项通过 |
| Android | 233 项原生测试与 APK 构建通过 |
| iOS | Act 98、corpus 18、TCP 285；模拟器及 generic device 构建通过 |
| Harmony | 288 项及两类 HAP 构建通过 |

主线程逐项核对三端来源文件、Schema、内嵌 source identity 与产物 SHA。iOS physical 和 Harmony 产物没有正式发行签名；构建成功不代表已安装或已在设备运行。

首轮失败包括旧合同/列表/探索夹具和网络 checkpoint 竞态；修复使用实际 Act、真实 Worker 和不可变 Exchange Evidence，没有放宽生产断言。首轮失败日志与修复后日志均保留。


## 可核查收据

- `vilox/.checks/v2-current-goal/results.json`：最终范围、父审、检查结果与 Go 包覆盖。
- `vilox/.checks/v2-current-goal/log-manifest.json`：日志 SHA-256 清单；原始日志在同目录 `logs/`。
- `vilox/.checks/v2-current-goal-parent-native-proof.json`：三端当前来源与构建产物证明。
- 修复后整包测试期间，1697 个来源文件保持哈希 `4b7ec68b06a233fd55e22c8775fd753901c4e0ddb61fd476e7072109cc36f90e`；测试结束后只更新进度文档，最终来源哈希为 `8f0b32a88991eb9f2ec789dd175b05f16d5ed5c306a5f21b5625b6f3889a1829`。最终 `git diff --check` 通过。
