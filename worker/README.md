# @vilox/wright

ViloxWright is the public authoring and intelligent-testing layer. It is the
only package test projects import; the Go Engine remains the authority for
device ownership, native input, Network/Mock, evidence and verdict persistence.

The package exports `defineConfig`, `test`, `fixture`, `Locator`, `expect`,
`flow`, `Agent`, `plan`, `explore`, `freeze`, `replay`, `report` and the typed
`EnginePort`. `Agent` can observe, wait and watch without bypassing the Engine;
actions still enter through the same `attempt.op` admission path. Planning and
reporting use an explicit Engine port and never create a second runner.

Vilox 的唯一作者包。安装匹配的 SDK/runtime 后用 `test`、`test.each(data.csv(...))`、test 级 `fixture`、`expect.ui`、`net.expectHit` 编写用例。

用例必须声明检查项及来源。收集冻结模块图和所有声明的数据资产；执行只读快照。动态资产路径请在 `defineProject({assets:[...]})` 明确列出。没有 beforeAll、suite/worker 级 fixture，也没有自动原生输入重试。`ctx.ui.tap/type` 和 `Locator` 只等待树观察，不重发已经写入输入日志的原生动作；`ctx.ui.locator(selector, obligationId)` 或 `expect(locator, obligationId)` 的期望 ID 必须对应冻结的 `requires` 检查项。需要默认稳定 ID 时可用 `locatorId(selector)` 同时声明同名 obligation。

Flow 支持 `check` 的 UI 与 network 两种 matcher。网络 matcher 使用 `network.scope` 中已冻结的 Mock rule ID；规划器收到 `verification.submit` 的 Mock 和路径时生成同一结构，运行准入会拒绝缺失 scope 或 rule 的快照。

Secret 使用不可解引用的 `{ $secret: "keychain:vilox/..." }`。只有宿主在已授权的输入或后端字段解析；不要把真实密码写入 CSV、源码或 Flow。

作者模块以当前用户身份执行，是本地可信代码，不是文件或网络沙箱。直接绕过 SDK 的文件、网络或工具操作不属于宿主设备控制保证。

Flow 是声明语言，可以单向导出 TS；任意 TS 不保证可逆为步骤图。探索和录制只生成待复核草稿。
