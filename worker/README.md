# @vilox/wright

WebView 的 `toHaveText()` 对实际显示文本和期望文本都合并连续 Unicode 空白并去除首尾空白；`toHaveValue()` 保持精确比较。原始 DOM 证据不被修改；截断或受保护的文本仍不可判定。

ViloxWright is the public authoring and intelligent-testing layer. It is the
only package test projects import; the Go Engine remains the authority for
device ownership, native input, Network/Mock, evidence and verdict persistence.

The package exports `defineConfig`, `test`, `fixture`, `Locator`, `expect`,
`flow`, `Agent`, `plan`, `explore`, `replay`, `report` and the typed
`EnginePort`. `Agent` can observe, wait and watch without bypassing the Engine;
actions still enter through the same `attempt.op` admission path. Planning and
reporting use an explicit Engine port and never create a second runner.

Freezing a reviewed draft is an explicit Studio or interactive CLI action
through the Engine's `case.freeze` method. Wright's authoring credential cannot
approve a draft, so the SDK does not expose a misleading `freeze()` shortcut.

When author code calls `plan`, `explore`, `replay` or `report` outside an attempt,
the host injects `VILOX_ENGINE_SOCKET` and `VILOX_ENGINE_TOKEN` (and optionally
`VILOX_WORKSPACE_ID`). Wright performs the Engine schema handshake before the
first request and fails closed if either host credential is missing or the
protocol/schema hash differs. Attempt workers continue to use their scoped
`VILOX_SOCKET`/`VILOX_ATTEMPT_TOKEN` credential.

Vilox 的唯一作者包。安装匹配的 SDK/runtime 后用 `test`、`test.each(data.csv(...))`、test 级 `fixture`、`expect.ui`、`net.expectHit` 编写用例。

构建生成 `dist/runtime.json` 的确定内容清单。SDK 身份覆盖 `package.json` 和
全部编译后的 SDK JavaScript、JSON（包括协议和 schema）；Worker 身份另覆盖
启动器、递归生产依赖、已安装的可选依赖及实际 Node 可执行文件字节。清单在
收集和 attempt 启动边界按实际文件校验，缺失、额外文件、内部符号链接或内容变化
均拒绝准入，原冻结定义不能继续使用已变更的运行时。此校验不在每次设备动作重复。
项目安装的 SDK 只用于核对完整 SDK 身份，作者导入随后绑定 Engine 提供的同一份
公共运行时，不执行项目 SDK 的另一套依赖，也不形成第二个 SDK 实例。

用例必须声明检查项及来源。收集冻结模块图和所有声明的数据资产；执行只读快照。动态资产路径请在 `defineConfig({assets:[...]})` 明确列出。没有 beforeAll、suite/worker 级 fixture，也没有自动原生输入重试。`ctx.ui.tap/type` 和 `Locator` 只等待树观察，不重发已经写入输入日志的原生动作；`ctx.ui.locator(selector, obligationId)` 或 `expect(locator, obligationId)` 的期望 ID 必须对应冻结的 `requires` 检查项。需要默认稳定 ID 时可用 `locatorId(selector)` 同时声明同名 obligation。

Flow 支持 `check` 的 UI 与 network 两种 matcher。网络 matcher 使用 `network.scope` 中已冻结的 Mock rule ID；规划器收到 `verification.submit` 的 Mock 和路径时生成同一结构，运行准入会拒绝缺失 scope 或 rule 的快照。

Flow 的 `type: {id: username, value: "alice"}` 默认替换输入框内容；`replace: false` 明确表示追加，`replace: true` 明确表示替换。录制和探索会保留原操作的追加/替换参数，冻结和导出不会改变它们。`Locator.type(text)` 默认追加，`Locator.fill(text)` 始终替换；两者共享当前树的唯一定位、可操作性检查和一次原生输入派发。

Secret 使用不可解引用的 `{ $secret: "keychain:vilox/..." }`。只有宿主在已授权的输入或后端字段解析；不要把真实密码写入 CSV、源码或 Flow。

作者模块以当前用户身份执行，是本地可信代码，不是文件或网络沙箱。直接绕过 SDK 的文件、网络或工具操作不属于宿主设备控制保证。

Flow 是声明语言，可以单向导出 TS；任意 TS 不保证可逆为步骤图。探索和录制只生成待复核草稿。

`test.beforeEach(fn)` / `test.afterEach(fn)`（也可直接导入 `beforeEach` /
`afterEach`）只作用于同一作者文件中的测试，包括写在 hook 声明之前的测试。
同阶段按声明顺序执行；每个选中测试在自己的 attempt 进程中执行
beforeEach → 测试体 → 全部 afterEach → fixture 逆序清理。beforeEach 失败会
跳过测试体，afterEach 与已建立的 fixture 仍清理；某个清理失败不会跳过其余清理。
同一 fixture 在本次 attempt 只建立一次，可供 hook 与测试体共享，不跨进程共享
可变值；hook 顺序及源码进入冻结注册 hash，执行期间不能再注册测试或 hook。
阶段切换先等待本次已发起的 SDK 操作结算；取消后允许本地及后端清理，禁止新原生
输入。无法结束的用户回调仍受 Engine 的 attempt 超时和进程终止约束，进程终止
不代表外部资源已清理。结果保留全部阶段错误的固定代码，不输出异常中的私密值。

`agent.check(expectation, obligationId)` 对冻结的 visual 检查项发起独立只读模型复核，
保留 `model_review` 来源；它不能单独产生确定性业务通过。像素基线比较使用
`expect.visual(id, baseline).toMatch()`。两类检查不共用含义。

```ts
test('标题布局', {
  requires: { summary: { source: 'visual', sourceStrength: 'model-review' } },
}, async ({ agent }) => {
  await agent.check('标题完整可见且未被导航栏遮挡', 'summary');
});
```

此模型检查可以提供复核证据；业务通过还需独立确定性检查。
RPC 数值读取使用 Node 24 的原始 JSON token 核对；超出安全整数范围明确返回
`UNSAFE_JSON_INTEGER`，不会把舍入值、BigInt 或静默转换的字符串交给作者代码。
同一校验覆盖收集输入、项目配置和 MockSet，逐个检查后再合并 scope；不能安全表示的
整数或非有限数会拒绝收集，不会冻结舍入值或 `null`。普通有限小数与字符串按 JS 语义处理。
Engine 的 JSON 抓包、规则存储、草稿续写和 Mock ZIP 导出保留原始 JSON 数值；
这不代表任意 JSON 数值都能进入 JavaScript 作者运行时。不要为通过校验改变业务字段类型；
ProtoJSON 的 int64／uint64 字符串遵守其自身协议。

WebView 的 `WebLocator.click()` / `fill()` 会在目标位于视口外时先调用 Engine
的 `web.scroll`，读回新的 DOM 与原生观察后才发送点击或输入；滚动有独立输入 ID
和回执，未知或取消时不会继续激活目标。`scrollIntoViewIfNeeded()` 可显式调用同一
链路。`read`、`waitFor` 和断言只读取，不会隐式滚动。
