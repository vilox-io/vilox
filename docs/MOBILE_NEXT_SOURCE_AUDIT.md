# Mobile Next 源码复核与 MTest 改造顺序

审计日期：2026-09-25。本文是设计与源码审计结果，**不是已交付功能清单**。审计阶段只新增本文；随后实施的实际状态见 [实施与验收](DEVICE_UPGRADE_DELIVERY.md)。下方“当前状态”保留审计时点，不能作为改造后的状态。

## 结论

独立设备库只是第一步。MTest 下一步应补强“观察是否完整、目标是否唯一、动作是否生效、证据是否足够”这条链，然后优化常驻通信、批量执行和调试体验。继续增加截图工具或模型提示词，不能代替这些工作。

Mobile Next 值得借鉴四层分工：mobilecli 负责设备通信，devicekit-ios 负责 iOS runner，mobilewright 负责定位与执行语义，mobile-mcp 面向 AI 提供精简入口。MTest 保持自己的实现与运行时，不要求用户额外安装这些产品。

它们不能代替广告测试设计：广告位、网关字段、PB/DTO 映射、Mock 约束、展点关联、平台差异和业务预期，仍由 MTest 的广告测试层处理。OOPS 继续负责知识与源码查询的编排和来源规则。

## 审计范围与版本

阅读了设备协议、Android 常驻服务、iOS 取树和通信、定位器、WebView、设备池、Inspector、视频分发、环境诊断、MCP 输出等主要链路；没有逐行审计四个仓库全部代码，也没有对上游跑完整测试集。

本地源码 HEAD 与本轮 `git ls-remote origin HEAD` 返回值一致：

| 仓库 | 审计提交 |
| --- | --- |
| mobile-next/mobile-mcp | `18d0e8c44ef4dbc4113d57ee917c51f2da5678d4` |
| mobile-next/mobilewright | `32e8a9e6bf2c9b6b79fb4dd56d7b3d871b73be0c` |
| mobile-next/mobilecli | `8fccb4d8462ad3146ab812f0321688631f299de7` |
| mobile-next/devicekit-ios | `158bf7feae57c45dce7243b9722c310977bcaf4b` |

MTest：`main`，HEAD `2cf3ac5b35f45f7956cdfaf76ddc1faa74d53975`，以本轮读取的未提交工作区为准。之前的设备库、iOS、界面改动均保留。

## 优先级与具体收益

| 优先级 | 借鉴点 | MTest 当前状态 | 应怎样落地 |
| --- | --- | --- | --- |
| P0 | 完整树与状态 | Android/iOS 都过滤 disabled；统一 Element 丢失层级、选中等状态 | 保留父子关系及 enabled/visible/selected/checked/focused；未知状态不能默认为 false；原始树和 AI 精简视图分开 |
| P0 | 有作用域的语义定位 | 已有唯一性检查、刷新取树与批量等待，但选择器偏扁平 | 支持“指定广告卡内的下载按钮”；唯一性、可见性、可操作性、局部稳定性由统一执行层检查 |
| P0 | 快照范围与坐标 | iOS 树会截断但未上报；截图像素和 XCTest 点没有明确协议字段 | 声明采集窗口、范围、截断原因、方向、图像尺寸与坐标转换；不完整树不能证明全局不存在 |
| P0 | 能力驱动调度 | Android 多设备并发已存在；iOS 模拟器 UI 驱动可用，但 campaign 一律阻止非 Android | 按 tree/tap/network/mock/视频等能力选设备；UI-only iOS 可单独接通调度，广告 Mock 回归仍等待真实数据链路 |
| P1 | 常驻设备服务 | Mac service 已共享；Android 取树有 socket，但动作仍走 adb shell；iOS 用文件轮询 | 扩展自己的 Android helper 动作协议；iOS 迁移常驻 RPC；保留请求身份、期限、取消和执行结果未知状态 |
| P1 | 输入与手势 | Android 输入目前只接受 ASCII；动作集合较小 | clear/fill 后回读；补中文、粘贴、键盘、长按、双击、容器内滚动。对剪贴板/输入法使用做会话管理 |
| P1 | App 与系统上下文 | iOS 目前绑定目标 App 前台 | 显式识别键盘、权限弹窗、浏览器、外部跳转；把预期跳转和意外离开区分开 |
| P1 | Native + WebView | 当前统一设备接口没有 DOM 会话 | 广告落地页使用可检查 WebView 会话；记录 App/进程/WebView 身份，多个目标必须消歧；不支持时报告能力限制 |
| P1 | 可视化 Inspector | 当前主要展示最近截图、结果和原始事件 | 屏幕选点高亮树节点、解释定位器，再关联本次 Mock 差异、请求、展点与断言；关联不足时明确未知 |
| P1 | 共享视频源 | Android 用独立 screenrecord，单段 180 秒；没有预览/证据共享采集链 | 一个设备一个编码源，预览/录像分订阅；慢预览不能拖垮证据归档；截帧按需给模型 |
| P2 | 设备生命周期 | 已有设备锁、任务取消、多设备队列和共享资源约束 | 补健康状态、断连隔离、取消后归还、安装版本缓存、可验证环境恢复；不能重放结果未知的业务动作 |
| P2 | Doctor 与运行诊断 | 已有 doctor 和 app.preflight，但 doctor 主要看工具版本与设备 | 展示每台设备可测什么、缺什么；记录启动/取树/操作/网络/模型耗时及日志，失败归因可定位 |

P0 表示应先处理的正确性或架构断点；不是声称本轮已修复。P1 中先做常驻通信、输入及 Inspector；WebView 与系统上下文按广告用例实际需求逐步接入。

## 当前代码证据与复现

### 1. “禁用”被错误压缩成“不存在”

- [Android normalizeTree](../src/device-kit/android-tree.ts#L12) 排除 `enabled=false` 的节点。
- [iOS elements](../src/device-kit/ios-simulator.ts#L118) 同样排除禁用节点。
- [Element/Observation](../src/device-kit/contracts.ts#L11) 没有表达完整状态和范围的字段。
- [UI 判定](../src/oracles.ts#L25) 在无 treeError 时，直接根据归一化元素判定文本不存在。
- Android [TreeSerializer](../android-helper/src/dev/mtest/helper/TreeSerializer.java#L29) 原本已提供 enabled/checked/selected，信息主要丢在宿主归一化和合同层，不需要为此再造取树服务。

本轮将当前 TypeScript 纯函数去除类型后在内存执行；没有改源文件或操作手机。输入：

```json
{"text":"测试禁用按钮","enabled":false,"visible":true,"bounds":[0,0,200,80],"children":[]}
```

实际 `normalizeTree` 返回 `[]`，`evaluate(ui_text, operator=absent)` 返回 `passed`。这只能证明合成输入下的逻辑问题，不是哔哩哔哩真机缺陷复现。

修复验收：可见禁用按钮应存在但不可点击；未选中不等于不存在；字段未知不等于 false；不同取树后端必须给出一致语义。

### 2. 可访问性树不等于全部视觉内容

[iOS runner](../ios-helper/Tests/BridgeUITests.swift#L129) 在深度/数量达到阈值时停止遍历，没有截断状态。Android 自有 helper 则在超限时抛错，不能把 iOS 的问题泛化成两端相同。

即使未截断，Accessibility 也可能不包含 Canvas、视频画面或自绘广告。未来 completeness 必须限定为“所声明窗口/子树的采集完整”，不能宣称覆盖所有视觉内容。广告未展示需要适用的 UI、网络、事件证据；仅在树中找不到文本不能覆盖所有呈现形式。

### 3. 坐标安全还不够易用

两端坐标点击都使用整张 PNG 的哈希变化拒绝操作；视频、时钟等变化可能使目标未变也一直被拒绝。iOS 使用点坐标，截图可能采用不同像素密度；目前 tap_point 归一化避免了部分缩放问题，但协议没有明确方向、裁剪和变换，不能据此保证所有窗口都正确。

应使用明确坐标空间、绑定快照的目标区域和新鲜性检查。树中可定位的控件优先语义操作；视觉目标只在局部目标和窗口身份可重新核实时执行。不能简单删除哈希保护换速度。

### 4. 多设备不能仅按平台放行

[campaigns.ts](../src/campaigns.ts#L100) 当前把非 Android 设置成 waiting_driver。此前 iOS 的 UI smoke 不能证明 iOS 广告全量可跑。改为按用例要求匹配设备能力，再分别接通 UI 与网络/Mock 链路。

已存在的 `resourceKeys` 和多 worker 分工要保留。同一账号、预约对象、下载记录等共享状态仍可能冲突；多三台手机不自动等于三份独立账号状态。设备掉线后仅对可重新建立前置条件且动作结果可确定的用例重新调度。

### 5. 已有能力继续复用

[mcp.ts](../src/mcp.ts#L8) 会连接已有本地 service，缺失时才启动；不是每条 MCP 请求都新建业务服务。[sessions.ts](../src/sessions.ts#L119) 已有批量执行、条件等待、超时和唯一性检查。应把通用定位/等待规则收进设备执行层供各入口复用，不另写一套互不一致的 runner。

## 上游源码中具体值得学什么

以下链接固定在本轮审计提交；结论来自实现，不把 README 的口号当保证。

1. **定位器和输入回读。** [locator.ts](https://github.com/mobile-next/mobilewright/blob/32e8a9e6bf2c9b6b79fb4dd56d7b3d871b73be0c/packages/mobilewright-core/src/locator.ts#L164) 组合定位、等待、clear/fill 并验证清空。适用于重复卡片中的按钮、搜索输入、滚动后重新定位。
2. **常驻 Android 动作服务。** [DeviceServer.java](https://github.com/mobile-next/mobilecli/blob/8fccb4d8462ad3146ab812f0321688631f299de7/agents/android/java/DeviceServer.java#L18) 用 localabstract socket 提供取树、截图、文本、手势等 JSON-RPC；[daemon/server.go](https://github.com/mobile-next/mobilecli/blob/8fccb4d8462ad3146ab812f0321688631f299de7/daemon/server.go#L19) 管理取消、在途请求和空闲退出。MTest 借鉴生命周期，不需要把 TypeScript 核心全部改成 Go。
3. **中文输入需要完整链路。** Android [Input.java](https://github.com/mobile-next/mobilecli/blob/8fccb4d8462ad3146ab812f0321688631f299de7/agents/android/java/Input.java#L72) 本身也不能键入任意字符；宿主 [android.go](https://github.com/mobile-next/mobilecli/blob/8fccb4d8462ad3146ab812f0321688631f299de7/devices/android.go#L977) 负责剪贴板粘贴路径。MTest 应明确选择可用输入能力、确认目标焦点并回读文本，不能只复制设备侧函数。
4. **丰富状态和系统窗口。** [DumpUI.swift](https://github.com/mobile-next/devicekit-ios/blob/158bf7feae57c45dce7243b9722c310977bcaf4b/DeviceKitTests/JSONRPC/Handlers/DumpUI.swift#L163) 保留状态，处理键盘/弹窗等上下文；[UiTreeSerializer.java](https://github.com/mobile-next/mobilecli/blob/8fccb4d8462ad3146ab812f0321688631f299de7/agents/android/java/UiTreeSerializer.java#L121) 保留 checked/enabled/selected/visible 和子节点。
5. **WebView 身份明确。** [webview-locator.ts](https://github.com/mobile-next/mobilewright/blob/32e8a9e6bf2c9b6b79fb4dd56d7b3d871b73be0c/packages/mobilewright-core/src/webview-locator.ts#L51) 在多目标不能消歧时拒绝。Android [android_webview.go](https://github.com/mobile-next/mobilecli/blob/8fccb4d8462ad3146ab812f0321688631f299de7/devices/android_webview.go#L204) 的注入要求 debug 包；iOS [ios_webview.go](https://github.com/mobile-next/mobilecli/blob/8fccb4d8462ad3146ab812f0321688631f299de7/devices/ios_webview.go#L137) 有 LLDB 注入路径。不是普通 XCTest 自动具备 DOM 控制。
6. **Inspector 自动解释定位。** [locator-derivation.ts](https://github.com/mobile-next/mobilewright/blob/32e8a9e6bf2c9b6b79fb4dd56d7b3d871b73be0c/packages/inspector/src/lib/locator-derivation.ts#L1) 综合 testId、role、label、text，并处理重复 testId。MTest 借鉴屏幕与树联动，再扩展广告证据链。
7. **共享视频采集。** [avc_hub.go](https://github.com/mobile-next/mobilecli/blob/8fccb4d8462ad3146ab812f0321688631f299de7/devices/avc_hub.go#L25) 通过订阅队列、关键帧等待和 epoch 处理预览、录像、重连。MTest 应单独记录录像缺段，不能因预览正常就认定证据完整。
8. **设备分配与会话分离。** [driver.ts](https://github.com/mobile-next/mobilewright/blob/32e8a9e6bf2c9b6b79fb4dd56d7b3d871b73be0c/packages/protocol/src/driver.ts) 分开 allocator 与 session；[device-pool.ts](https://github.com/mobile-next/mobilewright/blob/32e8a9e6bf2c9b6b79fb4dd56d7b3d871b73be0c/packages/mobilewright/src/device-pool/application/device-pool.ts#L160) 处理分配超时和迟到设备归还。借鉴状态机，不照搬其调度公平性假设。
9. **环境问题能解释。** [doctor.ts](https://github.com/mobile-next/mobilewright/blob/32e8a9e6bf2c9b6b79fb4dd56d7b3d871b73be0c/packages/mobilewright/src/commands/doctor.ts#L9) 提供结构化检查和修复建议。MTest 应额外覆盖 helper、目标包、代理、证书与描述文件，区分“未检查”和“检查失败”。
10. **AI 输入紧凑且明确。** mobile-mcp [format-elements.ts](https://github.com/mobile-next/mobile-mcp/blob/18d0e8c44ef4dbc4113d57ee917c51f2da5678d4/src/format-elements.ts) 精简元素展示但仍保留 disabled 等状态；[coordinate-mapping.ts](https://github.com/mobile-next/mobile-mcp/blob/18d0e8c44ef4dbc4113d57ee917c51f2da5678d4/src/coordinate-mapping.ts) 明示图像与屏幕坐标关系。MTest 应由程序转换坐标，不把精确计算只交给模型。

## 不照搬的行为

- mobilewright [resolveActionable](https://github.com/mobile-next/mobilewright/blob/32e8a9e6bf2c9b6b79fb4dd56d7b3d871b73be0c/packages/mobilewright-core/src/locator.ts#L356) 取匹配的第一个节点；稳定性等待到期仍可能返回节点。MTest 应保留严格消歧和超时失败，避免点错重复广告按钮。
- Inspector [attemptWithRetry](https://github.com/mobile-next/mobilewright/blob/32e8a9e6bf2c9b6b79fb4dd56d7b3d871b73be0c/packages/inspector/src/routes/inspect.ts#L79) 保留已成功的截图/树，只补取失败项。即便注释说“同一时刻”，实现也可能拼接不同时刻的数据。MTest 要记录时间窗和快照身份；变化时整组重取或标为不可用于精确对应。
- [applyDeviceSettings](https://github.com/mobile-next/mobilewright/blob/32e8a9e6bf2c9b6b79fb4dd56d7b3d871b73be0c/packages/protocol/src/driver.ts#L133) 注释声明设置不会在断开时恢复。MTest 的代理、输入法等变更需要有归属的租约和恢复结果。
- devicekit-ios 包含 XCTest 内部 quiescence 方法 swizzling；MTest 公开 XCTest runner 不自动具有同样速度和兼容性。只在测量证明瓶颈后评估，不能简单关闭等待来宣称提速。
- 自动关闭权限弹窗、清空 App 数据、重试有副作用动作可能改变被测路径。执行策略必须来自用例与会话许可，不能为了“跑通”悄悄改变。

## MTest 应形成的整体结构

```mermaid
flowchart TB
    UI[Mac 工作台] --> Service[MTest 本地服务]
    CLI[CLI / MCP] --> Service
    OOPS[OOPS 来源与知识查询] --> Domain[广告测试设计与判定]
    Service --> Domain
    Service --> Scheduler[能力匹配 / 设备与共享资源租约]
    Domain --> Data[场景与平台字段映射 / 独立 Mock / 网络证据]
    Scheduler --> Kit[device-kit：树、定位、等待、动作、截图与录屏]
    Kit --> Android[Android 自有 helper / adb]
    Kit --> IOS[iOS 自有 XCTest runner / simctl 与真机传输]
    Kit --> Harmony[鸿蒙能力接口预留]
    Data --> Evidence[按 run / case / step 关联证据]
    Kit --> Evidence
    Evidence --> Domain
```

近期只保留一个独立 device-kit 包和现有 MTest 服务。定位/等待属于设备库内部通用模块；case、广告 Mock、PB、报告与业务结论不进入设备库。CLI/MCP/Mac UI 使用同一个服务与设备租约，不分别持有三套执行状态。

AI 负责理解需求、生成覆盖/数据设计、选择或修复路径和解释失败；已明确且经过验证的步骤由确定性执行器批量完成。页面偏离时暂停并返回新鲜证据，AI 可以重规划操作，但不能修改冻结预期把失败变通过。

### 面向广告测试的具体例子

“验证天马下载广告按钮在不同状态下的文案、点击和展点”应形成：

1. 从需求确认业务规则；OOPS 查询源码/知识解释字段消费和平台差异。
2. 生成共享语义的测试矩阵，再按 Android/iOS 各自 HTTP/PB/DTO 字段映射生成独立 Mock。关联网关外层依赖字段，不仅修改 adinfo。
3. 每个设备租用独立的场景和网络端点；同一业务条件不要求两端 JSON 字段同名。
4. 执行器进入指定广告卡，在卡片作用域定位按钮，验证状态后点击，等待明确界面/请求条件。
5. 用创意身份、场景标记、请求身份和观察窗口关联 Mock 命中、UI 和展点。时间接近只可作为线索，不能独自证明因果。
6. 失败时展示“哪个条件、哪个字段、哪个控件/请求不符合”，支持复测该变体。没有可证明预期的字段留为探索，不能凭代码当前行为自动验收。

这套流程要复用于框下、Story、搜索、评论、动态等广告位，而不是每个位置再造一套固定脚本。

### 界面落点

- 主入口仍是测试目标/材料，自动生成可检查的覆盖范围与数据条件。
- 执行页按设备展示进度：当前用例、正在等待的条件、耗时、Mock 变体、失败原因；不限三路。
- 单个用例详情把手机画面、树节点、动作、Mock 字段差异、网络与判定放在同一时间线上。
- Inspector 是执行页内的调试模式，不跳去另一套高级配置；普通用户不必填写坐标、元素 ID 或协议字段。
- 回归可按失败用例/场景/平台重跑；只统计实际覆盖，探索和未具备能力的项不计通过。

## 验收顺序与测量

### 第一批：证明不会误判或点错

覆盖禁用按钮、重复文本、选中态、截断树、缺失窗口、键盘遮挡、横竖屏/截图缩放、视频持续变化和超时。两端使用同一套协议契约测试，但平台原始字段仍保留。模拟器 smoke 与真实广告验收分别报告。

### 第二批：快且可以解释

给同一固定设备/系统/包版本/Mock 变体，分别测冷启动和常驻会话。计时分解为发现、建连、取树、定位、动作、等待、网络、模型和归档，记录 p50/p95、模型轮数、截图次数、adb 子进程数及总时长。先收集基线，再决定速度目标；不能把本地 helper 的取树速度当成完整测试速度。

验证批量执行与逐步执行结论一致；故障注入覆盖断连、响应丢失、半段录像、重复请求和取消。只重试已确认未执行或可安全重复的动作；“结果未知”应保留，不能计算为成功。

### 第三批：多设备与广告闭环

用 Android 多设备分摊同一回归，另加 iOS UI-only 和独立日常 Mock 任务；验证设备、数据、账号资源与证据不会串线。iOS 网络/Mock 接通后再纳入跨平台广告回归。鸿蒙无实现的能力继续明确 unavailable。

框下、天马和其他广告位分别覆盖正常、边界、异常与字段依赖。衡量有效覆盖、重复运行一致性、错误通过率和人工接管率；这些比截图数量更能说明智能测试是否有效。

AndroidWorld 另设同版本环境、任务清单、次数和预算报告，不与内部广告回归混用分母。本文没有执行该基准，也不宣称达到 ARTEMIS 或 mobile-next 的成功率/速度。

## 本轮验证边界

- 已核对四个上游仓库的本地/远端 HEAD 与上述关键源码路径。
- 已静态追踪 MTest 设备、MCP 共享服务、批量等待、UI 判定和回归调度消费者。
- 已运行禁用节点消失导致 absent 判定通过的合成复现。
- 本轮不改产品代码，不运行真机/模拟器、不重打安装包、不做新性能或全量回归声明。
- 以上问题需要后续实施并重新验证；上一轮设备库 smoke 和构建成功不能覆盖这些缺口。
