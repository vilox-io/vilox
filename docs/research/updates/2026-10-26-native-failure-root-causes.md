# 2026-10-26 iOS 实机失败链复核

## 已取得的运行证据

- 原 Home 调用返回后，被测 App 的公开 XCTest 状态仍为 4（前台）；原 2 秒确认结束后仍是 4。没有把状态等待加长，也没有把点击派发当成后台成功。证据：`.checks/execution-pipeline-20261025/ios-physical-background-diagnostic-r2.log`。
- 当前 CoreDevice 隧道的固定 RSD 58783 端口无法连接；相同 iPhone、已有系统配对的 `com.apple.webinspector` 可以完成连接。旧/新连接探针分别保存在 `physical-inspector-probe.log`、`physical-inspector-corrected-probe.log`。这仅证明服务连接，不能代替 DOM 输入验收。
- Demo 使用 `URLComponents.host` 得到了带方括号的 IPv6 主机，直接传入 URLSession 代理字典会失败。生产客户端经过真实 IPv4/IPv6 代理请求的对照：旧主机读取方式在 IPv6 失败，新方式使用 URL 的主机分量并通过两种地址族。证据：`demo-proxy-before-witness.log`、`demo-proxy-native-test.log`。本轮测试 IPA 一度含 AppleDouble 侧车文件导致签名校验失败；重新打包并验证后正式安装成功，未放宽签名校验。
- 收尾 terminate 曾被 `NATIVE_EXECUTOR_BUSY` 明确拒绝，未进入 SDK；原计划却把拒绝固定成永久占用。修正允许新的请求身份，保留原拒绝与未知输入历史。正式 reset-execution 已在原 iPhone 上完成释放，不重启手机，不直接修改数据库。

## 最新上游选读与采用判断

- [Appium WDA 系统桌面切换](https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Categories/XCUIApplication%2BFBHelpers.m)：选读 `fb_deactivateWithDuration`、`fb_switchToSystemApplicationWithError`，其后台流程先切到系统应用再激活原 App。采用明确的桌面生命周期操作；不引入重复 Home 按键、固定冷却或无条件成功。
- [go-ios WebInspector](https://github.com/danielpaulus/go-ios/blob/ca2c56d2c294ff702cadf4821edd30b069d3a264/ios/webinspector/webinspector.go)：选读 New/Connect 与现有 v1.3.2 的配对服务握手。采用当前系统配对设备服务，继续使用原 WebKit 读写协议；移除对固定 CoreDevice RSD 端口的假设。握手套接字跟随调用方取消和期限，保留系统配对与 TLS，不创建新配对记录。
- [Apple XCUIApplication 状态](https://developer.apple.com/documentation/xcuiautomation/xcuiapplication/state-swift.property)：后台与重新前台都须按真实状态判断。桌面操作完成不证明原 App 的业务状态被保留，仍由原后台切回用例断言验证。

Android 原长文本用例重复 10 轮均通过，但采集诊断实际记录到光标选择事件（8192）使完整事实不变的采集作废。这种事件不改变快照序列化的文字、几何、焦点、窗口事实；输入前仍读取实际光标。修正只排除纯文字选区事件，保留内容、焦点与窗口事件的失效判断。新增生产采集器回归验证选区事件不丢帧，以及真实内容/焦点/窗口变化仍丢弃旧图像。旧致命失败没有这一详细诊断，不能证明该规则是它的唯一成因。

本记录是上述函数及故障链的复核，不扩大成对项目总表的全仓审计或六设备验收声明。当前交付与验收状态以 `docs/REFACTOR-STATUS.md` 为准。

## iOS 点击位置属性的批量预取实验

source b8e0a7c7 的相邻原用例运行 `run_18ae7213fe73881c77f07d8c8e542fbb`，Backspace 已有成功回执，后续显式 combined 观察失败。对应 trace `22029-4e2` 的可见性两侧读取约 2.93/3.43 秒，点击位置事实两侧约 1.59/1.70 秒，PNG 约 0.19 秒，最终被原 10 秒读取期限取消。下一条横向列表仍完成并通过，没有取消剩余用例。

重新选读固定上游 [WDA 属性分派](https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Categories/XCUIElement%2BFBWebDriverAttributes.m) 与 [可见性读取](https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Categories/XCUIElement%2BFBIsVisible.m)：WDA 按所需属性选择快照，并指出单独取可见属性昂贵。没有照搬其缺失可见性时默认 false 或从后代推断可见的逻辑。

本机 Xcode 27 的真实 XCTest 类只读探针确认：`activationPoint` 映射到原生 VisiblePoint、WindowContextId、WindowDisplayId；普通 hierarchy 默认属性没有 VisiblePoint。拟将该映射与需要 hitPoint 的完整层级一次请求，供原 SDK 的 hitPoint 计算读取；只读候选不增加该请求。原 SDK hitPoint、原生身份、窗口坐标域、两侧事实/图像关联以及派发前目标复核全部保留，不猜中心坐标、不重试、不改时限。

该实验已否决并从生产源码移除：第一轮输入用例通过但耗时 58.62 秒，原完整轮对应为 57.05 秒；显式观察和控件截图从基线约 7.01/7.39 秒变为 9.00/9.49 秒。第二轮再次采集超时，下一条生命周期输入被拒绝。没有因为单个子阶段减少便保留整体无收益的方案。函数测试覆盖完整属性集合、只读集合与映射缺失错误；原生探针日志为 `.checks/execution-pipeline-20261025/snapshot-attribute-map-probe.log`。当前完整六设备基线运行 `run_0a5ff04a986f69b913c917516af445ac` 使用未采用该实验的 b8e 源码；构建并发会影响墙钟时间，该轮不作为无干扰吞吐基准。

## WebInspector 大报文：先前分段结论已被后续压力对照推翻

初期把一次4KiB分段写入成功当成采用依据，后续相同真机与原用例仍丢回执。新的阶段日志证明，一次实际失败命令发送仅0.337ms，随后8秒没有收到响应头，队列也为空。因此不是发送占满截止时间，亦不能归因于 shadow 元素。

只读复现使用 `/*固定长度填充*/42`，不操作DOM：XML在第8次请求（12,000字节填充）失败，binary在第25次（40,000字节）失败；把库存与页面合为单连接仍在第8次失败。这些候选均未作为修复采用。

重新核对 [Appium iOS Device](https://github.com/appium/appium-ios-device/blob/c0024af01a91d9cd4a085e91039593b66fd98069/lib/webinspector/index.js) 的完整发送链，发现它在iOS11+真实设备的每条服务消息后发送空 plist，明确处理“消息偶发未实际送达而卡住”的问题。Vilox的原发送链缺少该结束处理。

在同一 iPhone 的同一组只读表达式上，保留原长度帧、原命令和时限，加空服务消息后60/60通过；再移除4KiB强制分段并扩大到600次，600/600返回正确，测试体3.06秒。因此产品改为物理服务完成每帧后 flush，删除4KiB分段；模拟器不发送这一物理服务消息。flush不增加Inspector命令、不重放原输入，不把旧未知记录改成成功。

生产传输的单元回归验证：原命令字节不变、只追加一个空服务帧、部分写入不丢字节、写入失败不重复、调用层不会跳过flush或吞掉错误。WebKit与iOS provider race测试通过。正式真机Hybrid用例仍须在新候选上重复验证后才算修复验收。

证据：`.checks/execution-pipeline-20261025/protocol-phase-physical-shadow-wire.log`、`webkit-size-xml-comparison.log`、`webkit-size-binary-comparison.log`、`webkit-size-single-wire-comparison.log`、`webkit-size-flush-comparison.log`、`webkit-size-flush-unbounded-comparison.log`、`webkit-service-flush-test.log`。

另外，当日用户换网后，测试后端旧地址10.19.221.31已不属于当前Mac接口并经VPN路由，导致后续业务验证失联。将拥有的测试后端改为127.0.0.1、经既有设备代理访问后，三端模拟器18/18原账号、抓包、Mock、搜索执行通过。该环境故障不记为底座代码修复。后续完整重跑仍记录到独立的原生采集、键盘元数据与用例准备失败，尚未宣布底座稳定。

## 正式交互重复与键盘读取期限

采用空服务消息的新候选 source `8e4b6bd65a34787af07e8334eb86427d889f2c6069bb91f07b2d3cd125cbe17b`，在原 iPhone12 与原 iOS27 模拟器并发重复五轮原三条 Hybrid 用例：30/30 次执行、80/80 检查通过，每轮恰好6个attempt，没有额外恢复尝试。未改用例、输入、脚本或原8秒协议期限。证据 `service-flush-hybrid-repeats.json` 及对应五份 details。

鸿蒙另一次失败的阶段记录显示，后置 WindowManager 查询正好被独立3秒元数据期限截断；早期一次则是硬件身份查询被同一个期限截断。整改把两侧元数据和原生采集纳入同一次10秒原生读取期限，保留更短调用者期限，删除两个独立3秒计时器。不是重复查询或延长用例等待；完整窗口表、硬件、会话与变化失效校验均保留。回归模拟每侧真实工具响应耗时3.1秒，在完整原生读取期限内应返回实际键盘状态；同时验证较短调用者取消立即终止后续读取。这项仍需在原鸿蒙模拟器重复验收。

## 语义断言与输入观察的职责

源码核对纠正了一次推断：当前SDK的Locator断言已显式携带10秒时限，并非遗漏该字段导致原用例采集差异。`WaitNative`本身也早已使用tree投影，不应再按“它默认截图”修改。

本轮改进针对真正的消费者区别：`check.ui`只读验证状态，不应为后续输入建立完整观察及目标绑定。它改为与属性读取共用语义事实源，按原时限等待条件并保存实际原生树的独立证据；零时限仍是单次检查；显式observationId继续校验指定不可变观察。输入定位、ui.wait返回观察、显式截图与视觉检查的合同不变。选择器需要完整字段时在读取前选定完整树源，不能因为一种读取失败再降级或改源。此改进仍待相同原模拟器与原用例的运行对照，不能仅凭静态检查宣布加速或修复取消后的SDK占用。

鸿蒙另用正式Network API连续创建并关闭20条拥有的独立反向路由，全部成功；未复现原HARMONY_PROXY_REVERSE_READBACK_UNCONFIRMED，没有据此添加重试或声称旧失败已修复。原失败及准备阶段证据保留。

## 原始输入场景的焦点条件错误

新语义读取链仍复现模拟器输入失败，不能把优化直接记为修复验收。逐轮输入回执显示：失败四轮均在fill后、Backspace前额外tap，成功一轮与正常真机没有该tap。只读系统截图显示文字整段被选中、软件键盘未出现并伴随系统文字替换浮层；实际原生事实随后读到空文本且focused=true。

测试已有“保留焦点与光标，二次tap可能选词”的注释，但条件把“软件键盘暂未显示”也当成重新点击理由。只将原Demo测试这一条件改为focused=false才tap，未改底座点击、输入、焦点或键盘读取逻辑，也未改断言和时限。原combined观察、控件截图、清空检查均保留。

同一已安装host source eeb522e、同一原iPhone与原模拟器，原三条key/Locator、横向列表、拖动场景重复五轮，30/30次执行、120/120检查通过，每轮6attempt，没有额外恢复尝试和未闭合关键生产者。此前失败不改写。这证明该测试路径修正及这些底座能力的本轮定向覆盖，不替代六设备全量验收。证据 condition-after-*、condition-focus-guard-*、condition-focus-guard-verification.json。


## iPhone 追加输入：事件完成与 App 值传播的时序

本节记录 2026-10-26 的修正与当时验证。2026-10-29 真机再次暴露后置焦点一致性过严的问题；当前值证明边界及尚未完成的换包验收见[后续修正](2026-10-29-ios-text-value-postconditions.md)，不以本节旧状态约束为最终合同。

同一 iPhone 原用例在 source 3bfa2396… 的第二轮复现。原生事件 step 1 的成功回调之后，完整快照的值从 665 字符推进到 673 字符；目标、几何、占位、选中、启用、焦点、非截断标志均未变化。证据为 `iphone-text-middle-diagnostic-syslog.log` 的 `text_state_middle target=1 frame=1 placeholder=1 value=0 length=665,673 selected=0,0 enabled=1,1 truncated=0,0`，运行 `run_7c20e43a2a068d66e782f493fa8d6973`。这直接解释了原 SameCompleteEditable 比较为什么拒绝回读。后来的独立只读观察确实读到 673 字符且逐字等于原长值加后缀，但不能把该较晚观察当成失败时所有字段稳定的证明。

整改区分输入前状态与输入后的后置条件。输入前仍要求完整值在读取过程中不变；输入后，保持同一编辑框、几何、焦点、启用及选中状态检查，从最后一次完整快照确认请求的值。最新值不正确、截断、来源改变、未确认清空仍返回失败；不重复事件，不加冷却、读取重试或时限。清空与输入统一由同一个原生文本读取函数接收明确的 expectedValue；所有内部调用同步修改，没有旧 selector 或请求别名。

新增生产函数测试覆盖：普通与截断投影在字符推进后读到精确最终值；早先匹配但最新不匹配必须失败；预检仍拒绝变化；目标/几何/焦点/启用/选中改变仍失败；清空必须确认最新内容为空。435 项原生函数检查通过，正式双端重复及六端整轮尚待验证。

再次核对的当前上游 HEAD 为 `3d6a4e03cdd673e540289c610f7e189f8ffea434`。[Appium WDA 输入实现](https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Categories/XCUIElement%2BFBTyping.m) 将聚焦/清空与原生事件合成分开，普通输入直接返回合成结果，没有 Vilox 原来的全字段后置稳定比较。Vilox 据实际数据保留更明确的最终值确认；没有照搬其清空重试或三击兜底，也未采用 Maestro 的固定延时。上游仅用于比较职责划分，本次修复依据是同一设备的真实时序。


## 读取期限的 owner 被传输层覆盖

在 source 767842e… 的后续定向复现第三轮，长值与追加值检查均通过，失败发生在清空前的采集，尚未派发清空输入。原生日志同一 trace 显示 candidate 8.798 秒，随后完整 tree 采集 10.606 秒。手工独立读取相同页面在 2.941 秒返回，说明不是永久不可读。

源码定位到 Agent.Call：用 binding root 创建新 context，只复制 trace 和取消信号，丢掉调用者 deadline，然后所有 read 再套固定 10 秒。动作原有 30 秒期限因此被独立的短期限提前截断。新的请求边界测试在旧代码上同时复现：1 秒和 30 秒调用都被送成 10 秒期限。

修正让请求 context 继承调用者期限和值，连接关闭通过独立取消绑定继续终止该请求。具有期限的读取遵守原 owner；没有期限的读取保留原 10 秒默认值；status/stop 等短控制调用仍保留原上限。没有提高动作、用例或断言时限，没有读取重试或换源。完整 provider race 23.428 秒通过，含既有读取取消与连接关闭检查。是否消除真实采集失败仍须在新候选上确认。

这项是期限归属修正，不宣称已经实现逐字段/逐目标的 iOS 采集。完整可见性与命中点仍取真实 SDK 事实；定向投影方案尚需单独验证，不能通过矩形重叠推断可见性或把不完整树标成完整来提速。


## 完整矩阵暴露的读取需求叠加

source 3a10eab6… 原 iPhone/原模拟器长文本重复十轮、20 次执行/100 项检查通过后，完整六设备运行 `run_a4db672324bbd1142f37e995b2645a64` 中，Android 两台、Harmony 两台、iOS 模拟器各 22 条通过；iPhone 在按键用例采集失败，随后出现 busy 拒绝及两个长输入中断，剩余项未执行。没有把这一整轮记作通过。

最早的采集请求实际经过 screenshot/visible-after/facts-after-hitpoint，说明 `ui.key` 被通用原生输入入口强制要求 combined 图像证明。键盘与后台生命周期操作不依赖像素，整改在 Test 输入拥有者按操作选择 tree；显式截图与视觉操作继续 combined/pixels，已绑定的原观察仍按原内容使用。新增完整 Op 测试确认键盘原生输入只链接真实 tree 证据。

另两个长输入中，SDK 已在原生日志返回 text record success，之后仍在读回阶段占用，最终执行未确认。检查发现每次焦点前置确认会请求完整值并作双快照比较，填充时更没有原内容的消费需求。整改增加只解析 retained AX 身份、编辑能力、启用和真实焦点 BOOL 的专用读取：一个 snapshot，不查询 value、全值或可见性树；每个键盘事件前仍检查同一 captured identity。填充不再读取无用原值；追加仍读取原值计算后置条件；清空和文本后置完整值确认均保留。

原生函数测试新增焦点读取为精确 BOOL、只读一次 snapshot/不读 value、不继承外来身份、拒绝 disabled。446 项函数检查、双 SDK 构建、定向 Orchestrator race 通过；实际新候选仍需重复和完整验证。未加时限、睡眠、重复事件或 Demo 特例。


## 只读属性的可见性需求下传

阶段数据证明：一个普通 inputValue/isFocused/isEnabled/boundingBox 调用仍使用完整可见性候选，iPhone 每次约 2–4 秒。选择器本身只需要 ID 或文字时，这些调用不消费可见性，更不授权输入。整改从消费者生成明确的可见性需求，经过统一 NativeCandidateRequest 下传；三端执行器一起更新严格请求合同，不接受缺少需求的旧请求。

iOS 的纯值读取使用标准完整层级及原来的编辑框值前后核对；需要可见性、键盘事实或选择器含可见性条件时，继续查询真实 AX 可见性。未请求的可见性和点击能力显式未知，不写 false、不转换为输入观察。完整观察及输入目标校验仍要求实际可见性。Android/Harmony 本身能低成本取得的额外事实可以保留；协议字段描述消费者的最低需求。

这是正在实施和验证的优化，尚无设备提速结论。已补充选择器依赖、false 需求实际发送、未知可见性不能进入完整输入观察，以及原生序列化不改写未知事实的检查。原 Demo 用例、断言、时限和截图请求不变。


## 通用字段需求投影（接续 source82 的可见性优化）

source82 的两轮完整五设备矩阵各110次执行／351项检查通过，全仓同源检查通过；纯属性读取18次P50约398ms。仍观察到焦点／启用／边界读取会 materialize 无关文字值并进入完整文字前后核对。后续改动将专用 visibility 布尔请求替换为严格字段集合，由选择器全部AST分支依赖与当前读取属性共同生成；不保留旧请求别名。三端同时接受新字段合同，额外廉价事实仍可返回。

iOS 对没有文字需求的读取不访问 value／isTruncatedValue、不查询完整编辑框内容，不运行仅为确认文字值存在的第二次标准快照。请求文字时，保留原始值、占位、完整值的前后核对；输入、完整观察与截图仍使用原完整事实源及原目标校验。遗漏字段明确未知，不能伪造为空串／false或进入输入观察。界面层级、AX身份／别名检查与选择器唯一性不变。

原生生产函数检查新增 value getter 故意抛错的样本：焦点／启用读取不得调用它，文字读取必须调用且传播失败；字段不请求焦点时不得要求其getter，而请求时原生缺失仍失败。另验证未请求字符串／布尔序列化为未知，以及选择器负分支和count的字段需求。此阶段仍需同设备运行对照，不把函数检查替代设备验收。


字段投影首轮真机复测暴露了生产者/合同遗漏：SDK 输入已成功，紧随其后的焦点读取在原生 Schema 校验失败。共享 UINode 必填 enabled，最初的裁剪把它当成可选字段，导致请求尚未进入断言就失败。没有将未知 enabled 伪造为 false；修正把实际 SDK enabled 与身份、类型和边界一起保留为结构事实，其他可选字段仍按需读取。新增实际 Objective-C 序列化结果经生产 Swift 投影，再由真实原生 SchemaValidator 验证的贯通测试，并反向删除 enabled 证明会拒绝；该测试通过。原失败 run及后续用例结果不改写。修正版设备重复验证仍待进行。


## 读取取消后的连锁拒绝与用例期限归属

source0061 无并发构建对照 `run_6794663333ffc574475695ed83fdb78c`，四台各22条通过，iPhone11通过／11未决。首项失败trace90630-10b9：完整观察的可见性两侧4.81/4.95秒、点击位置事实2.07/1.89秒，实际SDK总计14.89秒，被传输层默认10秒取消。读取仍在主线程执行，原输入准入却在网络队列立即检查会话，于是连续准备操作收到NATIVE_EXECUTOR_BUSY。没有把11项未决改成通过。

整改一：iOS写准入在真正执行XCTest的主队列内进行，排在已进入SDK的同步读取之后；状态与停止保持独立。断线不伪造SDK结束，真正未完成的写仍占槽，重复序号仍拒绝。真实TCP回归用同一受控阻塞读取与已排队写请求：旧不可变源码稳定复现忙拒绝；修正版在读取真正返回后执行一次，并验证停止可以阻止仍未准入的写。

整改二：Engine操作继承作者已有的绝对用例期限。原3分钟冻结用例预算同时约束Worker和它的Engine RPC，不再由没有收到deadline的传输层凭空加一层10秒上限。不会给每次操作重启3分钟；显式较短断言／动作期限和调用者取消保留，过期用例不能获得新预算。原用例、断言与数值时限没有增加。Scope在执行前建立，包含原前置快照验证时间；Worker监督器继续受同一期限约束。

完整观察在真机上仍有昂贵的AX可见性采集，不能将取消边界修复宣称为SDK采集加速。修正版设备重复与完整验收仍待完成。
