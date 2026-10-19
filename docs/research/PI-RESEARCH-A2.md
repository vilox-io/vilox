# 开源复盘 A2：关键调用方闭合、替代路线与 A01–A28 修正

## 0. 结论先行

1. A06 写错了。agent-device 的 daemon 有请求级串行化：同一 session、同一 device 各有一把内存中的 promise 链锁，按固定顺序加锁，锁可重入（AD5–AD10）。mutation drain 是另一回事，只给 human hold 用（AD11）。这把锁只在单个 daemon 进程的内存里有效，有一类命令会豁免（AD12、AD13）。跨 daemon 的互斥仍然只靠 claim 文件。
2. A02 要大幅收窄。所谓 workspace，就是客户端自己报上来的 `meta.cwd`。不带 cwd 的 SDK 请求会直接跳过 workspace 比对（AD17）。daemon token 整个 daemon 共用一份（AD14）。所以 workspace 检查只防得住守规矩的进程误用 session 地址，防不住拿到了 token 的本机进程。
3. A17 撤回。e2e 回放遇到"不确定提交"时，runner 自己不会重做那一步。但它交给 Agent 的只有一段 prompt 警告（E13），没有任何结构性的禁止。Agent 可以继续输入，包括重复同一个动作。最终 verdict 仍然是 Agent 的 StepVerdict，只在出现 hardStop 时被覆盖（E6）。
4. Artemis Checker 的实现读到了。它是一次独立的 LLM 调用，工具表只读，探针是枚举出来的 adb argv。但它默认 fail-open：输出格式错、抛异常、超时，都会变成 inconclusive，然后照样放行；assert 失败永远不阻止放行（AR2、AR5、AR9）。
5. Arbigent 的图像断言只在模型给出 GoalAchieved 的那一步触发。断言为空时 `all{}` 恒为真，等于直接通过。断言失败时不写入 GoalAchieved，循环继续，直到 maxStep 判失败（AB6）。Execution 场景注入的 GoalAchieved 同样要经过图像断言（AB3）。
6. 四条替代路线：
   - maestro-runner：Go 单二进制，加上一层 Driver 接口。设备端 agent 是专有二进制，不是开源（MR6）。
   - sim-use：真机路径只是 AX audit 通道，没有坐标输入，只支持开发签名的 App（SU4）。模拟器路径依赖 Xcode 私有框架 SimulatorKit（SU6）。
   - gbox：公开源码是 CLI、本地 Go server 和 live-view。云端 box 走外部 API。本地 server 监听在所有网卡上，暴露了 exec/adb/control 路由，我没找到本地鉴权（GB3、GB4）。
   - finalrun：成功与否就是 planner 自己说完成，expected_state 只是拼进 prompt 的文字（FR1–FR4）。

## 1. 证据规则与覆盖

- 每条引用都写成 `[ID]`，完整的 repo-relative path:line-range 和固定 SHA 的 blob 链接见第 5 节。
- 标签：【实现】读过实现和调用方；【声明】只读到注释、类型或配置；【推断】是我的推论；【未验证】没有读到对应源码。
- 本轮只用了 read/grep/find/ls。没有执行任何源码、命令或测试，没有算 hash，没有读 README/AGENTS 来推断行为，没有碰 archives、凭据或旧 8899。
- 行号是 read 输出的位置。少数区间是按相邻行推算的起止，误差在几行以内，请父任务独立核对。
- e2e 的 `run/fixtures.ts` 只 grep 了一遍，里面没有 cleanup 或 unsettled 相关逻辑，fixture 语义没有追。

## 2. 四条关键链路的闭合

### A29 【实现】agent-device：同一 session 的多个请求按 session 锁和 device 锁串行执行

- 入口：`handleRequest → runRequestWithinScope`，先用 timingSafe 比对 token，再建 scope（AD1）。`executeRequestScope` 在非嵌套路径上调用 `scope.runLocked`（AD2）。
- 锁计划：已有 session 时，取 `session:<name>` 和 `device:<id>` 两把锁，排序固定为 session 在前（AD5）。新 session 的设备是加锁前"建议性"解析出来的，锁住之后会重新解析和绑定（AD6）。
- 锁的实现：每个 key 一条 promise 链。同一异步上下文里再次请求同一把锁时，通过 AsyncLocalStorage 重入，嵌套的子任务登记成 descendant，父锁要等它们结束才释放（AD8）。`createRequestExecutionLocks` 禁止同一个 scope 并发 `run`，并支持运行中追加持有 device 锁（AD7）。
- 回放嵌套：同 session 的回放动作复用父 scope 的已准入状态，不会重新拿不可重入的锁（AD3）。
- 豁免：`sessionExecutionLockExempt` 的命令完全不拿锁，主要是 lease 类和 inventory 类（AD12、AD13）。
- lease work（AD11）只做一件事：请求在跑的时候，不让 TTL 把 lease 回收掉。客户端取消后保护就失效，但 handler 不会因此停下（注释原意："a handler that ignores its cancellation cannot hold a rented device open"）。只有 human-control mutation 会走 drain。
- 边界：锁是 `leaseRegistry` 内存里的一张 Map（AD9）。两个 daemon（不同 stateDir）之间不共享这些锁，跨 daemon 只能靠 claim 文件。daemon 重启后，内存锁的状态全部丢失。

### A30 【实现 + 声明】agent-device：CLI/SDK/MCP 到 daemon 的入口，以及信任边界

- typed SDK：`src/sdk/index.ts` 导出 `createAgentDeviceClient`，客户端通过 `createDaemonTransport` 发请求（AD19）。transport 把 daemon info 里的 `token` 塞进每个请求，`meta.cwd` 原样转发（AD14、AD15）。
- MCP：`tools/call` 进 `commandToolExecutor.execute`（AD18）。command-tools 依赖的是 `AgentDeviceClient` 类型，所以 MCP 最终走同一个 client。这一段只读到 import 和类型，算【声明】。
- 路由层有一句注释："CLI/Node client/MCP all funnel through this same request entry point"（AD4）【声明】。
- HTTP 只绑 127.0.0.1（AD16）。
- 信任边界：同一 daemon 内不区分客户端，拿到 token 就拥有全部权限，token 的存放位置我没读。workspace 是调用方自报的 cwd。`coveredClaimIsOwnedByRequest: (claim) => !requestScopeRoot || …` 这一行意味着不带 cwd 的请求直接被视为所有者（AD17）。

### A31 【实现】e2e：Agent 动作的串行化、错误怎么收账、"不确定"怎么交接

- 串行化：每个 step dispatch 新建一个 `OperationQueue`，observe 和 action 共用，严格按调用顺序执行，失败不会污染队列（E1、E2）。范围只到单个 step，不跨 step，也不跨 worker。
- 动作收账：`runActionNow` 先 `reserveAction`，不管成功失败都占用一个预算槽，失败时 `checkpoint` 后重新抛出（E14、E16）。`NODE_STALE` 最多重定位 `MAX_STALE_RELOCATIONS` 次然后重试，其他错误直接上抛（E15）。
- 不确定提交这一支：`replay.ts` 的 catch 先判断是否 `ACTION_MAY_HAVE_COMMITTED`，是的话返回 `stop('action-uncertain', partial())` 并带上 `uncertainAction`（E8、E9）。接下来：
  1. `step-cache.handOff` 把前缀记成 `ReplayedPrefix`（E11）；
  2. 只有前缀执行过至少一个动作才算交接，一个都没执行就算 miss（E10）；
  3. `act.context()` 把这个前缀放进 executor 上下文（E3）；
  4. `default-agent` 把它格式化成一段文字，"WARNING … Verify the current state before doing anything like it again"（E13）。
- 实际机制：Agent 拿到 `actions`，可以继续输入。我在 dispatcher 里没有看到针对 `uncertainAction` 的拦截（E14）。类型注释说"The executor must verify"，这一点只是【声明】（E12）。
- 最终结果：`settle` 采用 executor 的 verdict。只有 hardStop 才会把 passed 改成 blocked；executor 声称的运行时错误码如果没被 accounting 证实，判为 invalid（E6、E17）。在最终结果里，"不确定提交"不是一个独立的类型。
- 截止时间：`run()` 用 `Promise.race` 对 step 时钟，超时后 executor 的 promise 被丢弃，不再等待（E4）。已经发出的 engine 调用可能仍在执行；后续动作会被 `checkpoint` 和 `ended` 拒绝（E16）。
- 证据：assert 步骤的截图是 best-effort，捕获失败时 verdict 照样成立，只是没有证据（E5）。
- 资源和重试：worker 收到失败结果会置 `sawFailure`（E20），然后 `retire(worker, !this.interrupting)`（E21）。非中断时 `preserveResources=true`，意思是允许把运行期资源留给替代 worker（E19、E22、E23）。standalone 模式下，只有 teardown 自身没有新错误时才调用 `releaseEngine`（E24），也就是说清理失败的 engine 不能复用。"资源未结算是否影响 attempt 重试"这一点没有追到，【未验证】。
- ledger：从 step 记录现算出来，经过 sanitize、按字节截断，明确标注为"untrusted quoted evidence"，没有策略权威（E18）。

### A32 【实现】Artemis：Checker 本体、调用方和 verdict 转换

- 独立性：用单独的 `get_llm(name="checker")` 和单独的消息列表（AR6）。工具表只有历史、只读 note 和枚举探针，没有设备动作、没有写 note、没有子 Agent（AR4）。checkpoint 入口刻意不给实时屏幕（AR7）；final 入口通过 prompt 附上 best-effort 的最终屏幕，捕获失败就写"unavailable"，照常继续（AR8）。
- 探针：固定 argv 模板，参数做正则校验，以列表形式经 ADB `device.shell` 执行，输出截断到 8000（AR3）。"只读"的含义是"命令形态写不出变更子命令"。`content` 类探针会调用 App 的 ContentProvider，provider 是否有副作用不在它的控制范围内【推断】。探针和操作用的是同一条 ADB 通道。
- 证据来源：step 历史、截图，以及 Operator 写的 notes。notes 是被审对象自己写的。
- 格式错误：结构化输出校验失败时返回空 report；`_normalize_report` 会给每个缺失项补一个 inconclusive（AR5）。
- 放行规则：`verdicts_allow_release` 只看 verify 类：passed 或 inconclusive 都放行，assert 失败永不阻止放行（AR2）。
- 调用方：`asyncio.wait_for(run_final_check, checkpoint_timeout)`。异常或超时时，ledger 记成 inconclusive，按 fail-open 放行（AR9）。verify 失败时：如果还有剩余次数，把 subgoal 退回 in-progress，并把发现反馈给 operator；次数用完或用户已停止，就记成 blocked（AR9）。
- 未验证：`compute_run_outcome` 把 inconclusive 映射成什么最终状态，我没读到。

### A33 【实现】Arbigent：图像断言到最终判定

- 链条：`imageAssertionChain` 由各个拦截器 foldRight 组成，末端调用 `ai.assertImage`；assertions 为空时直接返回空结果（AB1）。场景级拦截器会合并 assertions 和历史截图（AB3）。
- 触发：只有 `decisionOutput` 含 GoalAchieved 时才执行（AB6）。
- 判定：
  - 全部通过（包括结果为空），写入 GoalAchieved step，返回 GoalAchieved；
  - 有失败时，写入失败 feedback step，不写 GoalAchieved。`ReplayWithFallback` 模式直接返回 Failed；其他模式会接着执行 `executeActionChain`，参数是同一个 decisionOutput（AB6）。GoalAchieved 动作在 executeActions 里怎么处理，我没有追完（AB7），【未验证】。
- 最终：循环到 `isGoalAchieved()` 为真或 maxStep 用完；用完时判 Failed；异常判 Failed，取消判 Cancelled（AB4）。`isGoalAchieved` 等于"任一 step 是 GoalAchieved"（AB2）。
- Execution 场景：决策拦截器直接返回 GoalAchieved（AB3），但随后照样经过图像断言。断言失败时每一轮都会重新注入、重新断言，直到 maxStep【推断】。
- 性质：图像断言是模型对截图的判断，不是确定性断言。

## 3. A01–A28 的修正

| 编号 | 处置 | 修正内容 |
|---|---|---|
| A01 | 保留 | 补充：sim-use 的每 UID、每 UDID socket 也是同一类主机本地机制（SU7）。 |
| A02 | 收窄 | 撤回"强支持 worktree 是归属主体"。workspace 是客户端自报的 cwd；不带 cwd 的 SDK 请求跳过比对；token 整个 daemon 共用（AD14、AD17）。它只挡守规矩进程的误用，不是对抗性边界。 |
| A03、A04 | 保留（本轮未重读） | 措辞改正：abandoned 是"仍然 fence、归属未结"，不属于 released。 |
| A05 | 收窄 | 撤回"上游只能拿到重启这一种代际信号"，WDA 有 session generation（A42）。设备重启只证明设备侧换了一代，不证明主机侧的子进程或 forward 已经关闭。 |
| A06 | 撤回后改写 | 有串行化，见 A29。drain 仍然不是互斥锁，lease work 只保护 TTL。 |
| A07、A08 | 保留（未重读） | — |
| A09 | 收窄 | 范围限定为"所读的 device-pool 路径里，没有看到跨运行互斥"。 |
| A10 | 收窄 | 范围限定为"mobile-mcp 的工具包装层和 robotCache 没有归属机制"。后端（mobilecli）有没有，没读过。 |
| A11 | 保留 | — |
| A12 | 保留 | — |
| A13 | 改写 | 失败时退役的是 worker 进程；非中断情况下资源允许留给替代者（E19、E21、E23）。设备上的残留状态不会因此被清掉。 |
| A14 | 保留（未重读） | — |
| A15 | 补充 | OperationQueue 的作用范围是单个 step（E1、E2）。 |
| A16 | 保留 | 补充：失败的动作同样占用预算槽（E16）。非回放路径上 Agent 收到 MAY_HAVE_COMMITTED 之后会怎样，【未验证】。 |
| A17 | 撤回 | 见 A31：runner 不重做，但 Agent 只收到一段文字警告，没有结构性禁止。 |
| A18 | 补充 | 超时后 executor 的 promise 被丢弃，已发出的 engine 调用不一定结束；没有证据也不等于失败（E4、E5）。 |
| A19、A20 | 保留 | — |
| A21 | 收窄 | "AX 摘要变化就当已落地"是弱佐证，外部变化（弹窗、通知、其他输入）也会触发同样的信号【推断】。 |
| A22–A24 | 保留 | — |
| A25 | 改写 | 图像断言部分改成 A33 的内容。 |
| A26 | 升为实现，同时收窄 | 见 A32：独立上下文成立，但默认 fail-open，assert 不阻止放行。 |
| A27、A28 | 保留 | — |
| 第 6 节表格 | 改 | "外部控制者只能被检测"改为"只有观察到证据时才能报告外部活动"。 |
| C5 联合类型 | 改 | `abandoned`、`unattributable` 从 `released` 里移出，单列为"未结算归属"。 |

## 4. 新增发现（A34 起）

**A34 【实现】e2e：整段回放判通过，靠的是录制的终态"delta"有证据，不靠 Agent。**
`endStateMatches` 要求三件事：路由匹配、录制的 delta 成立、而且 delta 是回放造成的（`deltaEvidenced`），不是一开始就已经在屏幕上（E10）。满足后才 `selfFinalize` 成 passed（E11）。这是我在上游看到的、唯一一个机械化的"缓存通过"判据。

**A35 【实现 + 限制】maestro-runner：Go 单二进制 CLI，加上一层窄 Driver 接口。**
- 结构：`main.go` 直接调用 `cli.Execute`（MR1）。`core.Driver` 只有 `Execute(step) *CommandResult{Success}`、截图、层级、状态等方法（MR5）。
- 调度：多设备时每个 worker 从共享队列取 flow（MR2）；全部结束后统一 `Cleanup()`，再 `sleep(100ms)`，注释是"Give cleanup a moment"，没有结算确认。
- panic：`executeFlow` 会 recover，把 panic 记成失败（MR4）。
- 重试：同一次运行里重跑所有 `StatusFailed` 的 flow，driver 和设备端 agent 保持不重启，不区分测试失败和基础设施失败（MR3）。
- 许可：源码是 Apache-2.0，但 `drivers/LICENSE-BINARIES.md` 写明设备端 agent 是专有二进制，禁止修改、禁止单独分发、禁止配合其他软件使用（MR6）。不能把它当成可借用的开源原生通道。
- 启发【推断】：单二进制分发加 Driver 抽象，是一种可行的工程组织方式。动作结果只有 ACK 布尔值，重试不分错误类别，这两点不可照搬。

**A36 【实现】sim-use：模拟器和真机是两种不同的能力集。**
- 路由：按 UDID 的形状推断平台；ECID 不在路由覆盖范围内（SU1）。
- 真机：标注 experimental，走 AX audit daemon。不需要 runner 或 DDI，但只支持开发签名、`get-task-allow=true` 的前台 App；没有元素几何，也就没有坐标点击、滑动和手势（SU4）。tap 的过程是：取树、解析目标、`perform(.activate)`，返回"Sent Activate"，只是 ACK（SU5）。不支持的形式在设备 I/O 之前就被拒绝（SU3）。
- 模拟器：通过 Xcode 私有框架 `SimulatorKit.SimDeviceLegacyHIDClient` 注入 HID。注释说 Xcode 27 移除了它，需要 fail-fast（SU6）。
- 归属：每个 UID 一个 0700 目录，每个 UDID 一个 socket，会校验目录不是符号链接、属主是自己（SU7）。daemon 在 MainActor 上 FIFO 串行处理请求（SU8）。按 PlatformRouter 的注释，真机目标在进程内执行，不经过 daemon（SU1）【声明】。
- 失败分类：客户端区分"写之前失败（可以重新拉起 daemon）"和"写之后失败（`ambiguousExecution`，不重发）"（SU9）。这和 e2e 的 MAY_HAVE_COMMITTED 是同一个思路。
- 限制：模拟器上的能力不能当成真机证据。真机的 AX activate 也不等于用户触摸。

**A37 【实现 + 未验证】gbox：公开源码是"本地 bridge server 加 CLI 加 live-view"，云端设备服务不在这份源码里。**
- 云端 box 的创建、列表、终止都通过 SDK 加 API key 调用外部 baseURL（GB1）。
- 本地 server 以 `":%d"` 监听，也就是所有网卡（GB2）。路由里有 `/api/devices/{serial}/exec`、`/adb`、`/control`、`/files`、`/api/server/shutdown`（GB3）。在 `internal/server` 下 grep `Authorization/token/auth`，只看到连云端 access point 用的 bearer token（GB4），本地路由的鉴权中间件我没找到【未验证】。这是高风险暴露面，不可照搬。
- device keeper 会把本地设备连到云端 AP（smux），新连接会取代旧 session，删除时按 token 匹配（GB4）。
- live-view 的控制 WebSocket 和音视频流是分开的连接（GB5）。这对"画面和交互分离"有参考价值，但控制服务端的实现我没读，有没有确认语义【未验证】。
- `mcp-android-server` 目录下没有找到源码文件，【未验证】。

**A38 【实现】finalrun：判定来自 planner 自述，expected_state 只是 prompt 文字。**
- 循环是 capture → plan → act（FR1）。planner 返回 COMPLETED 或 FAILED 时直接收尾（FR3），`success = status === 'success'`（FR2）。
- `compileTestObjective` 把 expected_state 拼成"Expected State (verify after all steps are complete)"放进 prompt（FR4）。验证者就是执行者自己。
- 有价值的部分：捕获失败分成 transient 和 fatal，连续 transient 有上限；planner 的 provider 错误单独分类为 terminalFailure（FR1）。
- device-node 和 report-web 没有追。

**A39 【实现】接受父任务的 B05 和 B15，同时补上反面边界。**
- WDA：termination 期间 generation 不会推进，旧 teardown 拿不到当前 generation；HTTP 请求被放弃后 handler 仍在运行，只在仍持有 generation 时才清理（WD1、WD2）。这些都只在单个 WDA 进程内成立。
- Argent：64 条内存 journal，未知或已逐出的 ID 返回 notAccepted（AG1）。notAccepted 不能拿来授权重发。
- 修正 A05 和第 6 节：iOS 并不缺原生的 generation 或命令查询机制；缺的是跨进程、跨重启的持久结算。

**A40 【推断】管辖范围的统一表述（替换 A01 报告里的相关说法）。**
- 能保证的：经过我们自有通道、并携带当前 epoch 的命令，旧 epoch 会被拒收。这取决于具体 provider 有没有实现，需要按 provider 逐个验证。
- 不能保证的：
  - 外部输入不一定可检测。原地点击可能不改画面、不改前台、也不触发重启；
  - deadline 到期不代表底层工作结束（E4、WD2、AG1）；
  - 设备重启不代表主机侧的 forward 或子进程已关闭；
  - abandoned、unattributable 不代表已释放。
- 证据要分四级，互相不能替代：有证据、部分证据（e2e 截图失败但 verdict 照常，E5）、独立业务断言、完整证据。

## 5. 引用表

**callstack/agent-device @ 0fb25c474a4525e411edc2307bc4963c8c653de4**
- AD1 `packages/daemon/src/server/request-router.ts:186-271` https://github.com/callstack/agent-device/blob/0fb25c474a4525e411edc2307bc4963c8c653de4/packages/daemon/src/server/request-router.ts#L186-L271
- AD2 `packages/daemon/src/server/request-router.ts:289-329` https://github.com/callstack/agent-device/blob/0fb25c474a4525e411edc2307bc4963c8c653de4/packages/daemon/src/server/request-router.ts#L289-L329
- AD3 `packages/daemon/src/server/request-router.ts:409-458` https://github.com/callstack/agent-device/blob/0fb25c474a4525e411edc2307bc4963c8c653de4/packages/daemon/src/server/request-router.ts#L409-L458
- AD4 `packages/daemon/src/server/request-router.ts:484-491` https://github.com/callstack/agent-device/blob/0fb25c474a4525e411edc2307bc4963c8c653de4/packages/daemon/src/server/request-router.ts#L484-L491
- AD5 `packages/daemon/src/server/request-binding.ts:11-63` https://github.com/callstack/agent-device/blob/0fb25c474a4525e411edc2307bc4963c8c653de4/packages/daemon/src/server/request-binding.ts#L11-L63
- AD6 `packages/daemon/src/server/request-binding.ts:95-109` https://github.com/callstack/agent-device/blob/0fb25c474a4525e411edc2307bc4963c8c653de4/packages/daemon/src/server/request-binding.ts#L95-L109
- AD7 `packages/daemon/src/server/request-execution-locks.ts:20-101` https://github.com/callstack/agent-device/blob/0fb25c474a4525e411edc2307bc4963c8c653de4/packages/daemon/src/server/request-execution-locks.ts#L20-L101
- AD8 `packages/kernel/src/keyed-lock.ts:12-55` https://github.com/callstack/agent-device/blob/0fb25c474a4525e411edc2307bc4963c8c653de4/packages/kernel/src/keyed-lock.ts#L12-L55
- AD9 `packages/daemon/src/server/request-execution-scope.ts:240-263` https://github.com/callstack/agent-device/blob/0fb25c474a4525e411edc2307bc4963c8c653de4/packages/daemon/src/server/request-execution-scope.ts#L240-L263
- AD10 `packages/daemon/src/server/request-execution-scope.ts:290-378` https://github.com/callstack/agent-device/blob/0fb25c474a4525e411edc2307bc4963c8c653de4/packages/daemon/src/server/request-execution-scope.ts#L290-L378
- AD11 `packages/daemon/src/server/request-lease-work.ts:17-36` https://github.com/callstack/agent-device/blob/0fb25c474a4525e411edc2307bc4963c8c653de4/packages/daemon/src/server/request-lease-work.ts#L17-L36
- AD12 `packages/daemon/src/core/daemon-command-registry.ts:54-56` https://github.com/callstack/agent-device/blob/0fb25c474a4525e411edc2307bc4963c8c653de4/packages/daemon/src/core/daemon-command-registry.ts#L54-L56
- AD13 `packages/command-registry/src/registry.ts:160-169` https://github.com/callstack/agent-device/blob/0fb25c474a4525e411edc2307bc4963c8c653de4/packages/command-registry/src/registry.ts#L160-L169
- AD14 `src/daemon-client/daemon-client.ts:184-205` https://github.com/callstack/agent-device/blob/0fb25c474a4525e411edc2307bc4963c8c653de4/src/daemon-client/daemon-client.ts#L184-L205
- AD15 `src/daemon-client/daemon-client.ts:254-280` https://github.com/callstack/agent-device/blob/0fb25c474a4525e411edc2307bc4963c8c653de4/src/daemon-client/daemon-client.ts#L254-L280
- AD16 `packages/daemon/src/server/http/transport.ts:140-160` https://github.com/callstack/agent-device/blob/0fb25c474a4525e411edc2307bc4963c8c653de4/packages/daemon/src/server/http/transport.ts#L140-L160
- AD17 `packages/daemon/src/resources/device/device-claim-admission.ts:40-86` https://github.com/callstack/agent-device/blob/0fb25c474a4525e411edc2307bc4963c8c653de4/packages/daemon/src/resources/device/device-claim-admission.ts#L40-L86
- AD18 `src/mcp/router.ts:114-125` https://github.com/callstack/agent-device/blob/0fb25c474a4525e411edc2307bc4963c8c653de4/src/mcp/router.ts#L114-L125
- AD19 `src/agent-device-client.ts:54-76` https://github.com/callstack/agent-device/blob/0fb25c474a4525e411edc2307bc4963c8c653de4/src/agent-device-client.ts#L54-L76

**tester-army/e2e @ ef977f4856da009cac26d78d2e9bb14e5991ee41**
- E1 `packages/e2e/src/agent/operation-queue.ts:1-30` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/agent/operation-queue.ts#L1-L30
- E2 `packages/e2e/src/agent/act.ts:224-238` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/agent/act.ts#L224-L238
- E3 `packages/e2e/src/agent/act.ts:270-294` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/agent/act.ts#L270-L294
- E4 `packages/e2e/src/agent/act.ts:334-366` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/agent/act.ts#L334-L366
- E5 `packages/e2e/src/agent/act.ts:372-406` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/agent/act.ts#L372-L406
- E6 `packages/e2e/src/agent/act.ts:409-455` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/agent/act.ts#L409-L455
- E7 `packages/e2e/src/agent/act.ts:487-490` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/agent/act.ts#L487-L490
- E8 `packages/e2e/src/agent/replay.ts:366-376` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/agent/replay.ts#L366-L376
- E9 `packages/e2e/src/agent/replay.ts:622-625` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/agent/replay.ts#L622-L625
- E10 `packages/e2e/src/agent/step-cache.ts:449-472` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/agent/step-cache.ts#L449-L472
- E11 `packages/e2e/src/agent/step-cache.ts:539-570` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/agent/step-cache.ts#L539-L570
- E12 `packages/e2e/src/agent/executor.ts:360-389` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/agent/executor.ts#L360-L389
- E13 `packages/e2e/src/agent/default-agent.ts:113-140` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/agent/default-agent.ts#L113-L140
- E14 `packages/e2e/src/agent/action-dispatcher.ts:559-605` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/agent/action-dispatcher.ts#L559-L605
- E15 `packages/e2e/src/agent/action-dispatcher.ts:626-660` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/agent/action-dispatcher.ts#L626-L660
- E16 `packages/e2e/src/agent/step-accounting.ts:106-149` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/agent/step-accounting.ts#L106-L149
- E17 `packages/e2e/src/agent/step-accounting.ts:222-240` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/agent/step-accounting.ts#L222-L240
- E18 `packages/e2e/src/agent/ledger.ts:1-91` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/agent/ledger.ts#L1-L91
- E19 `packages/e2e/src/run/scheduler.ts:703-719` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/run/scheduler.ts#L703-L719
- E20 `packages/e2e/src/run/scheduler.ts:776-786` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/run/scheduler.ts#L776-L786
- E21 `packages/e2e/src/run/scheduler.ts:841-841` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/run/scheduler.ts#L841
- E22 `packages/e2e/src/run/worker/session.ts:184-229` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/run/worker/session.ts#L184-L229
- E23 `packages/e2e/src/run/worker/protocol.ts:111-112` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/run/worker/protocol.ts#L111-L112
- E24 `packages/e2e/src/run/standalone.ts:114-135` https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/run/standalone.ts#L114-L135

**google/artemis @ 351ca8422f7b5b54e80a9c1ce03a222e02415b6b**
- AR1 `artemis/agents/checker/checker.py:15-29` https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/agents/checker/checker.py#L15-L29
- AR2 `artemis/agents/checker/checker.py:79-119` https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/agents/checker/checker.py#L79-L119
- AR3 `artemis/agents/checker/checker.py:137-245` https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/agents/checker/checker.py#L137-L245
- AR4 `artemis/agents/checker/checker.py:295-318` https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/agents/checker/checker.py#L295-L318
- AR5 `artemis/agents/checker/checker.py:410-461` https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/agents/checker/checker.py#L410-L461
- AR6 `artemis/agents/checker/checker.py:464-532` https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/agents/checker/checker.py#L464-L532
- AR7 `artemis/agents/checker/checker.py:670-741` https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/agents/checker/checker.py#L670-L741
- AR8 `artemis/agents/checker/checker.py:744-776` https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/agents/checker/checker.py#L744-L776
- AR9 `artemis/graph/graph.py:290-445` https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/graph/graph.py#L290-L445

**takahirom/arbigent @ f28f63d32bb5b1aa5482b26b7cc60e8f89cdd5c8**（路径前缀 `arbigent-core/src/main/java/io/github/takahirom/arbigent/ArbigentAgent.kt`）
- AB1 `:146-166` https://github.com/takahirom/arbigent/blob/f28f63d32bb5b1aa5482b26b7cc60e8f89cdd5c8/arbigent-core/src/main/java/io/github/takahirom/arbigent/ArbigentAgent.kt#L146-L166
- AB2 `:202-215` https://github.com/takahirom/arbigent/blob/f28f63d32bb5b1aa5482b26b7cc60e8f89cdd5c8/arbigent-core/src/main/java/io/github/takahirom/arbigent/ArbigentAgent.kt#L202-L215
- AB3 `:835-877` https://github.com/takahirom/arbigent/blob/f28f63d32bb5b1aa5482b26b7cc60e8f89cdd5c8/arbigent-core/src/main/java/io/github/takahirom/arbigent/ArbigentAgent.kt#L835-L877
- AB4 `:1281-1320` https://github.com/takahirom/arbigent/blob/f28f63d32bb5b1aa5482b26b7cc60e8f89cdd5c8/arbigent-core/src/main/java/io/github/takahirom/arbigent/ArbigentAgent.kt#L1281-L1320
- AB5 `:1355-1394` https://github.com/takahirom/arbigent/blob/f28f63d32bb5b1aa5482b26b7cc60e8f89cdd5c8/arbigent-core/src/main/java/io/github/takahirom/arbigent/ArbigentAgent.kt#L1355-L1394
- AB6 `:1475-1555` https://github.com/takahirom/arbigent/blob/f28f63d32bb5b1aa5482b26b7cc60e8f89cdd5c8/arbigent-core/src/main/java/io/github/takahirom/arbigent/ArbigentAgent.kt#L1475-L1555
- AB7 `:1145-1160` https://github.com/takahirom/arbigent/blob/f28f63d32bb5b1aa5482b26b7cc60e8f89cdd5c8/arbigent-core/src/main/java/io/github/takahirom/arbigent/ArbigentAgent.kt#L1145-L1160

**devicelab-dev/maestro-runner @ 161c73acef703ff8d56d57c67f631755528d8b1c**（LICENSE:1 Apache-2.0）
- MR1 `main.go:1-8` https://github.com/devicelab-dev/maestro-runner/blob/161c73acef703ff8d56d57c67f631755528d8b1c/main.go#L1-L8
- MR2 `pkg/executor/parallel.go:15-277` https://github.com/devicelab-dev/maestro-runner/blob/161c73acef703ff8d56d57c67f631755528d8b1c/pkg/executor/parallel.go#L15-L277
- MR3 `pkg/executor/retry.go:15-77` https://github.com/devicelab-dev/maestro-runner/blob/161c73acef703ff8d56d57c67f631755528d8b1c/pkg/executor/retry.go#L15-L77
- MR4 `pkg/executor/runner.go:255-288` https://github.com/devicelab-dev/maestro-runner/blob/161c73acef703ff8d56d57c67f631755528d8b1c/pkg/executor/runner.go#L255-L288
- MR5 `pkg/core/driver.go:10-50` https://github.com/devicelab-dev/maestro-runner/blob/161c73acef703ff8d56d57c67f631755528d8b1c/pkg/core/driver.go#L10-L50
- MR6 `drivers/LICENSE-BINARIES.md:1-30` https://github.com/devicelab-dev/maestro-runner/blob/161c73acef703ff8d56d57c67f631755528d8b1c/drivers/LICENSE-BINARIES.md#L1-L30

**lycorp-jp/sim-use @ 81c3089331aa0004fc97cd5330e2b32ca79dd6ce**（LICENSE:1 Apache-2.0）
- SU1 `Sources/SimUseCore/PlatformRouter.swift:26-65` https://github.com/lycorp-jp/sim-use/blob/81c3089331aa0004fc97cd5330e2b32ca79dd6ce/Sources/SimUseCore/PlatformRouter.swift#L26-L65
- SU2 `Sources/SimUse/Commands/Tap.swift:114-128` https://github.com/lycorp-jp/sim-use/blob/81c3089331aa0004fc97cd5330e2b32ca79dd6ce/Sources/SimUse/Commands/Tap.swift#L114-L128
- SU3 `Sources/SimUse/Commands/Tap.swift:195-265` https://github.com/lycorp-jp/sim-use/blob/81c3089331aa0004fc97cd5330e2b32ca79dd6ce/Sources/SimUse/Commands/Tap.swift#L195-L265
- SU4 `Sources/iOSDeviceBackend/Verbs/IOSDeviceCommand.swift:130-150` https://github.com/lycorp-jp/sim-use/blob/81c3089331aa0004fc97cd5330e2b32ca79dd6ce/Sources/iOSDeviceBackend/Verbs/IOSDeviceCommand.swift#L130-L150
- SU5 `Sources/iOSDeviceBackend/Verbs/IOSDeviceCommand.swift:475-512` https://github.com/lycorp-jp/sim-use/blob/81c3089331aa0004fc97cd5330e2b32ca79dd6ce/Sources/iOSDeviceBackend/Verbs/IOSDeviceCommand.swift#L475-L512
- SU6 `Sources/iOSSimBackend/Sim/GlobalSetup.swift:34-44` https://github.com/lycorp-jp/sim-use/blob/81c3089331aa0004fc97cd5330e2b32ca79dd6ce/Sources/iOSSimBackend/Sim/GlobalSetup.swift#L34-L44
- SU7 `Sources/SimUseCore/DaemonPaths.swift:9-100` https://github.com/lycorp-jp/sim-use/blob/81c3089331aa0004fc97cd5330e2b32ca79dd6ce/Sources/SimUseCore/DaemonPaths.swift#L9-L100
- SU8 `Sources/SimUseCore/Daemon/DaemonServer.swift:15-47` https://github.com/lycorp-jp/sim-use/blob/81c3089331aa0004fc97cd5330e2b32ca79dd6ce/Sources/SimUseCore/Daemon/DaemonServer.swift#L15-L47 ；`:160-175` https://github.com/lycorp-jp/sim-use/blob/81c3089331aa0004fc97cd5330e2b32ca79dd6ce/Sources/SimUseCore/Daemon/DaemonServer.swift#L160-L175
- SU9 `Sources/SimUseCore/Daemon/DaemonClient.swift:128-200` https://github.com/lycorp-jp/sim-use/blob/81c3089331aa0004fc97cd5330e2b32ca79dd6ce/Sources/SimUseCore/Daemon/DaemonClient.swift#L128-L200

**babelcloud/gbox @ 2e83ee895086c285ab4957ae8531bb6532935a85**（LICENSE:1 Apache-2.0）
- GB1 `packages/cli/internal/client/client.go:30-75` https://github.com/babelcloud/gbox/blob/2e83ee895086c285ab4957ae8531bb6532935a85/packages/cli/internal/client/client.go#L30-L75
- GB2 `packages/cli/internal/server/server.go:45-81` https://github.com/babelcloud/gbox/blob/2e83ee895086c285ab4957ae8531bb6532935a85/packages/cli/internal/server/server.go#L45-L81
- GB3 `packages/cli/internal/server/router/api.go:35-68` https://github.com/babelcloud/gbox/blob/2e83ee895086c285ab4957ae8531bb6532935a85/packages/cli/internal/server/router/api.go#L35-L68
- GB4 `packages/cli/internal/server/device_keeper.go:579-584` https://github.com/babelcloud/gbox/blob/2e83ee895086c285ab4957ae8531bb6532935a85/packages/cli/internal/server/device_keeper.go#L579-L584 ；`:814-822` https://github.com/babelcloud/gbox/blob/2e83ee895086c285ab4957ae8531bb6532935a85/packages/cli/internal/server/device_keeper.go#L814-L822 ；`:870-878` https://github.com/babelcloud/gbox/blob/2e83ee895086c285ab4957ae8531bb6532935a85/packages/cli/internal/server/device_keeper.go#L870-L878
- GB5 `packages/live-view/src/lib/separated-client.ts:880-1000` https://github.com/babelcloud/gbox/blob/2e83ee895086c285ab4957ae8531bb6532935a85/packages/live-view/src/lib/separated-client.ts#L880-L1000

**droid-ash/finalrun-agent @ 6cdcae797833a953964c01d5a19ec7453f1d1c72**（LICENSE:1 Apache-2.0）
- FR1 `packages/goal-executor/src/TestExecutor.ts:281-450` https://github.com/droid-ash/finalrun-agent/blob/6cdcae797833a953964c01d5a19ec7453f1d1c72/packages/goal-executor/src/TestExecutor.ts#L281-L450
- FR2 `packages/goal-executor/src/TestExecutor.ts:336-357` https://github.com/droid-ash/finalrun-agent/blob/6cdcae797833a953964c01d5a19ec7453f1d1c72/packages/goal-executor/src/TestExecutor.ts#L336-L357
- FR3 `packages/goal-executor/src/TestExecutor.ts:560-632` https://github.com/droid-ash/finalrun-agent/blob/6cdcae797833a953964c01d5a19ec7453f1d1c72/packages/goal-executor/src/TestExecutor.ts#L560-L632
- FR4 `packages/cli/src/testCompiler.ts:40-90` https://github.com/droid-ash/finalrun-agent/blob/6cdcae797833a953964c01d5a19ec7453f1d1c72/packages/cli/src/testCompiler.ts#L40-L90

**appium/WebDriverAgent @ 3d6a4e03cdd673e540289c610f7e189f8ffea434**；**software-mansion/argent @ f0e04a63e7f292e5f8b739430b05900406691b37**
- WD1 `WebDriverAgentLib/Routing/FBSession.m:115-210` https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Routing/FBSession.m#L115-L210
- WD2 `WebDriverAgentLib/Routing/FBSession.m:440-456` https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Routing/FBSession.m#L440-L456
- AG1 `packages/ios-device-runner/ArgentRunner/ArgentRunnerUITests/CommandJournal.swift:3-134` https://github.com/software-mansion/argent/blob/f0e04a63e7f292e5f8b739430b05900406691b37/packages/ios-device-runner/ArgentRunner/ArgentRunnerUITests/CommandJournal.swift#L3-L134

## 6. 给父任务的建议（可反驳）

**我仍然坚持的**

1. 采用代码作者模型加 op 端口，op 日志只当缓存，不当事实源。e2e 的 A34（终态 delta 要有证据）应该直接作为"缓存通过"的判据。
2. 必须有 MaybeCommitted 这一类型，并且禁止自动重发。sim-use 的 `ambiguousExecution`（SU9）是独立的第二个旁证。
3. Agent 的 done 只是声明，verdict 由 runtime 加确定性断言给出。finalrun（FR3、FR4）和 Arbigent 的空断言默认通过（AB6），都是反例。

**因为这轮源码而改变的**

4. 新增硬约束：结构性拦截不确定前缀。Agent 拿到 `uncertainAction` 之后，同一目标的变更 op 必须先通过一次观察或断言才放行。最终 verdict 里也要保留 `uncertain-commit-unresolved`，不能只靠 prompt 提醒（A31 反例）。
5. 单机 broker 里，每台设备一个串行车道，这一点有上游实现可以参考（A29）。但新设计要把 lease、claim、epoch 持久化，并且明确规定 daemon 重启后正在执行中的 op 一律标为 `unsettled`，不能沿用内存锁。
6. 归属主体不能是客户端自报的 cwd。改成 broker 签发的 workspace token，按每个调用方区分，并且不能有"不带身份就放行"的分支（AD17 反例）。
7. 独立 checker 默认 fail-closed：格式错误、超时、异常都判 inconclusive，inconclusive 不能计为 passed，阻止放行，至少阻止"完整证据"这一档成立。我反对照搬 Artemis 的 fail-open。checker 的证据里不能包含被审 Agent 自己写的 notes，或者必须把这部分标注为"自述证据"。
8. 重试必须区分错误类别。maestro-runner 那种重跑全部失败 flow、driver 不重启的做法（MR3），不能作为默认行为。
9. 只要监听端口就必须鉴权，loopback 不算鉴权，绑定所有网卡就是禁止事项（GB2、GB3 反例）。

**需要父任务决定的取舍**

10. iOS 真机。可选的三条路是：WDA/自有 XCTest runner（有 generation 机制，WD1）、AX audit 通道（sim-use，无坐标、只支持开发签名 App，SU4）、iPhone Mirroring（B12）。我建议主通道用自有 runner，AX audit 作为只读或补充 provider，能力差异在 capability 合同里写明。
11. 分发方式。Go 单二进制（maestro-runner、gbox）和 TS 生态（e2e、agent-device）可以选，但都要避免依赖专有设备端二进制（MR6）。语言选择对上面这些合同没有影响，可以后定。

**真机阶段的验收检查（延期，作为补充）**
- 回放触发 MaybeCommitted 后，Agent 立刻对同一目标再发变更 op，应该被拒绝，或被要求先观察。
- checker 返回格式错误时，verdict 不能是 passed。
- broker 重启后，正在执行中的 op 显示为 unsettled，设备在 reconcile 之前不能再被分配。
