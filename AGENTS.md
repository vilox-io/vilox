# Vilox 仓库规则（任何 AI 改这个仓库前必读）

本文件是产品与代码的唯一规则来源。README、skill、注释与本文件冲突时以本文件为准，并顺手把冲突处改掉。
本机环境（设备 ID、SDK 路径、签名、未完成事项）在仓库根的 `AGENTS.local.md`，不提交。

涉及跨模块改动时，先按 [实现导航](docs/architecture/implementation.md) 找入口、事实来源、消费者和验证命令。[产品与架构方向](docs/architecture/product-direction.md) 记录目标形态，实际接线以当前代码为准。Studio 沿用现有外壳、导航和运行详情，局部调整前核对保留清单。当前按单用户整套升级，变更接口时同步迁移所有调用方，无需仅为旧名称保留一套接线。

## 产品是什么

- Vilox 是通用移动端测试平台，将来开源。换任何 App 都要能跑，要求快、准、稳、可信。平台专属能力只以外部插件接入，底座代码不得包含任何单一被测方的业务逻辑。
- 组成：Engine（Go，单机单进程）、三端设备执行器（独立仓库 `vilox-device`，由 `engine/go.mod` 固定版本）、Worker（`@vilox/test` 用例运行时）、Studio（浏览器网页 UI）、CLI 与 MCP、插件。
- CLI 和 MCP 按契约暴露 Engine 方法，输出 JSON。审批由操作员在 Studio 或本机 CLI 完成，会话代填在 Studio 完成，MCP 可用范围见 `contracts/generated/operations.md`。AI 通过它们使用 Vilox，所以接口名、字段、错误码要能直接读懂，不能留已删机制的字段。
- Vilox 只有一套产品、插件和 skill 身份：不再区分 Vilox Test / Vilox Dev；开发和测试都通过同一套 Vilox 能力完成。
- 首页会话是 Vilox 的移动验证任务执行 loop，不是通用 coding agent。项目代码仍由 Codex/Pi 等外部 agent 负责；loop 只调用 Vilox 能力，高风险动作必须等用户确认。
- 插件市场当前是目录源、安装/更新检测和凭据注入，不是完整商城。业务平台能力通过插件提供，底座和 `$vilox` skill 不内嵌需求管理、知识库、CI、代码托管等具体实现。
- 鸿蒙 SDK 根目录统一用 `OHOS_BASE_SDK_HOME`；`HDC_HOME` 只保留为旧输入兼容。
- 通用验收靶场在独立仓库 `vilox-lab`。Lab 通过公开接口使用 Vilox，产品运行和打包独立于 Lab。
- 将来会有云端派发用例、设备在异地。现在不做 Hub，但运行要能打包携带（运行包可导出、在另一台机器导入重跑），Engine 的接口不能依赖 Studio 的本地状态。

## 状态模型

- 实时：设备列表就是 adb、hdc、simctl 当下读到的结果，离线即消失。没有持久化设备、恢复、对账、重连接管。
- 运行记录是磁盘上的 run 目录，不往数据库存报错历史。用例和 Mock 是磁盘文件。
- 谁建立谁撤销：端口映射、系统代理、WebView 会话、执行器进程，在格或批次结束时由建立它的那一层撤销。Engine 退出后不留东西。
- CA 例外：一张 Vilox CA，装一次永久有效，Vilox 永远不删设备上的 CA，跑用例时也不自动安装，只检测（`device list` 的 `ca` 字段）。安装是显式操作：`vilox capture ca --device-id <id>` 或 Studio 上的按钮。

## 抓包

- 只用系统代理加 Vilox CA。没有设备端 VPN，没有 Mac 系统扩展，也不依赖被测 App 内置的调试工具。
- Android 由 Engine 自动设置系统代理。鸿蒙模拟器通过 hdc 反向映射，鸿蒙真机和 iPhone 通过 Mac 局域网地址连接。Engine 自动设置 WLAN 代理，每台设备的地址和端口见 `device.list` 的 `proxy`。
- 抓包范围由工作区配置具体 URL，启用的 Mock 规则也可指定目标。未命中的域名透传；HTTPS 在解密后按 URL 筛选，因此同域名的其他路径也会使用 Vilox CA，但不记录。
- iOS 模拟器：运行或手动开始抓包期间 Engine 临时把 Mac 系统代理指向自己，其他流量转给原来的代理（例如 Clash），结束后恢复原值。运行中系统代理被别的程序改走，报 `MAC_PROXY_TAKEN_OVER`，不抢回。
- Vilox 不操作 Clash 等其他代理软件，也不要求 Mac 信任 Vilox CA。

## 禁止

这个仓库之前被写进了大量防御代码，花了很多轮才删掉。以下写法一律不许再加：

- 为了让用例通过去改用例、断言、超时，或放宽等待、加重试。用例失败先查底座，修法要对任何 App 成立。
- 重试、兜底、fallback、静默降级、“再试一次”、自动重放结果未知的操作。
- 哈希或摘要自校验（同一进程自己写、自己读、自己比对）。
- 只写不读、只判断非空、只在本进程内比对的版本号、revision、generation、owner、ownership、proof 字段。
- 恢复、对账（reconcile）、closure、retire、fence、admission 账本、重连后接管。
- 为没发生过、也说不出具体失败场景的风险加保护。要加保护，先写清具体失败场景和证据。
- 同一件事写两份：第二套 runner、协议、兼容层、平行实现。改之前先找已有实现。
- 新增单测。仓库不维护单测；测已删行为的旧测试可以删。
- 建 git worktree（磁盘紧），`rm -rf`（删文件用 `git rm` 或 `find … -delete`）。

要保留的是真实约束：外部输入和跨进程边界的校验、锁、并发槽、deadline、平台返回的错误分类、资源的建立与撤销、路径穿越和权限等安全边界。删掉一处保护之前，先确认它确实多余。

## 改动流程

- 产品契约源为 `contracts/schema.json`。修改契约或升级 Device 依赖后运行 `python3 contracts/generate.py`。提交前单独运行 `python3 contracts/generate.py --check` 并确认退出码为 0，不要接管道。
- 三端执行器、原生契约和鸿蒙 UiTest 桥在 `vilox-device` 仓构建，遵循该仓规则。产品仓按 [Device 集成说明](docs/device-integration.md) 同步 Go 模块与签名 Runtime。
- 检查命令：
  - Go：在 `engine/` 下 `gofmt -l ./internal ./cmd`，在仓库根和 `engine/` 分别执行 `GOWORK=off go build ./...`、`GOWORK=off go vet ./...`。
  - Worker、Studio 前端：各自运行 `npm run -s check`。安装两端依赖后，在仓库根执行 `make regression`，先构建 Worker，再运行 Engine 与 Studio 回归检查。
- 改了 Engine 或设备端，必须重新打包安装（见 `packaging/upgrade.md`），再对设备重新 `vilox device prepare`，然后上设备跑用例。
- 汇报时分清四件事：编译通过、构建出包、安装成功、设备上用例通过。设备结果要写 runId。

## 验收基线

日常开发按变更范围验证，合并主干和发布版本分开。保留编译、契约、Go、Worker、Studio 回归及签名原包校验。默认运行 `python3 packaging/acceptance.py plan` 查看上一个正式标签到 HEAD 的影响范围。核对选中的平台、用例和关联模块。映射有漏项时在候选构建前修正 `packaging/lab_plan.py`，用例分组见 `packaging/lab-cases.json`。修改 Lab 断言或数据要说明预期并请 Lab 负责人审核。

默认按计划在受影响的模拟器执行冷启动和相关场景。文档、Skill、Studio、CLI、MCP 单独变更按对应主机检查验收。全量 65 条 × 三端仅在用户明确要求时选择 `full_lab=true`。遇到跨模块重构可建议全量，由用户决定。CLI 本地预览全量用 `plan --full`。

下载同一工作流的签名包和 `lab-plan.json`，使用 `qualify` 执行一次并复用原始归档。功能失败、缺证据、清理失败、构建或选测计划不匹配均阻断发布。性能按相同用例和模拟器比较，严重变慢只复核受影响格，确认复现才阻断。详见 [发布流程](docs/releasing.md)。

## 多 Agent 协作

- 主线程负责方案和判断标准，逐份审子线程的 diff，审完再提交。
- 写代码的子线程只按给定方案实现。遇到方案没覆盖的问题，停下回报，不要自己扩大改动范围。
- 子线程不 commit，不启停 Engine，不碰不属于自己的设备。
