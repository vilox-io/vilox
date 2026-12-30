# 插件

## Codex 插件与 skill

Codex 插件 `vilox` 提供一个 skill 入口 `$vilox`。可以从这里开始设备测试或开发自测，再按需查阅设备、用例和抓包说明。入口见 [SKILL.md](../skills/vilox/SKILL.md)。

Codex、Pi 等外部 agent 在各自的宿主中处理项目代码。需要验证时，可以连接名为 `vilox` 的 stdio MCP 服务，或直接调用 `vilox` CLI。发布版默认安装在 `$HOME/.local/bin/vilox`，本地候选由 `packaging/plugin.py install-cli --destination` 指定路径。将实际目录加入宿主的 `PATH` 或配置绝对路径。接入参数见 [CLI 与 MCP](cli-and-mcp.md)。

## 插件市场与凭据边界

插件市场由 catalog RPC 提供，目录来自配置的 Git 目录源（见[目录源](catalog-sources.md)）。开源版默认没有配置任何源，市场为空不是故障；用 `catalog source add` 或在「扩展 → 来源」添加团队仓库。`catalog.list` 浏览源中的插件、用例和资源，`catalog.get` 按 `sourceId`、`kind`、`entryId` 读取当前最新条目，若提供 `revision` 则校验当前修订，不一致返回 `CATALOG_ENTRY_REVISION_MISMATCH`。`catalog.plan` / `catalog.apply` 安装或升级，`catalog.check` 根据工作区安装基线检查可用更新；`catalog.apply` 发布，或安装、升级 `kind=plugin` 的可执行插件时，调用方须为本机操作员。移除目录源会停止同步并解除指向该源的工作区用例源绑定，已安装插件与工作区选择保留。`vilox --workspace WORKSPACE_ID plugin install --source` 用于安装本地插件目录或包（只接受本机操作员），已安装插件的运行时能力继续由 `plugin.list`、`plugin.invoke`、`plugin.enable`、`plugin.remove` 和 `plugin.settings.*` 提供。

插件运行凭据来自 manifest 的 `requires.env` 声明。用户在设置页写入工作区环境变量后，Engine 只在调用插件子进程时注入声明的变量，读取接口不返回值。

插件、扩展源和资源按工作区管理。相同版本的不可变文件可以在磁盘上复用。工作区可以独立升级、禁用或移除插件。已启用的用例仍依赖插件时，先在同一个计划中处理相关用例。

## Engine 业务插件

公开仓只承载通用 Engine、SDK 与公开示例，不包含也不接受私有业务实现、内部协议描述、凭据或业务用例；业务实现放在独立私有仓或内部目录源，通过清单声明接入。插件在 `plugin.json` 中声明命令、协议解码器、知识/代码来源、环境、迁移和动作，并可声明 `actions` 和 `requires`。Engine 只按声明调用插件命令，不知道具体业务的实现。本文字段以 `engine/internal/extensions/manifest.go` 为准。

## 安装与管理

```sh
vilox --workspace WORKSPACE_ID plugin install --source /absolute/path/package.vilox-plugin
vilox --workspace WORKSPACE_ID plugin list
vilox --workspace WORKSPACE_ID plugin enable --plugin-id PLUGIN_ID --enabled false
vilox --workspace WORKSPACE_ID plugin invoke --json '{"pluginId":"PLUGIN_ID","action":"ACTION_ID","input":{}}'
vilox --workspace WORKSPACE_ID plugin settings get --plugin-id PLUGIN_ID
vilox --workspace WORKSPACE_ID plugin settings set --plugin-id PLUGIN_ID --values '{"key":"value"}'
vilox --workspace WORKSPACE_ID plugin remove --plugin-id PLUGIN_ID
```

插件包是一个目录或归档，根上有 `plugin.json`。业务插件不属于开源底座运行所必需的部分，可以独立构建、安装到自己的工作区。

`plugin.list` 返回当前工作区安装的全部插件，包含已禁用插件。只有启用的插件可以执行。本地安装与目录源安装共用工作区版本锁。

`plugin.install` 只接受本机操作员（Studio 或本机 CLI）；MCP 的工具和动作来自契约公开映射，不投影 `plugin.install` 和 `context.publish`。

### 插件设置

在插件详情中配置当前工作区专用值，或显式关联本机账号。使用 `plugin.account.list`、`plugin.account.save`、`plugin.account.remove` 管理本机账号。这些命令都需要工作区，账号可读写的字段由该工作区选用的插件版本声明。通过 `plugin.account.bind` 为工作区绑定账号，传空账号 ID 解除并恢复该工作区的专用配置。共享账号的修改影响所有引用方，仍在使用的账号不能删除。

插件设置只在工作区内读写，没有不带 workspace 的全局插件设置。`plugin.settings.*` 和 `plugin.account.bind` 都要求工作区，未绑定账号的工作区使用自己的 `plugin_settings` 文档。`plugin.settings.set` 仅修改专用设置，传空字符串清除单项，绑定账号后需编辑相应账号或先解除绑定。密钥仅返回设置状态。manifest 声明了顶层 `settings` 时，插件子进程通过 `VILOX_PLUGIN_SETTINGS_JSON` 读取当前工作区或绑定账号中的已设置值，没有已设置的值时收到 `{}`。

### 确认写入

动作声明 `"guard": "confirm"` 后，调用方应先向用户展示工作区、插件版本、动作和输入。用户确认后，由本机操作员在 `plugin.invoke` 的顶层同时传 `"confirm": true` 和 `expectedVersion`（核对过的插件版本）；直接调用缺少 `expectedVersion` 返回 `PLUGIN_ACTION_VERSION_REQUIRED`。CLI 投影命令使用 `--expected-version VERSION --confirm`，放在 `--json` 之前；省略 `--expected-version` 时投影按列出的插件版本填值。`confirm: true` 只接受本机操作员，MCP 调用返回 `HUMAN_REQUIRED`。`context.publish` 同样只接受本机操作员并需要 `confirm: true`，提供 `expectedVersion` 时校验插件版本，MCP 不提供该动作。

缺少确认时，Engine 在启动插件之前返回 `PLUGIN_ACTION_CONFIRMATION_REQUIRED`。若已切换版本，则返回 `PLUGIN_ACTION_VERSION_CHANGED`，需要重新核对。用例里的 `ctx.plugin.call` 无法批准此类动作。共享本机账号和写入确认各自独立。

受控外部通知示例见 [sdk/plugin/examples/notify-loopback](../sdk/plugin/examples/notify-loopback/README.md)：它只面向显式的本地回环替身，`notify.preview` 生成核对目标与内容的计划，`notify.send` 声明 `guard: "confirm"`，在操作员确认并核对版本后先重查目标再逐收件人投递一次。`partial` 与 `unknown` 结果保留回执事实，插件不会自动重发。

### 资源输入与直接调用

动作通过 `resourceInputs` 声明资源输入，工作区或运行中的绑定键为 `pluginId:action/input`。资源绑定、版本策略和解析出的 revision 都以工作区为边界，并随运行冻结。

用例中的 `ctx.plugin.call` 使用 `run.start` 写入 `bindings.json` 的冻结绑定，不会重新读取当前工作区的资源选择。直接调用 `plugin.invoke` 必须带工作区，Engine 从当前工作区解析该 action 声明的资源输入，缺少必需的资源绑定时返回 `PLUGIN_ACTION_RESOURCE_INPUT_UNBOUND`。调用方也不能在 `input` 中提供宿主资源注入字段来覆盖 Engine 解析的资源。

`follow-build` 资源需要构建身份。直接调用时，将 `app` 对象放在 `plugin.invoke` 顶层参数中，而不是放在 `input` 内。

```sh
vilox --workspace WORKSPACE_ID plugin invoke --json '{
  "pluginId": "PLUGIN_ID",
  "action": "ACTION_ID",
  "app": {
    "platform": "android",
    "source": "SOURCE",
    "build": "BUILD",
    "commit": "COMMIT",
    "path": "BUILD_PATH"
  },
  "input": {}
}'
```

`app` 支持 `platform`、`source`、`build`、`commit` 和 `path`。缺少 `follow-build` 必需构建输入时解析失败。目录源动作的 CLI 投影中，`--app` 是工作区 `appId` 字符串，不能代替顶层 `app` 对象，应使用完整的 `--json` 调用。

## 在 Studio 提供操作界面

用 `vilox plugin create hello-world` 生成带表单的示例。完成依赖准备后，执行 `vilox plugin check .` 和 `vilox plugin build .`。把构建结果中的 `package` 路径传给 `vilox --workspace WORKSPACE_ID plugin install --source`。从目录源安装时，Studio 会按计划构建并选择工作区版本。

插件通过 `actions[].ui` 使用宿主提供的界面。用户可在插件列表打开独立页，将常用页面固定到左侧栏。固定状态按浏览器和工作区保存。多个操作共用一个插件菜单，安装插件不会自动新增导航项。上下文动作在用户当前页面打开表单。

`vilox plugin check .` 保留原清单，`check` 中的 `productVersion`、`sdkRequirement`、`protocolVersion`、`protocolCompatible` 分别来自当前 CLI、可选的 go.mod 根模块依赖、宿主协议及其与 `minProtocol` 的兼容判断。插件独立维护 `version`。共享包变化时按实际导入更新受影响插件的 vendor，逐个检查差异并升版。同版异包仍会产生冲突。

按动作 ID 查看 `check.actions` 下的 `authorFields`、`requiredAuthorFields`、`hostFields` 和 `output`。完整输入约束见原动作的 `input`。把下游必读的结果键写进 `output.properties` 与 `output.required`。省略输出 schema 时仍须返回一个 JSON 对象。声明检查能发现缺少命令引用，实际处理函数和结果还需调用验证。

宿主在输入校验前填入已声明的 `device` 和已绑定的 protobuf 资源 `descriptorBase64`。设备端点在动作的 `deviceEndpoints` 中声明，例如 `[{"name":"service","protocol":"tcp","port":8080}]`。直接调用时在顶层提供 `deviceId`、`appId`，用例沿用运行时的设备与冻结绑定。宿主移除调用者提供的 `endpoints`，校验通过后再注入实际端点。处理函数用 `plugin.EndpointAddress(input, "service")` 读取当次地址，调用结束时由宿主释放。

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

`text` 与 `textarea` 对应字符串，`number` 对应整数或数字，`checkbox` 对应布尔值，`select` 用输入 Schema 的枚举。`json` 接收对象、数组或未限制类型的 JSON 值。必填项通过输入 Schema 的 `required` 声明。配置表单只在当前工作区启用该插件且安装正常时编辑工作区的 `plugin_settings`，不编辑无工作区的本机全局设置。表单不可覆盖只读字段或宿主注入的设备、资源字段和设备端点。需要顶层 `app` 构建身份的 `follow-build` 资源解析通过 `plugin.invoke` 完成。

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
| `commands` | array | 插件暴露的命令清单 `[{name, description}]`；下面所有 `command` 引用都必须在这里声明。标准单对象命令由 `sdk/plugin.Commands` 处理，`descriptor.command` 与 `decoders[].streamCommand` 引用的命令使用独立协议。 |
| `decoders` | array | 协议解码器，见下。 |
| `sources` | array | 协议/代码/知识来源，见下。 |
| `resolveApp` | object | `{command}`：把被测包事实映射到各源码 commit。stdin 收 `{platform, source, build, commit, workspace}`，stdout 出 `{commits, fallback}`。 |
| `descriptor` | object | `{command}`：按 commit 解析协议描述符，独立于标准单对象协议。Engine 以声明命令词加 `--commit <sha>` 调用，stdin 为空，stdout 只返回 `{"file":"<path>"}`；实现必须自行按 argv 分发，不能交给 `Commands.Run`。有 protocol 类 source 时必填。 |
| `context` | object | `{search, read, publish}`：知识搜索/读取/发布命令。search 收 `{query, kinds}` 出 `{results}`；read 收 `{ref}` 出 `{ref, body, commit?}`；publish 收 `{title, body, source, ref, tags}` 出 `{url}`。 |
| `migrations` | array | 迁移，见下。 |
| `actions` | array | 机器可读动作契约：`id`、`name`、`effect`（read/write/execute/admin）、`guard`（none/confirm）、`command`、输入/输出 JSON Schema、`resourceInputs`、`deviceEndpoints` 和可选 CLI 投影。 |
| `requires` | object | 依赖声明：`{env, settings}`；缺失必需项时阻止插件进程启动。 |
| `environment` | object | 环境声明，见下。 |
| `settings` | array | 用户可编辑设置项，见下。 |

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

`streamCommand` 是独立的 JSONL 行协议，不经过 `Commands.Run`。宿主以 `strings.Fields(streamCommand)` 作为 argv 启动进程，然后逐行发送 `sdk/stream.DecoderStreamRequest` 的 `init`、`chunk`、`end` 请求并读取逐行 `sdk/stream.DecoderStreamResponse`。`sdk/stream` 只提供帧类型和 `DecoderStreamCursor` 连续性辅助，不提供分发器，插件需要自行读取多行 stdin 并逐行写出 JSON 响应，在应答终态帧后退出。

### 命令分发与错误码

标准单对象命令由 Engine 通过 stdin 传入恰好一个 JSON 对象，并从 stdout 读取恰好一个 JSON 对象，包括动作、一元解码器、`resolveApp`、`context` 和 `environment`。`sdk/plugin.Commands.Run` 用单个空格拼接 argv 后查找 handler，不解析命令行选项，也不把 argv 传给 handler，并拒绝数组、标量、`null`、空 stdin、多个对象和尾随数据。例如声明 `"greet user"` 时宿主传入 `["greet", "user"]`，`Commands` 的键仍为 `"greet user"`。

`descriptor.command` 和 `decoders[].streamCommand` 引用的命令必须在插件 `main` 中按独立协议自行分发，不能注册到 `plugin.Commands` 或交给 `Commands.Run`。`descriptor` 的 argv 是声明命令词后追加 `--commit <sha>`，stdin 为空。声明命令为 `"descriptor"` 时可先按 `os.Args` 判断，再把其余参数交给自己的解析器：

```go
func main() {
    commands := plugin.Commands{"echo": echo, "greet user": greetUser}
    plugin.Main(func(ctx context.Context) error {
        args := os.Args[1:]
        if len(args) > 0 && args[0] == "descriptor" {
            return runDescriptor(args[1:])
        }
        return commands.Run(ctx, args, os.Stdin, os.Stdout)
    })
}
```

`runDescriptor` 自行解析 `--commit <sha>`，把对应描述符文件的 Engine 可读路径作为 `{"file":"<path>"}` 写到 stdout。多词 `descriptor` 命令先按顺序匹配全部声明词再解析选项。完整可运行示例见 [sdk/plugin/README.md](../sdk/plugin/README.md)。

普通命令可用 `plugin.CheckFields(input, "name")` 严格检查顶层键名，字段类型与必填值由处理函数校验。需要更小的限额时调用 `commands.RunWithLimits(ctx, args, os.Stdin, os.Stdout, plugin.Limits{InputBytes: 4 << 20})`。限额为零时使用协议上限，输出计入行尾换行符。

`Commands.Main` 和 `plugin.Main` 共用信号取消、退出状态和错误处理。处理函数应响应 `ctx.Done()`，JSONL 循环写出终态后立即退出。返回 `plugin.ErrorCode("<CODE>")` 或包裹它的错误时，SDK 向 stderr 写出唯一一行 `VILOX_PLUGIN_ERROR=<CODE>` 并以状态 1 退出，普通错误则写出错误文本。Engine 会在插件进程以非零状态退出时检查捕获的 stderr，只有在完整 stderr 完全匹配 `^VILOX_PLUGIN_ERROR=([A-Z][A-Z0-9_]{1,95})\n?$` 时才识别该插件代码。代码需以大写字母开头，仅含大写字母、数字和下划线，长度 2 到 96 个字符。匹配成功后，Engine 的公开错误码仍是通用子进程失败码（例如 `PLUGIN_COMMAND_EXECUTION_FAILED`），插件代码作为其详情返回。出现任何额外 stderr 字节（包括额外诊断行）时 Engine 只报告通用执行失败码，stderr 超出 64 KiB 捕获上限时则报告截断错误码。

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

### `actions[].resourceInputs[]`

| 字段 | 含义 |
| --- | --- |
| `name` | 动作内唯一的资源输入名，绑定键的形式为 `pluginId:action/name`。 |
| `accepts` | 资源输入接受的格式标识。 |
| `required` | 可选，默认 `false`；缺少必需的绑定会阻止调用。 |
| `description` | 可选说明。 |

### `environment`

`{command, options, captureHosts?}`：声明插件提供的网络环境。`command` 必须声明；`options` 是非空的环境名列表（不含空白、不重复）；`captureHosts` 可选，是该环境建议纳入抓包白名单的域名（支持 `*.example.com` 通配）。用户通过 `vilox env set --environment <name>` 选择环境。

### `settings[]`

顶层 `settings` 声明用户可编辑设置项，每项包含 `key`、`label`、可选 `hint` 和 `secret`。

插件设置只在工作区内持久化，没有不带 workspace 的全局插件设置。工作区可显式绑定本机账号，绑定后的值对该工作区生效。每次启动插件子进程时，Engine 读取当前工作区的 `plugin_settings` 文档或该工作区绑定的本机账号，并注入 `VILOX_PLUGIN_SETTINGS_JSON`。对象只包含顶层 `settings` 已声明且已设置的键，包括 secret，未设置为 `{}`。

插件只有在声明了顶层 `settings` 时，工作区进程才会收到 `VILOX_PLUGIN_SETTINGS_JSON`。读取接口只表示每个声明键是否已设置，并返回非 secret 值，不回显 secret。工作区设置不参与运行绑定冻结或 `workspace.export`。

### `requires`

依赖声明的格式为 `{env, settings}`，每项是 `{key, secret?, required?, description?}`。`env` 声明插件需要的环境变量，`settings` 引用插件顶层设置中已声明的键。每次启动插件进程前都会检查所有 `required: true` 的项，缺失时分别返回 `PLUGIN_REQUIRES_ENV_MISSING` 或 `PLUGIN_REQUIRES_SETTING_MISSING` 并阻止启动。可设置的键应同时在顶层 `settings` 中声明。secret 值只用于注入，读取接口不回显。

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
