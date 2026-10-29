# @vilox/test

WebView 的 `toHaveText()` 对实际显示文本和期望文本都合并连续 Unicode 空白并去除首尾空白；`toHaveValue()` 保持精确比较。原始 DOM 证据不被修改；截断或受保护的文本仍不可判定。

This private package supplies the built-in `@vilox/test` author module and
attempt runtime shipped with Vilox. Test projects do not install it from npm; the Go Engine remains the authority for
device ownership, native input, Network/Mock, evidence and verdict persistence.

普通 Locator 的 count、textContent/inputValue、enabled/focused/checked、bounds 以及键盘状态通过 Engine 的 `native.read` 读取实际语义值，不截图，也不创建可用于输入的观察锚点。明确需要完整观察时使用 `ctx.ui.observe({projection: "tree" | "pixels" | "combined"})`，省略选项默认 combined。操作仍在派发前读取并验证当前原生目标；读值不能直接提供输入授权。

`agent.waitFor(predicate, options)` 默认向谓词提供树观察。图像谓词明确指定
`projection: "pixels"` 或 `"combined"`；自行查询 WebView、流量或其他状态的谓词使用
`projection: "none"`，此时不额外读取设备，参数为 `undefined`。同一个总期限覆盖读取、
谓词和间隔，观察请求收到该期限的取消信号；等待不执行输入，也不代表业务检查通过。

The package exports `defineConfig`, `test`, `fixture`, `Locator`, `expect`,
`flow`, `Agent`, `plan`, `explore`, `replay`, `report` and the typed
`EnginePort`. `Agent` can observe, wait and watch without bypassing the Engine;
actions still enter through the same `attempt.op` admission path. Planning and
reporting use an explicit Engine port and never create a second runner.

Freezing a reviewed draft is an explicit Studio or interactive CLI action
through the Engine's `case.freeze` method. The program delegation cannot
approve a draft, so the SDK does not expose a misleading `freeze()` shortcut.

When author code calls `plan`, `explore`, `replay` or `report` outside an attempt,
`vilox --workspace ID exec` injects `VILOX_ENGINE_SOCKET` and `VILOX_ENGINE_TOKEN` (and optionally
`VILOX_WORKSPACE_ID`). `exec` defaults to read-only access (`report`); requests
that plan or start a run need explicit `--scopes '["run"]'` and the workspace
`program.run` policy. Device and Network domains are independent and use the
same Engine API without this author module. The author API performs the Engine schema handshake before the
first request and fails closed if either host credential is missing or the
protocol/schema hash differs. Attempt workers continue to use their scoped
`VILOX_SOCKET`/`VILOX_ATTEMPT_TOKEN` credential.

Vilox 内置的测试作者模块，随匹配的 Runtime 提供，不单独发布 npm 包。使用 `test`、`test.each(data.csv(...))`、test 级 `fixture`、`expect.ui`、`net.expectHit` 编写用例。

构建生成 `dist/runtime.json` 的确定内容清单。SDK 身份覆盖 `package.json` 和
全部编译后的 SDK JavaScript、JSON（包括协议和 schema）；Worker 身份另覆盖
启动器、递归生产依赖、已安装的可选依赖及实际 Node 可执行文件字节。清单在
收集和 attempt 启动边界按实际文件校验，缺失、额外文件、内部符号链接或内容变化
均拒绝准入，原冻结定义不能继续使用已变更的运行时。此校验不在每次设备动作重复。
收集器直接把 `@vilox/test` 绑定到 Engine 指定并已校验的同一份内置运行时；不解析
项目中同名 npm 包，也不执行它的依赖。收集产物保留此运行时身份，执行时必须匹配。
编辑器类型配置与普通 Node 裸运行是不同边界；没有 Vilox 的收集/执行工具不能直接运行导出的 TS。

用例必须声明检查项及来源。收集冻结模块图和所有声明的数据资产；执行只读快照。动态资产路径请在 `defineConfig({assets:[...]})` 明确列出。没有 beforeAll、suite/worker 级 fixture，也没有自动原生输入重试。`ctx.ui.tap/type` 和 `Locator` 只等待树观察，不重发已经写入输入日志的原生动作；`ctx.ui.locator(selector, obligationId)` 或 `expect(locator, obligationId)` 的期望 ID 必须对应冻结的 `requires` 检查项。需要默认稳定 ID 时可用 `locatorId(selector)` 同时声明同名 obligation。

Flow 支持 `check` 的 UI 与 network 两种 matcher。网络 matcher 使用 `network.scope` 中已冻结的 Mock rule ID；规划器收到 `verification.submit` 的 Mock 和路径时生成同一结构，运行准入会拒绝缺失 scope 或 rule 的快照。

Flow 的 `type: {id: username, value: "alice"}` 默认替换输入框内容；`replace: false` 明确表示追加，`replace: true` 明确表示替换。录制和探索会保留原操作的追加/替换参数，冻结和导出不会改变它们。`Locator.type(text)` 默认追加，`Locator.fill(text)` 始终替换；两者共享当前树的唯一定位、可操作性检查和一次原生输入派发。

目标可能在屏幕外时，Flow 使用 `scrollIntoView: {selector: {id: submit}}`，可显式指定 `direction: up/down/left/right`。它调用与 `Locator.scrollIntoViewIfNeeded()` 相同的 Engine 定位滚动操作：已可见时不滑动，需要滚动时保留原生输入与回执；失败或中断不会继续点击。`scroll` 仍表示对指定容器滑动一次，二者不互相回退。

输入、附件、报告和模型上下文保留原始内容。Flow 使用 `value`、`text` 或声明的 `valueFrom` 参数提供输入，不使用凭据引用。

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


## Goal execution

`agent.act(goal, { inputs, until, allowVision })` advances a complete goal through the Engine's shared goal loop. Named inputs require exact `text` and `replace` values. Completion conditions use a portable selector, `visible`/`text`/`checked`, and an explicit expected value. A result contains actual child inputs and recorded steps; completing an operation is not a business verdict. The author runtime creates one `operationId` before submission. The obsolete `hints` and single-input result shape are not accepted.

Set `decisionSource: "host"` to let an external host answer the same Engine-issued finite questions using `goal.get`/`goal.decide`; Engine retains ordering, input and cancellation ownership. This mode does not require a configured decider and does not qualify the initial run as AI-free. Optional `web: {url, rootPath, until}` binds App-owned DOM targets through the existing WebView Manager. Fixed `web` Flow actions and `check.web` preserve that scope and named input data; capture-local IDs are not reusable selectors. Model-dependent `act` steps remain ineligible for zero-model qualification, including host-guided steps.

Flow supports `setup`, `steps`, and `cleanup` arrays using the same interpreter. Typed steps retain `valueFrom` references; `until` records explicit conditions; `scroll` records a portable container and direction. An `act` step remains model-dependent. `vilox case qualify` runs controlled Flow through fresh attempts with inference forbidden; arbitrary TypeScript is not automatically certified model-free.


### 按用途读取界面

`agent.query(instruction, schema)`默认只取树，结构化结果由生成用途回答。
图像问答明确传`{ projection: "pixels" }`或`combined`，使用视觉用途；
传`observationId`可复用同一设备/App的已有帧。

`agent.readText({ observationId?, bounds? })`使用单独分配的文字提取用途，
支持RapidOCR API及具备图像能力的Chat Completions／Anthropic连接。
ROI不缩放；返回原文、原图坐标四边形、真实OCR score（如果有）、
reader配置身份和来源证据。结果是普通只读事实，不提供click/type；
模型或OCR结果不等于检查通过，也不能当作稳定原生selector。

`agent.act`的有限候选决策继续使用Decision／Jev协议；传图不会把决策
改为通用视觉生成。Jev图像资产需显式开启experimentalImages，否则
明确失败。普通selector操作、确定性网络检查、固定图像基线无需模型。
