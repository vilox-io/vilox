# WebView 当前节点、执行期限与会话接管验收

当前 Codex GPT 直接实现并复核；main@714da0703fffb76b58dea3bf2af9c0d5b791d8ea 的既有改动保留。全程仅使用明确指定的 AndroidWorldAvd emulator-5560 和私有桌面夹具，没有 Pi、新代理、物理设备、Git交付、证书信任修改或安装桌面替换。完整企业级目标仍未完成。

## 真实反例与修复

Android Demo 的可调试 WebView 经实际 AndroidDriver → HostSessions → WebView 通道执行，而不是调用一个模拟的 DOM helper。旧实现产生五类成功但错误的结果：focus处理器替换节点后继续写脱离页面的节点、focus后变只读仍写值、input处理器替换节点后仍返回旧值、checkbox被当成文本填值、透明控件能够点击并报告可见。`webview-guards/baseline-1790740563650/report.json` 保留五项实际反例；`passed:false`，harness退出0只表示反例确认，不能记为产品通过。

另一个受控夹具将下一次requestAnimationFrame延迟12秒。旧工具在8秒后超时，旧会话清理并释放设备，新会话复用同一文档；旧工具随后仍填值并触发input。`deadline-baseline-1790741640893/report.json` 保存实际写入、页面设备时间、旧运行结束时间和两次设备/host时钟偏移区间，证明该工具动作发生在租约释放之后。没有用重新启动App消除反例。

生产修复位于 `packages/device/src/webview.ts`：

- 主文档通过Page.getFrameTree和Runtime执行上下文事件明确选择唯一default主frame；两次evaluate绑定相同的system-unique context，文档切换不能隐式改到新文档。缺少uniqueId或主上下文不唯一时明确拒绝，不回退到数字contextId或第一个target。
- 修改命令先读取该上下文的performance.timeOrigin/now，以剩余host单调期限计算保守的renderer期限。执行入口、RAF恢复后、click/focus之前，以及focus后的setter/input/change之前检查期限；过期的工具延迟续体不能继续这些操作。
- focus后重新检查当前root、同一个connected节点、唯一selector、URL、可见性、可编辑状态及真实焦点。setter和两个事件后确认节点身份，再对当前值回读；不接受脱离页面的旧节点值。
- fill拒绝非文本input类型和password，inspect保存真实readOnly/editable/focused。可见性检查包含祖先/shadow host的透明度及viewport，RAF后再次检查。
- 协议准备阶段尚未发出修改命令时的失败是ActionRejectedError；发出后的超时/协议断开或focus/click开始后的异常保持结果未知。HostSessions继续记录dispatched:unknown、阻止下一次修改，recover只重新取证而不重放动作。

设置 `allowUnsafeEvalBlockedByCSP:false`，没有创建绕过CSP的utility world、注入App、增加万能访问权限或使用bypass标志。依据是固定安装的Playwright1.63.0的CRExecutionContext/执行上下文事件源码及protocol.d.ts，以及[CDP Runtime.evaluate契约](https://chromedevtools.github.io/devtools-protocol/tot/Runtime/#method-evaluate)。这是具体路径与契约核对，不是整仓开源审计或同条件性能比较。

## 最终验证

证据根是仓库旁 `work/vela-enterprise-goal/`；以下相对路径均在该根内。

| 检查 | 最终证据与结果 | 范围 |
| --- | --- | --- |
| Android实际DOM | `webview-guards/verify-1790742286090/report.json`，**10项检查通过**，closed/routesUnchanged均true，cleanupErrors为空 | Unicode实时回读，3种节点/状态变化保持未知并禁止重放，checkbox/透明/歧义拒绝，shadow和同源iframe填值，正常点击实际生效 |
| Android超时后会话接管 | `webview-guards/deadline-verify-1790742294729/report.json`，旧请求超时，新会话复用同文档；等原RAF恢复后值仍为空、input回显not-triggered；清理和路由恢复通过 | 独立Demo受控故障，不是Bilibili业务或全部崩溃恢复证明 |
| 实际Chromium DOM/协议回归 | `webview-guards/chromium-regression-final.log`，7/7通过 | 真实Chrome执行生产生成的expression；发现和WebSocket传递采用CDP桥。明确检查uniqueContextId/CSP参数、上下文缺失/歧义、协议准备失败、文档替换、DOM变化、超时续体不能focus/fill/input |
| 完整配置Node套件 | `webview-guards/node-full-configured-final.log`，**539/539，0失败、0跳过** | 使用现有Python3.12.14代理环境及KNTR只读路由测试；与真实业务验收分开 |
| 静态与差异 | `webview-guards/check-final.log`，TypeScript与网页检查通过；最终git diff --check通过 | 没有把静态检查当作设备证明 |
| 最终桌面目录包 | `webview-guards/desktop-package-final-report.json`，8/8通过 | 包内实际TLS客户端拒绝、NetworkWorker/Go快照及归档、242原生资产来源/白名单、公有模块；未签名arm64包，未替换Applications |
| 最终包内容对应 | `webview-guards/packaged-byte-readback-final.json`，9个compiled模块、全部98个网页文件及Go二进制逐字节匹配 | 包含新WebView模块。Android工具测试来自当前编译源码，未把字节对应称为包内实际Android WebView执行 |
| 最终包三平台环境 | `desktop-platform-workspace/run-20260929-webview-final/report.json`，显式原三个模拟器，0页面异常，closed=true | iOS/Harmony缺Bilibili应用明确阻塞；没有Demo替代业务 |
| 最终包历史工作 | `desktop-interception-history/run-1790742461514/report.json`，4阶段通过，0页面异常，关闭成功 | 旧实际Bilibili抓包副本回读、归因限制提示、过滤、旧查询延迟回包及模型分页；未新增抓包或App动作 |

Demo构建使用现有配置的Python3.12.14绝对路径，ADB install-r仅更新自有dev.vela.demo。每次设备测试从实际安装位置pull APK并与当前fixture APK的SHA256比较。未修改helper生成路径或设备CA状态。最初缺少python3.12 PATH、定位参数/大小写/document-ready/widget-focus夹具失败，以及Chromium构造函数mock错误均保留；最终夹具修复没有弱化生产判定。

父级复核直接阅读了最终实际diff、生成expression、Driver初始化/关闭/重连、HostSessions所有权/事件/恢复、Service/MCP调用和以上原始报告；不以测试或摘要代替源码复核。修复后最终差异已重新复核。前端和包内源码一致性按最终构建重新读取。

## 限制与下一门槛

期限检查针对本次实证的工具续体，不能撤销已经执行的App事件，也不能取消App自身安排的后续任务。使用主world的performance/DOM对象；没有宣称对恶意篡改内建对象、OS挂起时钟或同步长任务实现安全隔离。跨域iframe、非debuggable WebView及iOS/Harmony WebView未通过此验收；无隐式fallback。

当前WebView入口是共享HostSessions/Service/MCP，DeviceRuntime SDK和CLI仍没有同等入口。这是公开底座接口对齐的剩余门槛，不能因Driver能力字段为true而宣称全部接口可用。本次没有更改这些接口或把Demo算作Bilibili。

Bilibili广告Mock/业务字段/展点完整自主链路仍未验收。Android解码业务响应为0的原失败继续有效，临时安装指定用户CA的授权仍未收到；iOS/Harmony模拟器Bilibili应用仍缺失。同条件开源尾延迟比较、长期回归、完整桌面业务及其他总清单门槛仍待完成。详情见TLS-DIAGNOSTICS-ACCEPTANCE-20260929.md及仓库旁ACCEPTANCE-LEDGER.md。


## 最新共享WebView接口与分发验收

最终共享SDK/CLI/MCP的list/inspect/click/fill接入同一DeviceRuntime/Driver；父级最终源码复核发现的目标前置失败分类与inventory范围问题已修复。548/548完整配置Node零跳过、25项相关检查、源码实际Android14项与原HostSessions10项/实际延迟回调恢复通过。Mac包8项通过，8后端+44device JavaScript+98web+Go字节对应；独立3tgz消费者352文件对应、strict类型通过、安装后的SDK/CLI/MCP实际Android14项通过。当前包内历史4阶段和3平台环境通过，未签名/部署。细节与失败记录见[WEBVIEW-PARITY-ACCEPTANCE-20260929.md](WEBVIEW-PARITY-ACCEPTANCE-20260929.md)，该文档更新了此前SDK/CLI缺失状态；此前报告保留为历史证据。完整目标仍未完成；CA授权、iOS/Harmony Bilibili应用和真实广告自主链路仍未通过。桌面人用DOM面板、长期压力等独立门槛继续推进。


## 最新桌面WebView人用面板验收

同一手动会话的页面列表、明确target、DOM读取、click/fill、空值、Shadow/iframe和受控恢复现已接入桌面侧栏；HTTP仅对真实ActionRejectedError标记派发前拒绝，其他不确定失败阻断修改。父级复核后修正重新读取失败保留旧节点的问题，最终源码与真实Mac包各11阶段通过，549/549完整配置Node零跳过。Mac包8检查、9后端+44device JS+98web+Go逐字节匹配；3平台明确禁用iOS/Harmony WebView且无相应操作，包内历史4阶段再次通过。所有会话/服务/测试准备daemon清理与路由恢复已核对。

详细证据与范围以[DESKTOP-WEBVIEW-ACCEPTANCE-20260929.md](DESKTOP-WEBVIEW-ACCEPTANCE-20260929.md)为准。UI使用隔离readonly展示夹具关联真实Demo会话，产品work.create仍正确拒绝Demo；不得把它当Bilibili产品准入/广告业务验收。完整目标仍未完成；指定CA授权与iOS/Harmony Bilibili应用未收到，文件/日志API、长期压力、崩溃与共享资源、同条件上游比较等总清单继续保留。
