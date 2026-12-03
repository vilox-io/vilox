# Vilox

本地优先的移动 App 验证工作台，面向开发自测、测试回归、抓包联调和故障复现。Android、iOS、HarmonyOS 共用执行语义，Studio、Web、CLI、MCP 共用运行时。

| 目录 | 内容 |
|---|---|
| contracts | 权威公共/原生合同及生成器 |
| engine | 本机服务、设备权威、调度、网络、模型、证据、CLI/MCP |
| device | 三端平台执行器 |
| worker | 内置 TypeScript 作者 API 和执行上下文 |
| desktop | Tauri 与本机 Web 共用的界面 |
| extensions | 可独立安装的业务能力 |
| lab | 受控测试 App、后端与实际执行用例 |
| fixtures | 通用协议测试输入 |
| packaging | 运行时、安装包和交付工具 |
| docs/research | 有日期/来源/限制的历史研究，不是实施指令 |

### 把 App 装到一台设备

在本机终端刷新清单，找到目标的 `deviceId`。模拟器和插线真机可同时在线，请核对 `platform`、`kind` 和 `presence.status`。在 Studio 的设备页，点该设备卡片上的「管理 App」可以完成同一件事。

~~~sh
vilox devices --refresh true
vilox app install --device DEVICE_ID --file ./app.apk
vilox doctor
~~~

APK、IPA 和 HAP 使用同一安装命令。普通 App 管理只需设备和包。执行已保存的测试、应用项目 Mock 或查看项目报告时，再用 `--workspace ID` 或 `VILOX_WORKSPACE` 选择项目。`vilox help app install` 显示安装参数，完整接口见[操作表](contracts/generated/operations.md)。

CLI 与 MCP 的 13 个工具一一对应：`vilox <command> --json '<arguments>'`，命令名去掉
`vilox_` 前缀并把下划线换成连字符（如 `net-capture`、`test-run`）。参数就是 MCP
`tools/call` 的 `arguments`，也可用 `--json @file.json` 从文件读取；成功时输出工具返回
JSON，失败时输出 `{"error":{"code":...,"message":...}}` 并非零退出。现有命令保持不变，
同名命令在紧跟 `--json` 时使用 MCP 等价路径。

~~~sh
vilox workspace --json '{"action":"list"}'
vilox devices --json '{"action":"list","params":{"refresh":true}}'
~~~

源码构建入口仍为本仓库 Makefile 和 packaging 工具，不新增平行工程。修改权威合同后生成输出；验证严格区分源码、构建、安装和实际运行。后续工作先读落实任务卡，遵守当轮用户明确的构建、测试与设备范围。

研究入口：[研究索引](docs/research/README.md)。本轮的历史回溯、采用判断和旧文档清理记录见 [产品收敛审计](docs/research/2026-11-01-product-consolidation.md)。
