---
name: vilox-testing
description: 使用 Vilox 在 Android、iOS 或 HarmonyOS 真机与模拟器上规划、执行和回归移动 App 测试,并保留截图、界面树、日志、流量和运行结果。普通咨询、架构讨论、工具比较和静态代码审查不触发设备测试。
---

# Vilox testing

只在用户要求实际运行设备测试时使用。先确认所选工作区、App 和确切设备;
不要用同型号的另一台设备替代。

## 入口

CLI 统一为:

```sh
vilox <资源> <动作> --key value
vilox <资源> <动作> --json '{"...":"..."}'
```

MCP 把同一批方法合并成 13 个工具,参数为
`{"action":"<动作>","workspaceId":"...","params":{...}}`:

`vilox_workspace`、`vilox_device`、`vilox_app`、`vilox_case`、`vilox_run`、
`vilox_capture`、`vilox_mock`、`vilox_env`、`vilox_context`、`vilox_plugin`、
`vilox_task`、`vilox_model`、`vilox_engine`。

先调用 `workspace.list`;选择工作区后,同一连接自动补 `workspaceId`。没有项目时
Engine 使用 `~/.vilox/local`。设备列表每次实时读取,不要相信旧缓存。

## 设备与 App

- `device.list` 返回 `deviceId`、平台、类型、连接状态和占用者。
- `device.prepare` 准备所选设备;进度从 `engine.events` 读取。
- `device.observe`、`device.act` 用于查看和直接操作;`device.act` 支持
  `tap/swipe/type/key/longPress/back/home`。
- `device.screen`、`device.logs` 返回实时 MJPEG/SSE 地址。
- `app.list/install/uninstall/launch/stop` 直接管理 App。安装包必须是本机真实路径。

显式选择设备。未经用户授权,不要卸载 App、改代理/证书、重启设备或覆盖其他生产者。

## 用例

用例是工作区里的 `cases/**/*.vilox.ts`,沿用 `@vilox/test`。`requires` 是可选的
说明字段,不做运行校验。写给用户看的断言应来自需求、知了测试结论或用户口述;
代码只用于入口、选择器和 Mock 目标。

```sh
vilox case list
vilox case read --path cases/pause.vilox.ts
vilox case save --path cases/pause.vilox.ts --source "$(cat cases/pause.vilox.ts)"
vilox case check --path cases/pause.vilox.ts
```

`case.read` 只对顶层线性 `await` 调用返回 `steps` 和 `editable=true`;含循环、条件或
公共函数时走代码视图。`case.save` 可直接保存草稿;`case.qualify` 是一次
`kind=qualify, repeat=2` 的运行,不调用模型,不另存验证状态。

## 运行与证据

```sh
vilox run start --cases '["cases/pause.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait
vilox run list
vilox run get --run-id RUN_ID
```

`run.start` 每台设备顺序执行;`run.json`、`result.json`、`steps.jsonl`、截图、
界面树、`device.log` 和 `flows.jsonl` 都在 `runs/<runId>/`。状态只有
`queued/running/passed/failed/skipped/cancelled`。设备断开、抓包中断或读不到画面
都是 `failed`,不要伪造通过。

回归只跑已有用例不需要确认。新写用例或新 Mock 先给用户看计划;用户确认后再
保存和运行。失败时读取失败格步骤、截图、界面树、日志和流量,不要无依据重跑未知输入。

## Mock 与抓包

- `capture.start/stop/flows/flow/ca` 管理抓包。
- `mock.list/save/delete/select/scene/fromFlow` 管理 `mocks/` 文件规则。
- `env.get/set/hosts` 管理环境和抓包域名白名单。

抓包使用系统代理和 Vilox CA。Android 由 Engine 自动设置系统代理;HarmonyOS
模拟器由 Engine 在抓包期间建立固定端口反向映射,结束或关闭时撤销,在 WLAN
代理中填 `127.0.0.1:<端口>`;
HarmonyOS 真机和 iPhone 真机在 WLAN/Wi-Fi 代理中填 Mac 局域网 IP 加端口;
iOS 模拟器在抓包期间临时使用 Mac 系统代理,结束时恢复。`device.list` 的
`proxy.address`、`proxy.hint` 给出应填地址和提示。

当前场景只有一份;修改后立即作用于所有设备。运行中用例用
`context.net.mock(规则名, 响应名)` 声明的规则只在本格优先,结束即撤销。

## 结果汇报

汇报实际 `runId`、状态、失败步骤与证据路径;区分静态检查、构建、安装、设备执行、
网络验证和业务结论。设备或权限不可用时明确列出阻塞,不要改用另一条执行路径。
