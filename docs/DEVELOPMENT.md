# Vilox 开发与验证

> 品牌更名说明：以下带日期的既有验收来自更名前的产物，原始证据未改写；文中的当前名称不能作为更名后包、签名或运行身份已验证的证明。更名后的验证单独记录。

当前实施、失败记录、补验与交付边界统一见 [DELIVERY_REVIEW.md](DELIVERY_REVIEW.md)。
带日期的既有章节保留原始成功、失败和 runtime 记录，不能套用于当前修改。
下方 15:45 PDT 的 1.0.1 清单是历史执行顺序；晚间代理升级、三端真实请求及业务补验的最新结果以交付审查开头为准。
云设备、云厂商 provisioning/计费不在当前范围，不作为本轮验收缺口。

## 1.0.1 当前关闭与复验顺序

截至 2026-10-08 15:45 PDT，1.0.1 仍处于实现/原生产物同步/最终验收阶段；[交付审查的当前状态](DELIVERY_REVIEW.md)是主结论，历史章节不是完成清单。最近[完整回归 342/342](../output/release-1.0.1/checks/full-tests-final.log)通过，但随后的原生完整值修复仍需重建和重检。用户指定工作窗口持续到 **2026-10-08 17:46 PDT（2026-10-09 00:46:23 UTC）**，不会因静态检查通过提前宣告全部完成。

已有记录必须保留自身身份：[三真机 Demo 轮](../output/release-1.0.1/device-acceptance/run-S0pwJs/acceptance.json) UI 阶段 36/36，整轮仍因后续 delta 阶段失败；[共享 LAN 轮](../output/release-1.0.1/shared-lan/run-Ccqy5c/acceptance.json)三端 UI/协议 3/3、同一 Worker、实际重叠 1935 ms、按 TCP peer 分离证据。这些结果不是最新 Helper/WDA 安装后的全量复验，也不是三端 CMP Search 业务证明。

按以下顺序关闭，使用独立验收工作空间并保留失败输出：

1. 冻结最终源码，核对 Helper 37 的[生成来源元数据](../bin/vilox-helper.json)与 Demo 10000 的[构建日志](../output/release-1.0.1/checks/android-demo10000-build.log)。`python3 scripts/build-helper.py` 和 `python3 scripts/build-helper.py --demo` 是权威生成路径；不得手改 APK、来源 hash 或第三方原始 pin。主机 collector 常量与 Helper revision 必须一致，旧组件不会作为兼容路径执行。
2. 配对完整值通道修复后，使用[WDA 构建器](../scripts/build-ios-wda.mjs)分别重建 physical/simulator，再执行 staging 校验。[此前两端构建记录](../output/release-1.0.1/checks/wda-physical-build.log)和[模拟器记录](../output/release-1.0.1/checks/wda-simulator-build.log)不能代替新通道产物；不要因取值失败改用截断前缀或空占位。
3. 普通同签名安装只能在系统允许时完成。vivo 安装正被系统身份认证阻止；iPhone 正需开发者 App 证书信任。保持失败状态，等待用户处理，不绕过 PIN、安装器或证书信任。当前 profile 到 2026-10-11 有效，不能把信任错误解释为账号期限已到。
4. 在实际安装产物上复验完整 10000 UTF-16 值、全部后缀、清空、已确认输入后的失败分类和无前缀重放。保留[原始长输入失败](../output/release-1.0.1/long-input/run-4VDt7R/acceptance.json)与[后续失败轮](../output/release-1.0.1/long-input/run-rBsMXw/acceptance.json)，不可修改旧 verdict 或把分次结果合成全绿。
5. 最终源码重新通过类型、合同、Go、原生资源、入口和报告检查后，再生成并重新消费 Core/Bilibili 归档。[已有 Core](../output/release-1.0.1/checks/core-consumer.json)和[Bilibili](../output/release-1.0.1/checks/bilibili-consumer.json)空缓存结果来自此前产物，最终重检尚未完成；同机仓库外消费不等于新机器或公开发行。
6. 主线程读取最终实际 diff、受影响上下游和全部检查证据，完成本地版本提交后记录 SHA 与产物身份。此轮不推送或生产发布，不以 Demo 成功、测试数或结构拆分声称全面替代开源项目。

保留 Device / Wright / Product 层级与可选业务 Profile；CLI/MCP/Desktop 继续共用 Service。云设备排除本轮。共享网络验收只使用明确授权的独立监听器与精确 peer，已有用户 8899 代理和系统设置不能因清理测试而被替换。

## 环境

- Node.js 22.18 或更高版本（用于直接加载 `vilox.config.ts` 与 `*.vilox.ts`）；
- Go（构建 `network/`）；
- Android SDK、JDK、Python 3；
- Xcode、XcodeGen 和可用开发团队（iOS 真机 WDA/Demo）；
- DevEco Studio 与 HarmonyOS SDK。
- FFmpeg/ffprobe，FFmpeg 需支持 libx264（iOS/Harmony 媒体编码和验收）。

设置 DevEco HDC 目录：

```sh
export HDC_HOME="/Applications/DevEco-Studio.app/Contents/sdk/default/openharmony/toolchains"
export PATH="$HDC_HOME:$PATH"
"$HDC_HOME/hdc" -v
```

Vilox 读取 `HDC_HOME/hdc`；未设置时查找 `PATH`，macOS 最后检查标准 DevEco 安装位置。
不要混用用户目录下其他 Huawei/OpenHarmony SDK 的 HDC。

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

`npm test` 只保留当前关键合同测试；vendored WDA 和上游依赖测试不计入 Vilox 第一方数量。新增测试应覆盖跨层合同、失败语义或真实回归，不复制实现细节。

设备 benchmark 必须固定 host、Vilox build identity、App 安装身份、设备/OS、采集选项和 warm-up 规则。各平台分别报告 cold start、hot observation p50/p95 和 cleanup；它不是模型任务成功率，也不能与不同硬件或不同 App build 的数字直接比较。

## CLI 与 MCP 验收

```sh
node dist/cli.js profiles --home /tmp/vilox-acceptance
node dist/cli.js doctor --home /tmp/vilox-acceptance
```

MCP 启动后读取当前 `tools/list`，并至少验证：

- `vilox_profiles` 只返回已安装的业务 Profile；Wright Core 不作为 Profile 返回；
- `vilox_test` 通过同一 runner、Service 和 Device 执行 `.vilox.ts`；
- `vilox_inspect` 生成不含临时 `elementId` 的稳定 Locator 代码；
- `vilox_plan` 可冻结显式用例；
- `vilox_explore` 只接受配置了模型的项目；
- `vilox_freeze` 拒绝空、失败或未清理的探索；
- `vilox_run` 使用同一 Service 与 Wright 执行引擎；
- `vilox_state` 返回 run/suite/exploration 活动 ID，`vilox_cancel` 停止后续派发并等待原生清理；
- 代码 fixture 清理失败时报告 `codeCleanup: failed`，不得因设备已释放而重试。

离线探索验收可注入脚本模型，验证动作 Guard 与 Freeze 合同，不需要外部模型凭据。本地 HTTP Responses 测试覆盖真实 SDK 序列化、图像输入和复核格式；它不证明模型识别正确。配置模型后的在线推理应作为单独证据报告。

资源恢复验收使用独立测试工作空间和锁目录，实际启动子进程并 SIGKILL，再通过新 Service 读取持久记录和调用 cleanup。覆盖清理完成后的释放、活动原生资源继续阻止、未知端口分配、映射被替换、落盘失败重试及跨工作空间拒绝。ADB/设备设置由受控 transport 模拟；这些结果不等于三端真机故障恢复验收。Android 冷恢复不能仅凭 owner 退出、Helper 空闲或代理关闭就释放仍有 Driver 资源的租约：这些证据不覆盖所有 ADB 工作；清理无法完整确认时继续保留占用。

## 三端 Demo

Android、iOS、HarmonyOS Demo 都使用 `dev.vilox.demo`，界面和能力一致：文本输入与实时回显、提交与结果回读、点击计数、12 行滚动列表。

当前三端统一验收包含输入提交、文本替换与清空、按键/键盘/前台读取、Locator 裁图、计数器、末项滚动定位、80 行嵌套双列列表、横向往返、拖动、幂等勾选、后台恢复及原生确认弹窗；Android/iOS 另外验收双指缩放，Harmony 验收键盘收起；取消验收需让三个目标都到达观察断言屏障，再取消 suite，检查 fixture 与设备清理后重跑。三个 Demo 均提供显式代理输入、HTTP 请求与 UI 回读。录像应解码检查媒体帧和时间戳，不能只检查文件存在。

稳定语义标识：

- `vilox-title`
- `vilox-subtitle`
- `vilox-input`
- `vilox-echo`
- `vilox-submit`
- `vilox-submitted`
- `vilox-counter`
- `vilox-list`
- `vilox-row-0` 至 `vilox-row-11`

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

第一条应无结果。最终 diff 也不能新增旧 Vilox 合同、迁移器或第二运行时。

## 公开发布门槛

ARTEMIS、WebDriverAgent 和 scrcpy 的固定来源、许可证、哈希与 Vilox 改动说明
纳入仓库和 staging 校验。Android collector revision 36 完成公开 Android API 对原服务的替换；当前 revision 37 在此基础上要求完整输入长度意图与原生字段容量准入。当前实现见 [Helper 来源说明](../android-helper/PROVENANCE.md)及 [NativeInput](../android-helper/src/dev/vilox/helper/NativeInput.java)。
分发包不包含 Git 历史、开发 keystore 或真机私有签名产物。历史源码仍保留在原
Git 仓库中；当前实现替换不代表对历史仓库作出权利认证。公开二进制仍需发行签名，
本地开发签名与验收成功不能替代签名和公证。


## 当前底座验收入口

```sh
vilox device capabilities --device DEVICE_ID
vilox device apps --device DEVICE_ID
vilox device execute --file operation.json
vilox report REPORT_ID --trace
vilox report REPORT_ID --output ./new-evidence-directory
vilox verify-report ./new-evidence-directory
vilox evaluate --file vilox-results/report.json --expectations benchmark.json
npm run generate:report-schema
```

默认使用 GPT / Claude 多模态模型，API 格式为 `openai`（Responses）、`openai-chat`（Chat Completions）或 `anthropic`（Messages）。`baseUrl` 为所选协议的 API 根地址，通常以 `/v1` 结尾；`apiKeyEnv` 只引用凭据环境变量，不读取其他工具账号。一个默认 `model` 可供全部角色使用，`modelRoles.planner/actor/reviewer/insight` 按需覆盖，复核上下文保持独立。Anthropic 默认 `x-api-key`，兼容网关可显式指定 `authentication: "bearer"`；`reasoningEffort` 只用于 Responses。服务不自动重试供应商请求。

UI-TARS/AutoGLM 动作协议和 Qwen/Doubao 视觉协议是已实现的可选扩展；声明坐标与请求合同不等于已验过真实专用模型。当前基础验收使用用户配置的 GPT/Claude，专用模型不是必需依赖。

iOS 原生产物的构建清单需声明 `authenticated-loopback-mjpeg`，模拟器和真机产物分别重建；不能用旧原生包配合新的流认证合同。模拟器 shutdown 回执丢失时，`vilox cleanup` 只有在宿主资源已确认关闭、保存的 XCTest 启动参数/令牌/端口吻合、且完整 launchctl 清单证明该 runner 未运行时才释放租约。读取失败或 runner 仍在时继续保留设备占用，真机不使用这项模拟器证明。

对明确连接的 iOS 模拟器执行 `npm run test:ios-frames -- --device SIMULATOR_UDID --app-id dev.vilox.demo --output evidence.json`，可重复核验缺失/错误令牌、分段请求头、连续新帧以及关闭后的进程记录。该验收只操作显式选中的模拟器，失败保留工作空间和结果，不清除未解决的资源归属。

系统操作示例：`{"operation":"logs.read","deviceId":"emulator-5560","appId":"dev.vilox.demo","options":{"seconds":5}}`。可用性必须查看 operation catalog；不要从平台名称推断所有能力可用。

2026-10-04 历史实施与三端证据保存在 `output/implementation-20261004/`；该目录是本地验收输出，不是公开发行内容。上游对比固定版本见 `output/competitive-review-20261004/`。当时未完成的 Helper 来源替换已在下文“独立交付与真实模型验收”完成，当前来源见 `android-helper/PROVENANCE.md`。

## 历史三端完整验收（2026-10-05）

安装当前三端 `dev.vilox.demo` 后，用一个命令执行整条产品链：

```sh
npm run test:device -- \
  --target android=emulator-5560 \
  --target ios=C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4 \
  --target harmony=127.0.0.1:5555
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

此前原生截图与语义证据保留在 `output/native-observation-20261005/`，其延迟数据对应当时的 Demo 构建，不与本轮 80 行列表场景混作同一基线。该历史轮次真机离线；后续三真机、真实模型、原生帧源及来源替换的结果见 2026-10-06 记录。复杂业务 App 和长期性能仍须独立验证。

测试预算：Project 保存默认 `caseTimeoutMs`（600000）和 `caseMaxActions`（40）；authoring 的顶层 `caseTimeoutMs` 可以覆盖用例时限。`suiteTimeoutMs` 可选且默认不设置。RunSpec 只保存解析后的当前合同，不保留旧的 `timeoutMs` / `maxActions` 字段。`allocationTimeoutMs`、`setupTimeoutMs`、`cleanupTimeoutMs` 分别限制设备获取、原生准备和清理等待；用户 fixture 的 `teardownTimeoutMs` 独立计算。Service、CLI 和 MCP 使用同名字段。每个 case 与每次重试都会重置时间和动作预算；显式 suite 超时停止剩余 case，但不释放仍在执行的原生工作。

### 作者 API 与独立消费

`expect(value)` 支持值比较、对象/属性匹配、同步 Zod Schema、集合、字符串和数值检查；`expect.soft` 继续运行但保留失败，`expect.poll` 使用有界只读回调。所有 matcher 都应 await，结果通过 Worker IPC 进入统一报告。不要在 poll 内调用 tap、fill、Agent 动作或有副作用的 `device.execute`。

`Locator` 新增 `clear`、`inputValue`、`isVisible/isEnabled/isChecked/isFocused/isSelected`、`exists`、`boundingBox`、`all`、`allTextContents`、`screenshot`、`dragTo` 与 `pinch`。集合读取只返回当前观察中的匹配项；未知状态会明确报错，部分树不证明不存在或精确总数。`scrollIntoViewIfNeeded` 支持四个方向，在多滚动容器页面用 scoped Locator 或 `container` 指定归属。Harmony 官方 UiTest CLI 未提供 pinch；iOS 通用 Back 也不伪装成原生能力。

`test.skip(title, reason)` 和 `test.only(title, body)` 是收集期选择；CI 设置 `forbidOnly:true`。CLI list 显示选择标记，跳过项进入各 reporter 的 skipped 统计，不算 passed。

Android split 安装通过公共操作提交：`{"operation":"apps.install","deviceId":"DEVICE_ID","path":"base.apk","splits":["split_config.arm64_v8a.apk"]}`。文件集合在派发前验证；不同平台安装产物不能混用。`apps.foreground` 返回当前原生 App 身份。系统和手势的可用性、输入 schema 与条件都通过 `vilox device capabilities` 读取。

`npm run test:packages` 默认把 Device/Wright/Workbench 三个 Core 包打成临时 tarball，在仓库外安装并检验公开导入和 CLI；不发布。显式 `-- --profile bilibili` 才选择四包及匹配 Network 扩展。2026-10-05 的旧四包检查使用本机离线缓存，原记录只证明该次消费合同；当前空缓存 Core 证据见本文开头，不能把两轮安装条件混写。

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
  --output output/physical-acceptance --long
```

先准备三端 `dev.vilox.demo`、对应当前宿主版本的 Android Helper 与已签名 WDA。iOS Demo 声明局域网用途；真机网络脚本经 CoreDevice 将短期随机代理凭据写入 Demo 私有缓存，App 启动时读取后删除。请求认证头不会通过 UI 输入，代理在捕获前验证并移除认证头；结束后核对缓存删除、证据中无凭据和资源清理。既有配置不被覆盖。该流程只属于开发 Demo，业务 App 的接入和证书信任仍须明确配置。

verification 按设备操作目录执行剪贴板用例；iOS 真机/Harmony 的未支持能力单独记录，并验证明确拒绝，不能算作成功读写。截图基线仍冻结，Android 触摸显示设置、剪贴板和权限测试保留原值并在结束后回读恢复。

本轮原生动作与宿主合同修复：

- Helper 34 的语义滚动绑定当前原生容器，并用同一次连续手势缓慢释放，避免列表惯性过冲；普通 swipe 保留原有语义。原生 checkable 控件只调用一次 ACTION_CLICK。
- Helper 的读取与动作回执严格核对 protocol、requestId 和 collectorRevision。只有明确的 `TARGET_CHANGED + dispatched:false` 可以在原预算内重新定位；unknown、已完成动作和传输失败不重放。
- `set_checked` 只以动作后且预算内的原生状态作判定，不用动作前状态或迟到读数。Android 已确认的界面移动与截图/树不一致进入有界只读观察；其他失败保留原分类。
- MCP 的点击完成与随后观察失败分别记录。增量验收核对只有一次 intent/completed，再按 `requiresObservation` 补读当前状态并保存原回执；不能要求动作后的首帧必然可用。
- Android 剪贴板先确认显式允许的 Helper 前台，再执行原生操作；等待原生静止并恢复原 App。CLI/MCP attached 请求使用一次 Node HTTP 请求，移除 fetch 独立的五分钟响应头限制，执行预算与取消仍由 Service 管理。
- iOS 在 runner 退出、传输/响应读取失败和响应解析失败时保留 WDA diagnostics。父审查撤掉仅凭 Helper 空闲就认证整个 Android 崩溃 Driver 已清理的路径；代理或网络完成仍不能释放未确认的 Driver 租约。

### 三真机验收结果（2026-10-06）

本轮同时选择 vivo V2183A / Android 16、iPhone 12 / iOS 26.1、ALN-AL80 / HarmonyOS 6.1.1.120，使用统一 `dev.vilox.demo`。证据根为 `output/physical-acceptance-20261006/`。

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

### 独立交付与真实模型验收（2026-10-06）

本轮以 `a7333ba6` 为基线，使用上述三台真机与统一 Demo，替换 Helper 服务实现并补齐原生媒体、iOS 剪贴板和独立 PB 导入。当前源码和分发包不寻找内部工具安装目录，不加载旧测试项目或其 protoc/Python 模块。Helper 36 的生命周期、观察、目标复核和输入来自 Vilox 的公开 Android API 实现；保留授权明确的 ARTEMIS 采集器。来源记录见 `android-helper/PROVENANCE.md` 和 Device NOTICE；旧 Git 历史未重写。

| 验收范围 | 结果及证据 |
| --- | --- |
| Helper 安装身份 | vivo 与 Android 模拟器安装 APK 的实际字节均与当前产物一致：`ab204cad8eb324d8f01758f0247b118f7de02ebae368b6897f8697b1b5dcc1f4`；开发签名，不是正式发布签名 |
| 原生端口 | `output/closure-native-ports-delivery/run-qxCzCe/`：5/5；三端时间窗、Android 播放 PCM、iOS 真机剪贴板读取及原 App 恢复；FFmpeg 归属记录的 command 为显式 `/opt/homebrew/bin/ffmpeg`，所有 capture/decoder 关闭 |
| 媒体与取消 | `output/closure-media-physical/run-1z7ovh/`：两轮录像/时间窗共存 6/6，三端同时取消后清理完整；ffprobe 解码 Android 184 帧/27.9754 秒、iOS 330 帧/33.6 秒、Harmony 21 帧/87.52 秒。未重复上一轮 Android 190 秒验收 |
| 真实模型智能 | `output/closure-real-intelligence/run-Gr4Nk0/intelligence.json`：OpenAI Responses / gpt-6.1-sol / high；四任务 × 三真机，12/12 与预声明 truth 一致；9 正例通过、3 错误期望正确失败，误通过/误失败/无法判定均为 0；无测试重试，agent cache off |
| 模型用量 | 同评测：161217 ms、37 次调用、408228 input tokens / 4185 output tokens；未配置价格，不计算费用。`ground-truth.json` 在运行前生成；规划提交、视觉点击、结构化查询、独立正反检查均使用真实供应商响应，代码断言验证最终 Demo 状态 |
| 无缓存独立安装 | `output/closure-package-install-delivery.json`：四个 tgz 在仓库外、空 npm 缓存、显式公开 registry 安装；公开导入与 CLI 测试收集通过；拒绝签名凭据、真机 Runner 和 output 进入包。仍是当前 Mac 上的验证，不等于另一台全新机器 |
| 实际桌面包 | `build/desktop/mac-arm64/Vilox.app`；`output/closure-desktop-package-final.json` 的五项检查通过；实际 GUI 空工作区启动、报告空页、三端真实模型报告、类别筛选、反例断言及截图关联通过，均正常退出；`output/closure-desktop-gui.json`。macOS arm64 未签名开发包 |
| PB 独立编译 | Go 回归验证 Vilox 编译完整导入图，冻结后删除源文件仍可解析 transitive/Any，拒绝覆盖目标；`output/closure-network-delivery.log`。`protocol.local-bapis` 必须显式给出干净 bapis 的 sourceRoot；所提供调研目录缺少完整 bapis 子模块，因此未声称实际业务全量导入通过 |
| 合同与构建 | Node 关键合同 144/144、最后模型合同 13/13、TS/Web/网络构建及 Go 检查通过；`output/closure-contracts-delivery-2.log`、`closure-model-contracts-final.log`、`closure-build-final.log`、`closure-network-delivery.log`；441 锁定依赖及 8 固定来源文件检查通过，见 `closure-licenses-final.log` |

真实模型评测的 runtime 为 `0a94fc10426f8985da8adc7a6d0d68ecdba87108dea43eac95b6691a6194333b`。之后仅让 Android 解码器使用已有 `VILOX_FFMPEG_PATH` 显式配置；最终原生端口与桌面构建包含该更改，原生验收 runtime 为 `bade143dafa74c7c460e422b3bab0897d9fcd274a3dad62e1985d8dea40fad38`。模型评测不冒充修改后同一次运行，规划/actor/reviewer 代码在最终原生复验期间未改动。凭据仅从配置的 apiKeyEnv 提供，产品不会发现其他工具的账号配置。

原始失败保留：真实模型 `run-9i8khQ` 的错误凭据/准备问题、`run-IRoSgL` 的 JSON mode 输入要求、`run-XrBLq1` 的单帧检查点试图证明过去动作。后两项已分别修复 transport 输入及规划合同，再得到上述 12 项正确判定。原生 `run-ZwkEhi` 的音频元数据解析导致宿主退出；修复 audio-only 元数据及提前观察流异常后正常通过。该崩溃产生的三个旧租约只在用户授权并保留失败及不完整 Driver 清理凭据后释放，见 `output/closure-native-ports-physical/run-ZwkEhi/operator-release.json`；不伪造旧会话 cleanup complete。最终 `run-keVIU2` 的 Android 锁屏两项仍保留 inconclusive，用户解锁后的 `run-qxCzCe` 才是完整 5/5。

父审查检查了最终 Helper 回调归属、原生 PID/文件/decoder 归属与恢复、iOS App 还原、PB 编译/冻结/消费、模型上下文及真实产物内容。发现的问题已在本轮修复并复验，最终 diff 检查通过。桌面正常退出后的服务 owner 文件、设备租约与 capture/decoder 状态在 `output/closure-final-resource-readback.json` 单独回读。

本轮可交付当前支持能力的本地开发产物。Harmony 仍无连续高帧率和播放音频后端，当前官方 CLI 的 pinch、旋转、剪贴板仍不支持；iOS 真机/Harmony 没有强安装内容 hash 时不能严格跨运行回放。iOS 剪贴板写入未覆盖用户真机内容；Demo 的 12 项不是复杂业务 App、长任务或七个上游的同条件公开 benchmark。真机 iOS 需要用户自己的签名 WDA，SDK/FFmpeg 等平台前提仍须准备；正式签名、公证、公开发布及全局已安装插件升级不属于本轮已完成证据。

### 最终同构建三真机与交付验收（2026-10-06）

最终运行时为 `4198e46a6d5307037aef98548350c0fe75b436f8b14bd088e38c273488297490`。
下列 UI、真实模型、媒体、原生端口、网络和实际桌面包使用同一套冻结的可执行
产物；运行期间没有重建或替换 dist、Helper、WDA 和原生 staging。源码基线仍为
`main / a7333ba6`，本任务修改未提交。证据根为 `output/parity-native-20261006/`，
下表路径均相对此目录；此前各节结果保留为历史轮次。

| 验收范围 | 最终实际结果与证据 |
| --- | --- |
| 三真机 UI 与完整范围 | 36/36，无测试重试；CLI 三端完整原生范围、14 个代码用例收集、19 个 MCP 工具、三份报告导出/hash 核验；`physical-ui-capture-barrier-clear/run-URN6fe/acceptance.json` |
| 增量、弹窗、取消与复用 | 三端 delta 重建后的 elementId 可执行一次受保护点击；弹窗遮挡在 native dispatch 前拒绝；同时取消、用户 teardown、原生清理和复用 3/3 通过；同上 acceptance 的全部 phase |
| 真实模型智能 | OpenAI Responses / gpt-6.1-sol / high；四任务 × 三真机，12/12 与预声明 truth 一致，9 正例通过、3 错误期望正确失败，误通过/误失败/无法判定均为 0；retries=0、agent cache off；`physical-intelligence-capture-barrier-reviewed/run-XDLms8/intelligence.json` |
| 模型用量 | 131052 ms、37 次调用、415075 input tokens / 4133 output tokens；未提供价格，不计算费用。规划提交、视觉点击、结构化查询、独立正反检查使用真实模型响应，代码断言独立回读 Demo 状态；同评测的 `ground-truth.json` 在运行前生成 |
| 录像、时间窗与取消 | 两轮共存 6/6，ffprobe 实际解码：Android 176 帧/24.008144 秒/1080×2400，iOS 305 帧/31.36 秒/1170×2532，Harmony 70 帧/21.6 秒/1260×2720；三端取消后的代码/原生清理 complete；`physical-media-capture-barrier-reviewed/run-4pt6Gr/`。未重复上一轮 Android 190 秒续段 |
| 原生能力 | 7/7；三端连续帧来源、Android 设备播放 PCM、iPhone 显式前台剪贴板读取/原 App 恢复、鸿蒙声明权限只读回读、iPhone 显式重启 stdout；`physical-native-capture-barrier-reviewed/run-Ser5NO/acceptance.json` |
| UI 与真实协议 | 三真机 3/3；真实 HTTP Mock 命中、响应字段、请求数=1 和 UI 回读同时成立；iPhone 一次性缓存凭据已删除且未进入证据；`physical-network-capture-barrier-reviewed/run-AgDP9X/network.json`、`proxy-cleanup.json` |
| 独立安装 | 四个 tgz 在仓库外、空 npm 缓存、公开 registry 安装；公开导入、CLI 收集/服务启动、启动后原生资源解析、包内 iPhone 构建源码与 Harmony prepare 通过；`packages-capture-barrier-reviewed.json`。最终归档与 SHA-256 为 `delivery-reviewed-packages.json` / `delivery-reviewed-packages/` |
| 实际桌面交付 | `desktop-capture-barrier-reviewed/mac-arm64/Vilox.app` 的五项包验收通过；实际 GUI 显示本轮三平台报告与反例截图，前一失败工作区的不确定结果及类别筛选也已核验，两次均正常退出；`desktop-capture-barrier-reviewed.json`、`desktop-real-gui-final.json`、`desktop-real-gui-reviewed.json`。桌面 runtime 与上述设备 runtime 完全一致 |
| 构建与合同 | TS/全部包编译通过、关键合同 116/116；`build-capture-barrier-reviewed.log`、`contracts-capture-barrier-reviewed.log`。最终 14 个修改过的 MJS/CJS 语法及八个关键源码 hash 无漂移，见 `final-source-syntax.json`；441 依赖/8 固定来源检查保留于 `licenses-semantic-readiness.log` |

真实模型复验发现过鸿蒙首张图像仍是启动画面、UI 树已进入表单的时序错误。
修复位于同一原生 TestKit 源：在截图开始前绑定请求编号，`captureFresh` 只接受
请求编号或后续请求的帧。在途旧帧仍可供录像使用，不能满足读取新 UI 树后的
截图请求；Device 队列、源 lease 和前后树一致性校验均保留。没有固定 sleep、
放宽断言、旧图补齐或切换 CLI 截图。原生 producer、帧解析、pool、session、
Harmony observation 与 Wright 视觉检查路径的最终源码审查及原生产物身份见
`reviewed-source-capture-barrier.json`。三次冷启动首图实际查看一致，见
`harmony-capture-barrier-proof/run-mZHnNz/acceptance.json`；最终三端真实模型复验
才是上述 12/12 的证据。

原始失败保留：`physical-intelligence-semantic-readiness/run-WhMUgX` 的旧凭据 401，
`physical-intelligence-current-auth/run-3S4Va6` 的过时图像，以及
`physical-intelligence-capture-barrier/run-wwOLgx` 的 iPhone 锁屏，均未改写为成功。
`physical-ui-capture-barrier/run-nQWKFR` 的前台确认失败，经原生截图证明为 iOS
Beta 更新提示；后续提示消失，Demo 前台身份重新确认，见
`ios-foreground-diagnostic/`，然后完整重跑整条 UI 链。模型凭据仅在验收启动器
子进程的显式 apiKeyEnv 中提供，不写入项目或交付包；产品仍不读取其他工具账号。

全部最终工作区 session 资源清空，原生进程/capture 关闭，三真机机器租约不存在，
Android reverse 与 Harmony fport 清空，原外部 ADB forward
`emulator-5560 tcp:19877 tcp:19820` 保留。临时 `dev.vilox.helper` 已按此前授权卸载，
Demo 安装身份/数据保留，原 `/data/local/tmp/agent.so` SHA-256 仍为
`950df1c67e0e611808c05a6f85589e93488278a5e4e20b6573665b247fe2da27`；回执为
`helper-lifecycle/receipt.json`。全证据目录 42 个工作区的只读回读见
`final-resource-readback.json`：历史 `physical-ui-complete/run-NwtzyY` 仍保留一个
缺少完整 Driver 清理凭据的失败记录及已退出 owner 文件，不能标作 cleanup complete；
该记录不占用当前机器租约，最终工作区不含这项未证实状态。

当前可交付本地开发安装包，不能据此标记正式公开发行或全面替代七个上游。
只读正式分发检查 `production-readiness-reviewed.json` 明确缺少发行方 Android key、
Developer ID 和 notarytool profile，且源码未提交；未向 Apple 或 npm 发布。
Harmony 连续 PNG 的帧率仍取决于设备，iOS/Harmony 缺少播放音频后端；官方 Harmony
CLI 未提供的 pinch/旋转/剪贴板明确不可用。iPhone/Harmony 无强安装内容身份时
严格跨运行回放仍不可用。复杂业务 App、长任务、跨主机接入、长期稳定性和七个
上游的同条件性能对照未由统一 Demo 的通过结果证明。

## 当前独立安装与正式分发

`scripts/release.mjs` 执行完整交付检查，npm 与 Desktop 共用 `scripts/pack-product.mjs` 的 staging：

- `npm run release:check`：只读检查正式签名准备情况，不生成密钥、不导入证书、
  不提交公证、不发布。缺少条件返回退出码 2。
- `npm run release:candidate`：构建当前 Helper、Simulator Runner 和产品；
  将经过来源/字节检查的原生资源及 iPhone 构建源码装入包，在仓库外的空缓存
  项目安装实际交付的三个 Core tgz，验证 CLI 服务启动后仍能解析全部包内资源。
  验证桌面 ASAR 的真实 CLI 服务和资源，生成 App zip、SBOM、哈希与交付清单。
- `npm run release:mac`：对已提交的最终源码使用发行方 Android key；
  要求本机 Developer ID Application 和既有 notarytool keychain profile，
  经 hardened runtime 签名、公证、staple 验证及 Gatekeeper 检查后才标记
  `production-verified`。调用该命令会向 Apple 提交公证，不会 npm publish、
  上传 GitHub Release 或推送 Git。

上述 release 命令默认 `core`；追加 `-- --profile bilibili` 显式选择第四个业务包、产品适配器及带业务 provider 的 Network 二进制。Core 不要求安装 Bilibili 包。`npm run package:mac` 同样默认构建 Core。

交付目录为 `build/delivery/<version>-<mode>-<id>/`。`delivery.json` 记录
源码 HEAD/dirty、实际桌面 runtimeId、原生 Helper 版本/证书指纹、包验收、
构建步骤及每个产物哈希；开发包明确标记 `candidate-verified`。原生 Helper
自身的版本独立于 npm 产品版本，清单读取实际 Android manifest，不硬编码为产品版本。

正式签名配置为 `VILOX_MAC_SIGN_IDENTITY`、`APPLE_KEYCHAIN_PROFILE`（可选
`APPLE_KEYCHAIN`），以及 `VILOX_ANDROID_RELEASE_KEYSTORE`、
`VILOX_ANDROID_RELEASE_ALIAS`、`VILOX_ANDROID_STORE_PASSWORD`、
`VILOX_ANDROID_KEY_PASSWORD`。密码只以环境引用传给 apksigner，不写入参数、
报告或发布包；脚本不创建发行密钥，也不导入未知证书。正式签名缺失不能
退回开发签名，公证/Gatekeeper 失败不能标记交付完成。

安装后的 `vilox setup ios` 从 Device 包内的固定来源构建，在临时目录完成后
才替换已有的 Vilox 生成产物。目标的产品清单及字节必须仍匹配；不覆盖未知
目录。默认真机输出为当前用户 `~/.vilox/ios-wda/physical`，三个产品入口共用。
默认 bundle base 固定为 `dev.vilox.WebDriverAgentRunner`，避免同一产品因 Team
派生多个 Runner 和重复设备信任；只有调用方显式给出 `--bundle-id` 才改变身份。
`--provision` 必须由调用方显式给出。模拟器重建可用
`vilox setup ios --simulator --output NEW_DIRECTORY`；后续执行需要显式设置
该输出的 `VILOX_IOS_WDA_ROOT`，不改动安装包本身。

## 历史底座四项扩展验收（2026-10-07）

安装当前 Demo 后，复用现有 Service/Wright 运行生命周期、性能/崩溃、Android 混合 DOM 和真实模型任务：

```sh
npm run build:ts
node scripts/test-foundation-devices.mjs \
  --target android=emulator-5560 \
  --target ios=C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4 \
  --model-config ./model.json --crash-demo
```

`model.json` 使用公开 ModelConfig，并通过 `apiKeyEnv` 明确注入凭据；不传 `--model-config` 就不调用真实模型。`--crash-demo` 只对选定的 Android `dev.vilox.demo` 触发预设崩溃。每轮 `output/foundation-devices/run-*/acceptance.json` 保存 runtime、设备、分阶段结果；同目录保存独立预声明的 ground truth、评测和完整运行报告。旧页面及禁用控件的拒绝、故意崩溃和错误视觉预期是反例；用预声明判定与未派发输入的证据验收，不能把所有反例要求成 passed。

环境恢复使用显式 `--environment FILE`，文件格式为 `{"targets":[{"deviceId":"...","platform":"android","kind":"simulator","environment":{"fontScale":1.1}}]}`，逐台声明目标；清数据另需 `--reset-demo`。这两个验收仅接受模拟器，按 AGENTS.md 需先获得设置/清数据授权。脚本核对成功与故意失败后的精确恢复，不改真机亮屏策略。未授权前只运行受控传输和 Service 合同验证。

能力限制见 Device/Wright README 和 PRODUCT.md：三端 DOM 均要求 App 显式开放调试，条件与后续三端验收见下文；iPhone 的性能端口只实现内存，Harmony/iPhone 新诊断后端仍需在线设备验证。视觉 family 声明不等于各家真实模型均已验收。模型价格未配置时成本报告为 null，不编造费用，也不从小样本推导竞品优势。

前一轮最终设备记录为 `output/foundation-devices/run-Dipkmv/acceptance.json`：Android/iOS 模拟器的串行状态、suite 收尾与原生内存/CPU/保留崩溃读取 4/4；Android native/DOM/frame/shadow 通过，陈旧引用及禁用 fieldset 输入均在派发前拒绝；故意 Demo 崩溃的清单、详情 hash 和失败诊断通过。真实 `gpt-6.1-sol` 的 deep locate 正例与独立视觉反例共 4/4 判断正确，无误通过，6 次调用；它是小样本证据，不是竞品成功率排名。该轮相关合同回归 127/127、TypeScript/Web、Web 构建、许可证及 diff 检查通过；日志为 `output/foundation-implementation-contracts.log`、`foundation-implementation-build.log` 和 `foundation-final-check.log`。环境事务在受控 Service 主链验证了成功和部分准备失败后的恢复，真实设置/清数据仍未授权执行；该轮只有两个模拟器可用，真机/Harmony 不借用旧成绩。

### 远程 DeviceHost 与三端 DOM 验收（2026-10-07）

安装三端当前 Demo 后，启动同一 Service，真实连接 CLI/MCP 并行运行：

```sh
VILOX_HARMONY_WEBVIEW_PORT=9222 node scripts/test-device-host.mjs \
  --target android=emulator-5560 \
  --target ios=C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4 \
  --target harmony=127.0.0.1:5555
```

最终记录为 `output/device-host-acceptance/run-rRO67H/acceptance.json`。三端模拟器的 native/DOM 填写、提交、独立读回、同源 frame 和 open shadow 3/3；CLI 收集与 MCP 的 19 个工具来自同一宿主；三份报告在客户端认证下载后通过离线 hash/size 校验。禁用输入 3/3 明确拒绝为 Target not actionable；App 重启后先确认同 URL 的新页面，再对旧绑定输入，3/3 明确拒绝文档变化。反例结果保持 inconclusive，验收要求真实拒绝、dispatched:false、无完成/unknown 输入以及代码/原生 cleanup complete，不能改写为成功用例。最终 activeOperations、pendingCleanup 和 pendingRecovery 均为空。

相关合同回归 84/84，包括请求丢失不重发、runtime 固定、服务退出排空、迟到 DOM 原生拒绝、ArkWeb socket UID/进程复用/映射替换保护；`output/foundation-remote-contracts.log`。TS/全部包构建、根/Web 类型、脚本语法及 diff 检查通过；构建日志为 `output/foundation-remote-build.log`。独立 HTTPS 正向验收用正常证书信任链核对认证和证据 bytes，并确认未信任证书拒绝：`output/foundation-device-host-tls.json`；它仍是同宿主 loopback，没有声称已验证跨宿主网络。

当前发现 Android/iOS/Harmony 三个模拟器在线，iPhone Ha 为 offline，未发现在线 Android/Harmony 真机。因此新的 iPhone/Harmony DOM 不沿用以前真机的验收结果。此轮未改设备环境设置、清数据或启用账号 provisioning，也未制作新发行包。`npm audit` 的公开 registry 结果为 0 critical、3 high、8 moderate，详见 `output/foundation-dependency-audit.json`；新增依赖的 shell-quote critical 已由锁定的 1.12.0 override 解决。Appium 的可选 Sharp/libvips 及 unorm 许可证声明触发现有分发门禁，`output/foundation-remote-licenses.log` 保持失败；没有扩大 optional omission、降低门禁或把前一轮许可证成绩当作新依赖集合通过。

### Agent 工具、实时语义 DOM 与模型传输收尾（2026-10-07）

`defineAction` 可通过显式 `tools` 集合供模型调用；回调留在冻结 Worker，读写继续使用同一 CaseExecutor 的设备端口。schema、作用类型、结果反馈、取消末尾审计和未知副作用不重试均有合同回归。DOM 查询覆盖角色/名称、显式标签、文本/正则、作用域、序号、状态等待和列表断言；角色/名称复用 MIT dom-accessibility-api 0.7.1，构建时生成自包含源码并嵌入完整许可证。四种模型传输保留声明的视觉文本格式，Chat 正确包装严格 JSON schema，Qwen 参数必须明确选择；不自动换供应商或重发 HTTP 请求。当时桌面模型配置暴露四种接口；当前主用范围已收敛为本文前述 GPT/Claude 三种 API 格式，Responses 之外不提交 reasoningEffort。

| 最终检查 | 实际结果与本地证据 |
| --- | --- |
| 三端模拟器 DOM、CLI/MCP 与导出 | `output/foundation-tools-dom-reviewed/run-NBmOoC/acceptance.json`：混合 native/DOM 3/3、标签误选反例 3/3、禁用输入拒绝 3/3、过期文档拒绝 3/3，报告认证下载及 hash/size 核验通过；代码/原生 cleanup complete，无活动或待恢复资源。 |
| 最终真实模型 | `output/foundation-tools-real-model-final/run-i54jiH/intelligence.json` 与 `suite.json`：五场景 × 三端 15/15 正确判定，12 正例与 3 正确反例，误通过/误失败/无法判定均为 0。模型为 `gpt-6.1-sol`、Responses、low；45 次调用，独立 native 断言验证工具提交、规划提交与视觉点击，query/reviewer 验证结构化查询和反例，所有报告导出校验及资源清理通过。 |
| Worker 与模型协议合同 | `output/foundation-tools-final-regression.log`：相关合同 80/80；之后增加非法 DOM wait 状态的明确拒绝，在真实冻结 Worker 定向复验 1/1，见 `foundation-tools-reviewed-dom-contract.log`。没有增加重复实现或整例自动重试。 |
| 构建、类型与生成源码 | `foundation-tools-reviewed-build.log`、`foundation-tools-reviewed-types.log`、`foundation-tools-reviewed-web-types.log`；Web Vite 结果为 `foundation-tools-web-build.log`。脚本语法、生成源码内完整 MIT 文本和最终 diff 检查通过；这些不等于新的桌面 GUI 运行或正式分发验收。 |

上表日志均位于 `output/`。最终 DOM 与模型运行使用同一个 runtime：`b5986472f7f9c81ba99f863f8d34826f1af7251c4940bd690a636bae23edc6ca`，过程中未替换 dist。最终源码审查覆盖 author DSL → Worker 双向 IPC → 作用域队列 → 原生端口 → 结果反馈/独立断言、文档身份/查询重解析、四种模型传输及界面配置。修复审查发现的标签误选、非法 wait 状态被当作 hidden、frame selector 两层 schema 不一致和过期文档锚点后复验；源码 hash 与检查回执保存在 `output/foundation-tools-reviewed-source.json`。

供应商失败保留原件：`foundation-tools-real-model/run-7X72Hg` 的 401，以及 `run-G7VTui` 的 8 项 HTTP 502 无法判定。明确选择受影响场景后的补跑为 `foundation-tools-real-model-rerun/run-AunCY8`，9/9 判断正确；最后再对修复后的构建完成上表完整 15 项验收。没有删除失败，也没有把首次 7/15 改成成功。未提供模型价格，费用保持 null。

收尾期间 Android 真机 `NAB0220331004941` 曾在线且已安装 Demo/Helper，但注册工具验收报 Helper response timeout，之后 ADB 只枚举到模拟器；失败及 cleanup complete 保留于 `foundation-tools-real-model-physical/run-uRHg7F`。iPhone Ha 能通过 CoreDevice 读取 Demo 安装信息，details 曾显示配对/局域网 tunnel，但 Vilox 准入时仍为 offline，两次尝试未进入设备动作，见同目录 `run-tzcpUo` 与 `run-7lbRia`。不能仅凭配对或一次 App 清单读取宣称自动化通道可用，也不能把 Android 超时猜成助手版本问题。指定 DevEco HDC 只枚举到鸿蒙模拟器，本轮新增能力不沿用历史三真机成绩。未修改系统设置、重装真机助手、切换账号或制作发行包。该历史轮次未覆盖同条件竞品对照、专用模型效果、跨宿主 TLS 和新真机 DOM；后续证据见当前实施记录。云厂商接入已排除于当前产品范围。

### 1.0.1 最终执行与原生身份合同

`runtimeIdentity` 默认核验完整 native-assets inventory 与真实字节，发布资产改变会使旧服务拒绝新执行。WDA 先验证 manifest/productFiles，再从会话私有 Products 副本启动；签名配置不进入通用发布身份，实际选中产品由 transport 保存并进入 Driver runtimeContext。Wright 在 prepare 与环境设置之后记录这些事实；未知 locale、未证明的后端、失败读回不授予缓存。严格回放保持 blocked，普通非缓存测试可继续。

`testInfo.attach` 绑定原 attempt，浮动/捕获失败仍归该测试所有，持久化结束前 fixture 不释放；teardown audit 只在清理预算有效时接受。shared listener 的公开 cleanup.retry 必须通过 owning pool 完成 Entry 状态关闭，再允许 successor；不能只停止 native worker 就报告 released。完整验收与人工门槛见 [DELIVERY_REVIEW](DELIVERY_REVIEW.md)。
