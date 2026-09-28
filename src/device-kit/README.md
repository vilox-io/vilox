# @mtest/device-kit

MTest 自有设备控制库。向上只暴露设备发现、App 启动、界面观察、操作和录像；测试用例、Mock 和业务结论仍由 MTest 管；设备租约、独立会话与动作回执由设备运行时管理。库源码不导入 MTest 的业务模块。

- `devices()` 发现 Android 真机/模拟器、已启动的 iOS 模拟器及鸿蒙线索；只有可执行的设备标为 `device`。
- `driverFor(device)` 创建 Android 或 iOS 模拟器 Driver。Android 取树默认只使用 MTest 常驻助手与系统 UIAutomator；Goblin/Portal 仅可由显式的外部采集器适配启用，不会自动借用；iOS 由 MTest 自有 XCTest runner 取树与触摸，`simctl` 管理模拟器及录像。普通语义观察可只取树，视觉检查才取截图。
- `observe({tree,screenshot})` 返回统一 `Observation`，包括来源、尺寸、控件、可选截图与时间；`act(action,observation)` 拒绝过期或身份不匹配的动作。iOS 语义点击还会复查当前树与坐标，坐标点击会对比新截图。
- `startCapture(sink,runId)` 使用调用方的 `CaptureSink` 保存证据，因此库不依赖 MTest `Store`。

从 MTest 根目录执行 `npm run build:device-kit` 可独立编译库并生成声明文件。iOS 模拟器还需 `npm run build:ios-helper` 和 Xcode；打包后的 runner 路径由 `MTEST_IOS_HELPER_PRODUCTS` 提供。iOS 真机、iOS 代理与 Mock 尚未支持，`driverFor` 会明确拒绝不可执行的设备。

## 定位与执行

`SelectorSchema` 支持精确身份、标准 role 和明确的 `within` 容器（或外到内最多 8 层容器）。`waitForTarget` 提供有界稳定等待，`selectElements` 保留所有匹配；不会自动选第一个。`Observation` 区分树完整性、采集范围、截图像素和操作坐标，`Element` 保留父节点与三态可用/可见/选中等状态。

Android 自有助手支持快照绑定动作及 Unicode 填充；无助手时只使用明确支持的系统操作。iOS 模拟器用自有 XCTest RPC；不依赖 mobile-next、Appium 或 WDA。`WebViewAction` 当前支持 Android 已开启调试的主进程及同 UID 子进程 WebView；`rootPath` 可明确进入 open Shadow DOM 或同源 iframe，不注入应用。`videoPreview` 读取当前运行共享录制流的最新帧；系统 FFmpeg 可用时启用共享流，否则保留原录制路径。iOS 模拟器通过 `devicePreview` 按需截图，与录像独立；多个查看者合并采集。运行和机器级设备租约由 device-kit/lease 提供，现有 MTest 测试会话也使用同一租约。

`scrollToTarget` 在明确容器内有界滚动，遇到上下文变化、歧义、连续无进展或取消时停止。`targetRect` 计算滚动裁剪和已知键盘窗口外的可操作范围。会话层 `session.recover` / `mtest_recover_device` 重连后核对冻结 App 身份和新观察，不重放未知动作；业务后置条件仍须验证。详细契约与边界见 `docs/MOBILE_NEXT_ESSENTIALS_FOLLOWUP.md`。


## 独立设备运行时（0.2）

`runtime.ts` 是没有广告、Mock、模型或项目数据库依赖的会话执行内核。`daemon.ts` 在当前 Mac 用户私有目录下提供 Unix socket 服务；CLI、MCP、SDK 共用它。普通用户仍使用 MTest 界面，不要求学习命令行。

从 MTest 根目录构建后，可实际使用：

```sh
node dist/cli.js device help
node dist/cli.js device capabilities
node dist/cli.js device list
node dist/cli.js device open --device SERIAL --app tv.danmaku.bili --owner my-test
node dist/cli.js device snapshot --session SESSION_ID
node dist/cli.js device snapshot --session SESSION_ID --image --since SNAPSHOT_ID
node dist/cli.js device act --session SESSION_ID --file action.json --request unique-action-1
node dist/cli.js device history --session SESSION_ID
node dist/cli.js device close --session SESSION_ID
node dist/cli.js device shutdown
```

`action.json` 使用实际观察返回的引用：

```json
{"snapshotId":"实际快照ID","action":{"type":"tap","ref":"实际控件引用"}}
```

独立设备包的入口是 `src/device-kit/dist/device-cli.js`，安装该包后对应 `mtest-device`。MTest 包安装 CLI 后对应 `mtest device`。本次没有修改全局 PATH 或 MCP 配置。

SDK：

```ts
import {openDeviceSession} from '@mtest/device-kit/sdk';
const session = await openDeviceSession('/absolute/private/device-workspace', {
  deviceId: '明确选择的设备', appId: 'tv.danmaku.bili', owner: 'my-test',
});
try {
  const screen = await session.snapshot();
  await session.locator({text:'下载', within:{text:'目标卡片'}}).tap();
  await session.locator({text:'下载中'}).wait({state:'visible'});
} finally {
  await session.close();
}
```

MCP 启动命令是 `node dist/cli.js device mcp --home /absolute/private/device-workspace`。工具包含设备/能力/会话查询、open、snapshot、image、act、wait、batch、recover、cancel、close、history。没有替用户注册全局 MCP，也没有创建模型连接。

### 行为合同

- 会话明确设备和允许的 App；同一设备由统一机器级租约保护。现有 MTest 业务会话与新运行时互斥，不能同时控制。
- 完整观察与精简输出分开；`filteredElements`、`omittedElements`、`treeComplete`、`treeScope` 各自说明范围。截图是否获得由 `screenshotState` 声明。
- 元素 ref 绑定快照，不因节点索引或后端 ID 变化自动指向其他控件；旧快照、未暴露引用、过期时间均拒绝。
- 相同请求 ID 和 JSON 内容返回原回执；不同内容复用 ID 拒绝。动作结果未知不自动重试。
- `visible` 与 `actionable` 不相同；批量点击等待可操作且稳定的唯一目标。树不完整不能证明不存在。
- 批次中断返回已完成步骤。取消、预算耗尽、歧义后不派发下一动作；已派发动作不声称可撤销。
- 原生调用超时但尚未返回时，继续保留设备占用。新调用与释放被拒绝，防止旧调用仍在运行时另一个任务接管。
- 恢复重新观察、不重放动作；进程重启后的旧会话不能复活旧引用，未完成回执标为 unknown。
- journal 写入失败时不派发新动作；回执写入失败时要求核对状态。截图读取校验路径、会话和内容哈希。
- 无会话、无在途请求时，独立 daemon 默认 5 分钟空闲退出；有设备会话则保留。CLI 退出不自动终止显式创建、供下一条命令继续使用的会话。

### 当前平台边界

Android 和 iOS 模拟器接既有 MTest Driver。iOS 真机和鸿蒙列在能力矩阵中，但仍明确标为 not_implemented；没有伪造同等支持。Android 深层服务/流媒体改造及各平台实际效率仍需要设备验证。此次只使用本地模拟驱动、Unix socket 和真实 CLI/MCP 进程验证协议与控制，不操作手机。

MTest 当前广告测试 HostSessions 仍保留原业务生命周期；它与新运行时共享设备驱动原语和租约，但没有宣称已整体迁移到新的设备会话 API。迁移业务会话是后续明确的集成项，不能借此绕过现有 Mock、账号和证据合同。

## CLI 0.3 execution interface

The standalone entry is `node dist/device-kit/device-cli.js`; root CLI accepts the same arguments after `device`. No global installation is implied.

```sh
mtest device open --device SERIAL --app tv.danmaku.bili --timeout 10000
mtest device tap --session SESSION --text '下载' --within '{"description":"卡片1"}'
mtest device fill --session SESSION --class android.widget.EditText --value '中文测试'
mtest device clear --session SESSION --class android.widget.EditText
mtest device swipe --session SESSION --direction up
mtest device tap --session SESSION --text '搜索' --expect '{"text":"结果"}'
mtest device run --session SESSION --file plan.json
mtest device snapshot --session SESSION --format text
mtest device close --session SESSION
```

CLI JSON now wraps the underlying RPC result in `{version:1,command,status,sessionId,requestId,result}`. SDK/MCP still receive the original operation receipts. Exit codes: 0 completed, 2 rejected/invalid, 3 unknown, 4 service failure. Unknown outcomes must be inspected through history/recovery, never automatically retried. Only explicit `--expect` establishes its requested state; dispatch alone is not a test verdict. CLI, SDK, MCP and daemon validate against `operations.ts`. Opening waits up to `startupTimeoutMs` for a usable initial tree after a single launch. Runtime protocol is 2.

Source-backed design and adoption limits: `docs/CLI_REFACTOR_SOURCE_AUDIT.md` in the MTest repository.
