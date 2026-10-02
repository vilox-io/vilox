# CMP 自动化入口（2026-10-01 本地统一接入）

本页是 cmp search、cmp reward、cmp vod、cmp comment 当前编码会话的唯一推荐 CLI/MCP 接入说明。业务范围保持哔哩哔哩；四个场景共用包导入、设备租约、冻结用例、操作、截图、日志与版本回归接口，三卡曝光点击链不是场景限制。

**当前交付已接回原 MTest 插件和 `READY/vela`。** 已验收的运行代码发布到仓库 `release/host/` 下独立固定目录，包含新 workbench/device/Wright 代码；复用现有 Vela 内嵌 Node 和原生资源。运行入口不依赖测试 `stage3-artifacts`，也不要求使用 `vela-cmp`。既有 Mac 桌面包及其历史设备验收不是本次重新构建的产物。CLI/MCP 通过合成夹具和真实 stdio/HTTP 验证，**不代表四个 CMP 场景的真实包业务验收已经完成**。

## 1. 使用已有 MTest 插件与原 vela 入口

已更新原插件 `mtest-mobile@mtest-local` 到 `0.3.0+codex.20261001`。插件源在 `/Users/aeatho/plugins/mtest-mobile`，通过 `codex plugin add mtest-mobile@mtest-local` 安装，缓存由 Codex 生成。原 `.mcp.json` 现在指向 `READY/vela`，继续使用 `/Users/aeatho/.mtest`；不需建立另一个插件或逐个会话填写新路径。

直接调用当前已安装的 MTest `vela_*` 工具。若已打开的会话仍只有旧工具目录（没有 `vela_claim_task` 或 `_taskClaimToken`），重连/刷新该插件后再执行；安装更新不能据此宣称每个在途会话已经热切换。也可从安装配置读取相同 CLI/home 调用，不要绕过版本校验或另起同 home 的替代服务。

需要 CLI 时，继续使用原入口：

```sh
VELA='/Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/work/vela-enterprise-goal/READY/vela'
CASE_HOME='/Users/aeatho/.mtest'
"$VELA" --home "$CASE_HOME" mcp
# 已有同版本后端时会附着；单次 CLI 操作也使用同一个 home。
# "$VELA" --home "$CASE_HOME" call OPERATION --file /absolute/private-input.json
```

每个会话持有自己的 work/task/claim；同设备仍受机器租约约束。需要隔离工作空间时可显式使用独立 home，不能悄悄换目录丢掉原证据。MCP 自建后端在 EOF／SIGTERM／SIGINT 时清理自身资源；附着 MCP 不关闭现有后端。CLI/MCP 现在检查后端实际 runtime 指纹，不能只因 API 版本相同就接入旧代码。

## 2. 显式选择当前会话执行，而不是托管 worker

实际 MCP 工具是 **`vela_start_work`**，对应 CLI/API `work.create`。新工作省略 `executionMode` 仍为 **managed**，可能启动托管 worker；`authorizeTaskTools:true` 不等于当前会话模式。安全的纯设计输入（不选择设备，不安装或启动 App）：

```json
{
  "projectId": "ACTUAL_PROJECT_ID",
  "goal": "当前会话明确的 CMP 要求",
  "planOnly": true,
  "captureNetwork": false,
  "executionMode": "external",
  "authorizeTaskTools": true
}
```

external 从 work 传到 mission、每阶段 task、规划执行／恢复、继续验证、复测、candidate 回归及 fast replay。同一工作的继续操作不得换模式；显式新回归／复测可选择模式，未指定继承原任务。external 阶段先保持 pending，等待当前会话领取，不启动另一个模型或子代理，不后台轮询或自动重新分配。

使用 `vela_tasks`／`host.tasks` 找到本 work 的当前 task，再以 `vela_claim_task`／`host.claim` 领取：

```json
{"taskId":"CURRENT_TASK_ID","executor":"cmp-search / 当前编码会话"}
```

只有一个领取者成功。回执中的 `taskClaimToken` 仅返回一次，任务读取只含哈希／标签／状态。managed task 不能领取；已领取 external task 不能再 start。独立 prepared task 要先 `host.start`（`taskId`、`authorizeTaskTools:true`）；external 的 start 只授权，不启动 worker。

领取后每项任务操作都携带 `_taskId`、`_taskClaimToken`，包括读取、source/image、session 和完成提交。例如 `vela_read_source`／`source.read`：

```json
{"_taskId":"CURRENT_TASK_ID","_taskClaimToken":"PRIVATE_TOKEN_FROM_CLAIM","sourceId":"SOURCE_FROM_TASK"}
```

API 为同服务 `POST /api/call`，Bearer 使用工作空间服务令牌，正文为 `{"method":"source.read","input":上述对象}`。服务令牌不同于任务 token。私密输入文件限制权限，不把任何 token 写进共享日志、源码、清单或报告。

也可运行任务专用 MCP：在同一入口／home 设置 `MTEST_TASK_ID` 和 `MTEST_TASK_CLAIM_TOKEN`；它只发布该阶段目录并自动绑定凭据，后端不可达时不会另起替代服务。**每个后续阶段都是新 task，必须重新领取，不能复用上阶段 token。**

`vela_complete_task`／`host.complete` 提交服务器已保存的 analysisId、suiteIds、scenarioIds、runIds、summary 和凭据。服务器仍执行来源／项目／阶段／运行归属、冻结预期、selected-build admission 和确定性 verdict 校验，不能以调用者的 `passed` 覆盖失败。完成关闭新调用、等待已接纳操作和所属 session 清理后才释放阶段；清理失败保留阻塞证据与可重试 owner，不以新任务掩盖旧资源。

取消／服务关闭／重启撤销 claim。中断的 external task／mission 阻塞，保留 authoritative task-owned run 和已知失败，设备不能在 cleanup.failed 时转给新工作。**不自动过期、重新分配或重放未知动作。** 失败关闭保留原 listener／home 租约，只允许现有窄范围的认证读取／资源恢复操作；新的工作、任务和 session 仍拒绝。核对原现场、pending/outcome 和 cleanup，按现有确认／清理协议恢复，再重试关闭，不能以重启规避。

## 3. 导入明确的新老包并绑定执行

1. `bilibili.configure` 配置当前会话自己的源码 worktree：Android targetId=`android`，iOS=`ios`。不混用 search、reward、vod、comment 的源码，也不以旧 APK 代表最近源码。
2. `vela_import_app_build`／`app.build.import` 分别导入旧包和新包，保存各自回执 id、完整 hash、app/platform/version。Android 为 `bilibili-android` 和 `.apk`；iOS 为 `bilibili-ios` 和 Simulator `.app`。

```json
{"projectId":"bilibili-ios","path":"ABSOLUTE_SIMULATOR_APP.app"}
```

导入独立暂存。Android 校验暂存 APK 字节哈希与清单身份；iOS Simulator .app 来源不得含符号链接，校验全部文件、目录和权限哈希。iOS 要求明确 bundle/version/executable，且每个架构是 IOSSIMULATOR Mach-O；不收 IPA、真机或 Catalyst。导入本身不安装、不启动、不清数据。

3. `vela_start_work`／`work.create` 指定实际设备、`buildId`（参考旧包）、`candidateBuildId`（待测新包）与原要求，并显式 external。下面是实际执行的结构示例，**不是本轮已运行的业务用例**：

```json
{
  "projectId":"bilibili-ios",
  "goal":"按当前会话已冻结要求，在相同条件下对照新老包",
  "device":{"id":"EXACT_BOOTED_UDID","name":"OBSERVED_NAME","platform":"ios","kind":"simulator","status":"device"},
  "buildId":"OLD_IMPORTED_BUILD_ID",
  "candidateBuildId":"NEW_IMPORTED_BUILD_ID",
  "sourceIds":[],
  "captureNetwork":false,
  "executionMode":"external",
  "authorizeTaskTools":true
}
```

源用例、期望和 Mock 数据在运行前固定；build selection 与冻结业务期望分开保存。期望身份只能来自已验证导入回执及其内容，不接受调用者自拟 binding。work→mission→task→每个 session，以及继续／复测／candidate／fast replay 均保持独立选择；未选择 candidate 的回归不得偷偷继承参考包。完成和比较校验不可变 admission，剥掉或伪造 owner/contract/binding 不能得到通过或可比证据。

**每例 admission 的证明范围：** 先获得机器设备租约，再只读核对身份；不符或证明不可用时，在资源恢复、文件准备、capture/proxy、launch 和动作之前阻塞，并保留预期／实际及清理归属。Android 明确当前 user、唯一 monolithic package path，围绕有界 SHA256 读取核对路径／stat／版本／user 稳定性；同 versionCode 但不同 APK 必须拒绝。**split APK、歧义、多路径、哈希失败均拒绝，不降级为版本号证明。** Android 证明 admission 时安装 APK 字节；iOS 证明安装 executable 字节，**不是全部已安装 bundle resource 字节证明**。这不是阻止运行中 OS／人工绕过租约替换包的保证。后续 case 与既有 recovery 重新核对；recovery 在 reconnect 前后保持同强度，未知动作不重放。

4. `vela_work`／`work.get` 保存 workId、reference/candidate missionId、runId/checkId、场景哈希与原 verdict。每个检查点使用它实际引用的截图／时序、日志和网络证据，不以末帧替代前面检查点。参考任务完成后 candidate 可衔接同条件回归；已有冻结参考可用 `vela_regress_work`／`work.regress`。
5. 结束以 `session.finish`／`session.cancel`／`work.pause` 等待所属资源清理，确认 cleanup 完成才换设备上的下一个场景。

## 4. 平台、视觉和业务限制

| 能力 | Android 模拟器 | iOS 模拟器 |
| --- | --- | --- |
| 新老包 | monolithic APK 回执与 installed APK SHA256 admission | Simulator .app 全量导入，installed executable SHA256 admission |
| UI／截图／视频 | 原生树、受保护动作、冻结检查点证据 | XCTest／WDA、受保护动作、冻结检查点证据 |
| 日志 | 明确主进程，近期／有界 follow | 明确主进程，近期／有界 follow |
| App 数据文件 | 显式准备，有界 list/read/上传/下载/mkdir/remove | 明确 simctl data 容器，同一有界契约 |
| HTTP／HTTPS／PB／Mock | 已有网络通道；实际解码、Mock 命中和业务归属是前提 | **尚不支持**；网络／Mock 要求保持阻塞 |
| 安装数据 | 不清数据；前提由用例明确 | 不清数据；前提由用例明确 |

**当前主机视觉裁决仍待完成：** external 保留截图／时序证据，但没有已授权的同主机视觉 verdict 接口。visual 保持 `inconclusive`／`visual_review_required`，变化画面的版本比较保持 `review_required`；不会暗中调用 Codex reviewer，也没有注入 passed 的接口。当前会话可审阅证据，但人工描述不能冒充系统通过。视频质量、真实时序连续性不由本轮合成夹具证明。

日志始终 `complete:false`，空日志不能证明曝光、点击、奖励或事件未发生。文件传输不保证并发 App 写入的原子快照。iOS 的模拟器系统／显示／语言地区／主题／字体记录不替代业务前提或 App 内设置。Android USER 测试 CA 已在历史轮次移除；新 home 不等于可信 HTTPS 环境。必须先证明实际代理／证书／解码前提，不把空流量当通过，不自动改变信任。

| 会话 | 尚需冻结与验证 | 当前材料限制 |
| --- | --- | --- |
| cmp search | 同卡型／Mock／下载阶段／心跳，跳转、click／MMA 的真实归属及逐条待运行项 | 最近修复的 Android／iOS 新产物未齐，旧 APK 不代表最新源码 |
| cmp reward | DD ON/OFF、实际奖励／兑换、播放恢复与对应上报 | 实际新老包和业务现场未验收 |
| cmp vod | 普通／品牌／动态暂停、Host／播放器生命周期、inactive／零几何、退出重进 | 最近源码不能以早前 Android 包替代 |
| cmp comment | 固定用例，click 的 action_progress_time／playing_aid／video_duration_time／comment_scene | 该会话仍在工作；这里不修改其源码或占用活动设备 |

真实 Bilibili iOS Simulator `.app` 仍未取得；历史 Demo 派生夹具证明工具链，不证明 CMP 业务。本轮没有真实设备/模拟器 install/launch、模型调用、原生构建、桌面部署或四场景新老包验收。广泛广告覆盖、耐久／故障矩阵、同条件上游 P95、method-aware transport deadlines 和完整桌面业务仍不在本轮接受范围。

## 5. 指纹与证据

当前入口清单：`../work/vela-enterprise-goal/READY/release-ready.json`（绝对路径与上述 VELA 同目录），包含最终源码／输出／launcher／内嵌 runtime 指纹、普通文件依赖解析、检查命令与结果，不含 token。本轮统一接入记录：`../work/vela-unified-entry-20261001/`；既有三项底层收尾复核仍见 `../work/vela-cmp-closure-20261002/final-parent-review.md`。

此前底层回归为 168/168；统一入口新增版本不匹配拒绝用例，TypeScript 检查及发布候选入口的 169/169 项回归通过。已从实际安装缓存启动，验证默认 home、新工具目录、external 独占领取、带凭据 CLI 读取与 EOF 清理。exact-launcher 测试覆盖工具目录、external planOnly pending/零 worker、claim/凭据、CLI 同后端读取、EOF/信号及附着/独立 peer 存活。strong identity 和 cleanup 由合成 driver、fake Android SDK 和有界系统导入工具夹具验证，不是硬件/业务接受。当前 GPT 已完成最终源码、测试证据及交付入口复核；本地提交信息见当前入口清单。

`READY/release-ready.json` 记录当前 CLI/MCP 发布；原桌面发布收据及临时 CMP 入口收据保存在历史记录中，`READY/acceptance.json` 仍只对应原 Mac 交付。更广验收继续在 ACCEPTANCE-LEDGER 中保留。
