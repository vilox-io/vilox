# Vilox v2 进度与交接（2026-11-01）

本文给接手的开发者用：哪些做完了、验证到什么程度、哪些还没做、每项要做成什么样。产品目标和设计以 [PRODUCT-PLAN.md](PRODUCT-PLAN.md) 为准，本文只记录进度。

## 1. 分支与目录

| 项 | 位置 |
|---|---|
| 集成分支 | `v2`，从 main 的 `c3dde86` 拉出，所有工作都合到这里 |
| 工作位置 | 就在当前仓库 `vilox/` 里，切到 `v2` 分支即可（`git switch v2`）。不使用单独的 worktree |
| 子分支 | 并行开发用过的 `v2-*` 子分支已经合入或删除，只剩 `v2` |

规则：
- 不做旧数据、旧协议兼容。
- 不新增 Go 依赖：本机访问不了 proxy.golang.org，只能用 `engine/go.mod` 里已有的模块。
- 测试少而精，不写睡眠，不按界面文案断言。测试代码不超过产品代码的三成。
- 先模拟器，模拟器全部通过后再上真机。
- 改了 `contracts/*.schema.json` 后运行 `python3 contracts/generate.py`，并提交生成文件。

## 2. 已完成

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

合并后的 `v2` 整体检查：

| 检查 | 结果 |
|---|---|
| `go build ./...`、`go vet ./...` | 通过 |
| `python3 contracts/generate.py --check` | 通过 |
| `go test ./...` | 只有 orchestrator 包的 `TestQualificationRunsTwoFreshControlledAttemptsAndSealsCoverage` 失败，其余全部通过 |

这个失败发生在一个当时没有构建 Worker 的单独 worktree 里，原因很可能就是缺少 Worker 构建产物：测试依赖 `worker/dist/runner.js`，而 main 上同一测试是通过的。在当前仓库切到 `v2` 后重新构建 Worker 再跑即可确认。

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

## 3. 未完成：按工作项

每项都在 `v2` 上直接做，完成一块提交一块。

### 3.1 Engine 快链路（PRODUCT-PLAN §3.1、§5.2、§5.8、§10.4）

现状：每次动作每 100ms 轮询一次；每轮在设备锁内做两次存储读取，再读设备整棵树；树和截图同步写进 SQLite，而 SQLite 配置为 `synchronous=FULL` 加 `fullfsync`（`engine/internal/store/store.go`）。

要做：
1. 只有输入意图同步落盘。树、截图等证据交给有界的后台写入器，动作不等证据刷盘。写入失败要记录，不能静默丢弃。
2. 通用库改为 `synchronous=NORMAL`，热路径去掉 `fullfsync`。意图日志单独用刷盘屏障保证持久，目标 ≤ 2ms。
3. `authority/native_wait.go` 的 `readFacts` 和 `candidateState`：在 `nativeScope` 内缓存设备与占用身份，只在车道代际变化时重新校验。
4. `authority/authority.go` 的 `input()`（435 行，32 处手工解锁）拆成准入、持久化、派发、结算四段，用 `defer` 解锁，行为不变。
5. 补完 `authority/tap_overhead_benchmark_test.go`：用 `testsupport/device` 的假设备，测 Engine 每次轻点的开销，记录改造前后数字。

不变量：被隔离的设备绝不派发；意图先落盘再派发；结果不明的输入绝不重放。

### 3.2 Android 一次往返动作（§5.2、§5.4–§5.6）

合同已经有了，见第 2 节。要做：
1. Android 执行器（`device/android/app`，`NativeRuntime.kt`、`NativeExecutor.kt`）实现 Act：在本地树上解析选择器，要求恰好一个可操作目标，多个时返回 `AMBIGUOUS` 并附候选；用无障碍事件加几何稳定判断可操作，不用固定睡眠；注入前核对窗口坐标，处理转场时 20–25px 的滞后；按需读回校验；返回效果和各阶段耗时。文字继续用 `ACTION_SET_TEXT`。
2. 内存保留最近 256 个动作结果，提供按动作 ID 查询，断线重连后对账，不重放。
3. Engine 的 Android Provider 和 `authority/native_action.go`：选择器动作改走 Act。
4. 在 Android 模拟器上用现有 Demo 测轻点延迟，目标 P50 ≤ 80ms。

### 3.3 iOS 单一 Runner 包（§11）

现状：两个包，一个空壳宿主 App（`device/ios/Mobile`）加 XCTest Runner（`device/ios/Runner`）；工程由 `device/ios/generate-project.py` 生成。

要做：
1. 只保留一个 UI 测试 Runner，不要宿主 App，像 WebDriverAgent 一样用 `XCUIApplication(bundleIdentifier:)` 驱动任意 App。更新工程生成脚本和 Engine 的 iOS Provider。
2. 模拟器上 `simctl launch` 拉不起 xctrunner，这一点已经实测。可行路径是 `xcodebuild test-without-building` 拉起一次，然后常驻。
3. 真机路径：go-ios 的 testmanagerd 依赖 `golang.org/x/exp`，本机模块缓存里没有。需要用 build tag 隔离，或者自己实现所需部分。只实现，不上真机。
4. 去掉 `NativeServer.swift` 里的 `DispatchQueue.main.sync`，避免死锁；私有 XCTest 调用集中到一个最小 shim。
5. 提速：只请求需要的 AX 属性，按子树查询，可操作性检查只针对目标、不等全局空闲。对照第 2 节的基线复测。

### 3.4 Worker 常驻池（§8）

现状：`engine/internal/workersup/supervisor.go` 每个用例新起 `node runner.js`；结果取自 stdout 最后一行；`jobs/collect-*` 和 `attempt-workers/<id>` 目录从不删除；快照哈希靠剥离 `,"hash":"…"}` 后缀，TS 端对 `JSON.stringify` 求哈希；`worker/src/index.ts` 有 1,509 行。

要做：
1. 每条设备车道一个常驻 Node worker，每个测试新建上下文；协议用专用 fd 或 UDS 上的长度前缀 JSON 帧，不走 stdout；worker 崩溃时当前测试判失败，池子补位；保留进程组回收和收尾记录。
2. Go 与 TS 用同一种规范化哈希，例如排序键、去掉 hash 字段的规范 JSON；加一个跨语言黄金样例。
3. 收集结束和 attempt 封存后删除对应目录，冻结的定义保留。
4. 拆分 `index.ts`（author、locator、expect、context、flow）和 `runner.ts`（asset-closure、collect、attempt、main），公开导出不变。

### 3.5 B 站扩展包剩余部分（§18.3）

已完成 RecordIO，见第 2 节。代码放在 `engine/internal/netplane/bilibili`。参考实现：本机 `/Users/aeatho/Android/tools/mitmproxy-addons`。

要做：
1. 解码 infoc.AppEvent，接入 Neuron 事件查询，供用例断言。
2. 描述符管理：导入 `.desc`；本地 bapis 仓库用 protoc 编译；从请求路径解析 gRPC 方法，保留 `const/__init__.py` 里的两条特殊映射。
3. gRPC 编解码：5 字节长度前缀帧；gzip、deflate、identity；zstd 不在依赖里时返回 `UNSUPPORTED_ENCODING`；没有帧的裸 protobuf 回退；HTTP/1 上 trailer 折进头。
4. `x-bili-*-bin` 头解码（locale、metadata、fawkes 请求与响应、restriction、exps、device、network）和 `grpc-status-details-bin`（`bilibili.rpc.Status`）。
5. 业务错误码 Mock：`-509` 映射为 gRPC 状态 8，`-503` 映射为 14，其余为 2；`grpc-message` 为错误码；附 `grpc-status-details-bin` 和 `bili-status-code` 头。
6. 环境 fat1、uat、pre、prod 的 hosts 映射，支持本地覆盖和离线缓存；全局注入 `x1-bilispy-color` 染色头。Hassan 拉取先做成接口，测试里不调用内网服务。
7. Moss `BroadcastFrame` 解包和重新打包（参考 GoblinX 的 `addons/core/proto.py`）。
8. 解码结果接到现有网络流量详情，让 Studio 和命令行能看到。

### 3.6 测试作用域 Mock 与请求断言（§6、§8、§18.6）

代码在 `engine/internal/netplane` 和 `worker/src`。要做：
1. Mock 按 host、path（精确或正则）、method、query、header、JSON 子集 body 匹配；响应支持 JSON patch 或合并、改状态码和头、延迟、失败或断连。
2. 用例里的 `net.mock(...)` 只对当前测试、当前设备生效，测试结束自动撤销，失败或取消时也撤销。
3. 请求断言用事件驱动等待，不睡眠：`expect(net.request({ path, method, query })).toHaveBeenCalled({ times, within })`；`net.capture(match)` 返回解码后的请求；`net.uniqueId()` 生成关联 ID，可写进 Mock 数据，也可用来筛选请求。
4. 顺手修：`ruleMatch` 每个请求只解析一次 URL query；删除 `proxy.go` 里没有调用方的 `persistFlow` 和 `decodeBody`；处理 `proxy.go` 约 493 行被忽略的错误；MITM 的 `http2.Server` 加 `IdleTimeout`。

### 3.7 命令行与 MCP（§9.2、§9.3）

代码在 `engine/cmd/vilox`、`engine/cmd/vilox-ui-bridge`、`engine/internal/runtimecontrol`。要做：
1. `run start --wait` 加 `--timeout` 和 Ctrl-C 处理，现在会无限轮询。
2. 退出码区分测试失败、用法或用例错误、环境不可用、被中断；现在所有 Engine 错误都返回 69。
3. MCP 并发处理请求，每个请求独立 ctx，响应 `notifications/cancelled`；超过 2 MB 的请求行回 -32700，而不是退出；`destructiveHint` 从方法表来。
4. 统一一个 `runtimecontrol.Connect`，供命令行、MCP、ui-bridge 和 `engine stop` 共用；ui-bridge 去掉 `panic`。
5. 全局参数可以写在任意位置。
6. 新增按人设计的命令 `vilox devices`、`vilox test`、`vilox doctor`、`vilox trace open`，以及约 12 个精简 MCP 工具，返回效果确定性和证据 ID。

### 3.8 Studio（§9.1）

代码在 `desktop/`。要做：
1. 用 React reducer 加 context 做状态层，去掉 `App.tsx` 里 32 个 `useState`、下传属性和绕过闭包过期的 ref。
2. 用 ASCII 路由 ID 加 hash 路由替代中文字面量页面键，刷新后导航不丢。页面按 §9.1：设备、检查器、录制、测试、运行与 Trace、网络、代理会话、设置；还没有的页面先放占位。
3. 拆分 `Devices.tsx`、`Network.tsx`、`Runs.tsx`、`App.tsx`，`style.css` 按页面拆。
4. 用生成的方法表实现类型化 `call<M>`。
5. Tauri：方法白名单只解析一次；超时改用合同里的限额。
6. 测试改为按角色或 `data-testid` 断言；在 devDependencies 里固定 `esbuild` 版本。

### 3.9 Lab 收尾（§12）

1. 编译补齐页面后的 iOS App 和鸿蒙 App，修编译错误。iOS 需要先运行 `xcodegen generate`。
2. 用例从 26 条扩到约 60 条。
3. Lab 线程报告的风险：
   - iOS 的 URLSession 只在 TLS 上走 HTTP/2，所以 gRPC 和 HTTP/2 用例只标给 Android；
   - 鸿蒙 ArkTS 严格模式可能报错；
   - 双击目前是两次单击；
   - 长按用零距离拖动代替；
   - 崩溃用例只验证崩溃后能冷启动；
   - 列表第 999 行可能需要很多次滑动。
4. 写 Appium、Maestro 对比脚本，用于 Bench。

## 4. 后续里程碑

PRODUCT-PLAN §15 的 M4 之后都还没开始：
- Studio 全部新页面；
- AI 探索生成用例与锁文件；
- GoblinX App SDK 桥；
- gradation_air 迁移转换器；
- goblinx-admin worker 协议兼容与 Vilox Hub；
- Bench 与发布。

## 5. 需要注意的安全问题

- 本机 `/Users/aeatho/Android/tools/mitmproxy-addons` 的 Git 远程地址里嵌着 GitLab 访问令牌，建议在 GitLab 上作废。
- 同一仓库的 `admin_server/eeapi/__init__.py` 里有 CA 私钥；GoblinX 仓库提交了共用 CA 私钥和描述文件；gradation_air 仓库里有企微 webhook、模型服务密钥和测试账号。
- 以上内容都不要复制进 Vilox。

## 6. 并行开发：上一轮 9 个子线程

### 6.1 分工与实际结果

上一轮在 2026-10-31 开了 9 个子线程，每个线程一个分支，完成后合入 `v2`。

| 线程 | 分支 | 负责 | 实际产出 | 状态 |
|---|---|---|---|---|
| Engine 快链路 | `v2-engine-fastpath` | §3.1 | 只有轻点开销基准测试的脚手架 | 未完成，两次因服务端超时中断 |
| Android 一次往返动作 | `v2-android-act` | §3.2 | Act 协议合同与全部生成代码 | 合同完成，执行器与 Engine 未接 |
| iOS 单一 Runner 包 | `v2-ios-runner` | §3.3 | 无提交；测出了改造前的 iOS 基线延迟，确认 `simctl launch` 拉不起 xctrunner | 未完成 |
| Worker 常驻池 | `v2-worker-pool` | §3.4 | 无提交 | 未完成，因服务端超时中断 |
| B 站扩展包 | `v2-bilibili-pack` | §3.5 | RecordIO 测试样本和 infoc.proto；主线程随后补了 RecordIO 解码器 | 部分完成 |
| 测试作用域 Mock | `v2-mock-scope` | §3.6 | 无提交 | 未完成，因服务端超时中断 |
| 命令行与 MCP | `v2-cli-mcp` | §3.7 | 无提交 | 未完成，因服务端 502 中断 |
| Studio | `v2-studio` | §3.8 | 无提交 | 未完成 |
| Vilox Lab | `v2-lab` | §3.9 | 规格、Go 后端、三端 App 全部页面、26 条用例 | 基本完成，剩 §3.9 的收尾 |

所有有提交的分支都已合入 `v2`，子分支已删除。

### 6.2 上一轮的问题

- **服务端超时导致线程中断。** 推理网关反复超时、返回 502，线程直接停止。写到一半没提交的代码就丢了。
- **工具调用卡在权限检查。** 每次执行命令前的安全检查服务经常超时，大量时间花在重试上。
- **提交太晚。** 多数线程先读代码一个多小时，准备最后一次性提交，中断时什么都没留下。
- **线程各自编译和跑测试。** 编译、测试、模拟器占用了大量时间，几个线程还抢同一台模拟器。后来改为线程只写代码，由主线程统一编译和测试。

### 6.3 给下一轮的规则

每个子线程都要遵守：
1. **只写代码。** 不跑 `go test`、gradle、xcodebuild、npm build/test，也不开模拟器。编译、测试和测延迟由主线程在合并后统一做。
2. **写好一块就提交一块。** 不要攒到最后，这样中断也不会丢代码。
3. **合同分开提交。** 改 `contracts/*.schema.json` 时，源文件和生成文件分两次提交。生成文件由主线程在合并时统一重新生成。
4. **不提交二进制和构建产物。** 包括 `*.test`、APK、`.app`、`node_modules`、`dist`。
5. **不复制任何凭据。** 见第 5 节。
6. **不停本机正在运行的 Vilox Engine。**
7. **不新增 Go 依赖。**

主线程负责：
1. 每个线程完成后先检查有没有改到别的线程的文件，有没有提交二进制。
2. 全部完成后按下面的顺序合入 `v2`，统一重新生成合同，然后编译、跑测试，在三端模拟器上测延迟。
3. 修合并冲突和编译错误。

### 6.4 分工建议

9 个线程正好对应第 3 节的 9 个工作项。

| 线程 | 工作项 | 主要目录 | 和谁可能冲突 |
|---|---|---|---|
| 1 | §3.1 Engine 快链路 | `engine/internal/authority`、`engine/internal/store` | 线程 2 也会改 `authority/native_action.go`、`native_wait.go` |
| 2 | §3.2 Android 一次往返动作 | `device/android`、`engine/internal/providers/android` | 线程 1 |
| 3 | §3.3 iOS 单一 Runner 包 | `device/ios`、`engine/internal/providers/ios` | 无明显冲突 |
| 4 | §3.4 Worker 常驻池 | `engine/internal/workersup`、`worker/src` | 线程 6 也会改 `worker/src` |
| 5 | §3.5 B 站扩展包 | `engine/internal/netplane/bilibili` | 线程 6 也会改 `netplane` |
| 6 | §3.6 测试作用域 Mock | `engine/internal/netplane`、`worker/src` | 线程 4、5 |
| 7 | §3.7 命令行与 MCP | `engine/cmd`、`engine/internal/runtimecontrol` | 无明显冲突 |
| 8 | §3.8 Studio | `desktop` | 无明显冲突 |
| 9 | §3.9 Lab 收尾 | `lab` | 无冲突 |

减少冲突的约定：
- **线程 1 和 2。** 线程 2 只在 Android Provider 和设备端写 Act。`authority` 里只加一个调用 Act 的入口函数，放在新文件里，不改 `native_action.go` 和 `native_wait.go` 的既有逻辑。
- **线程 4 和 6。** 线程 6 的用例 API 放在新文件 `worker/src/net.ts`，`index.ts` 只加一行导出。线程 4 拆分 `index.ts` 时保留这一行。
- **线程 5 和 6。** 线程 5 只在 `netplane/bilibili` 子包里写。接入流量详情和 Mock 的钩子留一个接口，由线程 6 或主线程在合并时接上。

合并顺序：

1. 线程 4：Worker
2. 线程 1：Engine
3. 线程 6：Mock
4. 线程 5：B 站扩展包
5. 线程 7：命令行与 MCP
6. 线程 2：Android
7. 线程 3：iOS
8. 线程 8：Studio
9. 线程 9：Lab

### 6.5 子线程任务说明模板

给每个子线程的说明可以按这个格式写，把方括号部分换成第 3 节对应工作项的内容：

```text
你是 Vilox v2 的 9 个并行线程之一。
只在分支 [分支名] 上工作，分支从 v2 拉出。不要改其他分支，不要合并，不要推送。
先读 docs/PRODUCT-PLAN.md 的 [章节] 和 docs/V2-PROGRESS.md 的 [§3.x]。

你的任务：[粘贴 §3.x 的“要做”列表]
你主要改的目录：[目录]。尽量不改其他目录；必须改时写在最终汇报里。

规则：
- 只写代码，不编译、不跑测试、不开模拟器，主线程会统一做。
- 写好一块就提交一块。提交信息说明改了什么。
- 改合同时，schema 源文件和生成文件分两次提交。
- 不提交二进制和构建产物，不复制任何凭据，不新增 Go 依赖，不停本机运行的 Vilox Engine。
- 必须保持的不变量：意图先落盘再派发；结果不明的输入绝不重放；被隔离的设备绝不派发。

完成后汇报：改了哪些文件、哪些地方可能编译不过或需要验证、哪些没做完。
```
