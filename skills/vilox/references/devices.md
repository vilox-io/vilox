# 设备与 App

- `device.list` 不需要工作区,返回 `{devices, failures}`:`devices` 是
  `deviceId`、平台(`android/ios/harmony`)、`kind`(`physical/simulator/unknown`)、
  连接方式、系统版本、状态(`idle/running/needsPrepare/error`)、占用者
  `occupiedBy`、运行占用 `occupiedRun`、当前用例 `occupiedCase`、准备状态
  `ready`、`proxy` 和抓包证书状态 `ca`;`failures` 是 adb、hdc、simctl、devicectl 等
  发现源各自的 `{platform, source, code, message}` 失败记录。设备数少或为空时
  先看 `failures`,不要当作没有设备。
- `device.connect` 配对连接无线设备:`platform` 必填;Android 用
  `address`+`pairingAddress`+`pairingCode`,Harmony 用 `address`,iOS 用配对后的
  CoreDevice 标识。`device.rename` 改显示名。
- `device.prepare` 准备所选设备;进度事件(type 为 `device.prepare`)从
  `engine.events`(CLI/SSE)读取,返回 `{ok, reason}`。
- `device.observe` 查选择器用 `projection: "tree"`。需要画面用 `pixels`（默认），同时需要两者用 `combined`。
  `screenshot` 是 Base64 JPEG。树可用时一并查看 `physicalSize` 和 `treeComplete`。仅在 `treeComplete=true`、
  确定命中一个节点且没有未知候选时才能确认唯一。设备未被运行占用时 `source=live`；被 run 占用时不再抢
  设备端 UI 读取槽，返回最近一次已校验执行证据帧并标 `source=run-evidence`、`stale=true`
  及 `observationId/runId/casePath/caseId`。执行中还没有证据帧会返回
  `DEVICE_OBSERVATION_EXECUTING`，含义是“设备正在执行用例，暂时没有可展示的执行证据快照”。
  `stale=true` 只能作为参考，不能当成实时事实驱动高风险动作。`device.act` 直接操作:`action` 是
  `tap/scroll/swipe/type/key/longPress/back/home` 之一,用 `selector`(先匹配
  testTag/accessibilityId,再匹配可见文本)或 `x`/`y` 坐标,`type` 用 `text`,
  `scroll` 用容器 `selector` 和手指方向 `direction`，`swipe` 用 `to: "x,y"`。
- `device.screen` 返回 `{url, expiresAt, mode, evidence}`，使用 WebSocket 查看实时画面。
  `mode` 在 Android 上为 `h264`（scrcpy），其余平台为 `screenshots`，协议还允许 `mjpeg`。
  `evidence` 恒为 `false`。需要留证时读取运行步骤中归档的截图。
  WebSocket 先发模式，二进制消息由 4 字节大端 JSON 头长度、UTF-8 头和原始载荷组成。
  `inputWidth/inputHeight` 是同帧输入像素尺寸，缺失或为零时仅可查看。
  H.264 在 `session` 时清空解码状态，在 `config` 后等 `key` 再解码。
  可用 `fps`、`maxSide` 限制帧率和尺寸。`device.logs` 返回设备日志 SSE 地址。
- `app.list/install/uninstall/launch/stop` 直接管理 App。`app.install` 的
  `path` 是工作区相对路径,`appId` 缺省时从安装包推断。

显式选择设备。未经用户授权,不要卸载 App、安装或改动证书、重启设备或覆盖其他
生产者占用的设备。
