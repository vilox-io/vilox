# Vela 开发与验证

## 环境

- Node.js 22.18 或更高版本（用于直接加载 `vela.config.ts` 与 `*.vela.ts`）；
- Go（构建 `network/`）；
- Android SDK、JDK、Python 3；
- Xcode、XcodeGen 和可用开发团队（iOS 真机 WDA/Demo）；
- DevEco Studio 与 HarmonyOS SDK。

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

资源恢复验收使用独立测试工作空间和锁目录，实际启动子进程并 SIGKILL，再通过新 Service 读取持久记录和调用 cleanup。覆盖清理完成后的释放、活动原生资源继续阻止、未知端口分配、映射被替换、落盘失败重试及跨工作空间拒绝。ADB/设备设置由受控 transport 模拟；这些结果不等于三端真机故障恢复验收。

## 三端 Demo

Android、iOS、HarmonyOS Demo 都使用 `dev.vela.demo`，界面和能力一致：文本输入与实时回显、提交与结果回读、点击计数、12 行滚动列表。

当前三端统一验收包含输入提交、文本替换与清空、计数器、末项滚动定位、80 行嵌套双列列表及原生确认弹窗；取消验收需让三个目标都到达观察断言屏障，再取消 suite，检查 fixture 与设备清理后重跑。录像应检查媒体帧和时间戳，不能只检查文件存在。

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
npm run build:demo:ios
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

本轮完整通过的证据：`output/scoped-scroll-20261005/acceptance/run-g4ptdn/acceptance.json`。

| 验收链路 | 实际结果 |
| --- | --- |
| 三端共同功能 | 18/18 通过，无测试重试：输入提交、替换/清空、计数、列表末项、嵌套双列、原生弹窗 |
| 回收/懒加载列表 | 每列 80 项；Android ListView、iOS LazyVStack、Harmony List/LazyForEach；滚动目标列、反向滚动，另一列位置不变 |
| 原生弹窗拦截 | 三端均在派发前拒绝底层页面点击，无新增 native action intent 或 unknown action |
| CLI/MCP/报告 | 19 个 MCP 工具；CLI 收集、MCP 执行/读取、CLI 导出并核验三个平台报告；事件串联观察、动作与断言 |
| 三端取消 | 三端均到达观察屏障后通过 MCP 取消；用户 teardown 留下回执，原生清理完成，无待恢复资源 |
| 取消后复用 | 三端重新运行计数器用例，3/3 通过 |
| 回放合同 | 六个脚本模型场景通过：录制、零模型严格回放、开始状态变化、环境变化、无内容证明时重新执行、无内容证明时拒绝严格回放 |

当前第一方合同测试、TypeScript/Web、Go 网络测试、三端 Demo 构建、原生 staging 与许可证清单检查通过。Worker 的错误码和定位诊断进入时间线；捕获异常不会从最终 verdict 中抹去失败。离线报告的导出与哈希校验已完成，浏览器安全策略拒绝打开本地 `file://`，本轮未完成浏览器视觉检查。

App 身份不再以版本号冒充内容证明：Android 校验全部安装 APK/split APK；iOS 模拟器覆盖完整 bundle，包括 debug dylib、framework 和资源。模拟器实际运行验证了这些身份读取；split APK 集的变更与拒绝语义由受控传输回归验证，尚未安装真实 split App 做设备验收。Harmony 本机读取安装 HAP 被系统拒绝，iOS 真机也没有当前内容证明；两者严格回放明确不可用，正常 UI 测试不受影响。

此前原生截图与语义证据保留在 `output/native-observation-20261005/`，其延迟数据对应当时的 Demo 构建，不与本轮 80 行列表场景混作同一基线。真机目前离线；真实模型任务成功率、复杂业务 App、Android 高频流、Harmony 常驻观察、iOS/Harmony 网络和公开分发来源审核仍需独立完成。

测试预算：Project 保存默认 `caseTimeoutMs`（600000）和 `caseMaxActions`（40）；authoring 的顶层 `caseTimeoutMs` 可以覆盖用例时限。`suiteTimeoutMs` 可选且默认不设置。RunSpec 只保存解析后的当前合同，不保留旧的 `timeoutMs` / `maxActions` 字段。`allocationTimeoutMs`、`setupTimeoutMs`、`cleanupTimeoutMs` 分别限制设备获取、原生准备和清理等待；用户 fixture 的 `teardownTimeoutMs` 独立计算。Service、CLI 和 MCP 使用同名字段。每个 case 与每次重试都会重置时间和动作预算；显式 suite 超时停止剩余 case，但不释放仍在执行的原生工作。
