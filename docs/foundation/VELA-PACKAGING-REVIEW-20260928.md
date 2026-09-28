# Vela 名称与对外组织复核

> 后续决定：用户取消 Pilot 名称。当前实现与验收见 [Vela 分层落实](VELA-LAYERS-20260928.md)；下文保留当时审计记录。

2026-09-28。用户确认 Vela / Vela Pilot，明确不需要旧产品兼容。本次名称变更与源码组织建议分开记录。

## 开源实现怎样组织

审阅本地源码、包清单、调用路径，并打开 GitHub 主仓库核对。这里只比较相关结构，不宣称全面审计或照搬其实现。

- **mobilecli**：Go CLI、daemon、设备适配和手机端 Agent 分开。`cli/client.go` 将命令发给常驻 daemon；`publish/npm/package.json` 是 npm 启动包装，按系统选择原生二进制包。HTTP 服务也是 daemon 的入口。重点是复用连接和设备资源，安装一个 CLI 不等于每个动作重启底层。
  来源：[仓库](https://github.com/mobile-next/mobilecli)、[CLI 客户端](https://github.com/mobile-next/mobilecli/blob/03be42d41fb8173203498222f24325073fcdf04a/cli/client.go)。
- **mobilewright**：monorepo 内拆 `core`、`protocol`、`test`、`driver-mobilecli` 等；用户通常装 `mobilewright`。驱动包依赖 mobilecli，`getViewHierarchy` 调用 `device.dump.ui`，定位器/断言与底层设备通道分开。不是给每个内部模块起一套产品名。
  来源：[包组织](https://github.com/mobile-next/mobilewright#packages)、[驱动依赖](https://github.com/mobile-next/mobilewright/blob/main/packages/driver-mobilecli/package.json)。
- **agent-device**：对外主包同时提供命令、MCP 和类型化 Node API；内部 kernel/contracts/platform-* 是私有包。`src/mcp/command-tools.ts` 创建同一个 client 并调用命令，不另造一套设备控制。适合借鉴“内部按职责拆，对外入口少”。
  来源：[package.json](https://github.com/callstack/agent-device/blob/main/package.json)、[仓库](https://github.com/callstack/agent-device)。本地审阅快照为 16e0757，上一轮另审阅了 4bbbfb7 的启动/取消增量。
- **Droidrun / Mobilerun**：当前仓库名 mobilerun；Python 主包提供 Agent/CLI，通过 `mobilerun-core-local` 驱动设备，Portal 是 Android 设备端助手。`droid_agent.py` 导入本地 core 的 Android/iOS Driver。`mobile-jev` 是使用 Mobilerun 执行动作的上层应用，不应把它与 Portal/设备驱动视为同一层。
  来源：[主包依赖](https://github.com/droidrun/mobilerun/blob/main/pyproject.toml)、[mobile-jev](https://github.com/droidrun/mobile-jev)。本地对应 mobilerun 0.6.19 源码快照。
- **Midscene**：`@midscene/core` 提供通用 AI 执行能力，`@midscene/android`、`ios`、`harmony` 是平台包；平台包本身也可有 CLI，统一 CLI 聚合平台能力。因此 CLI/MCP 是入口，不应成为重复实现的控制引擎。
  来源：[Android 包](https://github.com/web-infra-dev/midscene/blob/main/packages/android/package.json)、[仓库](https://github.com/web-infra-dev/midscene)。

## 对 Vela 的结论

对外保留两项：**Vela**（哔哩哔哩验证产品）和 **Vela Pilot**（设备执行底座）。CLI、MCP、SDK 是访问方式，不再各起独立产品名。Jev/GPT 属于可选决策策略，不成为 Pilot 的依赖。

建议依赖方向：工作台/无界面测试编排 → Pilot SDK/协议 → 单一设备运行时 → Android/iOS/Harmony 适配 → 手机端执行组件。测试编排拥有 Mock、网络证据、预期与结论；设备层只提供观察、动作和回执。任何 AI 不能绕过设备占用和动作确认去直接操作同一设备。

当前已经有共享 runtime、Unix socket、CLI/MCP/SDK 合同和互斥租约；不能据此声称已达到这些项目的完整发布形态。三个实质缺口：

1. `@vela/pilot` 的 JS/类型可以独立构建和导入，但包没有完整携带设备助手与 iOS 原生构建产物，也没有完整的独立安装/准备流程。需要先做到干净环境安装后的 doctor/prepare/open 验证。
2. 上层业务仍通过仓库内相对路径使用 device-kit，部分业务会话尚未统一为 Pilot Session API。后续应将 Pilot 放到正式 workspace 包边界，并让工作台经该公开 API 接入。仅移动目录或改包名不算完成解耦。
3. 现有 `/runtime`、`/ios`、`/ios-simulator` 直接导出较多内部实现。独立发行前应收窄稳定接口，以 SDK/协议为主；平台适配可以内部拆包，不要求用户理解或安装一串内部包。

以上是审计和后续结构调整建议，本轮没有擅自声称已经完成新的 monorepo 或独立原生产物发布流程。Android 滑动后取树超时和鸿蒙产品适配缺口也没有因改名而解决。

## 已完成的名称变更

- 产品 `Vela`，Mac bundle `dev.vela.desktop`，产物 `Vela.app`；主包 `@vela/workbench`，仅导出 `vela` 命令。
- 底座 `Vela Pilot`，包 `@vela/pilot`，独立命令 `vela-pilot`，主入口 `vela pilot`。
- MCP 服务名 `vela` / `vela-pilot`；工作台 57 个工具改为 `vela_*`，同步 Agent 指令、实际调用和活动记录。Pilot 13 个设备工具仍使用职责前缀 `device_*`。
- 工作空间 `~/.vela`、环境变量 `VELA_HOME` / `VELA_PILOT_HOME`；旧命令、旧包名和旧工作空间变量无回退。旧磁盘数据未删除或迁移。
- SDK 文档纠正 iOS 当前使用 WDA、真机实现状态和 Android 默认助手策略。历史验收报告保留当时名字。

源码仓库目录 `mtest`、内部 native 包标识/构建文件名和协议常量仍有历史名字；它们不是提供旧 CLI/SDK 的兼容入口，本轮没有为纯命名重签/重装所有手机 Runner。没有移动既有工作区，没有修改全局 PATH、全局 MCP 或安装到 /Applications。

## 检查与实际产物

- `npm run check`、TypeScript、Pilot 独立编译、Web、Go 网络产物与 Mac arm64 打包通过。
- 全套本地测试：333 项，330 通过，3 跳过，0 失败；不代表真实广告业务全部验收。
- 真实 stdio MCP 握手：服务名分别 vela / vela-pilot，57 / 13 个工具；工具前缀检查通过。
- `@vela/pilot/sdk`、`/client`、`/protocol` 包内自引用加载通过；npm pack dry-run 包含 dist 文件。此检查不等于 npm 已发布或原生依赖已齐备。
- 实际启动打包后的 Vela.app，使用隔离的新工作空间；核对窗口、页面标题、Vela 标识及截图，结束自己启动的进程。没有操作手机。
- 主线程复核名称改动涉及的生产/消费调用链、增量 diff；lockfile 的依赖内容未改变；`git diff --check` 通过。未提交或推送。

证据：工作区 `work/vela-rename-20260928/` 下的 tests.log、mcp-smoke.json、pilot-pack.json、ui-smoke.json、vela-workbench.png、rename.diff。应用产物为 `releases/mac-arm64/Vela.app`。
