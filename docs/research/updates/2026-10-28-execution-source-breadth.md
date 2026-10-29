# 执行底座源码扩围：来源、取舍和实测边界

日期采用 America/Los_Angeles，2026-10-28；远端检查时间为 2026-10-29 UTC。主线程 GPT 选读，没有委派本轮研究。状态：研究记录和源码来源已更新；C 重复验证通过，iOS 属性请求实验未采用；最终修订 D 的同定义回归及两轮复杂场景通过，完整业务／网络三轮回归也已通过，198 次执行、630 项必需检查。

## 研究范围

研究不限于 Maestro、agent-device、iphone-use。选择依据是能否解释当前的采集、查找、输入、动作完成和确认成本，而非项目热度或名字。网络、视觉、客户端等总表项目继续保留，但不为凑数量把无关实现算进本轮设备研究。

总表现在有 **142 个合并别名后的公开项目、144 条仓库引用**。新增的是追查 MobileNext 实际 iOS 调用层发现的 `mobile-next/devicekit-ios`，没有把它冒充用户以前提供的链接。

本轮检查 **20 个项目的远端 HEAD**，补取成功 45 份文件，主线程实际选读其中 **35 份的指定范围，涉及 15 仓**；另重新核对本轮已读的 5 份固定源码，来自 WDA、Maestro、agent-device、iphone-use。因此 19 仓有明确函数级证据；`openatx/uiautomator2` 本次仅核版本。还有一次猜测文件路径返回 404，保留失败记录，不计入成功取回或选读。没有审完所有登记项目，也没有运行这些上游产品的性能基准。

[完整提交、文件校验和、实际行范围与未读文件](2026-10-28-execution-source-breadth.sources.json)是本篇的来源合同。远端新 HEAD、源码取回、指定函数选读、采用和设备验收分别记录；不把这些数字相加称为完整审计。

## 追到实际执行层后的判断

| 项目／调用层 | 源码看到的机制 | 对 Vilox 的判断 |
| --- | --- | --- |
| MobileNext：mobile-mcp → mobilecli → 平台驱动 | MCP 封装同步执行 CLI；Android 通过持久设备服务的 JSON-RPC；iOS 当前接 DeviceKit。Android 明确区分根本没连上与超时后可能仍在执行，后者不能重复发送。 | 可以借鉴传输错误分类；Vilox 已有持久会话，不引入每次动作再启动命令进程的层次。MCP 功能多不代表其本身是更快的执行器。 |
| MobileNext Android | 树读取可选 500ms 全局空闲；取新缓存／多窗口树。输入直接 ACTION_SET_TEXT，依据 isShowingHintText 区分占位文案。 | 保留真实 hint 状态与完整值语义，Vilox 已有对应区分。全局空闲不应成为每次动作的固定成本。上游这段返回接收成功，不能代替 Vilox 的最终值检查。 |
| MobileNext DeviceKit iOS | 一次 snapshot 后序列化；首字符低速、固定等待后再输入剩余字符；运行时还会替换 XCTest 的部分等待和中断行为。 | 不能把“去掉系统等待”直接等同于准确提速，更不整体照搬运行时补丁。按实际消费属性精简采集可以独立实验；输入后的真实值、焦点与目标仍分别验证。 |
| Mobilewright | Locator 循环读树，检查 visible／enabled 和两次相同边界；但到期时允许返回尚未稳定的目标；清空检查缺失目标会被转换为空值。 | 借鉴面向作者的接口表达，不复制超时放宽、取第一个匹配或把缺失当空值。Vilox 的唯一性和事实缺失语义保留。 |
| Mobilerun Portal | AccessibilityService 管理树和输入；InputConnection 编辑绑定会话代次、文本窗口覆盖和真实读回，区分 verified、accepted-unverified、commit-unknown。 | 吸收“操作接收、动作完成、业务结果”分开判断，以及完整值与部分窗口分开表示。不能把一次接收结果直接写成测试通过；不复制其重试或归一化规则来改变 Vilox 的精确文本合同。 |
| Mobilerun Portal 状态／手势 | 悬浮层可见时才做 250ms 周期更新，失去根节点时可复用不超过 750ms 的受约束缓存；所读 GestureController 没传完成回调。 | 不误称它一直在后台每 250ms 扫全树；缓存可用于展示，不能作为新动作准入。手势接收不等于完成，Vilox 保留完成语义。 |
| Mobilerun 主机／iOS 适配 | 读取有带退避的恢复链；iOS 原生驱动来自另一个包，像素与输入点明确换算。 | 保留坐标合同；不把主机包装器算作独立原生执行引擎，也不搬 29 秒读取退避或读取失败后的默认屏幕事实。 |
| iCTRL | 直接合成触摸／键盘事件，双击可在一个事件序列中发出；屏幕变化检测考虑采集本身耗时；ref 动作先检查原 App 前台。 | Vilox 已有直接事件合成；同机制不重复加层。采集耗时抵扣等待值得研究，像素静止不能代替控件可操作或业务断言。长 TTL、坐标重新聚焦和固定输入睡眠不直接采用。 |
| Maestro | 同一 snapshot 直接遍历 children，避免对每个子树反复生成 dictionaryRepresentation；处理跨进程窗口坐标。 | 这是应复核的采集成本模型。Vilox 当前主路径已直接物化，不伪称本轮又借此获得一次提速。 |
| agent-device／iphone-use | 只请求序列化真正消费的 AX 属性，并通过系统映射得到原生属性标识。 | 形成 iOS 属性请求实验；不能只删返回 JSON。两者所读实现还按名称后缀过滤，iphone-use 用几何相交同时生成 visible／hittable，Vilox 不用这些替代真实原生事实。 |
| Appium WDA | 输入可消费调用方刚取得的 snapshot；没有传入时重新获取。 | 同一次操作的事实可复用；跨动作、状态变化后的缓存不能继续授权输入。 |
| Appium UiAutomator2 server | 缓存失效时重找目标并比较原生 UUID；可依 UI 事件决定是否清缓存，但默认仍先 waitForIdle。 | 借鉴目标恢复后仍核同一对象，不照搬每次全局空闲或忽略异常后继续猜测。Android 当前较快，先作为性能控制组。 |
| Google ARTEMIS | AccessibilityService 取树，API 33+ 子节点预取；按需输出 XML／树／元素；手势等待 onCompleted／onCancelled；动作后再观察。 | 按需输出和批量读取有价值，必须对比 Vilox 已有预取，防止重复优化。控件读取异常默认可见、输入接收直接成功不能照搬。自报 AndroidWorld 成功率是 Agent 任务指标，不是执行器延迟指标。 |
| AndroidWorld | 动作前获取当前状态；稳定读取另有多次树比较和轮询间隔，达到期限后也返回状态。 | 学习将动作与任务评估分开；不把稳定读取当作自动通过的可操作证明，也不搬它的等待参数当产品速度方案。 |
| Airtest／Poco | Poco freeze 固定一份层级并继续复用输入端；普通 click 后固定 sleep。Airtest Android 经输入法／ADB 写字，触摸下发后返回坐标。 | 一次只读分析内复用层级有价值；不能持冻结树跨动作输入，不能把已下发或固定睡眠解释为结果正确。也不把另一套输入法回退链加到现有执行器。 |
| Harmony arkxtest | 普通 getter 经 RetrieveWidget 重新取窗口／控件；extension 有一次恢复后批量取属性的接口。最新提交的这两份文件与本轮先前读过的版本逐字节一致。 | 证明重复 getter 有实际底层成本，优化应减少重复事实采集。批量 extension 不能推断成 API 26 公共接口已支持；不同平台 API 的真实边界保留。 |
| hmdriver2／MobiAgent Harmony | hmdriver2 推送原生 agent 并使用 socket + UiTest；首次查找后缓存 Component，但 info 逐项调用多个 getter。所读 MobiAgent 手工采集适配依赖 hmdriver2，含固定睡眠和多种输入尝试。 | hmdriver2 不是另一个完全独立的系统自动化底层；一个 info 调用也可能产生多次昂贵 getter。MobiAgent 的这份适配不能代表整仓所有路径，更不能作为更快、更准确的证据。 |

关键来源可直接查看：[MobileNext 传输](https://github.com/mobile-next/mobilecli/blob/31e0f7d1ba4d088d945c35aabc90ea8d2a34345c/devices/android_rpc.go#L16-L88)、[DeviceKit 输入](https://github.com/mobile-next/devicekit-ios/blob/9f0dd67710bf3a1847d990eb23adbbbdcbb46258/DeviceKitTests/JSONRPC/Handlers/IOText.swift)、[Portal 编辑](https://github.com/droidrun/mobilerun-portal/blob/4962c54cb1c5a2b5b2f68e228bb91ffb33d2b113/app/src/main/java/com/mobilerun/portal/input/InputConnectionTextEditor.kt#L42-L179)、[iCTRL 直接事件](https://github.com/OpenMinis/iCTRL/blob/c1e4268859ba858d1579f7b846a56cb40641b7f6/iCTRLUITests/FastActionHandler.swift)、[ARTEMIS 完成回调](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/packages/artemis-accessibility-helper/app/src/main/java/com/artemis/helper/GestureController.java#L160-L195)、[hmdriver2 属性读取](https://github.com/codematrixer/hmdriver2/blob/3a7d6c43016274c607975bcc9f92a31d0c3248f8/hmdriver2/_uiobject.py#L122-L211)。其余每项的准确路径与行范围在来源记录中。

## Vilox 的采用顺序

1. **先消除同一次事实读取里的重复系统调用。** 当前 Harmony C 保留首次原生目标与唯一性准入，后续从一份新布局消费当前身份、文字、焦点和几何。下一次输入仍重新准入。该改造已有源码、边界检查和模拟器证据，不等于 API 26 真机路径完成优化。
2. **iOS 独立验证真正的 AX 属性请求。** 纯值确认拆分已经实施，但可见性采集仍是大头。隔离候选只请求生产代码真实消费的属性，用系统映射和原生可见性标识；不使用后缀猜测，不以框内相交替代可见／命中，不把缺少属性写成 false。同机 24 对采集事实一致，但中位耗时基本不变，已填值整树累计反而增加，因此本次没有采用。
3. **保留准确语义再减等待。** 只有业务确实要求时才做稳定条件判断；系统合成完成、最终值和业务断言各有自己的依据。不用统一睡眠、无限轮询、过期缓存或输入重放填补未知。
4. **Android 作为控制组。** 先测现有根节点预取与调用分布，确认缺口再动。没有证据不为了“吸收”而再加一套服务、输入法或传输适配。

这些是调用成本和事实消费的调整，不以外部项目数增加产品模块。上游存在同名能力不代表它与 Vilox 要求的精确文本、目标身份、完成回执和业务断言合同相同。

## 本次已有的同机证据

同定义、同三台原模拟器、零重试的 A2 与 C1，`demo.vilox.ts`＋`hybrid.vilox.ts` 两个入口，每端 16 次适用执行，原断言为 Android 49、iOS 49、Harmony 52，全部通过。它们是 Vilox 自身方案对照，不是上游产品横评，也不是所有测试入口已验收。

| 模拟器 | A2 墙钟 | C1 墙钟 | A2 输入累计 | C1 输入累计 |
| --- | ---: | ---: | ---: | ---: |
| Android | 63.563s | 63.860s | 0.425s／10次 | 0.499s／10次 |
| iOS | 244.990s | 240.138s | 19.789s／10次 | 18.989s／10次 |
| Harmony | 169.470s | 161.104s | 29.068s／11次 | 22.757s／11次 |

Harmony 输入累计下降约 21.7%，整套墙钟下降约 4.9%；当前局部收益在前段 B2 也出现，C2 输入累计仍下降约 21.3%，复杂场景也已三轮通过。iOS 数据不足以证明显著提速，不能用 2% 左右的整套差值宣称架构已胜出。Android 源码未改且墙钟接近，输入样本很少，不单独评价小幅差值。

C1 共享 Engine CPU 时间增量 36.27s／242.863s，平均单核 14.93%，逐秒采样 RSS 最大 142.36MiB。只计 Engine，不计 Worker、执行器或模拟器，不是瞬时 CPU 峰值。C2 同定义回归也已通过，Engine 平均单核 15.08%、采样最大 RSS 165.30MiB；复杂场景每端 38 项断言已连续三轮通过；iOS 属性实验无显著收益而未采用，结果已更新到[读取成本与实际验收](2026-10-28-executor-read-costs.md)。

全仓本地检查回执 `.checks/verification/run-rbhfcqxr/results.json` 为 success／sourceUnchanged；原生包另有独立构建记录。该回执绑定检查时源码，后续研究文档更新没有冒充已由该回执验证。三台真机仍由用户使用，本轮只在原三台模拟器进行性能对照。
