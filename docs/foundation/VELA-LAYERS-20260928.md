# Vela 分层落实与验收

2026-09-28。用户明确取消 Pilot 名称。对外只有 Vela 品牌和一个 `vela` 命令。下面是当前已落地的包边界，不代表全部平台或广告业务已经验收。

## 开源对照与选择

- mobile-next/mobilecli：`cli/client.go` → `daemon.EnsureRunning` / `runViaDaemon`，命令使用常驻设备执行进程；npm 包是平台二进制入口。内部 daemon 不需要成为独立产品品牌。
- mobile-next/mobilewright：`packages/driver-mobilecli` 把 `device.dump.ui` 和动作适配到测试框架；定位、断言与底层设备 IO 分开。
- callstack/agent-device：`packages/kernel/package.json` 为私有包，对外主包提供 CLI、API、MCP。运行内核是实现职责，不要求名为 runtime。
- Droidrun/Mobilerun：Agent 与 `mobilerun-core-local` 驱动分开，Portal 是手机端助手。
- Midscene：共享 AI core 与各平台包分开。Vela 采用可选策略接口，不把 Jev 写入设备库或确定性测试核心。

来源及快照见 [先前源码对照](VELA-PACKAGING-REVIEW-20260928.md)。这里借鉴职责和生命周期组织，不宣称已完整移植所有项目。

## 当前依赖方向

```text
Vela App / vela CLI / MCP / 编码工具
  ├─ 业务工作流：Mock、抓包、广告规则与报告
  ├─ @vela/wright：定位器 API、独立断言、用例执行、并行 worker
  │       └─ 可选 ExecutionStrategy，由调用方注册 Jev 等实现
  └─ @vela/device：SDK / 协议 / CLI 处理器 / MCP
          └─ 内部 daemon、设备租约、持久回执
                  └─ Android / iOS 适配器；鸿蒙待完成
```

设备和测试库已经从 `src/device-kit` / `src/runner` 移至 `packages/device` / `packages/wright`，是实际 npm workspace 包，分别编译并生成声明。上层按包名引用；内部实现的单元测试允许读取包的编译文件。未保留 Pilot 包、命令或环境变量别名。

外部入口：

| 使用方式 | 入口 | 用途 |
| --- | --- | --- |
| CLI | `vela device …` | 设备检查、显式准备、会话与操作 |
| CLI | `vela case validate` / `vela run` | 用例校验、无界面回归 |
| SDK | `@vela/device` | 受设备租约约束的会话、观察和动作 |
| SDK | `@vela/wright` | `createPage`、`expect`、`executeCase` 等 |
| 测试集成 | `@vela/wright/test` | Playwright Test worker / device fixture |
| MCP | `vela device mcp` | 13 个共享设备协议工具 |
| MCP | `vela mcp` | 工作台的业务能力 |

CLI 是入口，不是第三个执行引擎。设备和 case validate 分支按需加载，不加载工作台、OpenAI 或 Jev。包本身均为私有本地包，未发布到 npm；在当前仓库用 `node dist/cli.js …`。仅安装设备 SDK 不会额外注册第二个命令。

## 实质变化

- Wright 与 Jev 解耦：核心只依赖 `ExecutionStrategy`。Vela 显式注册本地 Jev 工厂；默认 off。目标用例没有策略会报错，不暗中选择模型。
- 新增 `createPage(session).getByText/getById/getByRole/locator` 与 `expect(locator).toBeVisible/toBeAbsent/...`。点击仍走设备 SDK 的新鲜目标校验，断言复用 `executeCase` 的独立证据判定。缺失或不完整证据不会被当成通过。
- `vela device doctor` 检查宿主机和构建文件；不操作手机。Android `prepare` 先校验 APK/manifest、获取共享设备租约，再安装；系统无障碍权限需要使用者开启。安装不等于真机验收。
- Android APK 经源码摘要与 SHA-256 校验后由 `stage:device` 装入独立包。iOS 签名构建留在本机，通过 `VELA_DEVICE_ASSETS` / `MTEST_IOS_WDA_ROOT` 显式提供；移除对旧源码目录层级的猜测。
- 桌面版本标识包含两个拆分后的库，避免只更新底座时误连旧业务服务。
- 测试发现等待循环与派发前预算检查之间存在边界竞争：没有派发新读取时可能把已完成的前一步误标为 unknown。现在该分支返回 WAIT_TIMEOUT；真正的 native timeout / 未确认动作仍保持 unknown，不重放。
- 移走旧生成目录 `dist/device-kit` / `dist/runner`，防止打包同时包含旧入口；备份在本轮证据目录，不删除已有用户数据。

## 验证

- `npm run check` 通过；设备库、Wright、工作台 TypeScript 与 Web 类型检查通过。
- 本地测试 339 项：336 通过、3 跳过、0 失败。
- 新覆盖：CLI 导入边界、独立注册策略、断言证据/不完整树、Android 安装前的完整性与设备占用、拆包后的版本识别、等待预算边界。
- 两包 npm pack 后安装到仓库外全新目录。使用仓库锁定的第三方版本进行离线安装，无源码链接；SDK 导入、Android 文件校验、空 daemon 启动/关闭、MCP 握手与 13 个工具通过。不涉及真实设备操作。
- Web 构建与 Mac arm64 打包通过。Electron 产物内确实包含两个包。
- 实际启动打包后的 `Vela.app`，使用隔离空工作空间，检查窗口标题/页面并截图；关闭本次启动进程，没有启动抓包或手机任务。
- 主线程审查迁移前后实现、包依赖、CLI/策略调用链、资产路径和最终变更；第三方依赖版本及 integrity 未变化。`git diff --check` 通过。

证据：工作区 `work/vela-layers-20260928/` 的 `check.log`、`tests.log`、`package-smoke.json`、`package-mac.log`、`ui-smoke.json`、`vela.png`、`incremental.diff`。未提交、未推送，未替换 `/Applications` 中的应用。

## 仍未完成，不能说底层完美

1. Android 动态界面滑动后取树超时仍需要专项修复与设备验证；本轮没有重新操作真实手机。
2. iOS 有 WDA 实现，但签名/构建准备未形成完全自动的一键交付；本轮没有新的 iOS 真机或模拟器验收。
3. 鸿蒙只有发现/能力声明和既有隔离原型，产品执行适配仍明确为 not_implemented。
4. 业务录制会话仍经设备包的 integration API 管理驱动，与 daemon 共享设备租约；并非所有旧业务会话都已改为远程 SDK Session。
5. Wright 当前内置验收主要是 UI 状态；网络计费、PB/Mock、视觉与业务判定仍在工作台，不应把当前 headless runner 宣称为全业务替代品。
6. 安装测试使用锁定依赖及本机缓存，证明本地可移植打包；未验证团队分发、正式签名或公网发布。
