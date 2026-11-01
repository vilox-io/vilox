# 历史研究摘录：vilox-v2-implementation-20261031

本文件保留原日期的源码观察、实测或来源。原提案的“采用/推荐”只表示当时研究判断，不是当前实施义务。现行方向只见 [产品方案](../../../PRODUCT-PLAN.md) 与 [落实清单](../../../IMPLEMENTATION-MATRIX.md)。未重跑这些历史实验。

原文 SHA-256：eed6edf1abbce2711213d8dd01619037e3a5a3fc6df03f20157509e1a277de79。

## 已落地的链路

- 三端本地 portable selector、Act 和按 ID 查询、会话结果账本，以及长按/双击原语。重复请求返回同一账本结果；校验/取证失败保留已发生的输入效果。
- 原始 Act 经 Authority 的持久化输入入口接到真实 HTTP Provider。发送前扣除已经花在排队等阶段的时间；过期或取消且未发送的请求不能派发。请求原稿、审计和 hash 不被线上的剩余时长改写。
- 每设备常驻 Worker 进程、每 attempt 独立线程、帧 IPC、规范快照 hash；进程与上下文分开结算，启动恢复和退出清理接通。
- Engine 减少同一持锁代际的重复读取，合并可以共同封存的证据写入；保留 FULL/fullfsync。控制事实节流试验破坏排序，已整体撤回。
- 通用多消息 gRPC 帧、gzip/zlib-deflate；TLS/落库失败不伪装业务成功。B 站 CLI 插件可真实安装/禁用/启用/卸载，版本 1.1.2，核心 1.1.1。
- CLI caller context、等待/取消、并发 MCP、EOF 收口、生成 destructive 元数据。
- Studio 路由与报告切换生命周期；三端 Lab 真实自绘/声明式控件、动态列表/BottomSheet、PNG、H264 与闪屏，冻结每设备网络来源。

具体文件与剩余要求见 [V2-PROGRESS.md（原方案已撤销；现行定义）](../../../PRODUCT-PLAN.md)。


## 主线程发现并修复的跨层问题

1. Worker Collect 创建定义时遗失 Workspace，导致正常冻结/编排找不到定义。在创建边界恢复，保留 CreateOnly，未添加读侧 fallback。
2. 原生能力表未完整传递新操作；补齐并分别验证声明能力和本次 ProbedAt。
3. 排队消耗未从设备动作期限扣除；真实 Authority→SQLite→HTTP 反例覆盖旧路径会超用预算的情况，同时验证未发送与结果未知的区别。
4. Chrome 测试把发现列表 URL 当成文档已提交；改为实际 load 事件屏障，并验证提交前仍拒绝、提交后同连接可用。产品文档保护未放宽。
5. iOS NativeIdentity 只有文件引用、没有实际编译成员；修复工程生成器和真实 Sources phase 断言。启动诊断引用当前 identity，最终逐 Mach-O 架构复核，避免只检源文件而交付旧/缺失 identity 的产物。
6. 多端选择器实现需要同一语义证据；新增一份共享 18 向量 corpus，Go/Android/iOS/鸿蒙直接消费，不复制平台 golden。

父审覆盖输入落盘/派发/结算、Unknown 隔离、Worker 回收、平台事实、选择器语义、Provider、MCP 并发、网络 codec、业务插件边界与最终产物。子线程自检不作为唯一结论。


## 实际检查

| 范围 | 结果 |
|---|---|
| 合同生成 | 21 文件检查通过；schema `24102dee5172ab8ab589ab7e78e15c4a4cbaf87e85e96dda07119c53a33e98f5` |
| Go 全仓首轮 | 发现 workersup/编排、能力表测试、Chrome 夹具问题；Authority 在并发 FULL fsync 下触及整包 300 秒限额。原始失败保留 |
| 修复后的完整包重测 | Authority 156.317s，orchestrator 124.756s，providers 15.185s，webview 完整 race 32.956s，均通过；其他包首轮通过 |
| Go 构建与静态检查 | 最终生成后 `go build ./...`、`go vet ./...` 通过 |
| Worker | 最终 171/171；workersup 全套 32.700s，Freeze 等针对性回归 12.912s |
| Studio | 380/380，严格 TS、Vite 构建通过；现有 unit 配置 Rust 源码检查通过 |
| Android 执行器 | 215 单测和 APK 构建通过；实际 dex/schema/source manifest 核对 |
| iOS 执行器 | 76 生产 fixture（含共享 18 向量）、285 TCP 检查；最终 sim 和 generic iphoneos build-for-testing 通过；三个二进制 slice 含当前 identity |
| 鸿蒙执行器 | 250/250、生产 C++ bridge 386 项；default/ohosTest HAP 构建与包内容核对；使用已存在 SDK26.0.0.38，无新下载 |
| 共享选择器 corpus | Go/Android/iOS/鸿蒙四份真实实现消费同一 18 向量，均通过 |
| 通用 netplane | 全套、相关 race 通过；query 1/16/64 条规则均每请求 448B、5 allocations |
| 独立 B 站 CLI | 真实 ZIP→临时 CLI 安装→调用→disable/enable→remove，4 个集成测试通过 |
| Lab | 严格 TS、真实 collection 35 条与准备检查 7 条；三端构建通过；随包 HTML/视频与真实 PNG RGBA 核对 |
| 差异检查 | 最终全工作区 `git diff --check` 通过 |

默认 Studio 资源打包的 cargo check 因旧资源复制目标 Permission denied 失败。unit 配置的源码检查不能冒充正式 Studio 打包。iphoneos 产物是未签名 generic 构建；模拟器严格签名验证通过。Xcode27 的 XCTest 最低系统版本警告仍存在，未验证 iOS16 运行。


## 来源与产物

Native schema：`13296939bf63fc62a9f1476924bded512be362896833a425542fc13eb0c822e1`。

| 平台 | 当前 sourceHash | 产物 SHA256 |
|---|---|---|
| Android | `83da34fb7903f01f80253ea4dee107b86712d3c0b4128766bf60b7151195f49d` | APK `4b64cdae8c96efee597ff15bec653ecf495f5c00602603a522cbb61de74459b7` |
| iOS | `43f00c7f69d49d95b700536c756c4f272a9ff9e35fbc9dd8a0bedfebc7029073` | sim XCTest executable `9b7350b989c5daf72c0ccc88214987e602733d0390d32ad1b4a54ffdcd728907`；iphoneos executable `eead39d7d3078ffe93b4f9495834f1309c4de286e28a3fe53ee100b69a6af923` |
| 鸿蒙 | `a1151b74c13edc6930500000c549c75f9164e123cc50a884fbd31719f7a6617d` | default `33a22a274a810ec185e166144aa80e311d569bc2b1eb22545a06c4829f384193`；ohosTest `7de4b9cf907028762d49d5c02727531a6b54152770aba6c766c9075d69b0a59e` |

主线程再次读取 37/19/45 个实际来源文件、最终二进制架构、包内 schema 和产物 SHA，核对通过。iOS 完整路径和细节见 [identity proof](../../../../.checks/ios-v2-final-identity-proof.json)，Lab 素材检查见 [package proof](../../../../../outputs/vilox-v2-lab-package-proof-20261031.json)。


## 性能结论的边界

相同 Engine fixture 各 30 次、三轮：改造前中位 54.637ms，改造后 51.170ms，约改善 6.35%；commits/op 从 11 到 10。只证明这一 fixture 的 Engine 开销改善，不代表设备耗时、完整套件提升或方案中的 3 倍目标。没有删除输入持久化或减少正确性要求来提速。
