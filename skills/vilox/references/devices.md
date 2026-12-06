# 设备与 App

- `device.list` 不需要工作区,返回 `{devices, failures}`:`devices` 是
  `deviceId`、平台(`android/ios/harmony`)、`kind`(`physical/simulator/unknown`)、
  连接方式、系统版本、状态(`idle/running/needsPrepare/error`)、占用者
  `occupiedBy`、`proxy` 和抓包证书状态 `ca`;`failures` 是 adb、hdc、simctl、devicectl 等
  发现源各自的 `{platform, source, code, message}` 失败记录。设备数少或为空时
  先看 `failures`,不要当作没有设备。
- `device.connect` 配对连接无线设备:`platform` 必填;Android 用
  `address`+`pairingAddress`+`pairingCode`,Harmony 用 `address`,iOS 用配对后的
  CoreDevice 标识。`device.rename` 改显示名。
- `device.prepare` 准备所选设备;进度事件(type 为 `device.prepare`)从
  `engine.events`(CLI/SSE)读取,返回 `{ok, reason}`。
- `device.observe` 返回 `{screenshot(base64 JPEG), appId}`,`tree=true` 时附带
  界面树。`device.act` 直接操作:`action` 是
  `tap/swipe/type/key/longPress/back/home` 之一,用 `selector`(先匹配
  testTag/accessibilityId,再匹配可见文本)或 `x`/`y` 坐标,`type` 用 `text`,
  `swipe` 用 `to: "x,y"`。
- `device.screen` 返回实时画面地址 `{url, expiresAt, mode}`;`mode` 是
  `h264`(Android,scrcpy)、`screenshots` 或 `mjpeg` 之一,该地址不是证据。
  可用 `fps`、`maxSide` 限制帧率和尺寸。`device.logs` 返回设备日志 SSE 地址。
- `app.list/install/uninstall/launch/stop` 直接管理 App。`app.install` 的
  `path` 是工作区相对路径,`appId` 缺省时从安装包推断。

显式选择设备。未经用户授权,不要卸载 App、安装或改动证书、重启设备或覆盖其他
生产者占用的设备。
