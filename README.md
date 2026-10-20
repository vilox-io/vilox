# Vilox

Android、iOS 与 HarmonyOS 的移动测试工作台。桌面、CLI 和 MCP 共用一个 Go 宿主；原生设备程序执行窄协议，作者用 TypeScript 或 Flow 编写可冻结、可复核的测试。

仓库根目录就是唯一构建根。代码组织和责任边界见 [完整架构方案](docs/ARCHITECTURE.md)，实现与待验收项目见 [实施映射](docs/IMPLEMENTATION-MATRIX.md)。旧实现只保存在 Git 历史中。

| 目录 | 责任 |
|---|---|
| `contracts/` | 唯一控制协议、方法表和生成器 |
| `engine/` | 状态、设备所有权、调度、网络、证据、模型、CLI/MCP |
| `device/` | Android、iOS、Harmony 原生执行与状态程序 |
| `worker/` | 唯一作者包 `@vilox/wright`、Flow 和独立 attempt 进程 |
| `desktop/` | Tauri/React 任务工作台、设备画布与报告 |
| `fixtures/` | 校准 App、用例、数据与一次性后端 |
| `packaging/` | 运行时载荷、候选 App/DMG、签名和显式部署入口 |
| `third_party/` | 固定源码、来源、构建和许可证 |
| `skills/` | 与当前 CLI/MCP 合同一致的 Codex 测试指引 |

## 构建与检查

开发宿主为 macOS；需要 Go 1.25+、Python 3.11+、Node 24+。原生构建使用正式 Android SDK、Xcode 和 DevEco SDK。

```sh
make generate
cd worker && npm ci
cd ../desktop && npm ci
cd ..
python3 scripts/verify-local.py
python3 scripts/verify-local.py --native-builds
```

最后一条增加三端本地构建，不安装、操作手机，也不签名或变更开发者账户。模拟设备、无签名构建和真实设备验收分别记录。

```sh
make engine worker
./dist/vilox status
./dist/vilox devices
./dist/vilox workspaces
./dist/vilox --workspace 工作区ID run 冻结定义哈希 设备ID
./dist/vilox --workspace 工作区ID report 运行ID
./dist/vilox --workspace 工作区ID export 运行ID share
./dist/vilox --workspace 工作区ID mcp
```

生产模式启动宿主时指定匹配的 `--node`、`--worker`、`--scrcpy` 和已校验的载荷。`--test-provider` 只允许隔离模拟设备，使用独立假数据密钥。它不能连接真机或提升真机能力。

## 项目与数据

作者项目安装 `@vilox/wright`，配置为 `vilox.config.ts`，用例为 `*.vilox.ts` 或 YAML Flow。TS 和 Flow 共用 op 接口；Flow 可以单向导出 TS。源码模块图、数据、Mock、descriptor、基线和 runtime 身份一起冻结，attempt 只读取该快照。作者代码以当前用户身份执行，不是文件或网络沙箱。

默认宿主数据为 `~/Library/Application Support/dev.vilox.studio`，权限 0700。桌面、CLI、MCP 与 LaunchAgent 使用相同根和当前用户的 0600 UDS；凭证与敏感对象密钥放在 Keychain。不会读取旧数据库、CA、锁、报告或自动接管 8899。

产品名为 Vilox，桌面 ID 为 `dev.vilox.studio`。设备 App 显示名为 Vilox Mobile，包名使用 `dev.vilox.mobile`，Android 协议包为 `dev.vilox.mobile.protocol`；iOS 测试 Runner 为 `dev.vilox.mobile.xctrunner`，三端校准 App 为 `dev.vilox.fixture`。设备程序可按新身份重新构建和签名，不要求复用旧 App。

## Codex 与 MCP

`.mcp.json` 保留 `vilox-rune` 插件入口，调用 `vilox mcp`。先在桌面创建工作区，并为 MCP 显式配置 `VILOX_WORKSPACE`，或使用带 `--workspace` 的命令；缺少工作区时拒绝启动，不从当前目录猜测项目。MCP 默认只读，运行、探索和冻结由工作区策略授权。`create_fix_brief` 只写项目的 `.vilox/briefs`，不自动修改被测 App 源码。

Codex 需要直接提交需求时调用 `verification.submit`，随后用同一个 `verificationId` 调用 `verification.status` / `verification.report` 读取任务；这条 façade 会保存请求、复用已冻结定义，或在授权模型可用时把显式的 Mock、用户操作路径、预期、源码引用和工作区 `.knowledge/` 快照交给规划器，生成草稿并进入一次运行。`.knowledge/` 只从工作区根目录读取，记录相对路径和 SHA-256，不搜索全局目录；缺少默认目录时上下文为空，显式缺失的来源会拒绝任务。`case.*` 与 `run.*` 仍是 Studio/CLI 的底层步骤，不要求用户维护第二套测试编排。

网络工作区按设备分别持有监听和 Mock binding。手工只看请求时不创建 Mock 规则；编辑器可以从一条请求生成规则、读取完整原始 body，并把同一规则修订应用到多个已打开的设备会话。HTTP/1、CONNECT TLS MITM、HTTP/2、gRPC unary（含压缩/descriptor/typed patch）、WebSocket 帧和 trailers 都进入带哈希、长度和敏感权限的流量证据；代理端口本身不被当成 App 身份证明。

Mock scope 的优先级固定为：项目 `vilox.config.ts` 的 `mockScopes`，再叠加 `network.mockset` 文件中的 `scopes`，最后由本次验证请求的 `mock` 覆盖同名 scope；请求级规则优先级最高，未覆盖的项目 scope 保留。项目级 `rules` 只有在请求没有声明规则时才作为默认值。

## 状态、停止与证据

输入先持久化意图再派发；未知输入不自动重试。停止阻止后续输入，不能用进程退出、fence ACK、截图或静默窗口证明原生操作终止。未决操作和关键资源保留原所有权，只有对应可信证据才能闭合。完整原生资格验证仍是当前阻断项，未通过的真实能力保持禁用。

截图、树和网络证据按隐私策略存储；原始证据加密并独立授权，脱敏不保证识别未知个人信息。离线只读已封存、哈希校验的脱敏报告，不排队设备命令。探索结束不等于业务测试通过。

## 候选包与发行

```sh
python3 scripts/prepare-node.py
python3 scripts/prepare-rust.py
python3 packaging/plugin.py build --output .checks/plugin-candidate-001
python3 packaging/plugin.py verify --plugin "$PWD/.checks/plugin-candidate-001/plugin"
python3 packaging/build.py --plugin "$PWD/.checks/plugin-candidate-001/plugin" \
  --output .checks/desktop-candidate-001
```

固定工具链按仓库锁文件校验；PATH 先加入仓库 `.toolchains/node/bin` 与 `.toolchains/rust/bin`。构建前须完成当前 Android Mobile 与校准 APK；每次使用新的输出目录。插件是唯一 runtime 生成入口，桌面必须复用同一冻结源码的插件物料，完整桌面许可清单另放 App 的 `Resources/compliance`。本地构建不安装 LaunchAgent，不执行生产签名或公证。设备开发签名、安装与发行分别留存证据。`make clean` 只删除列出的构建输出，保留 `.checks`、测试记录、运行数据和凭证。当前尚未完成全量父级审查、Opus 审核与三端真机验收，不应标为正式发行。
