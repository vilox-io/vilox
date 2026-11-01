# Vilox 产品方案 v2

> 状态：实施中，2026-10-31。用户已授权；实测进度与仍未闭合的工作见 [V2-PROGRESS.md](V2-PROGRESS.md)。目标数字不是验收结果。
> 本方案从产品目标重新推导，不受现有架构约束，也不做旧数据和旧协议兼容。工程上在 `v2` 分支基于 main 演进：保留可用的 Go Engine、合同生成器、三端执行器和 Studio 工程，按本方案逐模块重塑。
> 标“需原型验证”的条目是方案判断，在对应里程碑先做原型再定。竞品数字凡是厂商自报都已标明。

## 0. 一页结论

**一句话。** Vilox 让开发者、测试工程师和编码代理在自己的 Mac 上，用同一套工具，在 Android、iOS、鸿蒙的真机和模拟器上快速、准确地操作、调试和回归测试 App。每一步都有不会说谎的证据。

**市场空白。** 2026 年没有一个产品同时做到以下四点，Vilox 要占住这个交叉点：
- 三端一致，鸿蒙是一等公民。主流框架、云设备和 AI 测试产品基本都不支持鸿蒙；Midscene 支持，但只靠视觉。
- AI 负责写，确定性代码负责跑。纯视觉产品在每次回归里都调用模型，又慢又贵又不稳定。Maestro MCP 证明了“代理探索后沉淀成确定性用例”的需求，但它不支持鸿蒙，也没有网络能力。
- UI、网络、日志在同一条时间线上。抓包工具不知道测试步骤，测试工具没有抓包和 Mock，这两者至今是分开的。
- 编码代理能拿到可核查的证据，而不只是一张截图。

**内部工具。** Vilox 还要完整替代公司内部的 GoblinX（含服务端 goblinx-admin）、bmitmproxy 与 Hassan，以及测试团队的 gradation_air，并且每一项都要更强，见 §18。

**现状判断。** 现有实现的安全语义是对的：输入先落盘再派发，结果不明的输入绝不重放。但执行链路慢，产品形态也散。改造在基于 main 的 v2 分支进行，每个模块按经证据复核的新设计重塑，不做局部修补：
- 一次点击要经过多次整树读取、多次同步落盘、多次设备往返，每个用例还要新起一个 Node 进程。
- iOS 单次原生操作的中位耗时约 1 秒。
- 三端设备程序的形态各不相同，对外有 112 个接口方法，用例有两种语言，根目录堆了 16 份文档，测试代码比产品代码还多。

**新设计的四根支柱：**
1. **一次动作一次往返。** 设备端代理在本地完成定位、等待、执行、校验，不来回传整棵树。
2. **事件驱动的等待。** 在设备上利用平台事件和本地快速采样判断稳定，不用固定间隔轮询。
3. **AI 只出现在编写和修复环节。** 回归运行默认零模型调用，自然语言步骤解析一次后锁定。
4. **一条时间线。** 每个动作、画面、元素树、网络请求、设备日志都归属到同一个测试步骤。

**目标：**
- 等价用例整套耗时每端至少快 3 倍。
- 误点为 0，结果不明的输入重放为 0。
- 千次连跑的不稳定率低于 0.1%。

**交付顺序。** 先打通 Android 完整竖切，再铺开三端，共 7 个里程碑，每个都有可度量的出口标准。

---

## 1. Vilox 是什么

### 1.1 用户与要完成的工作

| 用户 | 要完成的工作 | 现在怎么做 | 痛点 |
|---|---|---|---|
| 移动开发者 | 改完代码上真机验证，复现问题，看接口 | 手点，配合 GoblinX、bmitmproxy 或 Proxyman 抓包和 Mock | 多个工具来回切，验证靠手，不能沉淀 |
| 测试工程师 | 三端回归，构造异常场景，适配鸿蒙 | gradation_air（pytest 加 Appium 手写）、Airtest、hmdriver2 | 慢、不稳定，三端三套脚本，鸿蒙工具割裂 |
| 编码代理（Codex、Claude Code） | 写完代码后自己上设备验证，失败后自己修 | GoblinX 代理、mobile-mcp、Maestro MCP | 只拿到截图或树，没有网络和证据，验证不能变成回归 |

### 1.2 产品范围

1. **设备**：自动发现、一键接入、实时画面、手动操作、App 安装与管理、设备日志。
2. **检查器**：元素树叠加在画面上，生成选择器并提示是否唯一。
3. **编写**：TypeScript 用例、录制生成代码、自然语言步骤。
4. **运行**：本地多设备并行、分片、CI。
5. **网络**：抓包、解码、Mock、改写、录制回放，并能在测试中断言请求。
6. **证据**：Trace 时间线，可导出成自包含报告。
7. **AI**：按目标探索并生成用例，分析失败原因并给出修复建议。
8. **代理接入**：MCP 与 CLI。

### 1.3 不做什么

- 不做云设备农场，也不做远程设备租赁。
- 不做 CPU、内存、功耗剖析器。
- 不做游戏专用的图像模板引擎。
- 不读被测 App 的源码。源码理解交给编码代理，Vilox 只提供设备事实。

---

## 2. 对标

### 2.1 竞品矩阵

| 能力 | Appium 3 | Maestro | Detox | Midscene | mobile-mcp | Proxyman / Reqable | BrowserStack / Kobiton | **Vilox 目标** |
|---|---|---|---|---|---|---|---|---|
| 驱动方式 | WebDriver + 平台驱动（WDA、UiAutomator2） | 黑盒，平台驱动 + 层级比对 | 进程内灰盒 | 截图 + 视觉模型 | 无障碍树或坐标 | 不驱动 | 云端 Appium | 每端常驻原生代理，动作在设备端完成 |
| 鸿蒙 | 无 | 无 | 无 | 有（仅视觉） | 无 | 代理可用 | 无 | **原生一等支持** |
| 等待机制 | 显式等待 | 两次层级相同才算稳定，最多 10 次，间隔 200ms | 应用空闲同步 | 无 | 无 | 不适用 | 自愈选择器 | 设备端事件 + 目标级可操作性检查 |
| 回归时调用模型 | 否 | 否 | 否 | 是（有缓存） | 由代理决定 | 不适用 | 部分 | **默认否** |
| 测试内网络 Mock 与断言 | 无 | 无 | App 内 Mock | 无 | 无 | 有，但与测试无关联 | 无 | **有，按步骤关联** |
| 编码代理接入 | appium-mcp | 内置 MCP | 无 | Skills、CLI | 是 | 未核实 | MCP | 精简 MCP，返回变化与证据 |
| 证据 | 一般 | 云端有 | 一般 | 视觉回放报告 | 无 | 只有流量 | 视频和日志 | 每步画面、树、网络、日志 |
| 本地优先 | 是 | CLI 是 | 是 | 模型调用出本机 | 是 | 是 | 否 | 是，可接本地模型 |

速度数据：Appium、Maestro、Midscene、mobile-mcp 都没有公开的独立单步延迟基准。社区报告 Appium 单次点击约 0.3–1 秒，属于非受控数据。Maestro 不稳定率低于 1%、Drizz “零不稳定”都是厂商自报。来源见附录。

### 2.2 Vilox 的位置

- **鸿蒙。** 做到和 Android、iOS 相同的 API、相同的报告、相同的速度档位，这一点在中国市场团队中是刚需。
- **代理探索加确定性回归。** 代理探索出来的路径落成原生选择器写的 TypeScript 用例。视觉只在树里没有目标时使用，并且结果要锁定。
- **网络与 UI 同一时间线。** 断言可以同时写 UI 和请求；Mock 跟着测试走，不靠手工切换代理规则。
- **不会说谎的证据。** 每个动作都标明效果是确定生效、确定未生效还是不明；不明的绝不重放。这是 Vilox 的护城河。
- **iOS 真机速度。** Appium 和 Maestro 在这里的抱怨最多，WDA 快照慢、真机支持弱。

### 2.3 要赢的指标

| 指标 | 业界最好做法 | Vilox 目标 |
|---|---|---|
| 目标已就绪时的单次点击 | Espresso 进程内同步 | Android 模拟器 P50 ≤ 80ms，iOS 模拟器 ≤ 250ms，鸿蒙模拟器 ≤ 200ms（§5.9） |
| 等待 | Detox 空闲同步，Maestro 层级比对 | 设备端事件驱动，无固定睡眠，条件满足立即返回 |
| 误点 | 无公开指标 | Lab 陷阱屏误点为 0 |
| 不稳定率 | 厂商自报 <1% | Lab 套件千次连跑 <0.1%，统计公开 |
| 从插上设备到跑通第一个录制用例 | 无公开指标 | ≤ 10 分钟（可用性测试） |
| 代理验证一次改动 | 截图加文字 | 一次调用返回执行结果、画面变化、相关请求和证据链接 |

---

## 3. 现状：问题在哪

### 3.1 改造起点的一次点击

以下是本轮实施前的源码基线，不代表已经改造的当前工作区：
1. 每个测试用例新起一个 Node 进程（`workersup` 每个 attempt 执行一次 `exec`）。每个操作经 UDS 上的 HTTP 回到 Engine。
2. Engine 进入就绪等待循环，间隔 100ms。每轮会：
   - 先在设备锁内做两次存储读取，校验身份和输入状态；
   - 再向设备读取整棵树，必要时连带截图；
   - 把树和截图作为证据写进 SQLite。SQLite 配置为 `synchronous=FULL` 加 `fullfsync`，每次都是完整刷盘。
3. 手势要拿到两次相同的采样才算稳定。
4. 输入意图先同步落盘，再经 HTTP 发给设备程序。设备程序内部会再取快照，复核目标。
5. 结算结果再落一次盘。部分动作之后还要再走一轮就绪等待。

所以常见路径上，一次点击至少有两次整树传输、一次执行请求、三到五次完整刷盘，外加每轮的存储校验。

### 3.2 实测

两轮完整回归，单位毫秒，阶段 P50。原生操作一栏混合了输入、手势和生命周期，不等于纯点击耗时：

| 设备 | 候选读取 | 完整观察 | 原生操作 |
|---|---:|---:|---:|
| Android 模拟器 | 22.50 | 12.63 | 63.91 |
| vivo X80 真机 | 74.86 | 65.20 | 367.80 |
| iOS 模拟器 | 328.15 | 482.83 | 1029.85 |
| iPhone 12 真机 | 665.17 | 1061.85 | 1045.37 |
| 鸿蒙 API 23 模拟器 | 70.43 | 58.27 | 694.83 |
| 鸿蒙 API 26 真机 | 360.63 | 335.90 | 737.42 |

现有 22 条 Demo 用例，每端在模拟器上的整套耗时中位数：

| 平台 | 整套耗时 |
|---|---:|
| Android | 94.27 秒 |
| iOS | 312.27 秒 |
| 鸿蒙 | 256.23 秒 |

另一轮细分显示，iOS 一次完成采集的总耗时远大于截图本身，主要花在可见性快照和逐节点命中点计算上。鸿蒙默认的逐键文字输入会被输入法改写标点。现有团队花了多轮做局部提速，整套耗时只改善了约 1–5%，提升不显著。

### 3.3 改造起点的产品与工程问题

- **设备程序三端三个形态。**
  - Android 是一个 APK，带自启动的 instrumentation。
  - iOS 是两个包：一个只当 XCTest 宿主的空壳 App，加一个 XCTest Runner。
  - 鸿蒙是一个 HAP，里面有 entry、ohosTest 和预编译的 C++ 桥接库。
  三端各自手写路由表、JSON 校验器和按键映射。
- **对外面太宽。** 112 个接口方法，用例分 TypeScript 和 YAML Flow 两种语言，另有插件系统与委托令牌体系。
- **错误码不在协议里。** 错误码是散落的字符串，权限拒绝时客户端拿到的是 `OPERATION_FAILED`。
- **状态全是裸字符串。** 有两把全局锁跨磁盘写入；Engine 中最长的函数有 440 行。
- **测试比产品代码还多。** Go 测试约 7.2 万行，产品代码约 6.5 万行。测试大量绑定实现细节，改动成本高，却证明不了用户可见的行为。
- **文档和验收收据混写。** 有 16 份根目录文档，多份“最终架构”并存。

### 3.4 保留什么

这些不变量经过真机反复验证，新设计必须保留：
1. 输入意图先持久化，再派发。
2. 结果不明的输入绝不自动重放。设备要先隔离，等对账后才能继续派发。
3. 每台设备一条执行车道。一台设备失败不影响其他设备。
4. 结构化定位优先。视觉结果只能作为候选，执行前必须在当前画面上重新核对。
5. 平台事实缺失时返回“不可用”，不能默认成 `true` 或空串。

以下知识要沿用：
- Android 用 `ACTION_SET_TEXT` 输入文字，约 70ms。
- iOS 的 XCTest 输入速率可以从 60 字符/秒提到 120 字符/秒。
- 鸿蒙要用 paste 模式，才能避免输入法改写。
- Android 页面转场时，无障碍窗口坐标会滞后 20–25px。
- 用 scrcpy 推 H.264 实时画面。
- Worker 进程组的回收方式。

以下代码要移植：MITM 协议处理、go-ios 的使用方式、平台命令输出解析。移植时按新结构重写。

---

## 4. 设计原则

1. **按测量优化链路。** 分开记录准入、持久化、往返、定位、等待、注入、校验与证据封存，再优化主要成本。减少往返和采集是待验证手段，不预先归因。
2. **设备端做设备的事。** 定位、等待、命中检查、执行、校验都在设备代理里一次完成。Engine 负责语义、调度和记录。
3. **确定性优先。** 回归默认零模型调用、零固定睡眠、零静默重试。
4. **一个概念只有一种写法。** 只有一种用例语言、一份协议、一个设备代理形态、一套错误码。
5. **面向代理设计。** 每个接口都要回答三件事：做了什么，变了什么，证据在哪。
6. **持久事实与证据分层。** 意图和必要的结算持久化先于其所证明的状态；证据可异步写入，但必需证据未结算不能封存完整通过。
7. **测试证明行为，不镜像代码。** 主要证明来自 Vilox 跑自己的 Lab 套件（§13）。
8. **少即是多。** 方案中的每个模块都要有用户场景支撑，否则不做。

---

## 5. 执行底座：快、准、稳

### 5.1 Vilox Agent：每端一个设备代理

职责：
- 维持一条长连接；
- 在本地读取 UI 树；
- 执行选择器；
- 检查可操作性；
- 注入输入；
- 判断稳定；
- 截图与推流；
- 主动推送设备事件：窗口变化、Toast、键盘、前台 App 变化、崩溃。

它不懂测试、Mock、业务断言，也不做持久化。每端代码目标在 3,000 行以内。三端的形态见 §11。

连接方式：

| 平台 | 承载 |
|---|---|
| Android | `adb forward` 到 localabstract 套接字 |
| iOS 模拟器 | 本机 TCP |
| iOS 真机 | CoreDevice 隧道 |
| 鸿蒙 | `hdc fport` |

动作先使用现有可复用连接的承载实现一次逻辑往返。请求带会话和动作 ID。主动事件推送需要独立的事件通道；是否采用帧协议、protobuf 或多路复用，由功能需求和分阶段测量决定，不把传输重写当作快链路的前提。重连只恢复连接和查询结果，不重放不明输入。

### 5.2 动作合同：一次动作一次往返

```text
Act {
  id        Engine 分配；派发前写入意图日志
  target    选择器 IR | 标记号（来自上一次观察）| 坐标
  action    tap | longPress | doubleTap | type{text, mode: replace|append|keys}
            | key | swipe | drag | pinch | setChecked{checked} | scrollUntil{until: 选择器}
  wait      { timeoutMs }            一个动作只有一个截止时间
  verify    none | valueEquals | gone | appears{选择器}
  capture   none | afterScreenshot | afterTreeDiff
}

ActResult {
  effect    not_applied | applied | unknown
  target    { bounds, matchCount, nodeRef }
  timing    { resolve, wait, act, verify }      设备端各阶段耗时
  failure   错误码（来自协议枚举）
  after     { treeDiff, screenshotRef }        按需
}
```

设备端执行顺序：
1. **解析。** 在本地树上执行选择器 IR，要求恰好匹配一个可操作目标。匹配到多个时返回 `AMBIGUOUS`，并附上候选，不猜。
2. **等待可操作。** 判断依次是：已挂载、可见、已启用、几何稳定、能接收事件、没有被键盘或弹层遮挡（§5.4、§5.5）。
3. **执行。** 用同一帧的新鲜坐标注入输入，立刻记录“已注入”。
4. **校验。** 如果动作要求校验，在设备上读回结果，例如输入值、目标消失或新元素出现。
5. **返回。** 一次返回全部结果和分阶段耗时。

Engine 负责准入、持久意图、派发与结算。动作效果、verify 结果、证据完整性分别记录；verify 或截图失败不能改写已生效事实。对账 finished 必须携带结果，且接收方核对 sessionId/actionId；running/unknown 不能伪装成已完成。业务流程服从调用者的截止时间和取消，不设无依据的次数硬上限。

**结果不明怎么处理。** Agent 在内存里保留最近 256 个动作的结果，按动作 ID 索引。连接断开后，只要 Agent 会话还在，重连时 Engine 按 ID 查询，就能得到确定结果。大部分“不明”因此可以消解，而且不用重放。只有 Agent 进程本身丢失，结果才真正不明。这时设备隔离，当前测试记为“中断”，绝不自动重放。

### 5.3 定位：选择器 IR

TypeScript API 编译成平台无关的 IR，再由 Engine 下发给 Agent 执行。语义只在 Engine 定义一次，三端的一致性由共享测试向量保证。

| 维度 | 内容 |
|---|---|
| 身份 | `id`，三端分别映射到 resource-id、accessibilityIdentifier、鸿蒙 id |
| 文本 | `text`、`label`；匹配方式有精确、包含、正则 |
| 角色 | 统一的角色表：button、textField、switch、image、cell、tab、link 等，三端分别映射 |
| 状态 | enabled、checked、selected、focused |
| 关系 | 在某元素内部、靠近某元素、上下左右方位 |
| 选择 | 默认要求唯一；需要多个之一时必须显式写 `nth()` |

某个平台不能表达的条件，在编译阶段就报错，不在运行时偷偷降级。

录制器和检查器推荐选择器的优先级：`id`，其次是角色加名称，再次是文本，最后才是相对关系。视觉目标只在用户显式写 `ai` 或 `visual` 时使用。

### 5.4 等待：事件驱动的稳定判定

参考 Playwright 的可操作性检查，但在设备端执行：
- **Android。** 无障碍事件用于唤醒目标核对，不以事件安静证明可点击。几何样本必须来自不同的有效布局/渲染时刻，注入前还要确认输入表面变换、窗口与目标身份；紧邻两次读到同一份 AX 缓存不算新鲜度证明。
- **iOS。** 关闭 XCTest 自带的全局空闲等待，只检查目标自身的几何是否稳定。需要全局空闲的 App 可以按用例开启。
- **鸿蒙。** 组件事件用于唤醒，使用同一窗口和完整目标身份核对有效布局；布局哈希相等只说明该次可见事实相等，不能独立证明命中。

全局规则：
- 每个动作只有一个截止时间。条件满足立即返回。
- 永久性错误立即返回，不等到超时。
- 产品中不存在固定睡眠。
- 手势时长、长按识别时间属于动作本身的语义，不算等待。
- 在设备配置里可以开启“测试模式”，在平台支持时关闭系统动画、固定语言和时区。

### 5.5 命中与坐标

- 统一用当前显示器、当前方向下的物理像素坐标。
- 点击坐标在注入前的同一帧重新计算，不使用跨往返、跨模型延迟的旧坐标。
- **命中检查：**
  - Android 用窗口层级加同层更高 z 序的可点击节点判断遮挡。
  - iOS 用目标命中点加 AX 命中查询。
  - 鸿蒙用窗口层级判断。
- **已知限制：** iOS 的 SwiftUI 动态叠层可能使 AX 命中事实不充分。截图比对也不能证明透明浮层不截获输入；证据不足时明确不可确认。动态遮挡和系统弹窗治理另立行为合同，不靠猜测点击消除阻塞。

### 5.6 文字输入

| 平台 | 替换 | 追加 | 读回校验 |
|---|---|---|---|
| Android | `ACTION_SET_TEXT`，不受输入法影响 | 原值加新值后设置；需要真实按键时用 `keys` 模式 | 同一节点读回完整值 |
| iOS | 现有 Keyboard Clear 原语后 `typeText`，速率 120 字符/秒；粘贴仅在原型证明语义后采用 | 光标移到末尾后 `typeText` | 同一元素读回 |
| 鸿蒙 | `inputText` 的 paste 模式，避免输入法改写 | 官方 addition 模式 | 同一组件读回 |

密码框只校验“非空”或“为空”。当前已经聚焦的输入框不重复点击。

### 5.7 观察：树、差分、画面

- **紧凑树。** 每个节点只保留稳定路径哈希、角色、文本、标签、id、边界和状态位，体积目标是平台原始导出的十分之一。
- **差分。** 每次观察都相对上一次给出节点级差分，供 Studio 和 AI 使用，不必每次传整棵树。
- **实时画面：**

| 平台 | 方式 |
|---|---|
| Android | scrcpy 推 H.264，30–60fps |
| iOS 真机 | CoreMediaIO 屏幕采集，也就是 QuickTime 的路径（需原型验证） |
| iOS 模拟器 | 读模拟器帧缓冲（需原型验证）；兜底是按需截图 |
| 鸿蒙 | Agent 内用 AVScreenCapture 编码推流（需原型验证）；兜底是 3–5fps 截图 |

- **证据截图。** 每步的前后画面优先从实时流抽帧，失败时才单独截图。默认只在失败时保留整树，策略可配置为全保留、失败时保留或关闭。

### 5.8 确定性与恢复

- **意图日志。** 派发前完成所需持久化屏障。保留当前真实持久性保证，直到替代日志已证明恢复完整性。若拆为追加日志与数据库投影，追加日志是恢复事实源，数据库从意图/结算重建；不得存在两份含义冲突的事实源。≤2ms 是测量目标，不允许省略屏障或吞掉写入失败。
- **证据封存。** 证据状态区分 allocated/pending/ready/failed。动作完成和证据完整分别结算；必需证据 ready 后才封存完整报告，失败保留原因。停止、占用失效、准备关闭与设备代际变化必须在派发原子边界生效，不能用未证明失效机制的缓存代替准入。
- **设备车道。** 每台设备一个执行者，动作串行。实时画面走独立通道，不占用车道。
- **Agent 崩溃。** Engine 自动重启 Agent，目标 3 秒内恢复，代际号加一。上一代未结算的动作按 §5.2 处理。
- **App 崩溃。** 三端分别从 logcat、崩溃报告、faultlog 中识别，作为一等事件放进时间线，测试判为 App 崩溃，而不是“找不到元素”。
- **测试级重试。** 默认关闭。开启后只能从用例开头重跑，结果标为“不稳定通过”，单独统计，超过阈值自动进隔离名单。
- **设备卫生。** 用例可以声明 `reset`（清数据或重装）、预授权限、语言和时区，执行结果进 Trace。

### 5.9 性能预算

度量口径：Engine 收到动作到返回结果，目标已经就绪，统计 P50 / P95。这些是目标值，M1 做完原型后会按实测修订一次，修订理由写进 Bench 报告。

| 动作 | Android 模拟器 | Android 真机 | iOS 模拟器 | iOS 真机 | 鸿蒙模拟器 | 鸿蒙真机 |
|---|---:|---:|---:|---:|---:|---:|
| 点击 | 60 / 150 | 120 / 300 | 250 / 500 | 400 / 800 | 200 / 400 | 300 / 600 |
| 输入 20 个字符 | 120 / 250 | 200 / 400 | 400 / 800 | 600 / 1200 | 500 / 900 | 700 / 1200 |
| 断言可见（已满足） | 30 / 80 | 60 / 150 | 150 / 300 | 250 / 500 | 120 / 250 | 200 / 400 |
| 紧凑树观察 | 30 / 80 | 60 / 150 | 200 / 400 | 350 / 700 | 100 / 250 | 200 / 400 |

整套目标：在与现有 22 条 Demo 用例等价的场景上，每端整套耗时至少快 3 倍。

| 平台 | 现在 | 目标 |
|---|---:|---:|
| Android | 94 秒 | ≤ 31 秒 |
| iOS | 312 秒 | ≤ 104 秒 |
| 鸿蒙 | 256 秒 | ≤ 85 秒 |

iOS 的下限受 XCTest 快照成本约束，这是最大的不确定项，见 §16。

---

## 6. 网络

**流量接入**，按平台如实设计：

| 平台 | 流量接入 | 证书 |
|---|---|---|
| Android | Agent 内置 VpnService，只捕获被测 App 的 UID；授权用 `appops` 预置，不支持时引导一次确认 | Lab 和 debug 包通过网络安全配置信任用户证书。release 包需要系统证书，只在模拟器或已 root 设备上可用，Studio 中明确提示 |
| iOS 模拟器 | 抓包期间自动设置 Mac 系统代理，结束后恢复；后续评估只作用于模拟器进程的 Mac 网络扩展 | `simctl keychain add-root-cert` 自动安装 |
| iOS 真机 | 扫码引导配置 Wi‑Fi 代理 | 引导安装描述文件并手动信任，这是平台限制 |
| 鸿蒙 | `hdc` 反向端口转发加代理设置 | 引导安装 |

**协议：**
- 支持 HTTP/1.1、HTTP/2、gRPC、WebSocket、SSE。
- gRPC 用项目里的 `.proto` 解码，或者走服务端反射。
- QUIC：默认拦截 UDP 443，迫使客户端回退到 TCP，然后才能解密，这是业界常用做法。

**Mock 与改写：**
- 规则用 TypeScript 写，也可以在 Studio 里编辑。规则按测试生效，测试结束自动撤销。
- 支持修改状态码、头和 body，支持延迟和断连，支持 gRPC 状态和 trailer。

**录制回放：** 录一次真实后端的流量，存成用例目录里的回放文件，CI 中按回放响应。这一招去掉了外部后端这个最大的不稳定来源，竞品都不提供。

**与测试联动：**
- 每条流量按时间窗和设备归属到当前测试步骤。
- 可以在测试里断言请求：

```ts
await expect(net.request({ path: '/api/search' })).toHaveBeenCalledWith({ query: { q: 'vilox' } })
```

**Studio 网络面板**达到 Proxyman 的水平：流量列表、过滤、请求详情、解码、WebSocket 帧、Mock 编辑；断点在 v2 再做。

---

## 7. AI

原则：AI 负责写用例和修用例，确定性代码负责跑用例。回归运行默认不调用模型。

| 能力 | 做法 |
|---|---|
| 目标探索 | 用户或代理给出目标，例如“登录后把第一个商品加入购物车”。探索代理通过同一套动作合同操作设备，看到的是带标记号的紧凑树，必要时加截图。结束后产出一份用原生选择器写的 TypeScript 用例和完整 Trace |
| 自然语言步骤 | 例如 `app.ai.tap('购物车图标')`。首次运行由模型解析成选择器或视觉锚点，结果写入用例目录下的 `vilox.ai.lock`。之后的运行只读锁文件；CI 严格模式下锁文件缺失直接失败；本地运行时可以重新解析，并给出差异供确认 |
| 失败分诊 | 失败时读取 Trace，判断是 App 缺陷、用例过时还是环境问题，给出用例补丁差异。永远不静默修改用例 |
| 视觉断言 | 显式写 `expect.visual('文字未截断')`。报告中标为“模型判断”，与确定性检查分开统计 |
| 文字识别 | 通过独立的文字识别用途配置读取 Canvas 或图片文字；识别与视觉判断消费同一份有身份的截图，不能把识别结果当成原生树事实 |

**探索代理的结构**，依据研究结论：
- 分为规划、执行、校验三个角色；
- 每一步执行后读回状态；
- 检测到循环就换策略；
- 每一步记录模型耗时和费用。

**模型：** 沿用用户显式配置的 GPT 决策服务；规划、动作决策、视觉判断、文字识别分别配置用途与能力，不在执行底座写死厂商。可配置兼容接口或本地模型，但可用性必须通过实际请求验证。

**度量：** 在 Lab 任务集上公开探索成功率、平均步数、费用，以及生成用例的回放通过率。AndroidWorld 已经接近饱和，单比成功率已经拉不开差距，所以重点比成本、延迟和能否沉淀成回归用例。

---

## 8. 编写与调试

只保留一种用例语言：TypeScript。API 刻意贴近 Playwright，降低学习成本。YAML Flow 删除：不写代码的用户用录制器，编码代理写 TypeScript 最稳。

```ts
import { test, expect } from '@vilox/test'

test.use({ app: 'dev.vilox.lab', network: { replay: 'fixtures/search.replay' } })

test('搜索无结果时显示空态', async ({ app, net }) => {
  await app.launch({ reset: true })
  await app.getByRole('textField', { name: '搜索' }).fill('vilox')
  await app.getByRole('button', { name: '搜索' }).tap()
  await expect(app.getByText('没有找到结果')).toBeVisible()
  await expect(net.request({ path: '/api/search' })).toHaveBeenCalled()
})
```

- **项目配置。** `vilox.config.ts` 里声明 `projects`，分平台或分设备，并支持分片和并行。三端选择器不一致时，可以写平台分支，例如 `app.get({ android: {...}, ios: {...} })`。
- **调试。** `vilox test --debug` 会打开 Studio，支持单步执行、暂停、拾取元素生成选择器，保存后从当前步骤继续。
- **监听模式。** 改用例文件后，在已连接的设备上自动重跑。
- **运行时。** 每条设备车道一个常驻 Node worker，每个测试新建独立上下文，不再为每个用例新起进程。worker 崩溃时，当前测试判失败，worker 池补位。

---

## 9. 入口

### 9.1 Mac App：Vilox Studio

一个 App 内置 Engine、CLI、MCP 和三端 Agent，不需要单独安装运行时。

信息结构，左侧导航：

| 页面 | 内容 |
|---|---|
| 设备 | 所有已连接设备的实时画面墙，点进去可以直接操控；右侧是 App 管理、日志、设备配置 |
| 检查器 | 画面叠加元素框，悬停高亮；给出选择器建议并标明是否唯一，可复制为 TypeScript |
| 录制 | 在画面上操作，生成代码；点击元素即可添加断言 |
| 测试 | 用例目录树，选设备运行，监听模式 |
| 运行与 Trace | 胶片式时间线；每步有前后画面、当时的元素树、该时间窗内的请求、设备日志和 Node 输出 |
| 网络 | 抓包面板与 Mock 编辑（§6） |
| 代理会话 | 实时查看 Codex 或 Claude Code 正在操作哪台设备、做了什么，可以随时接管或停止 |
| 设置 | 签名团队、模型、证书、设备卫生配置 |

菜单栏常驻状态：Engine 是否运行、设备数、正在跑的任务。

技术选型：重写后的 Tauri 2 加 React。
- 类型化客户端从协议生成，有正式的路由和状态管理。
- 视频用 WebCodecs 硬件解码 H.264。
- 同一份界面由 Engine 在本机回环地址提供，可以在浏览器中打开，为将来支持 Linux 上的 Android 和鸿蒙留路。

### 9.2 CLI

命令按人设计，不从接口自动映射：

```text
vilox devices                      列出与接入设备
vilox test [files] --project ios   运行用例，支持 --shard --debug --watch
vilox record --device <id>         录制生成用例
vilox inspect --device <id>        打开检查器
vilox net capture|mock|replay      网络
vilox trace open <run>             打开 Trace
vilox agent install --device <id>  安装或更新设备代理
vilox doctor                       环境诊断与修复建议
vilox mcp                          以 MCP 服务运行
```

退出码区分四种情况：测试失败、用例错误、环境不可用、被中断。

### 9.3 MCP：给编码代理

工具精简到 12 个左右，设计规则：
- 每个动作的返回包含效果确定性、画面差分、相关请求和证据 ID。
- 输出按 token 优化，返回带标记号的紧凑树，不返回原始 XML。
- 会话绑定工作区和设备租约，退出时自动释放。

| 工具 | 作用 |
|---|---|
| `devices` | 列出、选择、租用设备 |
| `app` | 安装、启动、停止、清数据 |
| `screen` | 读紧凑树（带标记号），可选截图 |
| `act` | 按标记号或选择器执行动作，返回差分 |
| `assert` | 等待并断言条件 |
| `net_capture` / `net_mock` | 抓包过滤、设置 Mock |
| `logs` | 读设备日志与崩溃 |
| `test_run` | 运行用例，返回摘要和 Trace 链接 |
| `trace` | 读取某一步的证据 |
| `record` | 开始或结束录制，返回生成的代码 |
| `explore` | 按目标探索，返回生成的用例 |

### 9.4 CI

- `vilox test --reporter junit,html,trace` 产出 JUnit 结果、HTML 报告和 Trace 包。
- iOS 需要 macOS 执行机。Engine 是 Go 写的，Android 和鸿蒙可以在 Linux 执行机上跑，这一点放在 M6 验证。
- 提供 GitHub Actions 示例。

---

## 10. 系统架构

### 10.1 进程

```text
 Vilox Studio（Tauri/React）   vilox CLI   vilox mcp   Node 测试 worker 池
            └───────────────┬───────────────┴────────────┘
                 Connect RPC：UDS 或本机回环 + 事件流
                            │
                 vilox engine（Go，每用户一个进程）
   api ─ device ─ action ─ runner ─ net ─ ai ─ trace ─ store
                            │  带会话/动作身份的设备承载
            Vilox Agent：Android │ iOS │ 鸿蒙
```

- Engine 由 Studio、CLI 或 MCP 按需拉起。没有客户端、也没有任务时，空闲 30 分钟自动退出，可配置。不安装常驻启动项。
- 只有一个二进制 `vilox`：`vilox engine` 运行服务，其余子命令都是客户端。

### 10.2 协议

- 唯一协议源继续是 `contracts/`：JSON Schema 加生成器，已经能生成 Go、TypeScript、Kotlin、Swift、ArkTS 和 Rust 代码。这部分是现有工程里质量最高的，保留。
- 补齐三类定义：每个方法的结果、错误码表（码、类别、HTTP 状态、说明）、按种类区分的事件。生成器同时产出类型化客户端，前端不再手写结果类型。
- 先在当前设备承载闭合 Act，利用既有连接复用；主动事件和传输编码分别验证。选择器解析、恢复、存储、传输不同时替换，以保留性能归因。没有旧协议别名、双路径自动 fallback 或内部数据迁移层。
- 版本策略：Engine 与设备代理一起发版，握手时比对版本，不一致时自动重装代理。不做兼容层。
- 错误码、动作效果、设备事件都是合同里的枚举。代码里禁止比较错误字符串。

### 10.3 Engine 模块

| 模块 | 职责 | 目标规模 |
|---|---|---|
| `device` | 发现（adb、go-ios、hdc）、Agent 安装与会话、设备车道、事件 | 5k |
| `action` | 动作合同、选择器编译、意图日志、对账 | 3k |
| `runner` | 用例调度、worker 池、分片、重试策略、隔离名单 | 3k |
| `net` | 代理、TLS、HTTP/2、gRPC、WebSocket、Mock、回放、关联 | 8k |
| `ai` | 模型网关、探索代理、锁文件、分诊 | 4k |
| `trace` | 证据写入、报告、导出 | 3k |
| `api` | Connect 服务、权限 | 2k |
| `store` | SQLite、内容寻址文件、迁移 | 1.5k |

Engine 总量目标是 3 万行左右，约为现在的一半。

### 10.4 存储

- 新数据目录 `~/Library/Application Support/Vilox`，不读取旧数据。
- 当前保留 SQLite 的持久性设置。只有独立日志的派发屏障、恢复重建、结算和故障测试闭合后，才可评估将可重建投影改为 WAL/NORMAL。NORMAL 在 WAL 下对应用崩溃与断电/系统崩溃的持久性不同，不能混称。[SQLite 官方说明](https://www.sqlite.org/pragma.html#pragma_synchronous)
- 截图、树、请求体放在内容寻址文件目录，不进数据库。
- 每次运行的 Trace 可以导出成一个自包含 zip，里面带离线查看器。

### 10.5 错误模型

每个错误都包含：
- 错误码，即协议枚举；
- 类别：参数、权限、前置条件、设备、平台、App、内部；
- 效果：未生效、已生效、不明；
- 是否可重试；
- 人类可读的说明。

CLI 退出码和 HTTP 状态都由错误码查表得出。代码里禁止比较错误字符串。

### 10.6 安全

- 单用户本机产品。UDS 目录权限 0700，并校验对端 UID。
- 浏览器入口只监听回环地址，每次启动生成随机令牌。
- MCP 继承当前用户身份。默认允许读取设备、操作已租用设备、安装 App、设置 Mock。卸载 App、清数据这类破坏性动作需要在配置里开启。
- 证据以原文保存在本机，不加密，这一点在设置页明示。
- 调用云端模型时只发送当前步骤需要的截图和紧凑树，并提供本地模型选项。

---

## 11. Vilox Agent：三端统一

可以合在一起，而且应该合。新的形态：

| | 现在 | 新设计 |
|---|---|---|
| Android | 一个 APK（自启动 instrumentation） | 一个 APK `dev.vilox.agent`：instrumentation 提供 UiAutomation，内置 VpnService 抓包，前台通知显示“Vilox 正在控制此设备”，并提供停止按钮 |
| iOS | 两个包：空壳 App `ViloxMobile` 加 XCTest Runner `ViloxAutomation`，另外依赖 xcrun 拉起 | **一个包**：只装 `ViloxAgent-Runner.app`，不再有空壳 App |
| 鸿蒙 | 一个 HAP，内含 entry、ohosTest 和预编译 C++ 桥接库 | 一个 HAP `dev.vilox.agent`，用 `aa test` 拉起后常驻；C++ 桥接库在构建时从源码生成，不再提交二进制 |

**iOS 为什么能合。**
- 能操作其他 App 的只有 XCTest Runner，普通 App 做不到。空壳 App 存在，只是因为当初把 Runner 挂在了它下面当测试宿主。
- UI 测试包可以不指定宿主 App，用 `XCUIApplication(bundleIdentifier:)` 驱动任意 App。WebDriverAgent 就是这样做的，只安装一个 Runner。

**iOS 怎么拉起，不再每次调用 xcodebuild：**
- **真机：** Engine 用已经依赖的 go-ios，经 CoreDevice 隧道直接启动 Runner。
- **模拟器：** 先尝试用 simctl 直接拉起（需原型验证）。不行就用 `xcodebuild test-without-building` 拉起一次，然后常驻。
- **签名：** 真机首次接入时，Studio 读取 Xcode 中已登录的开发者团队，自动签名 Runner 并缓存。之后同一团队的设备直接安装。

**用户视角。** 插上设备后，Studio 自动安装或更新 Agent。用户只需要做一次性的平台授权：iOS 选一次签名团队，鸿蒙真机配一次签名，Android 在必要时确认一次 VPN。

**三端一致性：**
- 三端用同一份 proto，同一份能力清单，同一个版本号。
- 共享一组一致性向量：同样的 UI 树和选择器 IR，必须得到同样的结果；同样的动作，必须得到同样的效果分类。三端测试都跑这组向量。
- 平台确实做不到的能力，在能力清单里标为不可用，Engine 在编译用例时就会拒绝。

---

## 12. Demo 重做：Vilox Lab

Lab 是专门用来证明 Vilox 快、准、稳的被测 App。三端界面一致，元素 id 和文案一致。

- 页面规格写在 `lab/spec.yaml`。三端分别用原生框架实现：Compose、SwiftUI、ArkUI。
- 配套后端 `lab/server` 用 Go 编写。

| 页面 | 验证什么 | 陷阱设计 |
|---|---|---|
| 登录与表单 | 输入、校验、键盘 | 中文、emoji、组合字符、2,000 字长文本、密码框、输入法改写标点 |
| 长列表 | 滚动定位、虚拟化 | 1,000 行虚拟列表，横竖嵌套滚动，下拉刷新，无限加载 |
| 动画与转场 | 等待与坐标正确性 | 入场动画中的按钮，旁边永远转圈的加载动画，转场中坐标滞后 |
| 弹层与遮挡 | 命中检查 | 对话框、底部弹层、Toast、半透明遮罩盖住的按钮、系统权限弹窗 |
| 重名元素 | 唯一性 | 10 个同名“删除”按钮，动态生成的 id |
| 手势 | 手势精度 | 拖拽排序、图片捏合缩放、长按菜单、双击 |
| 键盘 | 焦点与遮挡 | 键盘盖住输入框，回车提交，收起键盘 |
| 混合页 | WebView | 网页表单、跨域 iframe、网页与原生互跳 |
| 网络 | 抓包、Mock、断言 | REST、gRPC、WebSocket、SSE、HTTP/2 各一屏；慢请求、失败、重试界面 |
| 生命周期 | 恢复与崩溃 | 深链、前后台切换、冷启动、“崩溃”按钮 |
| 随机延迟 | 自动等待 | 每次渲染随机延迟 0–2 秒；用例里出现睡眠就判失败 |
| 业务流 | 端到端 | 浏览、详情、加购、下单、订单列表 |

后端提供：
- 确定性接口；
- 故障注入：延迟、断连、错误码；
- 状态查询接口，供测试断言“后端确实收到了请求”。

Lab 套件约 60 条用例，三端共用，它同时承担三个角色：
- 产品验收；
- 夜间回归；
- Vilox Bench 基准。

Bench 用同一个 Lab 跑 Appium 和 Maestro 的等价脚本，按公开方法对比单步延迟、整套耗时和不稳定率。

---

## 13. 质量体系：不搞单测海

测试按所保护的行为取舍，删除镜像实现和重复证明，保留未知输入不重放、停止/取消、持久化恢复和资源隔离等不变量。新代码按以下四层组织：

| 层 | 内容 | 何时跑 |
|---|---|---|
| Lab 场景套件 | Vilox 在模拟器或真机上跑 Lab，这是主要证明 | 夜间跑模拟器，发版前跑真机 |
| Agent 一致性向量 | 一组 JSON 输入和期望输出，三端都跑 | 每次提交 |
| 假 Agent | Go 实现，可按平台参数化，用来跑 Engine 的集成路径：动作合同、对账、隔离、网络关联 | 每次提交 |
| 纯算法单测 | 只测选择器编译、帧编解码、Mock 匹配、gRPC 解码这类纯函数 | 每次提交 |

规则：
- 不以测试代码占比衡量质量；每项测试必须有具体失败触发和可观察结果。
- 每条测试必须保护一个用户可见行为，或者 §3.4 列出的一条不变量。
- 测试里不准写睡眠，不按界面文案断言（用 id），不测私有实现细节。
- 每次提交的检查在 5 分钟内完成。

公开的度量面板：按平台列出 Bench 的单步 P50 和 P95、整套耗时、不稳定率。

---

## 14. 仓库与工程

- **演进方式。** 在 `v2` 分支基于 main 改造。保留 `engine/`、`contracts/`、`device/`、`desktop/`、`worker/` 的工程骨架，按本方案逐模块重塑。每一步都能构建、能回归，完成一个里程碑合入一次 main。
- **不做兼容。** 旧数据目录、旧协议、旧持久化格式可以直接废弃，不写迁移代码。
- **Demo 替换。** 现有 Demo 由 Vilox Lab 替换，放在 `lab/`。
- **工具链全部锁定**：Go 的 toolchain 行、Node 版本、Gradle wrapper、Rust 工具链。版本号只有一个来源。
- **构建入口统一**为 `make` 加 Go 写的 `tools`，替代现在的 Python 单行脚本。
- **验收收据放进 CI 产物**，不写进文档。`checks/` 目录移出 Git。本机 9.7 GB 的 `.checks/` 删除前会再确认一次。

---

## 15. 交付路线

| 里程碑 | 内容 | 出口标准 |
|---|---|---|
| M0 Android 快链路 | 在现有 Android 执行器上实现一次往返动作：定位、等待、执行、校验都在设备端完成。证据改为后台写入，意图日志之外不再同步刷盘。每条设备车道一个常驻 Node worker | Android 模拟器点击 P50 ≤ 80ms；现有 Demo 套件 Android 整套 ≤ 31 秒；执行器被杀后 3 秒内恢复，不明动作经对账消解 |
| M1 三端快链路 | iOS 收敛为单一 Runner 包，去掉空壳 App；鸿蒙同样改造；三端一致性向量；Lab 前 6 屏 | 达到 §5.9 预算，或给出实测下限与修订理由；陷阱屏误点为 0 |
| M2 运行器与 Trace | 用例语言收敛为 TypeScript，删除 YAML Flow；并行与分片；Trace 报告；命令行重组；失败分类按阶段、错误码、类别三维记录 | Lab 套件三端模拟器全过；千次连跑不稳定率 < 0.1% |
| M3 网络与 B 站扩展包 | 三端自动接入代理与证书；按测试作用域的 Mock，支持 method、query、body 匹配；录制回放；请求断言；§18.3 的全部 B 站协议能力 | bmitmproxy 的全部必需能力可用；gradation_air 试点用例需要的网络能力齐全 |
| M4 Studio 重做 | 设备墙、检查器、录制、Trace、网络面板、App SDK 工具面板 | 新用户 10 分钟跑通第一个录制用例；GoblinX 桌面的每个页面都有对应 |
| M5 AI、MCP 与 SDK 桥 | 探索生成用例、AI 锁文件、失败分诊、精简 MCP、由业务扩展承接外部 App SDK 互操作 | 公布 Lab 任务集的探索成功率和回放通过率；kntr 里的 SDK 不改代码即可接入 |
| M6 迁移 gradation_air | 转换器；`test_popular` 与 OGV 套件试点；Android 与 iOS 用例合并 | 试点用例在 Android、iOS、鸿蒙通过；整套耗时比原 Appium 版快 5 倍以上 |
| M7 团队服务 | 采用 Vilox 自身任务协议提供 Vilox Hub：用例库、共享 Mock、任务下发、报告归档、企微通知 | Hub 能下发、取消和结算 Vilox 任务，并覆盖团队所需的资源隔离与报告能力 |
| M8 Bench 与发布 | 与 Appium、Maestro、GoblinX、gradation_air 的公开对比；签名公证；文档 | Bench 报告公开；安装包签名并公证 |

先模拟器，后真机：每个里程碑先在三端模拟器上达到出口标准，再上真机回归。

当前进度、已验证范围和每个未完成工作项的具体要求见 [V2-PROGRESS.md](V2-PROGRESS.md)。

## 16. 风险与取舍

| 风险 | 应对 |
|---|---|
| iOS 延迟受 XCTest 快照成本限制，预算可能达不到 | M1 优先做 iOS 原型：只请求需要的属性，按子树查询，关闭全局空闲等待。达不到预算时如实修订，不靠放宽校验提速 |
| iOS 私有 API 随 Xcode 版本失效 | 私有调用集中在一个最小 shim 里；CI 加 Xcode beta 冒烟 |
| 鸿蒙 API 差异与签名门槛 | 设定最低 API 版本；能力清单按 API 版本声明；签名流程写进接入向导 |
| iOS 真机抓包要手动信任证书 | 引导流程做到 3 步以内；明确标注这是平台限制 |
| Android release 包不信任用户证书 | 支持 debug 包、模拟器系统证书和录制回放；Studio 中提示原因 |
| 整体重写周期长 | 竖切优先，每个里程碑都有可用产物和度量门槛；旧版在 Git 历史里，可以随时对照 |
| 模型费用和延迟 | 回归默认零调用；锁文件缓存；支持本地模型 |
| App SDK 兼容依赖 kntr 里的 SDK 协议不变 | 按现有帧格式和工具名实现；协议变化时由 Vilox 跟进，SDK 不需要改 |
| gradation_air 转换覆盖率不足 | 转换器只处理规则化写法；坐标、模板、OCR、视觉调用标记出来，在 Studio 里由 AI 重新解析后人工确认 |

---

## 17. 已确认的决定

1. 范围包括 Engine、Studio 和三端原生执行器。
2. 修复错误码，接受可见行为变化。
3. 不做旧数据、旧协议兼容；在 `v2` 分支基于 main 演进，不从零重写。
4. 文档重排和仓库清理可以做；不可恢复的删除执行前再确认。
5. 先模拟器，模拟器全部通过后再上真机。Apple 开发者团队和华为签名都已具备。
6. 最低系统版本：Android 8.0、iOS 16、鸿蒙 API 20。
7. 保留用户已配置的 GPT 决策服务；模型和视觉/OCR按用途配置，不在底座写死厂商。更换默认模型须是显式产品决定。
8. 命名：Vilox Studio、Vilox Agent、Vilox Lab。

---

## 18. 替代内部工具

### 18.1 现状

| 工具 | 谁在用 | 做什么 | 主要短板 |
|---|---|---|---|
| GoblinX | 移动开发者 | 抓包与 Mock（bapi gRPC、Moss、Neuron 埋点）；三端设备桥接；App 内 SDK 调试工具；Tauri 桌面；驱动本机 claude 或 codex 命令行的 AI 代理；可提炼回放脚本 | 每次工具调用都新起一个 Python 子进程；每步要一次约 3.5 秒的模型往返；动作靠 adb shell 或 hdc shell 逐条拉起；前后取证串行，每张约 0.65 秒；回放脚本是绑定单台设备的坐标；服务监听 0.0.0.0 且无鉴权；所有人共用一份提交进仓库的 CA |
| goblinx-admin | 开发与测试负责人 | 自然语言用例库、用例自带 Mock、批量下发到各人 Mac 执行、失败归因、复盘、知识库、回放脚本治理、日报 | 设备清单只在单实例内存；任务按先进先出扫描、无优先级；无团队与权限隔离；产物桶公开可读；Mock 只按路径匹配静态响应 |
| bmitmproxy 与 Hassan | 开发与测试 | mitmproxy 10.3.1 加补丁；从 BSR 解码 gRPC；`x-bili-*-bin` 头解码；Neuron RecordIO；按场景的 Mock 与业务错误码；环境切换与染色；Hassan 远端规则和 hosts | Mock 不按 method、query 匹配；流量最多保留 500 条；深度猴子补丁绑死 mitmweb 版本；无鉴权；2025 年只有 17 次提交 |
| gradation_air | 测试团队（广告约占 94%） | pytest 加 Appium 1.20 手写用例；mitmproxy 7 改写响应；解码 infoc 埋点和广告计费、UI 上报做断言；PaddleOCR、模板匹配和视觉模型定位 | 见下表 |

gradation_air 的规模与问题，来自对仓库的静态统计：

| 指标 | 数值 |
|---|---:|
| 手写测试函数 | 2,308 |
| 测试代码 | 约 14.9 万行 |
| `time.sleep` 调用 | 8,287 |
| 平均每个测试的固定睡眠 | 约 26 秒 |
| 写死像素坐标的点击 | 280 |
| Android 与 iOS 同名重复的测试 | 433 |
| 鸿蒙用例 | 0 |
| 每台 Mac 可同时跑的设备 | 每平台 1 台，最多 2 个代理端口 |

另外，它的 Node 12 和 Appium 1.20 都已停止维护；手机代理靠手动设置；失败截图的保存代码被注释掉了，报告里实际没有截图；仓库里没有 CI 配置。

### 18.2 Vilox 怎样更强

| 对比项 | 现在 | Vilox |
|---|---|---|
| 单步动作 | GoblinX：模型往返约 3.5 秒，加子进程、adb 或 hdc 拉起和串行取证；gradation_air：Appium 往返加固定睡眠 | 设备代理一次往返，目标 60–400ms；证据后台写入 |
| 回归时的模型调用 | GoblinX 每步都调用模型；gradation_air 的视觉定位每次都调用 | 默认零调用，AI 解析结果写入锁文件 |
| 回放可移植性 | GoblinX 脚本是坐标，只能在产出它的那台设备上跑 | 原生选择器，跨设备、跨平台都能跑 |
| 等待 | gradation_air 靠睡眠，平均每个测试约 26 秒 | 设备端事件驱动，零固定睡眠 |
| 三端写法 | gradation_air 的 Android 和 iOS 各写一份；没有鸿蒙 | 一条 TypeScript 用例跑三端，平台差异用局部覆盖 |
| 网络断言 | gradation_air 先睡 3 秒再筛记录；GoblinX 和 bmitmproxy 只能看 | 按步骤归属的请求断言，条件满足立即返回 |
| Mock | 只按路径匹配；全局可变规则，需要每个用例前手动清空 | 按 host、path、method、query、body 匹配；按测试作用域生效，结束自动撤销 |
| 流量存储 | bmitmproxy 最多 500 条 | 磁盘存储，无硬上限 |
| 并行 | gradation_air 每平台 1 台 | 每台设备一条车道，同时跑多台 |
| 证据 | gradation_air 失败截图缺失；GoblinX 有前后证但串行采集 | 每步前后画面、元素树、请求、日志都在同一条时间线 |
| 接入 | 手动设代理、手动装证书；GoblinX 的 iOS 路径需要改 sudoers | 自动接入；每台 Mac 生成自己的 CA；不需要 sudo |
| 安装 | `curl | bash` 拉源码，升级时强制切到 main | 一个签名并公证的 Mac App |
| 安全 | 0.0.0.0 无鉴权服务；共用 CA 私钥提交在仓库 | 只监听本机；本地套接字校验用户；每台 Mac 独立 CA |

要吸收的好做法：
- **GoblinX 的证据账本。** 取证前先分配证据 ID；“证据采到了”和“动作成功了”分开记录；坐标手势同时留前后两张图；结论必须引用证据 ID。
- **goblinx-admin 的失败分类。** 按阶段（下发、拉取、准备、执行、校验）、错误码、类别（基础设施、代理、业务、环境）记录，并标注是否可重试；未知错误码一律算基础设施，不污染业务通过率；“任务跑完了”和“检查通过了”是两件事。
- **阶段自带清理，倒序回滚。** 谁注入的 Mock 和环境谁撤销；取消时也要把清理跑完；清理结束前设备不释放。
- **回放三态。** 回放结果分通过、失败、无法判定；无法判定时从冷启动交给 AI 接手；连续两次无法判定自动停用该回放。Vilox 的回放用选择器而不是坐标，所以停用会少得多。
- **租约与饿死检测。** 设备会掉线，本机任务队列同样需要租约、重试上限和饿死检测。
- **复盘和知识库。** 运行后提出用例修改建议，由人确认后应用；按 App 和页面沉淀知识，按反馈打分。

### 18.3 B 站扩展包

B 站能力属于可独立分发的业务扩展，项目显式启用；可随 Vilox 更新分发，但不能成为公共引擎不可拆卸的业务依赖。通用底座拥有网络捕获、描述符注册、解码与断言扩展入口；业务扩展拥有 Neuron/infoc、业务错误码、Hassan 环境和 App SDK 工具。目前 `engine/internal/netplane/bilibili` 是未接入的业务模块实现位置，不代表可分发插件已完成，接入前须落实独立打包边界。

- **描述符管理。** 支持三种来源：从 BSR 拉取、从本地 bapis 仓库用 protoc 编译、导入 `.desc` 文件。可以切换分支或引用。按请求路径解析出 gRPC 方法，保留现有的两条特殊映射。
- **gRPC 编解码。** 5 字节长度前缀帧；gzip、deflate、zstd、identity 压缩；没有帧的裸 protobuf 也能解码；兼容 HTTP/1 上把 trailer 折进头的情况。
- **业务错误码 Mock。** 按现有规则生成：`-509` 映射为 gRPC 状态 8，`-503` 映射为 14，其余为 2；附带 `grpc-status-details-bin` 和 `bili-status-code` 头。
- **元数据头。** 解码全部 `x-bili-*-bin` 头，包括 locale、metadata、fawkes、restriction、exps、device、network。
- **Moss 与长连接。** 解包和重新打包 `BroadcastFrame`；广播和弹幕长连接实时按消息展示；视频 CDN 只透传不缓存。
- **Neuron 埋点。** 解码 `dataflow.biliapi.com` 上报的 RecordIO（含 CRC8 校验）和 `infoc.AppEvent`，可以直接断言：

```ts
await expect(neuron.event('pgc.pgc-video-detail.more-related.all.click')).toHaveBeenReported({ extendedFields: { epid: '96852' } })
```

- **广告上报。** 解码计费上报、UI 事件上报和第三方监测链接。提供关联 ID：注入到 Mock 的广告数据里，再按它筛选上报，替代 gradation_air 手工写的 `test_identifier`。
- **环境与染色。** 支持 fat1、uat、pre、prod 环境：hosts 来自 Hassan，带离线缓存，可以本地覆盖。支持全局注入 `x1-bilispy-color` 染色头。
- **导入。** 把 Hassan 远端规则只读导入为独立场景，不做破坏性同步；一次性导入旧 mitmweb 的 `~/mitmproxy/<host>/<path>` Mock 目录。
- **其他。** AVIF 图片预览；导出 curl 和 grpcurl 命令。

### 18.4 App SDK 桥

GoblinX 的 App 内调试 SDK 在 kntr 仓库里，已经接入 B 站 App 的调试包。Vilox 按它现有的协议实现桥接：JSON-RPC 2.0，4 字节长度前缀帧，设备端口 19820；模拟器由 SDK 主动连到 Mac 的 19820。这样 SDK 不用改任何代码。

SDK 提供的工具组在用例、MCP 和 Studio 设备面板里都能直接调用：账号、剪贴板、数据库、DeviceDecision、设备信息、通用设置、播放器、路由跳转、沙盒文件、视图树、WebView。

```ts
await app.sdk.router.navigate({ url: 'bilibili://pgc/season/5598' })
await app.sdk.account.login({ account: 'qa-01' })
```

连接只走 adb forward、hdc fport 或 usbmux 隧道，不暴露到局域网。

### 18.5 团队服务：替代 goblinx-admin

- **团队服务采用 Vilox 自身协议。** 不为旧 goblinx-admin 增加内部 worker 兼容入口；外部业务 SDK 互操作由业务扩展明确承接，不改变通用底座协议。
- **第二步：Vilox Hub。** 提供用例库、共享 Mock、任务下发、报告归档、企微通知、日报，并补上 admin 缺的部分：团队和项目隔离、权限、任务优先级、设备实体、私有产物存储。Mock 支持 method、query、body 匹配和场景。
- **本地优先不变。** 没有 Hub 时 Vilox 完整可用。Hub 只负责共享和调度，执行与证据仍在本机。

### 18.6 迁移 gradation_air

- **转换器。** 提供 `vilox migrate gradation-air`，按语法树把 pytest 用例转成 Vilox TypeScript 用例：

| gradation_air 写法 | Vilox |
|---|---|
| `rewrite_rules['responses'][url] = fn` | `net.mock(...)` |
| `rules_store.记录*(...)` | `net.capture(...)` 或 B 站扩展包的上报断言 |
| `helper.find(text).click()` | `app.getByText(text).tap()` |
| `time.sleep(n)` | 删除，由下一条断言的自动等待替代 |
| `assert len(filtered) == 1` | `expect(...).toHaveBeenReported({ times: 1 })` |
| 写死坐标、模板匹配、OCR、视觉模型定位 | 标记出来，在 Studio 里由 AI 重新解析，人工确认后锁定 |

- **Mock 数据。** 直接复用 `extract_test_data.py` 产出的每个用例最终 JSON，不翻译 Python 里的字典修改代码。
- **合并平台。** 433 对同名的 Android 和 iOS 用例合并为一条用例，平台差异用局部选择器覆盖。用例数量预计减少约一半，同时自动获得鸿蒙版本。
- **复用领域逻辑。** 把计费上报和 UI 上报的期望构造、比对逻辑移植进 B 站扩展包。
- **视觉能力。** 文字识别和视觉判断采用按用途配置的适配器；以截图身份、区域和来源约束结果。截图基线比对保留，模型解释差异不能替代确定性比对。不能为完成迁移而重新引入写死的本机 OCR。
- **试点顺序。** 先迁 `test_popular`，它规模小，但覆盖 gRPC Mock、计费上报和模板点击；再迁 117 个 OGV 用例；最后是 viewunite、feed、story 等大文件。

### 18.7 能力对照

| 能力 | 来源 | Vilox | 里程碑 |
|---|---|---|---|
| 抓包、过滤、详情、导出 | GoblinX、bmitmproxy | 内置代理与网络面板 | M3 |
| bapi gRPC 解码与编辑 | GoblinX、bmitmproxy、gradation_air | B 站扩展包：描述符管理与 gRPC 编解码 | M3 |
| Moss 长连接 | GoblinX、bmitmproxy | B 站扩展包 | M3 |
| Neuron 与 infoc 埋点 | GoblinX、bmitmproxy、gradation_air | B 站扩展包，可断言 | M3 |
| 场景 Mock、业务错误码、延迟、注入请求头 | bmitmproxy | 按测试作用域的 Mock | M3 |
| 环境切换与染色 | GoblinX、bmitmproxy | B 站扩展包 | M3 |
| 限速 | GoblinX | 网络规则 | M3 |
| 三端设备操作、实时画面、录屏、崩溃与日志 | GoblinX | Vilox Agent 与 Studio | M0–M4 |
| 中文输入 | GoblinX、gradation_air | 原生文字输入（§5.6） | M0–M1 |
| App SDK 工具 | GoblinX | App SDK 桥 | M5 |
| AI 执行自然语言用例 | GoblinX | 探索代理，产出确定性用例 | M5 |
| 证据与 Trace | GoblinX | Trace 时间线 | M2 |
| 回放脚本 | GoblinX、goblinx-admin | 选择器用例与 AI 锁文件 | M2、M5 |
| 用例库、批量下发、失败归因、复盘、知识库、日报 | goblinx-admin | Vilox 自身协议与 Vilox Hub | M7 |
| 手写回归套件 | gradation_air | 转换器与 TypeScript 用例 | M6 |
| 文字识别、模板匹配、截图比对 | gradation_air | 本机文字识别、视觉断言、基线比对 | M5–M6 |
| 标签过滤、失败重跑、报告与企微通知 | gradation_air | 标签、重跑失败、JUnit 与 HTML 报告、Webhook | M2、M7 |

## 附录：来源

内部工具：
- GoblinX：https://git.bilibili.co/app-public/goblin-x
- goblinx-admin：https://git.bilibili.co/deepblue/goblinx-admin
- bmitmproxy 与 Hassan 客户端：git.bilibili.co/middleware/mitmproxy-addons
- gradation_air：https://git.bilibili.co/business/gradation_air

竞品：

- Appium 3 与驱动：https://appium.io/docs/en/3.5/ecosystem/drivers/ ；WDA 快照设置：https://appium.github.io/appium-xcuitest-driver/6.2/reference/settings/ ；appium-mcp：https://github.com/AppiumTestDistribution/mcp-appium
- Maestro 稳定判定（维护者说明）：https://github.com/mobile-dev-inc/Maestro/discussions/2834 ；Maestro MCP：https://maestro.dev/mcp
- Detox 同步机制：https://github.com/wix/Detox/blob/master/docs/articles/how-detox-works.md
- Xcode 26 录制与回放：https://developer.apple.com/videos/play/wwdc2025/344/ ；Android Studio Journeys：https://developer.android.com/studio/gemini/journeys
- 鸿蒙 UiTest：https://developer.huawei.com/consumer/en/doc/harmonyos-references/js-apis-uitest ；hmdriver2：https://pypi.org/project/hmdriver2/
- Midscene：https://midscenejs.com/platforms/ ；mobile-mcp：https://github.com/mobile-next/mobile-mcp
- mobile-use 论文：https://arxiv.org/abs/2602.07787 ；Mobile-Agent-v3：https://arxiv.org/abs/2508.15144 ；MobileWorld：https://arxiv.org/html/2512.19432
- Proxyman：https://proxyman.io/charles-proxy-alternative ；Reqable gRPC：https://reqable.com/en-US/docs/capture/grpc ；mitmproxy 12：https://mitmproxy.org/posts/releases/mitmproxy-12/ ；HTTP Toolkit Android：https://httptoolkit.com/docs/guides/android/
- BrowserStack MCP：https://www.browserstack.com/docs/browserstack-mcp-server/tools/app-automate ；Firebase Test Lab 迁移：https://firebase.google.com/docs/test-lab/migrate-faq
