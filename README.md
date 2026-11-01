# Vilox

本地优先的移动 App 验证工作台，面向开发自测、测试回归、抓包联调和故障复现。Android、iOS、HarmonyOS 共用执行语义，Studio、Web、CLI、MCP 共用运行时。

**产品方向只读 [产品方案](docs/PRODUCT-PLAN.md)，实现与验收只读 [落实清单](docs/IMPLEMENTATION-MATRIX.md)。** 当前在既有 v2 工程收敛；设计修订 v3 不代表新建产品或自动发布 3.0.0。已有实现不等于完整产品已经验收。

| 目录 | 内容 |
|---|---|
| contracts | 权威公共/原生合同及生成器 |
| engine | 本机服务、设备权威、调度、网络、模型、证据、CLI/MCP |
| device | 三端平台执行器 |
| worker | 内置 TypeScript 作者 API 和执行上下文 |
| desktop | Tauri 与本机 Web 共用的界面 |
| extensions | 可独立安装的业务能力 |
| lab | 受控测试 App、后端与实际执行用例 |
| fixtures | 固定历史 Demo 与通用测试输入 |
| packaging | 运行时、安装包和交付工具 |
| docs/research | 有日期/来源/限制的历史研究，不是实施指令 |

公共命令、参数和 MCP 映射以 [生成操作表](contracts/generated/operations.md) 和安装版本的帮助为准：

~~~sh
vilox help
vilox version
vilox help device app install
~~~

设备、普通 App 管理和独立平台查询按实际范围使用，不强迫创建测试项目。项目用例、Mock 和报告才绑定对应项目。

源码构建入口仍为本仓库 Makefile 和 packaging 工具，不新增平行工程。修改权威合同后生成输出；验证严格区分源码、构建、安装和实际运行。后续工作先读落实任务卡，遵守当轮用户明确的构建、测试与设备范围。

研究入口：[研究索引](docs/research/README.md)。本轮的历史回溯、采用判断和旧文档清理记录见 [产品收敛审计](docs/research/2026-11-01-product-consolidation.md)。
