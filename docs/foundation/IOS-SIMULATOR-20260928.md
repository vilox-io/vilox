# iOS 模拟器底座验收 · 2026-09-28

本轮使用 iPhone 18 Pro / iOS 27 模拟器 `C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4`。调用路径为共享 runtime → IosDriver → 仓库内 WebDriverAgent / XCTest，未使用模型，也未操作真机。WDA 固定源码版本为 `478b4ef00be2b9dcc12805418fa6e9911c9db51b`。

模拟器没有哔哩哔哩，因此使用 MTestBridgeHost 验证操作合同、系统设置列表验证滑动；没有修改系统设置。这是设备底座诊断，不是哔哩哔哩广告业务验收。

## 实测结果

| 检查 | 结果 |
|---|---|
| 最终代码操作诊断 | 8/8：取树、禁用控件拒绝、点击后文字变化、中文/特殊字符输入、替换、清空、过期引用拒绝、截图 |
| 连续热会话取树 | 100/100 请求成功；外部计时 P50 245.3 ms / P95 307.4 ms，不含截图 |
| 最终代码连续滑动 | 4/4，前后可见文字或位置独立确认变化；整步 2786.3、2619.0、2706.2、2882.2 ms |
| 清理 | 本轮四个普通 session 均 closed，runtime 正常 shutdown；profiling session 由脚本独立关闭 |

取树的 100 次采样在本轮修改之前完成：本次未更改 observe 实现，但不能把它写成修改之后重跑的采样。最终代码重新完成了上述八项诊断和四次滑动，并人工查看截图确认页面状态。

计时由主机 `performance.now()` 包围 SDK/RPC 调用，包含传输、处理、运行时证据写入。滑动计时是 batch 整步，包括内部动作前后观察；独立的事后页面核对不计入。热会话数字不包含启动 Runner。不同页面、不同树范围不可直接与 Android 对比。

## 发现并修复

原先把通用 `durationMs` 传入 WDA `dragfromtoforduration`。检查固定上游的 `FBElementCommands.m` 后确认，该参数控制拖动前的按住时间，而非移动时长。改为 WDA 已有的 W3C `/actions`，用 touch pointerDown → 带 duration 的 pointerMove → pointerUp 表达滑动。边缘坐标限制在 viewport 内。

IosDriver 明确承诺派发前验证当前上下文，复用共享 runtime 的合同，省去坐标滑动前的一次重复取树；driver 仍读取新树并检查前台 App 和显示尺寸。没有取消上游动画等待，也不自动重发未知结果的手势。

同一模拟器的分段实测：整步从 5362.2 ms 降到 2688.1 ms，手势请求从 3223.8 ms 降到 1316.0 ms。修改前四次整步为 5.21–5.55 秒，修改后四次为 2.62–2.88 秒。这是小样本诊断，不是通用性能保证。

## 检查与边界

- 主线程检查最终源码差异、runtime 的上下文验证合同及固定 WDA 路由实现。
- iOS driver + runtime 针对性测试 29/29 通过；新增滑动时长语义、坐标边界与尺寸变化拒绝测试。
- `npm run build:ts`、`npm run check`、`npm run build:device-kit`、`git diff --check` 通过。
- WDA 尚未提供可证明未截断的树完整性证据，仍如实返回 `treeComplete:false`。不能据此可靠断言某控件不存在，也不能声称完整树能力已验收。
- 本轮未验证 iPhone 真机、哔哩哔哩业务、旋转矩阵、长时运行或异常恢复。
- 修改仍在工作区，没有新增提交或推送。

## 原始证据

任务根目录 `work/mtest-ios-acceptance-20260928/` 保存：

- `diagnostic-results-final.json`：最终八项操作结果及截图路径。
- `observation-100.json`：取树采样及完整性限制。
- `scroll-results.json`、`scroll-results-final.json`：修复前后四次滑动。
- `profile-before.json`、`profile-after.json`：实际 WDA 路由分段计时。
- `focused-tests.log`：针对性测试日志。
- `sessions-final.json`、`shutdown-final.json`：释放记录。

手机画面和运行产物留在任务目录，不纳入源码。
