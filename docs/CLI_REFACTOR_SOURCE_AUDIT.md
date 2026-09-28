# Device CLI 重构：源码依据、实现和验收

本次重新 clone 并按 commit 固定源码。以下是读到的具体路径与采用决策，不声称完整审计每个项目，也不把没有移植的功能列成已吸收。源码保存在工作区外层 `work/cli-refactor-sources/`，没有运行上游安装脚本或引入其整套产品依赖。

## 源码对照

| 上游及固定版本 | 实际检查路径 | 本次采用 | 明确不照搬 |
|---|---|---|---|
| [Midscene](https://github.com/web-infra-dev/midscene/tree/1ccfa1277914d2d90217e6f4bc8c409278b067bd) | `packages/android/src/cli.ts`, `agent-tools.ts`, `device.ts`; `packages/shared/src/cli/cli-runner.ts` | 工具定义生成入口、设备执行和 AI 层分离。MTest 的 CLI/MCP/SDK/daemon 统一参数契约；设备层不需要模型服务 | Android 的一条清空路径用有界退格次数；非 ASCII 可走 yadb。不能直接把它当成任意文本已清空的证明。截图/视觉代理也不等同于结构化设备控制 |
| [MobileCLI](https://github.com/mobile-next/mobilecli/tree/03be42d41fb8173203498222f24325073fcdf04a) | `devices/android_rpc.go`; `agents/android/java/Input.java`, `DeviceServer.java`, `UiTreeSerializer.java` | 常驻服务/明确设备转发；传输超时不能重发；hint 与真实值分离 | 读取的 Input.typeText 基于虚拟键盘字符映射，有不支持的字符；不能用其返回成功代替 Bilibili 中文输入验收 |
| [Mobilewright](https://github.com/mobile-next/mobilewright/tree/0b59dc25a466ba8539e54be8b9478f1d6ab734e4) | `packages/mobilewright-core/src/locator.ts` | 精确 locator、作用域定位、可操作条件等待；清空后读回 | 读取的 `_currentValue` 将找不到节点视为空值；`resolveActionable` 有 deadline 到后接受未稳定节点的路径。MTest 不用这些路径宣告清空/可点击成立 |
| [agent-device](https://github.com/callstackincubator/agent-device/tree/16e07572ab28227563fd76ab062cb375c4b7e1db) | `src/runtime-command-surface.ts`; `commands/interaction/runtime/interactions.ts`, `post-action-observation.ts` | 共用执行面、输入目标解析与平台动作分离；空字符串是有效填充值；动作和后置观察分层 | 其 `--verify`/settle 是 best-effort 观察，观察失败不一定让动作失败。MTest `--expect` 是必需断言，不能降为 best-effort |
| [Appium UiAutomator2](https://github.com/appium/appium-uiautomator2-server/tree/4a8139161cbb3aad078e36539995eb734297d56e) | `handler/Clear.java`, `handler/SendKeysToElement.java` | 区分清空、替换、追加，考虑 Android hint 语义 | 读取的某条输入路径会将清空后残留内容假定为 hint；MTest 使用系统 hint 标志，不能凭猜测判空 |
| [OpenATX uiautomator2](https://github.com/openatx/uiautomator2/tree/657c5d791075945cc21e78e125b220461c8ae99c) | `uiautomator2/_selector.py` 的 `set_text`/`clear_text`/`must_wait` | 先等待目标，区分清空与非空输入；命令在本地设备服务执行 | 包装层返回值不能替代应用实际状态验证 |
| [Maestro](https://github.com/mobile-dev-inc/Maestro/tree/bd170e68b0b9545ee71fc25d90a6a02556a03e60) | 先前固定并重新读取的 `maestro-client/.../Maestro.kt`，`inputText`/`waitForAppToSettle`/滚动后目标重查 | 明确就绪等待、操作后条件、批次串行 | 不采用超时后点击最后位置或不确认结果的动作重试 |

这些差异说明“参考源码”必须落实成明确合同和对应测试，不能把项目名列出来就当成已经移植。

## 最终执行结构

```
CLI command.ts ─┐
SDK sdk.ts ────┼─ operations.ts（同一参数契约）→ daemon → DeviceRuntime
MCP 自动工具 ──┘                                      │
                       会话占用 → 就绪观察 → 唯一定位 → 有界等待
                                                    ↓
                                          单次派发 → 确认/期望断言
                                                    ↓
                                       操作回执 + 观察/截图 + 释放
```

- CLI 全量解析、校验参数后才连接运行时，不再静默忽略当前命令无效的参数。
- `tap/fill/clear/swipe/back/wait/run` 直接表达操作，不必每次写 JSON 文件；`act` 保留为明确 snapshot 绑定的底层入口。
- `--within` 限定卡片；歧义直接失败，不默认取第一个匹配。
- `--expect` 将操作后的条件检查放进同一批次，条件不成立就停止；点击派发本身不叫业务通过。
- JSON 输出统一携带 command/status/sessionId/requestId/result；退出码区分完成 0、拒绝/参数错误 2、结果未知 3、服务错误 4。未知结果明确提示查历史，不自动重放。
- CLI 和 MCP 使用同一 schema；MCP 的失败回执设置 isError，不能以普通成功工具消息呈现失败。
- 协议升至 2，CLI JSON 输出有 version=1；不同协议的旧 daemon 不能悄悄混用。
- 启动只执行一次。在有限预算内等待无 treeError 且非空的初始树；未就绪不返回 ready。恢复也走同一就绪检查，不回放动作。
- Android helper revision 6：树序列化和输入确认共用 textValue，排除系统标记的 hint；SET_TEXT 只派发一次，在 1 秒确认窗口内只刷新同一节点并核对应用/窗口。

本次不是手机驱动全部重写。已通过实测的设备租约、截图证据保存与平台驱动仍然保留；新的命令执行结构复用它们。也没有把自然语言模型推理、广告 Mock 或业务验收混入 CLI 设备层。

## 原失败与复测

旧证据：`outputs/device-runtime-android-live/REPORT.md`。
新证据：`outputs/cli-refactor-live/`；测试日志：`outputs/device-runtime-fixes/`。

Vivo 与 Android 模拟器使用安装的哔哩哔哩 9.14.0，真实执行 CLI 子进程，而非 fake driver。复测要求每台 5 次中文填充、5 次清空均回执完成且观察文本准确；额外验证空字符串、返回和滑动。

第一次模拟器复测选中了滚动后不可见的旧搜索框，系统正确拒绝派发，测试脚本因此停止。保留 `emulator-first-failure.json`。重新观察证实页面已经折叠搜索栏；后续还出现登录弹窗，保留第二次失败和弹窗截图。关闭已观察到的弹窗，再按当前可见搜索入口进入搜索，未重试隐藏控件。最终两台各 15 项检查通过，包括每台 5 轮中文输入/清空与一次空字符串填充。不能把这次拒绝抹掉，也不能算成填充修复失败。

初始就绪异常、超时释放、未知动作不可重试、重复请求、参数拒绝、入口共用等，由针对性的运行时/集成测试覆盖。设备复测不等于长期压力测试，不等于广告业务全量验收，也不等于 AndroidWorld 评分。
