---
name: vilox-testing
description: 使用 Vilox 在 Android、iOS 或 HarmonyOS 真机与模拟器上规划、探索、执行和回归移动 App 测试，并保留可核查证据。普通咨询、架构讨论、工具比较和静态代码审查不触发设备测试。
---

# Vilox testing

只在用户要求实际运行设备测试时使用。先确认所选工作区、App 和确切设备；不要用同型号的另一台设备替代。本文每个方法名、参数和返回形状都以 `contracts/schema.json` 的 `x-methods` 为准。

## 入口

CLI 统一为:

```sh
vilox <资源> <动作> --key value
vilox <资源> <动作> --json '{"...":"..."}'
```

命令名由契约方法名机械推导:点号变成空格,驼峰变成短横线,例如
`case.record.start` 是 `vilox case record start`、`mock.fromFlow` 是
`vilox mock from-flow`。布尔值写 `true`/`false`,数字直接写,数组和对象参数
直接写成 JSON。`vilox help` 或 `vilox help <资源> <动作>` 列出
每个方法的参数。需要工作区的方法必须显式指定:用 `--workspace WORKSPACE_ID`
或环境变量 `VILOX_WORKSPACE`,否则 CLI 直接报错。Engine 首次启动会创建默认
工作区(根目录 `~/.vilox/local`),用 `workspace.list` 拿到它的 ID。

MCP(`vilox mcp`,stdio)把同一批方法合并成 13 个工具,参数为
`{"action":"<动作>","workspaceId":"...","params":{...}}`,`action` 是方法名去掉
资源前缀的部分(例如 `device.list` 在 `vilox_device` 里是 `list`,
`case.record.start` 在 `vilox_case` 里是 `record.start`):

`vilox_workspace`、`vilox_device`、`vilox_app`、`vilox_case`、`vilox_run`、
`vilox_capture`、`vilox_mock`、`vilox_env`、`vilox_context`、`vilox_plugin`、
`vilox_task`、`vilox_model`、`vilox_engine`。

先调用 `workspace.list`;同一 MCP 连接复用最近一次传入的 `workspaceId`,直到
传入新值。`engine.events` 是 SSE 端点,不作为 MCP action 暴露;MCP 调用者用
`run.get` 轮询运行状态。设备列表每次实时读取,不要相信旧缓存。

## 设备与 App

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

## 用例

用例是工作区里的 `cases/**/*.vilox.ts`,沿用 `@vilox/test`。`requires` 是可选的
说明字段,不做运行校验。写给用户看的断言应来自需求、已有测试结论或用户口述;
代码只用于入口、选择器和 Mock 目标。

```sh
vilox case list
vilox case read --path cases/pause.vilox.ts
vilox case save --path cases/pause.vilox.ts --source "$(cat cases/pause.vilox.ts)"
vilox case check --path cases/pause.vilox.ts
```

`case.read` 返回 `{path, source, editable}`,只对顶层线性 `await` 调用附加
`steps`;含循环、条件或公共函数时 `editable=false`,走代码视图。`case.save`
接受完整 `source`,或接受 `steps`(线性步骤数组,保留文件头和测试标题重新生成
测试体),两者互斥。`case.check` 做类型检查并返回 `{ok, errors}`。

录制真实设备操作生成用例:

```sh
vilox case record start --device DEVICE_ID            # 返回 {recordingId, state}
vilox case record stop --recording-id RECORDING_ID    # 返回 {path, source, skipped}
```

`case record start` 可传 `path` 写入既有用例,或传 `fromStep` 先回放到某一步再接着录。
`case record stop` 的 `skipped` 列出未能转成步骤的动作及原因。

`case.qualify --path ... --device-ids '["ID"]'` 是一次 `kind=qualify, repeat=2`
的运行,不调用模型,返回 `{runId}`;验证结论以运行结果为准,不另存验证状态。
`case.baseline` 把某次运行某一步的截图存为用例基线;`case.history` 读用例的
git 历史或指定提交的内容;`case.delete` 删除用例文件。

## 运行与证据

```sh
vilox run start --cases '["cases/pause.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait
vilox run list
vilox run get --run-id RUN_ID
```

`run.start` 的 `cases` 是工作区相对路径,可追加 `#testName` 只跑文件中的一个
测试;`deviceIds` 每台设备每用例运行一格。可选 `repeat`、`scene`(运行期间激活的
Mock 场景)、`project`、`app`。返回 `{runId}`;CLI 加 `--wait` 会等到运行结束再输出。

`run.json`、`result.json`、每一步的 `steps.jsonl`、截图、失败或断言步骤的
界面树、设备日志和流量摘要都在 `runs/<runId>/`。状态只有
`queued/running/passed/failed/skipped/cancelled`。设备断开、抓包中断或读不到画面
都是 `failed`,不要伪造通过。

运行控制与复现:

- `run.cancel --run-id` 取消;`run.step --run-id --action pause|continue|next`
  暂停、继续或单步。
- `run.rerun --run-id` 重跑失败格,或用 `cells`(`[{caseId, deviceId}]`)指定格,
  返回新 `{runId}`。
- `run.triage --run-id --cell-id` 汇总失败格的证据(截图、界面树、日志、流量)
  供定位。
- `run.export --run-id` 导出 `.vilox.zip` 复现包,`run.import --file` 导入。

回归只跑已有用例不需要确认。新写用例或新 Mock 先给用户看计划;用户确认后再
保存和运行。失败时读取失败格步骤、截图、界面树、日志和流量,不要无依据重跑未知输入。

## Mock 与抓包

- `capture.start/stop/flows/flow/ca` 管理抓包。
- `mock.list/save/delete/select/scene/fromFlow` 管理 `mocks/` 文件规则。
- `env.get/set/hosts` 管理环境和抓包域名白名单。

`capture.start --device DEVICE_ID` 返回 `{proxy}`,即该设备抓包端口的代理地址。
`capture.flows` 列出流量摘要(可用 `deviceId`、`query` 过滤,`sinceSeq` 增量轮询);
`capture.flow --flow-id` 读单条流量的解码报文;`capture.ca` 不带 `deviceId` 时
返回 CA 文件路径,带 `deviceId` 时按平台安装或交付 CA 并返回 `{file}`,
Android/iOS 另含 `installed`。抓包中的流量由 Engine 推送 `capture.flow` 事件
(CLI `vilox engine events` 或 SSE 读取),事件数据只是摘要,不含报文 body。

抓包使用系统代理和 Vilox CA。CA 只有一张,装一次永久有效,Engine 不会删除设备
上的 CA;证书和私钥以 `vilox-ca.pem`、`vilox-ca-key.pem` 保存在 Engine 状态
目录。安装是一次性的显式操作:`capture.ca --device-id` 在 Android/iOS 模拟器上
直接安装(Android 先比对设备上同位置的证书,一致就不再推送),在 Android 真机上
把证书推到 `/sdcard/Download` 供手动信任,在鸿蒙上传到 Download 并打开证书管理;
iOS 真机需用户在设备上自行安装。`capture.start` 和运行用例不会安装证书。代理
路径按平台:

- Android(模拟器和真机):Engine 自动设置系统代理。
- iOS 模拟器:抓包期间临时切 Mac 系统代理,结束或关闭时恢复。Mac 入口只解密
  `captureHosts` 和当前环境 `hostsOverrides` 中的域名;两者都为空时不解密 HTTPS,
  其他流量经原系统代理直通,原代理为空时直连。
- HarmonyOS 模拟器:Engine 在抓包期间用 `hdc rport` 建立固定端口反向映射,
  结束或关闭时撤销;在 WLAN 代理中填 `127.0.0.1:<端口>`。
- HarmonyOS 真机和 iPhone 真机:在 WLAN/Wi-Fi 代理中手动填 Mac 局域网
  IP 加端口。

`device.list` 的 `ca` 就是这台设备的证书状态:`status=ready` 已安装、
`needs_setup` 未安装、`unknown` 无法检测,`basis` 给出检测依据。检测只读、不
root、不安装:

- Android:仅当 adb 已经是 root 时读 `/data/misc/user/0/cacerts-added/<hash>.0`
  并与 `vilox-ca.pem` 比对;AndroidCAStore 对用户证书的可见性未文档化且随版本
  不一致,执行器没有可靠依据,未 root 时为 `unknown`。
- iOS 模拟器:只读宿主机上的模拟器信任库
  `~/Library/Developer/CoreSimulator/Devices/<UDID>/data/private/var/protected/trustd/private/TrustStore.sqlite3`,
  用证书 SHA-256 查 `tsettings`;文件不存在或查询失败为 `unknown`(`simctl keychain`
  本身只能添加或重置)。
- iOS 真机、鸿蒙:没有只读的信任库查询(`SecTrustCopyAnchorCertificates`/鸿蒙
  证书管理查询不向普通执行器开放),为 `unknown`。

用到抓包的格(mock 规则、`captureHosts`、环境 `hostsOverrides`、`requires`
声明 `network`,或运行中调用 `net.*`)在开始前若目标是 `needs_setup`,该格直接
失败为 `CA_NOT_INSTALLED`,并在原因里给出 `vilox capture ca --device-id <id>`;
`unknown` 不拦。Studio 设备页显示同一状态,未安装时提供"安装证书"按钮,效果
等同 `capture.ca`。

`device.list` 中每台的 `proxy.address`、`proxy.hint`、`proxy.mode`
(`automatic/mac_system/manual`)给出应填地址和提示。

Mock 规则文件在 `mocks/<host>/<规则名>.mock.json`,场景在 `mocks/scenes.json`。
当前场景只有一份,修改后立即作用于所有已抓包设备。`mock.fromFlow` 从一条
真实流量生成规则;`mock.select` 在当前场景里为规则选响应(`responseId` 为
null 停用该规则);`mock.scene --action save|activate|delete` 管理场景。
运行中的用例用 `context.net.mock(规则名, 响应名)` 声明的规则只在本格优先,
结束即撤销。

`env.hosts` 不带参数读当前抓包域名白名单,带 `hosts` 整体替换。

## 模型、任务与知识

- `model.get` 读模型设置(连接列表 `connections` 和绑定 `bindings`,API key 永不
  返回,只有 `apiKeySet` 布尔);`model.set` 可更新 `provider`、`baseUrl`、`model`、
  `apiKey`、`apiKeyEnv`、`reasoning`(`none/minimal/low/medium/high/xhigh/max`)。
- `task.plan` 从文本、外部引用(`issue`,如 `PROJ-123` 或链接)或 MR 起草测试任务,`task.start --task-id` 启动
  (计划引入新用例或新 Mock 规则时要求 `confirm: true`),`task.get/list` 查看。
- `context.sources` 列出已声明的协议、代码和知识来源;`context.search` 搜索,
  `context.read --ref` 读具体引用;`context.publish` 把测试结论发布为知识条目。
- `engine.status` 读 Engine 状态;`engine.stop` 停止 Engine。

## 结果汇报

汇报实际 `runId`、状态、失败步骤与证据路径;区分静态检查、构建、安装、设备执行、
网络验证和业务结论。设备或权限不可用时明确列出阻塞,不要改用另一条执行路径。
