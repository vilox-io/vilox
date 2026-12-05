# CLI 与 MCP

## 概念

Vilox 的核心是单进程的 Engine。CLI（`vilox`）和 MCP 服务是同一个 Engine 方法的两种入口，方法一一对应，输出都是 JSON，不做交互式确认。AI 宿主（Codex、Claude 等）通过 MCP 使用 Vilox，所以方法名、字段和错误码都按"能直接读懂"设计。

- Engine：持有设备连接、抓包平面、工作区、运行编排。首次需要时由 CLI 自动拉起，也可以显式 `vilox engine start`。
- CLI：`vilox <资源> <动作>` 调用一个方法，人机和脚本都适用。
- MCP：`vilox mcp` 在 stdio 上起一个 MCP 服务，把方法按资源聚成 13 个工具。
- Studio：Mac 桌面端，走同一套 Engine 接口，不持有 Engine 没有的状态。

## CLI 用法

参数写成 `--key value`（驼峰参数名转短横线，如 `deviceId` 是 `--device-id`，`deviceId`/`appId` 也可简写 `--device`/`--app`）；数组和对象用 JSON 字面量；任何方法也可以在最后用 `--json '{...}'` 传完整参数对象（`@path` 从文件读）：

```sh
vilox run start --cases '["cases/example.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait
vilox run start --json '{"cases":["cases/example.vilox.ts"],"deviceIds":["DEVICE_ID"]}'
```

需要工作区的方法传 `--workspace WORKSPACE_ID`，或设一次环境变量：

```sh
export VILOX_WORKSPACE=WORKSPACE_ID
```

帮助不是静态文本，是从契约生成的：

```sh
vilox help                # 全部命令
vilox help run start      # 单个方法的参数、必填性与说明
```

完整方法目录（Engine 方法 ↔ CLI ↔ MCP 工具的对照表）见仓库生成的 [contracts/generated/operations.md](../contracts/generated/operations.md)，本文不手写命令参考。

几个不属于 Engine 方法的本地命令：`vilox init`（生成 vilox.config.ts 和示例用例并注册工作区）、`vilox doctor`（检查本机工具、Engine、设备与 Mac 系统代理）、`vilox web open`（浏览器打开 Studio 界面）、`vilox engine install/start/status/stop`（Engine 生命周期）、`vilox exec`（带着 Engine socket 环境运行程序）。

## 退出码

错误输出是 JSON（`error.code` + `message`），退出码按错误分类：64 是用法/参数类，77 是权限类（`FORBIDDEN`/`HUMAN_REQUIRED`），130 是取消，69/70/75 是 Engine 与运行状态类。完整错误码见 [troubleshooting.md](troubleshooting.md)。

## MCP

启动方式：

```sh
vilox mcp
```

MCP 把 Engine 方法按资源聚成 13 个工具：`vilox_workspace`、`vilox_device`、`vilox_app`、`vilox_case`、`vilox_run`、`vilox_capture`、`vilox_mock`、`vilox_env`、`vilox_context`、`vilox_plugin`、`vilox_task`、`vilox_model`、`vilox_engine`。

每个工具的调用参数形如：

```json
{"action": "list", "workspaceId": "WORKSPACE_ID", "params": {}}
```

`action` 是方法去掉资源前缀后的名字（如 `vilox_case` 的 `record.start`）；同一 MCP 连接会复用最近传入的 `workspaceId`，不用每次重复。每个工具输入 schema 里的 `oneOf` 按 action 给出各自的参数契约。

### 接入 Codex

在项目或全局 MCP 配置里登记（仓库 `.mcp.json` 即一例）：

```json
{
  "mcpServers": {
    "vilox": {
      "command": "vilox",
      "args": ["mcp"]
    }
  }
}
```

`vilox` 需在 PATH 中，或写成绝对路径。配套地把 `skills/vilox-testing` 作为 skill 提供给宿主，AI 就知道何时以及如何使用这些工具。

### 接入 Claude Code

同样以 stdio MCP 方式登记（Claude Code 的 `mcp add` 或 settings 里的 `mcpServers`），命令与参数同上：`vilox mcp`。

### 排障

MCP 调用失败时先用同一参数在 CLI 下重放，错误 JSON 会给出相同的 `code`：MCP 错误码 `-32000` 的 `data` 里携带与 CLI 一致的结构化错误。
