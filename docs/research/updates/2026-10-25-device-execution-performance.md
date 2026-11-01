# 设备执行底座性能专项：当前源码选读

日期：2026-10-25。范围：重新读取7个仓库的远程HEAD和固定提交下17份实现文件，结合Vilox本轮三端Demo及iOS原生计时提出[整体优化方案（历史研究摘录）](../history/excerpts/DEVICE-EXECUTION-PERFORMANCE-研究摘录.md)。主线程独立完成，无新增子代理。

后续已完成[等待/输入/通用性的深度复核](2026-10-25-device-waiting-review.md)，明确纠正键盘等待的含义、读连接取消合同，并发现Harmony生命周期覆盖缺口；本篇保留首轮17份范围，后续选读不以本篇旧描述代证。

这不是全仓审计或上游性能横评，没有运行上游、安装上游驱动或调用付费模型；本轮未实施优化产品代码。已有Vilox设备运行是分析基线，不是本次建议的验收。源文件列表与远程回执见[机器记录](2026-10-25-device-execution-performance.sources.json)。

| 仓库及当前固定提交 | 本轮实际选读 | 事实与吸收取舍 |
| --- | --- | --- |
| [WebDriverAgent · 3d6a4e03](https://github.com/appium/WebDriverAgent/tree/3d6a4e03cdd673e540289c610f7e189f8ffea434) | FBElementCache.m、XCUIElement+FBTyping.m、XCUIElement+FBUtilities.m | 元素LRU缓存；请求staleness检查时取standardSnapshot，失效移出；输入接口接受已有snapshot，焦点已在目标时不再tap。借鉴绑定与状态复用，不照搬服务或声称它不读快照 |
| [Maestro · da0f0f2b](https://github.com/mobile-dev-inc/Maestro/tree/da0f0f2b7ad32fc6f9b0b66cd3a36424892dd3e4) | iOS ViewHierarchyHandler/InputTextRouteHandler、Android ViewHierarchy.kt | 采树与输入接口分开，输入先尝试等待键盘；继续追到Maestro的输入实现后，确认它超时仍可继续，不作为已就绪保证。借鉴操作分工，不照搬恢复分支或将局部层级冒充完整树 |
| [agent-device · 7ee441f2](https://github.com/callstack/agent-device/tree/7ee441f2f1a38955030e3b5319ad6bad3b88d286) | SnapshotAcquisition/CapturePlan/Execution/Timing四个Swift文件 | 采集/输出转换分段计时；几何与方向同次读取；XCTest超时后底层可能继续占用主线程。借鉴计时与通道占用语义，不引入完整多后端降级/惩罚系统 |
| [uiautomator2 · 3adba4a5](https://github.com/openatx/uiautomator2/tree/3adba4a59382bf64cf0eee515f9d9102b5acff99) | uiautomator2/core.py | AdbHTTPConnection直接通过ADB创建设备TCP连接。该事实只说明传输选择，不证明控件采集速度；本轮未读取其全部服务端 |
| [OpenHarmony ArkXtest · f59296c7](https://github.com/openharmony/testfwk_arkxtest/tree/f59296c77aac5037a9335c317af58de3a0c22ecb) | uitest/core/ui_driver.cpp、ui_action.cpp | FindWidgets内部包含WaitForUiSteady/UpdateUIWindows，并有显式update/skip参数；InputText依据字符映射/长度/选项走按键或粘贴。需结合Vilox实际SDK调用可达性去重，不通过未受支持参数强关等待 |
| [Mobilerun Portal · da4e384d](https://github.com/droidrun/mobilerun-portal/tree/da4e384d10f9d6bfa26f8f0c7b653f7eae34caaf) | AccessibilityTreeBuilder.kt、MobilerunAccessibilityService.kt | 无障碍事件、250ms周期更新；缺root时存在750ms宽限及App/activity/尺寸约束。借鉴事件和上下文绑定，不把时间宽限当测试新鲜性证明，不采用永久整树刷新 |
| [Mobile Next · 294f403f](https://github.com/mobile-next/mobile-mcp/tree/294f403f2fe94ae86fc086181ebc1c1ec5b5c990) | src/android.ts、src/ios.ts | Android有同步ADB工具调用和uiautomator dump，iOS封装WDA/go-ios。借鉴入口清晰度；未对其依赖的WDA实现或跨设备并发性能作额外结论 |

本轮7个仓库中，agent-device和Mobile Next的HEAD相对总表上次记录变化，其余5个不变；逐仓previousHead/changed字段保留在source记录。提交时间不等于检查时间，取回文件不等于读完整仓库。

## 对Vilox的具体判断

1. 现有平台执行器并非“没有无障碍能力”。Android已经用UiAutomation/Accessibility与ACTION_SET_TEXT；iOS用XCTest/AX；Harmony用UiTest。问题是读取粒度、重复状态确认和调用组织。
2. 采集昂贵时应降低每次所需事实和重复次数。当前iOS完整采集计时累计234.9秒，普通属性读取case约75%的耗时落在完成采集；优先改全树快照/hitPoint而非归咎模型。
3. 保留单设备输入顺序，不通过同机并发绕过慢调用。平台能力不全不能生成默认成功值；超时没有取消SDK调用时也不能放行第二次输入。
4. 按字段/范围生成读取计划，保持Go统一选择器语义，平台只做本地查询、执行和事实读取。目标句柄失效策略与完整观察合同一起设计，避免新建一套“快但不准”的驱动。
5. Harmony需要继续记录SDK内部等待和每次布局/Component getter调用成本；上游源码可解释可能的重复工作，尚不能替代当前设备实测归因。

源文件保存在`.checks/foundation-performance-20261025/upstream/`；方案和选读登记在仓库文档中长期保留。没有将上游状态登记成Vilox已落地或已提速。
