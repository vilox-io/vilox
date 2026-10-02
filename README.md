# Vela

面向哔哩哔哩广告研发与测试的本地自主验证工作台。当前交付聚焦 Android 真机和模拟器，Mac App 为主要入口。

输入目标、需求、XMind、Word、表格或 JSON；系统负责准备条件、操作设备、采集证据并核对固定预期。日常抓包、Mock 编辑、自动验证与版本回归在同一项工作内衔接。

产品使用和判定边界见 [早期产品设计](docs/PRODUCT_0_2.md)，实际检查与未完成验收见 [交付记录](docs/DELIVERY_0_2_20260927.md)。

## 产品与底座

- **Vela**：移动 App 验证工作台（通用工具与按项目选择的 Bilibili 扩展），私有包 `@vela/workbench`，命令 `vela`。
- **`@vela/device`**：设备库；会话、观察、动作和回执，内部维护常驻 daemon。不是独立品牌。
- **`@vela/wright`**：测试库；用例执行、定位等待、独立断言、每设备 worker 和结果报告。只通过设备 SDK 执行。
- **`vela`**：唯一命令入口；`vela device` 操作设备，`vela test` 跑用例，`vela mcp` 接入工作台，`vela device mcp` 只开放设备能力。不需要打开 App。
- 两个库是本地 npm workspace，尚未公开发布。`npm run build:ts` 构建两包和工作台；源码运行使用 `node dist/cli.js …`。

基础能力栈包含 Device 与 Wright，设备控制本身不依赖模型。当前完成度、源码对照和遗留平台问题见 [两层复核](docs/foundation/VELA-DEVICE-WRIGHT-REVIEW-20260928.md)。

最新[进程崩溃与转发恢复验收](docs/foundation/DEVICE-CRASH-ACCEPTANCE-20260930.md)记录了 Android helper/WebView 转发的持久化所有权、接管时的精确清理，以及分配结果未确认时的明确阻断；旧会话不能恢复旧控件引用，未确认动作不会重放。

## 启动

Vela 必须搭配 OOPS 使用；OOPS 可以单独安装和使用，不依赖 Vela。先在所用编码宿主中安装并启用 `ad-cyborg-oops@personal`。Vela 桌面、工作台 CLI 和独立 CLI 在启动操作前读取宿主的实际插件状态；缺失、禁用或读取失败会阻止启动。帮助命令可在未安装 OOPS 时查看。

本地插件统一使用以下名称：

| 层级 | 显示名称 | 标识 |
| --- | --- | --- |
| 插件 | Vela 移动验证 | `vela@vela-local` |
| MCP 连接 | Vela | `vela` |
| Skill | 移动验证流程 | `vela-verify` |
| 工具 | 按功能显示 | 保留 `vela_devices`、`vela_state` 等 `vela_*` 名称 |

Skill 的通用入口按实际 App 配置执行验证；Bilibili 业务规则按项目加载。当前源码修复交接仍受已安装 OOPS Fix Bug 的 KNTR 广告范围约束，不代表所有 App 的修复已通用化。升级插件标识时沿用原 home 和运行入口，不通过建立空工作空间隐藏历史任务；已有安装可能仍使用 `~/.mtest` 数据目录。

默认检查 Codex（与托管执行器共用 `MTEST_CODEX_PATH`）；外部 Claude Code 调用方设置 `VELA_OOPS_HOST=claude`，可用 `VELA_CLAUDE_PATH` 指定其命令。不会跨宿主寻找替代安装。托管任务仍使用 Codex，并在启动执行器前重新检查 Codex 中的 OOPS；Claude Code 仅支持外部执行模式。安装检查只确认依赖状态；实际修复使用下述当前会话交接入口，测试任务不会因此获得修改源码的权限。

桌面用户打开 `Vela.app`。首次关联本地代码、所需 PB 描述文件和测试设备；使用已有 Codex CLI 登录，无需为宿主模式重复填写模型密钥。

源码运行：

```sh
npm ci
npm run build
npm run desktop
```

默认工作空间为 `~/.vela`，可通过 `VELA_HOME` 设置独立目录。

```sh
node dist/cli.js ui
node dist/cli.js task "验证广告按钮和曝光" --project-id bilibili --device DEVICE_ID --file cases.xmind
node dist/cli.js work WORK_ID
node dist/cli.js mcp
```

日常 Mock 不修改原始输入文件。版本回归保持原检查和数据条件，按实际检查点对照；共享参照不会被新结果自动覆盖。

手动现场右侧的“WebView 页面”可读取当前 Android App 暴露的可调试页面。先明确选择页面、读取节点，再使用 CSS 定位条件点击或填写；空内容会清空文本。修改结果不确定时先受控恢复并核对当前页面，恢复不会重放动作。Shadow/iframe 使用明确的根路径；iOS/Harmony 当前没有此通道。源码、独立 SDK/CLI/MCP 与桌面包的实际验收及限制见 [共享接口](docs/foundation/WEBVIEW-PARITY-ACCEPTANCE-20260929.md)和[桌面面板](docs/foundation/DESKTOP-WEBVIEW-ACCEPTANCE-20260929.md)。

原 86 项 MCP 工具的逐项处理见 [工具清单](docs/MCP_TOOL_INVENTORY.md)：默认 56 项，Bilibili 业务配置 65 项。当前会话技能源码见 [移动验证流程](skills/vela-verify/SKILL.md)。

## 失败后的源码修复

在当前编码会话调用 `vela_repair`：`prepare` 冻结原失败与源码状态并交给已安装的 OOPS Fix Bug；当前 GPT 完成诊断、修复和最终差异审查后，通过 `record` 绑定报告与源码指纹；`verify` 将明确授权安装的候选包交给现有外部回归执行器。原用例与期望保持冻结，修复与回归使用不同令牌，重复提交不会重复安装。完整输入与证据格式见 [OOPS 修复接口](docs/OOPS_REPAIR.md)。构建来源保留为宿主声明的凭据，不等于 Vela 独立证明包由该源码构建。

## 验证与打包

```sh
npm run check
npm test
npm run test:network
npm run package:mac
```

Mac 构建产物写入 `release/desktop/`。`npm run test:desktop-package` 验收该目录中的包；也可使用 `npm run test:desktop-package -- /absolute/path/Vela.app` 指定产物，使用 `VELA_DESKTOP_PACKAGE_REPORT` 指定报告路径。历史验收目录不会被默认打包命令覆盖。

助手构建使用 Python 3.12、Android SDK 和 JDK。源码没有变化时无需反复更新手机助手。打包携带自己的设备助手、网络核心和编辑器资源，不要求启动旧自动化、Goblin、bmitmproxy 或 mobile-next。

代码检查、构建、模拟器/真机、业务验收和基准成绩分别报告。不能通过少跑用例、丢掉检查或覆盖失败记录制造通过率。

## 知识、协议与设备

- 知识和源码继续复用现有 OOPS 查询契约、KNTR `.knowledge` 和 Minions，不建立竞争的知识索引。
- 本地 PB 描述文件可离线查询 RPC、字段、枚举、oneof 和 presence。协议结构不自动证明业务含义或与手机包完全匹配。
- [设备库](packages/device/README.md)保持独立；当前产品只展示已经接通的 Android 工作流。
- 代理只覆盖实际经过它的流量；用户信任证书、系统解锁等条件不能由程序假称完成。
- [AndroidWorld 实验记录](docs/ANDROIDWORLD_BENCHMARK.md)与广告业务验收独立；没有新的完整对照结果就不宣称达到上游成绩。

技术来源和早期调研保留在 `docs/`。这些历史材料不构成当前版本的通过声明。
