# 产品边界

Vilox 是本地优先的移动研发验证工作台，不是通用 coding agent、设备云或插件商城。

## 首页会话

- 首页会话是 **Vilox 任务执行 loop**：理解移动验证目标、选择工作区和设备、调用 Vilox 方法、观察结果、在需要时继续或停下。
- 它不负责大改仓库代码、MR 编排或通用 coding agent 的自主开发；项目代码仍由 Codex、Pi 等外部 agent 负责。
- loop 的工具面是 Engine contract 方法，不是任意 shell。高风险动作（安装/卸载 App、安装证书、准备设备、覆盖用例、安装或更新插件等）必须先让用户确认。
- 一次会话的产出应能落到可核查证据：`runId`、截图、界面树、日志、流量摘要、用例 diff 和失败原因。

## 插件与插件商店

- 业务平台能力（TAPD、知了、Fawkes、GitLab 等）通过插件提供；底座和 `$vilox` skill 只负责发现、路由和调用，不内嵌业务实现。
- 插件商店当前是 **插件源 + 版本检测/更新 + 凭据注入**，不是上传、审核、评分、支付一体的完整商城。
- 当前实现：`plugin store list` 读取 GitLab 插件索引，`plugin store sources` 聚合所有源的安装/更新/凭据状态；安装统一走 `plugin install`——本地包用 `--source`，源内插件用 `--store-id` 加 `--confirm`（scanStatus 为 failed 的一律拒绝），两条入口复用同一条验证安装管线；`plugin check` / `plugin update` 管理已安装的上游插件。
- 插件运行凭据由 manifest 的 `requires.env` 声明，用户在设置页写入工作区环境变量；Engine 只在调用插件子进程时注入，读取接口不返回值。
- 商店索引本身使用 Engine 进程的 `VILOX_PLUGIN_STORE` 和 `GITLAB_TOKEN`。如果要把这两个值迁到设置页，需要单独设计 Engine 级凭据边界，不能和插件运行凭据混为一谈。

## 外部 agent

Codex、Pi 等宿主负责理解需求、阅读或修改项目代码；需要移动验证时，通过 `vilox` MCP 或 CLI 调用同一套 Vilox 能力。`$vilox` 是唯一对外 skill 入口，不再区分 `vilox-test` / `vilox-dev`。
