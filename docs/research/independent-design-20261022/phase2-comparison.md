# Phase2 对照报告：独立稿与父稿

## 0. 结论

建议以父稿为主干，补入独立稿的若干具体机制，同时修掉父稿三处会伤到使用的问题。我不推荐采用独立稿。原因是事实层面的：独立稿是在看不到现有源码的情况下写的，模块树、执行器路线、Mac 壳和实施顺序都等于另起炉灶。而当前仓库已经有 Go 的 authority、providers、netplane、orchestrator、store、Tauri desktop、三端 device 目录，并且有历史 Demo 通过记录。按独立稿实施，就会违背用户说的"之前三端都是通的""设备这块暂时别弄了""先交付底座"。

## 1. 实际读到的范围和没做的事

读过的内容：
- 自己的三份交付全文；用户原话摘录；评估标准。
- 父稿四份文档全文。
- CURRENT-SOURCE-REASSESSMENT 前 120 行。
- schema.json 中 `network.open` 和 `NetworkRule` 的开头。
- 源码定向片段：
  - `engine/cmd/viloxd/main.go` 第 40–129 行
  - `engine/internal/netplane/attempt_endpoint.go` 第 30–139 行
  - `engine/internal/lifecycle` 目录列表
  - `authority` 中 unknown 相关测试的 grep
  - `worker/package.json` 的包名
  - `go.mod`
  - `engine/cmd` 中 idle、Singleton、exec 的 grep

没读的内容：IMPLEMENTATION-MATRIX、ARCHITECTURE-REVIEW、reassessment 第 121 行之后、`runtime_recovery.go`、三端原生代码、desktop/src、Mock 规则执行代码。我没有运行任何构建、测试、服务或设备。下文凡是没核过源码的地方都会标"未核"。

## 2. 真实收敛与本质差异

真实收敛的部分（两稿独立得出同一结论，而且我在源码里看到了基础）：
- **单一 Go 运行时，Device、Network、Test 是代码边界而不是三个服务。** 我对"独立得出"有保留，见第 4 节。
- **基础能力不需要测试、模型或设备。** 父稿要求 network-only 不构造 Device。
- **按来源分端点做流量归属；Mock 规则不可变，状态挂在绑定实例上，默认隔离，显式共享。** 我稿里叫 Attachment，父稿叫 Binding，语义等价。父稿还补了"共享序号持久化、重启不归零、发送中断不回滚计数"，这一点比我稿完整。
- **结果未知的输入不重放；重放是显式的新副作用。** 源码里已有 `unknown_maybe_dispatched` settlement 和 fence 测试（`authority/manual_stop_policy_test.go`、`recovery_scope_test.go`），说明这是父稿的现状，不是新发明。
- **失败复测生成新 Run 或 RunPlan，原报告不改。**
- **四个入口从同一份合同目录投影。**
- **gRPC 流式结构化编辑不承诺；QUIC 和 pinning 如实声明边界。**

本质差异如下：

| 机制 | 独立稿 | 父稿 | 判断依据 |
|---|---|---|---|
| 实施基线 | 新写全部模块 | 沿用现有包，按职责提取 | 父稿对。源码已有 `authority`、`netplane` 等真实实现，用户明确说现有可用 |
| Harmony 执行器 | 系统 uitest，按 hmdriver2 逆向协议，不需要自有 App | 官方 UiTest HAP（`device/harmony`） | 父稿依据更强。我依赖的是第三方逆向，官方 arkxtest 我没读成 |
| Mac 壳 | SwiftUI + WKWebView | Tauri + React，与 Web 同一份构建 | 现有是 Tauri（`desktop/src-tauri`），我误判了现状。两者都是"一套 UI"，重写没有收益 |
| 浏览器鉴权 | token 放在 URL fragment | 同源会话加 browser principal、Origin 校验、防伪标识 | 父稿更安全。fragment 里的 token 会进入页面历史和扩展可见范围 |
| 多实例与跨库 | SDK 找不到引擎时拉起 `lifetime:client` 私有引擎，租约只在单个引擎内有效 | 固定共享目录下的 OS 硬件锁加 owner 引用 | 我稿有漏洞：私有引擎能和 Studio 同时 exclusive 操作同一台手机 |
| Mock 状态在多个 case 间的重置 | 一个 Run 一个 Attachment，`once` 会被第一个 case 消耗 | 每个隔离 attempt 一个新 endpoint，入口交付过设备 App 时还要终止 App | 我稿缺状态重置；父稿代价高（每 case 重启 App），自己也承认要实测 |
| unknown 的核查 | 按动作类型列出只读核查项（安装→查包；提交→查该时间窗的请求），能判定就自动定性 | "只读核查/独立恢复"，没有给动作级核查目录 | 我稿在可操作性上更具体，值得吸收 |
| 用例形态 | 只有 TS | Flow 与 TS 两种 sourceKind，各有一份权威源 | 父稿的 Flow 已在现有 verification/draft 链上。两种形态的维护成本是真实的，但删 Flow 就是删现有能力 |
| 作者 worker | 未明确，隐含每个 Run 一个 Node | 每个活跃 attempt 一个独立 Node 进程，未经测量不池化 | 父稿在 1000 case 时冷启动成本未知，需要实测 |
| 断点拦截 | 矩阵里对 HTTP 写了"是" | 明确写成未设计的扩展 | 父稿诚实；我稿没有超时、背压、结算设计就承诺了 |

## 3. 最严重的遗漏或矛盾

### 独立稿（我自己的）

1. **不了解现有实现。** 这对用户偏好和实施风险影响最大。删除项里写"删除旧代码而不是并存"，却没有列出哪些现有包保留，等于默认全部重写。
2. **Run 级 Attachment 的计数跨 case 共享。** 这和"case 互相独立"自相矛盾。
3. **执行器 journal 的 `notAccepted → 可安全重发` 缺少执行器实例身份或 epoch。** 执行器重启后 journal 为空，返回 notAccepted 会被误判成"未发生"。父稿绑定了 provider、journal、controller、epoch，并且已在源码里体现。
4. **私有引擎缺少跨实例设备锁**（见上表）。
5. **"钥匙串存 CA 私钥"列为删除项，依据只是 mobilecli 的一条 import。** 证据不足，而且父稿的 Keychain 用于证据密钥，和 CA 是两件事，我混在了一起。
6. **`obligations.yaml` 与用例代码是两份需要同步的来源。** 这属于管理仪式，会制造第二个事实源（违反标准 9）。
7. **断点拦截承诺过度；Web 页面离线后怎么重新启动引擎也没写。**

### 父稿

1. **原库丢失后设备永久 blocked，而且禁止手工放弃。** 只要状态库损坏或被删，Vilox 就再也不能控制这台手机，这会让"快速、稳定"的用户体验直接崩掉。合理做法是：允许用户显式声明已人工复位，把旧 unknown 记为 `abandoned-by-user`。这条记录永不计为成功，报告里永久保留，然后才放行新 owner。这不是证明，而是可审计的人工决定。
2. **每个隔离 attempt 都要退役端点并终止 App，1000 case 就是 1000 次 App 冷启动，再加 1000 次 Node 冷启动。** 父稿把隔离设为默认，却没给出成本数据，和"高性能"的诉求有张力。
3. **现状描述基本属实，我核到了：**
   - `network.open` 必填 `deviceId`、`listenAddress`、`sourceAddress`（schema 第 9656 行起）。
   - `endpointReservations` 每次分配都 `DB.List` 全部 `network_endpoint`；`ensureAttemptEndpoint` 再扫一遍历史；端口从 49152 线性扫到 65535。
   - `viloxd` 的 `Singleton` 锁用的是 `client.DefaultRoot()`，与 `--state` 无关。这其实说明当前单实例锁不按 stateRoot 划分，父稿说"用户全局 Singleton"准确。
   - `engine/cmd` 里没有 idle 退出。
   - MCP 只发 `bootstrap.mcp`、`view` 两个 scope。
   - 包名仍是 `@vilox/wright`。

   这些我都核到了。我没核到的是"Mock rules 没有计数状态"：只 grep 了 netplane，没找到计数实现，没有读 Mock 执行代码。
4. **工作区刷新用的是事件失效加分页快照，同时文档里保留了现有 full/live 机制的长段描述。** 实施者容易读出两条链。建议把 EXECUTION-CONTRACTS 中 full/live 一节移到"被替换的现状"附录。
5. **文档密度本身就是实施风险。** "不能……"的否定句大量堆叠，owner 很清楚，但缺少每条合同对应的正向接口签名。schema 是唯一真源，可目标操作（`device.app.launch` 等）还没有进 schema，文档和 schema 之间存在空窗。

## 4. 有争议机制的优先次序与未核范围

按"影响用户可用性 × 不确定性"排序：

1. **跨库 owner 与 blocked 恢复。** 父稿有源码基础（unknown fence 测试），人工放弃路径缺失。未核：`runtime_recovery.go` 的实际逻辑。
2. **attempt 隔离的代价。** 我的替代方案是：默认在同一端点上为每个 case 生成新的 binding 状态世代（重置计数，不换端口，不杀 App）；只有用例声明需要因果归属时，才用新端点并退役 App。风险在于上一个 case 的长连接晚到流量会落进新世代，父稿正是为此设计。这必须靠实验决定，不能靠论证。
3. **unknown 的只读核查目录。** 吸收我稿的按动作分类核查。未核：现有 recovery 是否已有类似的 probe。
4. **长期流量保留。** 父稿只说配额会明确 partial，没有默认值，也没有"被报告引用的流量固定保留"的规则。我稿有 2GB/14 天加 pinned。可以吸收。
5. **第三方独立依赖。** 两稿都承认 SDK 仍需 Go runtime。父稿更完整：不在安装脚本里下载，缺失时报 `RUNTIME_NOT_INSTALLED`。保留父稿。
6. **跨入口与空闲关闭。** 父稿 5 分钟、我稿 10 分钟，都只是产品初值。父稿规定网页不能拉起进程，比我稿完整。
7. **MCP tasks。** 我稿提出 tasks 加 runId 回退；父稿以 verificationId 和 `request.status` 查询。Codex 是否支持 tasks，两边都没验证。

## 5. 对用户原话的误读与预设影响

可以观察到的误读：
- 我把"完全重做、不兼容老逻辑"读成了重写实现。结合"三端都是通的""先交付底座""设备这块暂时别弄了"，用户的意思更像是删掉兼容层和旧请求，而不是推翻现有执行器。
- "之前的 mac vilox 支持 mac、网页"说明 Mac 壳已经存在。我改成 SwiftUI，属于误读。
- 关于 lane 失败行为，原话是"只跑失败的 case……再整体跑"，没有说失败后 lane 是否继续。我把它列为开放问题是对的；父稿写"先停止有问题的平台后续输入"，原话里没有直接依据。

可能的预设影响：phase1 背景摘要里已经出现了 viloxd 和 Go 相关的命名，我的"Go 单二进制"结论和父稿高度一致，不能排除受到命名的引导。我的选型理由（分发、go-ios、x/net/http2）是事后可以独立成立的，但"独立收敛"这个说法要打折扣。三包 SDK 是用户确认过的命名，不算收敛证据。

## 6. 最终推荐：以父稿为主干，做以下增删改

保留父稿：
- 模块与路径映射、跨库 OS 锁和 owner 引用、browser principal、Binding 共享状态的持久序号、协议矩阵的诚实边界、SDK 与 runtime 的安装说明、Flow 与 TS 并存。

修改父稿：
1. 增加"用户声明人工复位"的放弃路径（见第 3 节父稿第 1 条），替换"原库丢失即永久 blocked"。
2. attempt 隔离改成二选一，最终由实验结果决定：binding 世代重置（默认候选）或端点退役加 App 终止（声明因果归属时用）。
3. 为 unknown 增加动作类型到只读核查项的目录，并写进合同。
4. 给出流量保留默认值和 pinned 规则。
5. full/live 现状描述移入附录，目标 Device/Network 操作先进 schema 草案，再改文档。
6. Node worker 每 attempt 一个进程，标为"待测初版"，允许按 lane 加文件级隔离复用。
7. 可选吸收 `net.idle(source, quietMs)`。它只是等待条件，不是业务断言。

删除我稿的：SwiftUI 壳、Harmony 无自有 App 路线、URL token、私有 `client` 生命周期引擎、`obligations.yaml`、HTTP 断点"是"、整体重写式的实施顺序。

## 7. 最需要补的源码证据和实验

源码证据：
- `runtime_recovery.go` 和三端 provider 的恢复路径，确认原库缺失时的实际行为。
- netplane 的 Mock 执行代码，确认现在有没有计数和顺序状态。
- MCP 入口的 scope 授予逻辑。
- Codex 客户端是否支持 MCP tasks。

实验：
1. 同一 App 在三端各冷启动 50 次，记录耗时，用来给"每 attempt 终止 App"定价。
2. Node worker 冷启动与按 lane 复用的对比（300 和 1000 case）。
3. binding 世代重置时，晚到长连接流量的错误归属率。
4. 端点分配扫描历史在 10⁴、10⁵ 条记录下的耗时。
5. 删除状态库后，同一台设备在新 stateRoot 下的实际行为。
6. 代理的 passthrough、捕获、完整捕获三组在 HTTP、H2、gRPC 下的 p95 延迟、CPU 和 RSS。

以上都需要父线程或实施者实际运行。我这轮没有做，也不能当成验收依据。
