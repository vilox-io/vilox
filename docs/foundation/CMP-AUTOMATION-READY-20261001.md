# CMP 自动化入口（2026-10-01）

当前交付优先服务 cmp search、cmp reward、cmp vod、cmp comment 的 Android／iOS 新老包验证。四个场景使用同一套包导入、设备租约、冻结用例、操作、截图、日志和回归接口；三卡曝光点击链仅是一条历史验收样例，不是场景限制。业务范围保持哔哩哔哩。

本页是当前使用说明。底层验收、业务包条件和未完成的广泛产品验收分开记录。真实对应源码的新老包尚未齐备，不能据基础夹具或旧 APK 宣称四个场景业务通过。

## 其他会话直接调用

固定启动入口：`/Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/work/vela-enterprise-goal/READY/vela`。它使用此次隔离 Mac 包自带的 Node、JS、网络 worker 和原生资源。使用显式工作目录，每个会话保存自己的任务／用例／证据；同一设备仍共享机器租约，有其他会话持有时会拒绝。

```sh
VELA='/Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/work/vela-enterprise-goal/READY/vela'
CASE_HOME='/Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/work/vela-enterprise-goal/READY/homes/cmp-search'
"$VELA" --home "$CASE_HOME" ui --no-open
```

首条命令保留在独立终端会话；其他调用使用相同 CASE_HOME。另三个工作目录分别取 `homes/cmp-reward`、`homes/cmp-vod`、`homes/cmp-comment`。可用设备由 `"$VELA" --home "$CASE_HOME" devices` 查询；选择实际 ID，不选择列表中的真机。

已打开的 Codex 会话可以立即用上述 CLI。其已加载的旧 MCP 工具不会自动增加新工具。新 MCP 配置示例为下列结构；这是显式选用示例，没有修改已安装插件。

```json
{
  "command": "/Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/work/vela-enterprise-goal/READY/vela",
  "args": ["--home", "/Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/work/vela-enterprise-goal/READY/homes/cmp-search", "mcp"]
}
```

MCP 具有 `vela_import_app_build`、现有 work／回归／操作／截图工具及此次文件、日志工具。任务内仍按 analyze／plan／variants／discover／run 授权；包导入只在工作空间入口提供，不给分析或规划任务安装权限。

CLI 调用统一为 `"$VELA" --home "$CASE_HOME" call OPERATION --file /absolute/input.json`。下面 JSON 中的大写字段必须换成当前会话核实过的实际值。

1. `bilibili.configure` 配置当前会话的源码目录。Android `targetId` 为 `android`，iOS 为 `ios`；必须选择当前会话的正确 worktree，不能混用 search、reward、vod、comment 源码。

```json
{"targetId":"ios","repositoryPath":"ABSOLUTE_CURRENT_WORKTREE"}
```

2. 分别对旧包和新包调用 `app.build.import`，保存各自回执的 `id`、完整 `hash`、包身份和版本。

```json
{"projectId":"bilibili-ios","path":"ABSOLUTE_SIMULATOR_APP.app"}
```

Android 使用 `bilibili-android` 和 `.apk`。iOS 只接受 Simulator `.app` 目录，必须有明确 bundle／版本／可执行文件身份和每个架构的 IOSSIMULATOR Mach-O；不接收 IPA、真机或 Catalyst 产物。源包不能含符号链接；导入独立暂存并校验完整目录／文件／权限哈希。导入不安装、不启动、不清数据。

3. `work.create` 提交明确设备、旧包 buildId、新包 candidateBuildId 和原要求。源用例、期望及 Mock 数据必须在运行前固定。

```json
{
  "projectId":"bilibili-ios",
  "goal":"验证当前会话已确定的 CMP 行为，并在相同条件下对照新老包",
  "device":{"id":"EXACT_BOOTED_UDID","name":"OBSERVED_NAME","platform":"ios","kind":"simulator","status":"device"},
  "buildId":"OLD_IMPORTED_BUILD_ID",
  "candidateBuildId":"NEW_IMPORTED_BUILD_ID",
  "sourceIds":[],
  "captureNetwork":false,
  "authorizeTaskTools":true
}
```

工作进入等待当前 AI 主机时，用 `host.tasks`／`host.task` 读取已准备任务，在本会话完成其分析、规划或执行。CLI 调用需要带该任务的 `_taskId`；任务 MCP 使用 `MTEST_TASK_ID` 绑定同一已启动服务。读取 contracts 的所需部分，遵守服务器允许的阶段方法，不绕过冻结用例或直接编造期望。原任务完成后 candidateBuildId 自动衔接同条件回归；已有完整参考任务也可用 `work.regress`。

4. `work.get` 保存 workId、参考与待测 missionId、所有 runId／checkId／场景哈希及原始 verdict。每个检查点使用它实际引用的截图／视频、日志与网络证据，不能以末帧代替前面检查点。

5. 结束时 `session.finish`／`session.cancel` 或 `work.pause` 等待所属资源清理；确认 cleanup 完成后才轮到同设备下一个场景。查询未确认结果、检查原现场、撤销原资源后再决定恢复；未知动作或传输不能重放。

## 平台和验收范围

| 能力 | Android 模拟器 | iOS 模拟器 |
| --- | --- | --- |
| 新老包 | APK 身份／哈希导入，设备租约下安装并回读版本 | Simulator .app 全量导入，租约下安装并回读版本及可执行文件哈希 |
| UI／截图／视频 | 原生树、受保护动作、冻结检查点证据 | XCTest／WDA、受保护动作、冻结检查点证据 |
| 日志 | 明确主进程的近期／有时长上限 follow | 明确主进程的近期／有时长上限 follow |
| App 数据文件 | 显式准备，list/read、完整上传／下载、mkdir/remove | simctl 明确 data 容器，同一有界文件契约 |
| HTTP／HTTPS／PB／Mock | 已有网络通道；实际解码与 Mock 命中是前提 | 尚不支持此网络通道，网络要求必须保留为阻塞 |
| 安装数据 | 安装不清数据，原前提由用例明确 | 安装不清数据，原前提由用例明确 |

日志始终 `complete:false`；空日志不能证明曝光、点击、奖励或其他事件未发生。文件读取和传输不承诺对并发 App 写入的原子快照。安装回读不符会停止，不自动等待或重试。iOS 环境记录来自实际模拟器的系统／主显示／语言地区／主题／字体查询，不替代业务前提和 App 内设置检查。

Android USER 测试 CA 已在上一轮结束时移除；不要把新工作目录当成已受信任。真实 HTTPS 验收需先证明当前代理／证书／解码前提，未满足时不得把空流量当通过，也不得自动改变信任。

## 四个会话各自还需什么

| 会话 | 要冻结的业务条件和证据 | 当前材料限制 |
| --- | --- | --- |
| cmp search | 同卡型／Mock／下载阶段／心跳，跳转、click／MMA 真实归属；逐条覆盖审计中尚待运行项 | 最近修复的新 Android／iOS 产物未齐；旧 APK 不能代表最新源码 |
| cmp reward | DD ON／OFF、实际奖励／兑换、播放恢复、对应上报 | 本地源码提交后的实际新老包和业务现场尚未验收 |
| cmp vod | 普通／品牌／动态暂停，Host／播放器生命周期、inactive／零几何、退出重进 | 最新未提交源码不能以早前 Android 包替代 |
| cmp comment | 当前会话的固定用例，尤其 click 的 action_progress_time／playing_aid／video_duration_time／comment_scene | 该会话仍在工作；这里不修改其源码或占用其活动设备 |

iOS 真实 Bilibili Simulator `.app` 仍未取得。此处的 iOS 新老包安装验证使用明确的 Demo 派生基础夹具和自有临时模拟器，证明工具链，不证明任何 CMP 业务。

当前验收证据和分发指纹见 `/Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/work/vela-enterprise-goal/READY/release-ready.json` 及 `/Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/work/vela-enterprise-goal/READY/acceptance.json`。本地文件 API、日志与三平台基础报告见同项目 `work/vela-enterprise-goal/app-files/public-push-integration/`；历史失败全部保留。广泛广告覆盖、长耐久／故障矩阵、同条件上游 P95、完整桌面业务仍在 ACCEPTANCE-LEDGER 中保留，未作为这次四会话入口的前置条件。
