# Vela 设备库

Vela 的独立设备执行底座，包名 `@vela/device`。负责设备发现、会话、界面观察、定位、操作和证据；测试用例、广告规则、Mock、模型决策和业务验收由上层负责。

## 三种入口，同一个运行时

| 入口 | 调用方式 | 用途 |
| --- | --- | --- |
| CLI | `vela device …` | 终端、编码 Agent、CI |
| SDK | `@vela/device` | TypeScript / JavaScript 程序调用 |
| MCP | `vela device mcp`，服务名 `vela-device` | AI 工具调用设备能力 |

CLI、MCP 和 SDK 使用同一套 `operations.ts` / `runtime-contract.ts` 协议，通过本地 Unix socket 连接运行时。无需打开桌面工作台。`@vela/cli` 是独立命令入口；与 `@vela/device`、`@vela/wright` 同版本安装。`npm run pack:foundation` 构建本地 tarball，不发布到 npm。设备包包含 Android 助手和已构建的 iOS 模拟器 Runner；鸿蒙真机和模拟器都使用 HDC／官方 UiTest，不包含也不安装测试 HAP。iOS 真机签名产物不随包分发，可使用 `VELA_DEVICE_ASSETS`（包含 ios-wda/）或 `MTEST_IOS_WDA_ROOT` 指向本机签名构建。

```sh
npm run build:device

vela device list
vela device open tv.danmaku.bili -d SERIAL -s smoke
vela device snapshot -s smoke
vela device click -s smoke --text '搜索'
vela device fill -s smoke --class android.widget.EditText --value '中文测试'
vela device swipe -s smoke --direction up
vela device screenshot result.png -s smoke
vela device history -s smoke
vela device close -s smoke
```

CLI 会话名默认是 `default`，按运行目录的真实路径隔离；以上命令应在同一目录执行。不同并行任务用不同 `-s NAME`；同名活动会话不会被悄悄替换。SDK/MCP 返回的真实会话 ID 使用 `--session-id ID`。截图默认写 `screenshot.png`，存在同名文件时拒绝覆盖。`-d` / `--device` 指定设备；`--json` 显式选择 JSON（默认），`--format text` 便于人工阅读。

`vela device daemon start|stop` 管理本地服务；一般无需手工启动。`vela device batch --session smoke --file actions.json` 执行一组设备动作，`vela test suite.json -d SERIAL` 执行测试用例，`vela task "目标"` 启动工作台业务任务；这三种语义分别处理。

新工作空间默认为 `~/.vela/device-runtime`。优先级：`--home` > `VELA_DEVICE_HOME` > `VELA_HOME/device-runtime` > 默认目录。没有旧命令、旧包名或旧工作空间环境变量的回退。

SDK 示例：

```ts
import {openDeviceSession} from '@vela/device';

const session = await openDeviceSession('/absolute/private/device-workspace', {
  deviceId: '明确选择的设备', appId: 'tv.danmaku.bili', owner: 'my-test',
});
try {
  await session.snapshot();
  await session.locator({text:'下载', within:{text:'目标卡片'}}).tap();
  await session.locator({text:'下载中'}).wait({state:'visible'});
} finally {
  await session.close();
}
```

原生角色定位使用当前驱动实际支持的 `button`、`textbox`、`checkbox`、`switch`、`link`、`image`、`list`、`text`。`role` 是规范化的设备属性；业务里叫“页签”或“卡片”，不代表树中存在同名角色。其他定位可用已观察到的 ID、文案、描述或原生类名；不要凭业务名称猜测。

## 库接口

- 主入口：`openDeviceSession`、会话与定位器 API，以及 `deviceDoctor` / `prepareAndroidDevice`。
- `/client`：共享运行时协议客户端。
- `/protocol`：请求、快照、动作、回执和设备类型。
- `/selectors`：可在浏览器使用的选择器、树定位与 `evaluateCondition` 状态判定，无设备 IO；Wright 共用此判定。
- `/selectors` 的 `waitForTarget` 在目标等待失败时抛出 `TargetWaitError`，携带 `diagnostic.reason`、观察 ID、候选节点 ID 及遮挡节点 ID。`not_found` 只表示该次观察没有匹配项，不能证明应用中不存在目标。工作台 `vela_batch` 会把这些字段保留在 `failure` 与 `batch_paused` 事件中，供执行器区分遮挡、禁用、歧义、移动和树不可用。等待超时不授权点击，也不自动重放动作。
- `/cli`：统一 `vela` 命令调用的设备子命令处理器，也导出 `serveDeviceMcp` 供独立 MCP 集成。
- `/integration`：工作台录制、流预览及驱动扩展 API。现有业务录制会话仍使用此入口和共享租约；新回归使用根 SDK。尚未宣称所有业务会话均已进入 daemon。

```sh
vela device doctor --platform android
vela device install --device SERIAL
vela device doctor --platform ios --kind simulator
```

`doctor` 只检查宿主机条件，不控制手机；`install` 明确安装 Android 助手，先获取同一设备租约。安装完成不代表无障碍或取树已通过；系统权限由使用者开启。iOS 模拟器需要兼容 Xcode，真机需要本地签名构建与设备信任。鸿蒙通过 HDC 和官方 UiTest 命令工作，不安装 Vela Run，也不需要 Android 式无障碍服务。

## WebView DOM 与原生会话共用回执

Android 已开放可调试 WebView 的list、inspect、click、fill；SDK、独立CLI和生成的`device_webview` MCP工具经过同一DeviceRuntime、Driver和操作回执。iOS/Harmony当前没有此通道，明确拒绝；能力列表也不宣称支持。需要App实际暴露DevTools WebView，未暴露时list返回空targets和原因，不注入App。

```sh
vela device webview list -s smoke
# 使用上一条结果中明确选择的TARGET_ID和已检查的页面URL，不默认选择第一项
vela device webview inspect -s smoke --target TARGET_ID
vela device webview fill -s smoke --target TARGET_ID \
  --expected-url 'https://observed.example/' --selector '#name' --value '中文测试' --request fill-once
vela device webview click -s smoke --target TARGET_ID \
  --expected-url 'https://observed.example/' --selector '#submit' --request click-once
```

DOM选择器使用CSS。`--root-path`接收显式JSON数组，例如`[{"kind":"shadow","selector":"#host"}]`；同源iframe使用`{"kind":"frame","selector":"iframe","expectedUrl":"已检查的frame URL"}`。fill允许空字符串清空文本输入，拒绝password、checkbox等非文本类型。click/fill必须有精确expectedUrl、唯一target/selector、当前可见节点；不会自动滚动、重新定位或重试不确定修改。inspect包含URL、rootPath、elementQuery、匹配总量、可见性、可编辑性、真实焦点和边界。complete仅指elementQuery匹配的节点是否全部返回，最多1000项，不代表整个DOM或跨shadow/frame的完整树，不能据此单独证明目标不存在。

```ts
const listed = await session.webview({type:'list'});
// targetId由调用者从listed.value.targets中明确选择
const inspected = await session.webview({type:'inspect', targetId});
const filled = await session.webview({
  type:'fill', targetId, expectedUrl:inspected.value.url, selector:'#name', text:'中文测试',
}, {requestId:'fill-once'});
console.log(filled.receipt.id, filled.value.value);
```

`session.webview()`返回`{receipt,value}`，读操作和修改都保留请求编号与原始回执。WebView操作先检查前台必须为会话App，即使其他App在allowedAppIds中也不能操作后台WebView。完成后，之前的原生snapshot引用失效，需要重新取证。

同一请求ID/相同内容仅返回原回执，不再次触发DOM操作；不同内容拒绝。修改结果未知时SDK抛出携带回执的`DeviceOperationError`，CLI退出3，MCP标记错误；公用运行时先要求recover重新取证，不能继续修改或盲目重放。recover不导航、不重启App、不重放修改；成功派发click仍不代表业务通过。主文档唯一执行上下文和renderer期限约束防止本次已验证的换页/超时续体问题；它不撤销App自身的事件或异步任务，也不保证原生前台检查与DOM执行原子一致。

MCP请求形如`{sessionId,requestId,action:{type:'fill',targetId,expectedUrl,selector,text}}`。未知字段、任意脚本、强制执行、隐式目标等不属于接口，明确拒绝。工具静态annotations保守声明可修改，因为同一工具同时提供list/inspect和click/fill。结果契约由`WebViewResult`及`WebViewResultFor`导出，`/protocol`另导出分项schemas。本次为版本3协议的增量方法；旧daemon不支持时返回METHOD_NOT_FOUND，不自动降级或重放。

详细模拟器证据、最终差异复核与待验收项见[WebView底座入口验收](../../docs/foundation/WEBVIEW-PARITY-ACCEPTANCE-20260929.md)。

## 当前平台实现

运行时每个平台只有一个对外 driver：`AndroidDriver`、`IosDriver`、`HarmonyDriver`。真机和模拟器使用相同的观察、定位、动作校验与回执合同；`kind` 只决定设备连接、原生产物或专属能力。Android 两类设备都走 ADB 与 Vela Run；iOS 两类设备都走 WDA/XCTest，模拟器由 `simctl` 管理录像，真机需要签名 Runner 与端口转发；鸿蒙两类设备共用 `HarmonyDriver`，使用官方 UiTest CLI 完成树、截图和操作。

| 平台 | 当前代码路径 | 验收边界 |
| --- | --- | --- |
| Android 真机 / 模拟器 | 自有 AccessibilityService + 常驻 LocalSocket；默认 ARTEMIS 适配树采集；快照绑定动作与 Unicode 填充 | 默认助手失败会显式报错，不自动切至系统 UIAutomator。动态页面取树仍有待解决超时，见复核报告 |
| iOS 真机 / 模拟器 | 自行构建、随产品维护的 WebDriverAgent 源码适配，通过 XCTest 查询和操作；simctl 管理模拟器及录像 | 需要 Xcode 和构建产物；真机另需签名、信任与 USB 转发。实现存在不代表所有设备或哔哩哔哩业务验收通过 |
| 鸿蒙真机 / 模拟器 | 单一 `HarmonyDriver`：HDC／官方 UiTest，产品无需安装 HAP | 模拟器已完成 Demo 输入、点击与回读；哔哩哔哩业务验收另行记录。CLI 长按仅能表达固定 1500 ms；录像与网络尚未支持 |

iOS 构建入口为 `node scripts/build-ios-wda.mjs`；所需构建产物及设备条件以该脚本和运行时诊断为准。SDK 的设备能力不等于代理、PB、Mock 等业务能力。

## 执行合同

- 同一台设备只有一个写者。CLI、SDK、MCP 和上层业务共享设备租约。
- 控件引用绑定快照；旧引用、目标歧义、前台变化、几何变化会被拒绝。目标可以按 role、文本、类型或容器定位，不强制依赖 App 提供 ID。
- `visible` 与 `actionable` 分开；批量操作等待唯一、可操作且稳定的目标。树不完整不能单凭缺少节点证明元素不存在。iOS 可通过与选择器绑定的 XCTest 查询证明不存在；Android 消失断言请求全窗口、包含隐藏节点的采集。鸿蒙默认 UiTest 过滤隐藏节点，当前不能仅据此证明元素不存在，相关断言保留为未确认。
- 取树和截图按需选择；返回树范围、完整性与截图坐标信息。不是系统原子快照，不伪造一致性。
- 同一请求 ID、同一内容返回原回执；同 ID 不同内容拒绝。动作结果未知时不自动重放。
- 原生操作超时但尚未返回时保留设备占用。取消不会撤销已经派发的动作；后续步骤停止。
- 恢复重新观察，不重放；进程重启不复活旧控件引用。journal 写入失败时不派发新动作。
- CLI 退出不关闭显式会话；没有会话和在途请求时，daemon 默认空闲 5 分钟退出。
- CLI 退出码：0 完成、2 拒绝/输入错误、3 结果未知、4 连接/服务错误。操作派发成功不等于业务测试通过。

广告工作流与独立运行时目前共享设备原语和租约，但尚未宣称所有业务会话已迁移到 SDK。实际证据和剩余问题见[底座复核](../../docs/foundation/FOUNDATION-REAUDIT-20260928.md)。

## 电脑端通信协议

CLI、SDK 与 daemon 使用 JSON-RPC 2.0 请求/响应格式，经本机 Unix socket 传输 NDJSON。`info` 返回 Vela API 版本（当前 3）、方法和传输能力；SDK 先核对版本，再允许设备操作。旧版服务明确拒绝，不自动降级。

```json
{"jsonrpc":"2.0","id":"rpc-1","method":"list","params":{}}
```

这是 Vela 的请求/响应协议配置：暂不支持 notification、JSON-RPC 批请求数组或流式通知。`batch` 是有序设备动作方法；连接支持多个在途请求。JSON-RPC 的 `id` 用于匹配一次通信，操作参数中的 `requestId` 用于持久化回执及去重，两者不能混用。

标准解析/请求/方法/参数错误使用 -32700、-32600、-32601、-32602；运行时领域错误使用 -32000，并返回 `data.code`、`dispatched`、`retryable:false`。动作是否完成仍以回执为准。通信失败不自动重发动作。Android Helper、iOS XCTest/WDA、鸿蒙原生接口不因此改变，也不宣称本协议与 mobilecli 或 agent-device 可以互换。

取舍依据和验证见[CLI 与协议对齐记录](../../docs/foundation/VELA-CLI-PROTOCOL-20260928.md)。

## 本轮生命周期修正

`cancel` 同时取消当前操作的后续动作和当时已排队的请求；取消后显式提交的新请求仍需满足会话可用与恢复条件。原生调用未返回时不释放设备占用。SDK 并发 `close()` 共享一次关闭请求，关闭期间拒绝新操作。

等待返回完整视图（最多 3000 个节点），避免 500 个节点的紧凑视图丢掉已定位控件。超过完整视图预算的目标仍会被引用校验拒绝，不绕过可见引用合同执行。

## 本地分发

```sh
# 用 Python 3.12 构建 Android；基础包无需 DevEco 或鸿蒙 HAP
python3.12 scripts/build-helper.py
node scripts/build-ios-wda.mjs
npm run pack:foundation
# 在另一个目录安装三个生成的 tarball
npm install /absolute/outputs/foundation-packages/vela-{device,wright,cli}-0.3.0.tgz

```

本地开发安装使用 `node scripts/install-android-helper.mjs SERIAL`，会校验源码与 APK 哈希并获取设备租约，避免构建失败后误装旧包。发布签名、跨机器兼容性矩阵与 macOS 公证属于单独交付门槛；本地 tarball 安装成功不代表已完成这些验收。


## App 主进程近期日志

已有会话可调用 `session.logs({seconds:10, timeoutMs:5000})`，返回 `{receipt,value}`；CLI 使用 `vela device logs -s smoke --seconds 10 --timeout 5000`，MCP 使用 `device_logs`。桌面手动现场的 App 日志面板调用同一平台驱动和会话占用。日志读取不计为 UI 动作，不启动其他 App、不清空日志、不修改隐私设置，也不回退到全局日志。

范围为 1–120 秒；整次读取预算为 100–10000 毫秒，包含进程身份及连续性检查。进程退出确认可以额外消耗清理时间；底层尚未退出时保持占用。输出最多 262144 字节和 1000 条记录，默认 65536 字节／200 条。取消或关闭中止读取并等待所属工作结束；同请求编号读取持久化回执，不再次采集。结果检查 App、来源、PID、时间、输出上限、字节及 SHA256。

Android 使用当前用户的精确主进程、启动时间和 `logcat -d`；Harmony 使用精确主进程及 Toybox 运行时长上界和 `hilog -x`；iOS 仅明确选择的模拟器，使用 WDA 活动 App、主机进程启动时间和 `simctl log show`。所需身份或时间证据不可读时拒绝采集。保守启动边界可能排除启动后的首秒记录。

`complete:false` 始终保留：日志仅覆盖所选主进程的有界近期输出，截断、未解析行及排除行分别记录，空结果不能证明事件未发生。持续 tail、崩溃后远端流恢复和 App 文件完整读写尚未完成；Demo 基础夹具验收不代表哔哩哔哩广告事件链通过。


### App data files (bounded list/read and explicit tool lifecycle)

The shared session SDK adds `session.files({operation: 'list', path: '.'})` and `session.files({operation: 'read', path: 'Library/Caches/example.bin', maxBytes: 65536})`. CLI uses `vela device files list|read --path RELATIVE_PATH`; MCP exposes `device_files` with a nested `request`. Results are non-atomic; binary reads return bounded canonical base64, byte count and SHA256. Listing completeness does not prove absence under concurrent changes.

The source adapters support a selected Android simulator with current-user `run-as`, an iOS Simulator on Apple Silicon macOS, or a local ARM64 Harmony simulator with the selected debug bundle’s official EL2 base view. All require a verified native helper asset. Android and Harmony require explicit `session.prepareFiles()` / `vela device files prepare` / `device_files_prepare`; Android stages temporary tools in the App's admitted `code_cache` and a unique adb staging file; Harmony stages tools in a shell-owned device temporary directory, explicitly reported as `temporaryScope: device-staging`. Harmony corroborates the official debug cwd, App UID, sharefs view and lower EL2 bind while retaining the sharefs descriptor's device 0 identity. `session.releaseFiles()` / `vela device files release` / `device_files_release` revoke and remove only those tools. Reads never install tools implicitly. Normal reads drain the admitted native lock; cancellation or uncertain launch revokes it before handoff. Unconfirmed preparation remains recorded and blocks cleanup/handoff for inspection. This adapter currently refuses physical Android targets.

Desktop HTTP and workbench MCP expose `session.files.prepare/release` and `vela_files_prepare/release`, confined to discover/run task phases. The manual file panel provides explicit prepare/release for Android and Harmony; cleanup remains reachable after file ownership failure and preserves unrelated recovery state. Independent npm consumers and an isolated Mac package passed actual SDK/CLI/MCP simulator lifecycle checks on all three platforms. Actual packaged Demo file panels passed binary download filename/bytes/hash checks, Android/Harmony explicit preparation and release, and lost-delivery cleanup admission. Demo/manual-work presentation fixtures do not prove real Bilibili workspace admission or advertising behavior.

The ordinary device build now produces the three native helpers with the declared Go1.27.1 compiler. Foundation packing and Mac staging require current source provenance, gate protocol 1, exact targets, executable headers and full bytes/hash; stale assets refuse rather than omit the file capability. The isolated accepted bundles do not replace canonical outputs or the installed Applications app. See `docs/foundation/APP-FILES-ACCEPTANCE-20260930.md` and its distribution-validation evidence before using an artifact as an acceptance result.

Strict TypeScript Node consumers need `@types/node`; with TypeScript 7, set `compilerOptions.types` to `["node"]`. Independent acceptance uses a separately installed compiler, `strict: true` and `skipLibCheck: false`. Public declarations import their Buffer type from `node:buffer`.

Complete public pull/push, continuous logs, endurance/fault recovery and real iOS/Harmony Bilibili workspace admission remain pending. Official Harmony sharefs refused FIFO/symlink fixture creation; native special-file reads on Harmony are not accepted by that fixture. Unconfirmed preparation remains blocked, with no general automatic recovery or power-loss acceptance. Actual Android file acceptance covers arm64 user 0; the x86_64 helper is built but has not been accepted on an x86_64 Android target.


### Explicit App directory/path mutations

`session.mutateFiles(request)` and `vela device files mkdir|remove` require a unique `mutation_[a-f0-9]{32}`, a canonical non-root relative path, explicit `parents` or `recursive`, and `timeoutMs` in 100–10000. Android/Harmony need the explicit file tool preparation above; iOS uses a durable private host gate, with no App tool staging. Active Android tools and their ancestors/aliases are protected. Effects are not atomic transactions.

`session.pendingFileMutations()` / `files pending` reads unresolved outcomes. `session.fileMutationOutcome(mutationId)` / `files outcome --mutation-id ID` also retrieves completed/refused outcomes after a lost reply, without a native call. Absence never proves that an original delayed request cannot arrive. Same-ID requests cannot change inputs and never replay a persisted mutation.

After inspecting an unknown outcome, `session.acknowledgeFileMutation(id,true)` / `files ack --mutation-id ID --accept-unknown true` requires verified revocation of the original admitted native resource. Ack retains the original intent/unknown; it does not claim success or clear unrelated recovery. Release temporary tools as needed and explicitly recover/observe before deciding on a new action.

HTTP/HostSessions and workbench MCP use `session.files.mutate/pending/outcome/ack` and `vela_files_mutate/pending/outcome/ack`. The manual desktop panel retains its request before HTTP, supports readonly result inspection after loss/remount, and requires explicit deletion and unknown-result confirmation. SDK/CLI/MCP and HTTP simulator foundation checks are separate from independent npm and Mac distribution acceptance; check the current acceptance document for the exact artifact boundary. Complete public push and the remaining full-pull desktop platform acceptance are pending.

### Complete pull and retained host artifacts

`session.pullFile({transferId, operation:'pull', path, timeoutMs})` downloads the whole file into a durable private host artifact. Supply a unique `transfer_[a-f0-9]{32}`, canonical non-root relative path and an explicit 100–600000 ms budget. Android/Harmony require explicit prepared file tools. Recovery revokes old tools: prepare them again before a new pull. The request budget includes durable lookup, receive and publication; cancellation and native drain may take longer. External callers have their own waiting deadlines.

```ts
const original = {
  transferId: 'transfer_0123456789abcdef0123456789abcdef',
  operation: 'pull' as const, path: 'Library/Caches/example.bin', timeoutMs: 120000,
};
const downloaded = await session.pullFile(original);
// Inspect this same ID after a lost response. Do not generate a replacement ID or replay.
const retained = await session.filePullOutcome(original.transferId);
// Each chunk is at most 64KiB; use nextOffset until eof and verify the whole SHA256.
const chunk = await session.readFilePullChunk(original.transferId, '0', 65536);
```

CLI modes are `files pull --transfer-id ID --path PATH --timeout MS`, `pull-outcome --transfer-id ID`, `pull-pending`, `pull-chunk --transfer-id ID --offset DECIMAL --max-bytes N`, `pull-ack --transfer-id ID --accept-unknown true` and `pull-remove --transfer-id ID`. They accept the same session/home options as the other file modes. MCP tools are `device_files_pull`, `_outcome`, `_pending`, `_chunk`, `_ack` and `_remove`; Runtime methods are `files_pull` and the corresponding suffixes. No public arbitrary host path is exposed.

Completed receipts include exact decimal size, SHA256, source identity and `changedDuringRead`; they never claim an atomic snapshot. Same ID retrieves the retained result without another native dispatch and cannot change the request. Unknown outcomes block new device work. `pendingFilePulls()` and original-ID lookup remain available for inspection. `acknowledgeFilePull(id,true)` confirms original-resource revocation while preserving uncertainty; explicitly recover afterwards. `removeFilePullArtifact(id)` deletes only the admitted host artifact and retains the original receipt. Repeating a removed completed pull does not recreate it.

HostSessions/HTTP use `session.files.pull`, `.pending`, `.outcome`, `.chunk`, `.ack`, `.remove` and `.cancel`. The last method takes the exact active `transferId`, requests cancellation of that pull and preserves the scene for inspection. Device SDK cancellation uses its existing `session.cancel()` operation. Workbench MCP uses `vela_files_pull` and the same suffixes. The authenticated `POST /api/files/pull/export` takes only `{runId,transferId}` (optional task scope), streams bounded chunks with backpressure and checks the whole artifact hash. Its bearer token belongs in the Authorization header.

The desktop full-pull panel stores the original request before HTTP, supports original-ID inspection, pending/ACK/recovery, cancellation and explicit artifact cleanup. The Mac main process uses its native save dialog and streams to a private temporary file, verifies disk size/SHA256 and publishes exclusively to the selected new filename. Existing files are refused; overwriting is not implemented. File-creation failure removes the owned empty temporary directory. Current simulator SDK/CLI/MCP, independently installed npm, HTTP and actual Mac window evidence have distinct scopes documented in `docs/foundation/APP-FILES-ACCEPTANCE-20260930.md`; they do not establish Bilibili business acceptance or completion of every desktop platform journey.
