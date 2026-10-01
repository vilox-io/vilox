# WebView SDK / CLI / MCP 公用底座验收

当前 Codex GPT 直接实现并复核，沿用main@714da0703fffb76b58dea3bf2af9c0d5b791d8ea，保留原有工作。只操作明确指定的AndroidWorldAvd emulator-5560和自有dev.vela.demo，未使用Pi、新代理、物理设备、Git交付、证书信任修改、部署或Applications替换。完整企业级目标仍未完成。

## 修复范围

原先WebView只经过AndroidDriver和业务HostSessions/Service/MCP，DeviceRuntime、根SDK和独立CLI没有对应方法。现在list/inspect/click/fill经过共享operations、runtime-contract、DeviceRuntime和同一Driver；daemon使用共享operation目录分发，生成device_webview工具。SDK session.webview返回{receipt,value}和按动作区分的类型；fill成功值类型为string。CLI支持显式target/expected-url/CSS selector/root-path，先验证再连接；拒绝忽略字段与强制执行参数。协议3增加方法，旧daemon返回METHOD_NOT_FOUND，不自动降级。

运行时先验证当前前台必须为会话App，即使其他App在allowedAppIds中也不能修改后台WebView。DOM操作使旧原生快照引用失效。同一请求ID/同内容返回持久化原回执；同ID改内容拒绝。未知结果保持needs_recovery，SDK错误携带真实回执，CLI退出3，MCP标记错误；recover只重连和取证。socket断开取消排队的WebView操作；底层工作尚未返回时关闭失败并保持租约，待其实际结束才能由新会话接管。

父级最终差异复核另发现并修复两项契约问题：

- 目标ID失效/发现失败发生在修改命令之前，旧普通Error导致被误记unknown。真实Chromium/CDP桥回归保留了修复前失败，随后改为ActionRejectedError。模拟器公用CLI验证changed-target为rejected/dispatched:false，可继续观察；真正修改发出后的断连/超时仍未知。
- inspect的complete只针对固定类别节点清单。新增elementQuery和totalElements，严格核对返回条数与1000项截断、rootPath/scope/contextUrl；fill结果必须等于请求文本，错误形状不能变成completed。实际Chrome夹具证明非清单div不被列出，1001个匹配节点返回1000/complete:false。它不能单独证明整页目标不存在。

改动集中于packages/device/src的webview、runtime、operation/schema、daemon、SDK/public-protocol、CLI/MCP和能力声明。没有另造设备执行通道；桌面原业务入口仍经HostSessions使用同一AndroidWebViews，未宣称业务会话全部迁入daemon。

## 上游核对

本地只读核对mobile-next/mobilecli固定提交03be42d41fb8173203498222f24325073fcdf04a，工作树干净。其[Android WebView路径](https://github.com/mobile-next/mobilecli/blob/03be42d41fb8173203498222f24325073fcdf04a/devices/android_webview.go)安装WebView kit并通过JVMTI attach代理；其[Java实现](https://github.com/mobile-next/mobilecli/blob/03be42d41fb8173203498222f24325073fcdf04a/agents/android/java/WebViews.java)使用evaluateJavascript、token窗口槽和轮询等待Promise结果；[RPC handlers](https://github.com/mobile-next/mobilecli/blob/03be42d41fb8173203498222f24325073fcdf04a/server/webview_handlers.go)暴露独立WebView方法。Vela使用App既有DevTools通道、明确main uniqueContextId与受控DOM操作，不安装额外App内代理。本次没有复制其实现或运行注入器。

这是具体路径与契约核对，不是同条件性能比较，也不是完整上游功能对齐；mobilecli的导航、任意eval和iOS WebView未在本次实现。

## 已完成的当前源码验证

证据根位于仓库旁work/vela-enterprise-goal/，旧失败全部保留。

| 验证 | 结果与证据 | 证明范围 |
| --- | --- | --- |
| 最终配置完整Node套件 | 548/548，零失败零跳过；webview-parity/node-full-configured-final.log | 现有Python3.12.14代理环境与KNTR只读路由配置；不等于业务验收 |
| 最终目标检查 | 25/25；webview-parity/targeted-final.log | 真实Chrome DOM/协议9项，运行时/共享入口7项，CLI/daemon/wire相关检查；涵盖去重、冲突、未知恢复、pending租约、断连队列取消、结果契约与完整性 |
| 公用入口实际模拟器 | webview-parity/run-1790746253445/report.json，14项通过，closed/routesUnchanged=true，cleanupErrors为空 | 根SDK、独立packages/cli/bin、生成MCP共同连接一个实际daemon，实际Driver；无第二次重复派发、shadow/iframe回读、未知阻断、旧会话关闭后新会话复用同一文档 |
| 桌面原HostSessions通道 | webview-guards/verify-1790746274040/report.json，10项通过；deadline-verify-1790746282600/report.json通过；均清理/路由恢复通过 | 同一最终WebView生产代码，旧DOM错误的拒绝/未知语义及超时接管 |
| 延迟续体确实恢复 | 自有Demo新增delay-state=fired；两个通道都等待原始RAF回调确实执行，再检查late-input为空、input回显not-triggered | 排除“回调一直没执行”造成的假通过；仍不能撤销App自己的异步行为 |
| 静态检查 | webview-parity/check-final.log，TypeScript/网页检查通过 | 与运行时/设备结果分别报告 |

每次实际设备测试从已安装路径pull Demo APK并核对当前构建SHA256。此次自有Demo APK为dceaad585b4d6dfc276bdb4cce8a933261221b9268211f0c825a04f0f4d60cc0；使用已有Python3.12.14绝对路径构建，仅install-r此包，未改helper或信任库。

第一轮TypeScript测试变量推断失败仅增加测试变量number注解，保留first-build-type-failure.log。第一/第四次实际harness在进入WebView前原生按钮fresh guard拒绝，dispatched:false；没有采集当时fresh观察，具体原因未证实，不宣称已修复原生问题。harness随后采用显式actionable/stability等待，最终另记录只读观察。第二轮MCP负例被协议库以文本拒绝，harness错按JSON读；保留mcp-fixture-framing-failure.log，只修正负例记录方式，正常回执仍严格JSON解析。修复前目标失效分类回归失败保留target-boundary-baseline-chromium-failure.log；另一次拟做Android反例的运行停在原生guard，不能算目标分类反例。

父级直接阅读最终增量和上下游：输入/输出schemas、生成expression、Driver、DeviceRuntime意图/回执/去重/关闭、daemon断连处理、SDK类型、CLI参数/输出及MCP生成，并阅读原始设备、协议与浏览器报告。复核发现已修复并重新验证，不用测试摘要代替源码复核。

## 仍未通过的门槛

iOS/Harmony WebView明确不可用；非debuggable/未暴露DevTools的App不能使用该通道。原生前台检查与随后DOM操作不是系统原子事务。主world performance/DOM不是恶意篡改或OS挂起隔离；已发生的App事件/任务无法撤销。任意JS、DOM导航、更广的CSS/overlay/生命周期场景与长期压力仍待验收。当前结果证明已有四个WebView动作的公用入口，不等于全部上游功能或全部设备能力已经对齐。

Android真实Bilibili广告Mock/业务字段/展点完整自主链路仍因0解码业务响应而未验收，指定用户CA临时安装授权未收到。iOS/Harmony模拟器Bilibili应用仍缺失；完整桌面业务、文件/日志API、计划多设备回归、崩溃恢复和同条件上游尾延迟比较等完整清单继续保留。完整目标ACTIVE，不能自评满分或以Demo替代Bilibili业务。

## 当前交付物与独立消费者补充

Mac arm64 dir重新构建后8项包内检查通过，包含真正包内网络worker的隔离TLS拒绝与归档；未修改信任库。包内8个相关后端、全部44个设备JavaScript模块、全部98个web文件和Go二进制逐字节对应当前构建；Electron-builder按既有规则不打包类型声明，声明另由独立foundation消费者验证。报告webview-parity/desktop-package-final-report.json、packaged-byte-readback-final.json。包仍未签名/公证/部署，未替换Applications。

pack:foundation生成3个未发布tgz，重新安装到fresh-consumer独立目录。校验tarball SHA512 integrity/size、安装目录不是symlink，以及352个安装后的运行时/类型/原生资产文件与生成源逐字节相同。offline第一轮因registry缓存缺失失败，保留fresh-install-offline-failure.log；随后只在私有consumer目录从官方npm registry取声明依赖，未发布或改账户。消费者使用TypeScript7.0.2与Node26.6.2类型，strict、types:node、不跳过库检查：根SDK的fill.value为string、list不冒充fill、缺少expectedUrl编译拒绝，所有公开入口可解析。最初未声明types:node的夹具配置失败保留，补足Node消费者配置后通过，生产源码未因此修改。

实际安装包再次经过同一AndroidWorldAvd，SDK、安装后的独立CLI bin、安装后的生成MCP共用安装后的daemon和Driver：fresh-package-run-1790747609889/report.json全部14项通过，closed/routesUnchanged=true、cleanupErrors为空。内部daemon路径只为夹具提供受控初始化，不把内部路径宣称为公开API；产品调用来自根SDK/CLI/MCP。证明分发包确实运行新功能，不仅是源码工作树导入。

最新实际包内历史界面desktop-interception-history/run-1790747374905/report.json四阶段通过，零pageErrors/cleanupErrors、closed/routesUnchanged=true，截图直接复核；明确标注失败记录时间不能证明连接发起场景。最新实际三平台环境desktop-platform-workspace/run-20260929-webview-parity-final/report.json通过，三个设备ID显式指定，iOS/Harmony仍正确阻断缺少Bilibili应用，未操作发现的物理设备。桌面人用WebView操作面板尚缺失，不能把API/MCP的可用性等同人用桌面全部完成。


## 最新桌面WebView人用面板验收

同一手动会话的页面列表、明确target、DOM读取、click/fill、空值、Shadow/iframe和受控恢复现已接入桌面侧栏；HTTP仅对真实ActionRejectedError标记派发前拒绝，其他不确定失败阻断修改。父级复核后修正重新读取失败保留旧节点的问题，最终源码与真实Mac包各11阶段通过，549/549完整配置Node零跳过。Mac包8检查、9后端+44device JS+98web+Go逐字节匹配；3平台明确禁用iOS/Harmony WebView且无相应操作，包内历史4阶段再次通过。所有会话/服务/测试准备daemon清理与路由恢复已核对。

详细证据与范围以[DESKTOP-WEBVIEW-ACCEPTANCE-20260929.md](DESKTOP-WEBVIEW-ACCEPTANCE-20260929.md)为准。UI使用隔离readonly展示夹具关联真实Demo会话，产品work.create仍正确拒绝Demo；不得把它当Bilibili产品准入/广告业务验收。完整目标仍未完成；指定CA授权与iOS/Harmony Bilibili应用未收到，文件/日志API、长期压力、崩溃与共享资源、同条件上游比较等总清单继续保留。


## 最新进程崩溃与转发恢复验收（2026-09-30）

以 [进程崩溃与转发验收](DEVICE-CRASH-ACCEPTANCE-20260930.md) 为最新证据。AndroidDriver 的 helper/CDP 转发增加持久化 owner/分配状态与精确三元组清理；真实崩溃复现的6条泄漏已修复，未知分配明确阻断，原生/旧系统/WebView路径不吞掉所有权错误。父级复核发现的问题已修复并重新检查最终状态。当前主机完整配置 Node558/558 零跳过；源码和独立安装后各4个进程故障边界通过，安装后的SDK/CLI/MCP14项与实际Mac包WebView11阶段通过，Mac包8检查通过。9相关后端+45设备JS+98网页+Go逐字节对应，3tgz全部360安装文件与来源对应，未发布/部署。

原菜单目标偶发拒绝、未知分配一键恢复、原生命令子进程/断电/其他平台崩溃、长期压力和同条件上游比较仍未通过。原生菜单失败、分配错误曾被隐藏为超时、构建与子进程并行干扰及所有原始报告均保留，不当作产品通过。真实Bilibili完整广告自主链、指定CA授权、iOS/Harmony模拟器Bilibili应用与文件/日志API等完整门槛不因此通过；完整目标ACTIVE。
