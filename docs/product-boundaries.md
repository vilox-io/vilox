# 产品边界

Vilox 是本地优先的移动研发验证工作台，不是通用 coding agent、设备云或插件商城。

## 首页会话

- 首页会话是 **Vilox 任务执行 loop**：理解移动验证目标、选择工作区和设备、调用 Vilox 方法、观察结果、在需要时继续或停下。
- 它不负责大改仓库代码、MR 编排或通用 coding agent 的自主开发；项目代码仍由 Codex、Pi 等外部 agent 负责。
- loop 的工具面是 Engine contract 方法，不是任意 shell。高风险动作（安装/卸载 App、安装证书、准备设备、覆盖用例、安装或更新插件等）必须先让用户确认。
- 一次会话的产出应能落到可核查证据：`runId`、截图、界面树、日志、流量摘要、用例 diff 和失败原因。

## 插件与插件市场

- 业务平台能力（需求管理、知识库、CI、代码托管等）通过插件提供；底座和 `$vilox` skill 只负责发现、路由和调用，不内嵌业务实现。
- 在当前工作区用 `catalog.source.preview` 查看扩展源的修订、条目数和问题，确认后以 `catalog.source.add` 保存。`catalog.list` 浏览已配置的插件目录源，`catalog.plan` / `catalog.apply` 安装或升级，`catalog.check` 检查工作区基线对应的更新。
- 本地插件目录或包通过 `plugin.install --source` 安装。已安装插件的运行时能力由 `plugin.list`、`plugin.invoke`、`plugin.enable`、`plugin.remove` 和 `plugin.settings.*` 提供。
- 插件运行凭据由 manifest 的 `requires.env` 声明，用户在设置页写入工作区环境变量；Engine 只在调用插件子进程时注入，读取接口不返回值。

## 外部 agent

Codex、Pi 等宿主负责理解需求、阅读或修改项目代码；需要移动验证时，通过 `vilox` MCP 或 CLI 调用 Vilox。审批和自主探索范围授权由本机操作员在 Studio 或 CLI 完成，会话代填在 Studio 完成。`$vilox` 是唯一对外 skill 入口。
