# 写用例：`@vilox/test` 作者 API

用例是工作区 `cases/**/*.vilox.ts` 下的普通 TypeScript 文件，通过 `@vilox/test` 导入 API。本文以 `worker/src` 的实际导出为准。

## 一个最小用例

```ts
import { expect, test } from '@vilox/test';

test('启动并看到首屏文本', { timeoutMs: 60000 }, async ctx => {
  await ctx.app.launch();
  await ctx.ui.observe();
  await expect(ctx.ui.getByText('登录'), '首屏文本').toBeVisible();
});
```

`vilox init` 生成同类骨架。把 `登录` 换成被测 App 首屏上实际显示的文本，并按[快速入门](quickstart.md)设置 `VILOX_WORKSPACE` 后运行。

```sh
vilox run start --cases '["cases/example.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait
```

## 项目配置 `vilox.config.ts`

先在 Studio 的「设置 → 工作区与应用」填写被测 App 的包名或 Bundle ID，也可用 `vilox workspace update --apps '{"android":"com.example.app"}'` 设置。`--apps` 会替换整张映射，多平台工作区需一并传入所有平台。

用例启动已安装的 App 时直接使用工作区中的 ID。需要自动安装、指定构建产物或配置策略时，在工作区根目录的 `vilox.config.ts` 用 `defineConfig` 声明对应应用，`id` 填写与工作区一致的值。`webviewPort` 指定鸿蒙 WebView 调试端口。

```ts
import { defineConfig } from '@vilox/test';

export default defineConfig({
  app: {
    android: { id: 'com.example.app' },
    ios: { id: 'com.example.app' },
    harmony: { id: 'com.example.app', abilityName: 'EntryAbility', launchType: 'singleton', webviewPort: 9222 },
  },
});
```

`app.<平台>.artifact` 声明被测 App 的构建产物路径（工作区相对或绝对路径）。声明后，vilox 会在每个设备批次开始时校验设备上的 App 与该产物是否一致，不一致就覆盖安装，保证无人值守时设备跑的始终是这次构建；`reset: 'reinstall'` 也复用同一路径。字符串对所有设备形态生效；用对象可按形态区分（iOS 模拟器用 `.app`、真机用 `.ipa`）：

```ts
app: {
  android: { id: 'com.example.app', artifact: 'app/build/outputs/apk/debug/app-debug.apk' },
  ios: {
    id: 'com.example.app',
    artifact: {
      simulator: '.checks/ios/Build/Products/Debug-iphonesimulator/Example.app',
      physical: 'app/ios/build/Example.ipa',
    },
  },
},
```

不声明 `artifact` 时 vilox 不做自动保新鲜，需用 `vilox app install --path` 手动安装；按形态的对象缺当前形态时也不猜、不装。

可选的 `run.timeouts` 控制预算：`run: { timeouts: { test: '3m', assertion: '10s' } }`（默认值即如此）。系统弹窗策略在工作区层（`policy.systemDialogs`）：默认 `accept`，运行期间识别到的系统权限弹窗、ANR 提示和 iOS SpringBoard 警告会自动处理并记入报告；只有确定要人工处理系统弹窗时才设为 `manual`（此时未处理的系统中断走 `INTERRUPTION_REQUIRES_MANUAL`）。App 自己的弹窗始终属于用例逻辑，见 `ctx.ui.handleInterruption`。

## `test` 与钩子

`test(title, options, fn)` 注册一条用例；`fn` 收到唯一的 `ctx: TestContext`。

- `test('登录成功', { id: 'auth.sign-in' }, fn)` 为用例声明稳定身份。工作区内使用唯一的 `id`，可用字母、数字、点、下划线和短横线，以字母或数字开头，最多 128 个字符。改标题、移动文件或修改用例正文后，可以沿同一 `testId` 查看趋势。未指定 `id` 时使用路径和标题。带 `id` 的参数化用例将每行数据计入身份，调整字段顺序可保留身份。复现和源码定位仍使用原运行的 `caseId`。
- `test.each(rows)`：按行展开参数化用例，标题里的 `$name` 会被行值替换，行值同时出现在 `ctx.row`。
- `beforeEach(fn)` / `afterEach(fn)`：当前文件的每条用例前后执行。也可以写成 `test.beforeEach` / `test.afterEach`。
- 常用 `options`：`timeoutMs`（毫秒）、`platforms`（`['android','ios','harmony']` 子集）、`runtimeKinds`（`['physical','simulator']` 子集）、`requires`（说明检查来源，其中 `network` 会触发设备批次的代理准备）、`network`（本格网络范围与变量）。
- 只操作本地 UI 时可声明 `network: { proxyOptional: true }`。与抓包用例同批时，Engine 为这类用例透传流量。已有手动抓包、启用的场景规则、明确声明的网络需求仍按相应配置执行。动态 Mock、回放、录制、`net.capture` 和 `net.proxy` 从调用时挂载路由。首次启用前读取 `net.observe`、`net.flows`、`net.request` 或检查网络断言会收到 `NETWORK_CAPTURE_NOT_STARTED`。要采集启动请求，请先配置抓包范围，并在 `requires` 中为相应断言声明 `network`。
- 当 HTTPS Mock 或回放规则只在测试代码中注册时，声明 `network: { requiresTls: true }`。预检会提前检查主机证书和设备信任，实际拦截范围由启用的规则决定。项目 `use.network` 可以设置相同的默认值，用例自己的 `network` 会整体覆盖项目默认值。纯 HTTP 用例按实际抓包目标判断。
- 从探索会话生成动作草稿时，Studio 的「仅操作本地界面」选项对应同一设置：勾选后草稿请求带上 `network.proxyOptional`，生成的用例同样声明 `network: { proxyOptional: true }`。

`timeoutMs` 未显式给出时，继承 `vilox.config.ts` 里 `run.timeouts.test`（`"30s"` 这类写法，`duration()` 支持 `ms`/`s`/`m`）；断言预算来自 `run.timeouts.assertion`。

用例内的原生截图和界面树观察共享用例剩余时间。执行器在 10 秒内未返回响应头，或接收响应体时连续 10 秒没有新字节，Engine 会结束本次读取。只要持续收到数据，整个传输就可以超过 10 秒。用例期限、断言期限和取消仍然生效，最早到达的限制优先。失败后的独立证据采集有自己的 10 秒上限。

## Locator：找到界面元素

`ctx.ui` 提供五种语义定位加任意选择器：

```ts
ctx.ui.getByRole('button', { name: '登录' })
ctx.ui.getByLabel('用户名')
ctx.ui.getByTestId('login-submit')
ctx.ui.getByPlaceholder('输入用户名')
ctx.ui.getByText('欢迎', { exact: true })   // 字符串默认精确，也可传 RegExp
ctx.ui.locator({ id: 'login-submit' })
```

Locator 是惰性的，可以继续收窄：`locator.getByText(...)`、`locator.locator({...})`、`filter({ hasText, hasNotText, has, hasNot })`、`and/or`、`nth/first/last`。

## 操作

```ts
await locator.click();
await locator.longPress({ durationMs: 1500 });
await locator.doubleTap();
await locator.fill('小明');          // 等价于 type(text, { replace: true })
await locator.type('-suffix');       // 追加
await locator.clear();
await locator.check();               // setChecked(true)
await locator.dragTo(target);
await locator.pinch(0.5);
await container.scroll('up'); // 在容器内向上滑动一次，查看后面的内容
await locator.scrollIntoViewIfNeeded({ container, direction: 'up', maxSwipes: 10 });
```

`ctx.ui` 直接操作：`tap`/`tapPoint`/`type`/`swipe`/`drag`/`pinch`/`key('Enter')`。坐标类操作必须带 `observationId`，先 `ctx.ui.observe()` 再操作，避免点到一个已经不在那里的位置。

鸿蒙输入框的 `fill()` 和 `type()` 报告输入动作的结果。需要验证公开文本的精确内容时，可以用 `fill(text, { verify: { kind: 'valueEquals', value: text } })` 或读 `inputValue()` 后断言。密码框用登录成功或拒绝等实际结果做断言。

App 级操作包括 `ctx.app.launch({ arguments })`、`ctx.app.terminate()` 和 `ctx.app.background(durationMs)`。`ctx.app.id` 来自运行时冻结的工作区映射，优先使用 `平台:设备类型`，例如 `ios:simulator`，其次使用平台默认值。具名项目的 `use.app` 可以选择工作区已授权的应用。

## 读取与等待

```ts
await locator.textContent();
await locator.inputValue();
await locator.isEnabled(); await locator.isFocused(); await locator.isChecked();
await locator.count();
await locator.boundingBox();
await locator.screenshot();          // PNG Buffer，可经 testInfo.attach 归档
await locator.waitFor({ state: 'visible', timeoutMs: 5000 });
```

界面级：`ctx.ui.observe({ projection: 'tree' | 'pixels' | 'combined' })` 抓当前界面；`ctx.ui.keyboardVisible()` 读键盘状态。

规则：不写 `sleep`。所有等待都落在 UI 状态、网络状态或后端状态上。

### 本地视觉能力

在插件页选择「本地安装」，输入本机插件 ZIP 的绝对路径。PaddleOCR 离线安装选择以 `-offline.zip` 结尾的完整包。安装及自检成功后，在工作区的插件详情中为 `vision.template` 和 `vision.ocr` 分别选择提供者。普通 UI 查询无需安装视觉插件。CLI 通过 `plugin providers` 查看当前选择，使用 `plugin select --id vision.template --plugin-id vilox-opencv` 指定实现，省略 `--plugin-id` 可清除选择。MCP 对应 `vilox_plugin` 的 `providers` 和 `select` 操作。

用例收集会扫描直接调用、可解析的共享函数和平台分支。计算属性、外部包回调等动态调用可在测试选项中显式声明 `capabilities: [{ id: "vision.ocr", version: 1, platform: "android", dynamic: true }]`。缺失必需能力只阻断适用的用例和平台。动态依赖在进入分支时校验。行内子串需要提供者声明 `matchRange`。

项目可在 `projects[]` 中提供 `providers: [{ id: "vision.ocr", pluginId: "vilox-paddleocr", parameters: { language: "ch" } }]`。显式工作区选择优先于推荐。加入 `packageDigest` 或 `modelDigest` 启用固定策略，工作区选择冲突会阻断依赖单元。摘要取自运行绑定，参数只存放可公开归档的配置。运行期间和复现时使用冻结版本及参数，提供者错误会直接报告。

从同一个全屏 PNG 获取观察 ID 和原生像素大小，再将该截图传入模板匹配。

```ts
const image = await ctx.ui.screenshot();
const frame = ctx.ui.screenshotFrame(image);
const match = await ctx.ui.locateImage(template, { screenshot: image });
```

`frame` 包含 `observationId`、`evidenceId`、`width` 和 `height`。复制后的 Buffer、编辑过的字节、控件裁图和原生尺寸不符的图像会收到 `SCREENSHOT_FRAME_REQUIRED`。使用原始 Buffer 保留帧关联。

识别结果包含文字、置信度和原始截图坐标。直接读取一次结果，可在本地执行多条查询。默认每次操作重新截图。显式传入同一张完整的设备截图时，同一用例尝试中连续查询相同区域和相同 `matchRange` 设置会共享一次识别。只保留最近一组结果，调用方修改返回值不会影响后续查询。点击始终携带原始观察 ID，由执行器检查该帧是否仍可操作。点击要求唯一、高于或等于置信度阈值的目标及有效的观察 ID。默认阈值为 0.8。

```ts
const screenshot = await ctx.ui.screenshot();
const result = await ctx.vision.ocr({ screenshot });
const title = result.items.find(item => item.text === "确认订单");
await expect(title !== undefined, "title").toEqual(true);
await ctx.ui.getByImageText("提交", { screenshot, minConfidence: 0.9 }).click();
```

`exact: false` 匹配包含目标文字的整行。`matchRange: true` 只允许使用识别器给出的词边界定位子串。若缺少词框、目标重复或帧已失效，点击失败。

需要在同一帧查询多段文字或获取滑动起点时，从 `@vilox/test` 导入 `matchImageText`。它使用已有的识别结果，返回所有命中项的文字、行置信度和全屏像素框。请按业务规则处理不可读区域和多个候选。同一行内的重复子串也会分别返回。

```ts
const frame = await ctx.vision.ocr({ matchRange: true });
if (!frame.items.length) throw new Error("SCREEN_TEXT_UNREADABLE");
const hits = matchImageText(frame, "立即预约", { matchRange: true });
if (hits.length !== 1 || !frame.observationId) throw new Error("TARGET_NOT_UNIQUE");
const [left, top, right, bottom] = hits[0].bounds;
await ctx.ui.tapPoint({
  x: (left + right) / 2,
  y: (top + bottom) / 2,
  observationId: frame.observationId,
});
```

## 断言 `expect`

`expect` 按被断言对象分派：

```ts
// Locator
await expect(locator, 'obligation-id').toBeVisible();
await expect(locator, 'id').toHaveText('Welcome, 小明');
await expect(await locator.inputValue(), 'readback').toEqual('小明');
await expect(locator, 'id').toBeChecked();
await expect(locator, 'id').not.toBeChecked();

// 任意值
await expect(count, 'id').toEqual(1);

// Web 元素（见下）
await expect(page.locator('#submit'), 'id').toBeEnabled();

// 网络请求
await expect(request, 'id').toHaveBeenCalled();
```

第二个参数是 obligationId：这条断言在运行证据里的身份。断言在断言预算内自动重试，超时才失败。另有具名入口：`expect.ui(id, selector)`、`expect.uiState(id, { property: 'keyboardVisible' })`、`expect.backend(id, path, { origin })`、`expect.rejection(caught, obligationId?)`。

需要确认某个 Engine 操作按预期拒绝时，把 catch 到的原值交给 `expect.rejection`：

```ts
let caught: unknown;
try {
  await locator.waitFor({ state: 'visible', timeoutMs: 500 });
} catch (error) {
  caught = error;
}
await expect.rejection(caught, 'missing-banner-timeout').toHaveCode('TIMEOUT');
```

只有真实 Engine `OpError` 的 code 匹配，且该错误已关联到记录中的操作步骤时，断言才显示符合预期；证据仍保留原错误码。没有发生拒绝或错误码不同都会使断言失败。异种异常、未关联步骤的 `OpError` 会按原值重新抛出。

## 网络：`ctx.net`

`ctx.net.mock(rules)` 追加本次尝试的临时规则。需要在首次加载后切换响应时，使用 `await ctx.net.mock(nextRules, { replace: true })`。Engine 先验证新规则，成功后一次切换临时规则表。校验失败时原规则仍生效。用 `await ctx.net.mock([], { replace: true })` 清空临时规则，保留用例预先声明的规则和场景。切换前已经匹配的请求继续使用原响应。

若目标 HTTPS 主机仅在第二阶段改写，首次访问前先声明该主机和路径的 `pass` 规则，让连接从开始就进入抓包范围。

```ts
// 声明本次尝试的 Mock，尝试结束自动撤销
const handle = await ctx.net.mock('规则名', '响应名');     // 引用工作区已有规则
const inline = await ctx.net.mock([{ id: 'my-rule', action: 'mock', method: 'GET',
  host: 'api.example.com', path: '/items', status: 200,
  headers: { 'Content-Type': ['application/json'] }, body: '[]' }]);
await handle.stop();

// 等待并断言真实请求。match 字段：host/hosts、path、pathRegex、method、query、headers、body
const request = ctx.net.request({ host: 'api.example.com', method: 'POST', path: '/api/login' });
await expect(request, 'login-once').toHaveBeenCalled();
await expect(request, 'login-query').toHaveBeenCalledWith({ query: { q: '中文' } });

// 抓一条完整请求/响应
const captured = await ctx.net.capture({ host: 'api.example.com', path: '/api/items' });

// 录制一段固定窗口流量，之后可断言精确次数
const recording = await ctx.net.record();
// ...操作...
await recording.stop();
await expect(request, 'twice').toHaveBeenCalled({ recordingId: recording.recordingId, times: 2 });

// 查看流量与字段（flows 参数：host/path/method/limit）
await ctx.net.flows({ host: 'api.example.com', limit: 50 });
await ctx.net.replay('mocks/saved-flow.json');   // 用工作区内录好的流量做 Mock

// 按匹配条件观察一批请求，batch 携带本次观察的归档步骤号
const batch = await ctx.net.observe({ match: { host: 'api.example.com', path: '/api/items' } });
```

`ctx.net.observe({ match, afterSeq?, timeoutMs? })` 返回一个 `NetworkRequestObservation`。设置 `timeoutMs` 可以等待匹配的请求。`requests` 包含此次读取匹配到的已结束请求，`complete` 标明此次读取的捕获完整性。返回的 `step` 是这次观察在本次执行中的归档步骤号，后续自定义断言可以引用它。

连续观察时传入上一批的 `afterSeq`，把 `pendingFlowIds` 加入待决集合，再移除 `resolvedFlowIds`。精确计数需要各批次均完整且待决集合为空。录制按请求首次发布时刻确定成员，`stop()` 固定当时的待决状态。匹配候选仍在途、正文无法判定或详情缺失时，精确次数断言（含零次）返回 `unverified`。

通过 `match.query` 或 `match.headers` 限定本次请求，再读取 `requests[i].flow.flowId` 和 `flow.error`。只有 `upstream_tls_certificate_rejected` 表示上游证书校验失败。`upstream_tls_handshake_failed` 表示其他握手失败，`upstream_tls_config_error` 表示信任配置失败，`upstream_error` 表示一般回源错误。设备侧 CA 的准备状态由 `device.list` 的 `ca` 字段提供。

用任意值断言时，把依赖的观察批次显式传给 `toEqual` 的第三个参数，`observations` 最多 256 个，引用本次执行中已成功归档的 `net.observe` 步骤：

```ts
const list = await ctx.net.observe({ match: { host: 'api.example.com', path: '/api/items' } });
await expect(list.requests.length).toEqual(3, 'items-request-count', { observations: [list] });
```

声明的引用在 Studio 运行详情和 triage 中显示为 `declared` 观察窗口；时间上排在断言之前但未声明的观察只标记为 `preceding`，不被当作断言依据。计算 `actual` 的业务过滤逻辑仍是用例自己的代码，Engine 只校验引用并保留观察，不代为解释过滤器。

## WebView：`ctx.web`

```ts
const targets = await ctx.web.targets();
const page = await ctx.web.page({ url: targets[0].url, targetId: targets[0].targetId });

await page.locator('#name').fill('Vilox');
await page.getByRole('button', { name: '提交' }).click();
await expect(page.locator('#result'), 'web-result').toHaveText('ok');

const shadow = await page.shadow('#host');       // Shadow DOM
const frame = await page.frame('iframe', expectedUrl);  // iframe
```

Web Locator 支持 `click/fill/clear/scrollIntoViewIfNeeded/waitFor` 和一组 `is*`/`textContent/inputValue/boundingBox/count` 读取；断言含 `toBeVisible/Hidden/Enabled/Disabled/Editable/Checked/Focused/toHaveText/toHaveValue/toHaveCount` 及 `.not`。

## `agent.check`：模型断言

`ctx.agent.check(expectation, obligationId, options?)` 把一句自然语言期望交给配置的模型，对着当前界面（或指定的 `observations`/`observationId`）判断真假，结果写进运行证据。适合"布局是否合理"这类难以选择器化的断言：

```ts
await ctx.agent.check('页面顶部显示用户昵称，且没有错位', 'layout-nickname');
```

`workspace.update` 的 `agentDisabled` 只关闭当前工作区的交互式首页 Agent 回合，且该设置只接受本机操作员；关闭后用例里的 `ctx.agent.check` 等显式模型断言仍按工作区模型绑定执行，历史会话与只读运行证据保持可查。

本地创作用例包放在 `cases/<包 ID>/` 下，入口列入 `case.json`。依赖的插件和资源需要在当前工作区启用并绑定，版本、动作和资源策略须与声明匹配。多个来源提供同名依赖时，显式设置 `sourceId`。没有指定来源和版本的共享用例包可直接引用本地同级目录。已安装的用例包使用安装时锁定的依赖。

需要对照已知样式时，给检查点指定当前用例包内的参考图名称。多个用例可以共用同一张图。下例在 `cases/shop/checkout.vilox.ts` 中使用 `cases/shop/references/cart.png`。

```ts
await ctx.agent.check(
  '对照购物车卡片的标题、价格与结算按钮布局。金额可变，按钮应完整可见。',
  'cart-layout',
  { reference: 'cart' }
);
```

- 使用当前平台的专属图片（例如 `cart.ios.png`）时，该文件优先。传入 `referenceScope: 'platform'` 要求必须有专属图片。参考图随用例包发布，普通运行读取启动时冻结的图片。
- 用例作者负责把所需的 PNG 和清单随用例一起提交。迁移时可通过 CLI 或 MCP 指定 `referenceDeviceId`，在一台适用设备上对可独立验证的业务条件取图。首张图建立后记录为未验证，后续运行才会对比。需要独立样图的检查写 `requireExisting: true`。普通运行按包读取图片，缺图时检查版本并联系作者。
- 参考图比对由 vision 分别观察两张原图，decide 根据观察事实和业务要求逐项裁决。单张原图限 4 MiB。相同参考图、提取条件和模型可在同一次运行内共享描述。模型不可用、证据不完整或存在受保护输入时保留未验证。
- 运行统计里的 `aiTiming.requests` 记录审查次数。单次参考图审查通常调用两次视觉模型和一次决策模型，同一运行中复用参考描述时省去一次视觉调用。展开步骤的“原运行”可查看各次调用的模型、耗时和服务商提供的 Token 数。
- 通过运行详情复核历史步骤。`run.review` 需要当前步骤的 runId、cellId、attempt、step 和明确预期。可以选择原归档参考、另一步骤或单图复核。勾选原图联合复核直接交给视觉模型。`run.reviews` 可按步骤查看独立结果。
- 更新参考图只修改本地用例包。发布前在用例发布预览里核对图片、清单和脚本。其他成员在扩展里检查更新。用例执行需要可用的工作区模型绑定。
- 操作前后两次已采集的观察用 `observations.current` 和 `observations.reference` 绑定同一次尝试内的 observationId。它们与用例包参考图互斥。模型检查在普通运行执行，确定性资格验证仍要求零模型调用。

配套的 `ctx.agent.waitFor(predicate, options)` 按间隔轮询界面（`projection` 取 `tree`/`pixels`/`combined`/`none`），谓词返回非 `false` 即成功，常用于等待某个 WebView target 出现。

## 后端直通：`ctx.backend`

当后端可达时直接断言服务端事实，不绕 UI：

```ts
const state = await ctx.backend.get('/test/accounts/42', { origin: 'https://api.example.com' });
await ctx.backend.post('/test/accounts', { name: '示例用户' });
await ctx.backend.delete('/test/accounts/42');
```

## Fixture 与资源

```ts
import { fixture } from '@vilox/test';

export const account = fixture('account', async (ctx, use) => {
  const created = await createAccount(ctx);
  await use(created);        // 用例拿到值
  await cleanup(created);    // use 返回后自动执行清理
});

// 用例里：
const acct = await ctx.use(account);
```

同一个 fixture 每次尝试只 setup 一次。同名的不同 fixture 会触发 `FIXTURE_IDENTITY_CONFLICT`。fixture 支持依赖（setup 里再 `ctx.use` 别的 fixture），循环依赖报 `FIXTURE_DEPENDENCY_CYCLE`。每次尝试结束按依赖反序清理，清理失败计入用例失败。

### 引用同仓库的共享数据

社区的数据集登录用例在 `case.json` 中声明资源。省略 `as` 时按资源 ID 读取，显式填写同一个 ID 结果相同。也可另取 `sampleUsers` 这类标识符，并同步修改读取处。

```json
{
  "dependencies": [
    { "kind": "resource", "id": "sample-users", "policy": "fixed" }
  ]
}
```

安装用例包时，Engine 一起安装并挂载数据集。用例通过别名读取当前运行锁定的内容。

```ts
const dataset = await ctx.data.json<{ users: { nickname: string }[] }>(
  'sample-users', 'content.json'
);
```

版本策略和复跑规则见[扩展模型](extension-model.md)。

## 数据与附件

```ts
import { data, asset } from '@vilox/test';

const rows = data.csv('cases/data/accounts.csv');   // 配 test.each
const json = data.json('cases/data/payload.json');
const bytes = asset('cases/data/image.png');        // Buffer，不得逃出工作区

await ctx.testInfo.attach('screenshot', { body: pngBuffer, contentType: 'image/png' });
await ctx.testInfo.attach('notes', { body: '文本', contentType: 'text/plain' });
```

## 录制与编辑

```sh
vilox case read --path cases/x.vilox.ts
vilox case record start --device DEVICE_ID --path cases/x.vilox.ts --expected-version VERSION --from-step 0
vilox case record stop --recording-id RECORDING_ID [--discard true]
```

用读取结果中的 `version` 替换 `VERSION`。`fromStep` 从 0 开始，回放包含所选步骤，新增操作插在该步之后。省略 `fromStep` 会在已有线性用例末尾追加。新建录制可省略路径自动命名，或传 `--path cases/new.vilox.ts --create-only true`。取消、准备未完成、准备失败或没有新增操作时，停止结果为 `saved: false`，文件保留原文。

录制把设备操作翻译成 `locator.click()`、`type()` 等调用。录完通常要手工编辑，把脆弱的坐标操作换成语义 Locator、补上断言、抽公共 helper。编辑后用 `vilox case check --path cases/x.vilox.ts` 做类型检查与收集验证，`vilox case qualify` 可以无模型连跑两遍验证稳定性。

## 程序化创作与验证

AI 宿主（Codex、Pi 等）或脚本按同一套 Engine 接口完成"找、写、查、跑、修、复验"：

1. **查找**：`vilox case list --collect true` 列出用例和注册的测试；
   `vilox case read --path ...` 取得当前 `source` 与 `version`。
2. **写入**：`vilox case save --path cases/x.vilox.ts --create-only true --source "$(cat x.vilox.ts)"`
   新建文件；编辑已有文件传 `--expected-version VERSION`。`source` 与 `steps` 互斥，
   保存返回新的 `version`，冲突后重读再改。
3. **静态检查**：`vilox case check --path cases/x.vilox.ts` 返回 `{ok, errors}`；
   `usesVision: true` 的用例需要 `model.get` 里已有可用绑定，否则相关断言保留未验证。
4. **预检**：`vilox run preflight` 与 `run.start` 传同一组
   `cases`/`deviceIds`/`cells`/`project`/`app`/`scene`，并从预检结果把 `confirmation`
   交回 `run.start`（`case.qualify` 同样接受）。返回的 `checks` 里
   `level=blocked` 表示 App 未解析、缺图等阻塞。设备未准备、忙碌或动态检查无法确认时，查看对应格的 `readiness` 与 `reasons`。
   仅调试就绪项时同时采用 `ready.cases`、`ready.deviceIds`、`ready.cells`，并按选中的 `caseId` 与 `deviceId` 过滤 `confirmation.cells` 后一起提交。复用要求同一工作区、同一输入和同一配对，否则返回 `RUN_PREFLIGHT_CHANGED`。空选择直接结束。
5. **执行**：`vilox run start --cases '["cases/x.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait`；
   无 `--wait` 时用返回的 `runId` 轮询 `vilox run get`。稳定性验证用
   `vilox case qualify --path ... --device-ids '["DEVICE_ID"]'`（固定 `repeat=2`，
   不调用模型）。
6. **诊断**：`vilox run diagnose --run-id RUN_ID` 给出分组、证据缺口和 `nextCheck`；
   `vilox run triage --run-id RUN_ID --cell-id 'CASE_ID/DEVICE_ID'` 查看代表尝试的
   `summary`、`failedStep` 与证据路径，`cellId` 即 `run.get` 的 `matrix` 里
   `caseId/deviceId`。已结束运行可用 `run.get --include-comparisons true` 读取逐格比较分段，
   或用 `vilox run report --run-id RUN_ID` 读取版本化报告视图（独立 JUnit 示例见 `sdk/plugin/examples/junit`）。
7. **修复后复验**：`vilox run rerun --run-id RUN_ID --mode current` 用当前源码重收集；
   验证冻结输入时用默认 `reproduce`。`--cells` 传 `[{"caseId":"...","deviceId":"..."}]`
   只复验目标格。对照某个已完成运行做变更回归时，`vilox run impact --run-id RUN_ID`
   返回可整组转交给预检的 `cases`/`deviceIds`/`cells`/`project`/`app`/`scene`；预检后再把其
   `confirmation`（仅运行就绪子集时按 `caseId` 与 `deviceId` 过滤 `confirmation.cells`）一并交给 `run.start`。

需求驱动的创作可交给 `task.plan --text "..."` 起草测试计划；计划引入新用例或新 Mock
时 `task.start` 必传 `confirm: true`，并按 `pointId` 把每条 suggested 检查恰一次列入
`acceptedChecks` 或 `rejectedChecks`，缺依据或依据为 user 的新点同时补 `expected`。

## 插件调用

用例里可以调用已安装插件声明的能力：`ctx.plugin.call(pluginId, name, input?)`。

`name` 是插件声明的 action ID（如 `myplugin.invoke`），输入 `input` 按该 action 的 input schema 校验后原样传给插件。仅当 action 的 input schema 声明了 `device` 属性时，运行时才把当前用例的设备路由（`deviceId/platform/kind/debugTarget/appId`）注入 `input.device`；输入驱动的动作（如下载、查询）不会收到 `device` 字段。

声明 `guard: "confirm"` 的动作不能通过 `ctx.plugin.call` 执行，会在启动插件前返回 `PLUGIN_ACTION_CONFIRMATION_REQUIRED`。这类动作须由本机操作员通过 `plugin.invoke`（或 CLI 投影命令）显式传入 `confirm: true` 与 `expectedVersion`。
