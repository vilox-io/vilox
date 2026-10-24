# CLI、MCP、Mac 与共同底座的续订

2026-10-22。此记录解释本次设计修订及来源，不另立架构；权威是[最终架构](../../FINAL-VILOX-ARCHITECTURE.md)和[产品与实施合同](../../PRODUCT-AND-IMPLEMENTATION.md)。本次只改文档，没有更新安装器、产品代码、设备或模型验收状态。

## 问题与修订

用户需要只安装 Codex 的 Vilox 插件/MCP，或只安装 Mac，就能使用产品；随后追问是否应提供 CLI，以及为什么 MCP、Mac 的调用路径不同。此前“通过 CLI 启动”混淆了安装、进程启动和逐次调用，现澄清：

- `vilox` CLI 给 Terminal、脚本、CI 和能够执行命令的 Agent 使用，输出可查询的操作/任务结果。
- `vilox mcp` 用同一可执行启动持续 MCP 服务；AI 客户端走 MCP，服务直接调用 Engine API，不再为每个工具启动一次 CLI。
- Mac 的 React 界面经 Rust bridge 直接调用同一个 Engine API。CLI 技术上也能被 GUI 执行，但常规动作、事件、预览与导出不需要命令输出转接。低频受控安装/诊断命令与此分开。

共同 CLI/runtime 是必须提供的安装底座，MCP/Mac 安装流程配齐它，用户不必手工再装一次、不必亲自使用 Terminal。没有 CLI 不是 MCP 协议或 Engine API 技术上无法工作的原因；这里“必需”是本产品完整分发的选择。各入口不以 CLI parser 作为领域权威；唯一合同、API 授权与结算保证语义一致。

取消三个独立 npm SDK 的本版发行要求，保留 Go Device/Network/Test 与内置测试作者 API/类型/Node worker。第三方可用 CLI、MCP 或本机 API 独立使用设备/网络。作者工具随底座提供，不把移除独立 SDK 误做成删除代码固化、TypeScript 或回归功能。内置导入、类型解析和导出仍要正式实施；不能只改一个包名。

## MCP 工具名的产品前缀

用户进一步指出公开安装工具应以 Vilox 开头。目标工具名统一为 `vilox_` 前缀，例如 `vilox_device_app_install`、`vilox_device_app_launch`、`vilox_workspace_list`。这是产品命名约定，不是 MCP 协议强制要求；Engine canonical 名仍为 `device.app.install` 等，CLI 仍为 `vilox device app install` 等命令。工具发现和调用名由同一合同生成，不依赖客户端显示时追加的命名空间，不新增实现或旧名 alias。

此前对话及 v3 快照中的无前缀示例是旧的目标表述，不能当作当前产品工具已存在；本次只修订方案，安装等基础操作的 MCP 曝光仍是待实施缺口，没有修改实际插件或生成合同。

## 当前 Vilox 源码

基线 `main@865edb7868df7c0dbb2a5597dada148e4cc8b23b`：

- [CLI/MCP 入口](../../../engine/cmd/vilox/main.go)：`mcp` 分支调用 `serveMCP`；工具调用最终调用 `client.Call`。
- [Go 客户端](../../../engine/internal/client/client.go)：HTTP transport 经 Unix socket 到 Engine，不 shell CLI；请求身份与结果未知约束仍由现有调用链处理。
- [Mac 本机桥](../../../desktop/src-tauri/src/main.rs)：`engine_request` 调用本机 UDS 上的 `/rpc`。当前 `request` 每次建立 UDS/HTTP handshake，不能宣称所有通道已经池化或实测最优。
- [Mac 启动引导](../../../desktop/src-tauri/src/engine_start.rs)和当前作者包仍有各自实际边界；共同多入口分发、统一自动启动/更新/卸载尚待实施，不能从 API 路径存在推导出安装已完成。

## 最新上游的两种路径

本次重新读取远程默认分支 HEAD 并按提交获取文件；确切路径、SHA256 和检查时间见[来源清单](2026-10-22-entry-and-installation.sources.json)。只定向比较以下入口调用，不代表重新审计全部项目或测过性能。

| 项目/固定提交 | 读到的实现 | 对 Vilox 的启发与边界 |
|---|---|---|
| agent-device `4d5c38498c39439de69108d6df8383fcd655d0a0` | [MCP command-tools](https://github.com/callstack/agent-device/blob/4d5c38498c39439de69108d6df8383fcd655d0a0/src/mcp/command-tools.ts) 的 `createClient` 创建 AgentDeviceClient 和 ensured daemon transport，执行共享 command surface；[安装说明](https://github.com/callstack/agent-device/blob/4d5c38498c39439de69108d6df8383fcd655d0a0/website/docs/docs/agent-setup.md)提供 `agent-device mcp` 启动方式 | 同一 CLI 可执行可承载 MCP 服务，工具内部复用客户端/daemon，无需逐次 shell CLI；不因此照搬其会话/兼容逻辑 |
| mobile-next/mobile-mcp `c659f8ee34873a832adea7daca9c69172d887e70` | [mobilecli.ts](https://github.com/mobile-next/mobile-mcp/blob/c659f8ee34873a832adea7daca9c69172d887e70/src/mobilecli.ts) 的 `executeCommand` 用 execFileSync 调 mobilecli、解析输出；另有 spawn/Buffer 路径 | 子进程转接也是真实可行方案，能复用另一语言的现成 CLI；有额外进程/输出/取消边界，是否显著影响延迟要测量。此文件不能证明所有工具都只走该路径 |
| Playwright MCP `ab6d67cbf8b619338f096980806fdbe29432cc4d` | [cli.js](https://github.com/microsoft/playwright-mcp/blob/ab6d67cbf8b619338f096980806fdbe29432cc4d/cli.js) 引入 playwright-core 工具并调用 decorateMCPCommand 后 parseAsync | 命令行文件可以只是服务启动入口；这段代码本身不证明它具有 Vilox 式共享 daemon，也不代表所有内部操作均已审读 |

Vilox 已有共享 Go Engine、UDS API 和持续状态，选择三种入口直接调用同一 API，避免再绕一层进程与文本输出。这个判断针对当前产品的交互、复用和可维护性；没有做同环境基准，不据此承诺快几倍，也不把所有第三方实现都归为一种架构。

## 实施与复核边界

独立安装验收要覆盖 CLI-only、MCP-only、Mac-only、双入口同实例/同 run、活动期版本保护、受控更新和卸载一端保留他方及历史；还要验证无全局 Node/独立 npm SDK、平台工具缺失与授权不足的实际错误。API 名称/结果/错误/权限来自共同合同，保留现有输入未知、资源关闭与证据约束；取消 SDK 不替代这些检查。

旧总体方案的 Opus v3 pass 仅适用于其不可变快照。本修订没有新 Opus 评审；父线程检查本轮实际差异、受影响调用源和文档一致性，静态检查另留收据，不把方案更新算产品实现或运行验收。
