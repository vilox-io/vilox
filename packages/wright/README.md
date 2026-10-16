# `@vilox/wright`

ViloxWright 是 Vilox 唯一的智能测试引擎。它负责：

- 向测试作者提供 `test`、fixtures、hooks、Locator、auto-wait 与 `expect`；
- 通过 Inspector/codegen 将临时 `elementId` 转成稳定 Locator 代码；
- 从明确用例或 `PlanningModel` 生成 `TestPlan`；
- 用 `ExplorationModel` 在预算内探索设备；
- 将人工确认的检查和干净轨迹冻结为确定性计划；
- 通过 `@vilox/device` 执行语义动作；
- 汇总设备与网络证据，生成 verdict 和回归报告。

动作模型可以选择允许的下一步，`done` 不能作为测试通过依据。显式 `agent.check` 可调用独立上下文的视觉复核；业务协议断言仍由确定性规则判定。探索和确定性运行复用同一个 `CaseExecutor`，动作结果未知时不会重放。

普通测试项目只导入 `@vilox/wright`，不需要单独导入 Device 或选择 Profile。
公开集成端口包括 `ArtifactStore`、`DeviceAllocator`、`TrafficProvider`、
`PlanningModel`、`ExplorationModel`、`ObservationReviewer`、`ObservationQuerier`、`TimelineQuerier` 和 `TestProfile`。Wright 不依赖 SQLite、
Electron、具体模型供应商或业务 App。

```ts
const list = screen.getByTestId('vilox-pane-left');
const row = list.getByText('Repeated row 20');
await row.scrollIntoViewIfNeeded({timeoutMs: 60000, maxSwipes: 12});
await expect(row).toBeVisible();
```

`scrollIntoViewIfNeeded` 从 Locator 作用域、目标祖先或唯一滚动区域确定容器，也接受显式 `{container: list}`。多容器、重复目标、不可读的树不会变成屏幕中线滑动。方向 `up/down/left/right` 表示手指滑动方向；操作时限最多 120000 ms，每次滑动仍受 case 动作预算约束。容器可能复用列表节点，每次派发前都会重新核对身份和可用区域。

`count()`、`all()` 和 `allTextContents()` 读取当前观察中的匹配集合，不代表整个懒加载列表的总数。精确数量断言和不存在断言仍要求足够的采集完整性。`check()`、`uncheck()` 和 `setChecked(boolean)` 要求原生可勾选状态；已达目标时不点击，否则只派发一次 tap 后核对状态，失败不再次切换。`device.background(ms)` 将当前 App 放到后台后恢复，并核对前台 App。

```sh
npm run build -w @vilox/wright
npm run check -w @vilox/wright
```

代码测试在运行期执行，不在列举/收集时预运行。hooks 在每次尝试内执行，动作和断言通过宿主的同一 CaseExecutor 完成。测试代码运行在有界 Node 子进程中；这不是不可信代码沙箱。

`vilox status` / `workspace.state.activeOperations` 返回 `{id, kind}`，kind 为 run、suite 或 exploration。`vilox cancel OPERATION_ID` 取消对应任务；取消 suite 同时停止排队目标和重试。系统等在途原生调用结束后才清理设备。

`vilox status` 的 `pendingCleanup` 是当前进程可重试的清理，`pendingRecovery.devices` 是进程退出后保留的设备归属；使用其中的 `id` 执行 `vilox cleanup ID`。恢复会核对遗留代理和持久资源清单，只有返回 `released:true` 才能复用设备。`released:false` 会给出 `unresolved`；不会自动续跑旧用例或清除未知状态。原生 Driver、录像或子进程未确认关闭时仍阻止新测试。

### 测试资源生命周期

```ts
import {test as base, expect} from '@vilox/wright';
import {mkdtemp, rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import path from 'node:path';

const test = base.extend<{scratchDir: string}>({
  scratchDir: {
    deps: [],
    async setup({}, use) {
      const directory = await mkdtemp(path.join(tmpdir(), 'vilox-test-'));
      try { await use(directory); }
      finally { await rm(directory, {recursive: true, force: true}); }
    },
  },
});

test('显示欢迎页', async ({screen, scratchDir}) => {
  await expect(screen.getByText('Welcome')).toBeVisible();
});
```

`test.extend` 默认建立 test fixture，显式 `deps` 决定建立顺序；`await use(value)` 挂起资源提供方，hooks 和测试结束后按反序释放。依赖可引用内置 fixture 或本次扩展的其他 fixture；循环、缺失依赖、重名和未声明的依赖访问会失败。`scope: 'worker'` 在同一目标尝试的代码子进程中复用，只能依赖其他 worker fixture、`vars` 和 `workerInfo`；失败或重试会重新建立。`auto: false` 的 fixture 只在测试 `{fixtures: ['name']}` 选中时按依赖建立。未选中的 lazy fixture 不可读取。

`scope: 'suite'` 在当前 worker 尝试的 describe 范围内复用，只能依赖 suite/worker fixture、`vars`、`workerInfo`。`test.beforeAll/afterAll` 每个范围执行一次，不能获取 `screen/device/agent/testInfo` 等 test 资源；重试使用新 worker，重新建立和清理 suite。部分建立失败、取消和清理失败也会保留失败记录。

串行组作为一个调度单元：所有外部依赖先完成，组内遵循冻结声明顺序，不能从其他用例插入 App 重启。用例选择、分片与重试保留完整组；部分组、反向组内依赖和无法按组调度的依赖环明确拒绝。Worker 按这个实际顺序结束，afterAll 可使用后续用例才初始化的 suite fixture。

```ts
describe('有状态流程', {mode: 'serial', retries: 1, timeoutMs: 120000}, () => {
  test('填写', async ({screen}) => { /* 明确动作与断言 */ });
  test('继续', {timeoutMs: 30000}, async ({screen}) => { /* 保留上一用例的 App 状态 */ });
});
```

超时和重试按配置 → describe → test 继承。串行组是选择、分片和重试的原子单位，组内重试预算须一致；任何失败阻止后续组内用例，恢复时重新启动 App 并重跑整组。`mode: 'parallel'` 明确开启独立组调度，不能拆开外层 serial。`maxFailures` 停止新运行组调度，已获得设备的运行组按原有生命周期收尾，不强行中断原生操作。

每个文件有独立顶层 hook；`test.beforeEach/afterEach` 可使用扩展 fixture。只为已进入的 describe 层运行 afterEach。setup、hook 或测试失败仍清理已建立的 fixture。取消/超时后禁止新的设备动作，但继续本地资源清理；整段 teardown 由 `teardownTimeoutMs` 限制（默认 5000）。超过期限的 Worker 会终止，外部资源是否释放不能由终止推断。

报告分别记录设备 `cleanup` 与用户代码 `codeCleanup`。代码清理失败或未知时停止后续用例，且不重试；可确认清理完整的断言失败才可重试，重试会重新建立 fixture，并重新执行受失败依赖阻塞的用例。

### 显式观察会话

`screen.snapshot()` 在一次声明中采集原生树和图像，并让多个 OCR 配置读取同一原始帧。同一调用内重复配置只识别一次；下一次调用始终重新采集。既有分散的 Locator/OCR 调用不会自动合并。

```ts
const snapshot = await screen.snapshot({
  request: {tree: {scope: 'app', completeness: 'complete'}, image: 'screen'},
  screenText: [{
    provider: 'apple-vision', languages: ['en-US'], recognitionLevel: 'accurate',
    revision: 3, languageCorrection: false, minimumTextHeight: 0,
  }],
});
const nodes = snapshot.observation.elements;
const lines = snapshot.screenText[0]?.result.lines;
```

`request` 沿用 ObservationRequest：树范围可为 active-window/app/all-windows/subtree，子树须给 rootId；图像可为 none/context/screen/aligned。至少声明树或图像。OCR 最多四份配置，须显式请求 screen/aligned；context-only 参考图不能用于 OCR。当前 OCR 仍要求 macOS Apple Vision 与实测 Android 旋转，iOS/Harmony 可采不含 OCR 的快照；没有新增感知 provider。

返回值保留原生 coverage、图像 hash、每份识别的 capture/config 身份和证据事件，以及 acquisitions/recognitions/reusedConfigs、分项耗时。`captured` 表示本次采集请求满足，`partial` 保留覆盖不足或识别失败，二者均不是业务 verdict。screen 图像独立于树，不声称原子对齐；aligned 才沿用图树一致性要求。快照是只读历史证据，不签发输入目标，也不解除 unknown 或 cleanup 屏障；动作与断言继续使用原有新鲜观察。预算包含收据校验和最终存证，取消等待已接纳 provider 结算后再结束。内层 timings 不包含宿主最终组合附件及事件写入，不能代替完整操作墙钟。

### 智能观察与检查

```ts
base('打开详情并检查布局', async ({agent, screen}) => {
  await agent.act('打开列表第一项的详情');
  await expect(screen.getByText('详情')).toBeVisible();
  await agent.check('详情标题完整可见，且没有被导航栏遮挡');
});
```

`agent.check` 的期望在测试源码中声明，结果复核只接收最新观察和期望，不接收动作模型的历史或完成结论，也没有动作工具。目前可以使用同一配置模型的单独请求，不代表两个不同模型达成共识。视觉判定在报告中标记 `model_review`，属于概率判断；能用 Locator/协议准确断言的条件应优先采用确定性断言。

树节点数量、文本长度和总量截断均显式标记；截图作为图像输入发送。无复核能力、截图缺失或因秘密输入禁止截图、观察身份不符、模型超时/输出错误时均为 inconclusive。Product 层接通 OpenAI Responses、OpenAI 兼容 Chat、Anthropic Messages 和 Gemini generateContent；本地协议测试不证明真实模型准确率。

`agent.query(instruction, schema)` 从一次新鲜观察提取结构化数据，不执行动作也不产生 verdict。`schema` 是 Zod schema；Wright 只把其 JSON Schema 投影发给 insight 模型，返回值回到代码子进程后仍由原始 Zod schema 解析。查询只收到当前截图、语义元素、App/平台和指令，没有 actor 历史、网络状态或更早画面。`z` 可直接从 `@vilox/wright` 导入。测试仍需用明确断言决定结果。

`agent.watch(instruction, schema, {durationMs, intervalMs, maxFrames})` 对一个有界时间窗口做结构化观察。Android 和 HarmonyOS 使用可信截图采样，iOS 使用本地 WDA MJPEG 新鲜帧流；事件会记录实际来源、源内单调序号、主机收帧时间、图像 hash 和采样间隔。重复像素只向模型发送一次图片，但保留每个采样点；最终语义树在窗口结束后另行采集。开始/结束 App 身份相同只用于括住窗口，不能证明所有中间帧都属于目标 App。该 API 同样没有动作权限且不产生 verdict，返回值会在代码 Worker 内再次用原始 Zod schema 校验。

`durationMs` 从第一张帧开始计时，`maxFrames` 控制整个窗口的采样数量；数量不足以覆盖指定间隔时自动拉开采样点，并保留窗口末尾的新鲜帧。它不会在提前收满帧后宣称已观察完整时长。原生快照会等待已发起采集完成，实际结束时间可能晚于指定时长。流中断或取消会失败并清理帧源，不把不完整窗口交给 insight 模型判断。

```ts
const transition = await agent.watch(
  '判断加载指示器是否消失，并读取最后可见的状态',
  z.object({spinnerDisappeared: z.boolean(), finalStatus: z.string().nullable()}),
  {durationMs: 2500, intervalMs: 500, maxFrames: 6},
);
if (transition.finalStatus === null) throw new Error('最后状态不可读取');
await expect(screen.getByText('Ready')).toBeVisible();
```

`agent.waitFor(expectation, {timeoutMs, intervalMs})` 在预算内反复获取新 observation，并让 reviewer 独立复核同一预声明期望。它只在一次复核返回 passed 时结束；到期保留最后一次 failed 或 inconclusive 结果和对应 observation，不使用 actor 历史，也不重复设备动作。

计划模式的 `after_step` 检查是后续步骤的前提：同一步的整组检查全部评估并记录，任一结果不是 `passed` 就停止该用例的后续步骤。报告按定义顺序保留已评估结果，并将未到达检查标为 `blocked`，附上阻断的检查身份。代码模式仍由显式硬断言或 `soft` 选项决定是否继续。

有时最后一次网络或界面采集会耗尽断言预算。此时最终结果仍是 `inconclusive`；先前有效样本的诊断、实际值及证据保留，采集超时另记在 `assertion_samples` 的原因和错误码中。迟到证据不能通过，也不会延长原预算。

### 输入、预算与诊断

屏幕文字使用独立 OCR 证据，配置与文字匹配条件必须明确：

```ts
const config = {
  provider: 'apple-vision' as const, languages: ['en-US'],
  recognitionLevel: 'accurate' as const, revision: 3,
  languageCorrection: false, minimumTextHeight: 0,
};
const text = screen.text(
  {text: 'Continue', match: 'exact', minConfidence: 0.9}, {config},
);
const result = await text.read();
await text.present({timeoutMs: 3000, pollIntervalMs: 200});
await text.tap();
```

`present({timeoutMs, pollIntervalMs})` 是正向断言：首次采屏立即识别，未命中才按间隔读取新帧，命中立即返回。无 timeout 或 timeout 为 0 时只读取一次，不固定睡眠。原预算涵盖采集、OCR、原生进程清理、证据写盘与最终审核；迟到匹配不能通过。计划模式连续的即时同配置 `screen_text_present` 检查共享一个 capture/result，动作或配置变化后不复用。

多文字条件同用一份新鲜屏幕证据，不在多次页面采集中拼凑结果：

```ts
import {expect} from '@vilox/wright';
const evidence = await screen.texts([
  {text: 'Continue', match: 'exact', minConfidence: 0.9},
  {text: 'Welcome', match: 'contains', minConfidence: 0.9},
], {config}).waitFor({timeoutMs: 3000, pollIntervalMs: 200});
await expect(evidence.status).toBe('matched');
```

`.read()` 为一次采集，`.waitFor()` 为有界只读等待，二者返回证据而不会自行添加业务断言，须检查 `status` 或使用 `.present()`。结果保留每次 capture 身份、同帧匹配的 line IDs、原预算和阶段耗时；超过 64 次时摘要保留最后 64 次，其余证据仍由执行宿主保存。Provider 失败或清理未证实立即停止，不自动重试输入。查询只支持正向可见文字；零候选不是 absence/count/image-ready 证明。

`locate()` 返回本次执行颁发的单次目标；输入前核对新画面的完整目标区域。歧义、截断、旧画面或已消费目标拒绝输入；`fill()` 还需要包含整个文字框的唯一原生可读输入框。OCR 不补全原生树，不证明页面为空，秘密输入后禁用。当前要求 macOS Apple Vision 主机与实测 Android capture；iOS/Harmony OCR 尚未开放。

原生 tap/fill 可显式声明 `ocrFallback: {config, query, nativeTimeoutMs}`。优先解析原生 Locator，未找到才读取 OCR；Agent OCR 工具须设置 cache off。带 Scenario 的 suite 在预约设备前自动完成离线 Mock 准入，准入收据与实际运行期激活、命中和断言分开保存。

配置 `inputs: ['fixtures/data.json', 'helpers/lazy.mjs']` 声明运行期加载的文件；未声明的 lazy 模块会被拒绝，inputs 当前是文件路径列表，不解释 glob。收集后改 helper、配置或声明输入会使执行失败，而不是运行新代码。

`caseTimeoutMs` 是每个用例的时间预算（默认 600000），`caseMaxActions` 是每个用例的动作预算（默认 40）；两者在重试时完整重置。`suiteTimeoutMs` 是可选整套保险丝，默认不设硬上限。`allocationTimeoutMs`、`setupTimeoutMs`、`cleanupTimeoutMs` 分别限制设备获取、Driver/Network/录像准备和宿主原生清理等待；`teardownTimeoutMs` 只限制用户 fixture 清理。`fullyParallel: true` 调度无依赖用例到不同空闲设备；同一设备始终只有一个所有者。超时后仍在执行的原生调用继续占有设备，确认结束和清理后才释放。

`Locator.fill` 接受最多 10,000 个 UTF-16 code units。Wright 使用 Unicode grapheme
边界切成不超过 4,000 的原生请求：首段替换，后续段在同一稳定字段上 append 并
逐段读回。后续段失败不会重放已确认的前缀；秘密字段继续使用 `fillSecret`，不走
该可读值续传合同。每个原生分段都计入动作预算；单个超过原生上限的 grapheme
会在任何输入前拒绝。

长列表使用明确的行 Locator 和滚动容器：

```ts
const result = await screen.getByRole('listitem').collect({
  container: screen.getByTestId('results'),
  start: screen.getByTestId('first-result'),
  end: screen.getByText('没有更多了'),
  maxPages: 8,
});
await expect(result.coverageVerified).toBe(true);
```

采集结果保留每页 observation、首次出现的语义行、停止原因和限制。重复页面只说明
没有已证实的进展。`coverageVerified=true` 要求同一明确容器内的 start/end 标记、完整可读原生树，以及每次滚动后按顺序重叠并移动的行。缺少起点、跳页、重复 key、数据变化或跨窗口都保留部分结果并返回 false；业务总数和数据集稳定性仍需独立断言。

target 可显式配置 `environment`（例如 Android 的 `{appearance:'dark', fontScale:1.1, animationScale:0.5}` 或 iOS 模拟器的 `{appearance:'dark', contentSize:'extra-large'}`）和 `diagnostics:{performance:true,crashes:true}`。环境先读取全部原值，清理先于写入登记，写后及恢复后均核验；用户中途改动设置时拒绝覆盖并保留租约。自动诊断只收集原生数据，不替代断言；读取失败记录 unavailable。

```ts
test('带证据的流程', async ({screen, testInfo}) => {
  await test.step('提交', async () => { await screen.getByTestId('vilox-input').fill('Vilox'); await screen.getByTestId('vilox-submit').tap(); });
  await expect(screen.getByTestId('vilox-submitted')).toHaveText('Submitted: Vilox');
  await testInfo.attach('诊断', {contentType: 'text/plain', body: 'explicit test note'});
});
```

单个附件上限 16 MiB；stdout/stderr 各保留 64 KiB。声明的秘密文本会脱敏；秘密输入后禁止截图和二进制附件。不要把密码放在字段名或附件文件名里。

### 规划、视觉操作与回放

`agent.act(goal, {strategy: 'planned', maxModelCalls: 24})` 先规划最多八个子目标，再由 actor 执行、reviewer 独立检查。模型提出的成功条件会记录为 proposal，最终源码断言仍是测试结论的依据。`tap_visual` 绑定 observation ID、图像 hash 与归一化坐标；冻结为 `tap_image` 后必须验证原图和当前局部像素，失败不会盲点或重放。

小目标可以先由 actor 返回 `focus`，携带当前 observation/hash 和归一化裁剪区域。Wright 最多允许两层裁剪，保存裁剪图证据，并把下一轮相对坐标映射回原始截图；轨迹和冻结资产只记录原始截图 hash 与最终坐标。模型不能自行声明一个裁剪来自别的 frame。

`vilox test --agent-cache strict` 可以在不改源码的情况下强制严格回放；`fallback` 允许已知安全的过期轨迹重新规划，`off` 不读写缓存。任何未知动作结果都会停止，不允许借缓存策略重试。planned 回放仍消耗检查点复核的模型调用，不能称为零模型回放。

缓存族索引只用于解释 exact trace 为什么未命中，不直接提供元素引用。事件会区分 `no_record`、`environment_changed`、`start_observation_changed`、记录损坏和逐动作前后指纹失效；strict 模式把原因写入阻塞错误，fallback 才重新规划。Locator 仍在新 observation 上求值并由 Driver 再验证，Vilox 不用一个持久元素缓存绕过新鲜树和目标核对。

### 报告与评测

所有 reporter 使用相同的每目标×用例最终结果；重试成功保留 flaky 历史但不再算 JUnit failure。报告保留 `sourceHash`，测试源码、输入或运行时改变即不同。

`evaluateSuite(report, manifest)` 使用 `{name, sourceHash, cases: [{id, target, expected: 'passed' | 'failed'}]}` 作为独立 ground truth。源码 hash 和用例覆盖必须完全匹配。结果包含 false pass / false failure / abstention、每用例延迟和所有尝试的模型用量；价格未提供时成本为 null。

`device.execute({operation: 'apps.info', appId: 'dev.vilox.demo'})` 等原生操作使用当前测试已持有的设备会话，输入不需要 deviceId；不会另开租约。修改类操作计入动作预算、使当前观察与 replay 环境失效；未知结果停止后续动作。可选操作仍受 Device 操作目录的原生能力限制。

### UI 与协议共同断言

代码测试的 `network` fixture 使用同一用例的网络证据和 VerdictEngine：

```ts
test('提交后 UI 与协议一致', async ({screen, network}) => {
  await screen.getByTestId('submit').tap();
  await expect(screen.getByText('Saved')).toBeVisible();
  await network.expectResponse('api.example.com/save', '/status', 'saved');
  await network.expectRequest('api.example.com/save', '/name', 'Vilox');
  await network.expectCount('api.example.com/save', 1);
  await network.expectMock('save-result');
});
```

字段路径为 JSON Pointer；`expectCount` 可指定 equals/gte/lte，`expectMock` 要求至少指定次数。启用 `captureNetwork`，按需选择冻结 Scenario；每个 case 从 App 启动前的新基线读取流量，不能使用上一 case 的命中。Product 的三端代理接入条件见产品文档的网络路由合同；所需请求或 Mock 缺失不会被当作成功，数量为零只说明该采集窗口里没有记录，不能证明 App 的全部流量经过代理。

Mock 规则的 `requestFields` 键必须是以 `/` 开头的非根 JSON Pointer，`~` 只能使用 `~0` 或 `~1` 转义。保存、导入及物化共用此校验；错误键会被拒绝，不会自动加斜杠或改写历史 Scenario。百分号按原字符保留。指针语法有效不代表 protobuf descriptor 准入通过；请求字段类型、canonical 字段名及完整响应仍由原生 Mock 准备阶段验证。

### 精确定位与视觉回归

`getByText/getByLabel/getByPlaceholder`、role name 和文本筛选接受字符串或不含 `g/y` 的 RegExp，正则在 JSON/IPC 中保存为 pattern/flags。`Locator.waitFor` 支持 attached、visible、hidden、detached；否定筛选、精确数量和消失按需请求完整原生范围。它不代表整个懒加载列表。

```ts
await screen.getByText(/^Order \d+$/).waitFor({state: 'visible'});
await expect(screen.getByTestId('loading')).not.toExist();
await expect(screen).toHaveScreenshot('baselines/order.png', {timeoutMs: 5000});
const target = await agent.locate('唯一的提交按钮');
await target.tap();
```

截图基线必须声明在 `defineConfig({inputs: ['baselines/order.png'], ...})` 中。支持 8 位 RGB/RGBA PNG，保持原尺寸；默认不容许差异，不自动生成或改写基线。可显式设置整数 `pixelThreshold`、`maxDiffPixels`、`maxDiffRatio` 与归一化 masks；mask 覆盖全部像素会拒绝比较。截图匹配在 timeoutMs 与 case 预算内获取新观察，采集和比较都计入时限，迟到匹配不能通过；timeoutMs 为 0 时只获取一帧、不轮询。原生层因 UI 变化丢弃的画面保留为 unavailable 样本，在原预算内等新画面；传输错误、前台 App 变化和读树失败不会被当成像素不匹配继续尝试。保留不同样本和最终 baseline/actual/diff。确定性回归的设备环境应关闭开发者触摸/指针覆盖层；引擎不抹除原始像素。

语义动作的 auto-wait 包含最后一刻的原生目标校验：只有 `TARGET_CHANGED` 明确证明尚未派发输入时，才在原超时内重新解析同一 Locator。成功派发过的动作和 unknown outcome 不重放，原生拒绝与候选几何都进入时间线。

Locator 输入、手势和按键的完成回读使用新 UI 树，保存语义状态与动作回执；不强制等待像素对齐。截图断言、视觉定位、Agent 的图像决策和 reviewer 按各自预算明确采集图像，缺失或未对齐的图像不能作为视觉通过依据。语义通过也不代表截图检查通过。

`agent.locate/tap` 使用独立 insight，不提供 verdict；not_found/ambiguous 明确拒绝，目标的整个区域在 Wright 和三端 Driver 动作前重新核对。参数、像素、App 或身份改变后必须重新定位，动作不重放。真实模型定位准确率需要另外的 ground truth 对照。

默认 locate 先搜索区域，再在原图的裁图中精定位，最后映射回原始 observation/image。`agent.locate(instruction, {deep:true,maxModelCalls:2})` 明确两次模型预算；可选择 `deep:false` 的单次精定位。模型配置的 `vision` 声明 family（generic/ui-tars/qwen-vl/gemini）、坐标尺度（normalized-1/normalized-1000/pixels）、xy/yx、输出格式和可选缩放/补边，不凭名称猜坐标。`bounds-json` 是 normalized-1/xy；UI-TARS 严格只接受一个定位表达式。补边不属于可点击内容，点输出覆盖一个原生坐标单位，保留截图 DPR。

`defineAction({name,parameters:zSchema,result:zSchema,call})` 提供作者端可复用的 typed action。call 只拿到当前测试的 Wright fixtures，输入/输出及 schema 有预算，动作前后均记录实际原生派发状态。调用须逐个 await；嵌套或并发调用不能混淆归属。unknown 后不会重试该动作。它不增加 Agent 的 verdict 权限，也不是绕过 Device 的原生 Driver 入口。

向模型开放工具时，补充 `description` 和明确的 `effect: 'read' | 'device' | 'external'`，通过 `agent.act(goal, {tools:[action], cache:'off'})` 选择本次允许的工具。模型收到描述、输入和结果 schema；函数仍在冻结的测试进程执行，结果回到下一次决策。`read` 不得修改设备；设备动作继续共用预算、租约、派发证据和未知结果停止规则。未确认结果的 external 回调使整次尝试成为 action_unknown，禁止整例自动重试。工具回调及结果属于可信作者代码和不可信返回数据，不是多租户沙箱；预声明的独立断言决定任务是否通过。任意回调副作用不能通过跳过回调来回放，所以工具必须显式关闭缓存。

```ts
const submitForm = defineAction({
  name: 'submit_demo_form', description: '填写 Demo 并提交表单', effect: 'device',
  parameters: z.object({name: z.string()}), result: z.object({submitted: z.string()}),
  call: async ({name}, {screen}) => {
    await screen.getByTestId('vilox-input').fill(name);
    await screen.getByTestId('vilox-submit').tap();
    return {submitted: await screen.getByTestId('vilox-submitted').textContent()};
  },
});
await agent.act('调用 submit_demo_form，填写 Vilox 并提交', {tools: [submitForm], cache: 'off'});
await expect(screen.getByTestId('vilox-submitted')).toHaveText('Submitted: Vilox');
```

`openai` 使用 Responses；`openai-chat` 使用 Chat Completions，供提供该协议的 Qwen/UI-TARS 等服务使用；其他入口为 `anthropic` / `gemini`。视觉文本格式会在传输层保留 text，不强制 JSON。Qwen 的 `vision.request` 可显式声明 `jsonMode:false`、`temperature`、`qwen.thinking:{enabled,budgetTokens}`，或 Qwen 2.5 的 `qwen.highResolution:true`；不同代际参数不能混用。这些是定位适配，并不宣称实现了 Midscene 的全部专用模型 planner。

### 原生与 DOM 混合测试

```ts
const page = await screen.webview({url: 'file:///android_asset/hybrid.html'});
await page.getByLabel('Name').fill('Vilox');
await expect(page.getByTestId('web-name')).toHaveValue('Vilox');
await page.getByRole('button', {name: 'Submit'}).click();
await expect(page.getByTestId('web-result')).toHaveText('Submitted: Vilox');
const frame = await page.frame('#frame', 'about:srcdoc');
const shadow = await page.shadow('#shadow');
```

同一个用例可组合三端 native Locator 和 DOM Locator/expect。支持 CSS、角色/无障碍名称、标签、文本/正则、placeholder/title/alt/test-id、作用域筛选和 first/last/nth，查询在每次读/写时重新解析。角色与名称复用 MIT dom-accessibility-api；不是自行猜测 ARIA 名称。支持状态读取、waitFor、文本列表、值、数量、可见、禁用、可编辑、选中与焦点断言。DOM 绑定所选 App 的唯一 URL、主文档 epoch 和 frame/root，支持同源 frame 与 open shadow root；点击和输入核对可见、稳定、遮挡、DOM 焦点及读回。DOM 焦点表示可见文档中的 activeElement，不代表硬件键盘路由。初次连接可等待目标暴露；导航后旧引用拒绝，使用 `screen.webview({url:newUrl})` 或同 URL 的 `page.refresh()` 明确重新绑定。只读检查可轮询，未知输入不重放，已准入修改先等待原生结算再记录结果。Android 必须由 App 暴露可调试 WebView；iOS 需要 inspectable WKWebView；Harmony 需要 API 20+ 显式 TCP 调试端口及 `VILOX_HARMONY_WEBVIEW_PORT`。同一 HTML 的三端 Demo 和远程验收入口见 Workbench 的 `scripts/test-device-host.mjs`；基础作者示例在 `examples/wright/hybrid/hybrid.vilox.mjs`。

自定义 reporter 用 `{type:'custom',module:'./reporter.mjs',options:{...}}` 注册，导出 Reporter 或 factory，提供 `onEnd`，可提供 `onTestEnd`。它读取与内置报告相同的最终尝试及完整历史，结果不可变；每轮使用新进程加载已冻结的模块和 helper，30 秒预算结束后确认进程关闭，不复用旧 ESM 缓存。

原生 `Locator.fill` 的默认整体输入预算为 300000 ms，最多接受 10000 个 UTF-16 code units；`timeoutMs` 可显式选择 0–600000 ms，0 使用当前 case 的剩余预算。初次查找输入控件保留最多 5000 ms 的定位预算。iOS 以每秒 60 个键、每段最多 400 code units 输入；Android/Harmony 每段最多 4000。每段消耗动作预算并核对精确前缀，失败或超时后不会重发已经完成的输入。


Agent steps persist a typed `agent_terminal` receipt covering completion, prerequisites, blocked models/checkpoints, decision/model/action budgets, no progress, unknown input, cancellation and deadline. A `done` receipt only completes the actor; the original independent checks and cleanup decide acceptance. Report trace guidance reads the receipt; no automatic input replay is authorized.

Business requirements require unique declared case/check bindings and nonempty evidence owned by the attempt, plus a completed passing case. Duplicate/missing/foreign evidence, pending review, unknown input and failed cleanup cannot produce complete business acceptance. Successful zero-count network checks persist the evaluated network window. Temporal evidence includes declared-interval sampling and delivery quality, separately from video completeness. Device scheduling is N-device, not a two-device mode.
