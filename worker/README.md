# @vilox/test

WebView 的 `toHaveText()` 对实际显示文本和期望文本都合并连续 Unicode 空白并去除首尾空白；`toHaveValue()` 保持精确比较。原始 DOM 证据不被修改；截断或受保护的文本仍不可判定。

This private package supplies the built-in `@vilox/test` author module and
attempt runtime shipped with Vilox. Test projects do not install it from npm; the Go Engine remains the authority for
device ownership, native input, Network/Mock, evidence and verdict persistence.

普通 Locator 的 count、textContent/inputValue、enabled/focused/checked、bounds 以及键盘状态通过 Engine 的 `native.read` 读取实际语义值，不截图，也不创建可用于输入的观察锚点。明确需要完整观察时使用 `ctx.ui.observe({projection: "tree" | "pixels" | "combined"})`，省略选项默认 combined。操作仍在派发前读取并验证当前原生目标；读值不能直接提供输入授权。

临时遮罩应先等待真实状态变化，再重新定位目标点击：

```ts
await ctx.ui.getByTestId('loading-mask').waitFor({ state: 'hidden' });
await ctx.ui.getByTestId('submit').click();
```

`Locator.waitFor({ state: 'visible' | 'hidden', timeoutMs })` 默认等待 visible、10000ms；无参数调用仍表示等待出现。hidden 由已完整解析的缺席，或明确的不可见事实证明，采集失败和未知字段不能当作消失。等待复用 Engine 原生条件链路，不发送输入、不固定休眠，也不自动关闭弹层；后续点击重新解析当前目标，不复用等待帧的坐标。

`ctx.ui.keyboardVisible()` 是当前键盘状态的即时只读快照。动作后需要检查键盘最终显示或隐藏时，使用明确的 UI 条件断言：

```ts
await expect.uiState('keyboard', { property: 'keyboardVisible' }).toEqual(true);
await expect.uiState('hidden', { property: 'keyboardVisible' }).toEqual(false, { timeoutMs: 10000 });
```

这两个检查项可以在 `requires` 中写明 `ui` 以便阅读。`requires` 是可选的说明字段，不参与运行校验。`uiState` 只支持 `keyboardVisible`，期望值必须是 boolean；默认期限与其他 UI 断言相同，为 10 秒。它通过 `check.ui` 等待真实当前状态，不接受 selector、历史 observation 或任意 callback，不执行输入。

`agent.waitFor(predicate, options)` 默认向谓词提供树观察。图像谓词明确指定
`projection: "pixels"` 或 `"combined"`；自行查询 WebView、流量或其他状态的谓词使用
`projection: "none"`，此时不额外读取设备，参数为 `undefined`。同一个总期限覆盖读取、
谓词和间隔，观察请求收到该期限的取消信号；等待不执行输入，也不代表业务检查通过。

The package exports `defineConfig`, `test`, `fixture`, `Locator`, `expect`,
`Agent` and the typed `EnginePort`. `Agent.check` is the visual assertion entry
point and `Agent.waitFor` is a pure predicate polling helper; selector actions
still enter through the same `attempt.op` path. Tests save as ordinary
TypeScript files.

Vilox 内置的测试作者模块，随匹配的 Runtime 提供，不单独发布 npm 包。使用 `test`、`test.each(data.csv(...))`、test 级 `fixture`、`expect.ui`、`net.expectHit` 编写用例。

构建生成 `dist/runtime.json` 的确定内容清单。SDK 身份覆盖 `package.json` 和
全部编译后的 SDK JavaScript、JSON（包括协议和 schema）；Worker 身份另覆盖
启动器、递归生产依赖、已安装的可选依赖及实际 Node 可执行文件字节。清单在
收集和 attempt 启动边界按实际文件校验，缺失、额外文件、内部符号链接或内容变化
均拒绝准入，原冻结定义不能继续使用已变更的运行时。此校验不在每次设备动作重复。
收集器直接把 `@vilox/test` 绑定到 Engine 指定并已校验的同一份内置运行时；不解析
项目中同名 npm 包，也不执行它的依赖。收集产物保留此运行时身份，执行时必须匹配。
编辑器类型配置与普通 Node 裸运行是不同边界；没有 Vilox 的收集/执行工具不能直接运行导出的 TS。

`requires` 是可选的说明字段,只用于阅读,不限制断言或运行。收集冻结模块图和配置声明的数据资产;执行只读快照。动态资产路径请在 `defineConfig({assets:[...]})` 明确列出。没有 beforeAll、suite/worker 级 fixture,也没有无条件的原生输入重试。唯一例外是目标缺失时先尝试一次报告记录与恢复:`systemDialogs: "accept"`(默认)下处理识别出的系统弹窗,其他前台 App 则先匹配工作区 `autoDismiss` 规则、再匹配安全模态按钮;随后用新的操作/输入身份重试原动作一次。弹窗点击本身不重放,处理不了仍按原错误失败。`ctx.ui.tap/type` 和 `Locator` 不重发已经写入输入日志的未知动作。每次自动处理都写入 `auto-dismiss-*` 报告附件,包含来源、包名、按钮及前后截图/树引用。

用数据清单生成 Mock 变体时，在注册 `test(...)` 前调用 `asset(path)` 读出每个变体，再由测试函数使用已读到的内容。这样漏声明的文件会在收集时报出具体路径，不用等设备跑到那个变体。`network.scope` 也在收集时核对；找不到具名 scope 会指出用例和 scope。测试体中按运行结果计算的路径仍须事先声明，收集不会试跑测试体或设备操作来推断路径。

`await ctx.app.launch(...)`、`terminate(...)` 和 `background(...)` 返回 `settlement: 'settled_ok'` 的原生输入回执；未成功结算时 API 会抛出错误。App 生命周期回执不是 Locator 的 `status` 结果，等待调用完成即可继续检查实际界面。

TypeScript 是唯一用例作者语言。Studio 直接保存真实源码;项目收集冻结模块图、数据、配置与 runtime。模型只用于计划或生成用例源码,运行时不调用模型(`agent.check` 的视觉判断除外)。

`Locator.type(text)` 默认追加，`Locator.fill(text)` 始终替换。录制和探索保留追加/替换语义，只生成待复核的 TypeScript 草稿。目标可能在屏幕外时使用 `scrollIntoViewIfNeeded()`，需要滚动时保留真实原生输入与回执，失败或中断不会继续点击。

只有同屏位置可作为目标时，可用 `ctx.ui.tapPoint({ x, y, observationId })`。坐标来自指定观察帧的物理像素，Engine 校验帧、视口和执行所有权，返回原生输入结算。点击后仍需观察预期界面变化。

文本操作的完成依据是准确目标上的原生 SDK 输入回执。App 的长度限制、格式化或输入法改写由作者检查实际值；缺省不把请求文本当作额外的字面值断言。需要在操作内确认最终值时传入 `verify: { kind: 'valueEquals', value }`，或用 `inputValue()` 和声明的检查项验证。校验失败仍保留已经发生的输入效果，回执未知不会重放输入。

`scrollIntoViewIfNeeded({ container })` 将明确的容器作为手势区域，并在其真实后代中检查目标可见性。自定义 View 没有 AX `scrollable` 事实，也可以指定该区域；省略容器时才依据这项事实推断唯一滚动区域。命中、身份、应用范围和操作时限仍由执行器检查，未观察到目标不会因为发出过滑动就通过。


### 视觉断言

普通 selector 操作、确定性网络检查、固定图像基线无需模型。模型只用于
`agent.check` 的视觉断言判断,报告会明确标记“模型判断”。

Locator 的原子动作接受 `NativeActionOptions`：`app`、`verify`、`capture` 和
`timeoutMs`。显式 `app` 必须在冻结授权与当前授权的交集中；省略时由 Engine 选择当前
授权的前台 App。动作和复合滚动的验证、截图由同一原生 Act 执行；Worker 不补读或重放。

`ctx.net.mock(rules)` 注册当前 attempt 的规则并返回带 `mockId` 的句柄；
`await handle.stop()` 移除注册，未显式移除的注册在测试清理时回收。
`ctx.net.request(match)` 创建请求期望，`.wait({times,timeoutMs,signal})` 等待 Engine
请求事件并返回计数、完整性和原始证据；这里 `times` 是最少等待数量，不能证明精确次数。
`expect(request, obligationId).toHaveBeenCalled()` 与
`.toHaveBeenCalledWith({query,headers,body}, options)` 由 Engine 匹配并写入 network
检查项，省略 `times` 表示至少一次。精确计数（包括 `times:0`）必须提供已停止录制的
`recordingId`，并且不能带 `timeoutMs`。录制应包住实际触发动作及其完成条件：

```ts
const recording = await ctx.net.record({match: {method: 'POST', path: '/orders'}});
await ctx.ui.locator({id: 'submit-order'}).click();
await ctx.ui.locator({id: 'order-success'}).waitFor();
const closed = await recording.stop();
await expect(ctx.net.request({method: 'POST', path: '/orders'}), 'order-request')
  .toHaveBeenCalled({recordingId: closed.recordingId, times: 1});
```

Mock 的 `requestBody` 和请求期望的 `body` 使用同一个 `RequestBodyMatch`。
`fields` 用 JSON Pointer 精确比较标量；`arrays` 选择数组，并对每个元素按相对
JSON Pointer 比较 `fields`。所有条件同时成立才匹配，缺失字段与 `null` 不等价。
例如，只接受当前会话的非空事件批次：

```ts
const body: RequestBodyMatch = {
  fields: {'/source': 'mobile'},
  arrays: [{path: '/events', minItems: 1, fields: {'/sessionId': 'current-run'}}],
};
```

数组缺失、类型不符、长度不足或任一元素不匹配时，整个条件不匹配；不会只检查
第一项。`minItems` 必须明确填写，`0` 才允许空数组。标量数组使用空相对 Pointer
`''` 比较元素本身。protobuf 使用相同规则，显式提供 `messageType` 与完整协议资料，
数组路径对应真实 repeated 字段，元素路径使用规范 protobuf 字段名。

`wait({recordingId})` 可读取同一窗口的原始事实，返回 `window` 的录制 ID、起止序号及
匹配条件。Engine 只读取该固定窗口，停止后到达的新请求不会改变原计数；未闭合或不完整
的窗口不能证明精确次数。实时 `timeoutMs:0` 只读当前范围，不能证明请求不存在。
取消只关闭当前等待 RPC。
`ctx.net.capture(match,{decode,timeoutMs,signal})` 返回第一条完整匹配请求及其证据；
它不创建录制会话，也不改变网络请求原始内容。

作者编译、模块注册和执行错误保留阶段、原始消息与堆栈。消息最多 4000 字符、堆栈
最多 16000 字符，截断明确标记 `diagnosticsTruncated:true`；固定公开错误码与详细诊断
分开传输。进程启动、IPC 与内部产物写入失败仍属于 Worker 基础设施失败。
