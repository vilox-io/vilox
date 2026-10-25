# 设备等待、输入与通用性：再次深度复核

日期：2026-10-25。结论：**原方案三处表述过宽，另发现通用性缺口；按修订后的操作语义实施，不能照“删掉全部稳定等待”执行。**性能与生命周期行为未修改。本轮另按用户补充要求清理执行器的旧命名，已同步源代码错误码、现有检查和产品文档；没有运行设备或重跑旧验收。

本次以已有7仓固定提交继续追下层，并补查Playwright及当前uiautomator2的server-jar源码家族。累计9个选读仓库、45份取回文件；新增28份。这里的数量是取回范围，实际重点函数与未证实边界在下文登记，不声称逐行读完所有文件或全部仓库。来源见[机器记录](2026-10-25-device-waiting-review.sources.json)。Maestro源码类名`TextInputHelper`只是上游文件中的准确标识，Vilox产品组件统一称原生执行器。

## 1. 上游究竟怎样做

### Playwright：动作规则不同，稳定对象是目标

固定提交`8c1b148f3d73120aa90f10119920358062fda177`。追踪`dom.ts::_performPointerAction/_fill`到`injectedScript.ts::checkElementStates/_checkElementIsStable`：指针动作要求目标就绪，稳定检测观察目标矩形；fill的检查集合不同。DOM渲染帧是浏览器能力，不能直接当作三端原生API。独立判断：保留操作所需条件，减少重复采集；不推广成所有操作都等整页或所有输入都不等。[调用入口](https://github.com/microsoft/playwright/blob/8c1b148f3d73120aa90f10119920358062fda177/packages/playwright-core/src/server/dom.ts#L402)、[稳定检查](https://github.com/microsoft/playwright/blob/8c1b148f3d73120aa90f10119920358062fda177/packages/injected/src/injectedScript.ts#L699)。

### WebDriverAgent：复用已确认的状态，不省掉目标有效性

追踪`handleSetValue → elementForUUID(checkStaleness:YES) → fb_standardSnapshot → fb_typeText(snapshot:)`。入口已取得的新snapshot传给输入，已有焦点时不再tap；这与永久相信旧句柄不同。再读`XCUIApplicationProcess+FBQuiescence`与`FBConfiguration`，确认应用idle和动画等待可独立配置。WDA的默认10秒/2秒不是Vilox当前配置，不能拿来解释Vilox全部延迟。[输入链](https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Commands/FBElementCommands.m#L199)、[quiescence机制](https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Categories/XCUIApplicationProcess%2BFBQuiescence.m)。

### Maestro：输入间隔有具体来源，等待函数名不等于保证

追踪`InputTextRouteHandler → TextInputHelper → RunnerDaemonProxy.synthesize`，确认首字符/后续字符分开并有500ms间隔，源码说明用于避免iOS丢字。`waitUntilKeyboardIsPresented`尝试等待1秒，超时后没有抛错，调用者仍可继续。此前“输入先确认键盘”的描述须改成“先尝试等待键盘”。我们保留自己的明确焦点检查，不直接照搬等待数值或其超时语义。[实际实现](https://github.com/mobile-dev-inc/Maestro/blob/da0f0f2b7ad32fc6f9b0b66cd3a36424892dd3e4/maestro-ios-xctest-runner/maestro-driver-iosUITests/Routes/Helpers/TextInputHelper.swift)。

### agent-device：完成、已验证、几何允许各有不同含义

补读`RunnerTests+TextTyping`：输入、回读和一段值稳定确认分开，部分路径明确返回未验证，存在应用级输入后备路径。`RunnerTapPointPolicy`的纯几何规则在窗口无效时允许通过，调用者还承担其他检查；它本身不是完整点击保障。吸收状态复用、分段计时及明确结果强度，不照搬修复/后备链，不把派发或几何规则通过写成业务通过。[文本链](https://github.com/callstack/agent-device/blob/7ee441f2f1a38955030e3b5319ad6bad3b88d286/apple/runner/AgentDeviceRunner/AgentDeviceRunnerUITests/RunnerTests%2BTextTyping.swift)、[所读几何策略](https://github.com/callstack/agent-device/blob/7ee441f2f1a38955030e3b5319ad6bad3b88d286/apple/runner/AgentDeviceRunner/AgentDeviceRunnerUITests/RunnerTapPointPolicy.swift)。

### uiautomator2：必须追到当前设备端源码家族

当前Python core启动的是`com.wetest.uia2.Main`与`u2.jar`；因此补查`openatx/android-uiautomator-server-jar`的`Main/AutomatorServiceImpl/Selector`，没有把2024年的另一个server仓库当作当前实现。后者只做身份辨别，不计入本次选读9仓。

jar源码构造器将selector/idle等待设零，同时仍有动作/滚动确认参数；这不代表无需任何完成确认。Python读取用ADB TCP且逐请求关闭连接，并不证明它用了持久HTTP池。我们保留Android原有UiAutomation/ACTION_SET_TEXT优势，不能因对方设零就把三端所有等待设零。没有验证Python包内二进制与该jar源码HEAD的构建映射，也没有执行它。[当前启动链](https://github.com/openatx/uiautomator2/blob/3adba4a59382bf64cf0eee515f9d9102b5acff99/uiautomator2/core.py#L76)、[设备服务实现](https://github.com/openatx/android-uiautomator-server-jar/blob/1ebbe916835be9be298e619ffb859ddf157d09d1/app/src/main/java/com/wetest/uia2/stub/AutomatorServiceImpl.java#L126)。

### OpenHarmony ArkXtest：getter也可能重新取控件

追踪`GenericComponentAttrGetter → RetrieveWidget → UpdateUIWindows/GetUiWindows`，并追到`FindWidgets`的idle和窗口的滚动完成等待；`WidgetOperator::InputText`还包含焦点延时。不是每个getter都等同一次完整页面dump，但多次getter不是免费的本地字段读取。

上游有`Component.getAllProperties`注册，本机隔离SDK26的公开UiTest声明未找到它，现有Vilox两种平台backend也未暴露它。不能据源码中有方法就宣布跨API批量读取可落地。实施先合并已有支持能力的同次事实；API22/23、26分别验证。[属性getter](https://github.com/openharmony/testfwk_arkxtest/blob/f59296c77aac5037a9335c317af58de3a0c22ecb/uitest/core/frontend_api_handler.cpp#L2033)、[目标与等待](https://github.com/openharmony/testfwk_arkxtest/blob/f59296c77aac5037a9335c317af58de3a0c22ecb/uitest/core/ui_driver.cpp#L351)。

### Mobilerun Portal：原生派发快，不等于手势已完成

追踪`ActionDispatcher.tap → ApiHandler.performTap → GestureController.tap`，最后调用`dispatchGesture(gesture,null,null)`并返回其布尔值。Android定义该返回值为是否派发，callback为空不报告后续状态；因此这条路径不能直接作为Vilox“原生动作完成”耗时的对照。它不是其完整业务验证层的审查结论。吸收常驻无障碍服务与事件驱动，不把派发成功当完成。[调用终点](https://github.com/droidrun/mobilerun-portal/blob/da4e384d10f9d6bfa26f8f0c7b653f7eae34caaf/app/src/main/java/com/mobilerun/portal/service/GestureController.kt#L21)、[Android合同](https://developer.android.com/reference/android/accessibilityservice/AccessibilityService#dispatchGesture(android.accessibilityservice.GestureDescription,%20android.accessibilityservice.AccessibilityService.GestureResultCallback,%20android.os.Handler))。

### Mobile Next：接口薄，不等于已经消除会话开销

从`ios.ts`继续读`webdriver-agent.ts::withinSession`，确认多个操作创建WDA session、调用后再删除。需要明确比较请求次数和会话生命周期，不能仅因外部命令简洁就认为其执行成本更低。保留Vilox已拥有的常驻执行器/设备会话，不复制此种逐操作会话生命周期。[实际封装](https://github.com/mobile-next/mobile-mcp/blob/294f403f2fe94ae86fc086181ebc1c1ec5b5c990/src/webdriver-agent.ts#L71)。

## 2. 对原方案的纠正

1. **稳定等待保留，规则按操作收窄**。点击/坐标手势保留相关几何、可见/启用、事件可达；纯属性读取不先等动画。对已有焦点的填字不再次tap；需要获取焦点时仍检查那次点击。
2. **保留动作本身的时间语义**。拖动的长按识别时间、手势持续时间、用户指定后台停留时间不属于可删除的空等。源码中存在系统输入节奏时，先复现并建立替代确认，再减少间隔。
3. **不把native snapshot对象当永久不可变事实**。Vilox NativeEvents已说明getter可能经AX补查；冻结实际取得的标量/目标身份，缺失字段按需读取并保留一致性义务。
4. **读取连接先保留当前取消合同**。`providers/transport.go`的Read禁用keep-alive，iOS/Harmony pureRead同样按连接关闭处理放弃。不能只开启连接复用而丢掉取消语义。减少昂贵读取优先，建连是否值得改由分段测量决定。
5. **AfterSettled不是UI稳定**。当前`observe.go`检查前后输入状态和会话；目标动画、焦点、业务响应是别的条件，不能混用。
6. **正确性相同才比较速度**。定位成功、手势已派发、原生SDK已完成、值已回读、业务断言通过分别计时；不能删掉后几项获得不可比的“提速”。

## 3. 通用性审查：明确发现与边界

已检查Engine Authority/Provider/Selector、Worker作者运行时、三端生产执行器和相关合同中的Demo包名、示例控件ID、固定业务接口、Bilibili/KNTR名称及测试专用分支，并追查等待/输入里的非业务条件。该搜索及所列调用链未发现设备底座按`dev.vilox.demo`、`vilox-input`等切换执行行为；唯一字面命中是Studio插件安装输入框里的Bilibili示例路径，属于展示文案，待实施时改为通用示例。

这不能推出“底座已对所有App通用”，具体缺口如下：

| 问题 | 已确认事实 | 审查结论 |
| --- | --- | --- |
| Harmony有时长的后台/切回限定singleton | NativeExecutor.background明确拒绝其他launchType；Demo和用例配置都为singleton | 当前通过只覆盖该模式。必须按OS现有任务/Ability恢复语义设计，不要求任意被测App改singleton。平台确实不支持时明确能力不可用；不以新启动代替保留状态切回 |
| Harmony启动成功依赖全局idle | awaitAbilityForeground找到目标前台窗口后还要求waitForIdle(400,...)成功；后台路径也等全局idle | 这是持续动画/事件App可能被误判的可达条件，尚未在另一App复现。启动完成应核对进程/目标前台窗口，下一步操作再等相关目标就绪 |
| 目标稳定签名包含整个目标节点的多种属性 | nativeReadiness.signatureNode移除nodeId/children，但仍保留其他字段 | 与selector/动作无关的动态文本可能让稳定检测反复重读。按动作及实际selector依赖字段生成稳定签名，不能直接取消稳定判断 |
| Demo长超时不能证明高效 | 嵌套列表用例240秒、滚动操作60秒上限；原始通过仍需耗时单列 | 检查没有因此失效，但功能绿不等于性能达标；不继续加超时，不放宽预期 |
| 旧绿矩阵不证明其他App框架/启动模式 | 原三端当前基线均为同一Demo家族 | 后续须增加独立App/不同布局、动画与生命周期模式验收；本轮没有实施或运行它们 |

检查到的通用机制也须保留：Android缩放按实际目标可用范围计算，不是Demo固定尺寸；iOS完整长值通过真实原生身份和值确认，不以可见前缀冒充完整值；Hybrid禁用点击用例只捕获指定错误并断言拒绝次数，不是吞异常判通过。以上是所列路径的静态结论，不代替跨App设备验收。

## 4. 实施放行条件

通用Engine不认识业务包名/页面/控件ID/Mock接口。App配置、选择器、启动信息、前置/清理、Mock和业务断言在工作区用例或私有测试扩展中维护；系统SDK/版本差异由平台执行器负责。换App可以换测试资产，不应要求修改Engine，也不保证完全不同页面复用同一业务用例。

将上表两项Harmony生命周期缺口纳入本轮实施，不通过改Demo制造覆盖。进入实施时先锁定`launch/background/resume`的实际语义，再完成读取计划与目标级等待。对无关持续动画、移动/被遮挡目标、已有焦点、输入丢字、滚动惯性、取消未终止SDK，以及不同启动模式做反例验收。

设计可以按修订进入实施；“全部等待删除”“所有SDK idle设零”“只看Demo全绿就宣布通用”不予采用。仍未证明：跨App真实设备行为、新优化性能、上游运行性能及未展开函数；不预先写成通过。
