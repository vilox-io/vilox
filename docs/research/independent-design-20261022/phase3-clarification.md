# Phase3 纠错：修正后的取舍与未决项

这一轮读过的材料：phase2-comparison.md、BACKGROUND.md（grep 定位）、independent-design.md 和 alternatives A9 的相关行、parent-source-checks 里 journal 全文和 hmdriver2 第 120 行到文件末尾。`runtime_recovery.go` 我只读了一部分：grep 全文，再细读第 209–258、403–482、737–766 行。任务给的路径 `engine/internal/orchestrator/runtime_recovery.go` 不存在，实际文件在 `engine/internal/authority/` 和 `providers/` 下。没有运行任何东西。

## 1. 失败后怎么停：纠正 phase2

phase2 说父稿"停止失败平台"没有原话依据，这个判断不对，撤回。两段原话合起来，默认行为可以定成这样：

- **当前 case**：按真实结果结算，可能是 failed、unknown 或 completed，不改写。
- **停哪些 lane**：先分清失败类型。
  - 执行器或输入类故障（INPUT_MISMATCH、执行器报错、设备丢失、unknown）：停止使用同一故障组件的所有 lane，例如同一 iOS 输入执行器版本。
  - 其它平台和设备上的 lane 跑完已经派发的部分，之后不再派发新 case。原话"不用继续跑"针对的是出问题的链路，不能扩大成全局急停。
  - 被测 App 的断言失败只算 case 失败，lane 继续跑。这一项可以配置。
- **修好之后**：新建 RunPlan，集合 = 原 failed + unknown + 因停止而未执行的 case，并引用原 Run。全部通过后，再新建一次全量 Run。验收看全量结果，只跑失败集不算验收。
- **资源记录**：每个 Run 都记录 Vilox 进程树的 CPU、RSS 和进程数采样，对应"注意看 CPU"。
- **旧服务关闭**：只关闭用户点名的旧服务。

## 2. 三包与 Go 的锚定：纠正

BACKGROUND 第 35 行的原意是："用户确认的是 @vilox/test 这个名字，@vilox/device 和 @vilox/network 只是复用诉求，包的数量要独立判断。"A9 写"用户已确认三个包名，所以保留三包"，phase2 写"三包是用户确认的命名"，这两处都是错的。

修正后的建议：@vilox/test 必需。device 和 network 做成独立包还是一个包的子路径导出，先待定，按实测的依赖体积和安装成本来定。名字已经有诉求，不等于必须三层。

Go 的锚定也要更准确：
- BACKGROUND 第 25 行出现过"不能只凭 Go"，第 9、31 行说用户不坚持既有路线，也不要强行保留或推翻某种语言。所以 Go 是历史背景，约束是开放的，不是硬指定。
- 我在 BACKGROUND.md 里没有 grep 到 viloxd，phase2 说"背景摘要出现 viloxd"这一点不成立。TASK.md 我没复核。
- 锚定确实存在，因为 Go 被提到过，但只是弱锚定。

## 3. journal 与输入、取消

**journal 文件本身的问题。** 从这个文件看，status 查不到 entry 就返回 notAccepted。而 pruneIfNeeded 在超过 64 条时会按顺序删掉最旧的 entry，accepted 和 started 状态的也会被删。所以即使在同一个 epoch 里，"查不到"也可能有三种情况：
- 被淘汰了；
- 传输层已经收到但还没 accept；
- commandId 为空，根本没记录。

结论是：notAccepted 不能推出 never-admitted，也就不能据此安全重发。上游的调用方我没读到（src 里 grep 不到调用点），所以无法判断 agent-device 整体是不是另有防护。这个结论只针对这个文件。

**推荐的 journal 合同：**
- 每个 runner 实例生成 instanceId，每条命令带单调递增的 seq。
- status 除了返回 entry，还要返回两个值：
  - highWaterSeq：本实例接收过的最大 seq；
  - oldestRetainedSeq：当前还保留的最旧 seq。
- 判定规则：
  - instanceId 相同，且 seq > highWaterSeq：判 never-admitted，允许用同一个 actionId 重发一次。
  - seq ≤ highWaterSeq 但 entry 已不在：判 `unknown_evicted`，不重发。
  - instanceId 不同：判 unknown。
- 淘汰时只删终态 entry。未终态的 entry 占满时，拒收新命令（背压），而不是删掉它们。

**iOS 输入失败后"降频重打一遍"：有问题。** 失败时可能已经输入了一部分，重打会造成重复字符。另外 search-as-you-type 这类场景，每次键入都会触发业务请求。改成先读回再决定：
- 读回值等于输入前：允许按原方式重试一次，并记录为新的副作用。
- 读回值等于目标：判成功。
- 读回值是部分或其它内容：
  - fill 可以显式地清空再整体设置，作为新的一次 attempt 记录；
  - append 不自动重试，直接报 INPUT_MISMATCH。
- 密码框读不回值：判 unknown，不自动重试。

这也和用户"有问题就停，修好"一致，不靠盲重试掩盖问题。

**取消当前 Action 直接记 cancelled：有问题。** 正确行为分两层：
- Action 已经派发的：状态记 `cancel_requested`，最终按真实结算记 completed、failed 或 unknown_maybe_dispatched。
- 只有还没派发的 Action 记 cancelled。
- Run 层可以显示 cancelled，但 Action 层的 unknown 要保留。

## 4. 原库丢失后的恢复：撤回"口头声明放行"

**我读到的现状：**
- recovery 的整条链都锚定在原 store 的记录上：intent、hold、preparation、owner。
- 阶段依次是 producers_closed、shutdown/boot_confirmed、preparing，最后写入 runtime_recovery_proof。
- 证据要求包括：HostBootUUID、新实例和旧实例不同、OldInstanceAbsent、RunnerAbsent、DiskIdentity 一致。
- 完成时的事件带 `originalEffectsRemainUnknown: true`。
- 我读到的 native_inputs 路径要求 `Kind == "simulator"`。注释里说真机走另一份 boot 合同，那部分我没读。

所以原库丢失时，这条链确实走不通。但这属于"缺少可信的关闭证据，暂时无法接管"，不是"设备永久不能用"。phase2 把用户口头声明当作副作用已经结束，这个说法撤回。

**独立恢复（后续候选，本轮合同不完整）：**
1. **证明没有活着的旧引擎**：拿到 OS 硬件锁就说明当前没有活着的 Vilox 引擎持有这台设备。注意它不能证明设备上的 runner 已经停了。
2. **确认设备身份**：硬件和实例身份用 UDID / hdc serial / adb serial 加 PlatformIdentityRef。
3. **证明旧生产者已关闭**：
   - 模拟器：沿用现有的 shutdown→boot 证据链。
   - 真机：需要一次实测的重启边界（boot identity 发生变化）。Android 可以候选 `/proc/sys/kernel/random/boot_id`。iOS 和鸿蒙从哪里取 boot identity 待证。
4. **新库记录**：写入一条 `historical_unknown_unenumerable`，因为旧的 input 清单已经丢了。它永不计为成功。后端已经产生的副作用永远无法证明。

**可选的降级路径**：`takeover --unproven`，需要用户显式授权，并且要先拿到 OS 锁。之后设备标记为 provenance: unproven，直到出现一次实测边界之前，所有 Run 都带污染标记。安全损失：设备上旧 runner 正在执行的命令可能还会落地。

## 5. 流量归属分级：替代"binding 世代"

phase2 的 binding 世代方案有一个结构性问题：旧 case 迟到的请求来自 App 进程的连续性，比如定时器或后台任务，不是随机误差。实验只能测出它出现的频率，不能证明它不会发生。所以改成按证据强度分级，每条流量都标注归属等级：

| 等级 | 用在哪里 | 怎么划边界 | 能声称什么 |
|---|---|---|---|
| T0 时间重叠 | 日常抓包、共享 scope | 不划边界，只标"在 case X 时间窗内观察到" | 不能做因果声明 |
| T1 连接边界 | 普通用例的默认 | 代理主动关闭旧世代所有客户端连接（H2 发 GOAWAY，H1 发 close），边界之后的新连接归新世代 | 能观察 UI 和网络；不能声称"这条请求由本 case 引起"；计数类 Mock 遇到意外请求时把 case 标为可疑 |
| T2 进程边界 | 断言计数、顺序、"无多余请求"、once 类 Mock | 终止 App，再加上 T1 | 可以做因果归属，但仍排除不了扩展、其它 App 和系统流量 |

T1 不用杀 App，比每 case 冷启动便宜，而且不会虚假声称因果。关连接会让正在进行的请求失败，这一点要在报告里写明。

**Node 按 lane 池化**：只做文件级隔离，隔离不了 timer、全局变量、ESM 模块缓存（加载后无法卸载）、挂起的 socket、monkey patch、process.env。worker_threads 配合 terminate() 是一个候选，但 env、fd 和 native addon 仍然是进程共享的。在 reset 合同写完并做完基准测试之前，默认仍然每个 attempt 一个进程。

## 6. 鸿蒙执行器：不判谁更优，只列候选与待证

hmdriver2 并不是"不需要任何受管材料"：
- 它会把一个版本固定的二进制 `uitest_agent_v1.1.0.so` 推送到 `/data/local/tmp`；
- 用 `kill -9` 杀掉设备上所有匹配 `uitest start-daemon singleness` 的进程，包括其它工具的；
- 然后重新拉起 daemon。

它还会破坏多工具共存。我此前的"无需自有 App"说法不准确。

候选有三个：
- H1：现有的 UiTest HAP；
- H2：uitest daemon 加 agent.so；
- H3：直接调用 arkxtest 的 uitest 命令行。

三者都需要验证同几项：
- 材料来源和许可；
- 能不能只结束自己记录过的 pid；
- 是否支持命令 journal 和 status 查询；
- 能否给出关闭证明；
- 手势稳定性（这是用户历史上报过的问题）。

官方调用链我还没读，这里先不做定论。

## 7. 最终取舍

**明确保留父稿的部分**：
- 模块和路径映射；
- 跨库 OS 锁；
- browser principal；
- 持久化的共享序号；
- 协议边界说得诚实；
- 缺少 runtime 时报 RUNTIME_NOT_INSTALLED；
- Flow 和 TS 两种用例形态并存；
- 现有的模拟器恢复证据链。

**应该改的部分**：
- 失败停止的范围按第 1 节的规则写；
- 流量归属按 T0/T1/T2 分级；
- journal 加 seq 和 highWater；
- 输入失败先读回再决定；
- 取消分两层；
- 补流量保留的默认值和 pinned 规则；
- full/live 现状描述移到附录；
- 目标操作先进 schema。

**需要先做设计、读源码或跑基准再定的部分**：
- 真机的独立恢复（boot identity）；
- 鸿蒙执行器 H1/H2/H3 选型；
- worker 的 reset 合同；
- device 和 network 是否拆成独立包；
- T1 关连接对 App 的副作用；
- App 和 Node 冷启动的成本。

**独立原稿经得住质疑的点**：
- 按动作类型列出的只读核查目录；
- 输入读回校验和 INPUT_MISMATCH（但重试规则按第 3 节修正）；
- 流量保留默认值加 pinned；
- `net.idle`。

验收方式不变：上面这些都还只是设计。需要实测的有：同一 epoch 内的 journal 淘汰、T1 关连接后的串案率与 App 行为、真机 boot identity、鸿蒙三条候选路线的稳定性对比、CPU 和 RSS 采样。
