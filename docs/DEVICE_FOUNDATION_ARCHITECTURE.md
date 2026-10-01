# MTest 设备底座：跨平台执行与开源采用决策

> 鸿蒙部分已更新为一个对外 driver：默认官方 UiTest CLI，TestKit HAP 为明确启用的增强通道；当前代码与验收边界见 [鸿蒙统一驱动](foundation/HARMONY-UNIFIED-20260929.md)。本文保留早期选型记录。

## 产品边界与问题

MTest 产品只服务哔哩哔哩开发自测与测试回归。底座是可独立使用的设备执行库，不掺入广告字段、PB、Mock 或业务结论。OOPS/知识检索负责理解需求和源码；MTest 负责将测试意图变为可验证执行，不能再复制一套知识入口。

现有问题不只是 iOS 输入失败：平台树语义不一致、简化 Runner 缺少成熟的目标/状态处理、测试仅覆盖带固定 ID 的诊断页、模拟器经验被外推到真机、业务会话与新 runtime 尚未完全汇合。改变命令名或多写几条重试不能解决这些问题。

## 统一结构

```
Bilibili 工作台 / 当前 AI 编码入口 / 测试团队 CLI
                    │
           同一命令契约（SDK / CLI / MCP）
                    │
  Run 调度：用例/场景 × 平台版本 × 可用设备
  ├─ 场景、Mock、账号与设备资源隔离
  └─ 可并行用例分片；有顺序依赖的用例仍串行
                    │
  Device Runtime：prepare → lease → observe → resolve → act → verify → release
  ├─ 一台设备一个动作所有者；不同设备并行
  ├─ 请求回执、截止时间、部分完成、取消、未知结果与恢复
  └─ 原始树/截图/动作/网络证据按同一任务和时间范围关联
                    │
  Android Backend       iOS Backend           Harmony Backend
  UiAutomator2          vendored WDA           HDC + UiTest/Hypium
  ADB / UiAutomation    XCTest + simctl/USB    hmdriver2 source reference
                    │
            真机与模拟器各自验收
```

AI 是上层规划/定位/判读能力。已知导航和断言在本地执行；AI 只处理未知路径、控件歧义和视觉目标。不能将“让大模型连续点截图”作为唯一执行器，也不能把 AI 描述“看起来正确”作为协议、曝光、请求参数等业务断言的替代。

## 开源采用矩阵

| 层 | 源码依据 | MTest 决策 | 边界 |
|---|---|---|---|
| Android 原生执行 | Appium UiAutomator2 的 element cache/commands；OpenATX `uiautomator2/core.py`、`_selector.py`；MobileCLI `UiAutomationFactory.java`、`DeviceServer.java`、`UiTreeSerializer.java` | 以常驻 UiAutomation/UiAutomator2 服务为主线，复用成熟选择器、输入和控件查询。现有 Accessibility helper v6 保留为实测基线；新通道通过同一测试后再替换默认 | 不把反射隐藏 API 方案未经 ROM 测试直接切默认；不因读取失败换通道后重复动作 |
| iOS 原生执行 | Appium WebDriverAgent `FBElementCommands.m`、`FBElementCache`、`XCUIElement+FBTyping.m`、`XCUIElement+FBIsVisible.m`、`XCUIApplication+FBHelpers.m`；mobile-next 真机代码也借助 WDA | 将固定版本 WDA 源码纳入 `vendor/WebDriverAgent`，本地编译自己的 Runner。真机/模拟器共用 WDA 驱动，不再让简化 Swift Runner 承担生产定位/输入 | 不要求用户安装完整 Appium；Xcode/Apple 签名是系统前提。上游私有 XCTest/AX 兼容也要按 Xcode/iOS 版本验收 |
| Harmony 原生执行 | hmdriver2 `_client.py`、`_uiobject.py`、`driver.py`；HDC/UiTest | 复用 UiTest/Hypium API 与 HDC 转发方式，独立 Harmony adapter；先识别是真正 Harmony NEXT 还是仍通过 Android/ADB 运行的设备 | 当前是待落地/待实机验证项，不宣称已实现；不能按手机厂商名判断协议 |
| 公共执行面 | agent-device `runtime-command-surface.ts`、interaction resolution/post-action observation、managed owner/cleanup | CLI、MCP、SDK 共用 runtime；按设备保活服务，规范所有权和错误。动作结果与后置观察分离 | 不复制整套产品状态/命令历史，保留 MTest 已验证的设备锁与 journal |
| 定位/等待 | Mobilewright `locator.ts`；Maestro `Maestro.kt` 的 settle/target refresh | 支持 ID、文字、标签、类型和容器作用域；执行前刷新；用明确条件等待；确定性步骤成批执行 | 不默认取第一个重复匹配，不在等待到期后点击最后位置 |
| AI/视觉 | Midscene `android/device.ts`、`agent-tools.ts`、shared CLI、core agent/task-cache | 工具定义生成入口；自然语言计划与设备操作解耦；视觉定位/断言作为可选择能力；缓存可复用计划而非陈旧屏幕坐标 | 视觉定位前后绑定屏幕/窗口/方向；模型不可越过运行时限制，也不负责吞掉失败 |
| 画面与多设备 | scrcpy server/control/video 思路；STF 的设备归属/cleanup；MobileCLI AVC hub | 持续预览与按需验收截图分开；多个观察者共用流；同设备动作串行，多设备独立会话 | 不把预览帧当判定时刻截图，不为每个观察者启动新采集器 |
| 跨入口复用 | Midscene 工具定义生成 CLI；agent-device runtime families | 延续 `operations.ts` 统一参数契约；入口只处理输入输出 | 功能“implemented”只表示代码存在，设备可执行还需实时前置检查 |

## 已核实但不照搬的上游行为

- OpenATX `core.py/jsonrpc_call` 在部分 HTTP/UiAutomation 错误后重启并重发原 RPC。MTest 对未知结果的写操作不采用这一通用重发策略；先查状态再决定。
- hmdriver2 `_kill_uitest_service` 会按进程命令匹配并 kill 已有 singleness 服务。MTest 只停止明确属于本次会话的服务；遇到外部占用报冲突。
- hmdriver2 读取版本的一条接收路径只做一次 4096 字节 recv。新 adapter 必须按协议完整接收并验证边界，不能把截断树当完整树。
- Midscene 的一条 Android 清空路径采用有限次数按键；Appium 某输入路径会把残留文字视作 hint。MTest 要读回预期值，不能仅凭操作返回判空。
- Mobilewright 的读取版本在部分等待到期路径接受未稳定目标，且有值缺失视为空的逻辑；MTest 不采用这些行为来证明测试通过。
- WDA 默认可以启动第二个 MJPEG 服务并使用较宽监听范围。MTest 的源码补丁限定 loopback、每次运行鉴权、默认不启动 MJPEG；不改变其控件/输入核心实现。

## 共同合同，而不是把三平台压成同一种系统

1. **发现/准备**：返回 OS 与执行后端、真机/模拟器、工具/Runner 版本、签名/信任/连接条件。看见设备不等于可以执行。首次准备和每条用例执行分开，只有源码哈希变化才更新助手。
2. **观察**：明确 App/窗口、逻辑尺寸与像素尺寸、方向、采集时间、树范围和完整性。visible、hittable、enabled、editable 分开；未知不能被转换为 true。树缺失/被截断不能证明元素不存在。
3. **定位**：App 提供 ID 时使用 ID；没有 ID 时用平台原生标签/类型/谓词/容器关系。解析结果包含原生控件身份和当前快照引用；重复目标报歧义。点击前在原生层检查失效/位置/可操作性。
4. **执行**：单设备串行。点击、滑动、填充都有自己的语义；clear 与 append 不能混淆。回执区分未派发、已派发、已确认、未知。不把 POST 成功等同 UI 正确。
5. **等待**：等待可见、可点击、值相等、页面就绪或指定条件，而非每步固定 sleep。一个总预算穿透解析、原生调用和确认；超时保留证据，底层仍在执行时保持占用。
6. **恢复**：重连并取新状态，不自动重放旧动作、不删除 App 数据、不用重启掩盖错误。正常用例复用 App，只在用例前置条件明确要求时冷启动。
7. **接口差异**：iOS 没有通用返回键，要点击页面返回控件；Harmony/Android 系统返回能力独立声明。平台特有能力仍可暴露，不能为了“统一”伪造支持。
8. **关闭**：关闭自己创建的会话、Runner、转发和录像，核对进程退出后释放设备锁；不扫杀、不抢占其他工具的会话。

## 如何服务广告测试，而不把广告逻辑塞进底座

上层按广告位/场景维护逻辑用例与语义数据模型；Android HTTP、Android gRPC、iOS PB/DTO 差异在独立映射层处理。同一“场景变体”可以生成不同平台的具体响应，不能假定一份原始 JSON 在各平台字段完全相同。

每次运行选择场景变体、设备与包版本，绑定自己的 Mock 会话、流量窗口与证据。多台 Android 分片加速，iOS 同时执行；日常调试可以作为另一个隔离任务。共享账号状态会产生冲突的步骤需要账号资源约束，不能仅按设备数并发。

验收依次证明：数据变体确实命中 → 页面走到了指定场景 → UI/交互符合要求 → 请求、返回、曝光等业务断言有证据。截图比较只是其中一类断言，不是全部测试。对照版本与团队批准的视觉基准分别管理，不能每人悄悄更新一份。

## 落地顺序与验收门槛

不是同时重写所有平台后再宣布完成：先固定共同合同和测试夹具，平台 adapter 必须通过相同合同；硬件能力另列版本矩阵。

- 当前优先：用 vendored WDA 把 iPhone 和模拟器接入同一 CLI，验证 Bilibili 无 ID 输入、中文、清空、定位、滑动、窗口切换与资源释放。
- Android：保留 v6 实测基线，做 UiAutomator2 常驻通道对照迁移；至少涵盖原生 View/CMP/WebView、OEM 后台限制、遮挡、长文本、中文、取消/超时和同机占用。
- Harmony：接入 HDC 后先核对版本/UiTest API，跑同一控件夹具和 Bilibili 基础导航；再验证广告业务。没有设备证据前保持未验收。
- 并发：Android/iOS/Harmony 每种能力独立通道，统一调度；不是“最多三路”，也不是“同一设备同时跑多个 case”。
- 速度：分别测冷启动、暖态取树、定位、操作到 UI 稳定、截图、证据保存和模型调用；输出 p50/p95、失败率与样本数。不能用少量 smoke 数字比较整个项目，也不能承诺超越某基准而不运行对应评测。

## 当前状态须如实保留

CLI/SDK/MCP 的公共合同与 Android 一轮实测已有证据；新的 iOS WDA 接入正在实现。Harmony 主线与合同已明确，但 adapter 尚未完成。此前简化 Swift Runner 的新定位试验保存在 `outputs/ios-unified-fix/experiment-v2`，不混入默认执行路径。

核心采用原则：平台控件/输入能力优先纳入成熟开源源码并保留版本/改动记录；MTest 自己实现跨平台任务、隔离、证据和业务验收。凡是改动上游行为，都必须指出原因并提供对应测试。
