# 插件

## Codex 插件与 skill

Codex 插件 `vilox` 提供一个 skill 入口 `$vilox`。可以从这里开始设备测试或开发自测，再按需查阅设备、用例和抓包说明。入口见 [SKILL.md](../skills/vilox/SKILL.md)。

Codex、Pi 等外部 agent 在各自的宿主中处理项目代码。需要验证时，可以连接名为 `vilox` 的 stdio MCP 服务，或直接调用 `vilox` CLI。源码配置使用 `./dist/vilox mcp`，打包安装后使用随包运行时的 `bin/vilox mcp`。接入参数见 [CLI 与 MCP](cli-and-mcp.md)。

## 插件商店与凭据边界

插件系统当前提供三件事：读取公司 GitLab 插件索引、检查/更新已安装的上游插件、把插件声明的运行凭据注入插件子进程。它不是上传、审核、评分、支付一体的完整商城。

```sh
vilox plugin store list
vilox plugin check
vilox plugin update --plugin-id PLUGIN_ID
```

商店索引由 Engine 进程环境中的 `VILOX_PLUGIN_STORE`（GitLab 项目 URL）和 `GITLAB_TOKEN` 读取；`plugin install` 统一处理两类安装：本地目录或包路径用 `--source`，商店/本地源条目用 `--store-id` 加 `--confirm`（scanStatus 为 failed 的一律拒绝）；`plugin store sources` 聚合所有源的安装、更新与凭据状态。插件运行凭据则来自 manifest 的 `requires.env` 声明，用户在设置页写入工作区环境变量后，Engine 只在调用插件子进程时注入，读取接口不返回值。两条凭据路径不要混用。

## Engine 业务插件

开源底座不包含特定业务逻辑。插件在 `vilox-plugin.json` 中声明命令、协议解码器、知识/代码来源、环境、迁移和动作；schemaVersion 2 还声明 `operations`、`upstream` 和 `requires`。Engine 只按声明调用插件命令，不知道具体业务的实现。本文字段以 `engine/internal/extensions/manifest.go` 为准。

## 安装与管理

```sh
vilox plugin install --source /absolute/path/package.vilox-plugin
vilox plugin list
vilox plugin enable --plugin-id PLUGIN_ID --enabled false
vilox plugin call --json '{"pluginId":"PLUGIN_ID","action":"ACTION_ID","input":{}}'
vilox plugin settings get --plugin-id PLUGIN_ID
vilox plugin settings set --plugin-id PLUGIN_ID --values '{"key":"value"}'
vilox plugin remove --plugin-id PLUGIN_ID
```

插件包是一个目录或归档，根上有 `vilox-plugin.json`。业务插件不属于开源底座运行所必需的部分，可以独立构建、安装到自己的工作区。

## manifest 字段

顶层必填：`schemaVersion`（`1` 或 `2`）、`id`、`name`、`version`、`kind`、`description`。

| 字段 | 类型 | 含义与约束 |
| --- | --- | --- |
| `schemaVersion` | number | `1` 或 `2`。`2` 增加 `operations`、`upstream`、`requires`。 |
| `id` | string | 插件 ID，小写标识符（`^[a-z][a-z0-9]*(?:[.-][a-z0-9]+)*$`）。 |
| `name` | string | 显示名，非空。 |
| `version` | string | `x.y.z` 语义版本，可带预发布后缀。 |
| `kind` | string | 目前只支持 `"cli"`。 |
| `description` | string | 插件描述。 |
| `family` | object | 可选，`{id, name}`，业务族标识。 |
| `command` | string | cli 种类的命令命名空间（标识符，不含 `.`）。 |
| `entrypoint` | string | 插件可执行入口，包内相对路径，必须是普通文件。 |
| `runtime` | string | 可选运行时；若写，只能是文件名（不带路径）。 |
| `commands` | array | 插件暴露的命令清单 `[{name, description}]`；下面所有 `command` 引用都必须在这里声明。 |
| `decoders` | array | 协议解码器，见下。 |
| `sources` | array | 协议/代码/知识来源，见下。 |
| `resolveApp` | object | `{command}`：把被测包事实映射到各源码 commit。stdin 收 `{platform, source, build, commit, workspace}`，stdout 出 `{commits, fallback}`。 |
| `descriptor` | object | `{command}`：按 commit 解析协议描述符，Engine 以 `<command> --commit <sha>` 调用并读取 stdout 返回的文件。有 protocol 类 source 时必填。 |
| `context` | object | `{search, read, publish}`：知识搜索/读取/发布命令。search 收 `{query, kinds}` 出 `{results}`；read 收 `{ref}` 出 `{ref, body, commit?}`；publish 收 `{title, body, source, ref, tags}` 出 `{url}`。 |
| `actions` | array | 用户可调用动作，见下。 |
| `migrations` | array | 迁移，见下。 |
| `operations` | array | schemaVersion 2 的机器可读操作契约：`id`、`name`、`effect`（read/write/execute/admin）、`guard`（none/confirm/review/token-scope）、`command`、输入/输出 JSON Schema 和可选 CLI 投影。 |
| `upstream` | object | schemaVersion 2 的商店追踪来源：`{repo, path, ref, commit}`；`commit` 是安装或更新时固定的提交。 |
| `requires` | object | schemaVersion 2 的依赖声明：`{env, settings}`；缺失必需项时，依赖它的操作不可用。 |
| `environment` | object | 环境声明，见下。 |
| `settings` | array | 设置项，见下。 |
| `settingsPath` | string | 设置存放路径，`~/` 开头的 home 相对路径。 |

### `decoders[]`

流量解码器。Engine 遇到对应流量时调用声明的命令解码（含 protobuf/gRPC 这类需要描述符的协议）。

| 字段 | 含义 |
| --- | --- |
| `id` | 解码器 ID，包内唯一。 |
| `command` | 解码命令，必须在 `commands` 里声明过。 |
| `schemaPath` | 输出 schema 的包内相对路径（必须是普通文件）。 |
| `contextSchema` | 可选，上下文 schema 相对路径。 |
| `streamCommand` | 可选，流式解码命令（如 WebSocket/gRPC 流），同样要声明。 |

### `sources[]`

声明插件的数据来源，Engine 把知识/代码读取路由到 `context` 命令，把协议描述符路由到 `descriptor`。

| 字段 | 含义 |
| --- | --- |
| `id` | 来源 ID，包内唯一。 |
| `kind` | `protocol` / `code` / `knowledge` 之一。 |
| `name` | 可选显示名。 |
| `repository` | 可选仓库地址。 |
| `directory` | 可选，仓库内子目录（相对路径）。 |
| `description` | 可选描述。 |

有任一 `protocol` 类来源时，`descriptor` 必填。

### `actions[]`

用户经 `vilox plugin call` 或用例里 `ctx.plugin.call()` 触发的动作。

| 字段 | 含义 |
| --- | --- |
| `id` | 动作 ID，包内唯一。 |
| `name` | 显示名，非空。 |
| `description` | 可选描述。 |
| `command` | 执行的命令，必须在 `commands` 里声明。 |
| `input` | 可选 JSON Schema object，声明输入参数。 |

### `migrations[]`

`{id, name, command, input}`：迁移命令与固定输入。`id` 唯一、`name` 非空、`command` 必须声明、`input` 必须是 JSON object。

### `environment`

`{command, options, captureHosts?}`：声明插件提供的网络环境。`command` 必须声明；`options` 是非空的环境名列表（不含空白、不重复）；`captureHosts` 可选，是该环境建议纳入抓包白名单的域名（支持 `*.example.com` 通配）。用户通过 `vilox env set --environment <name>` 选择环境。

### `settings[]`

插件私有配置项，Engine 负责读写插件自己的配置文件，值不回显 secret。

### `requires`

schemaVersion 2 的依赖声明，格式为 `{env, settings}`；每项是 `{key, secret?, required?, description?}`。`env` 声明插件需要的环境变量，`settings` 声明插件需要的设置键。缺失 `required: true` 的项时，依赖它的操作不可用；secret 值只用于注入，不回显。

| 字段 | 含义 |
| --- | --- |
| `key` | 设置键（`^[A-Za-z][A-Za-z0-9_]*$`），唯一。 |
| `label` | 显示名，非空。 |
| `hint` | 可选提示。 |
| `secret` | true 时读取不返回值。 |

## 最小插件示例

目录结构：

```
my-plugin/
  vilox-plugin.json
  my-plugin          # 可执行入口
  flow.schema.json   # 解码器输出 schema
```

`vilox-plugin.json`：

```json
{
  "schemaVersion": 1,
  "id": "my-plugin",
  "name": "My Plugin",
  "version": "0.1.0",
  "kind": "cli",
  "description": "示例插件：一个命令、一个解码器、一个动作。",
  "command": "myplugin",
  "entrypoint": "my-plugin",
  "commands": [
    { "name": "flow decode", "description": "解码自定义流量" },
    { "name": "hello", "description": "示例动作" }
  ],
  "decoders": [
    {
      "id": "flow-details",
      "command": "flow decode",
      "schemaPath": "flow.schema.json"
    }
  ],
  "actions": [
    {
      "id": "hello",
      "name": "打个招呼",
      "command": "hello",
      "input": {
        "type": "object",
        "properties": { "who": { "type": "string" } },
        "additionalProperties": false
      }
    }
  ]
}
```

校验要点（不满足则安装失败，报 `PLUGIN_MANIFEST_INVALID` 等）：`entrypoint` 与 `schemaPath` 必须是包内真实存在的普通文件；所有被引用的 `command` 必须在 `commands` 里声明；未知字段会被拒绝（不允许 manifest 出现 schema 外字段）。
