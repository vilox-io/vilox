# CLI、MCP、SDK 的接口一致性分析

日期：2026-10-21（本地时间）。Vilox 审查基线为 `main@47946cacdb0947d398cb0ee8cbd2ec7d450cd236` 加本轮已有版本元数据修改。本文件是设计分析，**尚未实施这里建议的接口调整**。

## 判断

同一操作应统一领域、动词、参数含义、结果和错误语义。CLI 的空格、RPC 的点号、MCP 的下划线和 SDK 的方法调用可以不同。没有必要让用户记住 `open/stop` 与 `launch/terminate` 两套表示同一个 App 操作的词；也不能只统一名字而遗漏能力或绕开同一执行 owner。

App 终止、控制会话关闭、测试取消和 Engine 退出是不同操作。元素点击、键盘按键与 Home／音量硬件按钮也必须分开。比如 agent-device 的 `press @e12` 是元素操作，旧 Vilox `vilox_press` 是硬件按钮，不能因为单词一样就当成同一能力。

## 上游固定源码对照

远程 HEAD 检查和逐路径 SHA256 见 [本轮来源清单](CLI-MCP-SDK-CONSISTENCY.sources.json)。以下是选定调用链的审查，不是全仓审计、上游运行或性能验收。

| 项目 | 实际设计 | 对 Vilox 的意义 |
| --- | --- | --- |
| [agent-device](https://github.com/callstack/agent-device/blob/9935ef51c2e9c06c15b009bbd1cf66ba35afee5c/docs/adr/0008-command-descriptor-registry.md) | 描述登记派生 CLI、目录与 MCP 元数据；MCP 调用同一 command surface。允许明确标注部分运维命令不暴露 MCP。 | 采用同一操作定义派生入口的原则；Vilox 已有 authoritative schema，不再新建一套重复登记框架。 |
| [Mobile Next MCP](https://github.com/mobile-next/mobile-mcp/blob/c659f8ee34873a832adea7daca9c69172d887e70/src/mobile-device.ts#L233-L251) / [mobilecli](https://github.com/mobile-next/mobilecli/blob/31e0f7d1ba4d088d945c35aabc90ea8d2a34345c/commands/registry.go) | MCP `mobile_launch_app` → `launchApp` → CLI `apps launch`，终止、安装、卸载同样沿平台工具调用。 | 字符串不用逐字相同，操作词义和执行链必须对应。 |
| [Mobilewright](https://github.com/mobile-next/mobilewright/blob/9f5db7b0a9a84b505b493d96c1d7d84fd0da1d3d/packages/driver-mobilecli/src/driver.ts) | SDK 的 `launchApp/terminateApp/installApp/uninstallApp` 接到底层同类 RPC。 | 绑定设备的 SDK 可省重复参数，但不能变成另一份平台实现。 |
| [Appium MCP](https://github.com/appium/appium-mcp/blob/85ae0c7702f4f752fa7eeb5f0f329326aee7ff1b/src/tools/app-management/app.ts) | `appium_app_lifecycle` 一个工具携带 activate、terminate、install、uninstall 等 action，继续调用驱动。 | 一个 action 一个工具并非行业硬性规则；Vilox 应根据易发现性和语义选粒度。 |
| [Maestro](https://github.com/mobile-dev-inc/Maestro/blob/028c18b9ce7441c117f161da4dfe8007e46fa61d/maestro-cli/src/main/java/maestro/cli/mcp/McpServer.kt) | MCP 的 `run` 解析 YAML 后交给既有 Orchestra，另有设备、截图和检查工具。 | 高层任务入口可以复用测试引擎，但不能据此删除调试所需的基本能力。 |
| [Midscene](https://github.com/web-infra-dev/midscene/blob/049af95f2fc10c25a4ac404fe79c4715bd036451/packages/shared/src/agent-tools/tool-generator.ts) | ActionSpace 派生工具，CLI 继续复用 handler；当前文档已宣布退役 MCP，最后包含 MCP 的版本为 1.9.8。 | 吸收操作定义复用。Vilox 的 MCP 有明确使用需求，不跟随删除。退役事实见[固定文档](https://github.com/web-infra-dev/midscene/blob/049af95f2fc10c25a4ac404fe79c4715bd036451/apps/site/docs/en/mcp.mdx)。 |
| [idb](https://github.com/facebook/idb/blob/2b55c11ed9e1ccd80de46a76f5b470b6c0d29321/idb/cli/commands/app.py) / [uiautomator2](https://github.com/openatx/uiautomator2/blob/bad641e7a8614836833f11ee9a4e07fec1c151c3/uiautomator2/agent_cli/commands.py) / [Airtest](https://github.com/AirtestProject/Airtest/blob/d729c631d2032521be1e2168a249a2a89d79af2a/airtest/core/api.py) | CLI／API 的命名各有习惯，均继续交给既有 client／平台设备方法。 | 复用真实平台操作，不把测试框架的术语当成唯一规范；未据这些文件声称它们都有 MCP。 |
| [iCTRL](https://github.com/OpenMinis/iCTRL/blob/874f528759b1b977971a06cc4a3594d169eb77b9/iCTRLKit/RPCMethod.swift) | RPCMethod 描述 `launch_app/activate_app/terminate_app` 等方法并导出 schema。 | 共享 schema 有价值；选读 RPC 并不能证明其 CLI／MCP 完全一致。 |
| [iphone-use](https://github.com/leeguooooo/iphone-use/blob/642f5255959e6050e288167ee15791efb87ace68/crates/mcp/src/server.rs) | `phone_apps/phone_screen/phone_install_app/phone_run_steps`；实时和流程可复用步骤表示，安装不确定时要求查状态。 | 兼顾基本操作和流程组合；未知结果不能靠再次安装来掩盖。其 registry.rs 是流程登记，不误称为工具登记。 |
| [MobileRun](https://github.com/droidrun/droidrun/blob/301856138c6edeb2ae692bfab85b279ace520e59/mobilerun/agent/tool_registry.py) | Agent 工具有名称、schema、函数与 capability 过滤；选读的 MCP adapter 是外部 MCP 客户端。 | 可以借鉴能力过滤，不能据 adapter 文件宣称存在设备 MCP 服务端。 |

另取回了 playwright-mcp 的 README；其当前实现位置在 Playwright 主仓库。这里只作为目录线索，不计入这轮实现调用链审查。

## Vilox 当前事实与退化

实际来源：[`engine/cmd/vilox/main.go`](../../engine/cmd/vilox/main.go)、[`contracts/schema.json`](../../contracts/schema.json)、[`worker/src/index.ts`](../../worker/src/index.ts)；历史比较为 `03b19da` 中 CLI、MCP 和 `packages/device/src/applications.ts`。

| 能力 | 旧入口 | 当前状态 |
| --- | --- | --- |
| App 启动／终止 | CLI `device open/stop`；MCP `vilox_launch/vilox_terminate` | Wright 有 `app.launch/terminate`，原生输入也有对应动作；没有同等易用的当前 CLI／MCP 基本操作入口。 |
| App 列表／独立卸载 | CLI `device apps/uninstall`；MCP `vilox_apps` 等旧管理入口 | 当前公共合同缺少对应完整产品操作。不能把其他平台工具支持算成当前 Vilox 支持。 |
| 安装 | 旧 device 安装入口 | 当前存在测试生命周期安装路径，不能等同于已交付独立的 CLI／MCP 安装体验。 |
| 观察／基本交互 | 原 snapshot、设备动作 | 有 Engine manual.open/observe/input/close 和 SDK 输入；当前 MCP `permits` 排除了 `control.manual`，不能声称 AI 可直接完整使用这些能力。 |
| 按键／旋转等 | 旧硬件按钮等入口 | 当前 key 是平台受限能力，不能代替 Home／音量，也不能声称全平台旋转设置已完成。专用双击／长按 API 也不能以通用 gesture 代替交付声明。 |

当前 CLI 主要为 status、devices、workspaces、rpc、run、report、cancel、export、exec、mcp 等命令。`rpc` 是底层调用入口，不能作为缺少产品命令的解释。

当前 MCP 从合同生成名字，但 `permits` 主要只开放 view、受策略控制的 `verification.submit` 及可选 freeze；`s.actions` 虽被填充，在所审入口未被消费。因此不能只改一个名称或配置开关就声称基本控制恢复。`report.brief` → `create_fix_brief` 还有单独的命名例外。

## 建议落地边界（待实施）

| 统一语义 | RPC 建议 | CLI 建议 | MCP 建议 | 已绑定 SDK 上下文 |
| --- | --- | --- | --- | --- |
| App 列表 | `app.list` | `vilox app list` | `app_list` | 按需暴露设备管理，不强塞进 test context |
| 启动 | `app.launch` | `vilox app launch` | `app_launch` | `app.launch(...)` |
| 终止 | `app.terminate` | `vilox app terminate` | `app_terminate` | `app.terminate(...)` |
| 安装 | `app.install` | `vilox app install` | `app_install` | 复用生命周期安装操作 |
| 卸载 | `app.uninstall` | `vilox app uninstall` | `app_uninstall` | 明确为设备管理能力 |

这些是建议名称，当前不要照表当成可执行命令。会话关闭、run.cancel、Engine 管理另有各自语义；不保留旧命令别名作为兼容层。最终还需核定公共 schema、设备准备条件和破坏性管理操作的授权边界。

在既有合同中明确入口曝光、CLI 参数、MCP 名称、平台能力及必要前置条件，生成 schema／绑定／帮助／能力表，保持一个 Engine 执行 owner。安装和列表用平台管理通道，不强迫经过 XCTest UI 输入执行器；资源占用与结果仍由同一 Engine 管理。基本观察／操作／验证独立于模型和冻结用例，高层智能测试继续共用相同能力。

验收应逐项证明：名字映射无冲突、参数与结果一致、错误和 unsupported 不隐藏、取消与未知输入处理正确、CLI/MCP 确实到达同一操作、三平台和模拟器／真机的支持边界可见。本轮只完成分析、登记与来源核对，没有恢复这些缺失入口，也没有进行设备验收。
