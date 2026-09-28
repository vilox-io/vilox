# Vela CLI 与电脑端协议取舍及本地验证

日期：2026-09-28。范围：命令入口、目录会话、电脑端 daemon 协议；没有修改三端原生操作实现，没有运行手机任务，没有发布或提交。

## 采用什么，为什么

| 参考源码 | 采用 | 没有照搬 |
| --- | --- | --- |
| [mobilecli daemon/protocol.go](https://github.com/mobile-next/mobilecli/blob/main/daemon/protocol.go)（本地审计提交 03be42d41fb8173203498222f24325073fcdf04a） | JSON-RPC 2.0 信封、NDJSON、标准错误码；独立 screenshot 与设备参数 | 不是协议可互换；保留 Vela 持久连接及其回执。没有直接加入 cancel notification 和 stream.data |
| [agent-device](https://github.com/callstack/agent-device) 的 CLI / contracts | 具名会话、CLI/SDK/MCP 共用能力；明确区分 snapshot 与 screenshot | Vela 会话按真实当前目录隔离，不宣称和其 git worktree 作用域一样；不引入其自定义认证协议 |
| [mobilewright](https://github.com/mobile-next/mobilewright) 的 CLI | test 承担测试运行；通用 device/output 短参数 | 不因命名相近就宣称已有其 codegen、inspect 等全部能力 |

保留 Vela 的单设备写租约、快照引用有效性、动作回执、未知结果不自动重放。协议外观统一不能提高手机取树速度；原生链路的性能需要另行实测。

## 无模型的设备层

`vela devices` → `device list` → daemon `list` → 设备发现，无模型调用。`vela device snapshot/click/fill/swipe` 也直接执行明确指令，不调用 Jev/GPT。SDK、MCP 是调用入口，不是模型本身。

`vela test suite.json` 的明确步骤默认 `--agent off`；包含自然语言目标的用例才要求显式选执行策略。`vela task "目标"` 是工作台业务层入口，需要工作台服务，不代表独立设备层需要该服务。

## 命令

```sh
vela devices
vela device open tv.danmaku.bili -d SERIAL -s smoke
vela device snapshot -s smoke
vela device click --text 搜索 -s smoke
vela device screenshot result.png -s smoke
vela device close -s smoke
vela case validate suite.json
vela test suite.json -d SERIAL
vela device daemon start
vela device daemon stop
```

具名会话默认 default，按真实当前目录隔离。并行调用方使用不同名称。原始 SDK/MCP 会话使用 `--session-id`。同名会话已打开会拒绝新 open，不替换或选择其他设备。截图是独立命令，保存前验证 PNG 签名及 SHA-256，已有目标文件不覆盖。

不保留 device tap/run/prepare/serve/shutdown 命令别名；使用 click/batch/install/daemon start/daemon stop。SDK 的 `.tap()` 和低层动作 `tap` 保留准确的触摸语义。根 `vela run` 删除，测试入口为 `vela test`。输入含糊、校验入口误用均在执行前拒绝。

## 协议合同

- 电脑端：JSON-RPC 2.0 请求/响应格式 + Unix socket + NDJSON，Vela API 版本 3。
- SDK 先调用 info 核对 API 版本；不匹配或响应异常时拒绝后续设备方法。
- info 返回版本、方法列表和 wire 能力；参数与 MCP 共用 authoritative operations 定义。
- 标准错误：-32700 解析、-32600 请求、-32601 方法、-32602 参数；领域错误 -32000，附带领域 code、dispatched 和 retryable:false。
- 帧 id 匹配通信；操作 requestId 负责持久化回执与去重，两者不同。
- 当前 profile 不支持 notifications、JSON-RPC 批数组、流式通知。设备 batch 是有序动作，不是 JSON-RPC 批数组。
- request/response JSON Schema 由 `scripts/export-device-contracts.mjs` 从合同生成，位于 `packages/contracts/`。

### 原生通道、事件流、视频流分别处理

原生通道负责 Android Helper、iOS XCTest/WDA、鸿蒙自动化服务的实际通信。这轮没有重写这些通道，不表示它们可省略或已完美。

事件流有明确价值：工作台实时进度、长任务输出、页面变化订阅。基础单次命令不依赖它，也不依赖模型。当前没有实现统一 daemon 事件订阅；后续应明确 sessionId/requestId、事件序号、订阅取消、断线补读、背压及证据落盘合同。不能以有本地日志或工作台事件就宣称统一订阅协议已经实现。

视频流负载与控制/进度事件不同，保留独立媒体通道，不能把连续帧塞进所有设备 RPC 响应。已有预览与录像模块不等于完整统一流式协议。

## 本轮证据

- `npm run check` 通过。
- `npm test`：344 项，341 通过，3 跳过，0 失败。
- 新增真实子进程 CLI + 本地假驱动工作流：open/click/screenshot/close；跨目录拒绝、重复 open 拒绝、截图内容与防覆盖、校验入口防误执行。
- 原始 socket 请求覆盖 JSON-RPC 数字 ID、解析错误、旧格式、未知方法、无效参数、null 参数；失败没有触发设备动作。
- SDK 测试覆盖旧 API、矛盾响应、null 握手结果，确认只发送 info。
- 既有 CLI/SDK/MCP 共用 daemon 测试通过。
- `node scripts/verify-layer-packages.mjs`：两个包打包后安装到源码仓库外；SDK 导入、资源摘要、daemon 启停、MCP 13 个工具通过。不列出或操作真实设备。
- 请求/响应 Schema 已重新生成；CLI 帮助输出核对。
- 最终代码审查覆盖 CLI→会话→RPC→运行时，以及 SDK/MCP 和测试入口；`git diff --check` 通过。

日志位于本任务 `work/vela-cli-alignment/`。本轮只构建源码和库，未重新分发桌面 App，未验收真机速度。既有 Android 动态页面取树超时、iOS 签名准备、鸿蒙正式执行适配等未被本轮解决；不能宣称底座完美或全平台业务回归通过。
