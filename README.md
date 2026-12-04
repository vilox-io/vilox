# Vilox

Vilox 是本地优先的移动 App 验证工作台：把设备操作、用例、网络抓包和 Mock、运行证据放在同一个 Engine 上，供命令行、MCP 和 Mac Studio 使用。

## 支持环境

- Android 模拟器、Android 真机
- iOS 模拟器、iOS 真机
- HarmonyOS 模拟器、HarmonyOS 真机

设备端只有执行器；没有设备端 VPN、控制代理或 Mac 透明抓包扩展。抓包使用系统代理和 Vilox CA。Android 由 Engine 自动设置系统代理；iOS 模拟器在抓包期间临时使用 Mac 系统代理，结束时恢复。HarmonyOS 模拟器由 Engine 在抓包期间建立固定端口反向映射，结束或关闭时撤销；在 WLAN 代理中填 `127.0.0.1:<端口>`。HarmonyOS 真机和 iPhone 真机在 WLAN/Wi-Fi 代理中填 Mac 局域网 IP 加端口。`device.list` 的 `proxy.address` 与 `proxy.hint` 会给出当前设备应填的地址和提示。

## 快速开始

### 构建并安装

开发环境需要 macOS、Go 1.26 和 Node 24；构建或准备具体设备还需要对应平台 SDK 与签名能力。完整本地载荷：

```sh
python3 packaging/plugin.py build --output .checks/plugin-candidate --unsigned
python3 packaging/plugin.py install-cli --plugin .checks/plugin-candidate/plugin --destination ~/bin/vilox
```

`install-cli` 会安装匹配运行时并生成一个指向它的 `vilox` wrapper。把 `~/bin` 放进 PATH 后：

```sh
vilox engine status
vilox help
vilox workspace list
```

需要工作区的方法要传 `--workspace WORKSPACE_ID`，或先把同一个 ID 设为
`VILOX_WORKSPACE`。Engine 首次启动会创建默认工作区 `~/.vilox/local`；下面的命令示例默认
已经设置 `VILOX_WORKSPACE`。

只做 Engine 和 CLI 开发时，也可以从源码构建：

```sh
make engine worker
python3 contracts/generate.py --check
```

### 连接设备

```sh
vilox device list
vilox device prepare --device DEVICE_ID
```

无线设备按平台配对连接：

```sh
vilox device connect --platform android \
  --address 192.168.1.10:5555 \
  --pairing-address 192.168.1.10:37000 \
  --pairing-code 123456
```

查看和操作：

```sh
vilox device observe --device DEVICE_ID --tree true
vilox device act --device DEVICE_ID --action tap --x 320 --y 680
vilox device screen --device DEVICE_ID
vilox device logs --device DEVICE_ID
```

### 创建工作区并录用例

用例是普通 TypeScript 文件，保存在工作区的 `cases/**/*.vilox.ts`。

```sh
mkdir -p "$PWD/demo-workspace"
vilox workspace create --root "$PWD/demo-workspace" --name demo
export VILOX_WORKSPACE=WORKSPACE_ID
vilox case record.start --workspace WORKSPACE_ID --device DEVICE_ID
```

`record.start` 返回 `recordingId`；完成真实设备操作后：

```sh
vilox case record.stop --workspace WORKSPACE_ID --recording-id RECORDING_ID
vilox case list --workspace WORKSPACE_ID
vilox case read --workspace WORKSPACE_ID --path cases/example.vilox.ts
```

`workspace create` 返回的 ID 用来设置 `VILOX_WORKSPACE`；后续命令也可以继续显式传
`--workspace`。

### 跑用例

```sh
vilox run start --workspace WORKSPACE_ID \
  --cases '["cases/example.vilox.ts"]' \
  --device-ids '["DEVICE_ID"]' --wait
```

读取结果、只重跑失败格、导出或导入复现包：

```sh
vilox run list --workspace WORKSPACE_ID
vilox run get --workspace WORKSPACE_ID --run-id RUN_ID
vilox run triage --workspace WORKSPACE_ID --run-id RUN_ID --cell-id CELL_ID
vilox run rerun --workspace WORKSPACE_ID --run-id RUN_ID
vilox run export --workspace WORKSPACE_ID --run-id RUN_ID
vilox run import --workspace WORKSPACE_ID --file /absolute/path/RUN_ID.vilox.zip
```

`.vilox.zip` 是便于携带的运行包格式，设计用于未来异地 Engine 派发；当前没有远程调度服务，`run.import` 只在本地工作区导入。

每次运行写入 `runs/<runId>/`：`run.json`、`result.json`、每一步的 `steps.jsonl`、截图、失败或断言步骤的界面树、设备日志和流量摘要。状态只有 `queued`、`running`、`passed`、`failed`、`skipped`、`cancelled`。

### 抓包和 Mock

```sh
vilox capture start --workspace WORKSPACE_ID --device DEVICE_ID
vilox capture flows --workspace WORKSPACE_ID --device DEVICE_ID --query api.example.com
vilox capture flow --workspace WORKSPACE_ID --flow-id FLOW_ID
vilox capture ca --workspace WORKSPACE_ID --device DEVICE_ID
vilox capture stop --workspace WORKSPACE_ID --device DEVICE_ID
```

每台设备使用固定代理端口；端口就是流量来源。从一条真实流量生成 Mock，或管理当前 Mock 场景：

```sh
vilox mock fromFlow --workspace WORKSPACE_ID --flow-id FLOW_ID
vilox mock list --workspace WORKSPACE_ID
vilox mock select --workspace WORKSPACE_ID --json '{"ruleId":"RULE_ID","responseId":"RESPONSE_ID"}'
vilox mock scene --workspace WORKSPACE_ID --action save --name regression
vilox mock scene --workspace WORKSPACE_ID --action activate --name regression
vilox env hosts --workspace WORKSPACE_ID --hosts '["api.example.com","*.example.com"]'
```

Mock 文件位于 `mocks/<host>/<规则名>.mock.json`，场景位于 `mocks/scenes.json`；当前场景立即作用于所有已抓包设备。运行中的用例可以用 `context.net.mock()` 声明本格规则，优先于当前场景，该格结束即撤销。

## CLI 和 MCP

CLI 按 `vilox <资源> <动作>` 调用，参数写成 `--key value`，数组和对象使用 JSON；任何方法也可以在最后用 `--json '{...}'` 传完整参数。方法调用结果输出为 JSON，`help` 输出文本说明。

```sh
vilox help
vilox help run start
vilox run start --json '{"cases":["cases/example.vilox.ts"],"deviceIds":["DEVICE_ID"]}'
```

MCP 服务：

```sh
vilox mcp
```

MCP 按资源提供 13 个工具：`vilox_workspace`、`vilox_device`、`vilox_app`、`vilox_case`、`vilox_run`、`vilox_capture`、`vilox_mock`、`vilox_env`、`vilox_context`、`vilox_plugin`、`vilox_task`、`vilox_model`、`vilox_engine`。调用参数形如：

```json
{"action":"list","workspaceId":"WORKSPACE_ID","params":{}}
```

先调用 `vilox_workspace` 的 `list` 获取工作区；同一 MCP 连接会复用最近传入的 `workspaceId`。

## 插件机制

开源底座不包含特定业务逻辑。插件在 `vilox-plugin.json` 中声明协议、代码、知识来源、环境、迁移和动作；Engine 只按声明调用插件命令，不知道 B 站或其他业务的实现。

```sh
vilox plugin install --source /absolute/path/package.vilox-plugin
vilox plugin list
vilox plugin call --json '{"pluginId":"PLUGIN_ID","action":"ACTION_ID","input":{}}'
```

`extensions/bilibili` 是私有 B 站能力插件的源码示例，不属于开源底座运行所必需的部分。

## 目录结构

| 路径 | 内容 |
| --- | --- |
| `contracts/` | Engine 方法、CLI/MCP 和生成物的权威 schema |
| `engine/` | Go Engine、CLI `vilox` 和 MCP 服务 |
| `desktop/` | Mac Studio 前端与 Tauri 外壳 |
| `worker/` | 内置 `@vilox/test` TypeScript 作者 API 与用例执行运行时 |
| `device/` | Android、iOS、HarmonyOS 平台执行器 |
| `extensions/` | 可独立安装的业务插件源码 |
| `skills/` | 供 AI 宿主使用的 Vilox testing skill |
| `lab/` | 内部受控测试靶场和 demo 输入；不是产品入口 |
| `fixtures/` | 协议和网络测试输入 |
| `packaging/` | 本地运行时、CLI、插件与 Studio 打包工具 |
| `docs/research/` | 固定上游提交与选读范围的源码研究，不是当前产品说明 |

## 开发

```sh
make generate
make engine worker desktop
make check
```

`make check` 运行 Go、Worker 和 Studio 的静态/单元检查；通过编译或单元检查不等于设备行为、抓包、安装或业务验收已经通过。提交修改前请先核对调用链和实际运行证据。
