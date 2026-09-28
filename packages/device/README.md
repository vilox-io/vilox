# Vela 设备库

Vela 的独立设备执行底座，包名 `@vela/device`。负责设备发现、会话、界面观察、定位、操作和证据；测试用例、广告规则、Mock、模型决策和业务验收由上层负责。

## 三种入口，同一个运行时

| 入口 | 调用方式 | 用途 |
| --- | --- | --- |
| CLI | `vela device …` | 终端、编码 Agent、CI |
| SDK | `@vela/device` | TypeScript / JavaScript 程序调用 |
| MCP | `vela device mcp`，服务名 `vela-device` | AI 工具调用设备能力 |

CLI、MCP 和 SDK 使用同一套 `operations.ts` / `runtime-contract.ts` 协议，通过本地 Unix socket 连接运行时。无需打开桌面工作台。当前包为本地私有包，没有发布到 npm。Android helper 经 `npm run stage:device` 校验源码及 SHA-256 后纳入包。iOS 签名构建不随包分发，使用显式 `VELA_DEVICE_ASSETS`（包含 ios-wda/）或 `MTEST_IOS_WDA_ROOT` 指向本机构建；以下命令由根工作台包提供；仅安装设备 SDK 不注册额外命令。源码运行可用 `node dist/cli.js device …`。

```sh
npm run build:device

vela device list
vela device open tv.danmaku.bili -d SERIAL -s smoke
vela device snapshot -s smoke
vela device click -s smoke --text '搜索'
vela device fill -s smoke --class android.widget.EditText --value '中文测试'
vela device swipe -s smoke --direction up
vela device screenshot result.png -s smoke
vela device history -s smoke
vela device close -s smoke
```

CLI 会话名默认是 `default`，按运行目录的真实路径隔离；以上命令应在同一目录执行。不同并行任务用不同 `-s NAME`；同名活动会话不会被悄悄替换。SDK/MCP 返回的真实会话 ID 使用 `--session-id ID`。截图默认写 `screenshot.png`，存在同名文件时拒绝覆盖。`-d` / `--device` 指定设备；`--json` 显式选择 JSON（默认），`--format text` 便于人工阅读。

`vela device daemon start|stop` 管理本地服务；一般无需手工启动。`vela device batch --session smoke --file actions.json` 执行一组设备动作，`vela test suite.json -d SERIAL` 执行测试用例，`vela task "目标"` 启动工作台业务任务；这三种语义分别处理。

新工作空间默认为 `~/.vela/device-runtime`。优先级：`--home` > `VELA_DEVICE_HOME` > `VELA_HOME/device-runtime` > 默认目录。没有旧命令、旧包名或旧工作空间环境变量的回退。

SDK 示例：

```ts
import {openDeviceSession} from '@vela/device';

const session = await openDeviceSession('/absolute/private/device-workspace', {
  deviceId: '明确选择的设备', appId: 'tv.danmaku.bili', owner: 'my-test',
});
try {
  await session.snapshot();
  await session.locator({text:'下载', within:{text:'目标卡片'}}).tap();
  await session.locator({text:'下载中'}).wait({state:'visible'});
} finally {
  await session.close();
}
```

## 库接口

- 主入口：`openDeviceSession`、会话与定位器 API，以及 `deviceDoctor` / `prepareAndroidDevice`。
- `/client`：共享运行时协议客户端。
- `/protocol`：请求、快照、动作、回执和设备类型。
- `/selectors`：可在浏览器使用的选择器、树定位与 `evaluateCondition` 状态判定，无设备 IO；Wright 共用此判定。
- `/cli`：统一 `vela` 命令调用的设备子命令处理器，也导出 `serveDeviceMcp` 供独立 MCP 集成。
- `/integration`：工作台录制、流预览及驱动扩展 API。现有业务录制会话仍使用此入口和共享租约；新回归使用根 SDK。尚未宣称所有业务会话均已进入 daemon。

```sh
vela device doctor --platform android
vela device install --device SERIAL
vela device doctor --platform ios --kind simulator
```

`doctor` 只检查宿主机条件，不控制手机；`install` 明确安装 Android 助手，先获取同一设备租约。安装完成不代表无障碍或取树已通过；系统权限由使用者开启。iOS 准备仍需 Xcode 构建和签名，鸿蒙执行未接通时明确返回不支持。

## 当前平台实现

| 平台 | 当前代码路径 | 验收边界 |
| --- | --- | --- |
| Android 真机 / 模拟器 | 自有 AccessibilityService + 常驻 LocalSocket；默认 ARTEMIS 适配树采集；快照绑定动作与 Unicode 填充 | 默认助手失败会显式报错，不自动切至系统 UIAutomator。动态页面取树仍有待解决超时，见复核报告 |
| iOS 真机 / 模拟器 | 自行构建、随产品维护的 WebDriverAgent 源码适配，通过 XCTest 查询和操作；simctl 管理模拟器及录像 | 需要 Xcode 和构建产物；真机另需签名、信任与 USB 转发。实现存在不代表所有设备或哔哩哔哩业务验收通过 |
| 鸿蒙 | HDC 发现和能力声明；官方 UiTest 常驻扩展已有隔离原型 | 产品执行适配仍标为 `not_implemented`，不能把原型测量说成正式支持 |

iOS 构建入口为 `node scripts/build-ios-wda.mjs`；所需构建产物及设备条件以该脚本和运行时诊断为准。SDK 的设备能力不等于代理、PB、Mock 等业务能力。

## 执行合同

- 同一台设备只有一个写者。CLI、SDK、MCP 和上层业务共享设备租约。
- 控件引用绑定快照；旧引用、目标歧义、前台变化、几何变化会被拒绝。目标可以按 role、文本、类型或容器定位，不强制依赖 App 提供 ID。
- `visible` 与 `actionable` 分开；批量操作等待唯一、可操作且稳定的目标。树不完整不能证明元素不存在。
- 取树和截图按需选择；返回树范围、完整性与截图坐标信息。不是系统原子快照，不伪造一致性。
- 同一请求 ID、同一内容返回原回执；同 ID 不同内容拒绝。动作结果未知时不自动重放。
- 原生操作超时但尚未返回时保留设备占用。取消不会撤销已经派发的动作；后续步骤停止。
- 恢复重新观察，不重放；进程重启不复活旧控件引用。journal 写入失败时不派发新动作。
- CLI 退出不关闭显式会话；没有会话和在途请求时，daemon 默认空闲 5 分钟退出。
- CLI 退出码：0 完成、2 拒绝/输入错误、3 结果未知、4 连接/服务错误。操作派发成功不等于业务测试通过。

广告工作流与独立运行时目前共享设备原语和租约，但尚未宣称所有业务会话已迁移到 SDK。实际证据和剩余问题见[底座复核](../../docs/foundation/FOUNDATION-REAUDIT-20260928.md)。

## 电脑端通信协议

CLI、SDK 与 daemon 使用 JSON-RPC 2.0 请求/响应格式，经本机 Unix socket 传输 NDJSON。`info` 返回 Vela API 版本（当前 3）、方法和传输能力；SDK 先核对版本，再允许设备操作。旧版服务明确拒绝，不自动降级。

```json
{"jsonrpc":"2.0","id":"rpc-1","method":"list","params":{}}
```

这是 Vela 的请求/响应协议配置：暂不支持 notification、JSON-RPC 批请求数组或流式通知。`batch` 是有序设备动作方法；连接支持多个在途请求。JSON-RPC 的 `id` 用于匹配一次通信，操作参数中的 `requestId` 用于持久化回执及去重，两者不能混用。

标准解析/请求/方法/参数错误使用 -32700、-32600、-32601、-32602；运行时领域错误使用 -32000，并返回 `data.code`、`dispatched`、`retryable:false`。动作是否完成仍以回执为准。通信失败不自动重发动作。Android Helper、iOS XCTest/WDA、鸿蒙原生接口不因此改变，也不宣称本协议与 mobilecli 或 agent-device 可以互换。

取舍依据和验证见[CLI 与协议对齐记录](../../docs/foundation/VELA-CLI-PROTOCOL-20260928.md)。

## 本轮生命周期修正

`cancel` 同时取消当前操作的后续动作和当时已排队的请求；取消后显式提交的新请求仍需满足会话可用与恢复条件。原生调用未返回时不释放设备占用。SDK 并发 `close()` 共享一次关闭请求，关闭期间拒绝新操作。

等待返回完整视图（最多 3000 个节点），避免 500 个节点的紧凑视图丢掉已定位控件。超过完整视图预算的目标仍会被引用校验拒绝，不绕过可见引用合同执行。
