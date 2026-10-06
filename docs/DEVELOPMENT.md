# Vela 开发与验证

## 环境

- Node.js 22.18 或更高版本（用于直接加载 `vela.config.ts` 与 `*.vela.ts`）；
- Go（构建 `network/`）；
- Android SDK、JDK、Python 3；
- Xcode、XcodeGen 和可用开发团队（iOS 真机 WDA/Demo）；
- DevEco Studio 与 HarmonyOS SDK。
- FFmpeg/ffprobe，FFmpeg 需支持 libx264（iOS/Harmony 媒体编码和验收）。

HarmonyOS 设备操作统一使用：

```text
/Applications/DevEco-Studio.app/Contents/sdk/default/openharmony/toolchains/hdc
```

不要使用用户目录下其他 Huawei/OpenHarmony SDK 的 HDC。

## 构建顺序

Workspace 的领域包按依赖方向构建：

```sh
npm run build:device
npm run build:wright
npm run build:profile-bilibili
```

完整检查：

```sh
npm ci
npm run check
npm test
npm run test:network
npm run test:native-staging
npm run build
npm run package:mac
npm run test:desktop-package
npm run benchmark:locator
npm run benchmark:device -- --target android=DEVICE --target ios=DEVICE --target harmony=DEVICE --app-id APP_ID --rounds 10 --output report.json
```

`npm test` 只保留当前关键合同测试；vendored WDA 和上游依赖测试不计入 Vela 第一方数量。新增测试应覆盖跨层合同、失败语义或真实回归，不复制实现细节。

设备 benchmark 必须固定 host、Vela build identity、App 安装身份、设备/OS、采集选项和 warm-up 规则。各平台分别报告 cold start、hot observation p50/p95 和 cleanup；它不是模型任务成功率，也不能与不同硬件或不同 App build 的数字直接比较。

## CLI 与 MCP 验收

```sh
node dist/cli.js profiles --home /tmp/vela-acceptance
node dist/cli.js doctor --home /tmp/vela-acceptance
```

MCP 启动后应列出 19 个工具，并至少验证：

- `vela_profiles` 只返回已安装的业务 Profile；Wright Core 不作为 Profile 返回；
- `vela_test` 通过同一 runner、Service 和 Device 执行 `.vela.ts`；
- `vela_inspect` 生成不含临时 `elementId` 的稳定 Locator 代码；
- `vela_plan` 可冻结显式用例；
- `vela_explore` 只接受配置了模型的项目；
- `vela_freeze` 拒绝空、失败或未清理的探索；
- `vela_run` 使用同一 Service 与 Wright 执行引擎；
- `vela_state` 返回 run/suite/exploration 活动 ID，`vela_cancel` 停止后续派发并等待原生清理；
- 代码 fixture 清理失败时报告 `codeCleanup: failed`，不得因设备已释放而重试。

离线探索验收可注入脚本模型，验证动作 Guard 与 Freeze 合同，不需要外部模型凭据。本地 HTTP Responses 测试覆盖真实 SDK 序列化、图像输入和复核格式；它不证明模型识别正确。配置模型后的在线推理应作为单独证据报告。

资源恢复验收使用独立测试工作空间和锁目录，实际启动子进程并 SIGKILL，再通过新 Service 读取持久记录和调用 cleanup。覆盖清理完成后的释放、活动原生资源继续阻止、未知端口分配、映射被替换、落盘失败重试及跨工作空间拒绝。ADB/设备设置由受控 transport 模拟；这些结果不等于三端真机故障恢复验收。Android 冷恢复不能仅凭 owner 退出、Helper 空闲或代理关闭就释放仍有 Driver 资源的租约：这些证据不覆盖所有 ADB 工作；清理无法完整确认时继续保留占用。

## 三端 Demo

Android、iOS、HarmonyOS Demo 都使用 `dev.vela.demo`，界面和能力一致：文本输入与实时回显、提交与结果回读、点击计数、12 行滚动列表。

当前三端统一验收包含输入提交、文本替换与清空、按键/键盘/前台读取、Locator 裁图、计数器、末项滚动定位、80 行嵌套双列列表、横向往返、拖动、幂等勾选、后台恢复及原生确认弹窗；Android/iOS 另外验收双指缩放，Harmony 验收键盘收起；取消验收需让三个目标都到达观察断言屏障，再取消 suite，检查 fixture 与设备清理后重跑。三个 Demo 均提供显式代理输入、HTTP 请求与 UI 回读。录像应解码检查媒体帧和时间戳，不能只检查文件存在。

稳定语义标识：

- `vela-title`
- `vela-subtitle`
- `vela-input`
- `vela-echo`
- `vela-submit`
- `vela-submitted`
- `vela-counter`
- `vela-list`
- `vela-row-0` 至 `vela-row-11`

构建：

```sh
npm run build:demo:android
npm run build:demo:ios -- --simulator --device SIMULATOR_UDID --install
npm run build:demo:harmony
```

Android Helper：

```sh
npm run build:helper
node scripts/install-android-helper.mjs DEVICE_SERIAL
```

iOS 真机需开启 Developer Mode 与 Enable UI Automation，并保持设备解锁、屏幕点亮。WDA 与 Demo 使用本机签名。HarmonyOS 真机 HAP 使用本机调试签名。

## 验证顺序

1. TypeScript、Web 和三个 workspace package 静态检查。
2. Wright、Store、Profile 第一方 Node 合同测试。
3. Network Core 与 Bilibili Protocol Profile Go 测试。
4. 原生资源 staging 与 Mac Desktop 打包验收。
5. Desktop 浏览器检查智能探索、Freeze、计划、执行和报告界面，并检查控制台。
6. 在 Android、iOS、HarmonyOS 三台设备上安装同一 Demo，运行同一冻结计划并保存 evidence。
7. 在三端真实业务包上运行各平台适用的 Bilibili 计划。
8. 检查最终 diff、包身份、工作区状态与 `git diff --check`。

每个阶段单独报告。编译、安装、界面打开、动作派发和业务通过是不同证据。

## 发布前结构检查

```sh
rg -n -i 'bilibili|event_ack|ad_cb' packages/wright
npm run check
npm test
npm run test:network
git diff --check
```

第一条应无结果。最终 diff 也不能新增旧 Vela 合同、迁移器或第二运行时。

## 公开发布门槛

ARTEMIS 与 WebDriverAgent 的固定来源、许可证、哈希和 Vela 改动说明已纳入
仓库与 staging 校验。Android collector revision 27 替换了 socket 传输，但
`TreeService` 和文本归一化仍保留历史演化代码；需继续逐段核实来源或取得所有者
授权，不能据此宣称当前源码已满足公开分发条件。导出源码快照只能隔离旧 Git
历史，不能自动解决保留代码的来源。公开二进制还需发行签名；开发 keystore 和
模拟器验收不证明公开发行已完成。


## 当前底座验收入口

```sh
vela device capabilities --device DEVICE_ID
vela device apps --device DEVICE_ID
vela device execute --file operation.json
vela report REPORT_ID --trace
vela report REPORT_ID --output ./new-evidence-directory
vela verify-report ./new-evidence-directory
vela evaluate --file vela-results/report.json --expectations benchmark.json
npm run generate:report-schema
```

模型配置的 provider 为 `openai`、`anthropic` 或 `gemini`。baseUrl 分别是 `/v1` Responses/Messages 根地址，或 Gemini `/v1beta` 根地址；各自明确设置 `apiKeyEnv`，不会从其它工具读取账号。默认 `model` 可被 `modelRoles.planner/actor/reviewer` 的完整配置覆盖；服务不自动重试供应商请求。OpenAI `reasoningEffort` 不翻译为其它供应商思考参数。

iOS 原生产物的构建清单需声明 `authenticated-loopback-mjpeg`，模拟器和真机产物分别重建；不能用旧原生包配合新的流认证合同。模拟器 shutdown 回执丢失时，`vela cleanup` 只有在宿主资源已确认关闭、保存的 XCTest 启动参数/令牌/端口吻合、且完整 launchctl 清单证明该 runner 未运行时才释放租约。读取失败或 runner 仍在时继续保留设备占用，真机不使用这项模拟器证明。

对明确连接的 iOS 模拟器执行 `npm run test:ios-frames -- --device SIMULATOR_UDID --app-id dev.vela.demo --output evidence.json`，可重复核验缺失/错误令牌、分段请求头、连续新帧以及关闭后的进程记录。该验收只操作显式选中的模拟器，失败保留工作空间和结果，不清除未解决的资源归属。

系统操作示例：`{"operation":"logs.read","deviceId":"emulator-5560","appId":"dev.vela.demo","options":{"seconds":5}}`。可用性必须查看 operation catalog；不要从平台名称推断所有能力可用。

本轮实施与三端证据保存在 `output/implementation-20261004/`；该目录是本地验收输出，不是公开发行内容。上游对比固定版本见 `output/competitive-review-20261004/`。`android-helper/PROVENANCE.md` 的来源与发行决策仍需单独解决。

## 当前三端完整验收（2026-10-05）

安装当前三端 `dev.vela.demo` 后，用一个命令执行整条产品链：

```sh
npm run test:device -- \
  --target android=emulator-5560 \
  --target ios=C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4 \
  --target harmony=127.0.0.1:5555 \
  --hdc-path /Applications/DevEco-Studio.app/Contents/sdk/default/openharmony/toolchains/hdc
```

入口为 `scripts/test-device-acceptance.mjs`。它只操作显式选择的三个模拟器，不安装 App、不替换目标；每轮创建独立工作空间，失败证据保留。CLI 与 MCP 连接同一个 Service，核心链不使用旁路 runner。

上一基线 `e44abe7` 的通过证据：`output/scoped-scroll-20261005/acceptance/run-g4ptdn/acceptance.json`。该 18 项结果只证明当时的基线，当前扩展功能验收见本节末尾。

| 验收链路 | 实际结果 |
| --- | --- |
| 三端共同功能 | 18/18 通过，无测试重试：输入提交、替换/清空、计数、列表末项、嵌套双列、原生弹窗 |
| 回收/懒加载列表 | 每列 80 项；Android ListView、iOS LazyVStack、Harmony List/LazyForEach；滚动目标列、反向滚动，另一列位置不变 |
| 原生弹窗拦截 | 三端均在派发前拒绝底层页面点击，无新增 native action intent 或 unknown action |
| CLI/MCP/报告 | 19 个 MCP 工具；CLI 收集、MCP 执行/读取、CLI 导出并核验三个平台报告；事件串联观察、动作与断言 |
| 三端取消 | 三端均到达观察屏障后通过 MCP 取消；用户 teardown 留下回执，原生清理完成，无待恢复资源 |
| 取消后复用 | 三端重新运行计数器用例，3/3 通过 |
| 回放合同 | 六个脚本模型场景通过：录制、零模型严格回放、开始状态变化、环境变化、无内容证明时重新执行、无内容证明时拒绝严格回放 |

该基线的第一方合同测试、TypeScript/Web、Go 网络测试、三端 Demo 构建、原生 staging 与许可证清单检查通过。Worker 的错误码和定位诊断进入时间线；捕获异常不会从最终 verdict 中抹去失败。离线报告的导出与哈希校验已完成，浏览器安全策略拒绝打开本地 `file://`，本轮未完成浏览器视觉检查。

App 身份不再以版本号冒充内容证明：Android 校验全部安装 APK/split APK；iOS 模拟器覆盖完整 bundle，包括 debug dylib、framework 和资源。模拟器实际运行验证了这些身份读取；split APK 集的变更与拒绝语义由受控传输回归验证，尚未安装真实 split App 做设备验收。Harmony 本机读取安装 HAP 被系统拒绝，iOS 真机也没有当前内容证明；两者严格回放明确不可用，正常 UI 测试不受影响。

此前原生截图与语义证据保留在 `output/native-observation-20261005/`，其延迟数据对应当时的 Demo 构建，不与本轮 80 行列表场景混作同一基线。真机目前离线；真实模型任务成功率、复杂业务 App、Android 高频流、Harmony 常驻观察和公开分发来源审核仍需独立完成。三端显式网络与媒体扩展见 2026-10-06 记录。

测试预算：Project 保存默认 `caseTimeoutMs`（600000）和 `caseMaxActions`（40）；authoring 的顶层 `caseTimeoutMs` 可以覆盖用例时限。`suiteTimeoutMs` 可选且默认不设置。RunSpec 只保存解析后的当前合同，不保留旧的 `timeoutMs` / `maxActions` 字段。`allocationTimeoutMs`、`setupTimeoutMs`、`cleanupTimeoutMs` 分别限制设备获取、原生准备和清理等待；用户 fixture 的 `teardownTimeoutMs` 独立计算。Service、CLI 和 MCP 使用同名字段。每个 case 与每次重试都会重置时间和动作预算；显式 suite 超时停止剩余 case，但不释放仍在执行的原生工作。

### 当前功能扩展的使用合同

`expect(value)` 支持值比较、对象/属性匹配、同步 Zod Schema、集合、字符串和数值检查；`expect.soft` 继续运行但保留失败，`expect.poll` 使用有界只读回调。所有 matcher 都应 await，结果通过 Worker IPC 进入统一报告。不要在 poll 内调用 tap、fill、Agent 动作或有副作用的 `device.execute`。

`Locator` 新增 `clear`、`inputValue`、`isVisible/isEnabled/isChecked/isFocused/isSelected`、`exists`、`boundingBox`、`all`、`allTextContents`、`screenshot`、`dragTo` 与 `pinch`。集合读取只返回当前观察中的匹配项；未知状态会明确报错，部分树不证明不存在或精确总数。`scrollIntoViewIfNeeded` 支持四个方向，在多滚动容器页面用 scoped Locator 或 `container` 指定归属。Harmony 官方 UiTest CLI 未提供 pinch；iOS 通用 Back 也不伪装成原生能力。

`test.skip(title, reason)` 和 `test.only(title, body)` 是收集期选择；CI 设置 `forbidOnly:true`。CLI list 显示选择标记，跳过项进入各 reporter 的 skipped 统计，不算 passed。

Android split 安装通过公共操作提交：`{"operation":"apps.install","deviceId":"DEVICE_ID","path":"base.apk","splits":["split_config.arm64_v8a.apk"]}`。文件集合在派发前验证；不同平台安装产物不能混用。`apps.foreground` 返回当前原生 App 身份。系统和手势的可用性、输入 schema 与条件都通过 `vela device capabilities` 读取。

`npm run test:packages` 将四个 workspace 包打成临时 tarball，在仓库外安装并检验公开导入和 CLI 收集；不发布。安装遵循 npm registry/cache 配置。当前机器全局 registry 是 HTTP 地址而缓存是 HTTPS，验收使用临时环境变量 `npm_config_registry=https://mirrors.cloud.tencent.com/npm/ npm_config_offline=true`，没有修改全局 npm 配置。这证明独立消费合同，不证明无缓存新机器的联网安装。

### 前一轮结果（2026-10-05）

固定对照范围与上游 SHA 见 PRODUCT.md；原始下载清单与读取失败记录保留于 `output/functional-audit-20261005/source-manifest.json`，不是只对照 README。未下载成功的文件不算已审查。

完整设备证据：`output/functional-audit-20261005/acceptance/run-32cwvW/acceptance.json`。

| 本轮验收 | 结果 |
| --- | --- |
| 三端 UI/系统/Locator | 30/30；无测试重试，包含横向往返、拖动、按键/前台读取、元素裁图、Android/iOS 双指缩放、鸿蒙键盘显示和收起 |
| 三端 MCP 增量快照 | 部分树和混合原生身份正确重建，重建后的当次 elementId 可执行受保护动作；不知道身份的节点不做身份猜测 |
| CLI/MCP/报告 | 19 个工具；收集、执行、读取、三个平台报告导出和完整性校验通过 |
| 原生弹窗与取消 | 三端均拒绝遮挡目标；三端到达屏障后取消、清理，再次复用 3/3 通过，无 pendingCleanup/pendingRecovery |
| 原生资源 | Helper 29、更新后的 WDA 和三个 Demo 构建/安装；staging 243 文件，重复 staging 内容一致 |
| 独立消费 | 四个临时 tarball 在仓库外安装，公开导入与 CLI list 通过；非公开发布 |

验收遇到的过冲、窄边滚动区域、键盘焦点、鸿蒙窗口总数语义和匿名/重复原生 ID 问题都保留失败证据并修复；最终成功运行没有通过放宽断言或测试重试抹去问题。鸿蒙窗口解析核对了 OpenHarmony `SceneSessionManager::GetAllSessionDumpInfo`：总数包括未打印的 null/无效会话，完整性根据表头、每行格式、唯一窗口 ID 与结束标志校验。

设备验收之后仅补充通用值比较的属性/同步 Schema/无穷值语义及不支持录像时不遗留资源的合同回归；没有再修改三端 Driver、设备验收用例或增量算法。最终源码与设备验收 runtime 身份分别记录，后续通用断言更改以 Worker 合同回归验证。TypeScript/Web、Go 网络测试、许可证标识/固定源哈希检查和最终 diff 检查通过，具体日志在同一目录；这些不替代真机、真实模型、无缓存新机器或公开来源授权验证。

### 网络与媒体扩展验收（2026-10-06）

入口复用上述现有 Service/Wright 引擎；只顺序调度三个验收脚本，无额外 runner：

```sh
npm run test:platforms -- \
  --target android=emulator-5560 \
  --target ios=C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4 \
  --target harmony=127.0.0.1:5555 \
  --hdc-path /Applications/DevEco-Studio.app/Contents/sdk/default/openharmony/toolchains/hdc \
  --long
```

三端 Demo、Helper 与 WDA 必须先安装好。每个入口创建独立 evidence/workspace，失败保留；`--long` 增加 Android 超过单段时限的验收。可分别用 `test:device`、`test:network-device`、`test:media` 执行。不会自动配置业务 App 的代理、证书信任或凭据。网络断言按真实流量校验，不把 listener/readiness 当成请求成功。

| 已执行验收 | 实际结果与本地证据 |
| --- | --- |
| UI/CLI/MCP/定位/取消 | 36/36，14 个收集用例、19 个 MCP 工具，三个报告导出/核验；三端 delta 重建、弹窗 Guard、同时取消和再次复用 3/3；`output/product-parity-20261005/acceptance/run-RjipCq/acceptance.json` |
| UI 与真实协议 | 3/3 并行通过；原生 Demo 使用真实代理/受管 tunnel，请求命中 Mock，UI 回读、response JSON Pointer、请求数=1 一起通过；`output/product-parity-20261005/network/run-y9jjeV/network.json` |
| 媒体/时间窗共存/长录 | 7/7；两次 case 与 agent.watch 共用原生源，Android 190 秒用例产生第二段，三端取消后无待清理/恢复资源；`output/product-parity-20261005/media/run-ztYmzh/suite.json` 和 `media.json` |
| 修复后的媒体复验 | 6/6，真实解码、共存与三端取消清理通过；`output/product-parity-20261005/media-final/run-9zEiop/suite.json` 和 `cancelled.json`；未重复 190 秒分段用例 |
| 真实解码 | iOS 230 帧/24 秒/1206×2622，Harmony 19 帧/58.44 秒/1320×2856；Android 两段分别 284 帧/189.54 秒与 3 帧/30.57 秒，1080×2400；ffprobe 实际解码并核对非空帧/尺寸/时长 |

Android 命令段上限为 180 秒，但模拟器原生 PTS 与墙钟时长有差异，不能宣称播放段长精确 180 秒。Harmony 的低频采样不足以验证短暂 UI 状态或动画；frame journal 明确记录时间与末帧保持。三端没有音频。`agent.watch` 的本轮 insight 是帧数量合同 fixture，不能当作真实 AI 理解质量证据。

最终审查修复停止阶段吞掉帧写入失败、缺失 ADB 被误记为启动结果未知；新增故障回归确认 partial 和可关闭状态。Node 关键合同 131/131、TS/Web、Go 网络、243 文件 staging、独立四包消费和 diff 检查通过，日志统一保留在 `output/product-parity-20261005/`。设备证据有各自 runtime/source 身份；不能与修改后静态检查混作同一运行。当前无在线真机或模型凭据，未做真实模型成功率或真机验收；隔离包消费使用现有 npm 缓存，不是全新无缓存机器安装。公开来源审核仍按 PROVENANCE 单独判断。

### 完整观察、视觉回归与最终复验（2026-10-06）

本轮在同一 Wright/Service 链路补齐正则 Locator、attached/visible/hidden/detached 等待、selected/editable 断言、按需完整原生树、冻结 PNG 基线比较、独立 insight 定位与整块目标区域校验，以及 Android 前台剪贴板和权限原生回读。基线属于 `config.inputs` 与冻结 SourceBundle；Worker 和宿主分别核对身份，baseline/actual/diff 进入同一证据时间线及导出完整性校验。

`test:platforms` 现在顺序执行 UI、verification、network、media 四阶段。新增 `test:verification-device` 可以单独执行完整树、截图、视觉 Guard 与系统回读，但仍复用现有引擎。所有目标必须明确指定；测试不更换设备，也不通过整个测试重试处理失败。

最终总入口：`output/product-parity-20261005/platforms-final-complete/run-U5VL8y/platforms.json`，四阶段均为 passed。UI 和 verification 记录的 runtime buildId 为 `238bd0b79aafcad53f08048ce140b3b69af363e62ca32f58cfb081b79718d34d`，验收后再次读取相同；四阶段运行期间未重建或替换共享 dist。原生产物另按安装记录、manifest 和 staging 校验，不能仅凭该 buildId 推断所有原生构建身份。

| 最终实际验收 | 结果与证据（相对上述总入口目录） |
| --- | --- |
| UI、CLI、MCP 与设备生命周期 | 36/36，无测试重试；14 个代码用例收集、19 个 MCP 工具、三端报告导出/核验、delta 重建、弹窗 Guard、同时取消和复用 3/3；`ui/run-LgzvDo/acceptance.json` |
| CLI 与运行时完整原生范围 | Android 60、iOS 44、Harmony 76 个节点，均有完整性回执；各平台只证明当次原生可访问范围，不证明未加载列表或不可访问内容 |
| 正则、数量、否定筛选、弹窗消失、冻结截图、视觉动作、系统回读 | 12/12；Android/iOS 剪贴板精确回读并恢复原 App，Android 权限写后回读并恢复原值；`verification/run-Yv7rOw/suite.json` |
| 故意制造的差异与无效视觉目标 | 九项均按预期结束：截图 failed 3、歧义/过期目标 inconclusive 6；视觉拒绝无 native tap_point intent，代码与原生清理 complete，baseline/actual/diff 导出和 hash 核验通过；`verification/run-Yv7rOw/changed.json` |
| 截图环境恢复 | 仅对选定 Android 模拟器临时关闭 show_touches/pointer_location，结束后恢复原值 1/1，settingsRestored=true；不修改像素、不提高容差或扩张遮罩；`verification/run-Yv7rOw/verification.json` |
| UI 与真实 HTTP 协议 | 3/3；真实代理、受管 tunnel、Mock 命中、字段/次数与 UI 回读同时成立；`network/run-IfJRvP/network.json` |
| 录像、时间窗共存与取消 | 6/6，ffprobe 实际解码；Android 183 帧/11.6664 秒/1080×2400，iOS 241 帧/25.32 秒/1206×2622，Harmony 19 帧/57.04 秒/1320×2856；三端同时取消后原生和代码清理 complete，无 pendingCleanup/pendingRecovery；`media/run-0Jh2fD/media.json`、`suite.json`、`cancelled.json` |

本次未重复 Android 190 秒续段：该能力在上一节的独立长录运行中已通过，当前媒体运行不冒充同一次长录证据。保留他人 ADB forward `emulator-5560 tcp:19877 tcp:19820`；全部验收后读取仍存在。

验收过程中发现并修复的合同问题保留原始失败：

- 空字符串断言不应经过 Locator 的非空身份序列化，`toHaveValue('')` / `toHaveText('')` 已恢复，真实 Worker 验证；失败原件为 `output/product-parity-20261005/ui-final/run-xbIVss/`。
- 最后一次原生复核的 `TARGET_CHANGED + dispatched:false` 不应绕过语义动作的 auto-wait：点击、输入、长按、双击使用原 Locator 和原剩余预算重新定位，所有拒绝留事件；已完成/unknown/传输失败不重放。此前失败为 `platforms-final/run-aU2Ewa/verification/run-CmcrLe/`，相对 `output/product-parity-20261005/`。当时未记录具体变化字段，不能猜测动画或缓存原因；新增诊断保留身份、状态、祖先与几何结果，不含控件文本。
- Helper 在截图上下文校验阶段返回已结束的 `SCREENSHOT_CONTEXT_UNAVAILABLE` 读取，宿主此前直接终止。现只将身份匹配、指定上下文阶段的明确窗口暂不可用错误映射为有界 observation-unavailable；超时、传输失败、受保护画面、错误阶段与身份不符不进入重读。失败原件为 `platforms-acceptance/run-iGnea5/ui/run-0G1Exk/`。动作不随读取重新派发。
- 截图采集与像素比较均计入原预算；迟到匹配不通过，零预算只读一帧。原生丢弃的 UI 变化画面保留 unavailable 样本；最终 actual/diff 绑定实际比较的那一帧。Worker 正常完成后的宿主操作失败保留，但不误报 codeCleanup unknown。

最终实际源码审查覆盖 native 完整性生产/正规化/否定证明、SourceBundle/IPC/基线身份、视觉区域的两次校验、原生拒绝与 unknown 的派发边界、预算、剪贴板 pending/服务实例/forward 归属、权限回读、清理和报告 hash。上述发现已修复并复验；没有增加旧版合同或兼容分支。

最新 Node 合同 141/141（含 TS 与全部包编译）：`contracts-final-4.log`；最终四包在仓库外安装、公开导入与 CLI 收集通过：`packages-final-complete.log`。两者位于 `output/product-parity-20261005/`。Web TypeScript/Vite、Go、243 文件 staging、三端树 conformance、许可证标识/固定源 hash 与 schema 检查也通过；这些检查早于最后的 TS 读取错误分类修复，该修复由最新 141 合同和上述完整设备运行验证。四包消费使用既有缓存及临时 HTTPS registry/offline 环境变量，不证明无缓存新机器联网安装，也不是公开发布。

本节验收连接的是三个模拟器；当时 iOS 真机显示 unavailable，Android/Harmony 未枚举到在线真机。本轮 grounding/watch 使用明确标记的 scripted fixture，验证原生执行合同，不证明真实模型定位或长任务成功率。Android/Harmony 时间窗仍是截图采样，Harmony 保留低频限制，三端无音频；缺少强安装内容身份的平台不能严格跨运行回放。报告导出和 hash 已核验，自动审批拒绝打开本地 file:// 报告，浏览器视觉检查未完成。真实业务包/模型/真机、同条件吞吐对照、干净环境分发和 Helper 来源发布授权仍按 PRODUCT.md 单独记录，不与本轮通过的功能验收混为一项。

### 三真机入口与环境（2026-10-06）

同一四阶段入口支持 `--kind physical`；未指定时为 `simulator`。必须提供三个平台的确切 ID，inventory 同时核对平台、设备类型和在线状态，不会用其他在线设备替代。iOS 真机连接主机 LAN 代理，必须提供本机非 loopback IPv4；Android/Harmony 使用各自受管 reverse tunnel。

```sh
node scripts/test-platforms.mjs --kind physical \
  --target android=ANDROID_ID \
  --target ios=IOS_ID \
  --target harmony=HARMONY_ID \
  --ios-proxy-host=HOST_LAN_IPV4 \
  --hdc-path /Applications/DevEco-Studio.app/Contents/sdk/default/openharmony/toolchains/hdc \
  --output output/physical-acceptance --long
```

先准备三端 `dev.vela.demo`、对应当前宿主版本的 Android Helper 与已签名 WDA。iOS Demo 声明局域网用途；真机网络脚本经 CoreDevice 将短期随机代理凭据写入 Demo 私有缓存，App 启动时读取后删除。请求认证头不会通过 UI 输入，代理在捕获前验证并移除认证头；结束后核对缓存删除、证据中无凭据和资源清理。既有配置不被覆盖。该流程只属于开发 Demo，业务 App 的接入和证书信任仍须明确配置。

verification 按设备操作目录执行剪贴板用例；iOS 真机/Harmony 的未支持能力单独记录，并验证明确拒绝，不能算作成功读写。截图基线仍冻结，Android 触摸显示设置、剪贴板和权限测试保留原值并在结束后回读恢复。

本轮原生动作与宿主合同修复：

- Helper 34 的语义滚动绑定当前原生容器，并用同一次连续手势缓慢释放，避免列表惯性过冲；普通 swipe 保留原有语义。原生 checkable 控件只调用一次 ACTION_CLICK。
- Helper 的读取与动作回执严格核对 protocol、requestId 和 collectorRevision。只有明确的 `TARGET_CHANGED + dispatched:false` 可以在原预算内重新定位；unknown、已完成动作和传输失败不重放。
- `set_checked` 只以动作后且预算内的原生状态作判定，不用动作前状态或迟到读数。Android 已确认的界面移动与截图/树不一致进入有界只读观察；其他失败保留原分类。
- MCP 的点击完成与随后观察失败分别记录。增量验收核对只有一次 intent/completed，再按 `requiresObservation` 补读当前状态并保存原回执；不能要求动作后的首帧必然可用。
- Android 剪贴板先确认显式允许的 Helper 前台，再执行原生操作；等待原生静止并恢复原 App。CLI/MCP attached 请求使用一次 Node HTTP 请求，移除 fetch 独立的五分钟响应头限制，执行预算与取消仍由 Service 管理。
- iOS 在 runner 退出、传输/响应读取失败和响应解析失败时保留 WDA diagnostics。父审查撤掉仅凭 Helper 空闲就认证整个 Android 崩溃 Driver 已清理的路径；代理或网络完成仍不能释放未确认的 Driver 租约。

### 三真机验收结果（2026-10-06）

本轮同时选择 vivo V2183A / Android 16、iPhone 12 / iOS 26.1、ALN-AL80 / HarmonyOS 6.1.1.120，使用统一 `dev.vela.demo`。证据根为 `output/physical-acceptance-20261006/`。

主 UI 完成 36/36 后，Android 在等待其他平台结束时自动锁屏，原总入口 `platforms-delivery/run-gYEuaE/platforms.json` 仍保留 failed。用户解锁后只续跑剩余环节；`continued-delivery/run-2ACoDw/platforms.json` 的四阶段通过，其 resumeOf 指向原失败入口，UI 文件标记 continuedPhasesOnly，不冒充一次完整入口通过。

| 验收范围 | 实际结果与证据（相对证据根） |
| --- | --- |
| 三端 UI、系统动作、Locator、CLI/MCP 与报告 | 36/36，无测试重试；14 个代码用例收集、19 个 MCP 工具、三端报告导出和完整性核验；`platforms-delivery/run-gYEuaE/ui/run-7oppS4/suite.json` 与 `acceptance.json` 中相应 phase |
| 增量快照、原生弹窗、取消与复用 | 三端 delta 重建后当次 elementId 可用，只有一次点击 intent/completed；Android 实际验证 requiresObservation 补读；三端弹窗前拒绝、同时取消与复用 3/3 通过；`continued-delivery/run-2ACoDw/ui/run-Kgxdle/acceptance.json` |
| 完整范围、正则/数量/筛选、像素基线、视觉 Guard 与系统回读 | 11/11；Android 剪贴板及原 App 恢复、权限原值恢复通过；三端完整原生范围通过；`continued-delivery/run-2ACoDw/verification/run-ULg7Qb/suite.json` |
| 预期失败与未支持能力 | 像素差异 failed 3、视觉歧义/过期拒绝 inconclusive 6、iOS 真机/Harmony 剪贴板拒绝 inconclusive 2；均按预期留证与完整清理，负向报告导出/hash 核验通过；同 verification 目录的 `changed.json` 与 `verification.json` |
| HTTP 协议与 UI | 三真机 3/3；真实 Mock 命中、响应字段、请求数=1 和 UI 回读通过；iOS 一次性缓存凭据已删除且未进入证据；`continued-delivery/run-2ACoDw/network/run-uFuFWs/network.json` 与 `proxy-cleanup.json` |
| 媒体、时间窗共存、长录与取消 | 7/7；两轮共存及 Android 190 秒用例通过，三端同时取消后代码/原生 cleanup complete；`continued-delivery/run-2ACoDw/media/run-htplCU/suite.json`、`media.json`、`cancelled.json` |
| 真实视频解码 | iOS 328 帧/33.64 秒/1170×2532，Harmony 23 帧/93.68 秒/1260×2720；Android 两段 299 帧/182.38 秒与 26 帧/32.94 秒，1080×2400；ffprobe 实际解码，原生 PTS 不冒充精确墙钟段长 |
| 资源和环境恢复 | 五个最终工作空间的 session 资源已清空、原生进程记录 closed，三台设备的机器租约均不存在；Android reverse 与 Harmony fport 清空，原外部 forward `emulator-5560 tcp:19877 tcp:19820` 保留；触摸显示恢复 0/0，原 stay_on_while_plugged_in=15 未改 |

最终运行时在主 UI 前与续跑结束后均为 `7dad75633542ccd5dd99e19eea9325da8e11c4ea6c109107300fa79e8439b073`，见 `runtime-delivery.json` / `runtime-delivery-after.json`；运行期间未构建或替换共享产物。Helper 34 APK SHA-256 为 `2509f1c5b1196a9207cbe64bd5017221295c08a999ff436f2902c3264c5a13c4`；真机 WDA manifest SHA-256 为 `d269e0b4c7472f5b8144e9de3ef963af714448e7e1e3804719a54a9b679d1fc0`。运行时 hash 与原生产物/安装身份分别核验，不能互相替代。

父审查覆盖最终 native/Device/Wright、CLI/MCP、Demo 认证、验收脚本和清理合同；发现的过宽冷恢复认证已撤掉，点击后观察的验收误判已修复并在 Android 真机实际覆盖。最新 Node 合同 141/141（含 TS/全部包编译，未增加测试数量），日志为 `contracts-delivery.log`；Go 网络合同通过见 `network-contracts-final.log`。全部修改的 MJS 语法、报告 artifact 大小/sha256 和最终 diff 检查通过，原始失败及续跑证据保留。

grounding/watch 使用显式 scripted fixture，不证明真实模型准确率。当前结论覆盖这三台真机的统一 Demo；真实业务包、真实模型成功率/误判率、长期稳定性、高频采集、干净机器接入及公开来源授权仍未由本轮验证。Harmony 保留低频采样、三端无音频，iOS 真机/Harmony 缺少强安装内容身份时严格回放仍不可用。
