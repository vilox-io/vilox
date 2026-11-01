# Vilox v2 进度与交接（2026-10-31）

产品方向见 [PRODUCT-PLAN.md](PRODUCT-PLAN.md)。本记录区分实现、本地检查、构建和设备验收；历史包通过记录不能代替当前源码验收。

第 1–7 节是上一批本地实现的冻结交接记录，其测试数字和产物身份不代表持续变化中的源码。当前持续实现 Goal 以第 8 节为准。

## 1. 分支与执行边界

- 当前分支 `v2`，已 rebase 本地 main `d2fcc59dc321cfa74d88cb482e0d021b0edfe225`；本轮起点 `8ac6a38a6c93b937b8e75ed5f454c4c10a32d3d7`。
- 本轮源码改动尚未提交、合并、推送；没有换装共享 Engine、操作手机或启动模拟器。
- 采用当前 Codex 主线程集成，八个 GPT-6.1 Sol xhigh 子线程分析并实现各自模块，主线程复核跨层合同和最终 diff。鸿蒙独立实现，不复制 Android 或 iOS 的平台假设。
- 不做旧数据、旧协议或旧产物兼容。不引入新的 Go 依赖；不降低持久性，不重放未知输入，不通过放宽断言制造通过。
- 修改权威 schema 后统一生成；原生源码停止变化后再生成 source identity，并重新构建对应产物。

## 2. 本轮已实现

| 模块 | 实际改动 | 已取得的证据与边界 |
|---|---|---|
| Engine | 输入准入、持久化、派发和结算分离；作用域内 defer 解锁；同一持锁代际复用检查；证据元数据、观察引用、原有通知同步封存 | FULL/fullfsync 保留；同 fixture 三轮中位 54.64→51.17ms，commits/op 11→10。约 6.35% 只是 Engine fixture 改善，尚无设备或整套提速结论 |
| Worker | 每设备常驻 Node、每 attempt 新线程；fd3/fd4 长度帧 IPC；stdout 只作日志；Go/TS 规范快照哈希；模块拆分；封存后清理临时目录 | Worker 171/171；真实进程、取消、崩溃、嵌套 Worker/子进程污染和恢复 race 测试通过。可信作者资源边界，不宣称 OS 沙箱 |
| 资源生命周期 | `worker_process` 属于 Studio；`worker_context` 属于 attempt；两种退出证明、启动恢复、App/代理回收和 Engine 退出接通 | 不能拿常驻进程存在冒充 attempt 未结束，也不能拿线程结果冒充所属进程组已回收；封存与退出证明缺失时保留文件和占用 |
| Android | `/v2/act`、`/v2/act/query`；本地 portable selector→目标/呈现事实复核→原输入原语→校验/证据；会话内完整结果账本 | 215 项单测和新 identity APK 构建通过；unavailableFields、幂等确认、protected 精确值、缺省时长和 swipe 端点反例通过。缺少可等价表达的 regex/nodeId 明确拒绝，未做设备验收 |
| iOS | 单一 XCTest Runner，删除空宿主；保留实际可工作的 xcodebuild 启动；主线程异步 Server；按需 AX 字段；Act/查询和会话账本 | 模拟器与 generic iphoneos 构建、实际生产代码提取和 TCP 测试；76 项生产 fixture（含共享 18 个选择器向量）及 285 项真实 TCP 检查通过。修复 NativeIdentity 未入编译目标的问题后，两类最终构建和三个 Mach-O slice 的当前 identity 复核通过；仅模拟器验签，真机 generic 构建未签名 |
| 鸿蒙 | 本地 selector IR、Act/查询、统一会话/序号/deadline，复用原 UiTest 和 SDK 输入路径；丢失事实明确不可用 | 本机已有官方 SDK26（26.0.0.38），default/ohosTest HAP 实际构建通过，无新下载；250/250、C++ bridge 386 项检查通过，新 identity 两 HAP 也构建并核对。缺 SDK 的旧判断已过时 |
| 共用 Provider | 真实 Act POST 和只读按 ID 查询；区分 applied/not_applied/unknown；保留校验和证据失败；能力表传递 Act/长按/双击 | 实际 Authority→FULL SQLite→HTTP 竖切、掉回执不重发、异 ID/session 拒绝及剩余期限传递反例通过。原始输入入口已接通；未自动替换所有 Locator，见后续项 |
| 原生手势 | longPress/doubleTap 从作者 API、合同、Authority 到三端执行器 | 一次逻辑手势对应一次输入准入与原生派发；不以拖动或两次独立点击替代；平台无法表达的时长派发前拒绝 |
| 通用网络 | query 每请求解析一次；TLS deadline/落库错误不吞；HTTP2 idle 管理；显式多消息 gRPC 帧，gzip/zlib-deflate，逐帧压缩状态 | 通用全套与 race 通过；不猜裸 protobuf，不把凭据存储失败伪装业务响应；zstd 仍明确不支持 |
| B 站扩展 | 可独立安装/卸载的 CLI 插件 1.1.2；描述符、方法别名、9 类头、业务错误 Mock、Neuron、Moss | 真实 ZIP→临时安装→命令调用→禁用/启用→卸载通过；无 Skill 混装、无内网或设备调用。核心保持 1.1.1 |
| CLI/MCP | run 等待超时/Ctrl-C；统一 Connect；全局参数；明确错误码退出分类；并发 RPC、独立取消、EOF 收口、类型区分 ID、超长行协议错误 | 三包完整测试、真实 stdio/UDS、子进程取消、race/vet 通过；destructiveHint 取生成方法表 |
| Studio | ASCII hash 路由和刷新/前进后退；报告离开时清除；新增原生手势选择支持 | 本轮完整 380 测试通过；不宣称 reducer、全部新页面和 typed bridge 已完成 |
| Lab | 三端真实自绘、声明式组件、轮播/Tab/动态列表/BottomSheet、实际 PNG 解码和本地 H264、真实启动闪屏；冻结每台路由与后端实例 | 严格类型检查、真实收集 35 条用例和 7 条准备检查通过；三端最终构建通过；随包 HTML/视频逐字节、PNG 实际 RGBA 核对通过。没有设备或视觉内容验收 |

控制事实写入节流曾在原故障测试中破坏晚到 probe 排序，已经完全撤回。当前保留原控制事实更新顺序；没有将失败测试改绿来掩盖它。

主线程已复核共享选择器语义、持久化/输入路径、Worker 退出/清理、MCP 并发与 EOF、协议 codec 和独立插件。统一检查结果见第 7 节；本地通过不代表设备验收或 v2 全产品完成。

### 2.1 原提交已有成果（历史基线）

| 内容 | 提交 | 验证 |
|---|---|---|
| 错误码修复：新增 `engine/internal/errs`，带说明文字的错误（如权限拒绝）保留原错误码，不再变成 `OPERATION_FAILED`；去掉所有按错误文本比较的代码 | `a62559e` | 相关包测试通过；新增权限拒绝返回 `FORBIDDEN` 的测试 |
| 产品方案 v2，含替代 GoblinX、goblinx-admin、bmitmproxy 与 Hassan、gradation_air 一章 | `c8da51d` | 文档 |
| 设备端一次往返动作 Act 的协议合同：`NativeAct*` 请求、结果、按动作 ID 查询；`act` 输入操作 | `08eae48`、`a1263ad` | 合同生成检查通过。只有合同和生成代码，三端执行器和 Engine 还没接 |
| Vilox Lab 规格 `lab/spec.yaml`：12 类陷阱屏的 id、文案、行为 | `c2d67b7` | 文档 |
| Lab 后端 `lab/server`：只用标准库，REST、SSE、手写 WebSocket、h2c、手写 gRPC unary、故障注入、`/qa/state` | `c2d67b7` | `go vet`、`go test` 通过 |
| Lab Android App（Compose，`dev.vilox.lab`），全部页面 | `85d04b7` | `assembleDebug` 编译通过，未上设备运行 |
| Lab iOS App（SwiftUI），全部页面 | `11c3e7d`、`97ad1a7`、`8132b32` | 补齐页面前的版本模拟器编译通过；补齐后的版本未编译 |
| Lab 鸿蒙 App（ArkUI），全部页面 | `76edda0`、`f60e5dc` | 未编译 |
| Lab 用例骨架：26 条，覆盖每类陷阱 | `02dba56` | 未类型检查，未运行 |
| B 站扩展包第一块：Neuron RecordIO 解码，CRC8 表与 bmitmproxy 逐字节一致；infoc.proto 与测试样本 | `bf75362`、`a5dd3b9` | 测试通过，参考样本恢复出 1008 条记录，与参考实现一致 |
| 轻点开销基准测试的脚手架 | `1fe9441` | 只有脚手架，没有实现 |

本轮实施前的历史检查（不能代表当前工作区）：

| 检查 | 结果 |
|---|---|
| `go build ./...`、`go vet ./...` | 通过 |
| `python3 contracts/generate.py --check` | 通过 |
| `go test ./...` | 只有 orchestrator 包的 `TestQualificationRunsTwoFreshControlledAttemptsAndSealsCoverage` 失败，其余全部通过 |

该失败需要基于当前 Worker 重建后复核，不能仅以 main 通过或推测缺构建产物关闭。

确认方法：

```sh
cd worker && npm ci && npm run build
cd ../engine && go test ./internal/orchestrator -run TestQualificationRunsTwoFreshControlledAttemptsAndSealsCoverage -count=1
```

iOS 基线实测（改造前，iOS 模拟器 `56F741E8-4DEB-4AD1-B49F-6B32303CDC28`，现有 Demo App）：

| 操作 | P50 |
|---|---:|
| 坐标点击 | 292ms |
| 整树观察 | 284ms |
| 候选读取 | 203ms |

## 3. 尚未完成的竖切

以下仍是待办，不能用本地单测或旧包记录关闭：

1. **作者动作切换 Act。** 原始 Act 已可经同一持久化输入入口派发，但 `ActionNative` 尚未整体迁移。当前平台对 portable selector 的支持存在明确子集差异；原 Locator 允许切换到工作区授权的其他 App。需要先完成统一 selector 能力合同、显式 App 作用域、durable 对账与证据引用，再替换；不能 primaryApp-only 偷换，也不加静默 fallback。
2. **未知动作对账。** Provider 有只读 QueryAct；用户/作者级 durable 恢复与隔离解除流程还没有接通。unknown 保持隔离，不依据 idle 或重新发送原输入恢复。
3. **动态网络 API。** `net.uniqueId()` 已完成；`net.mock`、请求事件等待、capture 需要贯穿规则版本、attempt 绑定历史、事件订阅和失败/取消回收的完整竖切。pathRegex、disconnect 尚未新增；已有 Mock 能力保留。
4. **业务实时解码。** 独立 B 站 CLI 可用；Studio/Worker 实时流量详情、环境 hosts/染色、Hassan/BSR、App SDK 接线仍待完成。纯解码器不等于实时业务测试已可用。
5. **CLI 产品面。** 新的人用 devices/test/doctor/trace 分组、精简 MCP 工具尚未完成；上游 `WORKER_EXECUTION_FAILED` 仍需明确类型才能精确区分用例错误和环境故障，不能按错误文本猜。
6. **Studio 状态层。** 路由已做；reducer/context、页面和样式拆分、生成方法表驱动 typed call、Tauri 收敛和新增工作流未完成。没有虚假占位页面冒充功能。
7. **Lab 运行。** 自动建立/释放路由资源尚未接通；iOS/鸿蒙 gRPC 完整 trailer 未闭环；动态遮挡、长列表、媒体和实际渲染仍需当前包设备验证。Appium/Maestro 等同设备比较与千次压力测试未做。
8. **性能出口。** 本轮只有 Engine 对照数据；三端动作 P50、完整套件提速、低不稳定率目标尚未证实。保留来源、相同设备/场景/断言和全部失败，不能把目标数字写成实测。

## 4. 后续产品里程碑

PRODUCT-PLAN §15 的 M4 之后仍包括：Studio 全部工作流、AI 探索生成锁定用例、App SDK、gradation_air 转换、团队任务协议/Hub、Bench 与发布。按有用的完整竖切推进，不为了沿用 Opus 分工同时启动未闭合的公共接口。

## 5. 当前职责与交接

| 实现线程 | 写入所有权 | 主线程复核重点 |
|---|---|---|
| v2_engine_sol | authority | 落盘屏障、代际、取消、效果与结果区分、真实基准 |
| v2_worker_sol | Worker、workersup、测试生产者 | 新上下文、实际退出、进程组、恢复证明、规范哈希 |
| v2_mock_sol | 通用 netplane | 规则行为、事件/落库错误、帧与压缩事实、attempt 退出 |
| v2_bilibili_sol | B 站解码与 CLI 扩展包 | 通用底座独立、可拆卸、实际安装调用、不混入 Skill |
| v2_cli_sol | CLI/MCP/runtimecontrol | caller ctx、并发取消、身份、退出码、EOF 收口 |
| v2_android_sol | Android 执行器 | 帧/目标身份、未知事实、真实原语、效果账本 |
| v2_ios_sol | iOS 执行器/Provider | 单 Runner、AX 属性、真实回调、主线程与会话生命周期 |
| v2_harmony_sol | 鸿蒙执行器/Provider | 官方 UiTest、native identity、清理证明、不可用事实 |
| 主线程 | 合同/共用 Provider、跨层接线、Studio、Lab 集成、文档 | 亲自读最终 diff、上下游协议、统一生成与检查；线程自验不能代替父审 |

## 6. 接续原则

先以实际可执行的正确性检查闭合竖切，再对照性能。公共底座不得包含 Lab/B 站个性化判断；视觉只能提供它真实能证实的事实。目标文本、结构、像素和输入效果是不同证据，不相互冒充。新的方案也需要反例和测量支持，不能因为出自 Opus 或 Codex 就直接接受。

## 7. 本轮统一检查结果

- 第一次 `go test ./... -count=1 -timeout=300s` 暴露了 Worker 定义归属遗漏、能力表测试的探测时间预期错误，以及 Chrome 用发现 URL 充当已提交文档的夹具问题；Authority 全套同时竞争 FULL fsync 时触及整包 300s 限额。均保留原始失败日志，没有弱化产品断言。
- Worker 在定义创建边界恢复 Workspace；完整 workersup 32.700s，真实 Freeze/重收集回归 12.912s；随后完整 orchestrator **124.756s 通过**。
- 能力表明确保留原生声明且产生本次 ProbedAt；完整 providers **15.185s 通过**。
- Chrome 夹具改为真实 load 事件屏障；未提交文档仍被拒绝。关键两个测试各重复 30 轮全部通过，完整 webview race **32.956s 通过**，产品 guard 未改。
- Authority 最终独立全套 **156.317s 通过**；RawAct 真实持久化屏障、未知隔离、队列期限与取消 race 通过。其余 Go 包在首轮完整测试通过；最终 `go build ./...`、`go vet ./...` 通过。
- Worker 最终 **171/171**，Studio **380/380**、严格 TypeScript/Vite build 通过。
- Rust 使用仓库现有 `tauri.unit.conf.json` 做源码检查通过。默认资源打包配置的 cargo check 因旧资源复制目标 Permission denied 失败，未将源码检查宣称为正式 Studio 打包成功；新 runtime 组装与正式打包仍待后续交付。
- Lab 严格类型检查、真实 collection **35** 条、准备检查 **7** 条通过；PNG/H264 源素材与发布元数据同步检查通过。
- Engine、Android、iOS、鸿蒙直接消费同一 `contracts/testdata/native-selector-cases.json`，18 个共享语义向量均通过，不复制 golden、不按平台改预期。
- 最终产物核对发现 iOS 工程仅有 NativeIdentity 文件引用、未加入实际 Sources phase，已在工程生成器修复；生产启动诊断引用来源标识，新增真实 PBX 编译成员断言。重新构建后，主线程逐架构检查当前 source/schema hash、随包 schema、产物 SHA 和模拟器严格签名；Android APK 与两份鸿蒙 HAP 的最终 SHA 也再次核对通过。未将 unsigned iphoneos 构建记为签名或真机验收。
- `contracts/generate.py --check`、全工作区 `git diff --check` 通过。最终来源与构建收据见本轮 outputs 记录。

上述是本地源码/构建验收。本轮没有设备运行、性能 P50、千次稳定性、当前新包业务验收、正式 Studio 换装或 Git 提交。

本轮整合记录：[实现与父审收据](../../outputs/vilox-v2-implementation-20261031.md)、[结构化检查记录](../../outputs/vilox-v2-final-checks-20261031.json)。后续首先闭合第 3 节的作者 Act 与未知动作对账，再按真实链路验收三端；不会直接拿原始 Act 入口的本地通过宣称完整用例已提速。


## 8. 持续实现 Goal（本轮本地实现完成）

本轮目标是 v2 的本地实现闭环。八个 GPT-6.1 Sol xhigh 子代理负责分模块编码；主线程已检查上下游合同、关键持久化与执行代码、真实跨层测试、Studio 截图及三端当前构建来源。本轮实现按用户要求提交到本地 `v2`；未推送，尚未完成当前包的设备运行或共享服务换装。

### 已实现

- **唯一 TypeScript 作者源**：草稿、录制、模型计划编译、探索、模板、收集、冻结和导出使用同一 SDK/sourceGraph；删除 Flow runtime 与第二套解释器。模型仅返回结构化数据计划，编译为实际 SDK 调用；完整图和真实注册绑定静态资格，任意 TS 不能冒充受控资格。特殊 JSON 键、Unicode、大整数原文与 omitted/empty 输入分别保真。
- **Locator → Act**：作者动作在执行器内定位、等待、执行、校验和采集；三端申明各自实际 selector/verify/capture 能力，显式 App 原样约束。修复 Android identity 能力遗漏，以及三端显式滚动容器的 descendant 范围。模型公开历史保留作者动作语义。
- **unknown 与证据**：只读原 action/session 账本；原 unknown/sealed 历史不改、不重派发。effect 证明与 Evidence 分开落盘，FULL 事务包含 device/input/owner/generation 屏障。状态库/事件保存 metadata 与证据引用，不重复存截图/完整差异；OriginalHash 绑定完整原输入。证据失败只能在原合法会话只读重取后恢复；已释放或换代则保留失败。
- **动态网络**：attempt 内 Mock/stop/request/expect/capture 贯穿实际代理流量和不可变版本；封存报告与 ZIP 保存原始快照、应用顺序和规则字节。HTTP/2 disconnect 只终止目标 stream。Backend 的多 origin 必须显式选择冻结授权值，回执和断言记录实际 origin，不选择列表第一项。
- **独立业务扩展**：Engine 从所属 Flow/完整 Evidence 调用已安装 CLI decoder 并验证结果 Schema；Studio 显式选择解码器并保留原流量。B 站扩展仍为独立 1.1.2，不混入 Skill 或通用引擎。
- **CLI/MCP**：正式 collect/freeze/start/wait、分片、退出码与离线 Trace；12 类 MCP 工具依动作权限筛选。EOF 撤销自身委托、排空已接纳请求并关闭自身资源，不释放他人 unknown。
- **Studio**：任务工作台接真实 run.start；状态上下文、工作区 ABA、迟到响应、报告/IndexedDB 离线、键盘取消和对账展示有真实 React 回归。120 个方法参数由合同派生；101 个已核对结果具有精确类型，19 个未描述结果保留 unknown，不提供调用方自选返回类型。规则编辑器使用生成的权威 Schema closure。
- **Lab**：真实组件/图片/视频/启动闪屏靶场；iOS 使用锁定 Apple NIO HTTP/2 实现，Harmony 使用公开 API24 trailer 拦截。通用服务路由与代理路由共享原子端口所有权。准备器使用正式 RPC 执行 route→collect→freeze→run→sealed→close；取消未结算或启动未知时保留路由，已确认拒绝才清理，不重放请求。
- **来源清单**：纳入独立扩展与 Lab 的作者源和锁文件，排除 SwiftPM/CMake 构建缓存；历史交付记录与当前验收分开。

### 当前检查事实

| 检查 | 当前结果与边界 |
|---|---|
| Worker | 主线程最终 161/161；严格 TS/build 通过；Go workersup 完整集及资格/原文保真真实 Worker 链通过 |
| Studio | 主线程 393/393、严格 TS、Vite build；9 项真实 React/Chromium 与 HTTP/类型负例通过；截图已父审 |
| 打包/Rust | 打包 75 项、Rust 44 项通过；模块依赖校验、生成合同与布局检查通过 |
| Lab | 真实 Unix HTTP 生命周期 22 项、实际收集 35 用例和 9 项准备反例；协议与本地构建通过，不代表设备执行 |
| 原生构建 | Android 233 项/assemble；iOS Act98/corpus18/TCP285、两类 generic build；Harmony288、两种 HAP build。父线程已核对三端当前文件清单、包 SHA、Schema、内嵌 source identity |
| 全仓 Go | 首轮完整覆盖 39 包：33 通过、3 失败、3 无测试。修复合同、真实 Act 列表夹具、TS 探索夹具及网络 checkpoint 同步后，完整复验 contracts/authority/netplane/orchestrator 四包 race 全部通过（7.784s/399.731s/322.057s/285.391s）。汇总为 36 通过、3 无测试；首轮失败与修复后日志同时保留，不声称首轮一次通过 |

最终收据见 `.checks/v2-current-goal/results.json`，日志及 SHA-256 清单见 `.checks/v2-current-goal/log-manifest.json`，三端构建来源见 `.checks/v2-current-goal-parent-native-proof.json`。修复后整包测试期间 1697 个来源文件哈希保持一致；之后仅更新本节进度文档，最终收据单独记录这一文档差异。最终生成检查、Go build/vet、依赖校验和 `git diff --check` 通过。

### 后续产品里程碑（不作为本地检查通过的替代说法）

- 当前安装包的模拟器/真机运行、整套性能和长稳压力结果、正式签名发行及共享 runtime 换装。
- Worker attempt-scope decoder 作者 API、Studio 解码主动取消；当前已实现 Engine/Studio 实时流量解码，未声称全部业务能力完成。
- 远端 Hassan/BSR、App SDK、Hub/团队迁移及 CLI 明确标为 unsupported 的后续功能。

本 Goal 的本地实现、父审与必要联合检查已闭合。整个 v2 产品的全部里程碑仍未完成；缺少的设备和性能证据不会标成通过。
