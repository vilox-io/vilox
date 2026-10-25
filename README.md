# Vilox

当前重构进度、已通过检查、未完成项和续接顺序见 [重构交接清单](docs/REFACTOR-STATUS.md)。该清单区分源码实现、构建、换包与设备验收，不以目标架构代替完成状态。

Android、iOS 与 HarmonyOS 真机和模拟器的智能测试工作台。最终产品采用 Vilox Studio Mac App、Web、CLI、MCP，共用一个 Go Engine 和同一 React UI。macOS 仍是首版运行宿主，设备执行、抓包和数据都在本机。原生执行器承担平台窄协议，测试可用 TypeScript 或 Flow 固化。

Mac App 与 Web 共用 React 界面，CLI/MCP 和 Mac 启动桥共用 Go Runtime 的启动与连接逻辑。Engine 按需启动或复用，保持运行直到明确停止。支持范围、构建和实际运行验收分别记录。

仓库根目录就是唯一构建根。目标代码组织和责任边界见 [最终架构](docs/FINAL-VILOX-ARCHITECTURE.md)与[产品实施合同](docs/PRODUCT-AND-IMPLEMENTATION.md)，当前实现与待验收项目见 [实施映射](docs/IMPLEMENTATION-MATRIX.md)。[CLI 参考](docs/CLI-REFERENCE.md)分别列出当前命令与待实施的完整命令目录；以下源码用法不因目标方案而自动变更。旧实现只保存在 Git 历史中。

| 目录 | 责任 |
|---|---|
| `contracts/` | 唯一控制协议、方法表和生成器 |
| `engine/` | 状态、设备所有权、调度、网络、证据、模型、CLI/MCP |
| `device/` | Android、iOS、Harmony 原生执行、必要系统准备与诊断 |
| `worker/` | 私有内置作者模块 `@vilox/test`、Flow 和独立 attempt 进程 |
| `desktop/` | Tauri 与本机浏览器共用的 React 工作台、设备画布与报告 |
| `fixtures/` | 原 Vilox Demo 的用例、数据、鸿蒙工程与测试后端；Android/iOS Demo 在 `device/` |
| `packaging/` | 运行时载荷、候选 App/DMG、签名和显式部署入口 |
| `third_party/` | 固定源码、来源、构建和许可证 |
| `skills/` | 与当前 CLI/MCP 合同一致的 Codex 测试指引 |

## 当前源码的构建与检查

开发宿主为 macOS；需要 Go 1.25+、Python 3.11+、Node 24+。原生构建使用正式 Android SDK、Xcode 和 DevEco SDK。

```sh
make generate
cd worker && npm ci
cd ../desktop && npm ci
cd ..
python3 scripts/verify-local.py
python3 scripts/verify-local.py --native-builds
```

最后一条增加三端本地构建，不安装或操作设备，不变更开发者账户；当前 iOS 模拟器构建使用本机 ad-hoc 签名。源码检查、构建、签名、模拟器运行和真机验收分别记录。

```sh
make engine worker
```

以下命令要求共同 Runtime 已安装；普通领域命令会自动启动或复用 Engine，状态查询不启动。完整现有语法、参数位置及退出码见 [CLI 参考第 1 节](docs/CLI-REFERENCE.md#1-当前代码实际提供什么)。

```sh
./dist/vilox studio status
./dist/vilox device list --refresh true
./dist/vilox workspace list
./dist/vilox --workspace WORKSPACE_ID run start --definition-hash HASH --device-ids '["DEVICE_ID"]' --kind regression
./dist/vilox --workspace WORKSPACE_ID report get --run-id RUN_ID
./dist/vilox --workspace WORKSPACE_ID --output ./report.zip report export --run-id RUN_ID
./dist/vilox --workspace 工作区ID mcp
```

生产模式启动 Engine 时指定匹配的 `--node`、`--worker`、`--scrcpy` 和已校验的载荷；生产入口不提供 test-double 平台。Tauri/Rust 本机集成在目标中继续保留。当前源码还提供本机浏览器入口：启动时，在同一个 Engine 启动配置中同时指定 `--web-listen 127.0.0.1:端口` 与 `--web-assets 构建后的desktop/dist绝对路径`，由 Engine 托管共享界面、RPC 和事件。页面不取得 Engine token，不能据此开放任意 LAN 控制。`scripts/ui-stack.py` 是连接既有 Engine 的开发入口，不启动第二个 Engine，也不代替生产浏览器资源入口。

## 项目与数据

作者项目使用 Runtime 提供的内置 `@vilox/test`，配置为 `vilox.config.ts`，用例为 `*.vilox.ts` 或 YAML Flow。TS 和 Flow 共用 op 接口；Flow 可以单向导出 TS。源码模块图、数据、Mock、descriptor、基线和 runtime 身份一起冻结，attempt 只读取该快照。作者代码以当前用户身份执行，不是文件或网络沙箱。

默认 Engine 数据为 `~/Library/Application Support/dev.vilox.studio`，权限 0700。Mac、CLI 与 MCP 使用相同数据根。操作员通道通过当前 OS 用户的私有 UDS 认证，受限委托使用单独通道；原始证据、模型配置及 HTTPS CA 材料直接保存于 Engine 数据目录，不使用 Keychain 或本地加密。设备接入配置不再生成设备 mTLS 证书或每次接入的 Keychain 设备凭据。不会读取旧数据库、CA、锁、报告或自动接管 8899。

Mac 薄桥、CLI/MCP 与插件安装器现共用 Go Runtime 安装和启停逻辑；载荷位于真实 OS 用户的 `~/Library/Application Support/dev.vilox.runtime/versions`，不依赖 App 或插件缓存继续存在。`vilox engine install/start/status/stop` 与 `vilox web open` 已实现；目标 `vilox studio open` 与完整产品命令目录仍待实施，打包入口的实际启动验收仍待完成。退出 App、Terminal 或 Codex 不取消已提交任务；Engine 保持运行直到显式停止，不安装 LaunchAgent。共同启停、手动停止不自动复活、缺库恢复和 Mac 文件/字节桥见[最终架构第 3 节](docs/FINAL-VILOX-ARCHITECTURE.md#3-运行时生命周期与跨入口可见性)。

产品名为 Vilox，当前桌面 ID 为 `dev.vilox.studio`。设备 App 显示名为 Vilox Mobile，包名使用 `dev.vilox.mobile`，Android 协议包为 `dev.vilox.mobile.protocol`；iOS 测试 Runner 为 `dev.vilox.automation.xctrunner`，三端验证沿用 Vilox Demo（`dev.vilox.demo`）。设备程序可按新身份重新构建和签名，不要求复用旧 App。

Android/Harmony 控制程序只监听设备 loopback，由已授权 ADB/HDC 转发；iOS 模拟器使用本机 loopback，真机严格使用官方 CoreDevice 对该 UDID 返回的已配对 tunnel。原生 HTTP 窄协议另核对版本、源码和日志归属，不建立 Vilox 手机配对。系统信任、开发签名、HTTPS 抓包 CA、本机执行归属与 Engine 客户端权限是独立机制，详见[设备准备](docs/NATIVE-PREPARATION.md)。

## Codex 与 MCP

插件显示为 **Vilox Test**，Skill 显示为 **Vilox Testing**；`.mcp.json` 中的 MCP 服务名沿用 **`vilox-rune`**，通过 `vilox mcp` 启动，工具名保留 `vilox_` 前缀。未选择工作区时提供状态、项目选择和独立设备/App 管理；调用 `vilox_workspace_list` 后用 `vilox_workspace_select` 固定本连接的项目，不从当前目录猜测项目。CLI 可使用 `VILOX_WORKSPACE` 或 `--workspace` 显式指定。项目 MCP 默认只读，基础 App 管理由 `mcp.device` 策略授权，验证执行由工作区策略授权；冻结默认由 Studio／交互式 CLI 人工执行，仅工作区显式开启 `mcp.freeze` 时授权 MCP 冻结。`vilox_report_brief` 只写项目的 `.vilox/briefs`，不自动修改被测 App 源码。

Codex 需要直接提交需求时调用 `verification.submit`，随后用同一个 `verificationId` 调用 `verification.status` / `verification.report` 读取任务；这条入口会保存请求、复用已冻结定义，或在授权模型可用时把显式 Mock、用户操作路径、预期和 documentRefs 需求/协议资料交给规划器，生成草稿并进入一次运行。Vilox Test 不读取被测 App 源码或隐式 `.knowledge/`；源码与知识由独立 Vilox Dev 在编码宿主中处理，Dev 只把用例、Mock、预期和 App 产物交给 Test。显式资料缺失时拒绝该请求，不扫描其他目录替代。`case.*` 与 `run.*` 仍是 Studio/CLI 的底层步骤，不要求用户维护第二套测试编排。

网络工作区按设备分别持有监听和 Mock binding。手工只看请求时不创建 Mock 规则；编辑器可以从一条请求生成规则、读取未截断且在捕获预算内的完整原始 body（每个方向最多 32 MiB，超限保留前缀、实际总长度／哈希和截断标记），并把同一规则修订应用到多个已打开的设备会话。HTTP/1、CONNECT TLS MITM、HTTP/2（TLS ALPN）、gRPC unary（含压缩／descriptor／typed patch，以及显式终端 status／trailers 和错误 Mock）、WebSocket 帧和 trailers 都进入带哈希、长度和敏感权限的流量证据；代理端口本身不被当成 App 身份证明。

Mock scope 的优先级固定为：项目 `vilox.config.ts` 的 `mockScopes`，再叠加 `network.mockset` 文件中的 `scopes`，最后由本次验证请求的 `mock` 覆盖同名 scope；请求级规则优先级最高，未覆盖的项目 scope 保留。声明的 scope 必须精确存在；未声明 scope 时不应用 Mock，项目配置和 MockSet 不支持无 scope 的顶层 `rules`。

## 状态、停止与证据

输入先持久化意图再派发；未知输入不自动重试。停止阻止后续输入，不能用进程退出、fence ACK、截图或静默窗口证明原生操作终止。未决操作和关键资源保留原所有权，只有对应可信证据才能闭合。设备能力按实际接入和逐次原生回执判断；构建成功或能力探测可用不等于验收通过。

截图、树、输入、网络与报告保存原始内容，不经过脱敏、遮罩或本地加密。离线只读已封存报告，不排队设备命令。探索结束不等于业务测试通过。

验收按具体源码、候选包和设备身份记录，当前结果统一见 [验收矩阵](docs/requirements.json)，不在 README 维护另一份进度。原有 Vilox Demo 包含每个平台适用的 13 项原生用例、6 项业务用例和 3 项 Hybrid 用例；单个平台或单组通过不能替代其他组合。录制固化、Mock 与真实手机流量、无线／断线恢复、Mac/Web 实际交互（两者分别验收）和报告落盘各自保留收据。旧未知输入保持隔离，恢复只追加可信释放证明，不改写原输入结果，也不把新设备或新启动世代当成旧来源已关闭的证明。

## 当前候选包构建（共同 Runtime 登记与启停仍待收敛）

```sh
python3 scripts/prepare-node.py
python3 scripts/prepare-rust.py
python3 scripts/build-harmony.py --bridge-only
python3 packaging/plugin.py build --output .checks/plugin-candidate-001
python3 packaging/plugin.py verify --plugin "$PWD/.checks/plugin-candidate-001/plugin"
python3 packaging/build.py --plugin "$PWD/.checks/plugin-candidate-001/plugin" \
  --output .checks/desktop-candidate-001
```

固定工具链按仓库锁文件校验；PATH 先加入仓库 `.toolchains/node/bin` 与 `.toolchains/rust/bin`。先用官方 DevEco SDK 生成当前鸿蒙桥库；插件打包会只读重编校验两种 ABI，一旦与源码不一致就拒绝构建。Android Mobile 与 Demo APK 在插件构建副本中生成，每次使用新的输出目录。插件是唯一 runtime 生成入口，桌面必须复用同一冻结源码的插件物料，完整桌面许可清单另放 App 的 `Resources/compliance`。本地构建不安装 LaunchAgent，不执行生产签名或公证。设备开发签名、安装与发行分别留存证据。`make clean` 只删除列出的构建输出，保留 `.checks`、测试记录、运行数据和凭证。当前尚未完成全量父级审查、Opus 审核与三端真机验收，不应标为正式发行。
