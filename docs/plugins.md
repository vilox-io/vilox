# 插件

## Codex 插件与 skill

Codex 插件 `vilox` 提供一个 skill 入口 `$vilox`。可以从这里开始设备测试或开发自测，再按需查阅设备、用例和抓包说明。入口见 [SKILL.md](../skills/vilox/SKILL.md)。

Codex、Pi 等外部 agent 在各自的宿主中处理项目代码。需要验证时，可以连接名为 `vilox` 的 stdio MCP 服务，或直接调用 `vilox` CLI。开发本仓时，`vilox` 命令是 `python3 packaging/plugin.py install-cli` 安装到 `$HOME/bin/vilox` 的；安装发布版后，`vilox` 已在 `PATH` 上。接入参数见 [CLI 与 MCP](cli-and-mcp.md)。

## 插件市场与凭据边界

插件市场由 catalog RPC 提供，目录来自配置的 Git 目录源（见[目录源](catalog-sources.md)）。开源版默认没有配置任何源，市场为空不是故障；用 `catalog source add` 或在「扩展 → 来源」添加团队仓库。`catalog.list` 浏览源中的插件、用例和资源，`catalog.get` 按 `sourceId`、`kind`、`entryId` 读取当前最新条目，若提供 `revision` 则校验当前修订，不一致返回 `CATALOG_ENTRY_REVISION_MISMATCH`。`catalog.plan` / `catalog.apply` 安装或升级，`catalog.check` 根据工作区安装基线检查可用更新。移除目录源会停止同步并解除指向该源的工作区用例源绑定，已安装插件与工作区选择保留。`plugin.install --source` 用于安装本地插件目录或包，已安装插件的运行时能力继续由 `plugin.list`、`plugin.invoke`、`plugin.enable`、`plugin.remove` 和 `plugin.settings.*` 提供。

插件运行凭据来自 manifest 的 `requires.env` 声明。用户在设置页写入工作区环境变量后，Engine 只在调用插件子进程时注入，读取接口不返回值。

## Engine 业务插件

公开仓只承载通用 Engine、SDK 与公开示例，不包含也不接受私有业务实现、内部协议描述、凭据或业务用例；业务实现放在独立私有仓或内部目录源，通过清单声明接入。插件在 `plugin.json` 中声明命令、协议解码器、知识/代码来源、环境、迁移和动作，并可声明 `actions` 和 `requires`。Engine 只按声明调用插件命令，不知道具体业务的实现。本文字段以 `engine/internal/extensions/manifest.go` 为准。

## 安装与管理

```sh
vilox plugin install --source /absolute/path/package.vilox-plugin
vilox plugin list
vilox plugin enable --plugin-id PLUGIN_ID --enabled false
vilox plugin invoke --json '{"pluginId":"PLUGIN_ID","action":"ACTION_ID","input":{}}'
vilox plugin settings get --plugin-id PLUGIN_ID
vilox plugin settings set --plugin-id PLUGIN_ID --values '{"key":"value"}'
vilox plugin remove --plugin-id PLUGIN_ID
```

插件包是一个目录或归档，根上有 `plugin.json`。业务插件不属于开源底座运行所必需的部分，可以独立构建、安装到自己的工作区。

本地 TS 用例可以调用工作区已启用的插件。用 `plugin install --source` 安装的本地插件，通过 `vilox workspace update --workspace-id WORKSPACE_ID --plugins '["PLUGIN_ID"]'` 指定给工作区。`--plugins` 设置完整列表。运行开始时会把插件版本和所选资源记录到运行目录。发布到市场的用例包在 `case.json` 中声明依赖。

插件显示与删除分三个作用域。`plugin.list` 不带工作区时列出全局已安装包，带工作区时列出该工作区选中的插件，Studio 市场合并两者显示。`workspace.update --plugins` 或 `catalog.apply` 的 `remove` 只改变工作区选择，全局包继续保留。`workspace.remove` 移除工作区登记、私有设置、会话和实时抓包，不删除全局插件包。`plugin.remove` 删除全局插件及其全部版本，若仍被工作区选中返回 `PLUGIN_IN_USE`，若进程仍持有租约返回 `PLUGIN_BUSY`。

## 在 Studio 提供操作界面

用 `vilox plugin create hello-world` 生成带表单的示例。完成依赖准备后，执行 `vilox plugin check .` 和 `vilox plugin build .`。把构建结果中的 `package` 路径传给 `vilox plugin install --source`。从目录源安装时，Studio 会按计划构建并选择工作区版本。

插件通过 `actions[].ui` 使用宿主提供的界面。用户可在插件列表打开独立页，将常用页面固定到左侧栏。固定状态按浏览器和工作区保存。多个操作共用一个插件菜单，安装插件不会自动新增导航项。上下文动作在用户当前页面打开表单。

以下是一个动作声明。对应命令 `hello` 需要在清单的 `commands` 中声明。

```json
{
  "id": "hello.greet",
  "name": "Say hello",
  "effect": "read",
  "command": "hello",
  "input": {
    "type": "object",
    "properties": {"name": {"type": "string"}},
    "additionalProperties": false
  },
  "output": {
    "type": "object",
    "properties": {"message": {"type": "string"}},
    "required": ["message"],
    "additionalProperties": false
  },
  "ui": {
    "placements": ["page"],
    "fields": [{"key": "name", "label": "Name", "control": "text"}],
    "submitLabel": "Say hello",
    "resultKey": "message"
  }
}
```

| 位置 | 可用场景和上下文 |
| --- | --- |
| `page` | 套件在插件列表中的独立工具页 |
| `run.failure` | 失败或阻塞的运行格，支持平台、设备类型、运行 ID、用例标题、步骤和错误码 |
| `run.detail` | 其他运行格，使用对应上下文 |
| `network.flow` | 当前请求的 `method`、`host` 和 `statusCode` |
| `settings` | 设置页的插件操作 |
| `conversation` | 已打开的对话中的快捷操作 |

`source` 允许选用 `version`（Vilox 版本）、`platform`、`deviceKind`、`runId`、`caseTitle`、`step`、`errorCode`、`method`、`host`、`statusCode`。字段值仅在对应入口可用时预填，可在调用前编辑。不要把它们当成授权或身份凭据。

`text` 与 `textarea` 对应字符串，`number` 对应整数或数字，`checkbox` 对应布尔值，`select` 用输入 Schema 的枚举。`json` 接收对象、数组或未限制类型的 JSON 值。必填项通过输入 Schema 的 `required` 声明。表单不可覆盖只读字段或宿主注入的设备、资源和端点。当前表单适合无需设备端点和资源绑定的动作。

结果默认呈现为 JSON。声明 `resultKey` 时必须指向输出 Schema 中的字符串字段。Studio 提供复制按钮，非只读动作先预览参数再确认。插件按本机程序权限执行，作者应在插件内落实具体业务授权和数据处理约束。

## manifest 字段

顶层必填：`schemaVersion`（`2`）、`id`、`name`、`version`、`kind`、`description`。

| 字段 | 类型 | 含义与约束 |
| --- | --- | --- |
| `schemaVersion` | number | manifest 格式版本。 |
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
| `migrations` | array | 迁移，见下。 |
| `actions` | array | 机器可读动作契约：`id`、`name`、`effect`（read/write/execute/admin）、`guard`（none/confirm/review/token-scope）、`command`、输入/输出 JSON Schema 和可选 CLI 投影。 |
| `requires` | object | 依赖声明：`{env, settings}`；缺失必需项时，依赖它的动作不可用。 |
| `environment` | object | 环境声明，见下。 |
| `settings` | array | 设置项，见下。 |
| `settingsPath` | string | 设置存放路径，`~/` 开头的 home 相对路径。 |

### `decoders[]`

流量解码器。`net.decode` 默认使用 `command` 做一元解码，传入 `stream:true` 时使用 `streamCommand`。

| 字段 | 含义 |
| --- | --- |
| `id` | 解码器 ID，包内唯一。 |
| `command` | 解码命令，必须在 `commands` 里声明过。 |
| `schemaPath` | 输出 schema 的包内相对路径（必须是普通文件）。 |
| `contextSchema` | 可选，上下文 schema 相对路径。 |
| `streamCommand` | 可选，流式解码命令，`net.decode` 传入 `stream:true` 时使用，必须在 `commands` 里声明。 |

`net.decode` 的 `stream:true` 只针对已经捕获的 HTTP 请求体和响应体顺序分帧。宿主先发送请求体再发送响应体，每块 256 KiB，`sequence` 按 Flow 递增，`offset` 在各自方向内连续并指向归档 body 的位置，不表示原始网络包边界。宿主按 `sdk/stream` JSONL 的 `init`、`chunk`、`end` 协议调用 `streamCommand`，并聚合各帧 sections 为一份 `FlowDecodeResult`。这条路径不产生实时抓包 chunk 或 WebSocket 帧。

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

### `migrations[]`

`{id, name, command, input}`：迁移命令与固定输入。`id` 唯一、`name` 非空、`command` 必须声明、`input` 必须是 JSON object。

### `environment`

`{command, options, captureHosts?}`：声明插件提供的网络环境。`command` 必须声明；`options` 是非空的环境名列表（不含空白、不重复）；`captureHosts` 可选，是该环境建议纳入抓包白名单的域名（支持 `*.example.com` 通配）。用户通过 `vilox env set --environment <name>` 选择环境。

### `settings[]`

插件私有配置项，Engine 负责读写插件自己的配置文件，值不回显 secret。

### `requires`

依赖声明的格式为 `{env, settings}`；每项是 `{key, secret?, required?, description?}`。`env` 声明插件需要的环境变量，`settings` 声明插件需要的设置键。插件进程启动前会检查所有 `required: true` 的项，缺少任一项都会阻止启动；secret 值只用于注入，不回显。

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
  plugin.json
  my-plugin          # 可执行入口
  flow.schema.json   # 解码器输出 schema
```

`plugin.json`：

```json
{
  "schemaVersion": 2,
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
      "id": "hello.greet",
      "name": "打个招呼",
      "effect": "read",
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
