# Mobile Next 精华补充：实现与验收边界

2026-09-25。承接 [首轮交付](DEVICE_UPGRADE_DELIVERY.md) 和 [源码审计](MOBILE_NEXT_SOURCE_AUDIT.md)。沿用当前 Codex GPT 实施；未提交或推送 Git。保留此前工作和失败证据。

## 本轮补进产品的能力

| 能力 | 用户可用的行为 | 边界 |
| --- | --- | --- |
| 嵌套定位 | `within` 接受外到内最多 8 层容器；检查器可生成卡片内唯一选择器 | 每层必须唯一，不以索引或第一个匹配掩盖歧义 |
| 指定区域滚动 | 批量步骤 `scroll_to` 在指定列表内滚动并稳定找到目标，再由后续步骤点击 | 截止时间、滑动上限、连续两次无进展即停；前台变化、取消、重复目标拒绝 |
| 键盘与裁剪 | 语义点击取控件与滚动视口的交集，再避开已识别的键盘窗口 | 不是通用遮挡识别；树缺失或自绘复杂覆盖仍需视觉证据 |
| 受控恢复 | 检查器“重新连接并核对现场”、MCP `mtest_recover_device` 共用会话恢复；检查冻结 App 版本、代理和前台 | 重新观察后仍需核对业务后置条件；不重放结果未知的动作、不自动重启目标 App；iOS 只重连存活 Runner 的 socket，Runner 退出要求新运行；Binder 卡死可能仍需人工恢复 |
| 跨工作空间设备互斥 | 同一 Mac 的新版 MTest 工作空间共享设备租约，防止两个运行同时控制一台设备 | 旧版本不认识新租约；不能和旧版运行混用；不是跨主机集群锁 |
| Android WebView | 发现同 App、同 UID 子进程；显式逐层进入同源 iframe 和 open Shadow DOM，核对 URL、唯一性、布局和内外层命中 | 只限开放调试的 WebView；跨域 frame、closed shadow、iOS DOM 不支持；变换过的 iframe 保守拒绝 |
| iOS 模拟器预览 | 展开检查器才读取；同一运行的多个查看者合并采集并短暂缓存，结束后移除临时文件 | 按需 simctl 截图，与录像独立；不宣称共享编码或与上游流式预览等性能 |
| 界面反馈 | 运行中可恢复连接、刷新现场；预览明确显示不可用原因 | 当前预览不作为历史检查时刻的判定证据 |

设备库仍独立于广告规则、Mock 和知识检索；OOPS/现有查询的职责没有复制到新索引。设备层变强不等于业务预期自动正确，广告验收继续要求需求依据、Mock 命中、请求响应和界面/曝光证据。

## 调用示例

```json
{
  "type": "scroll_to",
  "container": {"description": "mtest-list"},
  "selector": {"text": "下载", "within": [{"description": "mtest-list"}, {"description": "卡片30"}]},
  "direction": "up",
  "maxSwipes": 10,
  "timeoutMs": 20000
}
```

`scroll_to` 的方向是手指滑动方向；它返回找到的稳定观察，不自动点击。后续 `tap` 仍进行新鲜度与目标身份检查。

```json
{
  "type": "fill",
  "targetId": "从 list 返回的唯一目标",
  "expectedUrl": "https://example.test/",
  "rootPath": [{"kind": "frame", "selector": "#content", "expectedUrl": "https://example.test/content"}],
  "selector": "#name",
  "text": "测试内容"
}
```

## 来源区分

参考本地审计的 mobile-mcp、mobilewright、mobilecli 及 DeviceKit 源码快照（提交号见源码审计）。MTest 实现自有协议与库，不把这些项目作为运行依赖，也不承诺完整 API 兼容。

补充纠正：mobilecli 的 **iOS 模拟器**预览来自 DeviceKit MJPEG，录像使用 simctl，本身也是两条路径；不能把它的真机 Broadcast H264 方案和模拟器混为一谈。依据 `devices/simulator.go:696–735`。MTest 本轮按需预览并非等同 MJPEG 流。

## 验证与未完成范围

- TypeScript 147 项：146 通过、1 项既有跳过、0 失败；类型检查、独立设备库编译、Web/网络构建和 Go 测试通过。
- Android 与 iOS **模拟器**自有诊断 App 并行运行：Android 45 张卡片中定位第 30 张，3 次滑动后点击并回读“已选择 30”；重连后现场保持。Shadow DOM 和同源 iframe 中文填充回读通过，重复目标拒绝。
- iOS 模拟器两个预览消费者、树读取，以及仅重连通信后前台与控件保持的实测通过；本轮用户确认仅有模拟器，因此 iOS 真机签名、安装、通信保持未验证。
- 打包产物关键模块、网页和助手与工作区逐文件一致；以隔离工作空间启动新版 App，确认进程和 API，浏览器实际展开 iOS 模拟器预览，显示当前帧及独立采集说明；最终包点击恢复入口，进度/禁用反馈出现，新观察与 `recovery_observed` 事件均确认成功。独立验收会话已关闭。
- 证据：`artifacts/essentials-followup/`。失败过程保存在事件日志中；初次 simctl 将 `-` 当文件名导致预览失败，修为运行自有临时文件并清理后重新验证。另一次复测发生点击前目标移动拒绝，以及诊断脚本安装超时；失败均保留，安装预算改为 120 秒后最终并行复测通过，未放宽动作身份校验。
- 父任务直接审阅定位、滚动、恢复、租约、WebView、采集与界面接入。修复预览临时目录清理、未知动作恢复门禁、iframe 外层覆盖检查和预览错误反馈。打包界面实测发现重启 iOS Runner 会改变前台，修为只重建通信连接；新增 Runner 已失效时不自动创建替代进程的测试，并补上重连按钮进度提示与重复点击保护。
- 本轮不是哔哩哔哩广告全场景验收；iOS 代理/PB Mock、iOS WebView DOM、鸿蒙执行、真实多手机压力回归以及 ARTEMIS/AndroidWorld 可比较基准仍未完成。不能宣称已吸收所有平台能力或达到某个基准分数。

新版包：`releases/essentials-followup-20260925/mac-arm64/MTest.app`。本地未签名开发包，非公证分发版；旧版包与用户数据保留。
